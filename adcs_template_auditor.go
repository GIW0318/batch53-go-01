package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
)

var (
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

// templateState is the stored record of one certificate template.
type templateState struct {
	id             string
	name           string
	subjectSource  string
	extensions     []string
	managers       []string
	agentTemplates []string
	rights         []EnrollmentRight
}

// AdcsTemplateAuditor keeps certificate templates and their enrollment rights.
type AdcsTemplateAuditor struct {
	cfg       RiskConfig
	mu        sync.RWMutex
	templates map[string]*templateState
	order     []string
}

// NewAdcsTemplateAuditor builds an empty auditor with the given limits.
func NewAdcsTemplateAuditor(cfg RiskConfig) *AdcsTemplateAuditor {
	return &AdcsTemplateAuditor{
		cfg:       cfg,
		templates: make(map[string]*templateState),
	}
}

func normalizeSubjectSource(source string) (string, error) {
	switch strings.TrimSpace(source) {
	case "":
		return SubjectNone, nil
	case SubjectSupplied:
		return SubjectSupplied, nil
	case SubjectBuildFromAD:
		return SubjectBuildFromAD, nil
	default:
		return "", ErrInvalidSubjectSource
	}
}

func appendUnion(dst []string, items []string) []string {
	seen := make(map[string]bool, len(dst)+len(items))
	for _, item := range dst {
		seen[item] = true
	}
	for _, item := range items {
		if seen[item] {
			continue
		}
		seen[item] = true
		dst = append(dst, item)
	}
	return dst
}

func dedupeStrings(items []string) []string {
	return appendUnion(nil, items)
}

// RegisterTemplate stores or merges one certificate template.
func (a *AdcsTemplateAuditor) RegisterTemplate(spec TemplateSpec) error {
	id := strings.TrimSpace(spec.ID)
	if id == "" {
		return ErrInvalidTemplate
	}
	source, err := normalizeSubjectSource(spec.SubjectNameSource)
	if err != nil {
		return err
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	if existing, ok := a.templates[id]; ok {
		if strings.TrimSpace(spec.SubjectNameSource) != "" {
			existing.subjectSource = source
		}
		if existing.name == "" {
			existing.name = spec.Name
		}
		existing.extensions = appendUnion(existing.extensions, spec.Extensions)
		existing.managers = appendUnion(existing.managers, spec.ManagerPrincipals)
		existing.agentTemplates = appendUnion(existing.agentTemplates, spec.EnrollmentAgentTemplates)
		return nil
	}

	if a.cfg.MaxTemplates > 0 && len(a.templates) >= a.cfg.MaxTemplates {
		return ErrTemplateLimit
	}
	a.templates[id] = &templateState{
		id:             id,
		name:           spec.Name,
		subjectSource:  source,
		extensions:     dedupeStrings(spec.Extensions),
		managers:       dedupeStrings(spec.ManagerPrincipals),
		agentTemplates: dedupeStrings(spec.EnrollmentAgentTemplates),
	}
	a.order = append(a.order, id)
	return nil
}

// RegisterEnrollmentRight records one principal right for a template.
func (a *AdcsTemplateAuditor) RegisterEnrollmentRight(templateID string, right EnrollmentRight) error {
	if strings.TrimSpace(right.Principal.Name) == "" {
		return ErrInvalidPrincipal
	}
	id := strings.TrimSpace(templateID)

	a.mu.Lock()
	defer a.mu.Unlock()

	tpl, ok := a.templates[id]
	if !ok {
		return ErrTemplateNotFound
	}
	if a.cfg.MaxRights > 0 && len(tpl.rights) >= a.cfg.MaxRights {
		return ErrRightLimit
	}
	tpl.rights = append(tpl.rights, right)
	return nil
}

// MinimumEnrollmentPrincipal returns the least privileged allowed principal.
func (a *AdcsTemplateAuditor) MinimumEnrollmentPrincipal(templateID string) (Principal, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	tpl, ok := a.templates[strings.TrimSpace(templateID)]
	if !ok {
		return Principal{}, ErrTemplateNotFound
	}
	var allowed []Principal
	for _, right := range tpl.rights {
		if right.Allowed {
			allowed = append(allowed, right.Principal)
		}
	}
	if len(allowed) == 0 {
		return Principal{}, ErrNoEnrollmentRight
	}
	sort.SliceStable(allowed, func(i, j int) bool {
		if allowed[i].LowPrivileged != allowed[j].LowPrivileged {
			return allowed[i].LowPrivileged
		}
		return allowed[i].Name < allowed[j].Name
	})
	return allowed[0], nil
}

// SubjectNameSource reports how the subject name is produced.
func (a *AdcsTemplateAuditor) SubjectNameSource(templateID string) (string, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	tpl, ok := a.templates[strings.TrimSpace(templateID)]
	if !ok {
		return "", ErrTemplateNotFound
	}
	return tpl.subjectSource, nil
}

// CheckExtensions reports the deduplicated usage extensions of a template.
func (a *AdcsTemplateAuditor) CheckExtensions(templateID string) ([]string, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	tpl, ok := a.templates[strings.TrimSpace(templateID)]
	if !ok {
		return nil, ErrTemplateNotFound
	}
	out := make([]string, len(tpl.extensions))
	copy(out, tpl.extensions)
	return out, nil
}

// AnalyzeEnrollmentAgent follows an enrollment agent chain to its final principal.
func (a *AdcsTemplateAuditor) AnalyzeEnrollmentAgent(templateID string, chain []Principal) (AgentPath, error) {
	if len(chain) == 0 {
		return AgentPath{}, ErrInvalidPrincipal
	}
	id := strings.TrimSpace(templateID)

	a.mu.RLock()
	defer a.mu.RUnlock()

	if _, ok := a.templates[id]; !ok {
		return AgentPath{}, ErrTemplateNotFound
	}
	path := AgentPath{Template: id}
	limit := len(chain)
	truncated := false
	if a.cfg.MaxAgentChain > 0 && limit > a.cfg.MaxAgentChain {
		limit = a.cfg.MaxAgentChain
		truncated = true
	}
	path.Hops = append(path.Hops, chain[:limit]...)
	path.Final = path.Hops[len(path.Hops)-1]
	path.Reached = !truncated
	if truncated {
		return path, ErrAgentChainTooDeep
	}
	return path, nil
}

var findingSeverity = map[string]int{
	FindingMissingExtensions:      1,
	FindingClientAuth:             2,
	FindingServerAuth:             2,
	FindingAgentPath:              2,
	FindingManagerControl:         2,
	FindingLowPrivSuppliedSubject: 3,
}

func levelForSeverity(severity int) string {
	switch {
	case severity >= 3:
		return LevelHigh
	case severity == 2:
		return LevelMedium
	default:
		return LevelLow
	}
}

// assessLocked computes the verdict of one template; caller must hold a lock.
func (a *AdcsTemplateAuditor) assessLocked(tpl *templateState) RiskVerdict {
	verdict := RiskVerdict{Template: tpl.id, Level: LevelLow}

	lowPrivAllowed := false
	for _, right := range tpl.rights {
		if right.Allowed && right.Principal.LowPrivileged {
			lowPrivAllowed = true
			break
		}
	}
	if lowPrivAllowed && tpl.subjectSource == SubjectSupplied {
		verdict.Findings = append(verdict.Findings, RiskFinding{
			Code:   FindingLowPrivSuppliedSubject,
			Detail: "low privileged principal may enroll with a requester supplied subject name",
		})
	}
	for _, ext := range tpl.extensions {
		switch ext {
		case ExtClientAuth:
			verdict.Findings = append(verdict.Findings, RiskFinding{
				Code:   FindingClientAuth,
				Detail: "template allows client authentication",
			})
		case ExtServerAuth:
			verdict.Findings = append(verdict.Findings, RiskFinding{
				Code:   FindingServerAuth,
				Detail: "template allows server authentication",
			})
		}
	}
	if len(tpl.extensions) == 0 {
		verdict.Findings = append(verdict.Findings, RiskFinding{
			Code:   FindingMissingExtensions,
			Detail: "template declares no usage extensions",
		})
	}
	if len(tpl.managers) > 0 {
		verdict.Findings = append(verdict.Findings, RiskFinding{
			Code:   FindingManagerControl,
			Detail: "template managers can modify the template",
		})
	}
	if len(tpl.agentTemplates) > 0 {
		verdict.Findings = append(verdict.Findings, RiskFinding{
			Code:   FindingAgentPath,
			Detail: "template is gated behind enrollment agent templates",
		})
	}

	severity := 0
	for _, finding := range verdict.Findings {
		if s := findingSeverity[finding.Code]; s > severity {
			severity = s
		}
	}
	verdict.Level = levelForSeverity(severity)
	return verdict
}

// RiskVerdict aggregates the risk of one template.
func (a *AdcsTemplateAuditor) RiskVerdict(templateID string) (RiskVerdict, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	tpl, ok := a.templates[strings.TrimSpace(templateID)]
	if !ok {
		return RiskVerdict{}, ErrTemplateNotFound
	}
	return a.assessLocked(tpl), nil
}

// TemplateRisks lists the headline risk of every template.
func (a *AdcsTemplateAuditor) TemplateRisks() []TemplateRisk {
	a.mu.RLock()
	defer a.mu.RUnlock()

	risks := make([]TemplateRisk, 0, len(a.order))
	for _, id := range a.order {
		tpl := a.templates[id]
		risks = append(risks, TemplateRisk{
			Template: id,
			Level:    a.assessLocked(tpl).Level,
		})
	}
	return risks
}

// snapshotTemplate is the serialised form of one template record.
type snapshotTemplate struct {
	ID                       string            `json:"id"`
	Name                     string            `json:"name,omitempty"`
	SubjectNameSource        string            `json:"subject_name_source"`
	Extensions               []string          `json:"extensions,omitempty"`
	ManagerPrincipals        []string          `json:"manager_principals,omitempty"`
	EnrollmentAgentTemplates []string          `json:"enrollment_agent_templates,omitempty"`
	Rights                   []EnrollmentRight `json:"rights,omitempty"`
}

// snapshotPayload is the serialised form of the whole auditor state.
type snapshotPayload struct {
	Version   int                `json:"version"`
	Templates []snapshotTemplate `json:"templates"`
}

// ExportSnapshot serialises the whole auditor state.
func (a *AdcsTemplateAuditor) ExportSnapshot() ([]byte, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	payload := snapshotPayload{Version: 1}
	for _, id := range a.order {
		tpl := a.templates[id]
		record := snapshotTemplate{
			ID:                       tpl.id,
			Name:                     tpl.name,
			SubjectNameSource:        tpl.subjectSource,
			Extensions:               append([]string(nil), tpl.extensions...),
			ManagerPrincipals:        append([]string(nil), tpl.managers...),
			EnrollmentAgentTemplates: append([]string(nil), tpl.agentTemplates...),
			Rights:                   append([]EnrollmentRight(nil), tpl.rights...),
		}
		payload.Templates = append(payload.Templates, record)
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	if a.cfg.MaxSnapshotBytes > 0 && len(data) > a.cfg.MaxSnapshotBytes {
		return nil, ErrSnapshotTooLarge
	}
	return data, nil
}

// RestoreSnapshot replaces the auditor state from a snapshot payload.
func (a *AdcsTemplateAuditor) RestoreSnapshot(data []byte) error {
	if a.cfg.MaxSnapshotBytes > 0 && len(data) > a.cfg.MaxSnapshotBytes {
		return ErrSnapshotTooLarge
	}
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}

	templates := make(map[string]*templateState, len(payload.Templates))
	order := make([]string, 0, len(payload.Templates))
	for _, record := range payload.Templates {
		id := strings.TrimSpace(record.ID)
		if id == "" {
			return ErrBadSnapshot
		}
		if _, dup := templates[id]; dup {
			return ErrBadSnapshot
		}
		source, err := normalizeSubjectSource(record.SubjectNameSource)
		if err != nil {
			return ErrBadSnapshot
		}
		if a.cfg.MaxTemplates > 0 && len(templates) >= a.cfg.MaxTemplates {
			return ErrTemplateLimit
		}
		rights := append([]EnrollmentRight(nil), record.Rights...)
		if a.cfg.MaxRights > 0 && len(rights) > a.cfg.MaxRights {
			return ErrRightLimit
		}
		for _, right := range rights {
			if strings.TrimSpace(right.Principal.Name) == "" {
				return ErrBadSnapshot
			}
		}
		templates[id] = &templateState{
			id:             id,
			name:           record.Name,
			subjectSource:  source,
			extensions:     dedupeStrings(record.Extensions),
			managers:       dedupeStrings(record.ManagerPrincipals),
			agentTemplates: dedupeStrings(record.EnrollmentAgentTemplates),
			rights:         rights,
		}
		order = append(order, id)
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.templates = templates
	a.order = order
	return nil
}
