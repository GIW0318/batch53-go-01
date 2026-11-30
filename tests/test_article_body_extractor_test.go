package task

import (
	"errors"
	"strings"
	"sync"
	"testing"

	impl "gsb/batch53-go-data-crawl2-04"
)

func newExtractor(t *testing.T) *impl.BodyExtractor {
	t.Helper()
	return impl.NewBodyExtractor(impl.ExtractorConfig{
		CacheCapacity: 3,
		MinLength:     20,
		MaxNoiseHints: 2,
	})
}

func longText(prefix string, repeat int) string {
	return strings.Repeat(prefix, repeat)
}

func TestSetProfileValidatesSite(t *testing.T) {
	e := newExtractor(t)

	if err := e.SetProfile("   ", impl.SiteProfile{MinLength: 10}); !errors.Is(err, impl.ErrInvalidSite) {
		t.Fatalf("blank site error = %v, want ErrInvalidSite", err)
	}
	if err := e.SetProfile("shop", impl.SiteProfile{MinLength: -1}); !errors.Is(err, impl.ErrInvalidProfile) {
		t.Fatalf("negative profile length error = %v, want ErrInvalidProfile", err)
	}
	if err := e.SetProfile("shop", impl.SiteProfile{MinLength: 30}); err != nil {
		t.Fatalf("SetProfile failed: %v", err)
	}

	page := impl.Page{URL: "https://shop.example/a", Site: "shop", Nodes: []impl.Node{
		{ID: "body", Tag: "p", Text: longText("正文", 12), Depth: 1},
	}}
	article, err := e.Extract(page, "shop")
	if err != nil {
		t.Fatalf("Extract failed: %v", err)
	}
	if article.Extracted || article.Reason != impl.ReasonBelowMin {
		t.Fatalf("article below the site profile = %+v, want below_min", article)
	}
}

func TestSetMinLengthAndNoiseHintsValidate(t *testing.T) {
	e := newExtractor(t)

	if err := e.SetMinLength(0); !errors.Is(err, impl.ErrInvalidMinLength) {
		t.Fatalf("zero min length error = %v, want ErrInvalidMinLength", err)
	}
	if err := e.SetMinLength(-2); !errors.Is(err, impl.ErrInvalidMinLength) {
		t.Fatalf("negative min length error = %v, want ErrInvalidMinLength", err)
	}
	if err := e.SetMinLength(40); err != nil {
		t.Fatalf("SetMinLength failed: %v", err)
	}
	if err := e.SetNoiseHints([]string{"alpha", "beta", "gamma"}); !errors.Is(err, impl.ErrTooManyHints) {
		t.Fatalf("hint overflow error = %v, want ErrTooManyHints", err)
	}
	if err := e.SetNoiseHints([]string{"alpha", "   "}); !errors.Is(err, impl.ErrInvalidHint) {
		t.Fatalf("blank hint error = %v, want ErrInvalidHint", err)
	}
	if err := e.SetNoiseHints([]string{"promo"}); err != nil {
		t.Fatalf("SetNoiseHints failed: %v", err)
	}

	page := impl.Page{URL: "https://shop.example/a", Site: "shop", Nodes: []impl.Node{
		{ID: "promo", Tag: "promo", Text: longText("推广", 20), Depth: 1},
		{ID: "body", Tag: "p", Text: longText("正文", 20), Depth: 1},
	}}
	candidates, err := e.Candidates(page)
	if err != nil {
		t.Fatalf("Candidates failed: %v", err)
	}
	if len(candidates) != 1 || candidates[0].ID != "body" {
		t.Fatalf("candidates = %+v, want only the body block", candidates)
	}
}

func TestCandidatesSkipNoiseAndTrackSpans(t *testing.T) {
	e := newExtractor(t)
	page := impl.Page{URL: "https://news.example/story", Site: "news", Nodes: []impl.Node{
		{ID: "nav", Tag: "nav", Text: "首页 产品 关于我们 联系方式", LinkText: "首页 产品 关于我们 联系方式"},
		{ID: "p1", Tag: "p", Text: "第一条正文段落讲述事件起因与背景并交代相关人员"},
		{ID: "p2", Tag: "p", Text: "第二条正文段落继续展开细节"},
		{ID: "aside", Tag: "aside", Text: "相关推荐另一篇文章值得一读"},
		{ID: "p3", Tag: "p", Text: "第三条正文段落给出结论"},
	}}

	candidates, err := e.Candidates(page)
	if err != nil {
		t.Fatalf("Candidates failed: %v", err)
	}
	if len(candidates) != 3 {
		t.Fatalf("candidate count = %d, want 3", len(candidates))
	}
	ids := []string{candidates[0].ID, candidates[1].ID, candidates[2].ID}
	if ids[0] != "p1" || ids[1] != "p2" || ids[2] != "p3" {
		t.Fatalf("candidate order = %v, want document order p1,p2,p3", ids)
	}
	second := candidates[1]
	if second.Index != 2 || second.LeftSpan != 1 || second.RightSpan != 0 {
		t.Fatalf("p2 spans = %+v, want index 2 with one clean sibling on the left", second)
	}
	if second.NoiseNeighbors != 1 {
		t.Fatalf("p2 noise neighbours = %d, want 1", second.NoiseNeighbors)
	}
	first := candidates[0]
	if first.Index != 1 || first.LeftSpan != 0 || first.RightSpan != 1 {
		t.Fatalf("p1 spans = %+v, want index 1 with one clean sibling on the right", first)
	}
}

func TestCandidatesRejectsEmptyPage(t *testing.T) {
	e := newExtractor(t)

	if _, err := e.Candidates(impl.Page{URL: "https://news.example/empty"}); !errors.Is(err, impl.ErrEmptyPage) {
		t.Fatalf("empty page error = %v, want ErrEmptyPage", err)
	}
	if _, err := e.Candidates(impl.Page{URL: "https://news.example/empty", Nodes: []impl.Node{}}); !errors.Is(err, impl.ErrEmptyPage) {
		t.Fatalf("empty node list error = %v, want ErrEmptyPage", err)
	}
}

func TestScoreLinkHeavyScoresLower(t *testing.T) {
	e := newExtractor(t)
	light := impl.Candidate{ID: "light", Text: longText("a", 100), LinkChars: 20}
	heavy := impl.Candidate{ID: "heavy", Text: longText("b", 100), LinkChars: 60}

	lightScore, err := e.Score(light)
	if err != nil {
		t.Fatalf("Score(light) failed: %v", err)
	}
	heavyScore, err := e.Score(heavy)
	if err != nil {
		t.Fatalf("Score(heavy) failed: %v", err)
	}
	if heavyScore.LinkDensity <= lightScore.LinkDensity {
		t.Fatalf("link density light=%f heavy=%f, want heavier link share to score higher", lightScore.LinkDensity, heavyScore.LinkDensity)
	}
	if lightScore.TextDensity <= heavyScore.TextDensity {
		t.Fatalf("text density light=%f heavy=%f, want less linked block to score higher", lightScore.TextDensity, heavyScore.TextDensity)
	}
	if lightScore.Total <= heavyScore.Total {
		t.Fatalf("total light=%f heavy=%f, want the text heavy block to win", lightScore.Total, heavyScore.Total)
	}
	for _, score := range []impl.Score{lightScore, heavyScore} {
		if score.TextDensity < 0 || score.TextDensity > 1 || score.LinkDensity < 0 || score.LinkDensity > 1 {
			t.Fatalf("density out of range: %+v", score)
		}
	}
}

func TestScorePunctuationAndEmptyCandidate(t *testing.T) {
	e := newExtractor(t)

	withMarks, err := e.Score(impl.Candidate{ID: "marked", Text: "你好。世界。", Punctuation: 2})
	if err != nil {
		t.Fatalf("Score(marked) failed: %v", err)
	}
	if withMarks.Punctuation <= 0 {
		t.Fatalf("punctuation score = %f, want positive for a block with stops", withMarks.Punctuation)
	}
	plain, err := e.Score(impl.Candidate{ID: "plain", Text: "你好世界"})
	if err != nil {
		t.Fatalf("Score(plain) failed: %v", err)
	}
	if plain.Punctuation != 0 {
		t.Fatalf("punctuation score = %f, want zero without stops", plain.Punctuation)
	}
	if _, err := e.Score(impl.Candidate{ID: "empty"}); !errors.Is(err, impl.ErrEmptyCandidate) {
		t.Fatalf("empty candidate error = %v, want ErrEmptyCandidate", err)
	}
}

func TestBoundaryExpandsOverCleanSiblings(t *testing.T) {
	e := newExtractor(t)

	got, err := e.Boundary(impl.Candidate{ID: "p2", Index: 2, Text: "x", LeftSpan: 1, RightSpan: 0})
	if err != nil {
		t.Fatalf("Boundary failed: %v", err)
	}
	if got.Start != 1 || got.End != 2 {
		t.Fatalf("boundary = %+v, want nodes 1..2", got)
	}
	if _, err := e.Boundary(impl.Candidate{ID: "nav", Index: 0, Text: "x", Noise: true}); !errors.Is(err, impl.ErrNoiseCandidate) {
		t.Fatalf("noise boundary error = %v, want ErrNoiseCandidate", err)
	}
	if _, err := e.Boundary(impl.Candidate{ID: "empty", Index: 0}); !errors.Is(err, impl.ErrEmptyCandidate) {
		t.Fatalf("empty boundary error = %v, want ErrEmptyCandidate", err)
	}
}

func TestExtractPicksDensestBlock(t *testing.T) {
	e := newExtractor(t)
	page := impl.Page{URL: "https://news.example/story", Site: "news", Nodes: []impl.Node{
		{ID: "nav", Tag: "nav", Text: "首页 产品 关于我们 联系方式", LinkText: "首页 产品 关于我们 联系方式"},
		{ID: "p1", Tag: "p", Text: "第一条正文段落讲述事件起因与背景并交代相关人员", Depth: 1},
		{ID: "p2", Tag: "p", Text: "第二条正文段落继续展开细节", Depth: 1},
		{ID: "aside", Tag: "aside", Text: "相关推荐另一篇文章值得一读", Depth: 1},
		{ID: "p3", Tag: "p", Text: "第三条正文段落给出结论", Depth: 1},
	}}
	want := "第一条正文段落讲述事件起因与背景并交代相关人员\n第二条正文段落继续展开细节"

	article, err := e.Extract(page, "news")
	if err != nil {
		t.Fatalf("Extract failed: %v", err)
	}
	if !article.Extracted {
		t.Fatalf("article = %+v, want an extracted body", article)
	}
	if article.Text != want {
		t.Fatalf("article text = %q, want %q", article.Text, want)
	}
	if article.Range.Start != 1 || article.Range.End != 2 {
		t.Fatalf("article range = %+v, want nodes 1..2", article.Range)
	}
	if article.Chars != len([]rune(want)) {
		t.Fatalf("article chars = %d, want %d", article.Chars, len([]rune(want)))
	}
	if article.URL != page.URL {
		t.Fatalf("article url = %q, want %q", article.URL, page.URL)
	}
}

func TestExtractBelowMinLengthReturnsNoArticle(t *testing.T) {
	e := newExtractor(t)
	if err := e.SetMinLength(50); err != nil {
		t.Fatalf("SetMinLength failed: %v", err)
	}
	page := impl.Page{URL: "https://news.example/short", Site: "news", Nodes: []impl.Node{
		{ID: "body", Tag: "p", Text: "正文太短", Depth: 1},
	}}

	article, err := e.Extract(page, "news")
	if err != nil {
		t.Fatalf("Extract failed: %v", err)
	}
	if article.Extracted {
		t.Fatalf("short article was accepted: %+v", article)
	}
	if article.Reason != impl.ReasonBelowMin {
		t.Fatalf("reason = %q, want %q", article.Reason, impl.ReasonBelowMin)
	}
	if article.Text != "" || article.Chars != 0 {
		t.Fatalf("short article carried text %q, want an explicit refusal", article.Text)
	}
}

func TestExtractNoCandidates(t *testing.T) {
	e := newExtractor(t)
	page := impl.Page{URL: "https://news.example/empty", Site: "news", Nodes: []impl.Node{
		{ID: "nav", Tag: "nav", Text: "首页 产品 关于我们"},
		{ID: "aside", Tag: "aside", Text: "热门推荐"},
	}}

	candidates, err := e.Candidates(page)
	if err != nil {
		t.Fatalf("Candidates failed: %v", err)
	}
	if len(candidates) != 0 {
		t.Fatalf("candidate count = %d, want 0", len(candidates))
	}
	article, err := e.Extract(page, "news")
	if err != nil {
		t.Fatalf("Extract failed: %v", err)
	}
	if article.Extracted || article.Reason != impl.ReasonNoCandidates {
		t.Fatalf("article = %+v, want no_candidates", article)
	}
	if article.Text != "" {
		t.Fatalf("article text = %q, want empty", article.Text)
	}
}

func TestExtractCachesBySite(t *testing.T) {
	e := newExtractor(t)
	page := impl.Page{URL: "https://shop.example/story", Site: "shop", Nodes: []impl.Node{
		{ID: "body", Tag: "p", Text: longText("正文", 30), Depth: 1},
	}}

	first, err := e.Extract(page, "shop")
	if err != nil {
		t.Fatalf("first Extract failed: %v", err)
	}
	second, err := e.Extract(page, "shop")
	if err != nil {
		t.Fatalf("second Extract failed: %v", err)
	}
	if first.Text != second.Text || first.Range != second.Range {
		t.Fatalf("cached result = %+v, want the same body as %+v", second, first)
	}
	stats := e.CacheStats()
	if stats.Entries != 1 || stats.Hits != 1 || stats.Misses != 1 || stats.Capacity != 3 {
		t.Fatalf("cache stats = %+v, want 1 entry, 1 hit, 1 miss and capacity 3", stats)
	}

	explain, err := e.Explain(page)
	if err != nil {
		t.Fatalf("Explain failed: %v", err)
	}
	if explain.Candidates != 1 || explain.Chosen != "body" || explain.Range != first.Range {
		t.Fatalf("explain = %+v, want the single body block", explain)
	}

	if err := e.Invalidate("shop"); err != nil {
		t.Fatalf("Invalidate failed: %v", err)
	}
	if after := e.CacheStats(); after.Entries != 0 {
		t.Fatalf("entries after invalidation = %d, want 0", after.Entries)
	}
	if err := e.Invalidate("unknown-site"); !errors.Is(err, impl.ErrSiteNotFound) {
		t.Fatalf("unknown site invalidation error = %v, want ErrSiteNotFound", err)
	}
}

func TestCacheCapacityEvicts(t *testing.T) {
	e := impl.NewBodyExtractor(impl.ExtractorConfig{CacheCapacity: 2, MinLength: 20, MaxNoiseHints: 2})
	for _, site := range []string{"s1", "s2", "s3"} {
		page := impl.Page{URL: "https://" + site + ".example/story", Site: site, Nodes: []impl.Node{
			{ID: "body", Tag: "p", Text: longText("正文", 30), Depth: 1},
		}}
		if _, err := e.Extract(page, site); err != nil {
			t.Fatalf("Extract(%s) failed: %v", site, err)
		}
	}
	stats := e.CacheStats()
	if stats.Entries != 2 || stats.Capacity != 2 || stats.Misses != 3 || stats.Hits != 0 {
		t.Fatalf("cache stats = %+v, want 2 entries, capacity 2, 3 misses", stats)
	}
}

func TestSnapshotRestoreKeepsResult(t *testing.T) {
	e := newExtractor(t)
	if err := e.SetProfile("shop", impl.SiteProfile{MinLength: 40}); err != nil {
		t.Fatalf("SetProfile failed: %v", err)
	}
	page := impl.Page{URL: "https://shop.example/story", Site: "shop", Nodes: []impl.Node{
		{ID: "body", Tag: "p", Text: longText("正文", 30), Depth: 1},
	}}
	before, err := e.Extract(page, "shop")
	if err != nil {
		t.Fatalf("Extract failed: %v", err)
	}
	payload, err := e.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	restored := newExtractor(t)
	if err := restored.Restore(payload); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	after, err := restored.Extract(page, "shop")
	if err != nil {
		t.Fatalf("Extract after restore failed: %v", err)
	}
	if after.Text != before.Text || after.Range != before.Range {
		t.Fatalf("result after restore = %+v, want %+v", after, before)
	}
	shortPage := impl.Page{URL: "https://shop.example/short", Site: "shop", Nodes: []impl.Node{
		{ID: "short", Tag: "p", Text: longText("短正文", 10), Depth: 1},
	}}
	shortArticle, err := restored.Extract(shortPage, "shop")
	if err != nil {
		t.Fatalf("Extract(short) failed: %v", err)
	}
	if shortArticle.Extracted || shortArticle.Reason != impl.ReasonBelowMin {
		t.Fatalf("restored profile was not applied: %+v", shortArticle)
	}

	other := newExtractor(t)
	if err := other.SetProfile("keep", impl.SiteProfile{MinLength: 20}); err != nil {
		t.Fatalf("SetProfile(keep) failed: %v", err)
	}
	if err := other.Restore([]byte("{not-a-snapshot")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed payload error = %v, want ErrBadSnapshot", err)
	}
	keepPage := impl.Page{URL: "https://keep.example/story", Site: "keep", Nodes: []impl.Node{
		{ID: "body", Tag: "p", Text: longText("正文", 30), Depth: 1},
	}}
	if article, err := other.Extract(keepPage, "keep"); err != nil || !article.Extracted {
		t.Fatalf("state was damaged by failed restore: %+v, %v", article, err)
	}
}

func TestExtractTiePrefersEarlierBlock(t *testing.T) {
	e := newExtractor(t)
	first := longText("A", 100)
	second := longText("B", 100)
	page := impl.Page{URL: "https://news.example/tie", Site: "news", Nodes: []impl.Node{
		{ID: "first", Tag: "p", Text: first, Depth: 1},
		{ID: "gap", Tag: "aside", Text: "相关推荐", Depth: 1},
		{ID: "second", Tag: "p", Text: second, Depth: 1},
	}}

	article, err := e.Extract(page, "news")
	if err != nil {
		t.Fatalf("Extract failed: %v", err)
	}
	if !article.Extracted || article.Text != first {
		t.Fatalf("tie result = %+v, want the earlier block", article)
	}
	if article.Range.Start != 0 || article.Range.End != 0 {
		t.Fatalf("tie range = %+v, want only the first node", article.Range)
	}
}

func TestConcurrentExtractSamePage(t *testing.T) {
	e := newExtractor(t)
	page := impl.Page{URL: "https://news.example/story", Site: "news", Nodes: []impl.Node{
		{ID: "body", Tag: "p", Text: longText("正文", 30), Depth: 1},
	}}

	const workers = 20
	var wg sync.WaitGroup
	articles := make([]impl.Article, workers)
	errs := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			articles[idx], errs[idx] = e.Extract(page, "news")
		}(i)
	}
	wg.Wait()

	for i := 0; i < workers; i++ {
		if errs[i] != nil {
			t.Fatalf("concurrent Extract failed: %v", errs[i])
		}
		if !articles[i].Extracted || articles[i].Text != page.Nodes[0].Text {
			t.Fatalf("article %d = %+v, want a consistent body", i, articles[i])
		}
	}
}
