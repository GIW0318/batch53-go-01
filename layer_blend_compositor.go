package task

import (
	"bytes"
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidLayer      = errors.New("invalid layer spec")
	ErrDuplicateLayer    = errors.New("duplicate layer name")
	ErrLayerNotFound     = errors.New("layer not found")
	ErrLayerLimit        = errors.New("layer limit reached")
	ErrInvalidOpacity    = errors.New("invalid opacity")
	ErrInvalidBlend      = errors.New("invalid blend mode")
	ErrInvalidGroup      = errors.New("invalid group request")
	ErrNotSibling        = errors.New("group members are not siblings")
	ErrGroupDepth        = errors.New("group depth limit reached")
	ErrNotGroup          = errors.New("node is not a group")
	ErrInvalidMask       = errors.New("invalid mask")
	ErrDuplicateMask     = errors.New("duplicate mask name")
	ErrMaskNotFound      = errors.New("mask not found")
	ErrMaskMismatch      = errors.New("mask does not cover the group bounds")
	ErrInvalidRegion     = errors.New("invalid composite region")
	ErrInvalidBackdrop   = errors.New("invalid backdrop image")
	ErrInvalidCacheLimit = errors.New("invalid cache limit")
	ErrBadSnapshot       = errors.New("malformed snapshot payload")
)

// BlendMode selects how a source layer combines with its backdrop.
type BlendMode int

const (
	BlendNormal BlendMode = iota
	BlendMultiply
	BlendScreen
)

// Defaults applied when the compositor configuration leaves a field unset.
const (
	DefaultMaxLayers     = 64
	DefaultMaxGroupDepth = 4
	DefaultMaxCache      = 16
	DefaultMaxPixels     = 262144
	HardMaxLayers        = 4096
	HardMaxGroupDepth    = 16
	HardMaxCache         = 256
	HardMaxPixels        = 4194304
)

// Node kinds reported by Query.
const (
	KindLayer = "layer"
	KindGroup = "group"
)

// LayerID identifies one layer or group node.
type LayerID string

// GroupID is the identifier of a group node.
type GroupID = LayerID

// MaskID identifies one clip mask.
type MaskID string

// Rect is an integer rectangle in canvas coordinates.
type Rect struct {
	X, Y, W, H int
}

// Color is one straight alpha pixel with channels in the range zero to one.
type Color struct {
	R, G, B, A float64
}

// Image is a row major pixel buffer.
type Image struct {
	Width, Height int
	Pixels        []Color
}

// LayerSpec is the caller supplied description of one solid rectangle layer.
type LayerSpec struct {
	Name    string
	Rect    Rect
	Color   Color
	Opacity float64
	Blend   BlendMode
}

// MaskSpec is a clip mask aligned with a group bounding box.
type MaskSpec struct {
	Name  string
	Rect  Rect
	Alpha []float64
}

// BlendConfig carries the hard limits of the compositor.
type BlendConfig struct {
	MaxLayers     int
	MaxGroupDepth int
	MaxCache      int
	MaxPixels     int
}

// LayerState reports the stored description of one node.
type LayerState struct {
	ID       string
	Name     string
	Kind     string
	Parent   string
	Children []string
	Blend    BlendMode
	Opacity  float64
	Bounds   Rect
	Mask     string
}

// CacheStats reports the composite result cache.
type CacheStats struct {
	Hits      int
	Misses    int
	Entries   int
	Limit     int
	Evictions int
}

type node struct {
	id       LayerID
	name     string
	kind     string
	parent   *node
	children []*node
	rect     Rect
	color    Color
	opacity  float64
	blend    BlendMode
	mask     MaskID
}

type cacheKey struct {
	region  Rect
	version uint64
}

type cacheItem struct {
	key   cacheKey
	image Image
	elem  *list.Element
}

// BlendCompositor owns the layer tree, the masks and the composite cache.
type BlendCompositor struct {
	mu sync.Mutex

	cfg        BlendConfig
	cacheLimit int

	root      *node
	nodes     map[LayerID]*node
	nodeNames map[string]struct{}
	masks     map[MaskID]MaskSpec
	maskNames map[string]struct{}
	nextNode  int
	nextMask  int

	treeVersion uint64
	backdrop    *Image

	cache map[cacheKey]*cacheItem
	lru   *list.List

	hits      int
	misses    int
	evictions int
}

// NewBlendCompositor builds an empty compositor with the given limits.
func NewBlendCompositor(cfg BlendConfig) *BlendCompositor {
	cfg = normalizeConfig(cfg)
	root := &node{kind: "root"}
	return &BlendCompositor{
		cfg:        cfg,
		cacheLimit: cfg.MaxCache,
		root:       root,
		nodes:      make(map[LayerID]*node),
		nodeNames:  make(map[string]struct{}),
		masks:      make(map[MaskID]MaskSpec),
		maskNames:  make(map[string]struct{}),
		nextNode:   1,
		nextMask:   1,
		cache:      make(map[cacheKey]*cacheItem),
		lru:        list.New(),
	}
}

func normalizeConfig(cfg BlendConfig) BlendConfig {
	if cfg.MaxLayers <= 0 {
		cfg.MaxLayers = DefaultMaxLayers
	}
	if cfg.MaxLayers > HardMaxLayers {
		cfg.MaxLayers = HardMaxLayers
	}
	if cfg.MaxGroupDepth <= 0 {
		cfg.MaxGroupDepth = DefaultMaxGroupDepth
	}
	if cfg.MaxGroupDepth > HardMaxGroupDepth {
		cfg.MaxGroupDepth = HardMaxGroupDepth
	}
	if cfg.MaxCache <= 0 {
		cfg.MaxCache = DefaultMaxCache
	}
	if cfg.MaxCache > HardMaxCache {
		cfg.MaxCache = HardMaxCache
	}
	if cfg.MaxPixels <= 0 {
		cfg.MaxPixels = DefaultMaxPixels
	}
	if cfg.MaxPixels > HardMaxPixels {
		cfg.MaxPixels = HardMaxPixels
	}
	return cfg
}

// AddMask registers one clip mask and returns its identifier.
func (c *BlendCompositor) AddMask(mask MaskSpec) (MaskID, error) {
	if !validMask(mask) {
		return "", ErrInvalidMask
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if _, exists := c.maskNames[mask.Name]; exists {
		return "", ErrDuplicateMask
	}
	var id MaskID
	for {
		id = MaskID(fmt.Sprintf("mask-%d", c.nextMask))
		c.nextMask++
		if _, exists := c.masks[id]; !exists {
			break
		}
	}
	c.masks[id] = cloneMask(mask)
	c.maskNames[mask.Name] = struct{}{}
	c.changed()
	return id, nil
}

// AddLayer adds one rectangle layer at the root of the tree.
func (c *BlendCompositor) AddLayer(spec LayerSpec) (LayerID, error) {
	if !validLayerSpec(spec) {
		return "", ErrInvalidLayer
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if _, exists := c.nodeNames[spec.Name]; exists {
		return "", ErrDuplicateLayer
	}
	if len(c.nodes) >= c.cfg.MaxLayers {
		return "", ErrLayerLimit
	}

	n := &node{
		name:    spec.Name,
		kind:    KindLayer,
		parent:  c.root,
		rect:    spec.Rect,
		color:   spec.Color,
		opacity: spec.Opacity,
		blend:   spec.Blend,
	}
	n.id = c.allocateNodeID("layer", n.name)
	c.root.children = append(c.root.children, n)
	c.nodes[n.id] = n
	c.nodeNames[n.name] = struct{}{}
	c.changed()
	return n.id, nil
}

// SetBlend replaces the blend mode of one layer or group.
func (c *BlendCompositor) SetBlend(layer LayerID, mode BlendMode) error {
	if !validBlend(mode) {
		return ErrInvalidBlend
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	n, ok := c.nodes[layer]
	if !ok {
		return ErrLayerNotFound
	}
	n.blend = mode
	c.changed()
	return nil
}

// SetOpacity replaces the opacity of one layer or group.
func (c *BlendCompositor) SetOpacity(layer LayerID, opacity float64) error {
	if !validOpacity(opacity) {
		return ErrInvalidOpacity
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	n, ok := c.nodes[layer]
	if !ok {
		return ErrLayerNotFound
	}
	n.opacity = opacity
	c.changed()
	return nil
}

// MakeGroup groups sibling nodes under a fresh group node.
func (c *BlendCompositor) MakeGroup(layers []LayerID, mode BlendMode) (GroupID, error) {
	if !validBlend(mode) {
		return "", ErrInvalidBlend
	}
	if len(layers) == 0 {
		return "", ErrInvalidGroup
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	members := make([]*node, 0, len(layers))
	seen := make(map[LayerID]struct{}, len(layers))
	for _, id := range layers {
		n, ok := c.nodes[id]
		if !ok {
			return "", ErrLayerNotFound
		}
		if _, duplicate := seen[id]; duplicate {
			return "", ErrInvalidGroup
		}
		seen[id] = struct{}{}
		members = append(members, n)
	}

	parent := members[0].parent
	if parent == nil {
		return "", ErrInvalidGroup
	}
	for _, member := range members[1:] {
		if member.parent != parent {
			return "", ErrNotSibling
		}
	}
	if len(c.nodes)+1 > c.cfg.MaxLayers {
		return "", ErrLayerLimit
	}

	depth := ancestorGroupDepth(parent) + 1
	for _, member := range members {
		if d := groupDepth(member); d+1 > depth {
			depth = d + 1
		}
	}
	if depth > c.cfg.MaxGroupDepth {
		return "", ErrGroupDepth
	}

	insertAt := -1
	for i, child := range parent.children {
		if _, selected := seen[child.id]; selected {
			insertAt = i
			break
		}
	}
	if insertAt < 0 {
		return "", ErrInvalidGroup
	}

	g := &node{
		kind:     KindGroup,
		parent:   parent,
		children: append([]*node(nil), members...),
		opacity:  1,
		blend:    mode,
	}
	g.id = c.allocateNodeID("group", "")
	g.name = string(g.id)

	remaining := make([]*node, 0, len(parent.children)-len(members)+1)
	for i, child := range parent.children {
		if i == insertAt {
			remaining = append(remaining, g)
		}
		if _, selected := seen[child.id]; !selected {
			remaining = append(remaining, child)
		}
	}
	if insertAt == len(parent.children) {
		remaining = append(remaining, g)
	}
	for _, member := range members {
		member.parent = g
	}
	parent.children = remaining
	c.nodes[g.id] = g
	c.nodeNames[g.name] = struct{}{}
	c.changed()
	return g.id, nil
}

// SetClip attaches a mask to a group.
func (c *BlendCompositor) SetClip(group GroupID, mask MaskID) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	n, ok := c.nodes[group]
	if !ok {
		return ErrLayerNotFound
	}
	if n.kind != KindGroup {
		return ErrNotGroup
	}
	m, ok := c.masks[mask]
	if !ok {
		return ErrMaskNotFound
	}
	if m.Rect != groupBounds(n) {
		return ErrMaskMismatch
	}
	n.mask = mask
	c.changed()
	return nil
}

// Composite renders one region of the layer tree over the backdrop.
func (c *BlendCompositor) Composite(region Rect) (Image, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	pixels, ok := rectPixelCount(region)
	if !ok || !validRect(region) || pixels > c.cfg.MaxPixels || pixels > HardMaxPixels {
		return Image{}, ErrInvalidRegion
	}

	if c.cacheLimit > 0 {
		key := cacheKey{region: region, version: c.treeVersion}
		if item, found := c.cache[key]; found {
			c.hits++
			c.lru.MoveToFront(item.elem)
			return cloneImage(item.image), nil
		}
	}

	c.misses++
	img := c.render(region)
	if c.cacheLimit > 0 {
		c.storeCache(cacheKey{region: region, version: c.treeVersion}, img)
	}
	return cloneImage(img), nil
}

// SetBackdrop replaces the image read behind the layer tree.
func (c *BlendCompositor) SetBackdrop(image Image) error {
	if !validImage(image) {
		return ErrInvalidBackdrop
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	img := cloneImage(image)
	c.backdrop = &img
	c.changed()
	return nil
}

// SetCacheLimit changes how many composite results may stay cached.
func (c *BlendCompositor) SetCacheLimit(n int) error {
	if n < 0 || n > HardMaxCache {
		return ErrInvalidCacheLimit
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	c.cacheLimit = n
	if n == 0 {
		c.clearCache()
		return nil
	}
	for len(c.cache) > n {
		c.evictOldest()
	}
	return nil
}

// CacheStats reports the current cache counters.
func (c *BlendCompositor) CacheStats() CacheStats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return CacheStats{
		Hits:      c.hits,
		Misses:    c.misses,
		Entries:   len(c.cache),
		Limit:     c.cacheLimit,
		Evictions: c.evictions,
	}
}

// Invalidate drops the cached composite results of the whole tree.
func (c *BlendCompositor) Invalidate(layer LayerID) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.nodes[layer]; !ok {
		return ErrLayerNotFound
	}
	c.clearCache()
	return nil
}

// Query returns the stored description of one node.
func (c *BlendCompositor) Query(layer LayerID) (LayerState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	n, ok := c.nodes[layer]
	if !ok {
		return LayerState{}, ErrLayerNotFound
	}
	state := LayerState{
		ID:      string(n.id),
		Name:    n.name,
		Kind:    n.kind,
		Blend:   n.blend,
		Opacity: n.opacity,
		Mask:    string(n.mask),
	}
	if n.parent != nil && n.parent != c.root {
		state.Parent = string(n.parent.id)
	}
	if n.kind == KindLayer {
		state.Bounds = n.rect
	} else {
		state.Bounds = groupBounds(n)
		state.Children = make([]string, len(n.children))
		for i, child := range n.children {
			state.Children[i] = string(child.id)
		}
	}
	return state, nil
}

// Snapshot serialises the tree, masks, backdrop and cache keys.
func (c *BlendCompositor) Snapshot() ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	state := c.snapshotState()
	raw, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(raw)
	envelope := snapshotEnvelope{
		Version:  snapshotFormatVersion,
		Checksum: hex.EncodeToString(sum[:]),
		State:    raw,
	}
	return json.Marshal(envelope)
}

// Restore replaces the compositor state from a snapshot payload.
func (c *BlendCompositor) Restore(data []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	restored, err := decodeSnapshot(data)
	if err != nil {
		return ErrBadSnapshot
	}

	c.cfg = restored.cfg
	c.cacheLimit = restored.cacheLimit
	c.root = restored.root
	c.nodes = restored.nodes
	c.nodeNames = restored.nodeNames
	c.masks = restored.masks
	c.maskNames = restored.maskNames
	c.nextNode = restored.nextNode
	c.nextMask = restored.nextMask
	c.treeVersion = restored.treeVersion
	c.backdrop = restored.backdrop
	c.cache = restored.cache
	c.lru = restored.lru
	c.hits = restored.hits
	c.misses = restored.misses
	c.evictions = restored.evictions
	return nil
}

func (c *BlendCompositor) allocateNodeID(prefix, wantedName string) LayerID {
	for {
		seq := c.nextNode
		c.nextNode++
		id := LayerID(fmt.Sprintf("%s-%d", prefix, seq))
		if _, exists := c.nodes[id]; exists {
			continue
		}
		name := wantedName
		if name == "" {
			name = string(id)
		}
		if _, exists := c.nodeNames[name]; exists {
			continue
		}
		return id
	}
}

func (c *BlendCompositor) changed() {
	c.treeVersion++
	c.clearCache()
}

func (c *BlendCompositor) clearCache() {
	c.cache = make(map[cacheKey]*cacheItem)
	c.lru.Init()
}

func (c *BlendCompositor) storeCache(key cacheKey, image Image) {
	item := &cacheItem{key: key, image: cloneImage(image)}
	item.elem = c.lru.PushFront(key)
	c.cache[key] = item
	for len(c.cache) > c.cacheLimit {
		c.evictOldest()
	}
}

func (c *BlendCompositor) evictOldest() {
	back := c.lru.Back()
	if back == nil {
		return
	}
	key := back.Value.(cacheKey)
	delete(c.cache, key)
	c.lru.Remove(back)
	c.evictions++
}

func (c *BlendCompositor) render(region Rect) Image {
	img := Image{Width: region.W, Height: region.H, Pixels: make([]Color, region.W*region.H)}
	if c.backdrop != nil {
		for y := 0; y < region.H; y++ {
			ay := region.Y + y
			if ay < 0 || ay >= c.backdrop.Height {
				continue
			}
			for x := 0; x < region.W; x++ {
				ax := region.X + x
				if ax < 0 || ax >= c.backdrop.Width {
					continue
				}
				img.Pixels[y*region.W+x] = c.backdrop.Pixels[ay*c.backdrop.Width+ax]
			}
		}
	}
	c.renderNodes(c.root.children, &img, region)
	return img
}

func (c *BlendCompositor) renderNodes(nodes []*node, target *Image, targetRect Rect) {
	for _, n := range nodes {
		if n.opacity <= 0 {
			continue
		}
		switch n.kind {
		case KindLayer:
			if n.color.A <= 0 {
				continue
			}
			area := intersectRect(n.rect, targetRect)
			if area.W <= 0 || area.H <= 0 {
				continue
			}
			src := n.color
			src.A = clamp01(src.A * n.opacity)
			for y := 0; y < area.H; y++ {
				ay := area.Y + y
				for x := 0; x < area.W; x++ {
					ax := area.X + x
					dstIndex := (ay-targetRect.Y)*target.Width + (ax - targetRect.X)
					target.Pixels[dstIndex] = blendPixel(target.Pixels[dstIndex], src, n.blend)
				}
			}
		case KindGroup:
			bounds := groupBounds(n)
			area := intersectRect(bounds, targetRect)
			if area.W <= 0 || area.H <= 0 {
				continue
			}
			groupImage := Image{Width: area.W, Height: area.H, Pixels: make([]Color, area.W*area.H)}
			c.renderNodes(n.children, &groupImage, area)
			c.applyGroupStyle(n, &groupImage, area)
			for y := 0; y < area.H; y++ {
				ay := area.Y + y
				for x := 0; x < area.W; x++ {
					ax := area.X + x
					dstIndex := (ay-targetRect.Y)*target.Width + (ax - targetRect.X)
					target.Pixels[dstIndex] = blendPixel(target.Pixels[dstIndex], groupImage.Pixels[y*area.W+x], n.blend)
				}
			}
		}
	}
}

func (c *BlendCompositor) applyGroupStyle(n *node, image *Image, area Rect) {
	for y := 0; y < area.H; y++ {
		ay := area.Y + y
		for x := 0; x < area.W; x++ {
			ax := area.X + x
			index := y*area.W + x
			alpha := image.Pixels[index].A * n.opacity
			if n.mask != "" {
				mask, ok := c.masks[n.mask]
				if !ok || ax < mask.Rect.X || ay < mask.Rect.Y ||
					ax >= mask.Rect.X+mask.Rect.W || ay >= mask.Rect.Y+mask.Rect.H {
					alpha = 0
				} else {
					alpha *= mask.Alpha[(ay-mask.Rect.Y)*mask.Rect.W+(ax-mask.Rect.X)]
				}
			}
			image.Pixels[index].A = clamp01(alpha)
		}
	}
}

func blendPixel(dst, src Color, mode BlendMode) Color {
	sa := clamp01(src.A)
	if sa <= 0 {
		return dst
	}
	da := clamp01(dst.A)
	if da <= 0 {
		return Color{R: clamp01(src.R), G: clamp01(src.G), B: clamp01(src.B), A: sa}
	}

	blendChannel := func(cb, cs float64) float64 {
		switch mode {
		case BlendMultiply:
			return cb * cs
		case BlendScreen:
			return cb + cs - cb*cs
		default:
			return cs
		}
	}

	outA := sa + da*(1-sa)
	if outA <= 0 {
		return Color{}
	}
	mix := func(cb, cs float64) float64 {
		blended := blendChannel(cb, cs)
		cr := (1-da)*cs + da*blended
		return clamp01((cr*sa + cb*da*(1-sa)) / outA)
	}
	return Color{
		R: mix(dst.R, src.R),
		G: mix(dst.G, src.G),
		B: mix(dst.B, src.B),
		A: clamp01(outA),
	}
}

func groupDepth(n *node) int {
	if n == nil || n.kind != KindGroup {
		return 0
	}
	depth := 1
	for _, child := range n.children {
		if d := groupDepth(child) + 1; d > depth {
			depth = d
		}
	}
	return depth
}

func ancestorGroupDepth(n *node) int {
	depth := 0
	for current := n; current != nil && current.kind == KindGroup; current = current.parent {
		depth++
	}
	return depth
}

func groupBounds(n *node) Rect {
	var bounds Rect
	if n == nil {
		return bounds
	}
	for _, child := range n.children {
		bounds = unionRect(bounds, visibleBounds(child))
	}
	return bounds
}

func visibleBounds(n *node) Rect {
	if n == nil || n.opacity <= 0 {
		return Rect{}
	}
	if n.kind == KindLayer {
		if n.color.A <= 0 {
			return Rect{}
		}
		return n.rect
	}
	return groupBounds(n)
}

func unionRect(a, b Rect) Rect {
	if a.W <= 0 || a.H <= 0 {
		return b
	}
	if b.W <= 0 || b.H <= 0 {
		return a
	}
	x := a.X
	if b.X < x {
		x = b.X
	}
	y := a.Y
	if b.Y < y {
		y = b.Y
	}
	right := a.X + a.W
	if b.X+b.W > right {
		right = b.X + b.W
	}
	bottom := a.Y + a.H
	if b.Y+b.H > bottom {
		bottom = b.Y + b.H
	}
	return Rect{X: x, Y: y, W: right - x, H: bottom - y}
}

func intersectRect(a, b Rect) Rect {
	x := a.X
	if b.X > x {
		x = b.X
	}
	y := a.Y
	if b.Y > y {
		y = b.Y
	}
	right := a.X + a.W
	if b.X+b.W < right {
		right = b.X + b.W
	}
	bottom := a.Y + a.H
	if b.Y+b.H < bottom {
		bottom = b.Y + b.H
	}
	if right <= x || bottom <= y {
		return Rect{}
	}
	return Rect{X: x, Y: y, W: right - x, H: bottom - y}
}

func validLayerSpec(spec LayerSpec) bool {
	return strings.TrimSpace(spec.Name) != "" && validRect(spec.Rect) && validColor(spec.Color) && validOpacity(spec.Opacity) && validBlend(spec.Blend)
}

func validMask(mask MaskSpec) bool {
	if strings.TrimSpace(mask.Name) == "" || !validRect(mask.Rect) {
		return false
	}
	pixels, ok := rectPixelCount(mask.Rect)
	if !ok || len(mask.Alpha) != pixels {
		return false
	}
	for _, alpha := range mask.Alpha {
		if !validOpacity(alpha) {
			return false
		}
	}
	return true
}

func validRect(r Rect) bool {
	if r.X < 0 || r.Y < 0 || r.W <= 0 || r.H <= 0 {
		return false
	}
	if r.X > maxInt()-r.W || r.Y > maxInt()-r.H {
		return false
	}
	return true
}

func rectPixelCount(r Rect) (int, bool) {
	if r.W <= 0 || r.H <= 0 {
		return 0, false
	}
	if int64(r.W) > int64(maxInt())/int64(r.H) {
		return 0, false
	}
	return r.W * r.H, true
}

func validOpacity(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 && v <= 1
}

func validBlend(mode BlendMode) bool {
	return mode == BlendNormal || mode == BlendMultiply || mode == BlendScreen
}

func validColor(c Color) bool {
	return validOpacity(c.R) && validOpacity(c.G) && validOpacity(c.B) && validOpacity(c.A)
}

func validImage(image Image) bool {
	if image.Width <= 0 || image.Height <= 0 {
		return false
	}
	pixels, ok := rectPixelCount(Rect{W: image.Width, H: image.Height})
	if !ok || len(image.Pixels) != pixels {
		return false
	}
	for _, pixel := range image.Pixels {
		if !validColor(pixel) {
			return false
		}
	}
	return true
}

func maxInt() int {
	return int(^uint(0) >> 1)
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func cloneMask(mask MaskSpec) MaskSpec {
	out := mask
	out.Alpha = append([]float64(nil), mask.Alpha...)
	return out
}

func cloneImage(image Image) Image {
	out := image
	out.Pixels = append([]Color(nil), image.Pixels...)
	return out
}

const snapshotFormatVersion = 1

type snapshotEnvelope struct {
	Version  int             `json:"version"`
	Checksum string          `json:"checksum"`
	State    json.RawMessage `json:"state"`
}

type snapshotState struct {
	Config       BlendConfig     `json:"config"`
	CacheLimit   int             `json:"cacheLimit"`
	NextNode     int             `json:"nextNode"`
	NextMask     int             `json:"nextMask"`
	TreeVersion  uint64          `json:"treeVersion"`
	Root         []LayerID       `json:"root"`
	Nodes        []snapshotNode  `json:"nodes"`
	Masks        []snapshotMask  `json:"masks"`
	Backdrop     *snapshotImage  `json:"backdrop,omitempty"`
	Hits         int             `json:"hits"`
	Misses       int             `json:"misses"`
	Evictions    int             `json:"evictions"`
	CacheEntries []snapshotCache `json:"cacheEntries"`
}

type snapshotNode struct {
	ID       LayerID   `json:"id"`
	Name     string    `json:"name"`
	Kind     string    `json:"kind"`
	Parent   LayerID   `json:"parent,omitempty"`
	Children []LayerID `json:"children,omitempty"`
	Rect     Rect      `json:"rect"`
	Color    Color     `json:"color"`
	Opacity  float64   `json:"opacity"`
	Blend    BlendMode `json:"blend"`
	Mask     MaskID    `json:"mask,omitempty"`
}

type snapshotMask struct {
	ID    MaskID    `json:"id"`
	Name  string    `json:"name"`
	Rect  Rect      `json:"rect"`
	Alpha []float64 `json:"alpha"`
}

type snapshotImage struct {
	Width  int     `json:"width"`
	Height int     `json:"height"`
	Pixels []Color `json:"pixels"`
}

type snapshotCache struct {
	Region  Rect          `json:"region"`
	Version uint64        `json:"version"`
	Image   snapshotImage `json:"image"`
}

type restoredCompositor struct {
	cfg         BlendConfig
	cacheLimit  int
	root        *node
	nodes       map[LayerID]*node
	nodeNames   map[string]struct{}
	masks       map[MaskID]MaskSpec
	maskNames   map[string]struct{}
	nextNode    int
	nextMask    int
	treeVersion uint64
	backdrop    *Image
	cache       map[cacheKey]*cacheItem
	lru         *list.List
	hits        int
	misses      int
	evictions   int
}

func (c *BlendCompositor) snapshotState() snapshotState {
	state := snapshotState{
		Config:      c.cfg,
		CacheLimit:  c.cacheLimit,
		NextNode:    c.nextNode,
		NextMask:    c.nextMask,
		TreeVersion: c.treeVersion,
		Root:        make([]LayerID, len(c.root.children)),
		Hits:        c.hits,
		Misses:      c.misses,
		Evictions:   c.evictions,
	}
	for i, child := range c.root.children {
		state.Root[i] = child.id
	}

	var walk func(*node)
	walk = func(n *node) {
		sn := snapshotNode{
			ID:      n.id,
			Name:    n.name,
			Kind:    n.kind,
			Rect:    n.rect,
			Color:   n.color,
			Opacity: n.opacity,
			Blend:   n.blend,
			Mask:    n.mask,
		}
		if n.parent != nil && n.parent != c.root {
			sn.Parent = n.parent.id
		}
		if n.kind == KindGroup {
			sn.Children = make([]LayerID, len(n.children))
			for i, child := range n.children {
				sn.Children[i] = child.id
			}
		}
		state.Nodes = append(state.Nodes, sn)
		if n.kind == KindGroup {
			for _, child := range n.children {
				walk(child)
			}
		}
	}
	for _, child := range c.root.children {
		walk(child)
	}

	maskIDs := make([]MaskID, 0, len(c.masks))
	for id := range c.masks {
		maskIDs = append(maskIDs, id)
	}
	sort.Slice(maskIDs, func(i, j int) bool { return string(maskIDs[i]) < string(maskIDs[j]) })
	for _, id := range maskIDs {
		mask := c.masks[id]
		state.Masks = append(state.Masks, snapshotMask{
			ID:    id,
			Name:  mask.Name,
			Rect:  mask.Rect,
			Alpha: append([]float64(nil), mask.Alpha...),
		})
	}

	if c.backdrop != nil {
		state.Backdrop = &snapshotImage{
			Width:  c.backdrop.Width,
			Height: c.backdrop.Height,
			Pixels: append([]Color(nil), c.backdrop.Pixels...),
		}
	}
	for elem := c.lru.Front(); elem != nil; elem = elem.Next() {
		key := elem.Value.(cacheKey)
		item := c.cache[key]
		if item == nil {
			continue
		}
		state.CacheEntries = append(state.CacheEntries, snapshotCache{
			Region:  key.region,
			Version: key.version,
			Image: snapshotImage{
				Width:  item.image.Width,
				Height: item.image.Height,
				Pixels: append([]Color(nil), item.image.Pixels...),
			},
		})
	}
	return state
}

func decodeSnapshot(data []byte) (*restoredCompositor, error) {
	if len(data) == 0 {
		return nil, ErrBadSnapshot
	}
	var envelope snapshotEnvelope
	if err := json.Unmarshal(data, &envelope); err != nil {
		return nil, ErrBadSnapshot
	}
	if envelope.Version != snapshotFormatVersion || len(envelope.State) == 0 || envelope.Checksum == "" {
		return nil, ErrBadSnapshot
	}
	sum := sha256.Sum256(envelope.State)
	want, err := hex.DecodeString(envelope.Checksum)
	if err != nil || !bytes.Equal(sum[:], want) {
		return nil, ErrBadSnapshot
	}

	var state snapshotState
	decoder := json.NewDecoder(bytes.NewReader(envelope.State))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&state); err != nil {
		return nil, ErrBadSnapshot
	}
	return buildRestored(state)
}

func buildRestored(state snapshotState) (*restoredCompositor, error) {
	cfg := state.Config
	if cfg.MaxLayers <= 0 || cfg.MaxLayers > HardMaxLayers ||
		cfg.MaxGroupDepth <= 0 || cfg.MaxGroupDepth > HardMaxGroupDepth ||
		cfg.MaxCache < 0 || cfg.MaxCache > HardMaxCache ||
		cfg.MaxPixels <= 0 || cfg.MaxPixels > HardMaxPixels {
		return nil, ErrBadSnapshot
	}
	if state.CacheLimit < 0 || state.CacheLimit > HardMaxCache || state.NextNode <= 0 || state.NextMask <= 0 {
		return nil, ErrBadSnapshot
	}

	masks := make(map[MaskID]MaskSpec, len(state.Masks))
	maskNames := make(map[string]struct{}, len(state.Masks))
	for _, sm := range state.Masks {
		mask := MaskSpec{Name: sm.Name, Rect: sm.Rect, Alpha: append([]float64(nil), sm.Alpha...)}
		if sm.ID == "" || !validMask(mask) {
			return nil, ErrBadSnapshot
		}
		if _, exists := masks[sm.ID]; exists {
			return nil, ErrBadSnapshot
		}
		if _, exists := maskNames[mask.Name]; exists {
			return nil, ErrBadSnapshot
		}
		masks[sm.ID] = mask
		maskNames[mask.Name] = struct{}{}
	}

	nodes := make(map[LayerID]*node, len(state.Nodes))
	nodeNames := make(map[string]struct{}, len(state.Nodes))
	snapByID := make(map[LayerID]snapshotNode, len(state.Nodes))
	for _, sn := range state.Nodes {
		if sn.ID == "" || strings.TrimSpace(sn.Name) == "" || !validOpacity(sn.Opacity) || !validBlend(sn.Blend) {
			return nil, ErrBadSnapshot
		}
		if _, exists := nodes[sn.ID]; exists {
			return nil, ErrBadSnapshot
		}
		if _, exists := nodeNames[sn.Name]; exists {
			return nil, ErrBadSnapshot
		}
		n := &node{
			id:      sn.ID,
			name:    sn.Name,
			kind:    sn.Kind,
			rect:    sn.Rect,
			color:   sn.Color,
			opacity: sn.Opacity,
			blend:   sn.Blend,
			mask:    sn.Mask,
		}
		switch sn.Kind {
		case KindLayer:
			if !validRect(sn.Rect) || !validColor(sn.Color) || len(sn.Children) != 0 || sn.Mask != "" {
				return nil, ErrBadSnapshot
			}
		case KindGroup:
			if len(sn.Children) == 0 {
				return nil, ErrBadSnapshot
			}
			if sn.Mask != "" {
				if _, exists := masks[sn.Mask]; !exists {
					return nil, ErrBadSnapshot
				}
			}
		default:
			return nil, ErrBadSnapshot
		}
		nodes[sn.ID] = n
		nodeNames[sn.Name] = struct{}{}
		snapByID[sn.ID] = sn
	}
	if len(nodes) > cfg.MaxLayers {
		return nil, ErrBadSnapshot
	}

	root := &node{kind: "root"}
	referenced := make(map[LayerID]struct{}, len(nodes))
	rootSeen := make(map[LayerID]struct{}, len(state.Root))
	for _, id := range state.Root {
		if _, exists := rootSeen[id]; exists {
			return nil, ErrBadSnapshot
		}
		n, exists := nodes[id]
		if !exists || snapByID[id].Parent != "" {
			return nil, ErrBadSnapshot
		}
		rootSeen[id] = struct{}{}
		referenced[id] = struct{}{}
		n.parent = root
		root.children = append(root.children, n)
	}

	for _, sn := range state.Nodes {
		n := nodes[sn.ID]
		for _, childID := range sn.Children {
			child, exists := nodes[childID]
			if !exists {
				return nil, ErrBadSnapshot
			}
			childSnap := snapByID[childID]
			if childSnap.Parent != sn.ID {
				return nil, ErrBadSnapshot
			}
			if _, duplicate := referenced[childID]; duplicate {
				return nil, ErrBadSnapshot
			}
			referenced[childID] = struct{}{}
			child.parent = n
			n.children = append(n.children, child)
		}
		if sn.Parent != "" {
			parent, exists := nodes[sn.Parent]
			if !exists || parent.id == n.id {
				return nil, ErrBadSnapshot
			}
		}
	}
	if len(referenced) != len(nodes) {
		return nil, ErrBadSnapshot
	}

	visited := make(map[LayerID]struct{}, len(nodes))
	var visit func(*node) bool
	visit = func(n *node) bool {
		if _, seen := visited[n.id]; seen {
			return false
		}
		visited[n.id] = struct{}{}
		for _, child := range n.children {
			if !visit(child) {
				return false
			}
		}
		return true
	}
	for _, child := range root.children {
		if !visit(child) {
			return nil, ErrBadSnapshot
		}
	}
	if len(visited) != len(nodes) {
		return nil, ErrBadSnapshot
	}
	for _, child := range root.children {
		if maxGroupPath(child, 0) > cfg.MaxGroupDepth {
			return nil, ErrBadSnapshot
		}
	}

	var backdrop *Image
	if state.Backdrop != nil {
		img := Image{Width: state.Backdrop.Width, Height: state.Backdrop.Height, Pixels: append([]Color(nil), state.Backdrop.Pixels...)}
		if !validImage(img) {
			return nil, ErrBadSnapshot
		}
		backdrop = &img
	}

	if state.Hits < 0 || state.Misses < 0 || state.Evictions < 0 || len(state.CacheEntries) > state.CacheLimit {
		return nil, ErrBadSnapshot
	}
	cache := make(map[cacheKey]*cacheItem, len(state.CacheEntries))
	lru := list.New()
	for _, entry := range state.CacheEntries {
		pixels, ok := rectPixelCount(entry.Region)
		if !ok || !validRect(entry.Region) || pixels > cfg.MaxPixels || pixels > HardMaxPixels {
			return nil, ErrBadSnapshot
		}
		img := Image{Width: entry.Image.Width, Height: entry.Image.Height, Pixels: append([]Color(nil), entry.Image.Pixels...)}
		if !validImage(img) || img.Width != entry.Region.W || img.Height != entry.Region.H || entry.Version != state.TreeVersion {
			return nil, ErrBadSnapshot
		}
		key := cacheKey{region: entry.Region, version: entry.Version}
		if _, exists := cache[key]; exists {
			return nil, ErrBadSnapshot
		}
		item := &cacheItem{key: key, image: img}
		item.elem = lru.PushBack(key)
		cache[key] = item
	}

	return &restoredCompositor{
		cfg:         cfg,
		cacheLimit:  state.CacheLimit,
		root:        root,
		nodes:       nodes,
		nodeNames:   nodeNames,
		masks:       masks,
		maskNames:   maskNames,
		nextNode:    state.NextNode,
		nextMask:    state.NextMask,
		treeVersion: state.TreeVersion,
		backdrop:    backdrop,
		cache:       cache,
		lru:         lru,
		hits:        state.Hits,
		misses:      state.Misses,
		evictions:   state.Evictions,
	}, nil
}

func maxGroupPath(n *node, groups int) int {
	if n.kind == KindGroup {
		groups++
	}
	max := groups
	for _, child := range n.children {
		if d := maxGroupPath(child, groups); d > max {
			max = d
		}
	}
	return max
}
