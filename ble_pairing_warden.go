package task

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidIdentity   = errors.New("invalid peer identity")
	ErrInvalidAddress    = errors.New("invalid address")
	ErrInvalidSession    = errors.New("invalid pairing session")
	ErrInvalidState      = errors.New("operation not allowed in current pairing state")
	ErrMITMDowngrade     = errors.New("mitm protection requires an authenticated method")
	ErrUnsupportedMethod = errors.New("pairing method not offered")
	ErrInvalidKeyLength  = errors.New("key material length is invalid")
	ErrBondNotFound      = errors.New("bond not found")
	ErrBondLimit         = errors.New("bond limit reached")
	ErrTooManyFailures   = errors.New("too many failed pairing attempts")
	ErrBondingConflict   = errors.New("a newer bond for this identity already exists")
	ErrSnapshotTooLarge  = errors.New("snapshot exceeds configured size")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// PairingMethod identifies one BLE pairing method.
type PairingMethod string

const (
	MethodJustWorks         PairingMethod = "just_works"
	MethodPasskey           PairingMethod = "passkey"
	MethodNumericComparison PairingMethod = "numeric_comparison"
	MethodOOB               PairingMethod = "oob"
)

// PairingState is the lifecycle phase of one pairing session.
type PairingState string

const (
	PairingMethodPending PairingState = "method_pending"
	PairingKeyPending    PairingState = "key_pending"
	PairingReadyToBond   PairingState = "ready_to_bond"
	PairingBonded        PairingState = "bonded"
	PairingFailed        PairingState = "failed"
)

// Fixed key material lengths of one pairing session.
const (
	ConfirmKeyLength      = 16
	DHKeyLength           = 32
	DistributionKeyLength = 16
)

// Limits applied when the corresponding configuration field is left at zero.
const (
	DefaultMaxBonds         = 64
	DefaultMaxFailures      = 3
	DefaultMaxSnapshotBytes = 1 << 20
)

const snapshotVersion = 1

// PairingConfig carries the hard limits of the pairing warden.
type PairingConfig struct {
	MaxBonds         int
	MaxFailures      int
	MaxSnapshotBytes int
}

// PairingRequest is the peer supplied pairing proposal.
type PairingRequest struct {
	Address         string
	IdentityAddress string
	MITMRequired    bool
	Methods         []PairingMethod
}

// PairingSession is one in-progress or finished pairing.
type PairingSession struct {
	ID           string
	PeerIdentity string
	Address      string
	MITMRequired bool
	Offered      []PairingMethod
	State        PairingState
	Method       PairingMethod
	StartSeq     uint64
}

// KeyMaterial carries the three key fields exchanged during pairing.
type KeyMaterial struct {
	Confirm      []byte
	DHKey        []byte
	Distribution []byte
}

// Bond is one stored pairing record.
type Bond struct {
	PeerIdentity string
	Address      string
	Method       PairingMethod
	MITM         bool
	CreatedSeq   uint64
}

// Resolution is the outcome of one address lookup.
type Resolution struct {
	PeerIdentity string
	Bonded       bool
	Method       PairingMethod
}

type pairingSession struct {
	view            PairingSession
	identityAddress string
	identityVersion uint64
}

// BlePairingWarden keeps the pairing sessions, bonds and failure counters.
type BlePairingWarden struct {
	mu               sync.Mutex
	cfg              PairingConfig
	nextSeq          uint64
	sessions         map[string]pairingSession
	bonds            map[string]Bond
	addresses        map[string]string
	failures         map[string]int
	identityVersions map[string]uint64
}

type snapshotAddress struct {
	Address      string `json:"address"`
	PeerIdentity string `json:"peer_identity"`
}

type snapshotFailure struct {
	PeerIdentity string `json:"peer_identity"`
	Count        int    `json:"count"`
}

type snapshotPayload struct {
	Version   int               `json:"version"`
	NextSeq   uint64            `json:"next_seq"`
	Bonds     []Bond            `json:"bonds"`
	Addresses []snapshotAddress `json:"addresses"`
	Failures  []snapshotFailure `json:"failures"`
}

// NewBlePairingWarden builds an empty warden with the given limits.
func NewBlePairingWarden(cfg PairingConfig) *BlePairingWarden {
	if cfg.MaxBonds <= 0 {
		cfg.MaxBonds = DefaultMaxBonds
	}
	if cfg.MaxFailures <= 0 {
		cfg.MaxFailures = DefaultMaxFailures
	}
	if cfg.MaxSnapshotBytes <= 0 {
		cfg.MaxSnapshotBytes = DefaultMaxSnapshotBytes
	}
	return &BlePairingWarden{
		cfg:              cfg,
		sessions:         make(map[string]pairingSession),
		bonds:            make(map[string]Bond),
		addresses:        make(map[string]string),
		failures:         make(map[string]int),
		identityVersions: make(map[string]uint64),
	}
}

// BeginPairing starts one pairing session for a peer identity.
func (w *BlePairingWarden) BeginPairing(peerIdentity string, req PairingRequest) (PairingSession, error) {
	peerIdentity = strings.TrimSpace(peerIdentity)
	address := strings.TrimSpace(req.Address)
	identityAddress := strings.TrimSpace(req.IdentityAddress)
	if peerIdentity == "" {
		return PairingSession{}, ErrInvalidIdentity
	}
	if address == "" {
		return PairingSession{}, ErrInvalidAddress
	}
	if len(req.Methods) == 0 {
		return PairingSession{}, ErrUnsupportedMethod
	}
	offered := make([]PairingMethod, len(req.Methods))
	for i, method := range req.Methods {
		if !validMethod(method) {
			return PairingSession{}, ErrUnsupportedMethod
		}
		offered[i] = method
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	if w.failures[peerIdentity] >= w.cfg.MaxFailures {
		return PairingSession{}, ErrTooManyFailures
	}

	w.nextSeq++
	startSeq := w.nextSeq
	view := PairingSession{
		ID:           w.newSessionIDLocked(startSeq),
		PeerIdentity: peerIdentity,
		Address:      address,
		MITMRequired: req.MITMRequired,
		Offered:      offered,
		State:        PairingMethodPending,
		StartSeq:     startSeq,
	}
	w.sessions[view.ID] = pairingSession{
		view:            cloneSession(view),
		identityAddress: identityAddress,
		identityVersion: w.identityVersions[peerIdentity],
	}
	return cloneSession(view), nil
}

// SelectMethod fixes the pairing method of one session.
func (w *BlePairingWarden) SelectMethod(sessionID string, method PairingMethod) (PairingSession, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	session, ok := w.sessions[sessionID]
	if !ok {
		return PairingSession{}, ErrInvalidSession
	}
	if session.view.State != PairingMethodPending {
		return cloneSession(session.view), ErrInvalidState
	}
	offered := methodOffered(session.view.Offered, method)
	downgrade := session.view.MITMRequired && method == MethodJustWorks
	if downgrade && !offered {
		return cloneSession(session.view), errors.Join(ErrMITMDowngrade, ErrUnsupportedMethod)
	}
	if downgrade {
		return cloneSession(session.view), ErrMITMDowngrade
	}
	if !offered {
		return cloneSession(session.view), ErrUnsupportedMethod
	}

	session.view.Method = method
	session.view.State = PairingKeyPending
	w.sessions[sessionID] = session
	return cloneSession(session.view), nil
}

// SubmitKeys validates the key material of one session.
func (w *BlePairingWarden) SubmitKeys(sessionID string, keys KeyMaterial) (PairingSession, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	session, ok := w.sessions[sessionID]
	if !ok {
		return PairingSession{}, ErrInvalidSession
	}
	if session.view.State != PairingKeyPending {
		return cloneSession(session.view), ErrInvalidState
	}
	if len(keys.Confirm) != ConfirmKeyLength ||
		len(keys.DHKey) != DHKeyLength ||
		len(keys.Distribution) != DistributionKeyLength {
		return cloneSession(session.view), ErrInvalidKeyLength
	}

	session.view.State = PairingReadyToBond
	w.sessions[sessionID] = session
	return cloneSession(session.view), nil
}

// CompleteBonding writes the bond of one fully keyed session.
func (w *BlePairingWarden) CompleteBonding(sessionID string) (Bond, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	session, ok := w.sessions[sessionID]
	if !ok {
		return Bond{}, ErrInvalidSession
	}
	if session.view.State != PairingReadyToBond {
		return Bond{}, ErrInvalidState
	}

	peerIdentity := session.view.PeerIdentity
	if w.identityVersions[peerIdentity] != session.identityVersion {
		session.view.State = PairingFailed
		w.sessions[sessionID] = session
		return Bond{}, ErrBondingConflict
	}

	if _, replacing := w.bonds[peerIdentity]; !replacing && len(w.bonds) >= w.cfg.MaxBonds {
		return Bond{}, ErrBondLimit
	}

	keys := bondAddressKeys(session.view.Address, session.identityAddress)
	for _, key := range keys {
		if owner, used := w.addresses[key]; used && owner != peerIdentity {
			session.view.State = PairingFailed
			w.sessions[sessionID] = session
			return Bond{}, ErrBondingConflict
		}
	}

	w.nextSeq++
	bond := Bond{
		PeerIdentity: peerIdentity,
		Address:      session.view.Address,
		Method:       session.view.Method,
		MITM:         session.view.MITMRequired,
		CreatedSeq:   w.nextSeq,
	}

	w.removeBondIndexLocked(peerIdentity)
	w.bonds[peerIdentity] = bond
	for _, key := range keys {
		w.addresses[key] = peerIdentity
	}
	delete(w.failures, peerIdentity)
	w.identityVersions[peerIdentity]++
	session.view.State = PairingBonded
	w.sessions[sessionID] = session
	return bond, nil
}

// FailPairing terminates one session and counts the failure.
func (w *BlePairingWarden) FailPairing(sessionID, reason string) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	session, ok := w.sessions[sessionID]
	if !ok {
		return ErrInvalidSession
	}
	if isTerminal(session.view.State) {
		return ErrInvalidState
	}

	session.view.State = PairingFailed
	w.sessions[sessionID] = session
	peerIdentity := session.view.PeerIdentity
	if w.failures[peerIdentity] < w.cfg.MaxFailures {
		w.failures[peerIdentity]++
	}
	_ = reason
	return nil
}

// ResolveAddress looks up a bond by public or resolvable address.
func (w *BlePairingWarden) ResolveAddress(address string) (Resolution, error) {
	address = strings.TrimSpace(address)
	if address == "" {
		return Resolution{}, ErrInvalidAddress
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	peerIdentity, ok := w.resolveIdentityLocked(address)
	if !ok {
		return Resolution{}, nil
	}
	bond, ok := w.bonds[peerIdentity]
	if !ok {
		return Resolution{}, nil
	}
	return Resolution{
		PeerIdentity: peerIdentity,
		Bonded:       true,
		Method:       bond.Method,
	}, nil
}

// DeleteBond removes the bond of one identity.
func (w *BlePairingWarden) DeleteBond(peerIdentity string) error {
	peerIdentity = strings.TrimSpace(peerIdentity)
	if peerIdentity == "" {
		return ErrInvalidIdentity
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	if _, ok := w.bonds[peerIdentity]; !ok {
		return ErrBondNotFound
	}
	delete(w.bonds, peerIdentity)
	w.removeBondIndexLocked(peerIdentity)
	delete(w.failures, peerIdentity)
	w.identityVersions[peerIdentity]++
	return nil
}

// FailureCount reports the failed pairing count of one identity.
func (w *BlePairingWarden) FailureCount(peerIdentity string) (int, error) {
	peerIdentity = strings.TrimSpace(peerIdentity)
	if peerIdentity == "" {
		return 0, ErrInvalidIdentity
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	return w.failures[peerIdentity], nil
}

// BondFor returns the bond of one identity.
func (w *BlePairingWarden) BondFor(peerIdentity string) (Bond, bool) {
	peerIdentity = strings.TrimSpace(peerIdentity)
	if peerIdentity == "" {
		return Bond{}, false
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	bond, ok := w.bonds[peerIdentity]
	return bond, ok
}

// BondCount reports the number of stored bonds.
func (w *BlePairingWarden) BondCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.bonds)
}

// ClearFailures resets the failure counter of one identity.
func (w *BlePairingWarden) ClearFailures(peerIdentity string) error {
	peerIdentity = strings.TrimSpace(peerIdentity)
	if peerIdentity == "" {
		return ErrInvalidIdentity
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.failures, peerIdentity)
	return nil
}

// Snapshot serialises the bonds, address index and failure counters.
func (w *BlePairingWarden) Snapshot() ([]byte, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	payload := snapshotPayload{
		Version:   snapshotVersion,
		NextSeq:   w.nextSeq,
		Bonds:     make([]Bond, 0, len(w.bonds)),
		Addresses: make([]snapshotAddress, 0, len(w.addresses)),
		Failures:  make([]snapshotFailure, 0, len(w.failures)),
	}
	for _, bond := range w.bonds {
		payload.Bonds = append(payload.Bonds, bond)
	}
	for address, peerIdentity := range w.addresses {
		payload.Addresses = append(payload.Addresses, snapshotAddress{
			Address:      address,
			PeerIdentity: peerIdentity,
		})
	}
	for peerIdentity, count := range w.failures {
		if count > 0 {
			payload.Failures = append(payload.Failures, snapshotFailure{
				PeerIdentity: peerIdentity,
				Count:        count,
			})
		}
	}
	sort.Slice(payload.Bonds, func(i, j int) bool {
		return payload.Bonds[i].PeerIdentity < payload.Bonds[j].PeerIdentity
	})
	sort.Slice(payload.Addresses, func(i, j int) bool {
		return payload.Addresses[i].Address < payload.Addresses[j].Address
	})
	sort.Slice(payload.Failures, func(i, j int) bool {
		return payload.Failures[i].PeerIdentity < payload.Failures[j].PeerIdentity
	})

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	if len(data) > w.cfg.MaxSnapshotBytes {
		return nil, ErrSnapshotTooLarge
	}
	return data, nil
}

// Restore replaces the warden state from a snapshot payload.
func (w *BlePairingWarden) Restore(data []byte) error {
	if len(data) > w.cfg.MaxSnapshotBytes {
		return ErrSnapshotTooLarge
	}

	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion {
		return ErrBadSnapshot
	}

	bonds := make(map[string]Bond, len(payload.Bonds))
	addresses := make(map[string]string, len(payload.Addresses))
	failures := make(map[string]int, len(payload.Failures))
	identityVersions := make(map[string]uint64, len(payload.Bonds))
	maxBondSeq := payload.NextSeq

	for _, bond := range payload.Bonds {
		if strings.TrimSpace(bond.PeerIdentity) == "" ||
			strings.TrimSpace(bond.Address) == "" ||
			!validMethod(bond.Method) ||
			bond.CreatedSeq == 0 ||
			(bond.MITM && bond.Method == MethodJustWorks) {
			return ErrBadSnapshot
		}
		if _, duplicate := bonds[bond.PeerIdentity]; duplicate {
			return ErrBadSnapshot
		}
		bonds[bond.PeerIdentity] = bond
		identityVersions[bond.PeerIdentity] = 1
		if bond.CreatedSeq > maxBondSeq {
			maxBondSeq = bond.CreatedSeq
		}
	}
	if len(bonds) > w.cfg.MaxBonds {
		return errors.Join(ErrBadSnapshot, ErrBondLimit)
	}
	if payload.NextSeq < maxBondSeq {
		return ErrBadSnapshot
	}

	for _, entry := range payload.Addresses {
		key := normalizeAddress(entry.Address)
		if key == "" {
			return ErrBadSnapshot
		}
		if _, ok := bonds[entry.PeerIdentity]; !ok {
			return ErrBadSnapshot
		}
		if _, duplicate := addresses[key]; duplicate {
			return ErrBadSnapshot
		}
		addresses[key] = entry.PeerIdentity
	}
	for peerIdentity, bond := range bonds {
		if addresses[normalizeAddress(bond.Address)] != peerIdentity {
			return ErrBadSnapshot
		}
	}

	for _, entry := range payload.Failures {
		if strings.TrimSpace(entry.PeerIdentity) == "" || entry.Count < 0 {
			return ErrBadSnapshot
		}
		if _, duplicate := failures[entry.PeerIdentity]; duplicate {
			return ErrBadSnapshot
		}
		if entry.Count > w.cfg.MaxFailures {
			return errors.Join(ErrBadSnapshot, ErrTooManyFailures)
		}
		if entry.Count > 0 {
			failures[entry.PeerIdentity] = entry.Count
		}
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	w.nextSeq = maxBondSeq
	w.sessions = make(map[string]pairingSession)
	w.bonds = bonds
	w.addresses = addresses
	w.failures = failures
	w.identityVersions = identityVersions
	return nil
}

func validMethod(method PairingMethod) bool {
	switch method {
	case MethodJustWorks, MethodPasskey, MethodNumericComparison, MethodOOB:
		return true
	default:
		return false
	}
}

func methodOffered(offered []PairingMethod, method PairingMethod) bool {
	for _, candidate := range offered {
		if candidate == method {
			return true
		}
	}
	return false
}

func isTerminal(state PairingState) bool {
	return state == PairingBonded || state == PairingFailed
}

func cloneSession(session PairingSession) PairingSession {
	session.Offered = append([]PairingMethod(nil), session.Offered...)
	return session
}

func (w *BlePairingWarden) newSessionIDLocked(seq uint64) string {
	suffix := make([]byte, 12)
	if _, err := rand.Read(suffix); err == nil {
		return fmt.Sprintf("pair-%d-%s", seq, hex.EncodeToString(suffix))
	}
	return fmt.Sprintf("pair-%d", seq)
}

func normalizeAddress(address string) string {
	return strings.ToUpper(strings.TrimSpace(address))
}

func bondAddressKeys(address, identityAddress string) []string {
	keys := make([]string, 0, 2)
	seen := make(map[string]struct{}, 2)
	for _, candidate := range []string{address, identityAddress} {
		key := normalizeAddress(candidate)
		if key == "" {
			continue
		}
		if _, duplicate := seen[key]; duplicate {
			continue
		}
		seen[key] = struct{}{}
		keys = append(keys, key)
	}
	return keys
}

func (w *BlePairingWarden) removeBondIndexLocked(peerIdentity string) {
	for key, owner := range w.addresses {
		if owner == peerIdentity {
			delete(w.addresses, key)
		}
	}
}

func (w *BlePairingWarden) resolveIdentityLocked(address string) (string, bool) {
	if peerIdentity, ok := w.addresses[normalizeAddress(address)]; ok {
		return peerIdentity, true
	}
	for _, candidate := range privacyIdentityCandidates(address) {
		if peerIdentity, ok := w.addresses[normalizeAddress(candidate)]; ok {
			return peerIdentity, true
		}
	}
	return "", false
}

func privacyIdentityCandidates(address string) []string {
	address = strings.TrimSpace(address)
	lower := strings.ToLower(address)
	prefixes := []string{"rpa:", "privacy:", "private:", "priv:", "resolvable:"}
	for _, prefix := range prefixes {
		if !strings.HasPrefix(lower, prefix) {
			continue
		}
		rest := strings.TrimSpace(address[len(prefix):])
		if rest == "" {
			return nil
		}
		candidates := []string{rest}
		for _, separator := range []string{"@", "|", "/"} {
			if parts := strings.Split(rest, separator); len(parts) > 1 {
				for i := 1; i < len(parts); i++ {
					candidates = append(candidates, strings.TrimSpace(parts[i]))
				}
			}
		}
		parts := strings.Split(rest, ":")
		for i := 1; i < len(parts); i++ {
			candidates = append(candidates, strings.Join(parts[i:], ":"))
		}
		return candidates
	}
	return nil
}
