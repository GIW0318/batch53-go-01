package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
)

var (
	ErrInvalidDataset        = errors.New("invalid dataset id")
	ErrDatasetNotFound       = errors.New("dataset not found")
	ErrMissingTransferSyntax = errors.New("missing transfer syntax")
	ErrUnsupportedSyntax     = errors.New("unsupported transfer syntax")
	ErrInvalidTag            = errors.New("invalid element tag")
	ErrElementLimit          = errors.New("element limit exceeded")
	ErrSequenceDepth         = errors.New("sequence depth exceeded")
	ErrUndefinedLength       = errors.New("undefined length without delimiter")
	ErrMalformedLength       = errors.New("malformed element length")
	ErrElementNotFound       = errors.New("element not found")
	ErrNotSequence           = errors.New("element is not a sequence")
	ErrPixelBudget           = errors.New("pixel budget exceeded")
	ErrSnapshotTooLarge      = errors.New("snapshot too large")
	ErrBadSnapshot           = errors.New("malformed snapshot payload")
)

// Transfer syntaxes understood by the parser.
const (
	SyntaxExplicitLE = "explicit_le"
	SyntaxImplicitLE = "implicit_le"
	SyntaxExplicitBE = "explicit_be"
)

// Audit status values.
const (
	StatusClean   = "clean"
	StatusFlagged = "flagged"
)

// PixelTag is the tag of the pixel data element.
const PixelTag = "7FE0,0010"

const snapshotVersion = 1

// DicomConfig carries the hard limits of one auditor.
type DicomConfig struct {
	MaxElements      int
	MaxSequenceDepth int
	MaxElementLength int
	MaxPixelBytes    int
	MaxSnapshotBytes int
}

// FileMeta is the file meta information of one dataset.
type FileMeta struct {
	TransferSyntax string
	Encapsulated   bool
}

// Element is one data element, possibly a sequence with nested items.
type Element struct {
	Tag             string
	VR              string
	Length          int
	UndefinedLength bool
	Delimiter       bool
	Value           []byte
	Items           []Element
}

// ElementRef is one flattened element reference.
type ElementRef struct {
	Tag     string
	VR      string
	Path    string
	Depth   int
	Length  int
	Private bool
}

// PixelInfo reports where the pixel data element sits.
type PixelInfo struct {
	Tag          string
	Length       int
	Encapsulated bool
}

// DicomVerdict summarises the audit of one dataset.
type DicomVerdict struct {
	Dataset     string
	Status      string
	Elements    int
	PrivateTags int
	Findings    []string
}

// dataset is one registered dataset with its file meta information.
type dataset struct {
	meta     FileMeta
	elements []Element
}

// DicomDatasetAuditor keeps registered datasets and their audit results.
type DicomDatasetAuditor struct {
	mu       sync.RWMutex
	cfg      DicomConfig
	datasets map[string]dataset
}

// NewDicomDatasetAuditor builds an empty auditor with the given limits.
func NewDicomDatasetAuditor(cfg DicomConfig) *DicomDatasetAuditor {
	return &DicomDatasetAuditor{cfg: cfg, datasets: make(map[string]dataset)}
}

// RegisterDataset stores one dataset together with its file meta information.
func (a *DicomDatasetAuditor) RegisterDataset(datasetID string, meta FileMeta, elements []Element) error {
	if strings.TrimSpace(datasetID) == "" {
		return ErrInvalidDataset
	}
	if meta.TransferSyntax == "" {
		return ErrMissingTransferSyntax
	}
	switch meta.TransferSyntax {
	case SyntaxExplicitLE, SyntaxImplicitLE, SyntaxExplicitBE:
	default:
		return ErrUnsupportedSyntax
	}
	count := 0
	if err := a.validateElements(elements, 1, &count); err != nil {
		return err
	}
	ds := dataset{meta: meta, elements: cloneElements(elements)}
	a.mu.Lock()
	a.datasets[datasetID] = ds
	a.mu.Unlock()
	return nil
}

// ParseFileMeta reports the stored file meta information.
func (a *DicomDatasetAuditor) ParseFileMeta(datasetID string) (FileMeta, error) {
	a.mu.RLock()
	ds, ok := a.datasets[datasetID]
	a.mu.RUnlock()
	if !ok {
		return FileMeta{}, ErrDatasetNotFound
	}
	return ds.meta, nil
}

// WalkElements lists every element in depth first document order.
func (a *DicomDatasetAuditor) WalkElements(datasetID string) ([]ElementRef, error) {
	a.mu.RLock()
	ds, ok := a.datasets[datasetID]
	a.mu.RUnlock()
	if !ok {
		return nil, ErrDatasetNotFound
	}
	refs := make([]ElementRef, 0)
	walkRefs(ds.elements, "", 1, &refs)
	return refs, nil
}

// ExpandSequence lists the direct children of the sequence at the given path.
func (a *DicomDatasetAuditor) ExpandSequence(datasetID string, path string) ([]ElementRef, error) {
	a.mu.RLock()
	ds, ok := a.datasets[datasetID]
	a.mu.RUnlock()
	if !ok {
		return nil, ErrDatasetNotFound
	}
	el, parentPath, depth := findElement(ds.elements, strings.Split(path, "/"), "", 1)
	if el == nil {
		return nil, ErrElementNotFound
	}
	if el.VR != "SQ" && len(el.Items) == 0 {
		return nil, ErrNotSequence
	}
	children := make([]ElementRef, 0, len(el.Items))
	for _, child := range el.Items {
		children = append(children, ElementRef{
			Tag:     child.Tag,
			VR:      child.VR,
			Path:    parentPath + "/" + child.Tag,
			Depth:   depth + 1,
			Length:  child.Length,
			Private: isPrivateTag(child.Tag),
		})
	}
	return children, nil
}

// ElementAt resolves one element by its slash separated path.
func (a *DicomDatasetAuditor) ElementAt(datasetID string, path string) (ElementRef, bool) {
	a.mu.RLock()
	ds, ok := a.datasets[datasetID]
	a.mu.RUnlock()
	if !ok {
		return ElementRef{}, false
	}
	el, fullPath, depth := findElement(ds.elements, strings.Split(path, "/"), "", 1)
	if el == nil {
		return ElementRef{}, false
	}
	return ElementRef{
		Tag:     el.Tag,
		VR:      el.VR,
		Path:    fullPath,
		Depth:   depth,
		Length:  el.Length,
		Private: isPrivateTag(el.Tag),
	}, true
}

// PrivateTags lists the private elements of one dataset.
func (a *DicomDatasetAuditor) PrivateTags(datasetID string) []ElementRef {
	refs, err := a.WalkElements(datasetID)
	if err != nil {
		return nil
	}
	private := make([]ElementRef, 0)
	for _, ref := range refs {
		if ref.Private {
			private = append(private, ref)
		}
	}
	return private
}

// LocatePixelData reports the pixel data element of one dataset.
func (a *DicomDatasetAuditor) LocatePixelData(datasetID string) (PixelInfo, error) {
	a.mu.RLock()
	ds, ok := a.datasets[datasetID]
	a.mu.RUnlock()
	if !ok {
		return PixelInfo{}, ErrDatasetNotFound
	}
	el := findByTag(ds.elements, PixelTag)
	if el == nil {
		return PixelInfo{}, ErrElementNotFound
	}
	encapsulated := ds.meta.Encapsulated || el.UndefinedLength
	if !encapsulated && a.cfg.MaxPixelBytes > 0 && el.Length > a.cfg.MaxPixelBytes {
		return PixelInfo{}, ErrPixelBudget
	}
	return PixelInfo{Tag: PixelTag, Length: el.Length, Encapsulated: encapsulated}, nil
}

// AuditVerdict aggregates the audit of one dataset.
func (a *DicomDatasetAuditor) AuditVerdict(datasetID string) (DicomVerdict, error) {
	refs, err := a.WalkElements(datasetID)
	if err != nil {
		return DicomVerdict{}, err
	}
	verdict := DicomVerdict{Dataset: datasetID, Status: StatusClean, Elements: len(refs)}
	for _, ref := range refs {
		if ref.Private {
			verdict.PrivateTags++
			verdict.Findings = append(verdict.Findings, fmt.Sprintf("private tag %s at %s", ref.Tag, ref.Path))
		}
	}
	if verdict.PrivateTags > 0 {
		verdict.Status = StatusFlagged
	}
	return verdict, nil
}

// snapshotPayload is the serialised auditor state.
type snapshotPayload struct {
	Version  int                       `json:"version"`
	Datasets map[string]snapshotRecord `json:"datasets"`
}

type snapshotRecord struct {
	Meta     FileMeta  `json:"meta"`
	Elements []Element `json:"elements"`
}

// ExportSnapshot serialises the whole auditor state.
func (a *DicomDatasetAuditor) ExportSnapshot() ([]byte, error) {
	a.mu.RLock()
	payload := snapshotPayload{Version: snapshotVersion, Datasets: make(map[string]snapshotRecord, len(a.datasets))}
	for id, ds := range a.datasets {
		payload.Datasets[id] = snapshotRecord{Meta: ds.meta, Elements: ds.elements}
	}
	a.mu.RUnlock()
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
func (a *DicomDatasetAuditor) RestoreSnapshot(data []byte) error {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}
	if payload.Version != snapshotVersion || payload.Datasets == nil {
		return ErrBadSnapshot
	}
	next := make(map[string]dataset, len(payload.Datasets))
	for id, rec := range payload.Datasets {
		next[id] = dataset{meta: rec.Meta, elements: rec.Elements}
	}
	a.mu.Lock()
	a.datasets = next
	a.mu.Unlock()
	return nil
}

// validateElements checks one element tree against the hard limits.
func (a *DicomDatasetAuditor) validateElements(elements []Element, depth int, count *int) error {
	if a.cfg.MaxSequenceDepth > 0 && depth > a.cfg.MaxSequenceDepth {
		return ErrSequenceDepth
	}
	for i := range elements {
		el := &elements[i]
		if !validTag(el.Tag) {
			return ErrInvalidTag
		}
		*count++
		if a.cfg.MaxElements > 0 && *count > a.cfg.MaxElements {
			return ErrElementLimit
		}
		if el.Length < -1 {
			return ErrMalformedLength
		}
		if a.cfg.MaxElementLength > 0 && el.Length > a.cfg.MaxElementLength {
			return ErrMalformedLength
		}
		if (el.UndefinedLength || el.Length == -1) && !el.Delimiter {
			return ErrUndefinedLength
		}
		if err := a.validateElements(el.Items, depth+1, count); err != nil {
			return err
		}
	}
	return nil
}

// validTag reports whether tag is two comma separated four digit hex groups.
func validTag(tag string) bool {
	if len(tag) != 9 || tag[4] != ',' {
		return false
	}
	for i := 0; i < len(tag); i++ {
		if i == 4 {
			continue
		}
		if !isHexByte(tag[i]) {
			return false
		}
	}
	return true
}

func isHexByte(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

// isPrivateTag reports whether the group number of the tag is odd.
func isPrivateTag(tag string) bool {
	if !validTag(tag) {
		return false
	}
	group, err := parseHex(tag[:4])
	if err != nil {
		return false
	}
	return group&1 == 1
}

func parseHex(s string) (int64, error) {
	var v int64
	for i := 0; i < len(s); i++ {
		b := s[i]
		var d int64
		switch {
		case b >= '0' && b <= '9':
			d = int64(b - '0')
		case b >= 'a' && b <= 'f':
			d = int64(b-'a') + 10
		case b >= 'A' && b <= 'F':
			d = int64(b-'A') + 10
		default:
			return 0, ErrInvalidTag
		}
		v = v*16 + d
	}
	return v, nil
}

// cloneElements deep copies an element tree so callers cannot mutate state.
func cloneElements(elements []Element) []Element {
	out := make([]Element, len(elements))
	for i, el := range elements {
		out[i] = el
		if el.Value != nil {
			out[i].Value = append([]byte(nil), el.Value...)
		}
		out[i].Items = cloneElements(el.Items)
	}
	return out
}

// walkRefs flattens an element tree in depth first document order.
func walkRefs(elements []Element, parentPath string, depth int, refs *[]ElementRef) {
	for _, el := range elements {
		path := el.Tag
		if parentPath != "" {
			path = parentPath + "/" + el.Tag
		}
		*refs = append(*refs, ElementRef{
			Tag:     el.Tag,
			VR:      el.VR,
			Path:    path,
			Depth:   depth,
			Length:  el.Length,
			Private: isPrivateTag(el.Tag),
		})
		walkRefs(el.Items, path, depth+1, refs)
	}
}

// findElement resolves a slash separated tag path to an element.
func findElement(elements []Element, segments []string, parentPath string, depth int) (*Element, string, int) {
	if len(segments) == 0 {
		return nil, "", 0
	}
	for i := range elements {
		if elements[i].Tag != segments[0] {
			continue
		}
		path := elements[i].Tag
		if parentPath != "" {
			path = parentPath + "/" + elements[i].Tag
		}
		if len(segments) == 1 {
			return &elements[i], path, depth
		}
		return findElement(elements[i].Items, segments[1:], path, depth+1)
	}
	return nil, "", 0
}

// findByTag locates the first element with the given tag in document order.
func findByTag(elements []Element, tag string) *Element {
	for i := range elements {
		if elements[i].Tag == tag {
			return &elements[i]
		}
		if found := findByTag(elements[i].Items, tag); found != nil {
			return found
		}
	}
	return nil
}
