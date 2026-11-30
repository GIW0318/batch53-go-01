package task

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	impl "gsb/batch53-go-safety-other-05"
)

var wardenBase = time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)

func wardenConfig() impl.WardenConfig {
	return impl.WardenConfig{
		MaxIndexes:           4,
		MaxEntriesPerKeyword: 64,
		MaxTokenTTL:          time.Hour,
		QueryBudget:          1000,
		MaxSnapshotBytes:     1 << 20,
	}
}

func mustIndex(t *testing.T, w *impl.EncryptedIndexWarden, name string) {
	t.Helper()
	if err := w.CreateIndex(name); err != nil {
		t.Fatalf("CreateIndex(%q) failed: %v", name, err)
	}
}

func mustEntry(t *testing.T, w *impl.EncryptedIndexWarden, index, keyword, docID string) {
	t.Helper()
	if err := w.PutEntry(index, keyword, docID); err != nil {
		t.Fatalf("PutEntry(%q,%q) failed: %v", keyword, docID, err)
	}
}

func mustToken(t *testing.T, w *impl.EncryptedIndexWarden, index, keyword string, ttl time.Duration, at time.Time) impl.SearchToken {
	t.Helper()
	token, err := w.IssueToken(index, keyword, ttl, at)
	if err != nil {
		t.Fatalf("IssueToken(%q,%q) failed: %v", index, keyword, err)
	}
	if token.ID == "" {
		t.Fatal("IssueToken returned an empty token id")
	}
	return token
}

func mustSearch(t *testing.T, w *impl.EncryptedIndexWarden, tokenID string, at time.Time) []string {
	t.Helper()
	docs, err := w.Search(tokenID, at)
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	return docs
}

func TestCreateIndexValidatesAndRejectsDuplicate(t *testing.T) {
	w := impl.NewEncryptedIndexWarden(wardenConfig())

	if err := w.CreateIndex(" "); !errors.Is(err, impl.ErrInvalidIndex) {
		t.Fatalf("blank index error = %v, want ErrInvalidIndex", err)
	}
	mustIndex(t, w, "docs")
	if err := w.CreateIndex("docs"); !errors.Is(err, impl.ErrIndexExists) {
		t.Fatalf("duplicate index error = %v, want ErrIndexExists", err)
	}
}

func TestIndexLimit(t *testing.T) {
	cfg := wardenConfig()
	cfg.MaxIndexes = 1
	w := impl.NewEncryptedIndexWarden(cfg)
	mustIndex(t, w, "docs")

	if err := w.CreateIndex("logs"); !errors.Is(err, impl.ErrIndexLimit) {
		t.Fatalf("second index error = %v, want ErrIndexLimit", err)
	}
}

func TestPutEntryValidatesIndexAndFields(t *testing.T) {
	w := impl.NewEncryptedIndexWarden(wardenConfig())

	if err := w.PutEntry("missing", "invoice", "doc-1"); !errors.Is(err, impl.ErrIndexNotFound) {
		t.Fatalf("missing index error = %v, want ErrIndexNotFound", err)
	}
	mustIndex(t, w, "docs")
	if err := w.PutEntry("docs", " ", "doc-1"); !errors.Is(err, impl.ErrInvalidEntry) {
		t.Fatalf("blank keyword error = %v, want ErrInvalidEntry", err)
	}
	if err := w.PutEntry("docs", "invoice", "  "); !errors.Is(err, impl.ErrInvalidEntry) {
		t.Fatalf("blank doc error = %v, want ErrInvalidEntry", err)
	}
}

func TestPutEntryEnforcesKeywordLimitAndDuplicates(t *testing.T) {
	cfg := wardenConfig()
	cfg.MaxEntriesPerKeyword = 2
	w := impl.NewEncryptedIndexWarden(cfg)
	mustIndex(t, w, "docs")
	mustEntry(t, w, "docs", "invoice", "doc-1")
	mustEntry(t, w, "docs", "invoice", "doc-2")

	if err := w.PutEntry("docs", "invoice", "doc-2"); !errors.Is(err, impl.ErrEntryExists) {
		t.Fatalf("duplicate entry error = %v, want ErrEntryExists", err)
	}
	if err := w.PutEntry("docs", "invoice", "doc-3"); !errors.Is(err, impl.ErrEntryLimit) {
		t.Fatalf("third entry error = %v, want ErrEntryLimit", err)
	}
	if count, err := w.EntryCount("docs", "invoice"); err != nil || count != 2 {
		t.Fatalf("EntryCount = %d err=%v, want 2", count, err)
	}
}

func TestIssueTokenRequiresEntries(t *testing.T) {
	w := impl.NewEncryptedIndexWarden(wardenConfig())
	mustIndex(t, w, "docs")

	if _, err := w.IssueToken("missing", "invoice", time.Minute, wardenBase); !errors.Is(err, impl.ErrIndexNotFound) {
		t.Fatalf("missing index error = %v, want ErrIndexNotFound", err)
	}
	if _, err := w.IssueToken("docs", "invoice", time.Minute, wardenBase); !errors.Is(err, impl.ErrKeywordEmpty) {
		t.Fatalf("empty keyword error = %v, want ErrKeywordEmpty", err)
	}
}

func TestIssueTokenTTLBounds(t *testing.T) {
	w := impl.NewEncryptedIndexWarden(wardenConfig())
	mustIndex(t, w, "docs")
	mustEntry(t, w, "docs", "invoice", "doc-1")

	if _, err := w.IssueToken("docs", "invoice", 0, wardenBase); !errors.Is(err, impl.ErrInvalidTTL) {
		t.Fatalf("zero ttl error = %v, want ErrInvalidTTL", err)
	}
	if _, err := w.IssueToken("docs", "invoice", 2*time.Hour, wardenBase); !errors.Is(err, impl.ErrInvalidTTL) {
		t.Fatalf("oversize ttl error = %v, want ErrInvalidTTL", err)
	}
	if _, err := w.IssueToken("docs", "invoice", -time.Minute, wardenBase); !errors.Is(err, impl.ErrInvalidTTL) {
		t.Fatalf("negative ttl error = %v, want ErrInvalidTTL", err)
	}
}

func TestTokenIsReproducible(t *testing.T) {
	w := impl.NewEncryptedIndexWarden(wardenConfig())
	mustIndex(t, w, "docs")
	mustEntry(t, w, "docs", "invoice", "doc-1")

	first := mustToken(t, w, "docs", "invoice", time.Hour, wardenBase)
	second := mustToken(t, w, "docs", "invoice", 30*time.Minute, wardenBase.Add(time.Minute))
	if first.ID != second.ID {
		t.Fatalf("same keyword tokens differ: %q vs %q", first.ID, second.ID)
	}
	if !first.ExpiresAt.Equal(second.ExpiresAt) {
		t.Fatalf("reissue changed expiry: %v vs %v", first.ExpiresAt, second.ExpiresAt)
	}
	if first.Generation != 1 || first.Revoked {
		t.Fatalf("first token = %+v", first)
	}
}

func TestSearchReturnsEntriesInOrder(t *testing.T) {
	w := impl.NewEncryptedIndexWarden(wardenConfig())
	mustIndex(t, w, "docs")
	mustEntry(t, w, "docs", "invoice", "doc-1")
	mustEntry(t, w, "docs", "invoice", "doc-2")
	mustEntry(t, w, "docs", "invoice", "doc-3")
	token := mustToken(t, w, "docs", "invoice", time.Hour, wardenBase)

	docs := mustSearch(t, w, token.ID, wardenBase.Add(time.Minute))
	want := []string{"doc-1", "doc-2", "doc-3"}
	if len(docs) != len(want) {
		t.Fatalf("search results = %v, want %v", docs, want)
	}
	for i, doc := range want {
		if docs[i] != doc {
			t.Fatalf("search[%d] = %q, want %q", i, docs[i], doc)
		}
	}
	report, err := w.Leakage("docs")
	if err != nil {
		t.Fatalf("Leakage failed: %v", err)
	}
	if report.Queries != 1 || report.Results != 3 || report.RemainingBudget != 999 {
		t.Fatalf("leakage = %+v, want queries=1 results=3 remaining=999", report)
	}
}

func TestSearchRejectsExpiredToken(t *testing.T) {
	w := impl.NewEncryptedIndexWarden(wardenConfig())
	mustIndex(t, w, "docs")
	mustEntry(t, w, "docs", "invoice", "doc-1")
	token := mustToken(t, w, "docs", "invoice", time.Hour, wardenBase)

	if _, err := w.Search(token.ID, wardenBase.Add(2*time.Hour)); !errors.Is(err, impl.ErrTokenExpired) {
		t.Fatalf("expired token error = %v, want ErrTokenExpired", err)
	}
}

func TestRevokeTokenIsIdempotent(t *testing.T) {
	w := impl.NewEncryptedIndexWarden(wardenConfig())
	mustIndex(t, w, "docs")
	mustEntry(t, w, "docs", "invoice", "doc-1")
	token := mustToken(t, w, "docs", "invoice", time.Hour, wardenBase)
	mustEntry(t, w, "docs", "receipt", "doc-9")
	other := mustToken(t, w, "docs", "receipt", time.Hour, wardenBase)

	if err := w.RevokeToken("token-missing", wardenBase); !errors.Is(err, impl.ErrTokenNotFound) {
		t.Fatalf("missing token error = %v, want ErrTokenNotFound", err)
	}
	if err := w.RevokeToken(token.ID, wardenBase.Add(time.Minute)); err != nil {
		t.Fatalf("RevokeToken failed: %v", err)
	}
	if err := w.RevokeToken(token.ID, wardenBase.Add(2*time.Minute)); err != nil {
		t.Fatalf("second RevokeToken failed: %v", err)
	}
	report, err := w.Leakage("docs")
	if err != nil {
		t.Fatalf("Leakage failed: %v", err)
	}
	if report.RevokedTokens != 1 {
		t.Fatalf("revoked tokens = %d, want 1", report.RevokedTokens)
	}
	if docs := mustSearch(t, w, other.ID, wardenBase.Add(time.Minute)); len(docs) != 1 || docs[0] != "doc-9" {
		t.Fatalf("unrelated token results = %v, want [doc-9]", docs)
	}
}

func TestBudgetExhaustion(t *testing.T) {
	cfg := wardenConfig()
	cfg.QueryBudget = 2
	w := impl.NewEncryptedIndexWarden(cfg)
	mustIndex(t, w, "docs")
	mustEntry(t, w, "docs", "invoice", "doc-1")
	token := mustToken(t, w, "docs", "invoice", time.Hour, wardenBase)

	mustSearch(t, w, token.ID, wardenBase.Add(time.Minute))
	mustSearch(t, w, token.ID, wardenBase.Add(2*time.Minute))
	if _, err := w.Search(token.ID, wardenBase.Add(3*time.Minute)); !errors.Is(err, impl.ErrBudgetExhausted) {
		t.Fatalf("third search error = %v, want ErrBudgetExhausted", err)
	}
	report, err := w.Leakage("docs")
	if err != nil {
		t.Fatalf("Leakage failed: %v", err)
	}
	if report.Queries != 2 || report.Results != 2 || report.RemainingBudget != 0 {
		t.Fatalf("leakage = %+v, want queries=2 results=2 remaining=0", report)
	}
}

func TestRotateIndexKeyKeepsOldTokenUsable(t *testing.T) {
	w := impl.NewEncryptedIndexWarden(wardenConfig())
	mustIndex(t, w, "docs")
	mustEntry(t, w, "docs", "invoice", "doc-1")
	old := mustToken(t, w, "docs", "invoice", time.Hour, wardenBase)

	if _, err := w.RotateIndexKey("missing"); !errors.Is(err, impl.ErrIndexNotFound) {
		t.Fatalf("missing index rotation error = %v, want ErrIndexNotFound", err)
	}
	gen, err := w.RotateIndexKey("docs")
	if err != nil {
		t.Fatalf("RotateIndexKey failed: %v", err)
	}
	if gen != 2 {
		t.Fatalf("rotation returned generation %d, want 2", gen)
	}
	if docs := mustSearch(t, w, old.ID, wardenBase.Add(time.Minute)); len(docs) != 1 || docs[0] != "doc-1" {
		t.Fatalf("old token results = %v, want [doc-1]", docs)
	}
	fresh := mustToken(t, w, "docs", "invoice", time.Hour, wardenBase.Add(2*time.Minute))
	if fresh.Generation != 2 {
		t.Fatalf("fresh token generation = %d, want 2", fresh.Generation)
	}
}

func TestDeleteKeywordClearsEntries(t *testing.T) {
	w := impl.NewEncryptedIndexWarden(wardenConfig())
	mustIndex(t, w, "docs")
	mustEntry(t, w, "docs", "invoice", "doc-1")

	if err := w.DeleteKeyword("missing", "invoice"); !errors.Is(err, impl.ErrIndexNotFound) {
		t.Fatalf("missing index delete error = %v, want ErrIndexNotFound", err)
	}
	if err := w.DeleteKeyword("docs", "  "); !errors.Is(err, impl.ErrInvalidEntry) {
		t.Fatalf("blank keyword delete error = %v, want ErrInvalidEntry", err)
	}
	if err := w.DeleteKeyword("docs", "invoice"); err != nil {
		t.Fatalf("DeleteKeyword failed: %v", err)
	}
	if count, err := w.EntryCount("docs", "invoice"); err != nil || count != 0 {
		t.Fatalf("count after delete = %d err=%v, want 0", count, err)
	}
	if err := w.DeleteKeyword("docs", "invoice"); err != nil {
		t.Fatalf("repeated DeleteKeyword failed: %v", err)
	}
	mustEntry(t, w, "docs", "invoice", "doc-2")
	if count, err := w.EntryCount("docs", "invoice"); err != nil || count != 1 {
		t.Fatalf("count after rewrite = %d err=%v, want 1", count, err)
	}
}

func TestSnapshotRestoreAndSizeLimit(t *testing.T) {
	w := impl.NewEncryptedIndexWarden(wardenConfig())
	mustIndex(t, w, "docs")
	mustEntry(t, w, "docs", "invoice", "doc-1")
	token := mustToken(t, w, "docs", "invoice", time.Hour, wardenBase)
	mustSearch(t, w, token.ID, wardenBase.Add(time.Minute))
	data, err := w.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned empty payload")
	}

	restored := impl.NewEncryptedIndexWarden(wardenConfig())
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if count, err := restored.EntryCount("docs", "invoice"); err != nil || count != 1 {
		t.Fatalf("restored EntryCount = %d err=%v, want 1", count, err)
	}
	if docs := mustSearch(t, restored, token.ID, wardenBase.Add(2*time.Minute)); len(docs) != 1 || docs[0] != "doc-1" {
		t.Fatalf("restored search = %v, want [doc-1]", docs)
	}
	report, err := restored.Leakage("docs")
	if err != nil {
		t.Fatalf("restored Leakage failed: %v", err)
	}
	if report.Queries != 2 {
		t.Fatalf("restored queries = %d, want 2", report.Queries)
	}

	cfg := wardenConfig()
	cfg.MaxSnapshotBytes = 8
	small := impl.NewEncryptedIndexWarden(cfg)
	mustIndex(t, small, "docs")
	mustEntry(t, small, "docs", "invoice", "doc-1")
	if _, err := small.Snapshot(); !errors.Is(err, impl.ErrSnapshotTooLarge) {
		t.Fatalf("oversize snapshot error = %v, want ErrSnapshotTooLarge", err)
	}
	fresh := impl.NewEncryptedIndexWarden(wardenConfig())
	if err := fresh.Restore([]byte("garbage")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
}

func TestConcurrentWritesAndSearches(t *testing.T) {
	cfg := wardenConfig()
	cfg.MaxEntriesPerKeyword = 64
	w := impl.NewEncryptedIndexWarden(cfg)
	mustIndex(t, w, "docs")
	mustEntry(t, w, "docs", "invoice", "doc-0")
	token := mustToken(t, w, "docs", "invoice", time.Hour, wardenBase)

	const writers = 8
	const readers = 4
	var wg sync.WaitGroup
	errs := make(chan error, writers+readers)
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if err := w.PutEntry("docs", "invoice", fmt.Sprintf("doc-%d", i+1)); err != nil {
				errs <- err
			}
		}(i)
	}
	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				docs, err := w.Search(token.ID, wardenBase.Add(time.Minute))
				if err != nil {
					errs <- err
					return
				}
				seen := make(map[string]bool, len(docs))
				for _, doc := range docs {
					if seen[doc] {
						errs <- fmt.Errorf("duplicate document %q in one result", doc)
						return
					}
					seen[doc] = true
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent operation failed: %v", err)
	}
	count, err := w.EntryCount("docs", "invoice")
	if err != nil {
		t.Fatalf("EntryCount failed: %v", err)
	}
	if count != writers+1 {
		t.Fatalf("final entry count = %d, want %d", count, writers+1)
	}
}
