package task

import "errors"

var (
	errNotImplemented = errors.New("not implemented")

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
	limits Limits
}

// NewWebsocketDeflateGuard builds a guard with the given compression budget.
func NewWebsocketDeflateGuard(limits Limits) *WebsocketDeflateGuard {
	return &WebsocketDeflateGuard{limits: limits}
}

// Negotiate parses one Sec-WebSocket-Extensions offer and fixes the parameters.
func (g *WebsocketDeflateGuard) Negotiate(offer string) (Response, error) {
	return Response{}, errNotImplemented
}

// Params returns the fixed compression configuration.
func (g *WebsocketDeflateGuard) Params() (Params, bool) {
	return Params{}, false
}

// SetLimits replaces the compression budget of future operations.
func (g *WebsocketDeflateGuard) SetLimits(limits Limits) error {
	return errNotImplemented
}

// Compress compresses one whole message.
func (g *WebsocketDeflateGuard) Compress(message []byte) ([]byte, error) {
	return nil, errNotImplemented
}

// Decompress decompresses one whole message.
func (g *WebsocketDeflateGuard) Decompress(message []byte) ([]byte, error) {
	return nil, errNotImplemented
}

// CompressFragments compresses all fragments as one message.
func (g *WebsocketDeflateGuard) CompressFragments(fragments [][]byte) ([]byte, error) {
	return nil, errNotImplemented
}

// DecompressFragments decompresses all fragments as one message.
func (g *WebsocketDeflateGuard) DecompressFragments(fragments [][]byte) ([]byte, error) {
	return nil, errNotImplemented
}

// Stats reports the counters of the guard.
func (g *WebsocketDeflateGuard) Stats() Stats {
	return Stats{}
}

// Snapshot serialises the parameters, limits, context and counters.
func (g *WebsocketDeflateGuard) Snapshot() ([]byte, error) {
	return nil, errNotImplemented
}

// Restore replaces the guard state from a snapshot payload.
func (g *WebsocketDeflateGuard) Restore(data []byte) error {
	return errNotImplemented
}
