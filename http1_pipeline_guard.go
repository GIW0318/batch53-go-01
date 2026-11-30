package task

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
	"sync"
)

var (
	ErrInvalidConnection    = errors.New("invalid connection id")
	ErrConnectionExists     = errors.New("connection already open")
	ErrConnectionNotFound   = errors.New("connection not found")
	ErrInvalidRequest       = errors.New("invalid request")
	ErrSequenceOutOfOrder   = errors.New("request sequence out of order")
	ErrHeaderTooLarge       = errors.New("request header too large")
	ErrPipelineLimit        = errors.New("in-flight request limit reached")
	ErrRequestNotFound      = errors.New("request not found")
	ErrResponseAlreadyReady = errors.New("response already recorded")
	ErrInvalidResponse      = errors.New("invalid response status")
	ErrBodyOverrun          = errors.New("body read exceeds declared length")
	ErrBodyNotDrained       = errors.New("previous request body not fully read")
	ErrConnectionClosed     = errors.New("connection closed")
	ErrConnectionHalfClosed = errors.New("connection half-closed")
	ErrBadSnapshot          = errors.New("malformed snapshot payload")
)

// Default limits applied when the corresponding field is left at zero.
const (
	DefaultMaxInFlight    = 16
	DefaultMaxHeaderBytes = 8192
)

// Connection lifecycle phases.
const (
	ConnIdle       = "idle"
	ConnActive     = "active"
	ConnHalfClosed = "half_closed"
	ConnClosed     = "closed"
)

// Request lifecycle phases.
const (
	ReqQueued    = "queued"
	ReqResponded = "responded"
	ReqWritten   = "written"
	ReqDropped   = "dropped"
)

// Limits carries the hard capacity of one guard.
type Limits struct {
	MaxInFlight    int
	MaxHeaderBytes int
}

// RequestSpec describes one pipelined request.
type RequestSpec struct {
	Seq         int
	Method      string
	Path        string
	HeaderBytes int
	BodyBytes   int
}

// RequestInfo is a read-only view of one request.
type RequestInfo struct {
	Seq         int
	Method      string
	Path        string
	State       string
	HeaderBytes int
	BodyBytes   int
	BodyRead    int
}

// ResponseSpec describes one response waiting for its turn.
type ResponseSpec struct {
	Seq    int
	Status int
	Body   string
}

// WriteOutcome reports one drain of the response queue.
type WriteOutcome struct {
	Written   int
	Seqs      []int
	Remaining int
}

// CloseOutcome reports the requests left when a connection closes.
type CloseOutcome struct {
	Dropped  int
	Written  int
	InFlight int
}

// ConnStats reports the counters of one connection.
type ConnStats struct {
	State    string
	Queued   int
	Ready    int
	Written  int
	InFlight int
}

// PipelineStats reports the counters of the whole guard.
type PipelineStats struct {
	Connections int
	Open        int
	HalfClosed  int
	Closed      int
	Requests    int
	Queued      int
	Ready       int
	Written     int
	InFlight    int
}

type pipelineRequest struct {
	info          RequestInfo
	responseReady bool
	response      ResponseSpec
}

type pipelineConn struct {
	mu       sync.Mutex
	state    string
	requests []*pipelineRequest
	head     int
	nextSeq  int
	dropped  int
}

// PipelineOrderGuard keeps the request order of every HTTP/1.1 connection.
type PipelineOrderGuard struct {
	limits Limits

	mu    sync.RWMutex
	conns map[string]*pipelineConn
}

// NewPipelineOrderGuard builds an empty guard with the given limits.
func NewPipelineOrderGuard(limits Limits) *PipelineOrderGuard {
	return &PipelineOrderGuard{
		limits: normalizeLimits(limits),
		conns:  make(map[string]*pipelineConn),
	}
}

func normalizeLimits(limits Limits) Limits {
	if limits.MaxInFlight <= 0 {
		limits.MaxInFlight = DefaultMaxInFlight
	}
	if limits.MaxHeaderBytes <= 0 {
		limits.MaxHeaderBytes = DefaultMaxHeaderBytes
	}
	return limits
}

func invalidConnection(conn string) bool {
	return strings.TrimSpace(conn) == ""
}

func validConnectionState(state string) bool {
	switch state {
	case ConnIdle, ConnActive, ConnHalfClosed, ConnClosed:
		return true
	default:
		return false
	}
}

func validRequestState(state string) bool {
	switch state {
	case ReqQueued, ReqResponded, ReqWritten, ReqDropped:
		return true
	default:
		return false
	}
}

func validStatus(status int) bool {
	return status >= 100 && status <= 599
}

func (c *pipelineConn) requestLocked(seq int) (*pipelineRequest, bool) {
	if seq <= 0 || seq > len(c.requests) {
		return nil, false
	}
	request := c.requests[seq-1]
	if request.info.Seq != seq {
		return nil, false
	}
	return request, true
}

func (c *pipelineConn) inFlightLocked() int {
	count := 0
	for _, request := range c.requests {
		if request.info.State == ReqQueued || request.info.State == ReqResponded {
			count++
		}
	}
	return count
}

func (c *pipelineConn) bodyDrainedLocked() bool {
	for _, request := range c.requests {
		if request.info.BodyRead < request.info.BodyBytes {
			return false
		}
	}
	return true
}

func (c *pipelineConn) statsLocked() ConnStats {
	stats := ConnStats{State: c.state}
	for _, request := range c.requests {
		switch request.info.State {
		case ReqQueued:
			stats.Queued++
		case ReqResponded:
			stats.Ready++
		case ReqWritten:
			stats.Written++
		}
	}
	stats.InFlight = stats.Queued + stats.Ready
	return stats
}

// Open registers one idle connection.
func (g *PipelineOrderGuard) Open(conn string) error {
	if invalidConnection(conn) {
		return ErrInvalidConnection
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	if _, exists := g.conns[conn]; exists {
		return ErrConnectionExists
	}
	g.conns[conn] = &pipelineConn{state: ConnIdle, nextSeq: 1}
	return nil
}

// RegisterRequest appends one request to the pipeline of a connection.
func (g *PipelineOrderGuard) RegisterRequest(conn string, spec RequestSpec) (RequestInfo, error) {
	if invalidConnection(conn) {
		return RequestInfo{}, ErrInvalidConnection
	}

	g.mu.RLock()
	defer g.mu.RUnlock()
	connection, ok := g.conns[conn]
	if !ok {
		return RequestInfo{}, ErrConnectionNotFound
	}

	connection.mu.Lock()
	defer connection.mu.Unlock()
	switch connection.state {
	case ConnClosed:
		return RequestInfo{}, ErrConnectionClosed
	case ConnHalfClosed:
		return RequestInfo{}, ErrConnectionHalfClosed
	}

	if spec.Seq <= 0 || strings.TrimSpace(spec.Method) == "" || strings.TrimSpace(spec.Path) == "" ||
		spec.HeaderBytes < 0 || spec.BodyBytes < 0 {
		return RequestInfo{}, ErrInvalidRequest
	}
	if spec.Seq != connection.nextSeq {
		return RequestInfo{}, ErrSequenceOutOfOrder
	}
	if spec.HeaderBytes > g.limits.MaxHeaderBytes {
		return RequestInfo{}, ErrHeaderTooLarge
	}
	if !connection.bodyDrainedLocked() {
		return RequestInfo{}, ErrBodyNotDrained
	}
	if connection.inFlightLocked() >= g.limits.MaxInFlight {
		return RequestInfo{}, ErrPipelineLimit
	}

	info := RequestInfo{
		Seq:         spec.Seq,
		Method:      spec.Method,
		Path:        spec.Path,
		State:       ReqQueued,
		HeaderBytes: spec.HeaderBytes,
		BodyBytes:   spec.BodyBytes,
	}
	connection.requests = append(connection.requests, &pipelineRequest{info: info})
	connection.nextSeq++
	connection.state = ConnActive
	return info, nil
}

// ReadBody advances the consumed body length of one request.
func (g *PipelineOrderGuard) ReadBody(conn string, seq int, n int) (int, error) {
	if invalidConnection(conn) {
		return 0, ErrInvalidConnection
	}

	g.mu.RLock()
	defer g.mu.RUnlock()
	connection, ok := g.conns[conn]
	if !ok {
		return 0, ErrConnectionNotFound
	}

	connection.mu.Lock()
	defer connection.mu.Unlock()
	if connection.state == ConnClosed {
		return 0, ErrConnectionClosed
	}
	if n < 0 {
		return 0, ErrInvalidRequest
	}

	request, ok := connection.requestLocked(seq)
	if !ok {
		return 0, ErrRequestNotFound
	}
	if n > request.info.BodyBytes-request.info.BodyRead {
		return request.info.BodyRead, ErrBodyOverrun
	}
	request.info.BodyRead += n
	return request.info.BodyRead, nil
}

// ReadyResponse records one response for a queued request.
func (g *PipelineOrderGuard) ReadyResponse(conn string, spec ResponseSpec) (int, error) {
	if invalidConnection(conn) {
		return 0, ErrInvalidConnection
	}

	g.mu.RLock()
	defer g.mu.RUnlock()
	connection, ok := g.conns[conn]
	if !ok {
		return 0, ErrConnectionNotFound
	}

	connection.mu.Lock()
	defer connection.mu.Unlock()
	if connection.state == ConnClosed {
		return 0, ErrConnectionClosed
	}

	request, ok := connection.requestLocked(spec.Seq)
	if !ok {
		return 0, ErrRequestNotFound
	}
	if request.responseReady || request.info.State != ReqQueued {
		return 0, ErrResponseAlreadyReady
	}
	if !validStatus(spec.Status) {
		return 0, ErrInvalidResponse
	}

	request.responseReady = true
	request.response = spec
	request.info.State = ReqResponded
	return connection.inFlightLocked(), nil
}

// WriteResponse drains the consecutive ready responses from the queue head.
func (g *PipelineOrderGuard) WriteResponse(conn string) (WriteOutcome, error) {
	if invalidConnection(conn) {
		return WriteOutcome{}, ErrInvalidConnection
	}

	g.mu.RLock()
	defer g.mu.RUnlock()
	connection, ok := g.conns[conn]
	if !ok {
		return WriteOutcome{}, ErrConnectionNotFound
	}

	connection.mu.Lock()
	defer connection.mu.Unlock()
	if connection.state == ConnClosed {
		return WriteOutcome{}, ErrConnectionClosed
	}

	outcome := WriteOutcome{}
	for connection.head < len(connection.requests) {
		request := connection.requests[connection.head]
		if request.info.State != ReqResponded || !request.responseReady {
			break
		}
		request.info.State = ReqWritten
		connection.head++
		outcome.Written++
		outcome.Seqs = append(outcome.Seqs, request.info.Seq)
	}
	outcome.Remaining = connection.inFlightLocked()
	if connection.state == ConnActive && outcome.Remaining == 0 {
		connection.state = ConnIdle
	}
	return outcome, nil
}

// HalfClose stops new requests while keeping the queued requests visible.
func (g *PipelineOrderGuard) HalfClose(conn string) error {
	if invalidConnection(conn) {
		return ErrInvalidConnection
	}

	g.mu.RLock()
	defer g.mu.RUnlock()
	connection, ok := g.conns[conn]
	if !ok {
		return ErrConnectionNotFound
	}

	connection.mu.Lock()
	defer connection.mu.Unlock()
	switch connection.state {
	case ConnClosed:
		return ErrConnectionClosed
	case ConnHalfClosed:
		return nil
	default:
		connection.state = ConnHalfClosed
		return nil
	}
}

// Close drops the requests that were not written and reports the counts.
func (g *PipelineOrderGuard) Close(conn string) (CloseOutcome, error) {
	if invalidConnection(conn) {
		return CloseOutcome{}, ErrInvalidConnection
	}

	g.mu.RLock()
	defer g.mu.RUnlock()
	connection, ok := g.conns[conn]
	if !ok {
		return CloseOutcome{}, ErrConnectionNotFound
	}

	connection.mu.Lock()
	defer connection.mu.Unlock()
	if connection.state != ConnClosed {
		for _, request := range connection.requests {
			if request.info.State == ReqQueued || request.info.State == ReqResponded {
				request.info.State = ReqDropped
				connection.dropped++
			}
		}
		connection.state = ConnClosed
	}
	stats := connection.statsLocked()
	return CloseOutcome{
		Dropped:  connection.dropped,
		Written:  stats.Written,
		InFlight: stats.InFlight,
	}, nil
}

// InFlight reports the requests registered but not written.
func (g *PipelineOrderGuard) InFlight(conn string) (int, error) {
	if invalidConnection(conn) {
		return 0, ErrInvalidConnection
	}

	g.mu.RLock()
	defer g.mu.RUnlock()
	connection, ok := g.conns[conn]
	if !ok {
		return 0, ErrConnectionNotFound
	}

	connection.mu.Lock()
	defer connection.mu.Unlock()
	return connection.inFlightLocked(), nil
}

// Request returns one request view by sequence number.
func (g *PipelineOrderGuard) Request(conn string, seq int) (RequestInfo, bool) {
	if invalidConnection(conn) {
		return RequestInfo{}, false
	}

	g.mu.RLock()
	defer g.mu.RUnlock()
	connection, ok := g.conns[conn]
	if !ok {
		return RequestInfo{}, false
	}

	connection.mu.Lock()
	defer connection.mu.Unlock()
	request, ok := connection.requestLocked(seq)
	if !ok {
		return RequestInfo{}, false
	}
	return request.info, true
}

// Connection returns the counters of one connection.
func (g *PipelineOrderGuard) Connection(conn string) (ConnStats, bool) {
	if invalidConnection(conn) {
		return ConnStats{}, false
	}

	g.mu.RLock()
	defer g.mu.RUnlock()
	connection, ok := g.conns[conn]
	if !ok {
		return ConnStats{}, false
	}

	connection.mu.Lock()
	defer connection.mu.Unlock()
	return connection.statsLocked(), true
}

// Stats reports the counters of the whole guard.
func (g *PipelineOrderGuard) Stats() PipelineStats {
	g.mu.RLock()
	defer g.mu.RUnlock()

	stats := PipelineStats{Connections: len(g.conns)}
	for _, connection := range g.conns {
		connection.mu.Lock()
		connStats := connection.statsLocked()
		requests := len(connection.requests)
		connection.mu.Unlock()

		switch connStats.State {
		case ConnIdle, ConnActive:
			stats.Open++
		case ConnHalfClosed:
			stats.HalfClosed++
		case ConnClosed:
			stats.Closed++
		}
		stats.Requests += requests
		stats.Queued += connStats.Queued
		stats.Ready += connStats.Ready
		stats.Written += connStats.Written
		stats.InFlight += connStats.InFlight
	}
	return stats
}

const (
	snapshotMagic   = "POG1"
	snapshotVersion = 1
	snapshotHeader  = 4 + 4 + 8 + sha256.Size
)

type snapshotDocument struct {
	Version     int            `json:"version"`
	Connections []snapshotConn `json:"connections"`
}

type snapshotConn struct {
	ID       string            `json:"id"`
	State    string            `json:"state"`
	Requests []snapshotRequest `json:"requests"`
}

type snapshotRequest struct {
	Seq            int    `json:"seq"`
	Method         string `json:"method"`
	Path           string `json:"path"`
	State          string `json:"state"`
	HeaderBytes    int    `json:"header_bytes"`
	BodyBytes      int    `json:"body_bytes"`
	BodyRead       int    `json:"body_read"`
	ResponseReady  bool   `json:"response_ready"`
	ResponseStatus int    `json:"response_status"`
	ResponseBody   string `json:"response_body"`
}

func (g *PipelineOrderGuard) snapshotDocument() snapshotDocument {
	g.mu.RLock()

	ids := make([]string, 0, len(g.conns))
	for id := range g.conns {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	connections := make([]*pipelineConn, 0, len(ids))
	for _, id := range ids {
		connection := g.conns[id]
		connection.mu.Lock()
		connections = append(connections, connection)
	}

	document := snapshotDocument{Version: snapshotVersion, Connections: make([]snapshotConn, 0, len(ids))}
	for index, id := range ids {
		connection := connections[index]
		connSnapshot := snapshotConn{
			ID:       id,
			State:    connection.state,
			Requests: make([]snapshotRequest, 0, len(connection.requests)),
		}
		for _, request := range connection.requests {
			connSnapshot.Requests = append(connSnapshot.Requests, snapshotRequest{
				Seq:            request.info.Seq,
				Method:         request.info.Method,
				Path:           request.info.Path,
				State:          request.info.State,
				HeaderBytes:    request.info.HeaderBytes,
				BodyBytes:      request.info.BodyBytes,
				BodyRead:       request.info.BodyRead,
				ResponseReady:  request.responseReady,
				ResponseStatus: request.response.Status,
				ResponseBody:   request.response.Body,
			})
		}
		document.Connections = append(document.Connections, connSnapshot)
	}

	for index := len(connections) - 1; index >= 0; index-- {
		connections[index].mu.Unlock()
	}
	g.mu.RUnlock()
	return document
}

// Snapshot serialises the connections and their request queues.
func (g *PipelineOrderGuard) Snapshot() ([]byte, error) {
	document := g.snapshotDocument()
	payload, err := json.Marshal(document)
	if err != nil {
		return nil, err
	}

	data := make([]byte, snapshotHeader+len(payload))
	copy(data[:4], snapshotMagic)
	binary.BigEndian.PutUint32(data[4:8], snapshotVersion)
	binary.BigEndian.PutUint64(data[8:16], uint64(len(payload)))
	checksum := sha256.Sum256(payload)
	copy(data[16:snapshotHeader], checksum[:])
	copy(data[snapshotHeader:], payload)
	return data, nil
}

func parseSnapshot(data []byte) (snapshotDocument, bool) {
	var document snapshotDocument
	if len(data) < snapshotHeader || string(data[:4]) != snapshotMagic ||
		binary.BigEndian.Uint32(data[4:8]) != snapshotVersion {
		return document, false
	}
	payloadLength := binary.BigEndian.Uint64(data[8:16])
	if payloadLength != uint64(len(data)-snapshotHeader) {
		return document, false
	}
	payload := data[snapshotHeader:]
	checksum := sha256.Sum256(payload)
	if subtle.ConstantTimeCompare(data[16:snapshotHeader], checksum[:]) != 1 {
		return document, false
	}

	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&document); err != nil {
		return snapshotDocument{}, false
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return snapshotDocument{}, false
	}
	if document.Version != snapshotVersion {
		return snapshotDocument{}, false
	}
	return document, true
}

func (g *PipelineOrderGuard) restoreDocument(document snapshotDocument) (map[string]*pipelineConn, bool) {
	conns := make(map[string]*pipelineConn, len(document.Connections))
	for _, connSnapshot := range document.Connections {
		if invalidConnection(connSnapshot.ID) || !validConnectionState(connSnapshot.State) {
			return nil, false
		}
		if _, exists := conns[connSnapshot.ID]; exists {
			return nil, false
		}

		connection := &pipelineConn{
			state:    connSnapshot.State,
			requests: make([]*pipelineRequest, 0, len(connSnapshot.Requests)),
			nextSeq:  1,
		}
		seenNonWritten := false
		dropped := false
		inFlight := 0
		for index, requestSnapshot := range connSnapshot.Requests {
			if requestSnapshot.Seq != index+1 || !validRequestState(requestSnapshot.State) ||
				strings.TrimSpace(requestSnapshot.Method) == "" || strings.TrimSpace(requestSnapshot.Path) == "" ||
				requestSnapshot.HeaderBytes < 0 || requestSnapshot.HeaderBytes > g.limits.MaxHeaderBytes ||
				requestSnapshot.BodyBytes < 0 || requestSnapshot.BodyRead < 0 ||
				requestSnapshot.BodyRead > requestSnapshot.BodyBytes {
				return nil, false
			}
			if index < len(connSnapshot.Requests)-1 && requestSnapshot.BodyRead != requestSnapshot.BodyBytes {
				return nil, false
			}
			if requestSnapshot.State != ReqWritten {
				seenNonWritten = true
			} else if seenNonWritten {
				return nil, false
			}

			switch requestSnapshot.State {
			case ReqQueued:
				if requestSnapshot.ResponseReady {
					return nil, false
				}
			case ReqResponded, ReqWritten:
				if !requestSnapshot.ResponseReady || !validStatus(requestSnapshot.ResponseStatus) {
					return nil, false
				}
			case ReqDropped:
				if requestSnapshot.ResponseReady && !validStatus(requestSnapshot.ResponseStatus) {
					return nil, false
				}
			}
			if connSnapshot.State == ConnClosed &&
				(requestSnapshot.State == ReqQueued || requestSnapshot.State == ReqResponded) {
				return nil, false
			}

			info := RequestInfo{
				Seq:         requestSnapshot.Seq,
				Method:      requestSnapshot.Method,
				Path:        requestSnapshot.Path,
				State:       requestSnapshot.State,
				HeaderBytes: requestSnapshot.HeaderBytes,
				BodyBytes:   requestSnapshot.BodyBytes,
				BodyRead:    requestSnapshot.BodyRead,
			}
			connection.requests = append(connection.requests, &pipelineRequest{
				info:          info,
				responseReady: requestSnapshot.ResponseReady,
				response: ResponseSpec{
					Seq:    requestSnapshot.Seq,
					Status: requestSnapshot.ResponseStatus,
					Body:   requestSnapshot.ResponseBody,
				},
			})
			switch requestSnapshot.State {
			case ReqQueued, ReqResponded:
				inFlight++
			case ReqDropped:
				connection.dropped++
				dropped = true
			}
		}
		if inFlight > g.limits.MaxInFlight {
			return nil, false
		}
		switch connSnapshot.State {
		case ConnIdle:
			if inFlight != 0 || dropped {
				return nil, false
			}
		case ConnActive:
			if inFlight == 0 || dropped {
				return nil, false
			}
		case ConnHalfClosed:
			if dropped {
				return nil, false
			}
		case ConnClosed:
			if inFlight != 0 {
				return nil, false
			}
		}
		for connection.head < len(connection.requests) && connection.requests[connection.head].info.State == ReqWritten {
			connection.head++
		}
		connection.nextSeq = len(connection.requests) + 1
		conns[connSnapshot.ID] = connection
	}
	return conns, true
}

// Restore replaces the guard state from a snapshot payload.
func (g *PipelineOrderGuard) Restore(data []byte) error {
	document, ok := parseSnapshot(data)
	if !ok {
		return ErrBadSnapshot
	}
	conns, ok := g.restoreDocument(document)
	if !ok {
		return ErrBadSnapshot
	}

	g.mu.Lock()
	g.conns = conns
	g.mu.Unlock()
	return nil
}
