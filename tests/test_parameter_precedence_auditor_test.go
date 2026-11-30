package task

import (
	"errors"
	"strings"
	"sync"
	"testing"

	impl "gsb/batch53-go-safety-vuln2-03"
)

func newParamAuditor() *impl.ParameterPrecedenceAuditor {
	return impl.NewParameterPrecedenceAuditor(impl.AuditConfig{MaxParams: 16, MaxValueLen: 128, MaxLayers: 3, MaxSnapshot: 1 << 16})
}

func declareQueryLayer(t *testing.T, a *impl.ParameterPrecedenceAuditor, layer, duplicate string) {
	t.Helper()
	if err := a.DeclareLayer(impl.LayerRule{Layer: layer, Sources: []string{impl.SourceQuery}, Duplicate: duplicate}); err != nil {
		t.Fatalf("DeclareLayer(%s) failed: %v", layer, err)
	}
}

func ingest(t *testing.T, a *impl.ParameterPrecedenceAuditor, req impl.Request) string {
	t.Helper()
	id, err := a.Ingest(req)
	if err != nil {
		t.Fatalf("Ingest(%s) failed: %v", req.ID, err)
	}
	return id
}

func TestDeclareLayerValidatesRule(t *testing.T) {
	a := newParamAuditor()

	bad := []impl.LayerRule{
		{Layer: "gateway", Sources: []string{impl.SourceQuery}, Duplicate: impl.DuplicateFirst},
		{Layer: impl.LayerProxy, Sources: nil, Duplicate: impl.DuplicateFirst},
		{Layer: impl.LayerProxy, Sources: []string{"cookie"}, Duplicate: impl.DuplicateFirst},
		{Layer: impl.LayerProxy, Sources: []string{impl.SourceQuery}, Duplicate: "middle"},
	}
	for _, rule := range bad {
		if err := a.DeclareLayer(rule); !errors.Is(err, impl.ErrInvalidLayer) {
			t.Fatalf("DeclareLayer(%+v) error = %v, want ErrInvalidLayer", rule, err)
		}
	}
	good := impl.LayerRule{Layer: impl.LayerProxy, Sources: []string{impl.SourceQuery, impl.SourceForm}, Duplicate: impl.DuplicateFirst}
	if err := a.DeclareLayer(good); err != nil {
		t.Fatalf("DeclareLayer(good) failed: %v", err)
	}
	if err := a.DeclareLayer(good); !errors.Is(err, impl.ErrInvalidLayer) {
		t.Fatalf("redeclare error = %v, want ErrInvalidLayer", err)
	}
}

func TestIngestRejectsBlankAndDuplicateID(t *testing.T) {
	a := newParamAuditor()

	if _, err := a.Ingest(impl.Request{ID: " ", Endpoint: "api"}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank id error = %v, want ErrInvalidRequest", err)
	}
	if _, err := a.Ingest(impl.Request{ID: "req-1", Endpoint: ""}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("blank endpoint error = %v, want ErrInvalidRequest", err)
	}
	if _, err := a.Ingest(impl.Request{ID: "req-1", Endpoint: "api"}); err != nil {
		t.Fatalf("first Ingest failed: %v", err)
	}
	if _, err := a.Ingest(impl.Request{ID: "req-1", Endpoint: "api"}); !errors.Is(err, impl.ErrInvalidRequest) {
		t.Fatalf("duplicate id error = %v, want ErrInvalidRequest", err)
	}
}

func TestIngestStartsInRawState(t *testing.T) {
	a := newParamAuditor()
	id := ingest(t, a, impl.Request{ID: "req-1", Endpoint: "api", Query: "a=1"})

	if got := a.State(id); got != impl.ParamRaw {
		t.Fatalf("state = %q, want %q", got, impl.ParamRaw)
	}
}

func TestParseLayerQueryKeepsFirstValue(t *testing.T) {
	a := newParamAuditor()
	declareQueryLayer(t, a, impl.LayerProxy, impl.DuplicateFirst)
	id := ingest(t, a, impl.Request{ID: "req-1", Endpoint: "api", Query: "a=1&a=2&name=Alice%20Smith"})

	got, err := a.ParseLayer(id, impl.LayerProxy)
	if err != nil {
		t.Fatalf("ParseLayer failed: %v", err)
	}
	if got["a"] != "1" {
		t.Fatalf("a = %q, want %q", got["a"], "1")
	}
	if got["name"] != "Alice Smith" {
		t.Fatalf("name = %q, want %q", got["name"], "Alice Smith")
	}
}

func TestParseLayerDuplicateLastWins(t *testing.T) {
	a := newParamAuditor()
	declareQueryLayer(t, a, impl.LayerProxy, impl.DuplicateLast)
	id := ingest(t, a, impl.Request{ID: "req-1", Endpoint: "api", Query: "a=1&a=2"})

	got, err := a.ParseLayer(id, impl.LayerProxy)
	if err != nil {
		t.Fatalf("ParseLayer failed: %v", err)
	}
	if got["a"] != "2" {
		t.Fatalf("a = %q, want %q", got["a"], "2")
	}
}

func TestParseLayerFormAndHeaderAreCaseInsensitive(t *testing.T) {
	a := newParamAuditor()
	if err := a.DeclareLayer(impl.LayerRule{Layer: impl.LayerFramework, Sources: []string{impl.SourceForm, impl.SourceHeader}, Duplicate: impl.DuplicateFirst}); err != nil {
		t.Fatalf("DeclareLayer failed: %v", err)
	}
	id := ingest(t, a, impl.Request{
		ID:       "req-1",
		Endpoint: "api",
		Form:     "b=2&c=x",
		Headers:  map[string][]string{"X-Token": {"t1", "t2"}},
	})

	got, err := a.ParseLayer(id, impl.LayerFramework)
	if err != nil {
		t.Fatalf("ParseLayer failed: %v", err)
	}
	if got["b"] != "2" || got["c"] != "x" {
		t.Fatalf("form values = %v, want b=2 c=x", got)
	}
	if got["x-token"] != "t1" {
		t.Fatalf("x-token = %q, want %q", got["x-token"], "t1")
	}
}

func TestParseLayerBodyKeepsDuplicateKeys(t *testing.T) {
	a := newParamAuditor()
	if err := a.DeclareLayer(impl.LayerRule{Layer: impl.LayerHandler, Sources: []string{impl.SourceBody}, Duplicate: impl.DuplicateLast}); err != nil {
		t.Fatalf("DeclareLayer failed: %v", err)
	}
	id := ingest(t, a, impl.Request{ID: "req-1", Endpoint: "api", Body: `{"c":"1","c":"2","d":"z"}`})

	got, err := a.ParseLayer(id, impl.LayerHandler)
	if err != nil {
		t.Fatalf("ParseLayer failed: %v", err)
	}
	if got["c"] != "2" {
		t.Fatalf("c = %q, want %q", got["c"], "2")
	}
	if got["d"] != "z" {
		t.Fatalf("d = %q, want %q", got["d"], "z")
	}
}

func TestParseLayerRejectsUnknownLayer(t *testing.T) {
	a := newParamAuditor()
	id := ingest(t, a, impl.Request{ID: "req-1", Endpoint: "api", Query: "a=1"})

	if _, err := a.ParseLayer(id, impl.LayerHandler); !errors.Is(err, impl.ErrUnknownLayer) {
		t.Fatalf("ParseLayer error = %v, want ErrUnknownLayer", err)
	}
}

func TestParseLayerRejectsBadPercentEncoding(t *testing.T) {
	a := newParamAuditor()
	declareQueryLayer(t, a, impl.LayerProxy, impl.DuplicateFirst)
	id := ingest(t, a, impl.Request{ID: "req-1", Endpoint: "api", Query: "a=%zz"})

	if _, err := a.ParseLayer(id, impl.LayerProxy); !errors.Is(err, impl.ErrDecodeFailure) {
		t.Fatalf("ParseLayer error = %v, want ErrDecodeFailure", err)
	}
}

func TestStateAdvancesToLayeredAndAdjudicated(t *testing.T) {
	a := newParamAuditor()
	if err := a.DeclareLayer(impl.LayerRule{Layer: impl.LayerProxy, Sources: []string{impl.SourceQuery}, Duplicate: impl.DuplicateFirst}); err != nil {
		t.Fatalf("DeclareLayer(proxy) failed: %v", err)
	}
	if err := a.DeclareLayer(impl.LayerRule{Layer: impl.LayerFramework, Sources: []string{impl.SourceForm}, Duplicate: impl.DuplicateLast}); err != nil {
		t.Fatalf("DeclareLayer(framework) failed: %v", err)
	}
	if err := a.DeclareLayer(impl.LayerRule{Layer: impl.LayerHandler, Sources: []string{impl.SourceBody}, Duplicate: impl.DuplicateLast}); err != nil {
		t.Fatalf("DeclareLayer(handler) failed: %v", err)
	}
	id := ingest(t, a, impl.Request{ID: "req-1", Endpoint: "api", Query: "a=1", Form: "b=2", Body: `{"c":"3"}`})
	layers := []string{impl.LayerProxy, impl.LayerFramework, impl.LayerHandler}
	for i, layer := range layers {
		if _, err := a.ParseLayer(id, layer); err != nil {
			t.Fatalf("ParseLayer(%s) failed: %v", layer, err)
		}
		if i < len(layers)-1 {
			if got := a.State(id); got != impl.ParamDecoded {
				t.Fatalf("state after %s = %q, want %q", layer, got, impl.ParamDecoded)
			}
		}
	}
	if got := a.State(id); got != impl.ParamLayered {
		t.Fatalf("state after all layers = %q, want %q", got, impl.ParamLayered)
	}
	if _, err := a.Compare(id); err != nil {
		t.Fatalf("Compare failed: %v", err)
	}
	if got := a.State(id); got != impl.ParamAdjudicated {
		t.Fatalf("state after compare = %q, want %q", got, impl.ParamAdjudicated)
	}
}

func TestCompareReportsCrossLayerDivergence(t *testing.T) {
	a := newParamAuditor()
	if err := a.DeclareLayer(impl.LayerRule{Layer: impl.LayerProxy, Sources: []string{impl.SourceQuery}, Duplicate: impl.DuplicateFirst}); err != nil {
		t.Fatalf("DeclareLayer(proxy) failed: %v", err)
	}
	if err := a.DeclareLayer(impl.LayerRule{Layer: impl.LayerHandler, Sources: []string{impl.SourceForm}, Duplicate: impl.DuplicateFirst}); err != nil {
		t.Fatalf("DeclareLayer(handler) failed: %v", err)
	}
	id := ingest(t, a, impl.Request{ID: "req-1", Endpoint: "api", Query: "a=1&only=7", Form: "a=2"})
	if _, err := a.ParseLayer(id, impl.LayerProxy); err != nil {
		t.Fatalf("ParseLayer(proxy) failed: %v", err)
	}
	if _, err := a.ParseLayer(id, impl.LayerHandler); err != nil {
		t.Fatalf("ParseLayer(handler) failed: %v", err)
	}

	divs, err := a.Compare(id)
	if err != nil {
		t.Fatalf("Compare failed: %v", err)
	}
	if len(divs) != 1 {
		t.Fatalf("divergences = %+v, want exactly 1", divs)
	}
	d := divs[0]
	if d.Key != "a" || d.LayerA != impl.LayerProxy || d.LayerB != impl.LayerHandler || d.ValueA != "1" || d.ValueB != "2" {
		t.Fatalf("divergence = %+v, want a/proxy/1/handler/2", d)
	}
	stats := a.Stats("api")
	if stats.Requests != 1 || stats.Divergences != 1 {
		t.Fatalf("stats = %+v, want requests=1 divergences=1", stats)
	}
}

func TestEffectiveUsesLastDeclaredLayer(t *testing.T) {
	a := newParamAuditor()
	if err := a.DeclareLayer(impl.LayerRule{Layer: impl.LayerProxy, Sources: []string{impl.SourceQuery}, Duplicate: impl.DuplicateFirst}); err != nil {
		t.Fatalf("DeclareLayer(proxy) failed: %v", err)
	}
	if err := a.DeclareLayer(impl.LayerRule{Layer: impl.LayerHandler, Sources: []string{impl.SourceForm}, Duplicate: impl.DuplicateFirst}); err != nil {
		t.Fatalf("DeclareLayer(handler) failed: %v", err)
	}
	id := ingest(t, a, impl.Request{ID: "req-1", Endpoint: "api", Query: "price=10", Form: "price=12"})
	if _, err := a.ParseLayer(id, impl.LayerProxy); err != nil {
		t.Fatalf("ParseLayer(proxy) failed: %v", err)
	}
	if _, err := a.ParseLayer(id, impl.LayerHandler); err != nil {
		t.Fatalf("ParseLayer(handler) failed: %v", err)
	}

	eff, err := a.Effective(id, "price")
	if err != nil {
		t.Fatalf("Effective failed: %v", err)
	}
	if eff.Value != "12" || eff.Layer != impl.LayerHandler {
		t.Fatalf("effective = %+v, want value=12 layer=handler", eff)
	}
	if !eff.Divergent {
		t.Fatalf("effective = %+v, want divergent=true", eff)
	}
	if eff.Values[impl.LayerProxy] != "10" {
		t.Fatalf("per layer values = %v, want proxy=10", eff.Values)
	}
}

func TestExplainSummarizesRequest(t *testing.T) {
	a := newParamAuditor()
	if err := a.DeclareLayer(impl.LayerRule{Layer: impl.LayerProxy, Sources: []string{impl.SourceQuery}, Duplicate: impl.DuplicateFirst}); err != nil {
		t.Fatalf("DeclareLayer(proxy) failed: %v", err)
	}
	if err := a.DeclareLayer(impl.LayerRule{Layer: impl.LayerHandler, Sources: []string{impl.SourceForm}, Duplicate: impl.DuplicateFirst}); err != nil {
		t.Fatalf("DeclareLayer(handler) failed: %v", err)
	}
	id := ingest(t, a, impl.Request{ID: "req-1", Endpoint: "api", Query: "a=1", Form: "a=2"})
	if _, err := a.ParseLayer(id, impl.LayerProxy); err != nil {
		t.Fatalf("ParseLayer(proxy) failed: %v", err)
	}
	if _, err := a.ParseLayer(id, impl.LayerHandler); err != nil {
		t.Fatalf("ParseLayer(handler) failed: %v", err)
	}
	if _, err := a.Compare(id); err != nil {
		t.Fatalf("Compare failed: %v", err)
	}

	line := a.Explain(id)
	for _, want := range []string{"req-1", "state=adjudicated", "divergences=1"} {
		if !strings.Contains(line, want) {
			t.Fatalf("Explain(%q) = %q, missing %q", id, line, want)
		}
	}
}

func TestSnapshotRestoreKeepsAdjudication(t *testing.T) {
	a := newParamAuditor()
	if err := a.DeclareLayer(impl.LayerRule{Layer: impl.LayerProxy, Sources: []string{impl.SourceQuery}, Duplicate: impl.DuplicateFirst}); err != nil {
		t.Fatalf("DeclareLayer(proxy) failed: %v", err)
	}
	if err := a.DeclareLayer(impl.LayerRule{Layer: impl.LayerHandler, Sources: []string{impl.SourceForm}, Duplicate: impl.DuplicateFirst}); err != nil {
		t.Fatalf("DeclareLayer(handler) failed: %v", err)
	}
	id := ingest(t, a, impl.Request{ID: "req-1", Endpoint: "api", Query: "a=1", Form: "a=2"})
	if _, err := a.ParseLayer(id, impl.LayerProxy); err != nil {
		t.Fatalf("ParseLayer(proxy) failed: %v", err)
	}
	if _, err := a.ParseLayer(id, impl.LayerHandler); err != nil {
		t.Fatalf("ParseLayer(handler) failed: %v", err)
	}
	if _, err := a.Compare(id); err != nil {
		t.Fatalf("Compare failed: %v", err)
	}

	data, err := a.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("Snapshot returned an empty payload")
	}
	restored := newParamAuditor()
	if err := restored.Restore(data); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	if got := restored.State(id); got != impl.ParamAdjudicated {
		t.Fatalf("restored state = %q, want %q", got, impl.ParamAdjudicated)
	}
	divs, err := restored.Compare(id)
	if err != nil {
		t.Fatalf("restored Compare failed: %v", err)
	}
	if len(divs) != 1 || divs[0].Key != "a" {
		t.Fatalf("restored divergences = %+v, want one for a", divs)
	}
	stats := restored.Stats("api")
	if stats.Requests != 1 || stats.Divergences != 1 {
		t.Fatalf("restored stats = %+v, want requests=1 divergences=1", stats)
	}
}

func TestConcurrentIngestKeepsRequestsIndependent(t *testing.T) {
	a := newParamAuditor()
	declareQueryLayer(t, a, impl.LayerProxy, impl.DuplicateFirst)

	const workers = 8
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := impl.Request{ID: "req-" + string(rune('a'+i)), Endpoint: "api", Query: "k=v"}
			got, err := a.Ingest(id)
			if err != nil {
				t.Errorf("concurrent Ingest failed: %v", err)
				return
			}
			values, err := a.ParseLayer(got, impl.LayerProxy)
			if err != nil {
				t.Errorf("concurrent ParseLayer failed: %v", err)
				return
			}
			if values["k"] != "v" {
				t.Errorf("concurrent values = %v, want k=v", values)
			}
		}(i)
	}
	wg.Wait()

	stats := a.Stats("api")
	if stats.Requests != workers {
		t.Fatalf("stats requests = %d, want %d", stats.Requests, workers)
	}
}
