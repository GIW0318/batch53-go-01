package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"

	impl "gsb/batch53-go-infra-cloud2-02"
)

func newRouter() *impl.CRDConversionRouter {
	return impl.NewCRDConversionRouter(impl.RouterConfig{})
}

func mustVersion(t *testing.T, r *impl.CRDConversionRouter, name string, served bool) {
	t.Helper()
	if err := r.RegisterVersion(impl.VersionSpec{Name: name, Served: served}); err != nil {
		t.Fatalf("RegisterVersion(%s) failed: %v", name, err)
	}
}

func mustConversion(t *testing.T, r *impl.CRDConversionRouter, from, to string, renames map[string]string, drop []string) {
	t.Helper()
	if err := r.RegisterConversion(impl.Conversion{From: from, To: to, Renames: renames, Drop: drop}); err != nil {
		t.Fatalf("RegisterConversion(%s->%s) failed: %v", from, to, err)
	}
}

func versionInfo(t *testing.T, r *impl.CRDConversionRouter, name string) impl.VersionInfo {
	t.Helper()
	for _, info := range r.Versions() {
		if info.Name == name {
			return info
		}
	}
	t.Fatalf("version %s not listed by Versions", name)
	return impl.VersionInfo{}
}

func asInt(t *testing.T, v any) int64 {
	t.Helper()
	switch n := v.(type) {
	case int:
		return int64(n)
	case int64:
		return n
	case float64:
		return int64(n)
	case json.Number:
		i, err := n.Int64()
		if err != nil {
			t.Fatalf("json number %v is not an integer: %v", v, err)
		}
		return i
	default:
		t.Fatalf("value %v has type %T, want numeric", v, v)
	}
	return 0
}

func TestRegisterVersionValidatesAndLimits(t *testing.T) {
	r := newRouter()

	if err := r.RegisterVersion(impl.VersionSpec{Name: " "}); !errors.Is(err, impl.ErrInvalidVersion) {
		t.Fatalf("blank name error = %v, want ErrInvalidVersion", err)
	}
	mustVersion(t, r, "v1", true)
	if err := r.RegisterVersion(impl.VersionSpec{Name: "v1", Served: true}); !errors.Is(err, impl.ErrVersionExists) {
		t.Fatalf("duplicate error = %v, want ErrVersionExists", err)
	}

	limited := impl.NewCRDConversionRouter(impl.RouterConfig{MaxVersions: 1})
	mustVersion(t, limited, "v1", true)
	if err := limited.RegisterVersion(impl.VersionSpec{Name: "v2", Served: true}); !errors.Is(err, impl.ErrVersionLimit) {
		t.Fatalf("version limit error = %v, want ErrVersionLimit", err)
	}
}

func TestStorageVersionMustBeRegistered(t *testing.T) {
	r := newRouter()

	if err := r.SetStorageVersion("v1"); !errors.Is(err, impl.ErrVersionUnknown) {
		t.Fatalf("unknown storage version error = %v, want ErrVersionUnknown", err)
	}
	mustVersion(t, r, "v1", true)
	mustVersion(t, r, "v2", true)
	if err := r.SetStorageVersion("v2"); err != nil {
		t.Fatalf("SetStorageVersion(v2) failed: %v", err)
	}
	if info := versionInfo(t, r, "v2"); !info.Storage {
		t.Fatalf("v2 info = %+v, want Storage true", info)
	}
	if info := versionInfo(t, r, "v1"); info.Storage {
		t.Fatalf("v1 info = %+v, want Storage false", info)
	}
	if got := len(r.Versions()); got != 2 {
		t.Fatalf("Versions length = %d, want 2", got)
	}
	if err := r.SetStorageVersion(" "); !errors.Is(err, impl.ErrInvalidVersion) {
		t.Fatalf("blank storage version error = %v, want ErrInvalidVersion", err)
	}
}

func TestConvertRenamesAndPreservesUnknownFields(t *testing.T) {
	r := newRouter()
	mustVersion(t, r, "v1", true)
	mustVersion(t, r, "v2", true)
	mustConversion(t, r, "v1", "v2", map[string]string{"replicas": "replicaCount"}, nil)

	in := map[string]any{
		"replicas": 3,
		"image":    "nginx",
		"unknown":  map[string]any{"a": 1},
	}
	out, err := r.Convert(in, "v1", "v2")
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}
	if asInt(t, out["replicaCount"]) != 3 {
		t.Fatalf("replicaCount = %v, want 3", out["replicaCount"])
	}
	if _, ok := out["replicas"]; ok {
		t.Fatal("converted object still carries replicas")
	}
	if out["image"] != "nginx" {
		t.Fatalf("image = %v, want nginx", out["image"])
	}
	if _, ok := out["unknown"]; !ok {
		t.Fatal("unknown field was dropped")
	}
	if asInt(t, in["replicas"]) != 3 {
		t.Fatalf("input replicas = %v, want untouched 3", in["replicas"])
	}
	if _, ok := in["replicaCount"]; ok {
		t.Fatal("Convert mutated the input map")
	}
}

func TestConvertDropsDeclaredFields(t *testing.T) {
	r := newRouter()
	mustVersion(t, r, "v1", true)
	mustVersion(t, r, "v2", true)
	mustConversion(t, r, "v1", "v2", nil, []string{"legacy", "debug"})

	out, err := r.Convert(map[string]any{"image": "x", "legacy": 1, "debug": true}, "v1", "v2")
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}
	if len(out) != 1 || out["image"] != "x" {
		t.Fatalf("converted body = %v, want only image", out)
	}
}

func TestConvertRejectsUnknownVersionsAndDuplicateEdges(t *testing.T) {
	r := newRouter()
	mustVersion(t, r, "v1", true)
	mustVersion(t, r, "v2", true)

	if _, err := r.Convert(map[string]any{}, "v9", "v1"); !errors.Is(err, impl.ErrVersionUnknown) {
		t.Fatalf("unknown source error = %v, want ErrVersionUnknown", err)
	}
	if _, err := r.Convert(map[string]any{}, "v1", "v2"); !errors.Is(err, impl.ErrNoConversionPath) {
		t.Fatalf("missing path error = %v, want ErrNoConversionPath", err)
	}
	if err := r.RegisterConversion(impl.Conversion{From: "v9", To: "v1"}); !errors.Is(err, impl.ErrInvalidConversion) {
		t.Fatalf("unknown endpoint error = %v, want ErrInvalidConversion", err)
	}
	if err := r.RegisterConversion(impl.Conversion{From: "v1", To: "v2"}); err != nil {
		t.Fatalf("first conversion registration failed: %v", err)
	}
	if err := r.RegisterConversion(impl.Conversion{From: "v1", To: "v2"}); !errors.Is(err, impl.ErrConversionExists) {
		t.Fatalf("duplicate edge error = %v, want ErrConversionExists", err)
	}
}

func TestConvertUsesShortestPath(t *testing.T) {
	r := newRouter()
	mustVersion(t, r, "v1", true)
	mustVersion(t, r, "v2", true)
	mustVersion(t, r, "v3", true)
	mustConversion(t, r, "v1", "v2", map[string]string{"a": "b"}, nil)
	mustConversion(t, r, "v2", "v3", map[string]string{"b": "c"}, nil)
	mustConversion(t, r, "v1", "v3", map[string]string{"a": "z"}, nil)

	out, err := r.Convert(map[string]any{"a": 1}, "v1", "v3")
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}
	if asInt(t, out["z"]) != 1 {
		t.Fatalf("z = %v, want 1 from the direct edge", out["z"])
	}
	if _, ok := out["c"]; ok {
		t.Fatal("Convert took the two-hop path instead of the direct edge")
	}
}

func TestWriteStoresInStorageVersionAndReadConverts(t *testing.T) {
	r := newRouter()
	mustVersion(t, r, "v1", true)
	mustVersion(t, r, "v2", true)
	mustConversion(t, r, "v1", "v2", map[string]string{"replicas": "replicaCount"}, nil)
	mustConversion(t, r, "v2", "v1", map[string]string{"replicaCount": "replicas"}, nil)
	if err := r.SetStorageVersion("v2"); err != nil {
		t.Fatalf("SetStorageVersion failed: %v", err)
	}

	gen, err := r.Write("app", "v1", map[string]any{"replicas": 2, "image": "x"}, 0)
	if err != nil {
		t.Fatalf("Write failed: %v", err)
	}
	if gen != 1 {
		t.Fatalf("generation = %d, want 1", gen)
	}
	view, err := r.Read("app", "v2")
	if err != nil {
		t.Fatalf("Read v2 failed: %v", err)
	}
	if view.Version != "v2" || view.Generation != 1 {
		t.Fatalf("view header = %+v, want v2 generation 1", view)
	}
	if asInt(t, view.Body["replicaCount"]) != 2 || view.Body["image"] != "x" {
		t.Fatalf("v2 body = %v, want replicaCount 2 and image x", view.Body)
	}
	old, err := r.Read("app", "v1")
	if err != nil {
		t.Fatalf("Read v1 failed: %v", err)
	}
	if asInt(t, old.Body["replicas"]) != 2 {
		t.Fatalf("v1 body = %v, want replicas 2", old.Body)
	}
	raw, ok := r.Object("app")
	if !ok {
		t.Fatal("Object(app) missing")
	}
	if raw.Version != "v2" {
		t.Fatalf("stored version = %s, want v2", raw.Version)
	}
	if _, exists := raw.Body["replicas"]; exists {
		t.Fatalf("stored body = %v, still carries the v1 field", raw.Body)
	}
}

func TestWriteRejectsUnservedVersion(t *testing.T) {
	r := newRouter()
	mustVersion(t, r, "v1", true)
	mustVersion(t, r, "v2", false)
	mustConversion(t, r, "v1", "v2", map[string]string{"replicas": "replicaCount"}, nil)
	mustConversion(t, r, "v2", "v1", map[string]string{"replicaCount": "replicas"}, nil)
	if err := r.SetStorageVersion("v1"); err != nil {
		t.Fatalf("SetStorageVersion failed: %v", err)
	}

	if _, err := r.Write("app", "v2", map[string]any{"replicaCount": 1}, 0); !errors.Is(err, impl.ErrVersionNotServed) {
		t.Fatalf("unserved write error = %v, want ErrVersionNotServed", err)
	}
	if _, ok := r.Object("app"); ok {
		t.Fatal("unserved write still created an object")
	}
	if _, err := r.Write("app", "v1", map[string]any{"replicas": 1}, 0); err != nil {
		t.Fatalf("served write failed: %v", err)
	}
	if err := r.SetServed("v2", true); err != nil {
		t.Fatalf("SetServed failed: %v", err)
	}
	if _, err := r.Write("next", "v2", map[string]any{"replicaCount": 4}, 0); err != nil {
		t.Fatalf("write after enabling v2 failed: %v", err)
	}
	if err := r.SetServed("v9", true); !errors.Is(err, impl.ErrVersionUnknown) {
		t.Fatalf("unknown SetServed error = %v, want ErrVersionUnknown", err)
	}
}

func TestValidateChecksRequiredFieldsAndLimit(t *testing.T) {
	r := impl.NewCRDConversionRouter(impl.RouterConfig{MaxFields: 2})
	if err := r.RegisterVersion(impl.VersionSpec{Name: "v2", Served: true, Required: []string{"image"}}); err != nil {
		t.Fatalf("RegisterVersion failed: %v", err)
	}

	if err := r.Validate("v2", map[string]any{"image": "x"}); err != nil {
		t.Fatalf("valid body rejected: %v", err)
	}
	if err := r.Validate("v2", map[string]any{"mode": "x"}); !errors.Is(err, impl.ErrValidation) {
		t.Fatalf("missing required field error = %v, want ErrValidation", err)
	}
	if err := r.Validate("v2", map[string]any{"image": "x", "a": 1, "b": 2}); !errors.Is(err, impl.ErrFieldLimit) {
		t.Fatalf("field limit error = %v, want ErrFieldLimit", err)
	}
	if err := r.Validate("v9", map[string]any{}); !errors.Is(err, impl.ErrVersionUnknown) {
		t.Fatalf("unknown version error = %v, want ErrVersionUnknown", err)
	}
}

func TestWriteIncrementsGenerationAndEnforcesObjectLimit(t *testing.T) {
	r := impl.NewCRDConversionRouter(impl.RouterConfig{MaxObjects: 1})
	mustVersion(t, r, "v1", true)
	if err := r.SetStorageVersion("v1"); err != nil {
		t.Fatalf("SetStorageVersion failed: %v", err)
	}

	gen, err := r.Write("a", "v1", map[string]any{"x": 1}, 0)
	if err != nil || gen != 1 {
		t.Fatalf("first write = (%d,%v), want (1,nil)", gen, err)
	}
	gen, err = r.Write("a", "v1", map[string]any{"x": 2}, 1)
	if err != nil || gen != 2 {
		t.Fatalf("second write = (%d,%v), want (2,nil)", gen, err)
	}
	if _, err := r.Write("b", "v1", map[string]any{"x": 1}, 0); !errors.Is(err, impl.ErrObjectLimit) {
		t.Fatalf("object limit error = %v, want ErrObjectLimit", err)
	}
	view, err := r.Read("a", "v1")
	if err != nil {
		t.Fatalf("Read failed: %v", err)
	}
	if view.Generation != 2 || asInt(t, view.Body["x"]) != 2 {
		t.Fatalf("stored view = %+v, want generation 2 and x 2", view)
	}
}

func TestReadAndDeleteUnknownObject(t *testing.T) {
	r := newRouter()
	mustVersion(t, r, "v1", true)
	if err := r.SetStorageVersion("v1"); err != nil {
		t.Fatalf("SetStorageVersion failed: %v", err)
	}

	if _, err := r.Read("ghost", "v1"); !errors.Is(err, impl.ErrObjectNotFound) {
		t.Fatalf("unknown read error = %v, want ErrObjectNotFound", err)
	}
	if err := r.DeleteObject("ghost"); !errors.Is(err, impl.ErrObjectNotFound) {
		t.Fatalf("unknown delete error = %v, want ErrObjectNotFound", err)
	}
	if _, err := r.Write("a", "v1", map[string]any{"x": 1}, 0); err != nil {
		t.Fatalf("Write failed: %v", err)
	}
	if err := r.DeleteObject("a"); err != nil {
		t.Fatalf("DeleteObject failed: %v", err)
	}
	if _, err := r.Read("a", "v1"); !errors.Is(err, impl.ErrObjectNotFound) {
		t.Fatalf("read after delete error = %v, want ErrObjectNotFound", err)
	}
}

func TestRestoreRejectsMalformedPayload(t *testing.T) {
	r := newRouter()
	mustVersion(t, r, "v1", true)
	if err := r.SetStorageVersion("v1"); err != nil {
		t.Fatalf("SetStorageVersion failed: %v", err)
	}
	if _, err := r.Write("a", "v1", map[string]any{"x": 1}, 0); err != nil {
		t.Fatalf("Write failed: %v", err)
	}

	if err := r.Restore([]byte("{")); !errors.Is(err, impl.ErrBadSnapshot) {
		t.Fatalf("malformed restore error = %v, want ErrBadSnapshot", err)
	}
	if got := len(r.Versions()); got != 1 {
		t.Fatalf("Versions length after bad restore = %d, want 1", got)
	}
	if _, err := r.Read("a", "v1"); err != nil {
		t.Fatalf("object lost after bad restore: %v", err)
	}
}

func TestSnapshotRestoreKeepsGraphStorageAndObjects(t *testing.T) {
	r := newRouter()
	mustVersion(t, r, "v1", true)
	mustVersion(t, r, "v2", true)
	mustConversion(t, r, "v1", "v2", map[string]string{"replicas": "replicaCount"}, nil)
	mustConversion(t, r, "v2", "v1", map[string]string{"replicaCount": "replicas"}, nil)
	if err := r.SetStorageVersion("v2"); err != nil {
		t.Fatalf("SetStorageVersion failed: %v", err)
	}
	if _, err := r.Write("keep", "v1", map[string]any{"replicas": 2}, 0); err != nil {
		t.Fatalf("Write keep failed: %v", err)
	}
	snap, err := r.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}

	if _, err := r.Write("drop", "v1", map[string]any{"replicas": 9}, 0); err != nil {
		t.Fatalf("Write drop failed: %v", err)
	}
	if err := r.SetStorageVersion("v1"); err != nil {
		t.Fatalf("SetStorageVersion(v1) failed: %v", err)
	}
	if err := r.SetServed("v2", false); err != nil {
		t.Fatalf("SetServed failed: %v", err)
	}
	if err := r.Restore(snap); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	if got := len(r.Versions()); got != 2 {
		t.Fatalf("Versions length = %d, want 2", got)
	}
	if info := versionInfo(t, r, "v2"); !info.Storage || !info.Served {
		t.Fatalf("v2 info after restore = %+v, want storage and served", info)
	}
	view, err := r.Read("keep", "v2")
	if err != nil {
		t.Fatalf("Read keep failed: %v", err)
	}
	if asInt(t, view.Body["replicaCount"]) != 2 {
		t.Fatalf("restored replicaCount = %v, want 2", view.Body["replicaCount"])
	}
	if _, ok := r.Object("drop"); ok {
		t.Fatal("object written after snapshot survived restore")
	}
}

func TestDefaultsFillOnlyMissingFields(t *testing.T) {
	r := newRouter()
	if err := r.RegisterVersion(impl.VersionSpec{
		Name:     "v2",
		Served:   true,
		Defaults: map[string]any{"mode": "standard"},
	}); err != nil {
		t.Fatalf("RegisterVersion failed: %v", err)
	}
	if err := r.SetStorageVersion("v2"); err != nil {
		t.Fatalf("SetStorageVersion failed: %v", err)
	}

	if _, err := r.Write("a", "v2", map[string]any{"image": "x"}, 0); err != nil {
		t.Fatalf("Write a failed: %v", err)
	}
	view, err := r.Read("a", "v2")
	if err != nil {
		t.Fatalf("Read a failed: %v", err)
	}
	if view.Body["mode"] != "standard" {
		t.Fatalf("default mode = %v, want standard", view.Body["mode"])
	}
	raw, ok := r.Object("a")
	if !ok {
		t.Fatal("Object(a) missing")
	}
	if _, exists := raw.Body["mode"]; exists {
		t.Fatalf("stored body = %v, default was persisted", raw.Body)
	}

	if _, err := r.Write("b", "v2", map[string]any{"image": "y", "mode": "custom"}, 0); err != nil {
		t.Fatalf("Write b failed: %v", err)
	}
	view, err = r.Read("b", "v2")
	if err != nil {
		t.Fatalf("Read b failed: %v", err)
	}
	if view.Body["mode"] != "custom" {
		t.Fatalf("mode = %v, want custom", view.Body["mode"])
	}
}

func TestConcurrentDistinctObjectWrites(t *testing.T) {
	r := newRouter()
	mustVersion(t, r, "v1", true)
	mustVersion(t, r, "v2", true)
	mustConversion(t, r, "v1", "v2", map[string]string{"replicas": "replicaCount"}, nil)
	if err := r.SetStorageVersion("v2"); err != nil {
		t.Fatalf("SetStorageVersion failed: %v", err)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			id := fmt.Sprintf("obj-%d", n)
			gen, err := r.Write(id, "v1", map[string]any{"replicas": n}, 0)
			if err != nil {
				errs <- fmt.Errorf("Write(%s): %w", id, err)
				return
			}
			if gen != 1 {
				errs <- fmt.Errorf("Write(%s) generation = %d, want 1", id, gen)
				return
			}
			view, err := r.Read(id, "v2")
			if err != nil {
				errs <- fmt.Errorf("Read(%s): %w", id, err)
				return
			}
			if got, ok := view.Body["replicaCount"].(int); !ok || got != n {
				errs <- fmt.Errorf("Read(%s) replicaCount = %v, want %d", id, view.Body["replicaCount"], n)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent object round trip failed: %v", err)
	}
}
