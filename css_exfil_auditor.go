package task

import (
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
)

var (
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

type importRef struct {
	URL  string
	Rule string
}

type sheetRecord struct {
	id       string
	site     string
	version  int
	text     string
	state    string
	rules    []Rule
	refs     []ExternalRef
	findings []Finding
	imports  []importRef

	parsed        bool
	refsReady     bool
	findingsReady bool
	incomplete    bool
}

// CssExfilAuditor keeps ingested stylesheets and their audit results.
type CssExfilAuditor struct {
	mu     sync.Mutex
	cfg    AuditConfig
	sheets map[string]*sheetRecord
}

// NewCssExfilAuditor builds an empty auditor with the given limits.
func NewCssExfilAuditor(cfg AuditConfig) *CssExfilAuditor {
	return &CssExfilAuditor{
		cfg:    cfg,
		sheets: make(map[string]*sheetRecord),
	}
}

func validConfig(cfg AuditConfig) bool {
	return cfg.MaxRules > 0 &&
		cfg.MaxDeclarations > 0 &&
		cfg.MaxExternalRefs > 0 &&
		cfg.MaxSheetBytes > 0 &&
		cfg.MaxSheets > 0
}

func validState(state string) bool {
	switch state {
	case SheetIngested, SheetParsed, SheetRefs, SheetJudged:
		return true
	default:
		return false
	}
}

func (a *CssExfilAuditor) ensureInitialized() {
	if a.sheets == nil {
		a.sheets = make(map[string]*sheetRecord)
	}
}

// IngestSheet records one stylesheet revision for a site.
func (a *CssExfilAuditor) IngestSheet(sheetID, site string, version int, text string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.ensureInitialized()

	if !validConfig(a.cfg) {
		return ErrInvalidConfig
	}
	sheetID = strings.TrimSpace(sheetID)
	site = strings.TrimSpace(site)
	if sheetID == "" || site == "" || version <= 0 {
		return ErrInvalidSheet
	}
	if strings.TrimSpace(text) == "" {
		return ErrEmptySheet
	}
	if len(text) > a.cfg.MaxSheetBytes {
		return ErrSheetTooLarge
	}
	if _, exists := a.sheets[sheetID]; exists {
		return ErrDuplicateSheet
	}
	if len(a.sheets) >= a.cfg.MaxSheets {
		return ErrSheetLimit
	}

	a.sheets[sheetID] = &sheetRecord{
		id:      sheetID,
		site:    site,
		version: version,
		text:    text,
		state:   SheetIngested,
	}
	return nil
}

// ParseRules parses the stylesheet into rules and declarations.
func (a *CssExfilAuditor) ParseRules(sheetID string) ([]Rule, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if !validConfig(a.cfg) {
		return nil, ErrInvalidConfig
	}
	r, err := a.recordLocked(sheetID)
	if err != nil {
		return nil, err
	}
	if err := a.ensureParsedLocked(r); err != nil {
		return nil, err
	}
	return cloneRules(r.rules), nil
}

// ExternalRefs lists the absolute addresses referenced by the stylesheet.
func (a *CssExfilAuditor) ExternalRefs(sheetID string) ([]ExternalRef, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if !validConfig(a.cfg) {
		return nil, ErrInvalidConfig
	}
	r, err := a.recordLocked(sheetID)
	if err != nil {
		return nil, err
	}
	if err := a.ensureRefsLocked(r); err != nil {
		return nil, err
	}
	return cloneRefs(r.refs), nil
}

// Findings reports the risk items of the stylesheet.
func (a *CssExfilAuditor) Findings(sheetID string) ([]Finding, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if !validConfig(a.cfg) {
		return nil, ErrInvalidConfig
	}
	r, err := a.recordLocked(sheetID)
	if err != nil {
		return nil, err
	}
	if err := a.ensureFindingsLocked(r); err != nil {
		return nil, err
	}
	return cloneFindings(r.findings), nil
}

// Report aggregates the current stylesheet result.
func (a *CssExfilAuditor) Report(sheetID string) (SheetReport, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if !validConfig(a.cfg) {
		return SheetReport{}, ErrInvalidConfig
	}
	r, err := a.recordLocked(sheetID)
	if err != nil {
		return SheetReport{}, err
	}
	if err := a.ensureFindingsLocked(r); err != nil {
		return SheetReport{}, err
	}
	return SheetReport{
		SheetID:  r.id,
		Site:     r.site,
		State:    r.state,
		Version:  r.version,
		Rules:    len(r.rules),
		Refs:     len(r.refs),
		Level:    riskLevel(r.findings),
		Findings: cloneFindings(r.findings),
	}, nil
}

// Sanitize rewrites the stylesheet with external addresses removed.
func (a *CssExfilAuditor) Sanitize(sheetID string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if !validConfig(a.cfg) {
		return "", ErrInvalidConfig
	}
	r, err := a.recordLocked(sheetID)
	if err != nil {
		return "", err
	}
	if err := a.ensureParsedLocked(r); err != nil {
		return "", err
	}
	if err := a.ensureRefsLocked(r); err != nil {
		return "", err
	}
	return sanitizeStylesheet(r.text), nil
}

// Explain renders the finding detail of one code as one line.
func (a *CssExfilAuditor) Explain(sheetID, code string) string {
	a.mu.Lock()
	defer a.mu.Unlock()

	if !validConfig(a.cfg) {
		return ""
	}
	r, err := a.recordLocked(sheetID)
	if err != nil {
		return ""
	}
	if err := a.ensureFindingsLocked(r); err != nil {
		return ""
	}
	for _, f := range r.findings {
		if f.Code == code {
			detail := strings.NewReplacer("\r", " ", "\n", "\t").Replace(f.Detail)
			detail = strings.Join(strings.Fields(detail), " ")
			return f.Code + ": " + detail
		}
	}
	return ""
}

// Snapshot serialises stylesheets, rules, references and findings.
func (a *CssExfilAuditor) Snapshot() ([]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if !validConfig(a.cfg) {
		return nil, ErrInvalidConfig
	}
	a.ensureInitialized()

	payload := snapshotPayload{
		Format: snapshotFormat,
		Config: a.cfg,
		Sheets: make([]snapshotSheet, 0, len(a.sheets)),
	}
	ids := make([]string, 0, len(a.sheets))
	for id := range a.sheets {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		r := a.sheets[id]
		ss := snapshotSheet{
			ID:         r.id,
			Site:       r.site,
			Version:    r.version,
			Text:       r.text,
			State:      r.state,
			Rules:      cloneRules(r.rules),
			Refs:       cloneRefs(r.refs),
			Findings:   cloneFindings(r.findings),
			Imports:    cloneImports(r.imports),
			Incomplete: r.incomplete,
		}
		payload.Sheets = append(payload.Sheets, ss)
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return data, nil
}

const snapshotFormat = "css-exfil-auditor/v1"

type snapshotPayload struct {
	Format string          `json:"format"`
	Config AuditConfig     `json:"config"`
	Sheets []snapshotSheet `json:"sheets"`
}

type snapshotSheet struct {
	ID         string        `json:"id"`
	Site       string        `json:"site"`
	Version    int           `json:"version"`
	Text       string        `json:"text"`
	State      string        `json:"state"`
	Rules      []Rule        `json:"rules,omitempty"`
	Refs       []ExternalRef `json:"refs,omitempty"`
	Findings   []Finding     `json:"findings,omitempty"`
	Imports    []importRef   `json:"imports,omitempty"`
	Incomplete bool          `json:"incomplete,omitempty"`
}

// Restore replaces the auditor state from a snapshot payload.
func (a *CssExfilAuditor) Restore(data []byte) error {
	var payload snapshotPayload
	if len(data) == 0 || json.Unmarshal(data, &payload) != nil ||
		payload.Format != snapshotFormat || !validConfig(payload.Config) {
		return ErrBadSnapshot
	}
	if len(payload.Sheets) > payload.Config.MaxSheets {
		return ErrBadSnapshot
	}

	sheets := make(map[string]*sheetRecord, len(payload.Sheets))
	for _, ss := range payload.Sheets {
		id := strings.TrimSpace(ss.ID)
		site := strings.TrimSpace(ss.Site)
		if id == "" || site == "" || ss.Version <= 0 || strings.TrimSpace(ss.Text) == "" ||
			len(ss.Text) > payload.Config.MaxSheetBytes || !validState(ss.State) {
			return ErrBadSnapshot
		}
		if _, exists := sheets[id]; exists {
			return ErrBadSnapshot
		}
		if len(ss.Rules) > payload.Config.MaxRules {
			return ErrBadSnapshot
		}
		declCount := 0
		rules := cloneRules(ss.Rules)
		for _, rule := range rules {
			if strings.TrimSpace(rule.Selector) == "" {
				return ErrBadSnapshot
			}
			declCount += len(rule.Declarations)
			if declCount > payload.Config.MaxDeclarations {
				return ErrBadSnapshot
			}
		}
		if len(ss.Refs) > payload.Config.MaxExternalRefs {
			return ErrBadSnapshot
		}

		rec := &sheetRecord{
			id:            id,
			site:          site,
			version:       ss.Version,
			text:          ss.Text,
			state:         ss.State,
			rules:         rules,
			refs:          cloneRefs(ss.Refs),
			findings:      cloneFindings(ss.Findings),
			imports:       cloneImports(ss.Imports),
			parsed:        ss.State != SheetIngested,
			refsReady:     ss.State == SheetRefs || ss.State == SheetJudged,
			findingsReady: ss.State == SheetJudged,
			incomplete:    ss.Incomplete,
		}
		sheets[id] = rec
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.cfg = payload.Config
	a.sheets = sheets
	return nil
}

// PurgeSite drops every stylesheet of the given site.
func (a *CssExfilAuditor) PurgeSite(site string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.ensureInitialized()

	site = strings.TrimSpace(site)
	removed := 0
	for id, r := range a.sheets {
		if r.site == site {
			delete(a.sheets, id)
			removed++
		}
	}
	return removed
}

func (a *CssExfilAuditor) recordLocked(sheetID string) (*sheetRecord, error) {
	a.ensureInitialized()
	r, ok := a.sheets[strings.TrimSpace(sheetID)]
	if !ok {
		return nil, ErrUnknownSheet
	}
	return r, nil
}

func (a *CssExfilAuditor) ensureParsedLocked(r *sheetRecord) error {
	if r.parsed {
		return nil
	}
	parsed, err := parseStylesheet(r.text, a.cfg.MaxRules, a.cfg.MaxDeclarations)
	if err != nil {
		return err
	}
	r.rules = parsed.rules
	r.imports = parsed.imports
	r.incomplete = parsed.incomplete
	r.parsed = true
	if r.state == SheetIngested {
		r.state = SheetParsed
	}
	return nil
}

func (a *CssExfilAuditor) ensureRefsLocked(r *sheetRecord) error {
	if err := a.ensureParsedLocked(r); err != nil {
		return err
	}
	if r.refsReady {
		return nil
	}
	refs, err := collectExternalRefs(r.rules, r.imports, a.cfg.MaxExternalRefs)
	if err != nil {
		return err
	}
	r.refs = refs
	r.refsReady = true
	if r.state == SheetIngested || r.state == SheetParsed {
		r.state = SheetRefs
	}
	return nil
}

func (a *CssExfilAuditor) ensureFindingsLocked(r *sheetRecord) error {
	if err := a.ensureRefsLocked(r); err != nil {
		return err
	}
	if r.findingsReady {
		return nil
	}
	findings := make([]Finding, 0)
	for _, ref := range r.refs {
		code := FindingExternalRef
		if ref.Rule == "@import" {
			code = FindingImport
		}
		findings = append(findings, Finding{
			Code:   code,
			Level:  LevelHigh,
			Detail: ref.URL,
		})
	}
	for _, rule := range r.rules {
		if hasAttrSubstringSelector(rule.Selector) {
			findings = append(findings, Finding{
				Code:   FindingAttrSubstring,
				Level:  LevelHigh,
				Detail: rule.Selector,
			})
		}
	}
	r.findings = findings
	r.findingsReady = true
	r.state = SheetJudged
	return nil
}

func riskLevel(findings []Finding) string {
	for _, f := range findings {
		if f.Level == LevelHigh {
			return LevelHigh
		}
	}
	return LevelNone
}

func cloneRules(rules []Rule) []Rule {
	if rules == nil {
		return nil
	}
	out := make([]Rule, len(rules))
	for i, rule := range rules {
		out[i].Selector = rule.Selector
		if rule.Declarations != nil {
			out[i].Declarations = append([]Declaration(nil), rule.Declarations...)
		}
	}
	return out
}

func cloneRefs(refs []ExternalRef) []ExternalRef {
	if refs == nil {
		return nil
	}
	return append([]ExternalRef(nil), refs...)
}

func cloneFindings(findings []Finding) []Finding {
	if findings == nil {
		return nil
	}
	return append([]Finding(nil), findings...)
}

func cloneImports(imports []importRef) []importRef {
	if imports == nil {
		return nil
	}
	return append([]importRef(nil), imports...)
}

type parsedStylesheet struct {
	rules      []Rule
	imports    []importRef
	incomplete bool
}

type cssParser struct {
	src             string
	pos             int
	maxRules        int
	maxDeclarations int
	ruleCount       int
	declCount       int
	rules           []Rule
	imports         []importRef
	incomplete      bool
}

func parseStylesheet(text string, maxRules, maxDeclarations int) (parsedStylesheet, error) {
	cleaned, unclosedComment := stripCSSComments(text)
	p := &cssParser{
		src:             cleaned,
		maxRules:        maxRules,
		maxDeclarations: maxDeclarations,
		incomplete:      unclosedComment,
	}
	if err := p.parseRuleList(false); err != nil {
		return parsedStylesheet{}, err
	}
	return parsedStylesheet{
		rules:      p.rules,
		imports:    p.imports,
		incomplete: p.incomplete,
	}, nil
}

func stripCSSComments(src string) (string, bool) {
	var b strings.Builder
	b.Grow(len(src))
	var quote byte
	escaped := false
	for i := 0; i < len(src); {
		c := src[i]
		if quote != 0 {
			b.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == quote {
				quote = 0
			}
			i++
			continue
		}
		if c == '"' || c == '\'' {
			quote = c
			b.WriteByte(c)
			i++
			continue
		}
		if c == '/' && i+1 < len(src) && src[i+1] == '*' {
			b.WriteByte(' ')
			i += 2
			closed := false
			for i+1 < len(src) {
				if src[i] == '*' && src[i+1] == '/' {
					i += 2
					closed = true
					break
				}
				i++
			}
			if !closed {
				return b.String(), true
			}
			continue
		}
		b.WriteByte(c)
		i++
	}
	return b.String(), false
}

func (p *cssParser) skipSpaces() {
	for p.pos < len(p.src) && isCSSSpace(p.src[p.pos]) {
		p.pos++
	}
}

func isCSSSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f'
}

func isIdentChar(c byte) bool {
	return c == '-' || c == '_' ||
		(c >= 'a' && c <= 'z') ||
		(c >= 'A' && c <= 'Z') ||
		(c >= '0' && c <= '9')
}

func (p *cssParser) parseRuleList(nested bool) error {
	for {
		p.skipSpaces()
		if p.pos >= len(p.src) {
			if nested {
				p.incomplete = true
			}
			return nil
		}
		switch p.src[p.pos] {
		case '}':
			if nested {
				p.pos++
				return nil
			}
			p.incomplete = true
			p.pos++
			continue
		case ';':
			p.pos++
			continue
		case '@':
			if err := p.parseAtRule(); err != nil {
				return err
			}
			continue
		}

		chunk, stop, bad := p.readUntilTopLevel("{;}")
		if bad {
			p.incomplete = true
		}
		switch stop {
		case '{':
			p.pos++
			selector := strings.TrimSpace(chunk)
			body, closed, bodyBad := p.readBlock()
			if !closed || bodyBad {
				p.incomplete = true
			}
			if selector == "" {
				p.incomplete = true
				continue
			}
			declarations, err := p.parseDeclarations(body)
			if err != nil {
				return err
			}
			if err := p.addRule(Rule{Selector: selector, Declarations: declarations}); err != nil {
				return err
			}
		case ';':
			p.pos++
			p.incomplete = true
		case '}':
			p.pos++
			p.incomplete = true
			if nested {
				return nil
			}
		default:
			p.incomplete = true
			return nil
		}
	}
}

func (p *cssParser) parseAtRule() error {
	p.pos++ // @
	nameStart := p.pos
	for p.pos < len(p.src) && isIdentChar(p.src[p.pos]) {
		p.pos++
	}
	name := strings.ToLower(p.src[nameStart:p.pos])

	prelude, stop, bad := p.readUntilTopLevel("{;}")
	if bad {
		p.incomplete = true
	}

	if name == "import" {
		if stop == ';' {
			p.pos++
		} else {
			p.incomplete = true
			if stop == '{' {
				p.pos++
				_, closed, bodyBad := p.readBlock()
				if !closed || bodyBad {
					p.incomplete = true
				}
			}
		}
		for _, span := range findAbsoluteURLSpans(prelude) {
			p.imports = append(p.imports, importRef{URL: span.url, Rule: "@import"})
		}
		return nil
	}

	switch stop {
	case ';':
		p.pos++
		return nil
	case '{':
		p.pos++
		switch name {
		case "font-face", "page", "viewport", "-ms-viewport", "counter-style", "property":
			body, closed, bodyBad := p.readBlock()
			if !closed || bodyBad {
				p.incomplete = true
			}
			declarations, err := p.parseDeclarations(body)
			if err != nil {
				return err
			}
			selector := "@" + name
			if err := p.addRule(Rule{Selector: selector, Declarations: declarations}); err != nil {
				return err
			}
		default:
			if !isKnownGroupAtRule(name) {
				p.incomplete = true
				if !p.remainingBlockHasNestedBlock() {
					body, closed, bodyBad := p.readBlock()
					if !closed || bodyBad {
						p.incomplete = true
					}
					declarations, err := p.parseDeclarations(body)
					if err != nil {
						return err
					}
					return p.addRule(Rule{Selector: "@" + name, Declarations: declarations})
				}
			}
			return p.parseRuleList(true)
		}
		return nil
	default:
		p.incomplete = true
		return nil
	}
}

func isKnownGroupAtRule(name string) bool {
	switch name {
	case "media", "supports", "document", "layer", "container", "scope", "starting-style", "keyframes",
		"-webkit-keyframes", "-moz-keyframes", "-o-keyframes":
		return true
	default:
		return false
	}
}

func (p *cssParser) remainingBlockHasNestedBlock() bool {
	depth := 1
	var quote byte
	escaped := false
	for i := p.pos; i < len(p.src); i++ {
		c := p.src[i]
		if quote != 0 {
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '{':
			depth++
			if depth > 1 {
				return true
			}
		case '}':
			depth--
			if depth == 0 {
				return false
			}
		}
	}
	return false
}

func (p *cssParser) addRule(rule Rule) error {
	if p.ruleCount+1 > p.maxRules {
		return ErrRuleLimit
	}
	p.ruleCount++
	p.rules = append(p.rules, rule)
	return nil
}

func (p *cssParser) parseDeclarations(body string) ([]Declaration, error) {
	declarations := make([]Declaration, 0)
	segments := splitTopLevel(body, ';')
	for _, segment := range segments {
		if strings.TrimSpace(segment) == "" {
			continue
		}
		colon := findTopLevelColon(segment)
		if colon < 0 {
			p.incomplete = true
			continue
		}
		property := strings.TrimSpace(segment[:colon])
		value := strings.TrimSpace(segment[colon+1:])
		if property == "" {
			p.incomplete = true
			continue
		}
		if p.declCount+1 > p.maxDeclarations {
			return nil, ErrDeclLimit
		}
		p.declCount++
		declarations = append(declarations, Declaration{Property: property, Value: value})
	}
	return declarations, nil
}

// readUntilTopLevel consumes up to, but not including, one of stops. Quoted
// strings, parentheses and attribute brackets do not expose their stops.
func (p *cssParser) readUntilTopLevel(stops string) (string, byte, bool) {
	start := p.pos
	var quote byte
	escaped := false
	parenDepth := 0
	bracketDepth := 0
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		if quote != 0 {
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == quote {
				quote = 0
			}
			p.pos++
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
			p.pos++
		case '(':
			parenDepth++
			p.pos++
		case ')':
			if parenDepth > 0 {
				parenDepth--
			}
			p.pos++
		case '[':
			bracketDepth++
			p.pos++
		case ']':
			if bracketDepth > 0 {
				bracketDepth--
			}
			p.pos++
		default:
			if parenDepth == 0 && bracketDepth == 0 && strings.IndexByte(stops, c) >= 0 {
				return p.src[start:p.pos], c, quote != 0
			}
			p.pos++
		}
	}
	return p.src[start:p.pos], 0, quote != 0
}

func (p *cssParser) readBlock() (string, bool, bool) {
	start := p.pos
	braceDepth := 1
	var quote byte
	escaped := false
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		if quote != 0 {
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == quote {
				quote = 0
			}
			p.pos++
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
			p.pos++
		case '{':
			braceDepth++
			p.pos++
		case '}':
			braceDepth--
			if braceDepth == 0 {
				body := p.src[start:p.pos]
				p.pos++
				return body, true, false
			}
			p.pos++
		default:
			p.pos++
		}
	}
	return p.src[start:p.pos], false, quote != 0
}

func splitTopLevel(s string, sep byte) []string {
	var parts []string
	start := 0
	var quote byte
	escaped := false
	parenDepth := 0
	bracketDepth := 0
	braceDepth := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '(':
			parenDepth++
		case ')':
			if parenDepth > 0 {
				parenDepth--
			}
		case '[':
			bracketDepth++
		case ']':
			if bracketDepth > 0 {
				bracketDepth--
			}
		case '{':
			braceDepth++
		case '}':
			if braceDepth > 0 {
				braceDepth--
			}
		case sep:
			if parenDepth == 0 && bracketDepth == 0 && braceDepth == 0 {
				parts = append(parts, s[start:i])
				start = i + 1
			}
		}
	}
	parts = append(parts, s[start:])
	return parts
}

func findTopLevelColon(s string) int {
	var quote byte
	escaped := false
	parenDepth := 0
	bracketDepth := 0
	braceDepth := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '(':
			parenDepth++
		case ')':
			if parenDepth > 0 {
				parenDepth--
			}
		case '[':
			bracketDepth++
		case ']':
			if bracketDepth > 0 {
				bracketDepth--
			}
		case '{':
			braceDepth++
		case '}':
			if braceDepth > 0 {
				braceDepth--
			}
		case ':':
			if parenDepth == 0 && bracketDepth == 0 && braceDepth == 0 {
				return i
			}
		}
	}
	return -1
}

func hasAttrSubstringSelector(selector string) bool {
	var quote byte
	escaped := false
	bracketDepth := 0
	for i := 0; i < len(selector); i++ {
		c := selector[i]
		if quote != 0 {
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\\':
			if i+1 < len(selector) {
				i++
			}
		case '"', '\'':
			if bracketDepth > 0 {
				quote = c
			}
		case '[':
			bracketDepth++
		case ']':
			if bracketDepth > 0 {
				bracketDepth--
			}
		case '^', '$', '*':
			if bracketDepth > 0 && i+1 < len(selector) && selector[i+1] == '=' {
				return true
			}
		}
	}
	return false
}

type urlSpan struct {
	start int
	end   int
	url   string
}

func isAbsoluteAddress(raw string) bool {
	value := strings.TrimSpace(raw)
	if value == "" {
		return false
	}
	lower := strings.ToLower(value)
	if strings.HasPrefix(lower, "data:") {
		return false
	}
	if strings.HasPrefix(value, "//") {
		return true
	}
	colon := strings.IndexByte(value, ':')
	if colon <= 0 {
		return false
	}
	for i := 0; i < colon; i++ {
		c := value[i]
		if i == 0 {
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
				return false
			}
			continue
		}
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') || c == '+' || c == '-' || c == '.') {
			return false
		}
	}
	return true
}

func findAbsoluteURLSpans(s string) []urlSpan {
	var spans []urlSpan
	var quote byte
	escaped := false
	for i := 0; i < len(s); {
		if quote != 0 {
			if escaped {
				escaped = false
			} else if s[i] == '\\' {
				escaped = true
			} else if s[i] == quote {
				quote = 0
			}
		} else if s[i] == '"' || s[i] == '\'' {
			quote = s[i]
			i++
			continue
		}
		if quote == 0 && i+1 < len(s) && s[i] == '/' && s[i+1] == '*' {
			i += 2
			for i+1 < len(s) && !(s[i] == '*' && s[i+1] == '/') {
				i++
			}
			if i+1 < len(s) {
				i += 2
			}
			continue
		}
		if looksLikeURLFunction(s, i) {
			open := strings.IndexByte(s[i:], '(') + i
			close := findMatchingParen(s, open)
			if close < 0 {
				close = len(s)
			}
			contentStart := open + 1
			contentEnd := close
			for contentStart < contentEnd && isCSSSpace(s[contentStart]) {
				contentStart++
			}
			for contentEnd > contentStart && isCSSSpace(s[contentEnd-1]) {
				contentEnd--
			}
			if contentStart < contentEnd && (s[contentStart] == '"' || s[contentStart] == '\'') {
				q := s[contentStart]
				contentStart++
				if contentEnd > contentStart && s[contentEnd-1] == q {
					contentEnd--
				}
				for contentStart < contentEnd && isCSSSpace(s[contentStart]) {
					contentStart++
				}
				for contentEnd > contentStart && isCSSSpace(s[contentEnd-1]) {
					contentEnd--
				}
			}
			if contentStart < contentEnd {
				raw := s[contentStart:contentEnd]
				if isAbsoluteAddress(raw) {
					spans = append(spans, urlSpan{start: contentStart, end: contentEnd, url: raw})
				}
			}
			if close < len(s) {
				i = close + 1
			} else {
				i = close
			}
			continue
		}
		if s[i] == '/' && i+1 < len(s) && s[i+1] == '/' && protocolRelativeBoundary(s, i) {
			end := scanURLTokenEnd(s, i)
			raw := s[i:end]
			spans = append(spans, urlSpan{start: i, end: end, url: raw})
			i = end
			continue
		}
		if (s[i] >= 'a' && s[i] <= 'z') || (s[i] >= 'A' && s[i] <= 'Z') {
			j := i + 1
			for j < len(s) {
				c := s[j]
				if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
					(c >= '0' && c <= '9') || c == '+' || c == '-' || c == '.' {
					j++
					continue
				}
				break
			}
			if j+2 < len(s) && s[j] == ':' && s[j+1] == '/' && s[j+2] == '/' {
				end := scanURLTokenEnd(s, i)
				raw := s[i:end]
				if isAbsoluteAddress(raw) {
					spans = append(spans, urlSpan{start: i, end: end, url: raw})
				}
				i = end
				continue
			}
		}
		i++
	}
	return spans
}

func looksLikeURLFunction(s string, i int) bool {
	if i+3 >= len(s) || !strings.EqualFold(s[i:i+3], "url") {
		return false
	}
	if i > 0 && isIdentChar(s[i-1]) {
		return false
	}
	j := i + 3
	for j < len(s) && isCSSSpace(s[j]) {
		j++
	}
	return j < len(s) && s[j] == '('
}

func protocolRelativeBoundary(s string, i int) bool {
	if i == 0 {
		return true
	}
	prev := s[i-1]
	return prev != ':' && prev != '/' && prev != '.' && !isIdentChar(prev)
}

func findMatchingParen(s string, open int) int {
	depth := 0
	var quote byte
	escaped := false
	for i := open; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == quote {
				quote = 0
			}
			continue
		}
		if c == '/' && i+1 < len(s) && s[i+1] == '*' {
			i += 2
			for i+1 < len(s) && !(s[i] == '*' && s[i+1] == '/') {
				i++
			}
			if i+1 < len(s) {
				i++
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func scanURLTokenEnd(s string, start int) int {
	i := start
	for i < len(s) {
		c := s[i]
		if isCSSSpace(c) || strings.IndexByte("\"'\\<>(){};,", c) >= 0 {
			break
		}
		i++
	}
	return i
}

func collectExternalRefs(rules []Rule, imports []importRef, maxRefs int) ([]ExternalRef, error) {
	custom := make(map[string]string)
	for _, rule := range rules {
		for _, decl := range rule.Declarations {
			if isCustomProperty(decl.Property) {
				custom[decl.Property] = decl.Value
			}
		}
	}

	type occurrence struct {
		url  string
		kind string
		rule string
	}
	occurrences := make([]occurrence, 0)
	for _, imp := range imports {
		occurrences = append(occurrences, occurrence{url: imp.URL, kind: RefStylesheet, rule: imp.Rule})
	}
	for _, rule := range rules {
		for _, decl := range rule.Declarations {
			if isCustomProperty(decl.Property) {
				continue
			}
			expanded, _ := expandCustomProperties(decl.Value, custom, maxRefs)
			scanValue := expanded
			for _, span := range findAbsoluteURLSpans(scanValue) {
				occurrences = append(occurrences, occurrence{
					url:  span.url,
					kind: classifyRef(rule.Selector, decl.Property, span.url),
					rule: rule.Selector,
				})
			}
		}
	}

	refs := make([]ExternalRef, 0)
	index := make(map[string]int)
	for _, occ := range occurrences {
		if i, ok := index[occ.url]; ok {
			refs[i].Count++
			continue
		}
		if len(refs)+1 > maxRefs {
			return nil, ErrRefLimit
		}
		index[occ.url] = len(refs)
		refs = append(refs, ExternalRef{
			URL:   occ.url,
			Kind:  occ.kind,
			Rule:  occ.rule,
			Count: 1,
		})
	}
	return refs, nil
}

func isCustomProperty(property string) bool {
	return strings.HasPrefix(strings.TrimSpace(property), "--")
}

func classifyRef(ruleSelector, property, rawURL string) string {
	property = strings.ToLower(strings.TrimSpace(property))
	selector := strings.ToLower(strings.TrimSpace(ruleSelector))
	if selector == "@import" {
		return RefStylesheet
	}
	if selector == "@font-face" || strings.Contains(property, "font") {
		return RefFont
	}
	if strings.Contains(property, "image") ||
		strings.Contains(property, "background") ||
		strings.Contains(property, "mask") ||
		strings.Contains(property, "list-style") ||
		property == "cursor" ||
		property == "content" {
		return RefImage
	}
	ext := lowerURLExtension(rawURL)
	switch {
	case ext == ".css":
		return RefStylesheet
	case ext == ".woff" || ext == ".woff2" || ext == ".ttf" || ext == ".otf" || ext == ".eot":
		return RefFont
	case ext == ".png" || ext == ".jpg" || ext == ".jpeg" || ext == ".gif" ||
		ext == ".webp" || ext == ".svg" || ext == ".avif" || ext == ".ico":
		return RefImage
	case property == "src":
		return RefFont
	default:
		return RefOther
	}
}

func lowerURLExtension(raw string) string {
	value := strings.TrimSpace(raw)
	if cut := strings.IndexAny(value, "?#"); cut >= 0 {
		value = value[:cut]
	}
	slash := strings.LastIndexByte(value, '/')
	dot := strings.LastIndexByte(value, '.')
	if dot <= slash || dot == len(value)-1 {
		return ""
	}
	return strings.ToLower(value[dot:])
}

func expandCustomProperties(value string, custom map[string]string, maxDepth int) (string, bool) {
	if maxDepth <= 0 {
		return "", false
	}
	stack := make(map[string]bool)
	return expandVars(value, custom, stack, 0, maxDepth)
}

func expandVars(value string, custom map[string]string, stack map[string]bool, depth, maxDepth int) (string, bool) {
	var b strings.Builder
	complete := true
	for i := 0; i < len(value); {
		rel := findVarCall(value, i)
		if rel < 0 {
			b.WriteString(value[i:])
			break
		}
		start := i + rel
		b.WriteString(value[i:start])
		open := strings.IndexByte(value[start:], '(') + start
		close := findMatchingParen(value, open)
		if close < 0 {
			complete = false
			break
		}
		inside := value[open+1 : close]
		name, fallback, hasFallback := splitVarArguments(inside)
		name = strings.TrimSpace(name)
		propValue, exists := custom[name]
		switch {
		case !exists:
			if hasFallback {
				expanded, ok := expandVars(fallback, custom, stack, depth, maxDepth)
				b.WriteString(expanded)
				complete = complete && ok
			} else {
				complete = false
			}
		case stack[name] || depth+1 > maxDepth:
			if hasFallback {
				expanded, ok := expandVars(fallback, custom, stack, depth, maxDepth)
				b.WriteString(expanded)
				complete = complete && ok
			} else {
				complete = false
			}
		default:
			stack[name] = true
			expanded, ok := expandVars(propValue, custom, stack, depth+1, maxDepth)
			delete(stack, name)
			b.WriteString(expanded)
			complete = complete && ok
		}
		i = close + 1
	}
	return b.String(), complete
}

func findVarCall(s string, from int) int {
	for i := from; i+4 <= len(s); i++ {
		if (s[i] != 'v' && s[i] != 'V') ||
			(s[i+1] != 'a' && s[i+1] != 'A') ||
			(s[i+2] != 'r' && s[i+2] != 'R') ||
			s[i+3] != '(' {
			continue
		}
		if i > 0 && isIdentChar(s[i-1]) {
			continue
		}
		return i - from
	}
	return -1
}

func splitVarArguments(inside string) (name, fallback string, hasFallback bool) {
	var quote byte
	escaped := false
	parenDepth := 0
	for i := 0; i < len(inside); i++ {
		c := inside[i]
		if quote != 0 {
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '(':
			parenDepth++
		case ')':
			if parenDepth > 0 {
				parenDepth--
			}
		case ',':
			if parenDepth == 0 {
				return inside[:i], strings.TrimSpace(inside[i+1:]), true
			}
		}
	}
	return inside, "", false
}

func sanitizeStylesheet(src string) string {
	s := &cssSanitizer{src: src}
	var spans []urlSpan
	s.scanRuleList(false, &spans)
	if len(spans) == 0 {
		return src
	}
	sort.Slice(spans, func(i, j int) bool {
		return spans[i].start < spans[j].start
	})
	var b strings.Builder
	last := 0
	for _, span := range spans {
		if span.start < last {
			if span.end > last {
				last = span.end
			}
			continue
		}
		if span.start < 0 || span.end > len(src) || span.start >= span.end {
			continue
		}
		b.WriteString(src[last:span.start])
		last = span.end
	}
	b.WriteString(src[last:])
	return b.String()
}

type cssSanitizer struct {
	src string
	pos int
}

func (s *cssSanitizer) skipTrivia() {
	for s.pos < len(s.src) {
		if isCSSSpace(s.src[s.pos]) {
			s.pos++
			continue
		}
		if s.pos+1 < len(s.src) && s.src[s.pos] == '/' && s.src[s.pos+1] == '*' {
			s.pos += 2
			for s.pos+1 < len(s.src) && !(s.src[s.pos] == '*' && s.src[s.pos+1] == '/') {
				s.pos++
			}
			if s.pos+1 < len(s.src) {
				s.pos += 2
			} else {
				s.pos = len(s.src)
			}
			continue
		}
		break
	}
}

func (s *cssSanitizer) scanRuleList(nested bool, spans *[]urlSpan) {
	for {
		s.skipTrivia()
		if s.pos >= len(s.src) {
			return
		}
		switch s.src[s.pos] {
		case '}':
			s.pos++
			if nested {
				return
			}
		case ';':
			s.pos++
		case '@':
			s.scanAtRule(spans)
		default:
			s.scanStyleRule(spans)
		}
	}
}

func (s *cssSanitizer) scanAtRule(spans *[]urlSpan) {
	s.pos++ // @
	nameStart := s.pos
	for s.pos < len(s.src) && isIdentChar(s.src[s.pos]) {
		s.pos++
	}
	name := strings.ToLower(s.src[nameStart:s.pos])
	preludeStart := s.pos
	stopPos, stop := s.scanUntilTopLevel("{;}")
	if name == "import" {
		found := findAbsoluteURLSpans(s.src[preludeStart:stopPos])
		for i := range found {
			found[i].start += preludeStart
			found[i].end += preludeStart
		}
		*spans = append(*spans, found...)
		if stop == ';' {
			s.pos = stopPos + 1
		} else if stop == '{' {
			s.pos = stopPos + 1
			if close := s.findBlockEnd(stopPos); close < len(s.src) {
				s.pos = close + 1
			} else {
				s.pos = len(s.src)
			}
		} else {
			s.pos = stopPos
		}
		return
	}
	switch stop {
	case ';':
		s.pos = stopPos + 1
	case '{':
		open := stopPos
		close := s.findBlockEnd(open)
		if declarationAtRule(name) {
			s.collectDeclarationSpans(open+1, close, spans)
		} else if isKnownGroupAtRule(name) {
			s.pos = open + 1
			s.scanRuleList(true, spans)
		} else if hasTopLevelBlock(s.src[open+1 : close]) {
			s.pos = open + 1
			s.scanRuleList(true, spans)
		} else {
			s.collectDeclarationSpans(open+1, close, spans)
		}
		if close < len(s.src) {
			s.pos = close + 1
		} else {
			s.pos = len(s.src)
		}
	default:
		s.pos = stopPos
	}
}

func (s *cssSanitizer) scanStyleRule(spans *[]urlSpan) {
	stopPos, stop := s.scanUntilTopLevel("{;}")
	if stop != '{' {
		if stop == ';' || stop == '}' {
			s.pos = stopPos + 1
		} else {
			s.pos = stopPos
		}
		return
	}
	open := stopPos
	close := s.findBlockEnd(open)
	s.collectDeclarationSpans(open+1, close, spans)
	if close < len(s.src) {
		s.pos = close + 1
	} else {
		s.pos = len(s.src)
	}
}

func declarationAtRule(name string) bool {
	switch name {
	case "font-face", "page", "viewport", "-ms-viewport", "counter-style", "property":
		return true
	default:
		return false
	}
}

func hasTopLevelBlock(body string) bool {
	var quote byte
	escaped := false
	parenDepth := 0
	bracketDepth := 0
	for i := 0; i < len(body); i++ {
		c := body[i]
		if quote != 0 {
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '(':
			parenDepth++
		case ')':
			if parenDepth > 0 {
				parenDepth--
			}
		case '[':
			bracketDepth++
		case ']':
			if bracketDepth > 0 {
				bracketDepth--
			}
		case '{':
			if parenDepth == 0 && bracketDepth == 0 {
				return true
			}
		}
	}
	return false
}

func (s *cssSanitizer) collectDeclarationSpans(start, end int, spans *[]urlSpan) {
	if start < 0 {
		start = 0
	}
	if end > len(s.src) {
		end = len(s.src)
	}
	if start >= end {
		return
	}
	segments := splitTopLevel(s.src[start:end], ';')
	offset := start
	for _, segment := range segments {
		colon := findTopLevelColon(segment)
		if colon >= 0 {
			valueStart := offset + colon + 1
			valueEnd := offset + len(segment)
			found := findAbsoluteURLSpans(s.src[valueStart:valueEnd])
			for i := range found {
				found[i].start += valueStart
				found[i].end += valueStart
			}
			*spans = append(*spans, found...)
		}
		offset += len(segment) + 1
	}
}

func (s *cssSanitizer) scanUntilTopLevel(stops string) (int, byte) {
	var quote byte
	escaped := false
	parenDepth := 0
	bracketDepth := 0
	for i := s.pos; i < len(s.src); {
		c := s.src[i]
		if quote != 0 {
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == quote {
				quote = 0
			}
			i++
			continue
		}
		if c == '/' && i+1 < len(s.src) && s.src[i+1] == '*' {
			i += 2
			for i+1 < len(s.src) && !(s.src[i] == '*' && s.src[i+1] == '/') {
				i++
			}
			if i+1 < len(s.src) {
				i += 2
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '(':
			parenDepth++
		case ')':
			if parenDepth > 0 {
				parenDepth--
			}
		case '[':
			bracketDepth++
		case ']':
			if bracketDepth > 0 {
				bracketDepth--
			}
		default:
			if parenDepth == 0 && bracketDepth == 0 && strings.IndexByte(stops, c) >= 0 {
				return i, c
			}
		}
		i++
	}
	return len(s.src), 0
}

func (s *cssSanitizer) findBlockEnd(open int) int {
	depth := 1
	var quote byte
	escaped := false
	for i := open + 1; i < len(s.src); {
		c := s.src[i]
		if quote != 0 {
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == quote {
				quote = 0
			}
			i++
			continue
		}
		if c == '/' && i+1 < len(s.src) && s.src[i+1] == '*' {
			i += 2
			for i+1 < len(s.src) && !(s.src[i] == '*' && s.src[i+1] == '/') {
				i++
			}
			if i+1 < len(s.src) {
				i += 2
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
		i++
	}
	return len(s.src)
}
