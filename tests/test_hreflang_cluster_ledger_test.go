package task

import (
	"errors"
	"sync"
	"testing"

	impl "gsb/batch53-go-data-crawl2-02"
)

func newLedger(t *testing.T) *impl.HreflangCluster {
	t.Helper()
	return impl.NewHreflangCluster(impl.ClusterConfig{
		MaxClusters:          8,
		MaxPagesPerCluster:   6,
		MaxAlternatesPerPage: 4,
		MaxConflicts:         2,
	})
}

func mustRegister(t *testing.T, c *impl.HreflangCluster, url, locale string, alternates []impl.Alternate) impl.PageID {
	t.Helper()
	id, err := c.Register(impl.PageRef{URL: url, Locale: locale}, locale, alternates)
	if err != nil {
		t.Fatalf("Register(%s, %s) failed: %v", url, locale, err)
	}
	return id
}

func mustCluster(t *testing.T, c *impl.HreflangCluster, id impl.PageID) impl.ClusterID {
	t.Helper()
	cluster, err := c.Resolve(id)
	if err != nil {
		t.Fatalf("Resolve(%s) failed: %v", id, err)
	}
	return cluster
}

func TestRegisterValidatesPageRef(t *testing.T) {
	c := newLedger(t)

	if _, err := c.Register(impl.PageRef{URL: "   ", Locale: "de"}, "de", nil); !errors.Is(err, impl.ErrInvalidPage) {
		t.Fatalf("blank url error = %v, want ErrInvalidPage", err)
	}
	if _, err := c.Register(impl.PageRef{URL: "https://a.example/de", Locale: "de"}, "   ", nil); !errors.Is(err, impl.ErrInvalidLocale) {
		t.Fatalf("blank locale error = %v, want ErrInvalidLocale", err)
	}
	mustRegister(t, c, "https://a.example/de", "de", nil)
	if _, err := c.Register(impl.PageRef{URL: "https://a.example/de", Locale: "de"}, "de", nil); !errors.Is(err, impl.ErrDuplicatePage) {
		t.Fatalf("duplicate page error = %v, want ErrDuplicatePage", err)
	}
}

func TestRegisterRejectsTooManyAlternates(t *testing.T) {
	c := newLedger(t)
	alternates := []impl.Alternate{
		{URL: "https://b.example/en", Locale: "en"},
		{URL: "https://c.example/fr", Locale: "fr"},
		{URL: "https://d.example/ja", Locale: "ja"},
		{URL: "https://e.example/es", Locale: "es"},
		{URL: "https://f.example/it", Locale: "it"},
	}
	if _, err := c.Register(impl.PageRef{URL: "https://a.example/de", Locale: "de"}, "de", alternates); !errors.Is(err, impl.ErrTooManyAlternates) {
		t.Fatalf("alternate overflow error = %v, want ErrTooManyAlternates", err)
	}
}

func TestMutualDeclarationsShareCluster(t *testing.T) {
	c := newLedger(t)
	aID := mustRegister(t, c, "https://a.example/de", "de", []impl.Alternate{
		{URL: "https://b.example/en", Locale: "en"},
	})
	bID := mustRegister(t, c, "https://b.example/en", "en", []impl.Alternate{
		{URL: "https://a.example/de", Locale: "de"},
	})

	clusterA := mustCluster(t, c, aID)
	clusterB := mustCluster(t, c, bID)
	if clusterA != clusterB {
		t.Fatalf("mutual declarations resolved to %q and %q, want one cluster", clusterA, clusterB)
	}
	locales, err := c.PageLocales(clusterA)
	if err != nil {
		t.Fatalf("PageLocales failed: %v", err)
	}
	if len(locales) != 2 {
		t.Fatalf("locale groups = %d, want 2", len(locales))
	}
	if pages := locales["de"]; len(pages) != 1 || pages[0].URL != "https://a.example/de" {
		t.Fatalf("de pages = %+v, want the de page only", pages)
	}
	if pages := locales["en"]; len(pages) != 1 || pages[0].URL != "https://b.example/en" {
		t.Fatalf("en pages = %+v, want the en page only", pages)
	}
}

func TestForeignAlternateRecordedAsConflict(t *testing.T) {
	c := newLedger(t)
	aID := mustRegister(t, c, "https://a.example/de", "de", []impl.Alternate{
		{URL: "https://ghost.example/fr", Locale: "fr"},
	})
	cluster := mustCluster(t, c, aID)

	conflicts, err := c.Conflicts(cluster)
	if err != nil {
		t.Fatalf("Conflicts failed: %v", err)
	}
	if len(conflicts) != 1 {
		t.Fatalf("conflict count = %d, want 1", len(conflicts))
	}
	if conflicts[0].Code != impl.ConflictForeign || conflicts[0].URL != "https://ghost.example/fr" {
		t.Fatalf("conflict = %+v, want a foreign conflict for the ghost page", conflicts[0])
	}
	locales, err := c.PageLocales(cluster)
	if err != nil {
		t.Fatalf("PageLocales failed: %v", err)
	}
	if len(locales) != 1 || len(locales["de"]) != 1 {
		t.Fatalf("locale groups after foreign declaration = %+v, want only the registered page", locales)
	}
}

func TestDuplicateLocaleKeepsEarliestCanonical(t *testing.T) {
	c := newLedger(t)
	aID := mustRegister(t, c, "https://a.example/de", "de", []impl.Alternate{
		{URL: "https://b.example/de", Locale: "de"},
	})
	mustRegister(t, c, "https://b.example/de", "de", []impl.Alternate{
		{URL: "https://a.example/de", Locale: "de"},
	})
	cluster := mustCluster(t, c, aID)

	canonical, err := c.Canonical(cluster, "de")
	if err != nil {
		t.Fatalf("Canonical failed: %v", err)
	}
	if canonical.URL != "https://a.example/de" {
		t.Fatalf("canonical = %q, want the first registered page", canonical.URL)
	}
	conflicts, err := c.Conflicts(cluster)
	if err != nil {
		t.Fatalf("Conflicts failed: %v", err)
	}
	found := false
	for _, conflict := range conflicts {
		if conflict.Code == impl.ConflictDuplicateLocale {
			found = true
		}
	}
	if !found {
		t.Fatalf("conflicts = %+v, want a duplicate_locale record", conflicts)
	}
}

func TestCanonicalPerLocale(t *testing.T) {
	c := newLedger(t)
	aID := mustRegister(t, c, "https://a.example/de", "de", []impl.Alternate{
		{URL: "https://b.example/en", Locale: "en"},
		{URL: "https://c.example/fr", Locale: "fr"},
	})
	bID := mustRegister(t, c, "https://b.example/en", "en", []impl.Alternate{
		{URL: "https://a.example/de", Locale: "de"},
	})
	cID := mustRegister(t, c, "https://c.example/fr", "fr", []impl.Alternate{
		{URL: "https://a.example/de", Locale: "de"},
	})

	cluster := mustCluster(t, c, aID)
	if other := mustCluster(t, c, bID); other != cluster {
		t.Fatalf("en page cluster = %q, want %q", other, cluster)
	}
	if other := mustCluster(t, c, cID); other != cluster {
		t.Fatalf("fr page cluster = %q, want %q", other, cluster)
	}

	cases := map[string]string{
		"de": "https://a.example/de",
		"en": "https://b.example/en",
		"fr": "https://c.example/fr",
		"DE": "https://a.example/de",
	}
	for locale, want := range cases {
		got, err := c.Canonical(cluster, locale)
		if err != nil {
			t.Fatalf("Canonical(%s) failed: %v", locale, err)
		}
		if got.URL != want {
			t.Fatalf("Canonical(%s) = %q, want %q", locale, got.URL, want)
		}
	}
	if _, err := c.Canonical(cluster, "ja"); !errors.Is(err, impl.ErrLocaleNotFound) {
		t.Fatalf("unknown locale error = %v, want ErrLocaleNotFound", err)
	}
}

func TestSetDefaultRequiresMember(t *testing.T) {
	c := newLedger(t)
	aID := mustRegister(t, c, "https://a.example/de", "de", []impl.Alternate{
		{URL: "https://b.example/en", Locale: "en"},
	})
	bID := mustRegister(t, c, "https://b.example/en", "en", []impl.Alternate{
		{URL: "https://a.example/de", Locale: "de"},
	})
	outsider := mustRegister(t, c, "https://x.example/fr", "fr", nil)
	cluster := mustCluster(t, c, aID)

	if err := c.SetDefault(cluster, outsider); !errors.Is(err, impl.ErrNotMember) {
		t.Fatalf("non member default error = %v, want ErrNotMember", err)
	}
	if err := c.SetDefault(cluster, aID); err != nil {
		t.Fatalf("SetDefault(a) failed: %v", err)
	}
	def, ok := c.DefaultPage(cluster)
	if !ok || def.URL != "https://a.example/de" {
		t.Fatalf("default page = %+v, %v; want the de page", def, ok)
	}
	if err := c.SetDefault(cluster, bID); err != nil {
		t.Fatalf("SetDefault(b) failed: %v", err)
	}
	def, ok = c.DefaultPage(cluster)
	if !ok || def.URL != "https://b.example/en" {
		t.Fatalf("default page after switch = %+v, %v; want the en page", def, ok)
	}
	if err := c.SetDefault(impl.ClusterID("missing"), aID); !errors.Is(err, impl.ErrClusterNotFound) {
		t.Fatalf("unknown cluster error = %v, want ErrClusterNotFound", err)
	}
}

func TestMergeCombinesClusters(t *testing.T) {
	c := newLedger(t)
	aID := mustRegister(t, c, "https://a.example/de", "de", nil)
	bID := mustRegister(t, c, "https://b.example/en", "en", nil)

	merged, err := c.Merge(mustCluster(t, c, aID), mustCluster(t, c, bID))
	if err != nil {
		t.Fatalf("Merge failed: %v", err)
	}
	if got := mustCluster(t, c, aID); got != merged {
		t.Fatalf("first page cluster = %q, want %q", got, merged)
	}
	if got := mustCluster(t, c, bID); got != merged {
		t.Fatalf("second page cluster = %q, want %q", got, merged)
	}
	canonical, err := c.Canonical(merged, "en")
	if err != nil {
		t.Fatalf("Canonical after merge failed: %v", err)
	}
	if canonical.URL != "https://b.example/en" {
		t.Fatalf("merged en canonical = %q, want the en page", canonical.URL)
	}
	if _, err := c.Merge(merged, merged); !errors.Is(err, impl.ErrSameCluster) {
		t.Fatalf("self merge error = %v, want ErrSameCluster", err)
	}
}

func TestMergeRespectsPageLimit(t *testing.T) {
	c := impl.NewHreflangCluster(impl.ClusterConfig{
		MaxClusters:          8,
		MaxPagesPerCluster:   2,
		MaxAlternatesPerPage: 4,
		MaxConflicts:         2,
	})
	aID := mustRegister(t, c, "https://a.example/de", "de", []impl.Alternate{
		{URL: "https://b.example/en", Locale: "en"},
	})
	mustRegister(t, c, "https://b.example/en", "en", []impl.Alternate{
		{URL: "https://a.example/de", Locale: "de"},
	})
	cID := mustRegister(t, c, "https://c.example/fr", "fr", nil)

	if _, err := c.Merge(mustCluster(t, c, aID), mustCluster(t, c, cID)); !errors.Is(err, impl.ErrClusterFull) {
		t.Fatalf("merge above page limit error = %v, want ErrClusterFull", err)
	}
	if got := mustCluster(t, c, cID); got == mustCluster(t, c, aID) {
		t.Fatalf("rejected merge changed cluster membership to %q", got)
	}
}

func TestSplitMovesLocale(t *testing.T) {
	c := newLedger(t)
	aID := mustRegister(t, c, "https://a.example/de", "de", []impl.Alternate{
		{URL: "https://b.example/en", Locale: "en"},
	})
	bID := mustRegister(t, c, "https://b.example/en", "en", []impl.Alternate{
		{URL: "https://a.example/de", Locale: "de"},
	})
	cluster := mustCluster(t, c, aID)
	if err := c.SetDefault(cluster, bID); err != nil {
		t.Fatalf("SetDefault failed: %v", err)
	}
	if err := c.Split(cluster, "ja"); !errors.Is(err, impl.ErrLocaleNotFound) {
		t.Fatalf("split unknown locale error = %v, want ErrLocaleNotFound", err)
	}
	if err := c.Split(cluster, "en"); err != nil {
		t.Fatalf("Split(en) failed: %v", err)
	}

	if _, err := c.Canonical(cluster, "en"); !errors.Is(err, impl.ErrLocaleNotFound) {
		t.Fatalf("split cluster still answers en: %v", err)
	}
	splitID := mustCluster(t, c, bID)
	if splitID == cluster {
		t.Fatalf("split page still resolves to the original cluster")
	}
	moved, err := c.Canonical(splitID, "en")
	if err != nil {
		t.Fatalf("Canonical on split cluster failed: %v", err)
	}
	if moved.URL != "https://b.example/en" {
		t.Fatalf("split canonical = %q, want the en page", moved.URL)
	}
	kept, err := c.Canonical(cluster, "de")
	if err != nil {
		t.Fatalf("Canonical(de) after split failed: %v", err)
	}
	if kept.URL != "https://a.example/de" {
		t.Fatalf("kept canonical = %q, want the de page", kept.URL)
	}
	if _, ok := c.DefaultPage(cluster); ok {
		t.Fatalf("original cluster kept a default page that was split away")
	}
	if _, ok := c.DefaultPage(splitID); ok {
		t.Fatalf("split cluster inherited the default page")
	}
	if err := c.Split(impl.ClusterID("missing"), "de"); !errors.Is(err, impl.ErrClusterNotFound) {
		t.Fatalf("unknown cluster split error = %v, want ErrClusterNotFound", err)
	}
}

func TestPageLocalesNormalisesTags(t *testing.T) {
	c := newLedger(t)
	id := mustRegister(t, c, "https://a.example/x", "DE_at", nil)
	cluster := mustCluster(t, c, id)

	locales, err := c.PageLocales(cluster)
	if err != nil {
		t.Fatalf("PageLocales failed: %v", err)
	}
	pages, ok := locales["de-at"]
	if !ok {
		t.Fatalf("locale keys = %+v, want de-at", locales)
	}
	if len(pages) != 1 || pages[0].Locale != "de-at" {
		t.Fatalf("de-at pages = %+v, want one page with a normalised locale", pages)
	}
}

func TestClusterLimitEnforced(t *testing.T) {
	c := impl.NewHreflangCluster(impl.ClusterConfig{
		MaxClusters:          2,
		MaxPagesPerCluster:   6,
		MaxAlternatesPerPage: 4,
		MaxConflicts:         2,
	})
	first := mustRegister(t, c, "https://a.example/de", "de", nil)
	second := mustRegister(t, c, "https://b.example/en", "en", nil)
	if mustCluster(t, c, first) == mustCluster(t, c, second) {
		t.Fatalf("unconnected pages share a cluster")
	}
	if _, err := c.Register(impl.PageRef{URL: "https://c.example/fr", Locale: "fr"}, "fr", nil); !errors.Is(err, impl.ErrClusterLimit) {
		t.Fatalf("cluster overflow error = %v, want ErrClusterLimit", err)
	}
}

func TestConflictsRespectCap(t *testing.T) {
	c := newLedger(t)
	aID := mustRegister(t, c, "https://a.example/de", "de", []impl.Alternate{
		{URL: "https://one.example/fr", Locale: "fr"},
		{URL: "https://two.example/es", Locale: "es"},
		{URL: "https://three.example/it", Locale: "it"},
	})
	conflicts, err := c.Conflicts(mustCluster(t, c, aID))
	if err != nil {
		t.Fatalf("Conflicts failed: %v", err)
	}
	if len(conflicts) != 2 {
		t.Fatalf("conflict count = %d, want the configured cap 2", len(conflicts))
	}
	for _, conflict := range conflicts {
		if conflict.Code != impl.ConflictForeign {
			t.Fatalf("conflict = %+v, want only foreign conflicts", conflict)
		}
	}
}

func TestSnapshotRestorePreservesCanonical(t *testing.T) {
	c := newLedger(t)
	aID := mustRegister(t, c, "https://a.example/de", "de", []impl.Alternate{
		{URL: "https://b.example/en", Locale: "en"},
	})
	bID := mustRegister(t, c, "https://b.example/en", "en", []impl.Alternate{
		{URL: "https://a.example/de", Locale: "de"},
	})
	cluster := mustCluster(t, c, aID)
	if err := c.SetDefault(cluster, aID); err != nil {
		t.Fatalf("SetDefault failed: %v", err)
	}
	payload, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	restored := newLedger(t)
	if err := restored.Restore(payload); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	restoredCluster, err := restored.Resolve(bID)
	if err != nil {
		t.Fatalf("Resolve after restore failed: %v", err)
	}
	canonical, err := restored.Canonical(restoredCluster, "de")
	if err != nil {
		t.Fatalf("Canonical after restore failed: %v", err)
	}
	if canonical.URL != "https://a.example/de" {
		t.Fatalf("restored canonical = %q, want the de page", canonical.URL)
	}
	def, ok := restored.DefaultPage(restoredCluster)
	if !ok || def.URL != "https://a.example/de" {
		t.Fatalf("restored default = %+v, %v; want the de page", def, ok)
	}
	locales, err := restored.PageLocales(restoredCluster)
	if err != nil {
		t.Fatalf("PageLocales after restore failed: %v", err)
	}
	if len(locales) != 2 || len(locales["en"]) != 1 {
		t.Fatalf("restored locale groups = %+v, want de and en", locales)
	}

	other := newLedger(t)
	keepID := mustRegister(t, other, "https://keep.example/de", "de", nil)
	if err := other.Restore([]byte("{not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed payload error = %v, want ErrBadSnapshot", err)
	}
	if _, err := other.Resolve(keepID); err != nil {
		t.Fatalf("state was damaged by failed restore: %v", err)
	}
}

func TestConcurrentRegisterSerializes(t *testing.T) {
	c := newLedger(t)
	const workers = 8
	var wg sync.WaitGroup
	ids := make([]impl.PageID, workers)
	errs := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			url := "https://p" + string(rune('a'+idx)) + ".example/de"
			ids[idx], errs[idx] = c.Register(impl.PageRef{URL: url, Locale: "de"}, "de", nil)
		}(i)
	}
	wg.Wait()

	clusters := make(map[impl.ClusterID]bool, workers)
	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("concurrent Register failed: %v", errs[i])
		}
		cluster, err := c.Resolve(ids[i])
		if err != nil {
			t.Fatalf("Resolve after concurrent register failed: %v", err)
		}
		clusters[cluster] = true
	}
	if len(clusters) != workers {
		t.Fatalf("cluster count = %d, want %d", len(clusters), workers)
	}
}
