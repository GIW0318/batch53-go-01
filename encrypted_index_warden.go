package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"
)

var (
	errNotImplemented = errors.New("not implemented")

	ErrInvalidIndex     = errors.New("invalid index")
	ErrIndexExists      = errors.New("index already registered")
	ErrIndexLimit       = errors.New("index limit reached")
	ErrIndexNotFound    = errors.New("index not found")
	ErrInvalidEntry     = errors.New("invalid keyword entry")
	ErrEntryExists      = errors.New("keyword entry already exists")
	ErrEntryLimit       = errors.New("keyword entry limit reached")
	ErrKeywordEmpty     = errors.New("keyword has no entries")
	ErrInvalidTTL       = errors.New("invalid token ttl")
	ErrTokenNotFound    = errors.New("search token not found")
	ErrTokenRevoked     = errors.New("search token revoked")
	ErrTokenExpired     = errors.New("search token expired")
	ErrBudgetExhausted  = errors.New("query budget exhausted")
	ErrSnapshotTooLarge = errors.New("snapshot exceeds size limit")
	ErrBadSnapshot      = errors.New("malformed snapshot payload")
)

// WardenConfig bounds the indexed data and the leakage budget. A zero value
// disables the corresponding limit; QueryBudget zero means unlimited.
type WardenConfig struct {
	MaxIndexes           int
	MaxEntriesPerKeyword int
	MaxTokenTTL          time.Duration
	QueryBudget          int
	MaxSnapshotBytes     int
}

// SearchToken is the capability returned to a searcher.
type SearchToken struct {
	ID         string
	Index      string
	Keyword    string
	IssuedAt   time.Time
	ExpiresAt  time.Time
	Generation int
	Revoked    bool
}

// LeakageReport summarises the query accounting of one index.
type LeakageReport struct {
	Index           string
	Queries         int
	Results         int
	RevokedTokens   int
	RemainingBudget int
}

type keywordState struct {
	// docs is replaced wholesale on every mutation so concurrent searches
	// always observe one fully published version, never a half update.
	docs  []string
	epoch int64
}

type indexState struct {
	generation int
	keywords   map[string]*keywordState
	queries    int
	results    int
}

type tokenRecord struct {
	ID         string    `json:"id"`
	Index      string    `json:"index"`
	Keyword    string    `json:"keyword"`
	IssuedAt   time.Time `json:"issued_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	Generation int       `json:"generation"`
	Epoch      int64     `json:"epoch"`
	Revoked    bool      `json:"revoked"`
}

// EncryptedIndexWarden owns indexes, keyword entries, search tokens and the
// per-index leakage budget.
type EncryptedIndexWarden struct {
	cfg     WardenConfig
	mu      sync.RWMutex
	indexes map[string]*indexState
	tokens  map[string]*tokenRecord
	epochs  map[string]int64
}

// NewEncryptedIndexWarden builds an empty warden with the given bounds.
func NewEncryptedIndexWarden(cfg WardenConfig) *EncryptedIndexWarden {
	return &EncryptedIndexWarden{
		cfg:     cfg,
		indexes: make(map[string]*indexState),
		tokens:  make(map[string]*tokenRecord),
		epochs:  make(map[string]int64),
	}
}

func tokenID(index, keyword string, generation int, epoch int64) string {
	sum := sha256.Sum256([]byte(index + "\x00" + keyword + "\x00" +
		time.Duration(generation).String() + "\x00" + time.Duration(epoch).String()))
	return hex.EncodeToString(sum[:])
}

// CreateIndex registers one encrypted index.
func (w *EncryptedIndexWarden) CreateIndex(name string) error {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return ErrInvalidIndex
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	if _, ok := w.indexes[trimmed]; ok {
		return ErrIndexExists
	}
	if w.cfg.MaxIndexes > 0 && len(w.indexes) >= w.cfg.MaxIndexes {
		return ErrIndexLimit
	}
	w.indexes[trimmed] = &indexState{
		generation: 1,
		keywords:   make(map[string]*keywordState),
	}
	w.epochs[trimmed] = 0
	return nil
}

// PutEntry appends one document under a keyword of an index.
func (w *EncryptedIndexWarden) PutEntry(index, keyword, docID string) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	idx, ok := w.indexes[index]
	if !ok {
		return ErrIndexNotFound
	}
	if strings.TrimSpace(keyword) == "" || strings.TrimSpace(docID) == "" {
		return ErrInvalidEntry
	}

	kw, ok := idx.keywords[keyword]
	if !ok {
		kw = &keywordState{epoch: w.epochs[index] + 1}
		w.epochs[index] = kw.epoch
		idx.keywords[keyword] = kw
	}

	for _, existing := range kw.docs {
		if existing == docID {
			return ErrEntryExists
		}
	}
	if w.cfg.MaxEntriesPerKeyword > 0 && len(kw.docs) >= w.cfg.MaxEntriesPerKeyword {
		return ErrEntryLimit
	}

	updated := make([]string, len(kw.docs), len(kw.docs)+1)
	copy(updated, kw.docs)
	updated = append(updated, docID)
	kw.docs = updated
	return nil
}

// DeleteKeyword removes every entry of one keyword.
func (w *EncryptedIndexWarden) DeleteKeyword(index, keyword string) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	idx, ok := w.indexes[index]
	if !ok {
		return ErrIndexNotFound
	}
	if strings.TrimSpace(keyword) == "" {
		return ErrInvalidEntry
	}
	if _, ok := idx.keywords[keyword]; ok {
		delete(idx.keywords, keyword)
		w.epochs[index]++
	}
	return nil
}

// EntryCount reports how many documents one keyword holds.
func (w *EncryptedIndexWarden) EntryCount(index, keyword string) (int, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()

	idx, ok := w.indexes[index]
	if !ok {
		return 0, ErrIndexNotFound
	}
	if kw, ok := idx.keywords[keyword]; ok {
		return len(kw.docs), nil
	}
	return 0, nil
}

// IssueToken mints a search capability for one keyword.
func (w *EncryptedIndexWarden) IssueToken(index, keyword string, ttl time.Duration, at time.Time) (SearchToken, error) {
	if ttl <= 0 || (w.cfg.MaxTokenTTL > 0 && ttl > w.cfg.MaxTokenTTL) {
		return SearchToken{}, ErrInvalidTTL
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	idx, ok := w.indexes[index]
	if !ok {
		return SearchToken{}, ErrIndexNotFound
	}
	kw, ok := idx.keywords[keyword]
	if !ok || len(kw.docs) == 0 {
		return SearchToken{}, ErrKeywordEmpty
	}

	id := tokenID(index, keyword, idx.generation, kw.epoch)
	if existing, ok := w.tokens[id]; ok {
		return existing.toSearchToken(), nil
	}

	record := &tokenRecord{
		ID:         id,
		Index:      index,
		Keyword:    keyword,
		IssuedAt:   at.UTC(),
		ExpiresAt:  at.UTC().Add(ttl),
		Generation: idx.generation,
		Epoch:      kw.epoch,
	}
	w.tokens[id] = record
	return record.toSearchToken(), nil
}

// Search executes one query with a previously issued token.
func (w *EncryptedIndexWarden) Search(tokenID string, at time.Time) ([]string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	token, ok := w.tokens[tokenID]
	if !ok {
		return nil, ErrTokenNotFound
	}
	if token.Revoked {
		return nil, ErrTokenRevoked
	}
	if !at.UTC().Before(token.ExpiresAt) {
		return nil, ErrTokenExpired
	}

	idx, ok := w.indexes[token.Index]
	if !ok {
		return nil, ErrIndexNotFound
	}
	if w.cfg.QueryBudget > 0 && idx.queries >= w.cfg.QueryBudget {
		return nil, ErrBudgetExhausted
	}

	var docs []string
	if kw, ok := idx.keywords[token.Keyword]; ok && kw.epoch == token.Epoch {
		docs = make([]string, len(kw.docs))
		copy(docs, kw.docs)
	}

	idx.queries++
	idx.results += len(docs)
	return docs, nil
}

// RevokeToken retires one search capability.
func (w *EncryptedIndexWarden) RevokeToken(tokenID string, at time.Time) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	token, ok := w.tokens[tokenID]
	if !ok {
		return ErrTokenNotFound
	}
	token.Revoked = true
	return nil
}

// RotateIndexKey advances the key generation of one index.
func (w *EncryptedIndexWarden) RotateIndexKey(index string) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	idx, ok := w.indexes[index]
	if !ok {
		return 0, ErrIndexNotFound
	}
	idx.generation++
	return idx.generation, nil
}

// Leakage reports the query accounting of one index.
func (w *EncryptedIndexWarden) Leakage(index string) (LeakageReport, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()

	idx, ok := w.indexes[index]
	if !ok {
		return LeakageReport{}, ErrIndexNotFound
	}

	report := LeakageReport{
		Index:   index,
		Queries: idx.queries,
		Results: idx.results,
	}
	for _, token := range w.tokens {
		if token.Index == index && token.Revoked {
			report.RevokedTokens++
		}
	}
	if w.cfg.QueryBudget > 0 {
		remaining := w.cfg.QueryBudget - idx.queries
		if remaining < 0 {
			remaining = 0
		}
		report.RemainingBudget = remaining
	} else {
		report.RemainingBudget = -1
	}
	return report, nil
}

type snapshotKeyword struct {
	Name  string   `json:"name"`
	Epoch int64    `json:"epoch"`
	Docs  []string `json:"docs"`
}

type snapshotIndex struct {
	Name       string            `json:"name"`
	Generation int               `json:"generation"`
	Epoch      int64             `json:"epoch"`
	Queries    int               `json:"queries"`
	Results    int               `json:"results"`
	Keywords   []snapshotKeyword `json:"keywords"`
}

type snapshotPayload struct {
	Indexes []snapshotIndex `json:"indexes"`
	Tokens  []tokenRecord   `json:"tokens"`
}

// Snapshot serialises indexes, entries, tokens, revocations and budgets.
func (w *EncryptedIndexWarden) Snapshot() ([]byte, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()

	payload := snapshotPayload{
		Indexes: make([]snapshotIndex, 0, len(w.indexes)),
		Tokens:  make([]tokenRecord, 0, len(w.tokens)),
	}
	for name, idx := range w.indexes {
		entry := snapshotIndex{
			Name:       name,
			Generation: idx.generation,
			Epoch:      w.epochs[name],
			Queries:    idx.queries,
			Results:    idx.results,
			Keywords:   make([]snapshotKeyword, 0, len(idx.keywords)),
		}
		for keyword, kw := range idx.keywords {
			entry.Keywords = append(entry.Keywords, snapshotKeyword{
				Name:  keyword,
				Epoch: kw.epoch,
				Docs:  append([]string(nil), kw.docs...),
			})
		}
		payload.Indexes = append(payload.Indexes, entry)
	}
	for _, token := range w.tokens {
		payload.Tokens = append(payload.Tokens, *token)
	}

	data, err := json.Marshal(payload)
	if err != nil {
		return nil, ErrBadSnapshot
	}
	if w.cfg.MaxSnapshotBytes > 0 && len(data) > w.cfg.MaxSnapshotBytes {
		return nil, ErrSnapshotTooLarge
	}
	return data, nil
}

// Restore replaces the warden state from a snapshot payload.
func (w *EncryptedIndexWarden) Restore(data []byte) error {
	var payload snapshotPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return ErrBadSnapshot
	}

	indexes := make(map[string]*indexState, len(payload.Indexes))
	epochs := make(map[string]int64, len(payload.Indexes))
	for _, entry := range payload.Indexes {
		if strings.TrimSpace(entry.Name) == "" {
			return ErrBadSnapshot
		}
		if _, dup := indexes[entry.Name]; dup {
			return ErrBadSnapshot
		}
		idx := &indexState{
			generation: entry.Generation,
			keywords:   make(map[string]*keywordState, len(entry.Keywords)),
			queries:    entry.Queries,
			results:    entry.Results,
		}
		if idx.generation < 1 {
			return ErrBadSnapshot
		}
		for _, kwEntry := range entry.Keywords {
			if strings.TrimSpace(kwEntry.Name) == "" {
				return ErrBadSnapshot
			}
			if _, dup := idx.keywords[kwEntry.Name]; dup {
				return ErrBadSnapshot
			}
			for _, doc := range kwEntry.Docs {
				if strings.TrimSpace(doc) == "" {
					return ErrBadSnapshot
				}
			}
			idx.keywords[kwEntry.Name] = &keywordState{
				docs:  append([]string(nil), kwEntry.Docs...),
				epoch: kwEntry.Epoch,
			}
		}
		indexes[entry.Name] = idx
		epochs[entry.Name] = entry.Epoch
	}

	tokens := make(map[string]*tokenRecord, len(payload.Tokens))
	for _, record := range payload.Tokens {
		if record.ID == "" || strings.TrimSpace(record.Index) == "" ||
			strings.TrimSpace(record.Keyword) == "" {
			return ErrBadSnapshot
		}
		if _, ok := indexes[record.Index]; !ok {
			return ErrBadSnapshot
		}
		if record.ID != tokenID(record.Index, record.Keyword, record.Generation, record.Epoch) {
			return ErrBadSnapshot
		}
		if _, dup := tokens[record.ID]; dup {
			return ErrBadSnapshot
		}
		token := record
		tokens[record.ID] = &token
	}

	w.mu.Lock()
	defer w.mu.Unlock()
	w.indexes = indexes
	w.epochs = epochs
	w.tokens = tokens
	return nil
}

func (t *tokenRecord) toSearchToken() SearchToken {
	return SearchToken{
		ID:         t.ID,
		Index:      t.Index,
		Keyword:    t.Keyword,
		IssuedAt:   t.IssuedAt,
		ExpiresAt:  t.ExpiresAt,
		Generation: t.Generation,
		Revoked:    t.Revoked,
	}
}
