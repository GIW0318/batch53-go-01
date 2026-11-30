package task

import (
	"bytes"
	"compress/flate"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"sync"
)

var (
	ErrInvalidOffer         = errors.New("invalid extension offer")
	ErrUnsupportedExtension = errors.New("permessage-deflate not offered")
	ErrDuplicateParameter   = errors.New("duplicate extension parameter")
	ErrWindowBitsRange      = errors.New("window bits out of range")
	ErrAlreadyNegotiated    = errors.New("compression parameters already fixed")
	ErrNotNegotiated        = errors.New("compression parameters not negotiated")
	ErrEmptyMessage         = errors.New("empty message")
	ErrCompressedTooLarge   = errors.New("compressed message too large")
	ErrCompressionBomb      = errors.New("decompressed message exceeds budget")
	ErrInvalidPayload       = errors.New("invalid compressed payload")
	ErrInvalidLimits        = errors.New("invalid compression limits")
	ErrBadSnapshot          = errors.New("malformed snapshot payload")
)

// Defaults applied when the corresponding limit is left at zero.
const (
	DefaultMaxCompressedBytes   = 1 << 20
	DefaultMaxDecompressedBytes = 4 << 20
	DefaultMaxRatio             = 100.0
	DefaultMaxWindowBits        = 15
	MinWindowBits               = 8

	deflateWindowSize = 1 << DefaultMaxWindowBits
	flateSyncMarker   = "\x00\x00\xff\xff"
	snapshotMagic     = "WSDG\x01"
	snapshotDigestLen = sha256.Size
)

// Limits carries the compression budget of one connection.
type Limits struct {
	MaxCompressedBytes   int
	MaxDecompressedBytes int
	MaxRatio             float64
}

// Response is the negotiated extension answer.
type Response struct {
	Header                  string
	ServerMaxWindowBits     int
	ClientMaxWindowBits     int
	ServerNoContextTakeover bool
	ClientNoContextTakeover bool
}

// Params is the fixed compression configuration of one connection.
type Params struct {
	ServerMaxWindowBits     int
	ClientMaxWindowBits     int
	ServerNoContextTakeover bool
	ClientNoContextTakeover bool
}

// Stats reports the counters of one compression guard.
type Stats struct {
	Negotiated        bool
	Compressions      int
	Decompressions    int
	Fragments         int
	Rejected          int
	CompressedBytes   int
	DecompressedBytes int
}

// WebsocketDeflateGuard keeps the permessage-deflate negotiation and budget.
type WebsocketDeflateGuard struct {
	mu sync.Mutex

	limits     Limits
	negotiated bool
	params     Params
	stats      Stats

	// Deflate context takeover is represented by the previous message's
	// uncompressed bytes. A fresh flate stream is seeded from this history for
	// every complete message, which makes each operation transactional.
	compressHistory   []byte
	decompressHistory []byte
}

// NewWebsocketDeflateGuard builds a guard with the given compression budget.
func NewWebsocketDeflateGuard(limits Limits) *WebsocketDeflateGuard {
	return &WebsocketDeflateGuard{limits: defaultInvalidLimits(limits)}
}

// defaultInvalidLimits mirrors normal limit handling for the error-free
// constructor. Negative fields cannot be represented meaningfully, so they
// fall back to their defaults until the caller supplies valid limits.
func defaultInvalidLimits(limits Limits) Limits {
	if limits.MaxCompressedBytes < 0 {
		limits.MaxCompressedBytes = DefaultMaxCompressedBytes
	}
	if limits.MaxDecompressedBytes < 0 {
		limits.MaxDecompressedBytes = DefaultMaxDecompressedBytes
	}
	if limits.MaxRatio < 0 || math.IsNaN(limits.MaxRatio) {
		limits.MaxRatio = DefaultMaxRatio
	}
	if limits.MaxCompressedBytes == 0 {
		limits.MaxCompressedBytes = DefaultMaxCompressedBytes
	}
	if limits.MaxDecompressedBytes == 0 {
		limits.MaxDecompressedBytes = DefaultMaxDecompressedBytes
	}
	if limits.MaxRatio == 0 {
		limits.MaxRatio = DefaultMaxRatio
	}
	return limits
}

// Negotiate parses one Sec-WebSocket-Extensions offer and fixes the parameters.
func (g *WebsocketDeflateGuard) Negotiate(offer string) (Response, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if g.negotiated {
		g.stats.Rejected++
		return Response{}, ErrAlreadyNegotiated
	}

	trimmed := strings.TrimSpace(offer)
	if trimmed == "" {
		g.stats.Rejected++
		return Response{}, ErrInvalidOffer
	}

	extensions := splitExtensions(trimmed)
	var deflateOffer string
	found := false
	for _, extension := range extensions {
		name, parameters, ok := splitExtension(extension)
		if !ok || !strings.EqualFold(name, "permessage-deflate") {
			continue
		}
		deflateOffer = parameters
		found = true
		break
	}
	if !found {
		g.stats.Rejected++
		return Response{}, ErrUnsupportedExtension
	}

	negotiated, err := parseDeflateParameters(deflateOffer)
	if err != nil {
		g.stats.Rejected++
		return Response{}, err
	}

	header := "permessage-deflate"
	if len(negotiated.headerParameters) != 0 {
		header += "; " + strings.Join(negotiated.headerParameters, "; ")
	}

	response := Response{
		Header:                  header,
		ServerMaxWindowBits:     negotiated.params.ServerMaxWindowBits,
		ClientMaxWindowBits:     negotiated.params.ClientMaxWindowBits,
		ServerNoContextTakeover: negotiated.params.ServerNoContextTakeover,
		ClientNoContextTakeover: negotiated.params.ClientNoContextTakeover,
	}

	// Commit only after the whole offer has been accepted. Any earlier
	// rejection leaves the parameter set and context untouched.
	g.params = negotiated.params
	g.negotiated = true
	g.compressHistory = nil
	g.decompressHistory = nil
	g.stats.Negotiated = true
	return response, nil
}

// Params returns the fixed compression configuration.
func (g *WebsocketDeflateGuard) Params() (Params, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.params, g.negotiated
}

// SetLimits replaces the compression budget of future operations.
func (g *WebsocketDeflateGuard) SetLimits(limits Limits) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if limits.MaxCompressedBytes < 0 || limits.MaxDecompressedBytes < 0 || limits.MaxRatio < 0 || math.IsNaN(limits.MaxRatio) {
		return ErrInvalidLimits
	}
	g.limits = defaultInvalidLimits(limits)
	return nil
}

// Compress compresses one whole message.
func (g *WebsocketDeflateGuard) Compress(message []byte) ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.compressLocked(message, 0)
}

// Decompress decompresses one whole message.
func (g *WebsocketDeflateGuard) Decompress(message []byte) ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.decompressLocked(message, 0)
}

// CompressFragments compresses all fragments as one message.
func (g *WebsocketDeflateGuard) CompressFragments(fragments [][]byte) ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.compressLocked(joinFragments(fragments), len(fragments))
}

// DecompressFragments decompresses all fragments as one message.
func (g *WebsocketDeflateGuard) DecompressFragments(fragments [][]byte) ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.decompressLocked(joinFragments(fragments), len(fragments))
}

func (g *WebsocketDeflateGuard) compressLocked(message []byte, fragments int) ([]byte, error) {
	if !g.negotiated {
		return nil, ErrNotNegotiated
	}
	if len(message) == 0 {
		return nil, ErrEmptyMessage
	}

	var dictionary []byte
	if !g.params.ServerNoContextTakeover {
		dictionary = g.compressHistory
	}
	compressed, err := compressMessage(message, dictionary)
	if err != nil {
		return nil, err
	}
	if len(compressed) > g.limits.MaxCompressedBytes {
		return nil, ErrCompressedTooLarge
	}

	g.stats.Compressions++
	g.stats.CompressedBytes += len(compressed)
	if fragments > 0 {
		g.stats.Fragments += fragments
	}
	if g.params.ServerNoContextTakeover {
		g.compressHistory = nil
	} else {
		g.compressHistory = appendWindow(g.compressHistory, message)
	}
	return compressed, nil
}

func (g *WebsocketDeflateGuard) decompressLocked(message []byte, fragments int) ([]byte, error) {
	if !g.negotiated {
		return nil, ErrNotNegotiated
	}
	if len(message) == 0 {
		return nil, ErrInvalidPayload
	}

	// Keeping decoder history is safe even when the peer promised not to take
	// over context: such streams simply never reference it. Retaining it also
	// lets a guard round-trip its own output when only the server direction
	// requested context reset.
	dictionary := g.decompressHistory

	maxOutput, err := g.decompressionCeiling(len(message))
	if err != nil {
		return nil, err
	}
	plain, err := decompressMessage(message, dictionary, maxOutput)
	if err != nil {
		return nil, err
	}

	g.stats.Decompressions++
	g.stats.DecompressedBytes += len(plain)
	if fragments > 0 {
		g.stats.Fragments += fragments
	}
	g.decompressHistory = appendWindow(g.decompressHistory, plain)
	return plain, nil
}

func (g *WebsocketDeflateGuard) decompressionCeiling(compressedLen int) (int64, error) {
	limit := int64(g.limits.MaxDecompressedBytes)
	ratioLimit := g.limits.MaxRatio * float64(compressedLen)
	if ratioLimit < 0 {
		return 0, ErrInvalidLimits
	}
	if math.IsNaN(ratioLimit) {
		return 0, ErrInvalidLimits
	}
	if ratioLimit < float64(limit) {
		if ratioLimit >= float64(math.MaxInt64) {
			return math.MaxInt64, nil
		}
		limit = int64(math.Floor(ratioLimit))
	}
	if limit < 0 {
		return 0, ErrCompressionBomb
	}
	return limit, nil
}

func compressMessage(message, dictionary []byte) ([]byte, error) {
	var buffer bytes.Buffer
	writer, err := flate.NewWriterDict(&buffer, flate.DefaultCompression, dictionary)
	if err != nil {
		return nil, err
	}
	if _, err := writer.Write(message); err != nil {
		writer.Close()
		return nil, err
	}
	if err := writer.Flush(); err != nil {
		writer.Close()
		return nil, err
	}
	flushed := append([]byte(nil), buffer.Bytes()...)
	_ = writer.Close()

	if len(flushed) >= len(flateSyncMarker) && bytes.Equal(flushed[len(flushed)-len(flateSyncMarker):], []byte(flateSyncMarker)) {
		flushed = flushed[:len(flushed)-len(flateSyncMarker)]
	}
	return flushed, nil
}

func decompressMessage(message, dictionary []byte, maxOutput int64) ([]byte, error) {
	payload := make([]byte, 0, len(message)+len(flateSyncMarker))
	payload = append(payload, message...)
	payload = append(payload, flateSyncMarker...)

	reader := flate.NewReaderDict(bytes.NewReader(payload), dictionary)
	defer reader.Close()

	readLimit := maxOutput
	if readLimit < math.MaxInt64 {
		readLimit++
	}
	if readLimit <= 0 {
		readLimit = 1
	}
	plain, err := io.ReadAll(io.LimitReader(reader, readLimit))
	if int64(len(plain)) > maxOutput {
		return nil, ErrCompressionBomb
	}
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, ErrInvalidPayload
	}
	return plain, nil
}

func appendWindow(history, message []byte) []byte {
	if len(message) >= deflateWindowSize {
		return append([]byte(nil), message[len(message)-deflateWindowSize:]...)
	}
	keep := len(history) + len(message)
	if keep > deflateWindowSize {
		drop := keep - deflateWindowSize
		history = history[drop:]
	}
	out := make([]byte, len(history)+len(message))
	copy(out, history)
	copy(out[len(history):], message)
	return out
}

func joinFragments(fragments [][]byte) []byte {
	length := 0
	for _, fragment := range fragments {
		length += len(fragment)
	}
	out := make([]byte, 0, length)
	for _, fragment := range fragments {
		out = append(out, fragment...)
	}
	return out
}

func splitExtensions(offer string) []string {
	var parts []string
	start := 0
	quoted := false
	escaped := false
	for i := 0; i < len(offer); i++ {
		switch offer[i] {
		case '\\':
			if quoted {
				escaped = !escaped
			}
		case '"':
			if !escaped {
				quoted = !quoted
			}
			escaped = false
		case ',':
			if !quoted {
				parts = append(parts, offer[start:i])
				start = i + 1
			}
			escaped = false
		default:
			escaped = false
		}
	}
	parts = append(parts, offer[start:])
	return parts
}

func splitExtension(extension string) (string, string, bool) {
	extension = strings.TrimSpace(extension)
	if extension == "" {
		return "", "", false
	}
	if index := strings.IndexByte(extension, ';'); index >= 0 {
		name := strings.TrimSpace(extension[:index])
		if name == "" {
			return "", "", false
		}
		return name, extension[index+1:], true
	}
	return extension, "", true
}

type parsedNegotiation struct {
	params           Params
	headerParameters []string
}

func parseDeflateParameters(raw string) (parsedNegotiation, error) {
	result := parsedNegotiation{
		params: Params{
			ServerMaxWindowBits: DefaultMaxWindowBits,
			ClientMaxWindowBits: DefaultMaxWindowBits,
		},
	}

	seen := make(map[string]bool)
	var serverBitsOffered, clientBitsOffered bool

	if strings.TrimSpace(raw) == "" {
		return result, nil
	}

	for _, item := range strings.Split(raw, ";") {
		item = strings.TrimSpace(item)
		if item == "" {
			return parsedNegotiation{}, ErrInvalidOffer
		}
		name, value, hasValue, ok := splitParameter(item)
		if !ok {
			return parsedNegotiation{}, ErrInvalidOffer
		}
		name = strings.ToLower(name)
		if seen[name] {
			return parsedNegotiation{}, ErrDuplicateParameter
		}
		seen[name] = true

		switch name {
		case "server_no_context_takeover":
			if hasValue {
				return parsedNegotiation{}, ErrInvalidOffer
			}
			result.params.ServerNoContextTakeover = true
		case "client_no_context_takeover":
			if hasValue {
				return parsedNegotiation{}, ErrInvalidOffer
			}
			result.params.ClientNoContextTakeover = true
		case "server_max_window_bits":
			if !hasValue || strings.TrimSpace(value) == "" {
				return parsedNegotiation{}, ErrInvalidOffer
			}
			bits, err := parseWindowBits(value)
			if err != nil {
				return parsedNegotiation{}, err
			}
			result.params.ServerMaxWindowBits = bits
			serverBitsOffered = true
		case "client_max_window_bits":
			clientBitsOffered = true
			if hasValue {
				if strings.TrimSpace(value) == "" {
					return parsedNegotiation{}, ErrInvalidOffer
				}
				bits, err := parseWindowBits(value)
				if err != nil {
					return parsedNegotiation{}, err
				}
				result.params.ClientMaxWindowBits = bits
			}
		default:
			return parsedNegotiation{}, ErrInvalidOffer
		}
	}

	// Each side is negotiated independently. The offer supplies the peer's
	// upper bound and the local implementation supplies the other half of the
	// intersection, so a small value for one side never lowers the other side.
	if serverBitsOffered {
		result.headerParameters = append(result.headerParameters, fmt.Sprintf("server_max_window_bits=%d", result.params.ServerMaxWindowBits))
	}
	if clientBitsOffered {
		result.headerParameters = append(result.headerParameters, fmt.Sprintf("client_max_window_bits=%d", result.params.ClientMaxWindowBits))
	}
	if result.params.ServerNoContextTakeover {
		result.headerParameters = append(result.headerParameters, "server_no_context_takeover")
	}
	if result.params.ClientNoContextTakeover {
		result.headerParameters = append(result.headerParameters, "client_no_context_takeover")
	}
	return result, nil
}

func splitParameter(item string) (name, value string, hasValue, ok bool) {
	equal := -1
	quoted := false
	escaped := false
	for i := 0; i < len(item); i++ {
		switch item[i] {
		case '\\':
			if quoted {
				escaped = !escaped
			}
		case '"':
			if !escaped {
				quoted = !quoted
			}
			escaped = false
		case '=':
			if !quoted && equal < 0 {
				equal = i
			}
			escaped = false
		default:
			escaped = false
		}
	}
	if quoted {
		return "", "", false, false
	}
	if equal < 0 {
		return strings.TrimSpace(item), "", false, true
	}
	name = strings.TrimSpace(item[:equal])
	value = strings.TrimSpace(item[equal+1:])
	if name == "" || value == "" {
		return "", "", false, false
	}
	value, ok = unquoteParameter(value)
	if !ok {
		return "", "", false, false
	}
	return name, value, true, true
}

func unquoteParameter(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if len(value) == 0 {
		return "", false
	}
	if value[0] != '"' {
		if strings.ContainsAny(value, " \t\r\n\"") {
			return "", false
		}
		return value, true
	}
	if len(value) < 2 || value[len(value)-1] != '"' {
		return "", false
	}
	unquoted, err := strconv.Unquote(value)
	if err != nil {
		return "", false
	}
	return unquoted, true
}

func parseWindowBits(value string) (int, error) {
	value = strings.TrimSpace(value)
	bits, err := strconv.Atoi(value)
	if err != nil {
		return 0, ErrInvalidOffer
	}
	if bits < MinWindowBits || bits > DefaultMaxWindowBits {
		return 0, ErrWindowBitsRange
	}
	return bits, nil
}

type snapshotState struct {
	Negotiated        bool   `json:"negotiated"`
	Params            Params `json:"params"`
	Limits            Limits `json:"limits"`
	Stats             Stats  `json:"stats"`
	CompressHistory   []byte `json:"compress_history,omitempty"`
	DecompressHistory []byte `json:"decompress_history,omitempty"`
}

// Stats reports the counters of the guard.
func (g *WebsocketDeflateGuard) Stats() Stats {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.stats
}

// Snapshot serialises the parameters, limits, context and counters.
func (g *WebsocketDeflateGuard) Snapshot() ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	state := snapshotState{
		Negotiated:        g.negotiated,
		Params:            g.params,
		Limits:            g.limits,
		Stats:             g.stats,
		CompressHistory:   append([]byte(nil), g.compressHistory...),
		DecompressHistory: append([]byte(nil), g.decompressHistory...),
	}
	body, err := json.Marshal(state)
	if err != nil {
		return nil, err
	}
	payload := make([]byte, 0, len(snapshotMagic)+len(body)+snapshotDigestLen)
	payload = append(payload, snapshotMagic...)
	payload = append(payload, body...)
	digest := sha256.Sum256(payload)
	payload = append(payload, digest[:]...)
	return payload, nil
}

// Restore replaces the guard state from a snapshot payload.
func (g *WebsocketDeflateGuard) Restore(data []byte) error {
	g.mu.Lock()
	defer g.mu.Unlock()

	if len(data) < len(snapshotMagic)+snapshotDigestLen {
		return ErrBadSnapshot
	}
	bodyStart := len(snapshotMagic)
	bodyEnd := len(data) - snapshotDigestLen
	if subtle.ConstantTimeCompare(data[:bodyStart], []byte(snapshotMagic)) != 1 {
		return ErrBadSnapshot
	}
	expected := sha256.Sum256(data[:bodyEnd])
	if subtle.ConstantTimeCompare(data[bodyEnd:], expected[:]) != 1 {
		return ErrBadSnapshot
	}

	var state snapshotState
	if err := json.Unmarshal(data[bodyStart:bodyEnd], &state); err != nil {
		return ErrBadSnapshot
	}
	if err := validateSnapshotState(&state); err != nil {
		return ErrBadSnapshot
	}

	limits := defaultInvalidLimits(state.Limits)
	g.negotiated = state.Negotiated
	g.params = state.Params
	g.limits = limits
	g.stats = state.Stats
	g.compressHistory = append([]byte(nil), state.CompressHistory...)
	g.decompressHistory = append([]byte(nil), state.DecompressHistory...)
	return nil
}

func validateSnapshotState(state *snapshotState) error {
	if state.Limits.MaxCompressedBytes < 0 || state.Limits.MaxDecompressedBytes < 0 || state.Limits.MaxRatio < 0 || math.IsNaN(state.Limits.MaxRatio) {
		return ErrBadSnapshot
	}
	if len(state.CompressHistory) > deflateWindowSize || len(state.DecompressHistory) > deflateWindowSize {
		return ErrBadSnapshot
	}
	if state.Negotiated {
		if state.Params.ServerMaxWindowBits < MinWindowBits || state.Params.ServerMaxWindowBits > DefaultMaxWindowBits {
			return ErrBadSnapshot
		}
		if state.Params.ClientMaxWindowBits < MinWindowBits || state.Params.ClientMaxWindowBits > DefaultMaxWindowBits {
			return ErrBadSnapshot
		}
	}
	if state.Stats.Compressions < 0 || state.Stats.Decompressions < 0 || state.Stats.Fragments < 0 || state.Stats.Rejected < 0 || state.Stats.CompressedBytes < 0 || state.Stats.DecompressedBytes < 0 {
		return ErrBadSnapshot
	}
	return nil
}
