package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidConfig   = errors.New("invalid prober config")
	ErrInvalidProfile  = errors.New("invalid cipher profile")
	ErrDuplicateTarget = errors.New("target already loaded")
	ErrUnknownTarget   = errors.New("target not loaded")
	ErrTargetLimit     = errors.New("target limit exceeded")
	ErrNotProbing      = errors.New("target not in probing state")
	ErrProbeBudget     = errors.New("probe budget exhausted")
	ErrInvalidBlock    = errors.New("block index out of range")
	ErrInvalidBudget   = errors.New("invalid probe budget")
	ErrBadSnapshot     = errors.New("malformed snapshot payload")
)

// Target states, advanced by AddBaseline, ProbeByte and Confirm.
const (
	OracleSampling  = "sampling"
	OracleProbing   = "probing"
	OracleConfirmed = "confirmed"
	OracleExcluded  = "excluded"
)

// Response classes reported by ClassifyResponse.
const (
	ClassOK      = "ok"
	ClassPadding = "padding_error"
	ClassDecrypt = "decrypt_error"
	ClassBlocked = "blocked"
	ClassCache   = "cache_hit"
	ClassUnknown = "unknown"
)

const (
	snapshotVersion = 1

	reasonConfirmed       = "reproducible_difference"
	reasonNotReproducible = "not_reproducible"
	reasonNoDifference    = "no_difference"
	reasonInsufficient    = "insufficient_evidence"
)

// ProberConfig carries the hard limits of one prober.
type ProberConfig struct {
	MaxProbesPerTarget int
	MaxTargets         int
	MaxEvidence        int
	BaselineSamples    int
}

// CipherProfile is the loaded shape of one target ciphertext.
type CipherProfile struct {
	Target     string
	Entry      string
	BlockSize  int
	Ciphertext []byte
}

// Response is one observed response of a target entry.
type Response struct {
	Status   int
	Body     string
	ViaCache bool
}

// ProbeResult is the outcome of one single byte probe.
type ProbeResult struct {
	Class   string
	Counted bool
	Trial   int
}

// Baseline is the sampled normal behaviour of one target entry.
type Baseline struct {
	Target  string
	Class   string
	Samples int
}

// ConfirmResult is the conclusion of one confirmation pass.
type ConfirmResult struct {
	State     string
	Confirmed bool
	Guesses   []int
	Reason    string
}

// EvidenceEntry is one recorded probe trial.
type EvidenceEntry struct {
	Target string
	Entry  string
	Block  int
	Guess  int
	Class  string
	Trial  int
}

type targetState struct {
	profile          CipherProfile
	baseline         Baseline
	baselineRequired int
	baselineCounts   map[string]int

	evidence    []EvidenceEntry
	probesUsed  int
	probeBudget int

	state   string
	confirm ConfirmResult
}

// PaddingOracleProber keeps loaded profiles, baselines, probe evidence and the
// per target conclusions.
type PaddingOracleProber struct {
	cfg    ProberConfig
	cfgErr error

	mu            sync.RWMutex
	targets       map[string]*targetState
	order         []string
	totalEvidence int
}

// NewPaddingOracleProber builds an empty prober with the given limits.
func NewPaddingOracleProber(cfg ProberConfig) *PaddingOracleProber {
	p := &PaddingOracleProber{
		cfg:     cfg,
		targets: make(map[string]*targetState),
	}
	if cfg.MaxProbesPerTarget <= 0 || cfg.MaxTargets <= 0 ||
		cfg.MaxEvidence <= 0 || cfg.BaselineSamples <= 0 {
		p.cfgErr = ErrInvalidConfig
	}
	return p
}

// LoadProfile records the ciphertext shape of one target.
func (p *PaddingOracleProber) LoadProfile(prof CipherProfile) error {
	if p.cfgErr != nil {
		return p.cfgErr
	}

	prof, err := normalizeProfile(prof)
	if err != nil {
		return err
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if _, exists := p.targets[prof.Target]; exists {
		return ErrDuplicateTarget
	}
	if len(p.targets) >= p.cfg.MaxTargets {
		return ErrTargetLimit
	}

	state := &targetState{
		profile:          prof,
		baseline:         Baseline{Target: prof.Target},
		baselineRequired: p.cfg.BaselineSamples,
		baselineCounts:   make(map[string]int),
		probeBudget:      p.cfg.MaxProbesPerTarget,
		state:            OracleSampling,
	}
	p.targets[prof.Target] = state
	p.order = append(p.order, prof.Target)
	return nil
}

// AddBaseline records one normal response sample of a target.
func (p *PaddingOracleProber) AddBaseline(target string, r Response) error {
	if p.cfgErr != nil {
		return p.cfgErr
	}
	target = strings.TrimSpace(target)

	p.mu.Lock()
	defer p.mu.Unlock()

	t := p.targets[target]
	if t == nil {
		return ErrUnknownTarget
	}
	if t.state != OracleSampling {
		return nil
	}

	class := p.ClassifyResponse(r)
	// A cache hit is an observation of the cache, not of the target's normal
	// crypto path, so it cannot establish the comparison baseline.
	if class == ClassCache {
		return nil
	}

	t.baselineCounts[class]++
	t.baseline.Samples++
	if t.baseline.Samples >= t.baselineRequired {
		t.baseline.Class = majorityClass(t.baselineCounts)
		t.state = OracleProbing
	}
	return nil
}

// ProbeByte records one single byte probe and its observed response.
func (p *PaddingOracleProber) ProbeByte(target string, block int, guess byte, r Response) (ProbeResult, error) {
	if p.cfgErr != nil {
		return ProbeResult{}, p.cfgErr
	}
	target = strings.TrimSpace(target)

	p.mu.Lock()
	defer p.mu.Unlock()

	t := p.targets[target]
	if t == nil {
		return ProbeResult{}, ErrUnknownTarget
	}
	if t.state != OracleProbing {
		return ProbeResult{}, ErrNotProbing
	}

	blocks := len(t.profile.Ciphertext) / t.profile.BlockSize
	if block < 0 || block >= blocks {
		return ProbeResult{}, ErrInvalidBlock
	}
	if t.probesUsed >= t.probeBudget || p.totalEvidence >= p.cfg.MaxEvidence {
		return ProbeResult{}, ErrProbeBudget
	}

	class := p.ClassifyResponse(r)
	if class == ClassCache {
		return ProbeResult{Class: ClassCache, Counted: false}, nil
	}

	// The counter and the evidence number are advanced while holding the same
	// lock, so concurrent probes cannot reuse a trial number or omit an entry.
	t.probesUsed++
	trial := t.probesUsed
	t.evidence = append(t.evidence, EvidenceEntry{
		Target: t.profile.Target,
		Entry:  t.profile.Entry,
		Block:  block,
		Guess:  int(guess),
		Class:  class,
		Trial:  trial,
	})
	p.totalEvidence++

	return ProbeResult{Class: class, Counted: true, Trial: trial}, nil
}

// ClassifyResponse maps one observed response to a response class.
func (p *PaddingOracleProber) ClassifyResponse(r Response) string {
	if r.ViaCache {
		return ClassCache
	}

	body := strings.ToLower(r.Body)
	switch {
	case containsAny(body, "padding", "pad error", "pkcs"):
		return ClassPadding
	case containsAny(body, "decrypt", "decryption", "unpad", "bad cipher", "ciphertext"):
		return ClassDecrypt
	case containsAny(body, "blocked", "forbidden", "access denied", "denied", "waf", "rate limit"):
		return ClassBlocked
	}

	switch {
	case r.Status >= 200 && r.Status < 300:
		return ClassOK
	case r.Status == 401 || r.Status == 403 || r.Status == 407 ||
		r.Status == 429 || r.Status == 451:
		return ClassBlocked
	case r.Status >= 500 && r.Status < 600:
		return ClassDecrypt
	default:
		return ClassUnknown
	}
}

// Confirm decides whether the evidence supports a real oracle.
func (p *PaddingOracleProber) Confirm(target string) (ConfirmResult, error) {
	if p.cfgErr != nil {
		return ConfirmResult{}, p.cfgErr
	}
	target = strings.TrimSpace(target)

	p.mu.Lock()
	defer p.mu.Unlock()

	t := p.targets[target]
	if t == nil {
		return ConfirmResult{}, ErrUnknownTarget
	}
	if t.state == OracleSampling {
		return ConfirmResult{}, ErrNotProbing
	}
	if t.state == OracleConfirmed || t.state == OracleExcluded {
		return cloneConfirm(t.confirm), nil
	}

	type probeKey struct {
		block int
		guess int
	}
	classes := make(map[probeKey]map[string]int)
	hasDifference := false
	for _, entry := range t.evidence {
		if entry.Class == ClassCache || entry.Class == t.baseline.Class {
			continue
		}
		hasDifference = true
		key := probeKey{block: entry.Block, guess: entry.Guess}
		if classes[key] == nil {
			classes[key] = make(map[string]int)
		}
		classes[key][entry.Class]++
	}

	guessSet := make(map[int]struct{})
	for key, byClass := range classes {
		for class, count := range byClass {
			if count >= 2 && class != t.baseline.Class {
				guessSet[key.guess] = struct{}{}
			}
		}
	}
	if len(guessSet) > 0 {
		guesses := make([]int, 0, len(guessSet))
		for guess := range guessSet {
			guesses = append(guesses, guess)
		}
		sort.Ints(guesses)
		result := ConfirmResult{
			State:     OracleConfirmed,
			Confirmed: true,
			Guesses:   guesses,
			Reason:    reasonConfirmed,
		}
		t.state = OracleConfirmed
		t.confirm = cloneConfirm(result)
		return result, nil
	}

	if hasDifference {
		result := ConfirmResult{
			State:  OracleProbing,
			Reason: reasonNotReproducible,
		}
		t.confirm = cloneConfirm(result)
		return result, nil
	}

	if t.probesUsed >= t.probeBudget {
		result := ConfirmResult{
			State:  OracleProbing,
			Reason: reasonInsufficient,
		}
		t.confirm = cloneConfirm(result)
		return result, nil
	}

	result := ConfirmResult{
		State:  OracleExcluded,
		Reason: reasonNoDifference,
	}
	t.state = OracleExcluded
	t.confirm = cloneConfirm(result)
	return result, nil
}

// Evidence lists the recorded probe trials in probe order.
func (p *PaddingOracleProber) Evidence(target string) []EvidenceEntry {
	target = strings.TrimSpace(target)

	p.mu.RLock()
	defer p.mu.RUnlock()

	t := p.targets[target]
	if t == nil {
		return nil
	}
	evidence := append([]EvidenceEntry(nil), t.evidence...)
	sort.SliceStable(evidence, func(i, j int) bool {
		return evidence[i].Trial < evidence[j].Trial
	})
	return evidence
}

// SetBudget replaces the probe budget of one target.
func (p *PaddingOracleProber) SetBudget(target string, max int) error {
	if p.cfgErr != nil {
		return p.cfgErr
	}
	target = strings.TrimSpace(target)

	p.mu.Lock()
	defer p.mu.Unlock()

	t := p.targets[target]
	if t == nil {
		return ErrUnknownTarget
	}
	if max <= 0 {
		return ErrInvalidBudget
	}
	t.probeBudget = max
	return nil
}

// State reports the current state of one target.
func (p *PaddingOracleProber) State(target string) string {
	target = strings.TrimSpace(target)

	p.mu.RLock()
	defer p.mu.RUnlock()

	t := p.targets[target]
	if t == nil {
		return ""
	}
	return t.state
}

type persistedTarget struct {
	Profile          CipherProfile   `json:"profile"`
	Baseline         Baseline        `json:"baseline"`
	BaselineRequired int             `json:"baseline_required"`
	BaselineCounts   map[string]int  `json:"baseline_counts,omitempty"`
	Evidence         []EvidenceEntry `json:"evidence"`
	ProbesUsed       int             `json:"probes_used"`
	ProbeBudget      int             `json:"probe_budget"`
	State            string          `json:"state"`
	Confirm          ConfirmResult   `json:"confirm"`
}

type persistedSnapshot struct {
	Targets []persistedTarget `json:"targets"`
}

type snapshotEnvelope struct {
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	State    json.RawMessage `json:"state"`
}

// Snapshot serialises profiles, baselines, evidence and conclusions.
func (p *PaddingOracleProber) Snapshot() ([]byte, error) {
	if p.cfgErr != nil {
		return nil, p.cfgErr
	}

	p.mu.RLock()
	defer p.mu.RUnlock()

	snapshot := persistedSnapshot{Targets: make([]persistedTarget, 0, len(p.targets))}
	seen := make(map[string]struct{}, len(p.targets))
	appendTarget := func(name string) {
		t := p.targets[name]
		if t == nil {
			return
		}
		seen[name] = struct{}{}
		counts := make(map[string]int, len(t.baselineCounts))
		for class, count := range t.baselineCounts {
			counts[class] = count
		}
		snapshot.Targets = append(snapshot.Targets, persistedTarget{
			Profile:          cloneProfile(t.profile),
			Baseline:         t.baseline,
			BaselineRequired: t.baselineRequired,
			BaselineCounts:   counts,
			Evidence:         append([]EvidenceEntry(nil), t.evidence...),
			ProbesUsed:       t.probesUsed,
			ProbeBudget:      t.probeBudget,
			State:            t.state,
			Confirm:          cloneConfirm(t.confirm),
		})
	}
	for _, name := range p.order {
		appendTarget(name)
	}
	remaining := make([]string, 0)
	for name := range p.targets {
		if _, ok := seen[name]; !ok {
			remaining = append(remaining, name)
		}
	}
	sort.Strings(remaining)
	for _, name := range remaining {
		appendTarget(name)
	}

	state, err := json.Marshal(snapshot)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(state)
	return json.Marshal(snapshotEnvelope{
		Version:  snapshotVersion,
		Checksum: hex.EncodeToString(sum[:]),
		State:    state,
	})
}

// Restore replaces the prober state from a snapshot payload.
func (p *PaddingOracleProber) Restore(data []byte) error {
	if p.cfgErr != nil {
		return p.cfgErr
	}
	if len(data) == 0 {
		return ErrBadSnapshot
	}

	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil ||
		envelope.Version != snapshotVersion || len(envelope.State) == 0 {
		return ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.State)
	if envelope.Checksum != hex.EncodeToString(sum[:]) {
		return ErrBadSnapshot
	}

	var snapshot persistedSnapshot
	if err := json.Unmarshal(envelope.State, &snapshot); err != nil {
		return ErrBadSnapshot
	}

	targets := make(map[string]*targetState, len(snapshot.Targets))
	order := make([]string, 0, len(snapshot.Targets))
	totalEvidence := 0
	for _, saved := range snapshot.Targets {
		t, err := restoreTarget(saved)
		if err != nil {
			return ErrBadSnapshot
		}
		if _, duplicate := targets[t.profile.Target]; duplicate {
			return ErrBadSnapshot
		}
		targets[t.profile.Target] = t
		order = append(order, t.profile.Target)
		totalEvidence += len(t.evidence)
	}

	p.mu.Lock()
	p.targets = targets
	p.order = order
	p.totalEvidence = totalEvidence
	p.mu.Unlock()
	return nil
}

// PurgeTarget drops every record of one target.
func (p *PaddingOracleProber) PurgeTarget(target string) int {
	target = strings.TrimSpace(target)

	p.mu.Lock()
	defer p.mu.Unlock()

	t := p.targets[target]
	if t == nil {
		return 0
	}
	removed := len(t.evidence)
	delete(p.targets, target)
	for i, name := range p.order {
		if name == target {
			p.order = append(p.order[:i], p.order[i+1:]...)
			break
		}
	}
	p.totalEvidence -= removed
	if p.totalEvidence < 0 {
		p.totalEvidence = 0
	}
	return removed
}

func normalizeProfile(prof CipherProfile) (CipherProfile, error) {
	prof.Target = strings.TrimSpace(prof.Target)
	prof.Entry = strings.TrimSpace(prof.Entry)
	if prof.Target == "" || prof.Entry == "" {
		return CipherProfile{}, ErrInvalidProfile
	}
	if prof.BlockSize != 8 && prof.BlockSize != 16 {
		return CipherProfile{}, ErrInvalidProfile
	}
	if len(prof.Ciphertext) == 0 || len(prof.Ciphertext)%prof.BlockSize != 0 {
		return CipherProfile{}, ErrInvalidProfile
	}
	prof.Ciphertext = append([]byte(nil), prof.Ciphertext...)
	return prof, nil
}

func restoreTarget(saved persistedTarget) (*targetState, error) {
	profile, err := normalizeProfile(saved.Profile)
	if err != nil {
		return nil, err
	}
	if saved.BaselineRequired <= 0 || saved.Baseline.Samples < 0 ||
		saved.Baseline.Samples > saved.BaselineRequired {
		return nil, ErrBadSnapshot
	}
	if saved.Baseline.Target != "" && saved.Baseline.Target != profile.Target {
		return nil, ErrBadSnapshot
	}
	if !validState(saved.State) {
		return nil, ErrBadSnapshot
	}

	counts := make(map[string]int, len(saved.BaselineCounts))
	countTotal := 0
	for class, count := range saved.BaselineCounts {
		if !validClass(class) || class == ClassCache || count <= 0 {
			return nil, ErrBadSnapshot
		}
		counts[class] = count
		countTotal += count
	}
	if len(saved.BaselineCounts) == 0 && saved.Baseline.Samples > 0 && validClass(saved.Baseline.Class) {
		counts[saved.Baseline.Class] = saved.Baseline.Samples
		countTotal = saved.Baseline.Samples
	}
	if countTotal != saved.Baseline.Samples {
		return nil, ErrBadSnapshot
	}
	if saved.Baseline.Class != "" && !validClass(saved.Baseline.Class) {
		return nil, ErrBadSnapshot
	}
	if saved.State == OracleSampling {
		if saved.Baseline.Samples >= saved.BaselineRequired || len(saved.Evidence) != 0 || saved.ProbesUsed != 0 {
			return nil, ErrBadSnapshot
		}
	} else {
		if saved.Baseline.Samples < saved.BaselineRequired || saved.Baseline.Class == "" {
			return nil, ErrBadSnapshot
		}
	}
	if saved.ProbeBudget <= 0 || saved.ProbesUsed < 0 || saved.ProbesUsed != len(saved.Evidence) {
		return nil, ErrBadSnapshot
	}

	blocks := len(profile.Ciphertext) / profile.BlockSize
	evidence := append([]EvidenceEntry(nil), saved.Evidence...)
	for i, entry := range evidence {
		if entry.Target != profile.Target || entry.Entry != profile.Entry ||
			entry.Block < 0 || entry.Block >= blocks ||
			entry.Guess < 0 || entry.Guess > 255 ||
			!validClass(entry.Class) || entry.Class == ClassCache ||
			entry.Trial != i+1 {
			return nil, ErrBadSnapshot
		}
	}

	confirm := cloneConfirm(saved.Confirm)
	if confirm.State != "" && confirm.State != saved.State {
		return nil, ErrBadSnapshot
	}
	if saved.State == OracleConfirmed && !confirm.Confirmed {
		return nil, ErrBadSnapshot
	}
	if saved.State == OracleExcluded && confirm.Confirmed {
		return nil, ErrBadSnapshot
	}

	return &targetState{
		profile:          profile,
		baseline:         saved.Baseline,
		baselineRequired: saved.BaselineRequired,
		baselineCounts:   counts,
		evidence:         evidence,
		probesUsed:       saved.ProbesUsed,
		probeBudget:      saved.ProbeBudget,
		state:            saved.State,
		confirm:          confirm,
	}, nil
}

func majorityClass(counts map[string]int) string {
	best := ""
	bestCount := -1
	for class, count := range counts {
		if count > bestCount || (count == bestCount && class < best) {
			best = class
			bestCount = count
		}
	}
	return best
}

func validState(state string) bool {
	switch state {
	case OracleSampling, OracleProbing, OracleConfirmed, OracleExcluded:
		return true
	default:
		return false
	}
}

func validClass(class string) bool {
	switch class {
	case ClassOK, ClassPadding, ClassDecrypt, ClassBlocked, ClassCache, ClassUnknown:
		return true
	default:
		return false
	}
}

func containsAny(haystack string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(haystack, needle) {
			return true
		}
	}
	return false
}

func cloneProfile(profile CipherProfile) CipherProfile {
	profile.Ciphertext = append([]byte(nil), profile.Ciphertext...)
	return profile
}

func cloneConfirm(result ConfirmResult) ConfirmResult {
	result.Guesses = append([]int(nil), result.Guesses...)
	return result
}
