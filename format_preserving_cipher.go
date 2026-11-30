package task

import (
	"errors"
)

var (
	errNotImplemented = errors.New("not implemented")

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

// FormatPreservingCipher encrypts identifiers while keeping their length and
// character set.
type FormatPreservingCipher struct {
	cfg CipherConfig
}

// NewFormatPreservingCipher builds an empty cipher with the given bounds.
func NewFormatPreservingCipher(cfg CipherConfig) *FormatPreservingCipher {
	return &FormatPreservingCipher{cfg: cfg}
}

// RegisterAlphabet adds the first revision of one alphabet.
func (c *FormatPreservingCipher) RegisterAlphabet(name, chars string) error {
	return errNotImplemented
}

// ExtendAlphabet appends characters and creates a new alphabet revision.
func (c *FormatPreservingCipher) ExtendAlphabet(name, chars string) error {
	return errNotImplemented
}

// DomainSize reports the value space of an alphabet for one input length.
func (c *FormatPreservingCipher) DomainSize(name string, length int) (int, error) {
	return 0, errNotImplemented
}

// Encrypt transforms plaintext into a ciphertext of the same length.
func (c *FormatPreservingCipher) Encrypt(alphabetName, plaintext string, tweak Tweak) (string, error) {
	return "", errNotImplemented
}

// Decrypt restores the plaintext of a ciphertext produced by this cipher.
func (c *FormatPreservingCipher) Decrypt(alphabetName, ciphertext string, tweak Tweak) (string, error) {
	return "", errNotImplemented
}

// RotateKey advances the active key generation.
func (c *FormatPreservingCipher) RotateKey() (int, error) {
	return 0, errNotImplemented
}

// SetTweak replaces the default tweak value of one tenant.
func (c *FormatPreservingCipher) SetTweak(tenant, value string) error {
	return errNotImplemented
}

// KeyGeneration reports the active key generation.
func (c *FormatPreservingCipher) KeyGeneration() int {
	return 0
}

// CipherRecordFor returns the production record of one ciphertext.
func (c *FormatPreservingCipher) CipherRecordFor(ciphertext string) (CipherRecord, bool) {
	return CipherRecord{}, false
}

// Snapshot serialises alphabets, tweak defaults and ciphertext records.
func (c *FormatPreservingCipher) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the cipher state from a snapshot payload.
func (c *FormatPreservingCipher) Restore(data []byte) error {
	return errNotImplemented
}
