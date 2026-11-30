package task

import (
	"errors"
	"math"
	"reflect"
	"sync"
	"testing"

	impl "gsb/batch53-go-game-render2-04"
)

func newComp(cfg impl.BlendConfig) *impl.BlendCompositor {
	if cfg.MaxLayers <= 0 {
		cfg.MaxLayers = impl.DefaultMaxLayers
	}
	if cfg.MaxGroupDepth <= 0 {
		cfg.MaxGroupDepth = impl.DefaultMaxGroupDepth
	}
	if cfg.MaxCache <= 0 {
		cfg.MaxCache = impl.DefaultMaxCache
	}
	if cfg.MaxPixels <= 0 {
		cfg.MaxPixels = impl.DefaultMaxPixels
	}
	return impl.NewBlendCompositor(cfg)
}

func solidImage(w, h int, c impl.Color) impl.Image {
	pixels := make([]impl.Color, w*h)
	for i := range pixels {
		pixels[i] = c
	}
	return impl.Image{Width: w, Height: h, Pixels: pixels}
}

func rect(x, y, w, h int) impl.Rect {
	return impl.Rect{X: x, Y: y, W: w, H: h}
}

func layerSpec(name string, r impl.Rect, c impl.Color, opacity float64, mode impl.BlendMode) impl.LayerSpec {
	return impl.LayerSpec{Name: name, Rect: r, Color: c, Opacity: opacity, Blend: mode}
}

func mustLayer(t *testing.T, c *impl.BlendCompositor, spec impl.LayerSpec) impl.LayerID {
	t.Helper()
	id, err := c.AddLayer(spec)
	if err != nil {
		t.Fatalf("AddLayer(%q) failed: %v", spec.Name, err)
	}
	if id == "" {
		t.Fatalf("AddLayer(%q) returned an empty identifier", spec.Name)
	}
	return id
}

func mustGroup(t *testing.T, c *impl.BlendCompositor, members []impl.LayerID, mode impl.BlendMode) impl.GroupID {
	t.Helper()
	id, err := c.MakeGroup(members, mode)
	if err != nil {
		t.Fatalf("MakeGroup failed: %v", err)
	}
	if id == "" {
		t.Fatalf("MakeGroup returned an empty identifier")
	}
	return id
}

func at(t *testing.T, img impl.Image, x, y int) impl.Color {
	t.Helper()
	if x < 0 || y < 0 || x >= img.Width || y >= img.Height {
		t.Fatalf("pixel (%d,%d) outside %dx%d image", x, y, img.Width, img.Height)
	}
	return img.Pixels[y*img.Width+x]
}

func wantColor(t *testing.T, got, want impl.Color, label string) {
	t.Helper()
	if math.Abs(got.R-want.R) > 1e-9 || math.Abs(got.G-want.G) > 1e-9 ||
		math.Abs(got.B-want.B) > 1e-9 || math.Abs(got.A-want.A) > 1e-9 {
		t.Fatalf("%s = %+v, want %+v", label, got, want)
	}
}

func TestAddLayerAndQuery(t *testing.T) {
	c := newComp(impl.BlendConfig{})
	spec := layerSpec("background", rect(0, 0, 4, 4), impl.Color{R: 0.2, G: 0.4, B: 0.6, A: 1}, 1, impl.BlendNormal)
	id := mustLayer(t, c, spec)

	state, err := c.Query(id)
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if state.ID != string(id) || state.Name != "background" || state.Kind != impl.KindLayer {
		t.Fatalf("layer state = %+v", state)
	}
	if state.Parent != "" || len(state.Children) != 0 || state.Bounds != spec.Rect {
		t.Fatalf("layer tree fields = %+v", state)
	}
	if state.Opacity != 1 || state.Blend != impl.BlendNormal || state.Mask != "" {
		t.Fatalf("layer style fields = %+v", state)
	}

	invalid := []impl.LayerSpec{
		layerSpec("  ", rect(0, 0, 1, 1), impl.Color{A: 1}, 1, impl.BlendNormal),
		layerSpec("zero-w", rect(0, 0, 0, 1), impl.Color{A: 1}, 1, impl.BlendNormal),
		layerSpec("zero-h", rect(0, 0, 1, 0), impl.Color{A: 1}, 1, impl.BlendNormal),
		layerSpec("negative", rect(-1, 0, 1, 1), impl.Color{A: 1}, 1, impl.BlendNormal),
		layerSpec("opaque", rect(0, 0, 1, 1), impl.Color{A: 1}, 1.2, impl.BlendNormal),
		layerSpec("negative-opacity", rect(0, 0, 1, 1), impl.Color{A: 1}, -0.1, impl.BlendNormal),
		layerSpec("blend", rect(0, 0, 1, 1), impl.Color{A: 1}, 1, impl.BlendMode(9)),
		layerSpec("channel", rect(0, 0, 1, 1), impl.Color{R: 1.5, A: 1}, 1, impl.BlendNormal),
		layerSpec("nan", rect(0, 0, 1, 1), impl.Color{R: math.NaN(), A: 1}, 1, impl.BlendNormal),
	}
	for i, spec := range invalid {
		if _, err := c.AddLayer(spec); !errors.Is(err, impl.ErrInvalidLayer) {
			t.Fatalf("invalid layer %d error = %v, want ErrInvalidLayer", i, err)
		}
	}
	if _, err := c.Query("layer-missing"); !errors.Is(err, impl.ErrLayerNotFound) {
		t.Fatalf("missing layer error = %v, want ErrLayerNotFound", err)
	}
}

func TestAddLayerDuplicateAndLimit(t *testing.T) {
	c := newComp(impl.BlendConfig{})
	mustLayer(t, c, layerSpec("same", rect(0, 0, 1, 1), impl.Color{A: 1}, 1, impl.BlendNormal))
	if _, err := c.AddLayer(layerSpec("same", rect(1, 0, 1, 1), impl.Color{A: 1}, 1, impl.BlendNormal)); !errors.Is(err, impl.ErrDuplicateLayer) {
		t.Fatalf("duplicate layer error = %v, want ErrDuplicateLayer", err)
	}

	limited := newComp(impl.BlendConfig{MaxLayers: 2})
	mustLayer(t, limited, layerSpec("a", rect(0, 0, 1, 1), impl.Color{A: 1}, 1, impl.BlendNormal))
	mustLayer(t, limited, layerSpec("b", rect(0, 0, 1, 1), impl.Color{A: 1}, 1, impl.BlendNormal))
	if _, err := limited.AddLayer(layerSpec("c", rect(0, 0, 1, 1), impl.Color{A: 1}, 1, impl.BlendNormal)); !errors.Is(err, impl.ErrLayerLimit) {
		t.Fatalf("layer limit error = %v, want ErrLayerLimit", err)
	}
}

func TestSetOpacityValidationAndZeroLayer(t *testing.T) {
	c := newComp(impl.BlendConfig{})
	backdrop := solidImage(2, 2, impl.Color{B: 1, A: 1})
	if err := c.SetBackdrop(backdrop); err != nil {
		t.Fatalf("SetBackdrop failed: %v", err)
	}
	id := mustLayer(t, c, layerSpec("red", rect(0, 0, 2, 2), impl.Color{R: 1, A: 1}, 0, impl.BlendNormal))

	img, err := c.Composite(rect(0, 0, 2, 2))
	if err != nil {
		t.Fatalf("Composite failed: %v", err)
	}
	for y := 0; y < 2; y++ {
		for x := 0; x < 2; x++ {
			wantColor(t, at(t, img, x, y), impl.Color{B: 1, A: 1}, "opacity zero pixel")
		}
	}

	if err := c.SetOpacity(id, 0.5); err != nil {
		t.Fatalf("SetOpacity failed: %v", err)
	}
	img, err = c.Composite(rect(0, 0, 2, 2))
	if err != nil {
		t.Fatalf("Composite failed: %v", err)
	}
	wantColor(t, at(t, img, 0, 0), impl.Color{R: 0.5, B: 0.5, A: 1}, "half opacity pixel")

	for i, opacity := range []float64{-0.1, 1.1, math.NaN()} {
		if err := c.SetOpacity(id, opacity); !errors.Is(err, impl.ErrInvalidOpacity) {
			t.Fatalf("opacity case %d error = %v, want ErrInvalidOpacity", i, err)
		}
	}
	if err := c.SetOpacity("layer-missing", 0.5); !errors.Is(err, impl.ErrLayerNotFound) {
		t.Fatalf("missing opacity error = %v, want ErrLayerNotFound", err)
	}
	img, err = c.Composite(rect(0, 0, 2, 2))
	if err != nil {
		t.Fatalf("Composite failed: %v", err)
	}
	wantColor(t, at(t, img, 0, 0), impl.Color{R: 0.5, B: 0.5, A: 1}, "pixel after rejected changes")
}

func TestNormalCompositeOnTransparent(t *testing.T) {
	c := newComp(impl.BlendConfig{})
	mustLayer(t, c, layerSpec("red", rect(0, 0, 2, 2), impl.Color{R: 1, A: 1}, 1, impl.BlendNormal))

	img, err := c.Composite(rect(0, 0, 4, 4))
	if err != nil {
		t.Fatalf("Composite failed: %v", err)
	}
	if img.Width != 4 || img.Height != 4 || len(img.Pixels) != 16 {
		t.Fatalf("image shape = %dx%d pixels=%d", img.Width, img.Height, len(img.Pixels))
	}
	wantColor(t, at(t, img, 0, 0), impl.Color{R: 1, A: 1}, "covered pixel")
	wantColor(t, at(t, img, 1, 1), impl.Color{R: 1, A: 1}, "covered pixel")
	wantColor(t, at(t, img, 2, 0), impl.Color{}, "uncovered pixel")
	wantColor(t, at(t, img, 3, 3), impl.Color{}, "uncovered pixel")
}

func TestNormalCompositeAlphaMix(t *testing.T) {
	backdrop := solidImage(2, 2, impl.Color{R: 0.2, G: 0.2, B: 0.2, A: 1})

	c := newComp(impl.BlendConfig{})
	if err := c.SetBackdrop(backdrop); err != nil {
		t.Fatalf("SetBackdrop failed: %v", err)
	}
	mustLayer(t, c, layerSpec("red", rect(0, 0, 2, 2), impl.Color{R: 1, A: 1}, 0.5, impl.BlendNormal))
	img, err := c.Composite(rect(0, 0, 2, 2))
	if err != nil {
		t.Fatalf("Composite failed: %v", err)
	}
	wantColor(t, at(t, img, 0, 0), impl.Color{R: 0.6, G: 0.1, B: 0.1, A: 1}, "opacity mix")

	alpha := newComp(impl.BlendConfig{})
	if err := alpha.SetBackdrop(backdrop); err != nil {
		t.Fatalf("SetBackdrop failed: %v", err)
	}
	mustLayer(t, alpha, layerSpec("half-alpha", rect(0, 0, 2, 2), impl.Color{R: 1, A: 0.5}, 1, impl.BlendNormal))
	img, err = alpha.Composite(rect(0, 0, 2, 2))
	if err != nil {
		t.Fatalf("Composite failed: %v", err)
	}
	wantColor(t, at(t, img, 1, 1), impl.Color{R: 0.6, G: 0.1, B: 0.1, A: 1}, "alpha mix")
}

func TestMultiplyAndScreenModes(t *testing.T) {
	c := newComp(impl.BlendConfig{})
	if err := c.SetBackdrop(solidImage(2, 2, impl.Color{R: 0.2, G: 0.5, B: 0.8, A: 1})); err != nil {
		t.Fatalf("SetBackdrop failed: %v", err)
	}
	id := mustLayer(t, c, layerSpec("source", rect(0, 0, 2, 2), impl.Color{R: 0.5, G: 0.4, B: 0.2, A: 1}, 1, impl.BlendNormal))

	if err := c.SetBlend(id, impl.BlendMultiply); err != nil {
		t.Fatalf("SetBlend multiply failed: %v", err)
	}
	img, err := c.Composite(rect(0, 0, 2, 2))
	if err != nil {
		t.Fatalf("Composite failed: %v", err)
	}
	wantColor(t, at(t, img, 0, 0), impl.Color{R: 0.1, G: 0.2, B: 0.16, A: 1}, "multiply pixel")

	if err := c.SetBlend(id, impl.BlendScreen); err != nil {
		t.Fatalf("SetBlend screen failed: %v", err)
	}
	img, err = c.Composite(rect(0, 0, 2, 2))
	if err != nil {
		t.Fatalf("Composite failed: %v", err)
	}
	wantColor(t, at(t, img, 0, 0), impl.Color{R: 0.6, G: 0.7, B: 0.84, A: 1}, "screen pixel")

	if err := c.SetBlend(id, impl.BlendMode(9)); !errors.Is(err, impl.ErrInvalidBlend) {
		t.Fatalf("invalid blend error = %v, want ErrInvalidBlend", err)
	}
	if err := c.SetBlend("layer-missing", impl.BlendNormal); !errors.Is(err, impl.ErrLayerNotFound) {
		t.Fatalf("missing blend error = %v, want ErrLayerNotFound", err)
	}
}

func TestMakeGroupReparentsAndOrders(t *testing.T) {
	c := newComp(impl.BlendConfig{})
	a := mustLayer(t, c, layerSpec("a", rect(0, 0, 2, 2), impl.Color{R: 1, A: 1}, 1, impl.BlendNormal))
	b := mustLayer(t, c, layerSpec("b", rect(3, 1, 2, 2), impl.Color{G: 1, A: 1}, 1, impl.BlendNormal))
	d := mustLayer(t, c, layerSpec("c", rect(10, 0, 1, 1), impl.Color{B: 1, A: 1}, 1, impl.BlendNormal))

	group := mustGroup(t, c, []impl.LayerID{a, b}, impl.BlendMultiply)
	state, err := c.Query(group)
	if err != nil {
		t.Fatalf("Query(group) failed: %v", err)
	}
	if state.Kind != impl.KindGroup || state.Parent != "" {
		t.Fatalf("group state = %+v", state)
	}
	if len(state.Children) != 2 || state.Children[0] != string(a) || state.Children[1] != string(b) {
		t.Fatalf("group children = %v, want [%s %s]", state.Children, a, b)
	}
	if state.Bounds != rect(0, 0, 5, 3) {
		t.Fatalf("group bounds = %+v, want {0 0 5 3}", state.Bounds)
	}
	if state.Blend != impl.BlendMultiply {
		t.Fatalf("group blend = %v, want multiply", state.Blend)
	}

	first, err := c.Query(a)
	if err != nil {
		t.Fatalf("Query(a) failed: %v", err)
	}
	if first.Parent != string(group) || first.Kind != impl.KindLayer || first.Bounds != rect(0, 0, 2, 2) {
		t.Fatalf("member a state = %+v", first)
	}
	other, err := c.Query(d)
	if err != nil {
		t.Fatalf("Query(c) failed: %v", err)
	}
	if other.Parent != "" {
		t.Fatalf("unrelated layer parent = %q, want root", other.Parent)
	}

	if err := c.SetBlend(group, impl.BlendScreen); err != nil {
		t.Fatalf("SetBlend(group) failed: %v", err)
	}
	if err := c.SetOpacity(group, 0.5); err != nil {
		t.Fatalf("SetOpacity(group) failed: %v", err)
	}
	state, err = c.Query(group)
	if err != nil {
		t.Fatalf("Query(group) failed: %v", err)
	}
	if state.Blend != impl.BlendScreen || state.Opacity != 0.5 {
		t.Fatalf("group style = %+v", state)
	}
}

func TestMakeGroupRejectsInvalidMembersAndDepth(t *testing.T) {
	c := newComp(impl.BlendConfig{MaxGroupDepth: 2})
	a := mustLayer(t, c, layerSpec("a", rect(0, 0, 1, 1), impl.Color{A: 1}, 1, impl.BlendNormal))
	b := mustLayer(t, c, layerSpec("b", rect(0, 0, 1, 1), impl.Color{A: 1}, 1, impl.BlendNormal))
	d := mustLayer(t, c, layerSpec("c", rect(0, 0, 1, 1), impl.Color{A: 1}, 1, impl.BlendNormal))
	e := mustLayer(t, c, layerSpec("d", rect(0, 0, 1, 1), impl.Color{A: 1}, 1, impl.BlendNormal))

	if _, err := c.MakeGroup(nil, impl.BlendNormal); !errors.Is(err, impl.ErrInvalidGroup) {
		t.Fatalf("empty group error = %v, want ErrInvalidGroup", err)
	}
	if _, err := c.MakeGroup([]impl.LayerID{a, "layer-missing"}, impl.BlendNormal); !errors.Is(err, impl.ErrLayerNotFound) {
		t.Fatalf("missing member error = %v, want ErrLayerNotFound", err)
	}
	if _, err := c.MakeGroup([]impl.LayerID{a, a}, impl.BlendNormal); !errors.Is(err, impl.ErrInvalidGroup) {
		t.Fatalf("duplicate member error = %v, want ErrInvalidGroup", err)
	}
	if _, err := c.MakeGroup([]impl.LayerID{a, b}, impl.BlendMode(9)); !errors.Is(err, impl.ErrInvalidBlend) {
		t.Fatalf("bad group mode error = %v, want ErrInvalidBlend", err)
	}

	inner := mustGroup(t, c, []impl.LayerID{a, b}, impl.BlendNormal)
	if _, err := c.MakeGroup([]impl.LayerID{a, d}, impl.BlendNormal); !errors.Is(err, impl.ErrNotSibling) {
		t.Fatalf("mixed parent error = %v, want ErrNotSibling", err)
	}

	outer := mustGroup(t, c, []impl.LayerID{inner, d}, impl.BlendNormal)
	if _, err := c.MakeGroup([]impl.LayerID{outer, e}, impl.BlendNormal); !errors.Is(err, impl.ErrGroupDepth) {
		t.Fatalf("depth error = %v, want ErrGroupDepth", err)
	}
	nested, err := c.Query(inner)
	if err != nil {
		t.Fatalf("Query(inner) failed: %v", err)
	}
	if nested.Parent != string(outer) {
		t.Fatalf("inner parent = %q, want %q", nested.Parent, outer)
	}
}

func TestGroupWithSingleChildMatchesDirectLayer(t *testing.T) {
	c := newComp(impl.BlendConfig{})
	if err := c.SetBackdrop(solidImage(4, 4, impl.Color{B: 1, A: 1})); err != nil {
		t.Fatalf("SetBackdrop failed: %v", err)
	}
	child := mustLayer(t, c, layerSpec("red", rect(0, 0, 4, 4), impl.Color{R: 1, A: 1}, 1, impl.BlendNormal))
	direct, err := c.Composite(rect(0, 0, 4, 4))
	if err != nil {
		t.Fatalf("direct Composite failed: %v", err)
	}

	group := mustGroup(t, c, []impl.LayerID{child}, impl.BlendNormal)
	grouped, err := c.Composite(rect(0, 0, 4, 4))
	if err != nil {
		t.Fatalf("grouped Composite failed: %v", err)
	}
	if !reflect.DeepEqual(direct, grouped) {
		t.Fatalf("single child group differs from direct layer")
	}
	wantColor(t, at(t, grouped, 0, 0), impl.Color{R: 1, A: 1}, "grouped pixel")

	if err := c.SetOpacity(group, 0); err != nil {
		t.Fatalf("SetOpacity(group) failed: %v", err)
	}
	hidden, err := c.Composite(rect(0, 0, 4, 4))
	if err != nil {
		t.Fatalf("hidden Composite failed: %v", err)
	}
	wantColor(t, at(t, hidden, 1, 1), impl.Color{B: 1, A: 1}, "transparent group pixel")
}

func TestClipMaskAppliesToGroup(t *testing.T) {
	c := newComp(impl.BlendConfig{})
	if err := c.SetBackdrop(solidImage(4, 4, impl.Color{B: 1, A: 1})); err != nil {
		t.Fatalf("SetBackdrop failed: %v", err)
	}
	left := mustLayer(t, c, layerSpec("left", rect(0, 0, 2, 4), impl.Color{R: 1, A: 1}, 1, impl.BlendNormal))
	right := mustLayer(t, c, layerSpec("right", rect(2, 0, 2, 4), impl.Color{G: 1, A: 1}, 1, impl.BlendNormal))
	group := mustGroup(t, c, []impl.LayerID{left, right}, impl.BlendNormal)

	alpha := make([]float64, 16)
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			if x < 2 {
				alpha[y*4+x] = 1
			}
		}
	}
	mask, err := c.AddMask(impl.MaskSpec{Name: "half", Rect: rect(0, 0, 4, 4), Alpha: alpha})
	if err != nil {
		t.Fatalf("AddMask failed: %v", err)
	}
	if err := c.SetClip(group, mask); err != nil {
		t.Fatalf("SetClip failed: %v", err)
	}

	img, err := c.Composite(rect(0, 0, 4, 4))
	if err != nil {
		t.Fatalf("Composite failed: %v", err)
	}
	wantColor(t, at(t, img, 0, 0), impl.Color{R: 1, A: 1}, "unmasked pixel")
	wantColor(t, at(t, img, 1, 3), impl.Color{R: 1, A: 1}, "unmasked pixel")
	wantColor(t, at(t, img, 2, 0), impl.Color{B: 1, A: 1}, "masked pixel")
	wantColor(t, at(t, img, 3, 3), impl.Color{B: 1, A: 1}, "masked pixel")

	state, err := c.Query(group)
	if err != nil {
		t.Fatalf("Query(group) failed: %v", err)
	}
	if state.Mask != string(mask) {
		t.Fatalf("group mask = %q, want %q", state.Mask, mask)
	}
}

func TestMaskAndClipValidation(t *testing.T) {
	c := newComp(impl.BlendConfig{})
	a := mustLayer(t, c, layerSpec("a", rect(0, 0, 2, 2), impl.Color{R: 1, A: 1}, 1, impl.BlendNormal))
	b := mustLayer(t, c, layerSpec("b", rect(0, 0, 2, 2), impl.Color{G: 1, A: 1}, 1, impl.BlendNormal))
	group := mustGroup(t, c, []impl.LayerID{a, b}, impl.BlendNormal)

	good := make([]float64, 4)
	for i := range good {
		good[i] = 1
	}
	if _, err := c.AddMask(impl.MaskSpec{Name: "  ", Rect: rect(0, 0, 2, 2), Alpha: good}); !errors.Is(err, impl.ErrInvalidMask) {
		t.Fatalf("blank mask error = %v, want ErrInvalidMask", err)
	}
	if _, err := c.AddMask(impl.MaskSpec{Name: "bad", Rect: rect(0, 0, 2, 2), Alpha: []float64{1, 1, 1}}); !errors.Is(err, impl.ErrInvalidMask) {
		t.Fatalf("short alpha error = %v, want ErrInvalidMask", err)
	}
	if _, err := c.AddMask(impl.MaskSpec{Name: "range", Rect: rect(0, 0, 2, 2), Alpha: []float64{1, 1, 1, 1.5}}); !errors.Is(err, impl.ErrInvalidMask) {
		t.Fatalf("alpha range error = %v, want ErrInvalidMask", err)
	}
	if _, err := c.AddMask(impl.MaskSpec{Name: "zero", Rect: rect(0, 0, 0, 2), Alpha: nil}); !errors.Is(err, impl.ErrInvalidMask) {
		t.Fatalf("zero rect error = %v, want ErrInvalidMask", err)
	}
	mask, err := c.AddMask(impl.MaskSpec{Name: "clip", Rect: rect(0, 0, 2, 2), Alpha: good})
	if err != nil {
		t.Fatalf("AddMask failed: %v", err)
	}
	if _, err := c.AddMask(impl.MaskSpec{Name: "clip", Rect: rect(0, 0, 2, 2), Alpha: good}); !errors.Is(err, impl.ErrDuplicateMask) {
		t.Fatalf("duplicate mask error = %v, want ErrDuplicateMask", err)
	}

	if err := c.SetClip(a, mask); !errors.Is(err, impl.ErrNotGroup) {
		t.Fatalf("clip on layer error = %v, want ErrNotGroup", err)
	}
	if err := c.SetClip("group-missing", mask); !errors.Is(err, impl.ErrLayerNotFound) {
		t.Fatalf("clip missing group error = %v, want ErrLayerNotFound", err)
	}
	if err := c.SetClip(group, "mask-missing"); !errors.Is(err, impl.ErrMaskNotFound) {
		t.Fatalf("clip missing mask error = %v, want ErrMaskNotFound", err)
	}
	wide := make([]float64, 9)
	for i := range wide {
		wide[i] = 1
	}
	mismatch, err := c.AddMask(impl.MaskSpec{Name: "wide", Rect: rect(0, 0, 3, 3), Alpha: wide})
	if err != nil {
		t.Fatalf("AddMask(wide) failed: %v", err)
	}
	if err := c.SetClip(group, mismatch); !errors.Is(err, impl.ErrMaskMismatch) {
		t.Fatalf("mask mismatch error = %v, want ErrMaskMismatch", err)
	}
	if err := c.SetClip(group, mask); err != nil {
		t.Fatalf("valid SetClip failed: %v", err)
	}
}

func TestCompositeRegionValidationAndBackdropSampling(t *testing.T) {
	c := newComp(impl.BlendConfig{MaxPixels: 16})
	backdrop := solidImage(4, 4, impl.Color{B: 1, A: 1})
	backdrop.Pixels[2*4+2] = impl.Color{G: 1, A: 1}
	if err := c.SetBackdrop(backdrop); err != nil {
		t.Fatalf("SetBackdrop failed: %v", err)
	}

	img, err := c.Composite(rect(2, 2, 1, 1))
	if err != nil {
		t.Fatalf("Composite failed: %v", err)
	}
	wantColor(t, at(t, img, 0, 0), impl.Color{G: 1, A: 1}, "offset backdrop pixel")

	extended, err := c.Composite(rect(2, 2, 4, 4))
	if err != nil {
		t.Fatalf("extended Composite failed: %v", err)
	}
	wantColor(t, at(t, extended, 0, 0), impl.Color{G: 1, A: 1}, "backdrop corner")
	wantColor(t, at(t, extended, 3, 3), impl.Color{}, "outside backdrop")

	bare := newComp(impl.BlendConfig{})
	empty, err := bare.Composite(rect(0, 0, 1, 1))
	if err != nil {
		t.Fatalf("bare Composite failed: %v", err)
	}
	wantColor(t, at(t, empty, 0, 0), impl.Color{}, "no backdrop pixel")

	for i, region := range []impl.Rect{rect(0, 0, 0, 1), rect(0, 0, 1, 0), rect(-1, 0, 1, 1), rect(0, -1, 1, 1), rect(0, 0, 5, 4)} {
		if _, err := c.Composite(region); !errors.Is(err, impl.ErrInvalidRegion) {
			t.Fatalf("region case %d error = %v, want ErrInvalidRegion", i, err)
		}
	}
	if err := c.SetBackdrop(impl.Image{Width: 0, Height: 1}); !errors.Is(err, impl.ErrInvalidBackdrop) {
		t.Fatalf("empty backdrop error = %v, want ErrInvalidBackdrop", err)
	}
}

func TestCompositeCacheStatsAndLimit(t *testing.T) {
	c := newComp(impl.BlendConfig{})
	if err := c.SetBackdrop(solidImage(2, 2, impl.Color{B: 1, A: 1})); err != nil {
		t.Fatalf("SetBackdrop failed: %v", err)
	}
	id := mustLayer(t, c, layerSpec("red", rect(0, 0, 2, 2), impl.Color{R: 1, A: 1}, 1, impl.BlendNormal))
	full := rect(0, 0, 2, 2)

	if _, err := c.Composite(full); err != nil {
		t.Fatalf("first Composite failed: %v", err)
	}
	if stats := c.CacheStats(); stats.Hits != 0 || stats.Misses != 1 || stats.Entries != 1 || stats.Limit != impl.DefaultMaxCache {
		t.Fatalf("stats after first composite = %+v", stats)
	}
	if _, err := c.Composite(full); err != nil {
		t.Fatalf("second Composite failed: %v", err)
	}
	if stats := c.CacheStats(); stats.Hits != 1 || stats.Misses != 1 {
		t.Fatalf("stats after cache hit = %+v", stats)
	}

	if err := c.SetOpacity(id, 0.5); err != nil {
		t.Fatalf("SetOpacity failed: %v", err)
	}
	img, err := c.Composite(full)
	if err != nil {
		t.Fatalf("Composite after opacity change failed: %v", err)
	}
	wantColor(t, at(t, img, 0, 0), impl.Color{R: 0.5, B: 0.5, A: 1}, "recomposited pixel")
	if stats := c.CacheStats(); stats.Misses != 2 || stats.Entries != 1 {
		t.Fatalf("stats after opacity change = %+v", stats)
	}

	if err := c.Invalidate(id); err != nil {
		t.Fatalf("Invalidate failed: %v", err)
	}
	if stats := c.CacheStats(); stats.Entries != 0 {
		t.Fatalf("entries after invalidate = %d, want 0", stats.Entries)
	}
	if _, err := c.Composite(full); err != nil {
		t.Fatalf("Composite after invalidate failed: %v", err)
	}
	if stats := c.CacheStats(); stats.Misses != 3 || stats.Entries != 1 {
		t.Fatalf("stats after invalidate rebuild = %+v", stats)
	}

	if err := c.SetCacheLimit(1); err != nil {
		t.Fatalf("SetCacheLimit(1) failed: %v", err)
	}
	if _, err := c.Composite(rect(0, 0, 1, 1)); err != nil {
		t.Fatalf("Composite small A failed: %v", err)
	}
	if _, err := c.Composite(rect(1, 1, 1, 1)); err != nil {
		t.Fatalf("Composite small B failed: %v", err)
	}
	if stats := c.CacheStats(); stats.Evictions != 2 || stats.Entries != 1 {
		t.Fatalf("stats after eviction = %+v, want two evictions and one entry", stats)
	}

	if err := c.SetCacheLimit(0); err != nil {
		t.Fatalf("SetCacheLimit(0) failed: %v", err)
	}
	if stats := c.CacheStats(); stats.Entries != 0 || stats.Limit != 0 {
		t.Fatalf("stats after disabling cache = %+v", stats)
	}
	if _, err := c.Composite(rect(0, 0, 1, 1)); err != nil {
		t.Fatalf("uncached Composite failed: %v", err)
	}
	if _, err := c.Composite(rect(0, 0, 1, 1)); err != nil {
		t.Fatalf("uncached repeat failed: %v", err)
	}
	if stats := c.CacheStats(); stats.Hits != 1 || stats.Misses != 7 || stats.Evictions != 2 || stats.Entries != 0 {
		t.Fatalf("final stats = %+v", stats)
	}
	if err := c.SetCacheLimit(-1); !errors.Is(err, impl.ErrInvalidCacheLimit) {
		t.Fatalf("negative cache limit error = %v, want ErrInvalidCacheLimit", err)
	}
	if err := c.SetCacheLimit(impl.HardMaxCache + 1); !errors.Is(err, impl.ErrInvalidCacheLimit) {
		t.Fatalf("oversized cache limit error = %v, want ErrInvalidCacheLimit", err)
	}
}

func TestSnapshotRestoreAndMalformedPayload(t *testing.T) {
	c := newComp(impl.BlendConfig{})
	if err := c.SetBackdrop(solidImage(4, 4, impl.Color{B: 1, A: 1})); err != nil {
		t.Fatalf("SetBackdrop failed: %v", err)
	}
	a := mustLayer(t, c, layerSpec("a", rect(0, 0, 2, 4), impl.Color{R: 1, A: 1}, 0.5, impl.BlendNormal))
	b := mustLayer(t, c, layerSpec("b", rect(2, 0, 2, 4), impl.Color{G: 1, A: 1}, 1, impl.BlendNormal))
	group := mustGroup(t, c, []impl.LayerID{a, b}, impl.BlendScreen)

	alpha := make([]float64, 16)
	for i := range alpha {
		alpha[i] = 1
		if i%3 == 0 {
			alpha[i] = 0.25
		}
	}
	mask, err := c.AddMask(impl.MaskSpec{Name: "clip", Rect: rect(0, 0, 4, 4), Alpha: alpha})
	if err != nil {
		t.Fatalf("AddMask failed: %v", err)
	}
	if err := c.SetClip(group, mask); err != nil {
		t.Fatalf("SetClip failed: %v", err)
	}

	want, err := c.Composite(rect(0, 0, 4, 4))
	if err != nil {
		t.Fatalf("Composite failed: %v", err)
	}
	payload, err := c.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot failed: %v", err)
	}
	if len(payload) == 0 {
		t.Fatalf("Snapshot returned an empty payload")
	}

	if err := c.SetOpacity(b, 0); err != nil {
		t.Fatalf("SetOpacity failed: %v", err)
	}
	if err := c.SetBlend(group, impl.BlendMultiply); err != nil {
		t.Fatalf("SetBlend failed: %v", err)
	}
	if err := c.SetBackdrop(solidImage(1, 1, impl.Color{R: 1, A: 1})); err != nil {
		t.Fatalf("SetBackdrop failed: %v", err)
	}
	mustLayer(t, c, layerSpec("extra", rect(0, 0, 1, 1), impl.Color{A: 1}, 1, impl.BlendNormal))
	if err := c.SetCacheLimit(0); err != nil {
		t.Fatalf("SetCacheLimit failed: %v", err)
	}

	if err := c.Restore(payload); err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	got, err := c.Composite(rect(0, 0, 4, 4))
	if err != nil {
		t.Fatalf("Composite after restore failed: %v", err)
	}
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("composite after restore differs")
	}
	state, err := c.Query(group)
	if err != nil {
		t.Fatalf("Query(group) failed: %v", err)
	}
	if state.Mask != string(mask) || len(state.Children) != 2 || state.Children[0] != string(a) {
		t.Fatalf("restored group = %+v", state)
	}
	if member, err := c.Query(a); err != nil || member.Opacity != 0.5 {
		t.Fatalf("restored member = %+v err=%v", member, err)
	}
	if stats := c.CacheStats(); stats.Limit != impl.DefaultMaxCache {
		t.Fatalf("restored cache limit = %d, want %d", stats.Limit, impl.DefaultMaxCache)
	}

	for _, bad := range [][]byte{nil, []byte("{"), []byte(`{"version":99}`)} {
		if err := c.Restore(bad); !errors.Is(err, impl.ErrBadSnapshot) {
			t.Fatalf("Restore(%q) error = %v, want ErrBadSnapshot", bad, err)
		}
	}
	again, err := c.Composite(rect(0, 0, 4, 4))
	if err != nil {
		t.Fatalf("Composite after failed restore failed: %v", err)
	}
	if !reflect.DeepEqual(want, again) {
		t.Fatalf("failed restore damaged the composite")
	}
}

func TestConcurrentCompositeAndMutation(t *testing.T) {
	c := newComp(impl.BlendConfig{})
	if err := c.SetBackdrop(solidImage(4, 4, impl.Color{B: 1, A: 1})); err != nil {
		t.Fatalf("SetBackdrop failed: %v", err)
	}
	id := mustLayer(t, c, layerSpec("red", rect(0, 0, 4, 4), impl.Color{R: 1, A: 1}, 1, impl.BlendNormal))
	group := mustGroup(t, c, []impl.LayerID{id}, impl.BlendNormal)

	var wg sync.WaitGroup
	failures := make(chan error, 32)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			if n%2 == 0 {
				if err := c.SetOpacity(id, 0.25); err != nil {
					failures <- err
					return
				}
				if _, err := c.Query(group); err != nil {
					failures <- err
				}
				return
			}
			img, err := c.Composite(rect(0, 0, 4, 4))
			if err != nil {
				failures <- err
				return
			}
			if img.Width != 4 || img.Height != 4 || len(img.Pixels) != 16 {
				failures <- errors.New("concurrent composite returned a malformed image")
			}
			_ = c.CacheStats()
		}(i)
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		t.Fatalf("concurrent operation failed: %v", err)
	}

	if err := c.SetOpacity(id, 1); err != nil {
		t.Fatalf("final SetOpacity failed: %v", err)
	}
	final, err := c.Composite(rect(0, 0, 4, 4))
	if err != nil {
		t.Fatalf("final Composite failed: %v", err)
	}
	wantColor(t, at(t, final, 0, 0), impl.Color{R: 1, A: 1}, "final pixel")
}
