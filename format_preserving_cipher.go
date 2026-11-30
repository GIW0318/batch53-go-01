package task

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash"
	"math/big"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

var (
	ErrInvalidAlphabet    = errors.New("invalid alphabet")
	ErrAlphabetExists     = errors.New("alphabet already registered")
	ErrAlphabetNotFound   = errors.New("alphabet not found")
	ErrAlphabetLimit      = errors.New("alphabet limit reached")
	ErrInvalidInput       = errors.New("input outside alphabet")
	ErrLengthOutOfRange   = errors.New("input length out of range")
	ErrDomainTooSmall     = errors.New("domain size below minimum")
	ErrGenerationLimit    = errors.New("key generation limit reached")
	ErrInvalidTweak       = errors.New("invalid tweak")
	ErrCiphertextNotFound = errors.New("ciphertext record not found")
	ErrSnapshotTooLarge   = errors.New("snapshot exceeds size limit")
	ErrBadSnapshot        = errors.New("malformed snapshot payload")
)

const (
	fpcMagic          = "FPC1"
	fpcMasterKeySize  = 32
	fpcFeistelRounds  = 10
	fpcRoundDomain    = "fpc-round-v1"
	fpcGenerationKey  = "fpc-generation-key-v1"
	fpcPlaintextKey   = "fpc-plaintext-record-v1"
	fpcSnapshotPrefix = 4 + 8
)

// CipherConfig bounds the alphabets, key generations and snapshot size. A
// zero value disables the corresponding limit.
type CipherConfig struct {
	MaxAlphabets     int
	MinDomainSize    int
	MinLength        int
	MaxLength        int
	MaxGenerations   int
	MaxSnapshotBytes int
}

// AlphabetVersion is one immutable revision of a registered alphabet.
type AlphabetVersion struct {
	Name    string
	Chars   string
	Version int
}

// Tweak scopes the deterministic transform of one tenant.
type Tweak struct {
	Tenant string
	Value  string
}

// CipherRecord describes how one ciphertext was produced.
type CipherRecord struct {
	Ciphertext      string
	Alphabet        string
	AlphabetVersion int
	Generation      int
	Tenant          string
	Tweak           string
}

type alphabetState struct {
	versions []AlphabetVersion
}

type cipherRecordState struct {
	record      CipherRecord
	salt        uint64
	plainDigest []byte
}

type cipherContext struct {
	alphabet   string
	version    int
	generation int
	tenant     string
	tweak      string
	salt       uint64
}

// FormatPreservingCipher encrypts identifiers while keeping their length and
// character set.
type FormatPreservingCipher struct {
	cfg CipherConfig

	mu         sync.Mutex
	masterKey  []byte
	alphabets  map[string]*alphabetState
	generation int
	tweaks     map[string]string
	records    map[string]cipherRecordState
}

// NewFormatPreservingCipher builds an empty cipher with the given bounds.
func NewFormatPreservingCipher(cfg CipherConfig) *FormatPreservingCipher {
	masterKey := make([]byte, fpcMasterKeySize)
	if _, err := rand.Read(masterKey); err != nil {
		// crypto/rand failures are extraordinarily rare. Keep construction
		// total so callers still get a usable deterministic fallback key.
		sum := sha256.Sum256([]byte("format-preserving-cipher-fallback-master-key"))
		copy(masterKey, sum[:])
	}
	return &FormatPreservingCipher{
		cfg:        cfg,
		masterKey:  masterKey,
		alphabets:  make(map[string]*alphabetState),
		generation: 1,
		tweaks:     make(map[string]string),
		records:    make(map[string]cipherRecordState),
	}
}

// RegisterAlphabet adds the first revision of one alphabet.
func (c *FormatPreservingCipher) RegisterAlphabet(name, chars string) error {
	if !validName(name) {
		return ErrInvalidAlphabet
	}
	runes, err := validateCharacters(chars, 2)
	if err != nil {
		return err
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if _, exists := c.alphabets[name]; exists {
		return ErrAlphabetExists
	}
	if c.cfg.MaxAlphabets > 0 && len(c.alphabets) >= c.cfg.MaxAlphabets {
		return ErrAlphabetLimit
	}

	version := AlphabetVersion{Name: name, Chars: string(runes), Version: 1}
	c.alphabets[name] = &alphabetState{versions: []AlphabetVersion{version}}
	return nil
}

// ExtendAlphabet appends characters and creates a new alphabet revision.
func (c *FormatPreservingCipher) ExtendAlphabet(name, chars string) error {
	if !utf8.ValidString(chars) {
		return ErrInvalidAlphabet
	}
	added := []rune(chars)
	if len(added) == 0 {
		return ErrInvalidAlphabet
	}
	seen := make(map[rune]struct{}, len(added))
	for _, r := range added {
		if unicode.IsSpace(r) {
			return ErrInvalidAlphabet
		}
		if _, duplicate := seen[r]; duplicate {
			return ErrInvalidAlphabet
		}
		seen[r] = struct{}{}
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	alphabet, ok := c.alphabets[name]
	if !ok {
		return ErrAlphabetNotFound
	}
	current := alphabet.versions[len(alphabet.versions)-1]
	existing := make(map[rune]struct{}, utf8.RuneCountInString(current.Chars))
	for _, r := range current.Chars {
		existing[r] = struct{}{}
	}
	for _, r := range added {
		if _, duplicate := existing[r]; duplicate {
			return ErrInvalidAlphabet
		}
	}

	next := AlphabetVersion{
		Name:    name,
		Chars:   current.Chars + string(added),
		Version: current.Version + 1,
	}
	alphabet.versions = append(alphabet.versions, next)
	return nil
}

// DomainSize reports the value space of an alphabet for one input length.
func (c *FormatPreservingCipher) DomainSize(name string, length int) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	alphabet, ok := c.alphabets[name]
	if !ok {
		return 0, ErrAlphabetNotFound
	}
	if length <= 0 {
		return 0, ErrInvalidInput
	}
	current := alphabet.versions[len(alphabet.versions)-1]
	return checkedDomainSize(utf8.RuneCountInString(current.Chars), length)
}

// Encrypt transforms plaintext into a ciphertext of the same length.
func (c *FormatPreservingCipher) Encrypt(alphabetName, plaintext string, tweak Tweak) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	alphabet, ok := c.alphabets[alphabetName]
	if !ok {
		return "", ErrAlphabetNotFound
	}
	effectiveTweak, err := normalizeTweak(tweak)
	if err != nil {
		return "", err
	}
	current := alphabet.versions[len(alphabet.versions)-1]
	if !utf8.ValidString(plaintext) {
		return "", ErrInvalidInput
	}
	inputRunes := []rune(plaintext)
	if err := c.validateLength(len(inputRunes)); err != nil {
		return "", err
	}
	if err := c.validateDomain(len(inputRunes), len([]rune(current.Chars))); err != nil {
		return "", err
	}
	digits, _, err := parseInput(plaintext, current.Chars)
	if err != nil {
		return "", err
	}

	if effectiveTweak.Value == "" {
		effectiveTweak.Value = c.tweaks[effectiveTweak.Tenant]
	}
	ctx := cipherContext{
		alphabet:   current.Name,
		version:    current.Version,
		generation: c.generation,
		tenant:     effectiveTweak.Tenant,
		tweak:      effectiveTweak.Value,
	}
	digest := c.plaintextDigest(ctx, digits)
	alphabetRunes := []rune(current.Chars)
	for salt := uint64(0); ; salt++ {
		if salt > uint64(len(c.records))+1024 {
			return "", ErrDomainTooSmall
		}
		trialContext := ctx
		trialContext.salt = salt
		produced := c.encryptDigits(digits, trialContext)
		producedRunes := make([]rune, len(produced))
		for i, digit := range produced {
			producedRunes[i] = alphabetRunes[digit]
		}
		candidate := string(producedRunes)
		record, exists := c.records[candidate]
		if !exists {
			c.records[candidate] = cipherRecordState{
				record: CipherRecord{
					Ciphertext:      candidate,
					Alphabet:        ctx.alphabet,
					AlphabetVersion: ctx.version,
					Generation:      ctx.generation,
					Tenant:          ctx.tenant,
					Tweak:           ctx.tweak,
				},
				salt:        salt,
				plainDigest: append([]byte(nil), digest...),
			}
			return candidate, nil
		}
		if record.record.sameContext(trialContext) && bytes.Equal(record.plainDigest, digest) {
			return candidate, nil
		}
	}
}

// Decrypt restores the plaintext of a ciphertext produced by this cipher.
func (c *FormatPreservingCipher) Decrypt(alphabetName, ciphertext string, tweak Tweak) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if _, ok := c.alphabets[alphabetName]; !ok {
		return "", ErrAlphabetNotFound
	}
	stored, ok := c.records[ciphertext]
	if !ok {
		return "", ErrCiphertextNotFound
	}
	record := stored.record
	if record.Alphabet != alphabetName {
		return "", ErrInvalidInput
	}
	alphabet, ok := c.alphabets[record.Alphabet]
	if !ok || record.AlphabetVersion < 1 || record.AlphabetVersion > len(alphabet.versions) {
		return "", ErrCiphertextNotFound
	}
	version := alphabet.versions[record.AlphabetVersion-1]
	if !utf8.ValidString(ciphertext) {
		return "", ErrInvalidInput
	}
	inputRunes := []rune(ciphertext)
	if err := c.validateLength(len(inputRunes)); err != nil {
		return "", err
	}
	if err := c.validateDomain(len(inputRunes), len([]rune(version.Chars))); err != nil {
		return "", err
	}
	digits, _, err := parseInput(ciphertext, version.Chars)
	if err != nil {
		return "", err
	}

	ctx := cipherContext{
		alphabet:   record.Alphabet,
		version:    record.AlphabetVersion,
		generation: record.Generation,
		tenant:     record.Tenant,
		tweak:      record.Tweak,
		salt:       stored.salt,
	}
	plaintextDigits := c.decryptDigits(digits, ctx)
	alphabetRunes := []rune(version.Chars)
	plaintext := make([]rune, len(plaintextDigits))
	for i, digit := range plaintextDigits {
		plaintext[i] = alphabetRunes[digit]
	}
	return string(plaintext), nil
}

// RotateKey advances the active key generation.
func (c *FormatPreservingCipher) RotateKey() (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.cfg.MaxGenerations > 0 && c.generation >= c.cfg.MaxGenerations {
		return c.generation, ErrGenerationLimit
	}
	c.generation++
	return c.generation, nil
}

// SetTweak replaces the default tweak value of one tenant.
func (c *FormatPreservingCipher) SetTweak(tenant, value string) error {
	if !validName(tenant) || !utf8.ValidString(value) {
		return ErrInvalidTweak
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.tweaks[tenant] = value
	return nil
}

// KeyGeneration reports the active key generation.
func (c *FormatPreservingCipher) KeyGeneration() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generation
}

// CipherRecordFor returns the production record of one ciphertext.
func (c *FormatPreservingCipher) CipherRecordFor(ciphertext string) (CipherRecord, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	record, ok := c.records[ciphertext]
	if !ok {
		return CipherRecord{}, false
	}
	return record.record, true
}

type snapshotAlphabet struct {
	Name     string            `json:"name"`
	Versions []AlphabetVersion `json:"versions"`
}

type snapshotTweak struct {
	Tenant string `json:"tenant"`
	Value  string `json:"value"`
}

type snapshotRecord struct {
	Record      CipherRecord `json:"record"`
	Salt        uint64       `json:"salt"`
	PlainDigest []byte       `json:"plain_digest"`
}

type snapshotState struct {
	MasterKey  []byte             `json:"master_key"`
	Generation int                `json:"generation"`
	Alphabets  []snapshotAlphabet `json:"alphabets"`
	Tweaks     []snapshotTweak    `json:"tweaks"`
	Records    []snapshotRecord   `json:"records"`
}

// Snapshot serialises alphabets, tweak defaults and ciphertext records.
func (c *FormatPreservingCipher) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	state := snapshotState{
		MasterKey:  append([]byte(nil), c.masterKey...),
		Generation: c.generation,
	}
	for name, alphabet := range c.alphabets {
		versions := append([]AlphabetVersion(nil), alphabet.versions...)
		state.Alphabets = append(state.Alphabets, snapshotAlphabet{Name: name, Versions: versions})
	}
	sort.Slice(state.Alphabets, func(i, j int) bool {
		return state.Alphabets[i].Name < state.Alphabets[j].Name
	})
	for tenant, value := range c.tweaks {
		state.Tweaks = append(state.Tweaks, snapshotTweak{Tenant: tenant, Value: value})
	}
	sort.Slice(state.Tweaks, func(i, j int) bool {
		return state.Tweaks[i].Tenant < state.Tweaks[j].Tenant
	})
	for _, record := range c.records {
		state.Records = append(state.Records, snapshotRecord{
			Record:      record.record,
			Salt:        record.salt,
			PlainDigest: append([]byte(nil), record.plainDigest...),
		})
	}
	sort.Slice(state.Records, func(i, j int) bool {
		return state.Records[i].Record.Ciphertext < state.Records[j].Record.Ciphertext
	})

	payload, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	total := fpcSnapshotPrefix + len(payload) + sha256.Size
	if c.cfg.MaxSnapshotBytes > 0 && total > c.cfg.MaxSnapshotBytes {
		return nil, ErrSnapshotTooLarge
	}

	data := make([]byte, total)
	copy(data[:4], []byte(fpcMagic))
	binary.BigEndian.PutUint64(data[4:12], uint64(len(payload)))
	copy(data[12:12+len(payload)], payload)
	digest := sha256.Sum256(data[:12+len(payload)])
	copy(data[12+len(payload):], digest[:])
	return data, nil
}

// Restore replaces the cipher state from a snapshot payload.
func (c *FormatPreservingCipher) Restore(data []byte) error {
	if c.cfg.MaxSnapshotBytes > 0 && len(data) > c.cfg.MaxSnapshotBytes {
		return ErrSnapshotTooLarge
	}
	if len(data) < fpcSnapshotPrefix+sha256.Size {
		return ErrBadSnapshot
	}
	if string(data[:4]) != fpcMagic {
		return ErrBadSnapshot
	}
	payloadLength := binary.BigEndian.Uint64(data[4:12])
	if payloadLength > uint64(len(data)-fpcSnapshotPrefix-sha256.Size) {
		return ErrBadSnapshot
	}
	payloadEnd := fpcSnapshotPrefix + int(payloadLength)
	if payloadEnd+sha256.Size != len(data) {
		return ErrBadSnapshot
	}
	wantDigest := sha256.Sum256(data[:payloadEnd])
	if !hmac.Equal(wantDigest[:], data[payloadEnd:]) {
		return ErrBadSnapshot
	}

	var state snapshotState
	if err := json.Unmarshal(data[fpcSnapshotPrefix:payloadEnd], &state); err != nil {
		return ErrBadSnapshot
	}
	alphabets, generation, tweaks, records, err := c.validateSnapshot(state)
	if err != nil {
		return err
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	c.masterKey = append([]byte(nil), state.MasterKey...)
	c.alphabets = alphabets
	c.generation = generation
	c.tweaks = tweaks
	c.records = records
	return nil
}

func (c *FormatPreservingCipher) validateSnapshot(state snapshotState) (map[string]*alphabetState, int, map[string]string, map[string]cipherRecordState, error) {
	if len(state.MasterKey) != fpcMasterKeySize {
		return nil, 0, nil, nil, ErrBadSnapshot
	}
	if state.Generation < 1 {
		return nil, 0, nil, nil, ErrBadSnapshot
	}
	if c.cfg.MaxGenerations > 0 && state.Generation > c.cfg.MaxGenerations {
		return nil, 0, nil, nil, ErrGenerationLimit
	}
	if c.cfg.MaxAlphabets > 0 && len(state.Alphabets) > c.cfg.MaxAlphabets {
		return nil, 0, nil, nil, ErrAlphabetLimit
	}

	alphabets := make(map[string]*alphabetState, len(state.Alphabets))
	versionsByName := make(map[string][]AlphabetVersion, len(state.Alphabets))
	for _, saved := range state.Alphabets {
		if _, duplicate := alphabets[saved.Name]; duplicate || !validName(saved.Name) || len(saved.Versions) == 0 {
			return nil, 0, nil, nil, ErrBadSnapshot
		}
		versions := make([]AlphabetVersion, len(saved.Versions))
		previous := ""
		for i, savedVersion := range saved.Versions {
			if savedVersion.Name != saved.Name || savedVersion.Version != i+1 {
				return nil, 0, nil, nil, ErrBadSnapshot
			}
			minCharacters := 1
			if i == 0 {
				minCharacters = 2
			}
			runes, err := validateCharacters(savedVersion.Chars, minCharacters)
			if err != nil {
				return nil, 0, nil, nil, ErrBadSnapshot
			}
			if i > 0 {
				if !strings.HasPrefix(savedVersion.Chars, previous) || len(runes) <= utf8.RuneCountInString(previous) {
					return nil, 0, nil, nil, ErrBadSnapshot
				}
			}
			versions[i] = AlphabetVersion{Name: saved.Name, Chars: string(runes), Version: i + 1}
			previous = string(runes)
		}
		alphabets[saved.Name] = &alphabetState{versions: versions}
		versionsByName[saved.Name] = versions
	}

	tweaks := make(map[string]string, len(state.Tweaks))
	for _, saved := range state.Tweaks {
		if !validName(saved.Tenant) || !utf8.ValidString(saved.Value) {
			return nil, 0, nil, nil, ErrBadSnapshot
		}
		if _, duplicate := tweaks[saved.Tenant]; duplicate {
			return nil, 0, nil, nil, ErrBadSnapshot
		}
		tweaks[saved.Tenant] = saved.Value
	}

	records := make(map[string]cipherRecordState, len(state.Records))
	for _, saved := range state.Records {
		record := saved.Record
		if _, duplicate := records[record.Ciphertext]; duplicate {
			return nil, 0, nil, nil, ErrBadSnapshot
		}
		versions, ok := versionsByName[record.Alphabet]
		if !ok || record.AlphabetVersion < 1 || record.AlphabetVersion > len(versions) {
			return nil, 0, nil, nil, ErrBadSnapshot
		}
		if record.Generation < 1 || record.Generation > state.Generation {
			return nil, 0, nil, nil, ErrBadSnapshot
		}
		if c.cfg.MaxGenerations > 0 && record.Generation > c.cfg.MaxGenerations {
			return nil, 0, nil, nil, ErrGenerationLimit
		}
		if !validName(record.Tenant) || !utf8.ValidString(record.Tweak) ||
			len(saved.PlainDigest) != sha256.Size {
			return nil, 0, nil, nil, ErrBadSnapshot
		}
		_, runes, err := parseInput(record.Ciphertext, versions[record.AlphabetVersion-1].Chars)
		if err != nil {
			return nil, 0, nil, nil, ErrBadSnapshot
		}
		if c.cfg.MaxLength > 0 && len(runes) > c.cfg.MaxLength {
			return nil, 0, nil, nil, ErrLengthOutOfRange
		}
		if c.cfg.MinLength > 0 && len(runes) < c.cfg.MinLength {
			return nil, 0, nil, nil, ErrLengthOutOfRange
		}
		if err := c.validateDomain(len(runes), utf8.RuneCountInString(versions[record.AlphabetVersion-1].Chars)); err != nil {
			return nil, 0, nil, nil, err
		}
		records[record.Ciphertext] = cipherRecordState{
			record:      record,
			salt:        saved.Salt,
			plainDigest: append([]byte(nil), saved.PlainDigest...),
		}
	}
	return alphabets, state.Generation, tweaks, records, nil
}

func validName(value string) bool {
	if value == "" || !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

func validateCharacters(chars string, minimum int) ([]rune, error) {
	if !utf8.ValidString(chars) {
		return nil, ErrInvalidAlphabet
	}
	runes := []rune(chars)
	if len(runes) < minimum {
		return nil, ErrInvalidAlphabet
	}
	seen := make(map[rune]struct{}, len(runes))
	for _, r := range runes {
		if unicode.IsSpace(r) {
			return nil, ErrInvalidAlphabet
		}
		if _, duplicate := seen[r]; duplicate {
			return nil, ErrInvalidAlphabet
		}
		seen[r] = struct{}{}
	}
	return runes, nil
}

func normalizeTweak(tweak Tweak) (Tweak, error) {
	if !validName(tweak.Tenant) || !utf8.ValidString(tweak.Value) {
		return Tweak{}, ErrInvalidTweak
	}
	return tweak, nil
}

func checkedDomainSize(alphabetSize, length int) (int, error) {
	if length <= 0 {
		return 0, ErrInvalidInput
	}
	maxInt := int(^uint(0) >> 1)
	domain := 1
	for i := 0; i < length; i++ {
		if domain > maxInt/alphabetSize {
			return 0, ErrLengthOutOfRange
		}
		domain *= alphabetSize
	}
	return domain, nil
}

func (c *FormatPreservingCipher) validateLength(length int) error {
	if c.cfg.MinLength > 0 && length < c.cfg.MinLength {
		return ErrLengthOutOfRange
	}
	if c.cfg.MaxLength > 0 && length > c.cfg.MaxLength {
		return ErrLengthOutOfRange
	}
	return nil
}

func (c *FormatPreservingCipher) validateDomain(length, alphabetSize int) error {
	if c.cfg.MinDomainSize <= 0 {
		return nil
	}
	minimum := big.NewInt(int64(c.cfg.MinDomainSize))
	domain := big.NewInt(1)
	base := big.NewInt(int64(alphabetSize))
	for i := 0; i < length; i++ {
		domain.Mul(domain, base)
		if domain.Cmp(minimum) >= 0 {
			return nil
		}
	}
	if domain.Cmp(minimum) >= 0 {
		return nil
	}
	return ErrDomainTooSmall
}

func parseInput(value, alphabet string) ([]int, []rune, error) {
	if !utf8.ValidString(value) {
		return nil, nil, ErrInvalidInput
	}
	runes := []rune(value)
	indexes := make(map[rune]int, utf8.RuneCountInString(alphabet))
	for i, r := range []rune(alphabet) {
		indexes[r] = i
	}
	digits := make([]int, len(runes))
	for i, r := range runes {
		digit, ok := indexes[r]
		if !ok {
			return nil, nil, ErrInvalidInput
		}
		digits[i] = digit
	}
	return digits, runes, nil
}

func (record CipherRecord) sameContext(ctx cipherContext) bool {
	return record.Alphabet == ctx.alphabet &&
		record.AlphabetVersion == ctx.version &&
		record.Generation == ctx.generation &&
		record.Tenant == ctx.tenant &&
		record.Tweak == ctx.tweak
}

func (c *FormatPreservingCipher) encryptDigits(plaintext []int, ctx cipherContext) []int {
	state := append([]int(nil), plaintext...)
	key := c.generationKey(ctx.generation)
	alphabetSize := int64(len([]rune(c.alphabets[ctx.alphabet].versions[ctx.version-1].Chars)))
	length := len(state)
	leftLength := (length + 1) / 2
	for round := 0; round < fpcFeistelRounds; round++ {
		left := state[:leftLength]
		right := state[leftLength:]
		leftValue := digitsToBigInt(left, alphabetSize)
		offset := c.roundFunction(key, ctx, round, right, alphabetSize, leftLength)
		modulus := new(big.Int).Exp(big.NewInt(alphabetSize), big.NewInt(int64(leftLength)), nil)
		leftValue.Add(leftValue, offset)
		leftValue.Mod(leftValue, modulus)
		newLeft := bigIntToDigits(leftValue, leftLength, alphabetSize)
		state = make([]int, 0, length)
		state = append(state, right...)
		state = append(state, newLeft...)
	}
	return state
}

func (c *FormatPreservingCipher) decryptDigits(ciphertext []int, ctx cipherContext) []int {
	state := append([]int(nil), ciphertext...)
	key := c.generationKey(ctx.generation)
	alphabetSize := int64(len([]rune(c.alphabets[ctx.alphabet].versions[ctx.version-1].Chars)))
	length := len(state)
	leftLength := (length + 1) / 2
	rightLength := length - leftLength
	for round := fpcFeistelRounds - 1; round >= 0; round-- {
		right := state[:rightLength]
		encryptedLeft := state[rightLength:]
		offset := c.roundFunction(key, ctx, round, right, alphabetSize, leftLength)
		encryptedLeftValue := digitsToBigInt(encryptedLeft, alphabetSize)
		modulus := new(big.Int).Exp(big.NewInt(alphabetSize), big.NewInt(int64(leftLength)), nil)
		leftValue := encryptedLeftValue.Sub(encryptedLeftValue, offset)
		leftValue.Mod(leftValue, modulus)
		left := bigIntToDigits(leftValue, leftLength, alphabetSize)
		state = make([]int, 0, length)
		state = append(state, left...)
		state = append(state, right...)
	}
	return state
}

func (c *FormatPreservingCipher) generationKey(generation int) []byte {
	mac := hmac.New(sha256.New, c.masterKey)
	writeString(mac, fpcGenerationKey)
	writeInt(mac, int64(generation))
	return mac.Sum(nil)
}

func (c *FormatPreservingCipher) roundFunction(key []byte, ctx cipherContext, round int, right []int, alphabetSize int64, leftLength int) *big.Int {
	mac := hmac.New(sha256.New, key)
	writeString(mac, fpcRoundDomain)
	writeString(mac, ctx.alphabet)
	writeInt(mac, int64(ctx.version))
	writeInt(mac, int64(ctx.generation))
	writeString(mac, ctx.tenant)
	writeString(mac, ctx.tweak)
	writeInt(mac, int64(ctx.salt))
	writeInt(mac, int64(round))
	writeInt(mac, alphabetSize)
	writeInt(mac, int64(leftLength))
	writeInt(mac, int64(len(right)))
	for _, digit := range right {
		writeInt(mac, int64(digit))
	}
	value := new(big.Int).SetBytes(mac.Sum(nil))
	modulus := new(big.Int).Exp(big.NewInt(alphabetSize), big.NewInt(int64(leftLength)), nil)
	return value.Mod(value, modulus)
}

func (c *FormatPreservingCipher) plaintextDigest(ctx cipherContext, digits []int) []byte {
	mac := hmac.New(sha256.New, c.masterKey)
	writeString(mac, fpcPlaintextKey)
	writeString(mac, ctx.alphabet)
	writeInt(mac, int64(ctx.version))
	writeInt(mac, int64(ctx.generation))
	writeString(mac, ctx.tenant)
	writeString(mac, ctx.tweak)
	writeInt(mac, int64(len(digits)))
	for _, digit := range digits {
		writeInt(mac, int64(digit))
	}
	return mac.Sum(nil)
}

func writeString(writer hash.Hash, value string) {
	writeInt(writer, int64(len(value)))
	_, _ = writer.Write([]byte(value))
}

func writeInt(writer hash.Hash, value int64) {
	var encoded [8]byte
	binary.BigEndian.PutUint64(encoded[:], uint64(value))
	_, _ = writer.Write(encoded[:])
}

func digitsToBigInt(digits []int, alphabetSize int64) *big.Int {
	value := new(big.Int)
	base := big.NewInt(alphabetSize)
	for _, digit := range digits {
		value.Mul(value, base)
		value.Add(value, big.NewInt(int64(digit)))
	}
	return value
}

func bigIntToDigits(value *big.Int, length int, alphabetSize int64) []int {
	base := big.NewInt(alphabetSize)
	remaining := new(big.Int).Set(value)
	digits := make([]int, length)
	quotient := new(big.Int)
	remainder := new(big.Int)
	for i := length - 1; i >= 0; i-- {
		quotient.QuoRem(remaining, base, remainder)
		digits[i] = int(remainder.Int64())
		remaining.Set(quotient)
	}
	return digits
}
