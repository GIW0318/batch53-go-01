package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidTemplate      = errors.New("invalid template id")
	ErrTemplateNotFound     = errors.New("template not found")
	ErrInvalidPrincipal     = errors.New("invalid principal")
	ErrInvalidSubjectSource = errors.New("invalid subject name source")
	ErrRightLimit           = errors.New("enrollment right limit exceeded")
	ErrTemplateLimit        = errors.New("template limit exceeded")
	ErrNoEnrollmentRight    = errors.New("no allowed enrollment right")
	ErrAgentChainTooDeep    = errors.New("enrollment agent chain too deep")
	ErrSnapshotTooLarge     = errors.New("snapshot too large")
	ErrBadSnapshot          = errors.New("malformed snapshot payload")
)

// Subject name sources.
const (
	SubjectSupplied    = "supplied"
	SubjectBuildFromAD = "build_from_ad"
	SubjectNone        = "none"
)

// Certificate usage extensions tracked by the auditor.
const (
	ExtClientAuth = "client_auth"
	ExtServerAuth = "server_auth"
	ExtAnyPurpose = "any_purpose"
)

// Risk levels.
const (
	LevelHigh   = "high"
	LevelMedium = "medium"
	LevelLow    = "low"
)

// Risk finding codes.
const (
	FindingLowPrivSuppliedSubject = "low_priv_supplied_subject"
	FindingClientAuth             = "client_auth"
	FindingServerAuth             = "server_auth"
	FindingAgentPath              = "enrollment_agent_path"
	FindingManagerControl         = "manager_control"
	FindingMissingExtensions      = "missing_extensions"
)

// RiskConfig carries the hard limits of one auditor.
type RiskConfig struct {
	MaxTemplates     int
	MaxRights        int
	MaxAgentChain    int
	MaxSnapshotBytes int
}

// Principal is one security principal referenced by a template right.
type Principal struct {
	Name          string
	Kind          string
	LowPrivileged bool
}

// TemplateSpec is one certificate template declaration.
type TemplateSpec struct {
	ID                       string
	Name                     string
	SubjectNameSource        string
	Extensions               []string
	ManagerPrincipals        []string
	EnrollmentAgentTemplates []string
}

// EnrollmentRight grants or denies enrollment of one principal.
type EnrollmentRight struct {
	Principal Principal
	Allowed   bool
}

// AgentPath is one resolved enrollment agent chain.
type AgentPath struct {
	Template string
	Hops     []Principal
	Final    Principal
	Reached  bool
}

// RiskFinding is one risk item of a template.
type RiskFinding struct {
	Code   string
	Detail string
}

// RiskVerdict is the aggregated risk of one template.
type RiskVerdict struct {
	Template string
	Level    string
	Findings []RiskFinding
}

// TemplateRisk is the headline risk of one template.
type TemplateRisk struct {
	Template string
	Level    string
}

// AdcsTemplateAuditor keeps certificate templates and their enrollment rights.
type AdcsTemplateAuditor struct {
	cfg RiskConfig
}

// NewAdcsTemplateAuditor builds an empty auditor with the given limits.
func NewAdcsTemplateAuditor(cfg RiskConfig) *AdcsTemplateAuditor {
	return &AdcsTemplateAuditor{cfg: cfg}
}

// RegisterTemplate stores or merges one certificate template.
func (a *AdcsTemplateAuditor) RegisterTemplate(spec TemplateSpec) error {
	return errNotImplemented
}

// RegisterEnrollmentRight records one principal right for a template.
func (a *AdcsTemplateAuditor) RegisterEnrollmentRight(templateID string, right EnrollmentRight) error {
	return errNotImplemented
}

// MinimumEnrollmentPrincipal returns the least privileged allowed principal.
func (a *AdcsTemplateAuditor) MinimumEnrollmentPrincipal(templateID string) (Principal, error) {
	return Principal{}, errNotImplemented
}

// SubjectNameSource reports how the subject name is produced.
func (a *AdcsTemplateAuditor) SubjectNameSource(templateID string) (string, error) {
	return "", errNotImplemented
}

// CheckExtensions reports the deduplicated usage extensions of a template.
func (a *AdcsTemplateAuditor) CheckExtensions(templateID string) ([]string, error) {
	return nil, errNotImplemented
}

// AnalyzeEnrollmentAgent follows an enrollment agent chain to its final principal.
func (a *AdcsTemplateAuditor) AnalyzeEnrollmentAgent(templateID string, chain []Principal) (AgentPath, error) {
	return AgentPath{}, errNotImplemented
}

// RiskVerdict aggregates the risk of one template.
func (a *AdcsTemplateAuditor) RiskVerdict(templateID string) (RiskVerdict, error) {
	return RiskVerdict{}, errNotImplemented
}

// TemplateRisks lists the headline risk of every template.
func (a *AdcsTemplateAuditor) TemplateRisks() []TemplateRisk {
	return nil
}

// ExportSnapshot serialises the whole auditor state.
func (a *AdcsTemplateAuditor) ExportSnapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// RestoreSnapshot replaces the auditor state from a snapshot payload.
func (a *AdcsTemplateAuditor) RestoreSnapshot(data []byte) error {
	return errNotImplemented
}
