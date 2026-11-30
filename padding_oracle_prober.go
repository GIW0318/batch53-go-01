package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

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

// PaddingOracleProber keeps loaded profiles, baselines, probe evidence and the
// per target conclusions.
type PaddingOracleProber struct {
	cfg ProberConfig
}

// NewPaddingOracleProber builds an empty prober with the given limits.
func NewPaddingOracleProber(cfg ProberConfig) *PaddingOracleProber {
	return &PaddingOracleProber{cfg: cfg}
}

// LoadProfile records the ciphertext shape of one target.
func (p *PaddingOracleProber) LoadProfile(prof CipherProfile) error {
	return errNotImplemented
}

// AddBaseline records one normal response sample of a target.
func (p *PaddingOracleProber) AddBaseline(target string, r Response) error {
	return errNotImplemented
}

// ProbeByte records one single byte probe and its observed response.
func (p *PaddingOracleProber) ProbeByte(target string, block int, guess byte, r Response) (ProbeResult, error) {
	return ProbeResult{}, errNotImplemented
}

// ClassifyResponse maps one observed response to a response class.
func (p *PaddingOracleProber) ClassifyResponse(r Response) string {
	return ""
}

// Confirm decides whether the evidence supports a real oracle.
func (p *PaddingOracleProber) Confirm(target string) (ConfirmResult, error) {
	return ConfirmResult{}, errNotImplemented
}

// Evidence lists the recorded probe trials in probe order.
func (p *PaddingOracleProber) Evidence(target string) []EvidenceEntry {
	return nil
}

// SetBudget replaces the probe budget of one target.
func (p *PaddingOracleProber) SetBudget(target string, max int) error {
	return errNotImplemented
}

// State reports the current state of one target.
func (p *PaddingOracleProber) State(target string) string {
	return ""
}

// Snapshot serialises profiles, baselines, evidence and conclusions.
func (p *PaddingOracleProber) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the prober state from a snapshot payload.
func (p *PaddingOracleProber) Restore(data []byte) error {
	return errNotImplemented
}

// PurgeTarget drops every record of one target.
func (p *PaddingOracleProber) PurgeTarget(target string) int {
	return 0
}
