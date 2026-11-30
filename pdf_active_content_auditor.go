package task

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidDocument   = errors.New("invalid document id")
	ErrDocumentNotFound  = errors.New("document not found")
	ErrMalformedXref     = errors.New("malformed cross reference")
	ErrObjectLimit       = errors.New("object limit exceeded")
	ErrObjectNotFound    = errors.New("object not found")
	ErrBudgetExceeded    = errors.New("decompression budget exceeded")
	ErrUnsupportedFilter = errors.New("unsupported stream filter")
	ErrDepthExceeded     = errors.New("action chain depth exceeded")
	ErrActionCycle       = errors.New("action chain cycle detected")
	ErrSnapshotTooLarge  = errors.New("snapshot too large")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// Cross reference styles accepted by RegisterDocument.
const (
	XrefClassic = "classic"
	XrefStream  = "stream"
)

// Object kinds reported by the parser.
const (
	KindCatalog      = "catalog"
	KindPage         = "page"
	KindAction       = "action"
	KindJavaScript   = "javascript"
	KindLaunch       = "launch"
	KindEmbeddedFile = "embedded_file"
	KindOther        = "other"
)

// Stream filters understood by DecodeStream.
const (
	FilterNone  = ""
	FilterFlate = "flate"
)

// Verdict status values.
const (
	StatusClean     = "clean"
	StatusRisky     = "risky"
	StatusUnaudited = "unaudited"
)

// AuditConfig carries the hard limits of one auditor.
type AuditConfig struct {
	MaxObjects       int
	DecompressBudget int
	MaxActionDepth   int
	MaxSnapshotBytes int
}

// PdfObject is one object entry supplied with a document revision.
type PdfObject struct {
	Number         int
	Kind           string
	Ref            int
	Filter         string
	Payload        []byte
	InObjectStream bool
}

// DocRevision is one increment of a document.
type DocRevision struct {
	Objects []PdfObject
}

// PdfDocument is the extracted description of a document handed to the auditor.
type PdfDocument struct {
	Revisions []DocRevision
	Encrypted bool
	XrefStyle string
}

// ObjectGeneration is one generation of an object number.
type ObjectGeneration struct {
	Number     int
	Generation int
	Kind       string
	Hash       string
	Active     bool
}

// ActionStep is one hop of an expanded action chain.
type ActionStep struct {
	From  int
	To    int
	Kind  string
	Depth int
}

// AuditVerdict summarises the active content of one document.
type AuditVerdict struct {
	Status   string
	Objects  int
	Active   int
	Findings []string
}

type objectRecord struct {
	Number         int
	Generation     int
	Kind           string
	Ref            int
	Filter         string
	Payload        []byte
	InObjectStream bool
	Hash           string
}

func (r objectRecord) generation(active bool) ObjectGeneration {
	return ObjectGeneration{
		Number:     r.Number,
		Generation: r.Generation,
		Kind:       r.Kind,
		Hash:       r.Hash,
		Active:     active,
	}
}

type documentState struct {
	xrefStyle string
	encrypted bool
	records   []objectRecord
	byNumber  map[int][]int
	latest    map[int]int
	marks     map[int]string
}

func (d *documentState) resolve(number int) (objectRecord, bool) {
	idx, ok := d.latest[number]
	if !ok {
		return objectRecord{}, false
	}
	return d.records[idx], true
}

// PdfActiveContentAuditor keeps registered documents and their findings.
type PdfActiveContentAuditor struct {
	cfg AuditConfig

	mu           sync.RWMutex
	docs         map[string]*documentState
	totalObjects int
}

// NewPdfActiveContentAuditor builds an empty auditor with the given limits.
func NewPdfActiveContentAuditor(cfg AuditConfig) *PdfActiveContentAuditor {
	return &PdfActiveContentAuditor{
		cfg:  cfg,
		docs: make(map[string]*documentState),
	}
}

func cloneBytes(b []byte) []byte {
	if b == nil {
		return nil
	}
	return append([]byte(nil), b...)
}

func hashWriteString(h io.Writer, s string) {
	var size [8]byte
	binary.LittleEndian.PutUint64(size[:], uint64(len(s)))
	_, _ = h.Write(size[:])
	_, _ = h.Write([]byte(s))
}

func objectDigest(obj PdfObject, payload []byte) string {
	h := sha256.New()
	var size [8]byte
	binary.LittleEndian.PutUint64(size[:], uint64(obj.Number))
	_, _ = h.Write(size[:])
	hashWriteString(h, obj.Kind)
	binary.LittleEndian.PutUint64(size[:], uint64(obj.Ref))
	_, _ = h.Write(size[:])
	hashWriteString(h, obj.Filter)
	if obj.InObjectStream {
		_, _ = h.Write([]byte{1})
	} else {
		_, _ = h.Write([]byte{0})
	}
	binary.LittleEndian.PutUint64(size[:], uint64(len(payload)))
	_, _ = h.Write(size[:])
	_, _ = h.Write(payload)
	return hex.EncodeToString(h.Sum(nil))
}

func buildDocumentState(doc PdfDocument) (*documentState, error) {
	if doc.XrefStyle != XrefClassic && doc.XrefStyle != XrefStream {
		return nil, ErrMalformedXref
	}
	if len(doc.Revisions) == 0 {
		return nil, ErrMalformedXref
	}

	st := &documentState{
		xrefStyle: doc.XrefStyle,
		encrypted: doc.Encrypted,
		byNumber:  make(map[int][]int),
		marks:     make(map[int]string),
	}

	for revisionIndex, revision := range doc.Revisions {
		generation := revisionIndex + 1
		seen := make(map[int]struct{}, len(revision.Objects))
		for _, obj := range revision.Objects {
			if obj.Number <= 0 {
				return nil, ErrMalformedXref
			}
			if _, exists := seen[obj.Number]; exists {
				return nil, ErrMalformedXref
			}
			seen[obj.Number] = struct{}{}

			payload := cloneBytes(obj.Payload)
			record := objectRecord{
				Number:         obj.Number,
				Generation:     generation,
				Kind:           obj.Kind,
				Ref:            obj.Ref,
				Filter:         obj.Filter,
				Payload:        payload,
				InObjectStream: obj.InObjectStream,
			}
			record.Hash = objectDigest(obj, payload)

			index := len(st.records)
			st.records = append(st.records, record)
			st.byNumber[obj.Number] = append(st.byNumber[obj.Number], index)
		}
	}

	st.latest = make(map[int]int, len(st.byNumber))
	for number, indexes := range st.byNumber {
		st.latest[number] = indexes[len(indexes)-1]
	}
	return st, nil
}

// RegisterDocument stores a document under the given identifier.
func (a *PdfActiveContentAuditor) RegisterDocument(docID string, doc PdfDocument) error {
	if strings.TrimSpace(docID) == "" {
		return ErrInvalidDocument
	}

	st, err := buildDocumentState(doc)
	if err != nil {
		return err
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	oldCount := 0
	if old, ok := a.docs[docID]; ok {
		oldCount = len(old.records)
	}
	newTotal := a.totalObjects - oldCount + len(st.records)
	if newTotal > a.cfg.MaxObjects {
		return ErrObjectLimit
	}

	a.docs[docID] = st
	a.totalObjects = newTotal
	return nil
}

func (a *PdfActiveContentAuditor) sortedIDsLocked() []string {
	ids := make([]string, 0, len(a.docs))
	for id := range a.docs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func (a *PdfActiveContentAuditor) documentLocked(docID string) (*documentState, error) {
	st, ok := a.docs[docID]
	if !ok {
		return nil, ErrDocumentNotFound
	}
	return st, nil
}

// DocumentIDs lists the registered document identifiers in sorted order.
func (a *PdfActiveContentAuditor) DocumentIDs() []string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.sortedIDsLocked()
}

// ParseObjects resolves the object graph and reports every generation.
func (a *PdfActiveContentAuditor) ParseObjects(docID string) ([]ObjectGeneration, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	st, err := a.documentLocked(docID)
	if err != nil {
		return nil, err
	}

	generations := make([]ObjectGeneration, len(st.records))
	for i, record := range st.records {
		generations[i] = record.generation(st.latest[record.Number] == i)
	}
	return generations, nil
}

// ResolveObject returns the active generation of one object number.
func (a *PdfActiveContentAuditor) ResolveObject(docID string, number int) (ObjectGeneration, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	st, err := a.documentLocked(docID)
	if err != nil {
		return ObjectGeneration{}, false
	}
	record, ok := st.resolve(number)
	if !ok {
		return ObjectGeneration{}, false
	}
	return record.generation(true), true
}

// ObjectGenerations returns every known generation of one object number.
func (a *PdfActiveContentAuditor) ObjectGenerations(docID string, number int) ([]ObjectGeneration, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	st, err := a.documentLocked(docID)
	if err != nil {
		return nil, err
	}
	indexes := st.byNumber[number]
	if len(indexes) == 0 {
		return nil, ErrObjectNotFound
	}

	generations := make([]ObjectGeneration, len(indexes))
	for i, index := range indexes {
		generations[i] = st.records[index].generation(index == st.latest[number])
	}
	return generations, nil
}

func inflateStream(payload []byte, budget int) ([]byte, error) {
	if budget < 0 {
		return nil, ErrBudgetExceeded
	}

	reader, err := zlib.NewReader(bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("decode flate stream: %w", err)
	}
	defer reader.Close()

	limit := int64(budget)
	var limited io.Reader = reader
	if limit < math.MaxInt64 {
		limited = io.LimitReader(reader, limit+1)
	}
	out, err := io.ReadAll(limited)
	if err != nil {
		return nil, fmt.Errorf("decode flate stream: %w", err)
	}
	if int64(len(out)) > limit {
		return nil, ErrBudgetExceeded
	}
	return out, nil
}

// DecodeStream returns the decoded bytes of a stream object.
func (a *PdfActiveContentAuditor) DecodeStream(docID string, number int, budget int) ([]byte, error) {
	a.mu.RLock()
	st, err := a.documentLocked(docID)
	if err != nil {
		a.mu.RUnlock()
		return nil, err
	}
	record, ok := st.resolve(number)
	if !ok {
		a.mu.RUnlock()
		return nil, ErrObjectNotFound
	}
	filter := record.Filter
	payload := cloneBytes(record.Payload)
	a.mu.RUnlock()

	if a.cfg.DecompressBudget < budget {
		budget = a.cfg.DecompressBudget
	}

	switch filter {
	case FilterNone:
		if budget < 0 || len(payload) > budget {
			return nil, ErrBudgetExceeded
		}
		return payload, nil
	case FilterFlate:
		return inflateStream(payload, budget)
	default:
		return nil, ErrUnsupportedFilter
	}
}

// ExpandActionChain follows the reference chain starting at the given object.
func (a *PdfActiveContentAuditor) ExpandActionChain(docID string, start int, maxDepth int) ([]ActionStep, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	st, err := a.documentLocked(docID)
	if err != nil {
		return nil, err
	}
	if _, ok := st.latest[start]; !ok {
		return nil, ErrObjectNotFound
	}

	limit := maxDepth
	if a.cfg.MaxActionDepth < limit {
		limit = a.cfg.MaxActionDepth
	}

	steps := make([]ActionStep, 0)
	visited := map[int]struct{}{start: {}}
	current := start

	for {
		record, ok := st.resolve(current)
		if !ok {
			return steps, ErrObjectNotFound
		}
		if record.Ref == 0 {
			break
		}

		nextDepth := len(steps) + 1
		if nextDepth > limit {
			return steps, ErrDepthExceeded
		}
		if _, seen := visited[record.Ref]; seen {
			return steps, ErrActionCycle
		}
		target, ok := st.resolve(record.Ref)
		if !ok {
			return steps, ErrObjectNotFound
		}

		steps = append(steps, ActionStep{
			From:  current,
			To:    record.Ref,
			Kind:  target.Kind,
			Depth: nextDepth,
		})
		visited[record.Ref] = struct{}{}
		current = record.Ref
	}
	return steps, nil
}

// MarkActiveContent records one active content finding for an object.
func (a *PdfActiveContentAuditor) MarkActiveContent(docID string, number int, kind string) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	st, err := a.documentLocked(docID)
	if err != nil {
		return err
	}
	if len(st.byNumber[number]) == 0 {
		return ErrObjectNotFound
	}
	if _, exists := st.marks[number]; exists {
		return nil
	}
	st.marks[number] = kind
	return nil
}

// Verdict aggregates the findings of one document.
func (a *PdfActiveContentAuditor) Verdict(docID string) (AuditVerdict, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	st, err := a.documentLocked(docID)
	if err != nil {
		return AuditVerdict{}, err
	}

	numbers := make([]int, 0, len(st.marks))
	for number := range st.marks {
		numbers = append(numbers, number)
	}
	sort.Ints(numbers)

	findings := make([]string, 0, len(numbers))
	for _, number := range numbers {
		findings = append(findings, fmt.Sprintf("object %d: %s", number, st.marks[number]))
	}

	status := StatusClean
	if len(findings) > 0 {
		status = StatusRisky
	}
	if st.encrypted {
		status = StatusUnaudited
	}

	return AuditVerdict{
		Status:   status,
		Objects:  len(st.byNumber),
		Active:   len(findings),
		Findings: findings,
	}, nil
}

var snapshotMagic = [8]byte{'P', 'D', 'F', 'A', 'C', '0', '0', '1'}

const snapshotHeaderSize = 8 + sha256.Size

func snapshotStringSize(s string) uint64 {
	return 8 + uint64(len(s))
}

func snapshotBytesSize(b []byte) uint64 {
	return 8 + uint64(len(b))
}

func (a *PdfActiveContentAuditor) snapshotBodySizeLocked(ids []string) uint64 {
	var size uint64 = 8
	for _, id := range ids {
		st := a.docs[id]
		size += snapshotStringSize(id)
		size += snapshotStringSize(st.xrefStyle)
		size++
		size += 8
		for _, record := range st.records {
			size += 8 // number
			size += 8 // generation
			size += snapshotStringSize(record.Kind)
			size += 8 // ref
			size += snapshotStringSize(record.Filter)
			size++ // in object stream
			size += snapshotBytesSize(record.Payload)
			size += snapshotStringSize(record.Hash)
		}
		size += 8
		for _, kind := range st.marks {
			size += 8 // object number
			size += snapshotStringSize(kind)
		}
	}
	return size
}

func putUint64(dst []byte, offset int, value uint64) int {
	binary.LittleEndian.PutUint64(dst[offset:offset+8], value)
	return offset + 8
}

func putInt64(dst []byte, offset int, value int64) int {
	binary.LittleEndian.PutUint64(dst[offset:offset+8], uint64(value))
	return offset + 8
}

func putString(dst []byte, offset int, value string) int {
	offset = putUint64(dst, offset, uint64(len(value)))
	copy(dst[offset:offset+len(value)], value)
	return offset + len(value)
}

func putBytes(dst []byte, offset int, value []byte) int {
	offset = putUint64(dst, offset, uint64(len(value)))
	copy(dst[offset:offset+len(value)], value)
	return offset + len(value)
}

// ExportSnapshot serialises the whole auditor state.
func (a *PdfActiveContentAuditor) ExportSnapshot() ([]byte, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	ids := a.sortedIDsLocked()
	bodySize := a.snapshotBodySizeLocked(ids)
	totalSize := uint64(snapshotHeaderSize) + bodySize
	if a.cfg.MaxSnapshotBytes < 0 || totalSize > uint64(a.cfg.MaxSnapshotBytes) {
		return nil, ErrSnapshotTooLarge
	}
	maxInt := uint64(^uint(0) >> 1)
	if totalSize > maxInt {
		return nil, ErrSnapshotTooLarge
	}

	out := make([]byte, int(totalSize))
	copy(out[:8], snapshotMagic[:])
	body := out[snapshotHeaderSize:]
	offset := 0

	offset = putUint64(body, offset, uint64(len(ids)))
	for _, id := range ids {
		st := a.docs[id]
		offset = putString(body, offset, id)
		offset = putString(body, offset, st.xrefStyle)
		var encrypted byte
		if st.encrypted {
			encrypted = 1
		}
		body[offset] = encrypted
		offset++
		offset = putUint64(body, offset, uint64(len(st.records)))
		for _, record := range st.records {
			offset = putInt64(body, offset, int64(record.Number))
			offset = putInt64(body, offset, int64(record.Generation))
			offset = putString(body, offset, record.Kind)
			offset = putInt64(body, offset, int64(record.Ref))
			offset = putString(body, offset, record.Filter)
			var inStream byte
			if record.InObjectStream {
				inStream = 1
			}
			body[offset] = inStream
			offset++
			offset = putBytes(body, offset, record.Payload)
			offset = putString(body, offset, record.Hash)
		}

		numbers := make([]int, 0, len(st.marks))
		for number := range st.marks {
			numbers = append(numbers, number)
		}
		sort.Ints(numbers)
		offset = putUint64(body, offset, uint64(len(numbers)))
		for _, number := range numbers {
			offset = putInt64(body, offset, int64(number))
			offset = putString(body, offset, st.marks[number])
		}
	}

	if offset != len(body) {
		return nil, errors.New("snapshot size mismatch")
	}
	sum := sha256.Sum256(body)
	copy(out[8:snapshotHeaderSize], sum[:])
	return out, nil
}

type snapshotReader struct {
	data []byte
	off  int
}

func (r *snapshotReader) remaining() int {
	return len(r.data) - r.off
}

func (r *snapshotReader) readUint64() (uint64, bool) {
	if r.remaining() < 8 {
		return 0, false
	}
	value := binary.LittleEndian.Uint64(r.data[r.off : r.off+8])
	r.off += 8
	return value, true
}

func (r *snapshotReader) readByte() (byte, bool) {
	if r.remaining() < 1 {
		return 0, false
	}
	value := r.data[r.off]
	r.off++
	return value, true
}

func (r *snapshotReader) readString() (string, error) {
	length, ok := r.readUint64()
	if !ok || length > uint64(r.remaining()) {
		return "", ErrBadSnapshot
	}
	value := string(r.data[r.off : r.off+int(length)])
	r.off += int(length)
	return value, nil
}

func (r *snapshotReader) readBytes() ([]byte, error) {
	length, ok := r.readUint64()
	if !ok || length > uint64(r.remaining()) {
		return nil, ErrBadSnapshot
	}
	value := cloneBytes(r.data[r.off : r.off+int(length)])
	r.off += int(length)
	return value, nil
}

func (r *snapshotReader) readInt() (int, error) {
	value, ok := r.readUint64()
	if !ok {
		return 0, ErrBadSnapshot
	}
	signed := int64(value)
	converted := int(signed)
	if int64(converted) != signed {
		return 0, ErrBadSnapshot
	}
	return converted, nil
}

func (r *snapshotReader) readBool() (bool, error) {
	value, ok := r.readByte()
	if !ok || value > 1 {
		return false, ErrBadSnapshot
	}
	return value == 1, nil
}

// RestoreSnapshot replaces the auditor state from a snapshot payload.
func (a *PdfActiveContentAuditor) RestoreSnapshot(data []byte) error {
	if len(data) < snapshotHeaderSize {
		return ErrBadSnapshot
	}
	if !bytes.Equal(data[:8], snapshotMagic[:]) {
		return ErrBadSnapshot
	}
	body := data[snapshotHeaderSize:]
	sum := sha256.Sum256(body)
	if !bytes.Equal(data[8:snapshotHeaderSize], sum[:]) {
		return ErrBadSnapshot
	}

	reader := &snapshotReader{data: body}
	docCount, ok := reader.readUint64()
	if !ok || docCount > uint64(reader.remaining()) {
		return ErrBadSnapshot
	}

	newDocs := make(map[string]*documentState, int(docCount))
	for di := uint64(0); di < docCount; di++ {
		id, err := reader.readString()
		if err != nil || strings.TrimSpace(id) == "" {
			return ErrBadSnapshot
		}
		if _, exists := newDocs[id]; exists {
			return ErrBadSnapshot
		}
		xrefStyle, err := reader.readString()
		if err != nil || (xrefStyle != XrefClassic && xrefStyle != XrefStream) {
			return ErrBadSnapshot
		}
		encrypted, err := reader.readBool()
		if err != nil {
			return ErrBadSnapshot
		}

		entryCount, ok := reader.readUint64()
		if !ok || entryCount > uint64(reader.remaining()) {
			return ErrBadSnapshot
		}

		st := &documentState{
			xrefStyle: xrefStyle,
			encrypted: encrypted,
			byNumber:  make(map[int][]int),
			marks:     make(map[int]string),
		}
		for ei := uint64(0); ei < entryCount; ei++ {
			number, err := reader.readInt()
			if err != nil || number <= 0 {
				return ErrBadSnapshot
			}
			generation, err := reader.readInt()
			if err != nil || generation <= 0 {
				return ErrBadSnapshot
			}
			kind, err := reader.readString()
			if err != nil {
				return ErrBadSnapshot
			}
			ref, err := reader.readInt()
			if err != nil {
				return ErrBadSnapshot
			}
			filter, err := reader.readString()
			if err != nil {
				return ErrBadSnapshot
			}
			inObjectStream, err := reader.readBool()
			if err != nil {
				return ErrBadSnapshot
			}
			payload, err := reader.readBytes()
			if err != nil {
				return ErrBadSnapshot
			}
			hash, err := reader.readString()
			if err != nil {
				return ErrBadSnapshot
			}

			if indexes := st.byNumber[number]; len(indexes) > 0 {
				previous := st.records[indexes[len(indexes)-1]]
				if generation <= previous.Generation {
					return ErrBadSnapshot
				}
			}
			if objectDigest(PdfObject{
				Number:         number,
				Kind:           kind,
				Ref:            ref,
				Filter:         filter,
				Payload:        payload,
				InObjectStream: inObjectStream,
			}, payload) != hash {
				return ErrBadSnapshot
			}

			record := objectRecord{
				Number:         number,
				Generation:     generation,
				Kind:           kind,
				Ref:            ref,
				Filter:         filter,
				Payload:        payload,
				InObjectStream: inObjectStream,
				Hash:           hash,
			}
			index := len(st.records)
			st.records = append(st.records, record)
			st.byNumber[number] = append(st.byNumber[number], index)
		}

		st.latest = make(map[int]int, len(st.byNumber))
		for number, indexes := range st.byNumber {
			st.latest[number] = indexes[len(indexes)-1]
		}

		markCount, ok := reader.readUint64()
		if !ok || markCount > uint64(reader.remaining()) {
			return ErrBadSnapshot
		}
		for mi := uint64(0); mi < markCount; mi++ {
			number, err := reader.readInt()
			if err != nil || number <= 0 {
				return ErrBadSnapshot
			}
			if len(st.byNumber[number]) == 0 {
				return ErrBadSnapshot
			}
			kind, err := reader.readString()
			if err != nil {
				return ErrBadSnapshot
			}
			if _, exists := st.marks[number]; exists {
				return ErrBadSnapshot
			}
			st.marks[number] = kind
		}
		newDocs[id] = st
	}

	if reader.remaining() != 0 {
		return ErrBadSnapshot
	}

	totalObjects := 0
	for _, st := range newDocs {
		totalObjects += len(st.records)
	}

	a.mu.Lock()
	a.docs = newDocs
	a.totalObjects = totalObjects
	a.mu.Unlock()
	return nil
}
