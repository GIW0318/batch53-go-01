package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidConfig  = errors.New("invalid audit config")
	ErrInvalidSheet   = errors.New("invalid stylesheet")
	ErrEmptySheet     = errors.New("empty stylesheet")
	ErrDuplicateSheet = errors.New("duplicate stylesheet")
	ErrSheetTooLarge  = errors.New("stylesheet too large")
	ErrSheetLimit     = errors.New("stylesheet limit exceeded")
	ErrRuleLimit      = errors.New("rule limit exceeded")
	ErrDeclLimit      = errors.New("declaration limit exceeded")
	ErrRefLimit       = errors.New("external reference limit exceeded")
	ErrUnknownSheet   = errors.New("stylesheet not registered")
	ErrBadSnapshot    = errors.New("malformed snapshot payload")
)

// Stylesheet states, advanced by IngestSheet, ParseRules, ExternalRefs and
// Findings.
const (
	SheetIngested = "ingested"
	SheetParsed   = "parsed"
	SheetRefs     = "references"
	SheetJudged   = "judged"
)

// External reference kinds.
const (
	RefImage      = "image"
	RefStylesheet = "stylesheet"
	RefFont       = "font"
	RefOther      = "other"
)

// Finding codes reported by the auditor.
const (
	FindingExternalRef   = "external_ref"
	FindingAttrSubstring = "attr_substring_selector"
	FindingImport        = "import_external"
)

// Risk levels reported by Findings and Report.
const (
	LevelHigh = "high"
	LevelNone = "none"
)

// AuditConfig carries the hard limits of one auditor.
type AuditConfig struct {
	MaxRules        int
	MaxDeclarations int
	MaxExternalRefs int
	MaxSheetBytes   int
	MaxSheets       int
}

// Declaration is one property value pair inside a rule.
type Declaration struct {
	Property string
	Value    string
}

// Rule is one selector with its declarations.
type Rule struct {
	Selector     string
	Declarations []Declaration
}

// ExternalRef is one absolute address referenced by a stylesheet.
type ExternalRef struct {
	URL   string
	Kind  string
	Rule  string
	Count int
}

// Finding is one risk item reported for a stylesheet.
type Finding struct {
	Code   string
	Level  string
	Detail string
}

// SheetReport is the aggregated audit result of one stylesheet.
type SheetReport struct {
	SheetID  string
	Site     string
	State    string
	Version  int
	Rules    int
	Refs     int
	Level    string
	Findings []Finding
}

// CssExfilAuditor keeps ingested stylesheets and their audit results.
type CssExfilAuditor struct {
	cfg AuditConfig
}

// NewCssExfilAuditor builds an empty auditor with the given limits.
func NewCssExfilAuditor(cfg AuditConfig) *CssExfilAuditor {
	return &CssExfilAuditor{cfg: cfg}
}

// IngestSheet records one stylesheet revision for a site.
func (a *CssExfilAuditor) IngestSheet(sheetID, site string, version int, text string) error {
	return errNotImplemented
}

// ParseRules parses the stylesheet into rules and declarations.
func (a *CssExfilAuditor) ParseRules(sheetID string) ([]Rule, error) {
	return nil, errNotImplemented
}

// ExternalRefs lists the absolute addresses referenced by the stylesheet.
func (a *CssExfilAuditor) ExternalRefs(sheetID string) ([]ExternalRef, error) {
	return nil, errNotImplemented
}

// Findings reports the risk items of the stylesheet.
func (a *CssExfilAuditor) Findings(sheetID string) ([]Finding, error) {
	return nil, errNotImplemented
}

// Report aggregates the current stylesheet result.
func (a *CssExfilAuditor) Report(sheetID string) (SheetReport, error) {
	return SheetReport{}, errNotImplemented
}

// Sanitize rewrites the stylesheet with external addresses removed.
func (a *CssExfilAuditor) Sanitize(sheetID string) (string, error) {
	return "", errNotImplemented
}

// Explain renders the finding detail of one code as one line.
func (a *CssExfilAuditor) Explain(sheetID, code string) string {
	return ""
}

// Snapshot serialises stylesheets, rules, references and findings.
func (a *CssExfilAuditor) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the auditor state from a snapshot payload.
func (a *CssExfilAuditor) Restore(data []byte) error {
	return errNotImplemented
}

// PurgeSite drops every stylesheet of the given site.
func (a *CssExfilAuditor) PurgeSite(site string) int {
	return 0
}
