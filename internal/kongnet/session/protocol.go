package session

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

const (
	StreamKindControl byte = 1
	StreamKindRequest byte = 2
	StreamKindTopic   byte = 3

	maxControlFrameBytes = 256 * 1024
	maxHeaderBytes       = 128 * 1024
	maxTopicFrameBytes   = 2 * 1024 * 1024
)

// ControlMessage flows over the persistent P0 control stream.
type ControlMessage struct {
	Type           string `json:"type"` // "hello", "hello_ack", "cancel", "revoke", "ping", "pong", "reprioritize"
	Protocol       string `json:"protocol,omitempty"`
	PeerID         string `json:"peer_id,omitempty"`
	ReqID          string `json:"req_id,omitempty"`
	Topic          string `json:"topic,omitempty"`
	Priority       int    `json:"priority,omitempty"`
	TimestampMilli int64  `json:"ts,omitempty"`
	Reason         string `json:"reason,omitempty"`
}

// RequestHeader precedes an optional raw binary request body on a StreamKindRequest stream.
type RequestHeader struct {
	ReqID      string          `json:"req_id"`
	Method     string          `json:"method"`
	Priority   int             `json:"priority,omitempty"`
	Idempotent bool            `json:"idempotent,omitempty"`
	Meta       json.RawMessage `json:"meta,omitempty"`
	BodyLength int64           `json:"body_length,omitempty"` // -1 or 0 if streamed until CloseWrite
}

// ResponseHeader precedes an optional raw binary response body on a StreamKindRequest stream.
type ResponseHeader struct {
	ReqID          string          `json:"req_id"`
	Status         int             `json:"status"`
	ErrorCode      string          `json:"error_code,omitempty"`
	ErrorMessage   string          `json:"error_message,omitempty"`
	Meta           json.RawMessage `json:"meta,omitempty"`
	DependsOnTopic string          `json:"depends_on_topic,omitempty"`
	DependsOnSeq   uint64          `json:"depends_on_seq,omitempty"`
	BodyLength     int64           `json:"body_length,omitempty"`
}

// TopicOpenHeader opens a dedicated ordered push stream for one topic
// (e.g., "agent:<session_id>", "pty:<term_id>", "server:events").
type TopicOpenHeader struct {
	Topic    string `json:"topic"`
	Priority int    `json:"priority"`
}

// TopicEvent is delivered in strict monotonic Seq order on its topic stream.
type TopicEvent struct {
	Topic   string
	Seq     uint64
	Payload []byte
}

func writeLenPrefixed(w io.Writer, data []byte) error {
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(data)))
	if _, err := w.Write(lenBuf[:]); err != nil {
		return err
	}
	if len(data) > 0 {
		if _, err := w.Write(data); err != nil {
			return err
		}
	}
	return nil
}

func readLenPrefixed(r io.Reader, maxLen int) ([]byte, error) {
	var lenBuf [4]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return nil, err
	}
	n := int(binary.BigEndian.Uint32(lenBuf[:]))
	if n < 0 || n > maxLen {
		return nil, fmt.Errorf("frame length %d exceeds limit %d", n, maxLen)
	}
	if n == 0 {
		return nil, nil
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

func writeJSONFrame(w io.Writer, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return writeLenPrefixed(w, raw)
}

func readJSONFrame(r io.Reader, maxLen int, out any) error {
	raw, err := readLenPrefixed(r, maxLen)
	if err != nil {
		return err
	}
	if len(raw) == 0 {
		return io.ErrUnexpectedEOF
	}
	return json.Unmarshal(raw, out)
}

func writeTopicFrame(w io.Writer, seq uint64, payload []byte) error {
	var hdr [12]byte
	binary.BigEndian.PutUint32(hdr[0:4], uint32(len(payload)))
	binary.BigEndian.PutUint64(hdr[4:12], seq)
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		if _, err := w.Write(payload); err != nil {
			return err
		}
	}
	return nil
}

func readTopicFrame(r io.Reader) (uint64, []byte, error) {
	var hdr [12]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	n := int(binary.BigEndian.Uint32(hdr[0:4]))
	seq := binary.BigEndian.Uint64(hdr[4:12])
	if n < 0 || n > maxTopicFrameBytes {
		return 0, nil, fmt.Errorf("topic frame size %d exceeds limit %d", n, maxTopicFrameBytes)
	}
	if n == 0 {
		return seq, nil, nil
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return 0, nil, err
	}
	return seq, buf, nil
}

// ProgressTimeoutReader extends a stream's read deadline whenever forward
// progress (n > 0 bytes) is made, preventing spurious timeouts during slow but
// healthy bulk transfers while catching genuine stalls promptly.
type ProgressTimeoutReader struct {
	stream  Stream
	timeout time.Duration
	now     func() time.Time
}

func NewProgressTimeoutReader(s Stream, timeout time.Duration, now func() time.Time) *ProgressTimeoutReader {
	if now == nil {
		now = time.Now
	}
	return &ProgressTimeoutReader{stream: s, timeout: timeout, now: now}
}

func (r *ProgressTimeoutReader) Read(p []byte) (int, error) {
	if r.timeout > 0 {
		_ = r.stream.SetReadDeadline(r.now().Add(r.timeout))
	}
	return r.stream.Read(p)
}

// ProgressTimeoutWriter extends a stream's write deadline on every write chunk.
type ProgressTimeoutWriter struct {
	stream  Stream
	timeout time.Duration
	now     func() time.Time
}

func NewProgressTimeoutWriter(s Stream, timeout time.Duration, now func() time.Time) *ProgressTimeoutWriter {
	if now == nil {
		now = time.Now
	}
	return &ProgressTimeoutWriter{stream: s, timeout: timeout, now: now}
}

func (w *ProgressTimeoutWriter) Write(p []byte) (int, error) {
	if w.timeout > 0 {
		_ = w.stream.SetWriteDeadline(w.now().Add(w.timeout))
	}
	return w.stream.Write(p)
}

// dedupCache stores bounded idempotent RPC responses by req_id so reconnect
// retries do not double-execute side effects.
type dedupEntry struct {
	header    ResponseHeader
	body      []byte
	expiresAt time.Time
}

type dedupCache struct {
	mu      sync.Mutex
	limit   int
	ttl     time.Duration
	entries map[string]dedupEntry
	order   []string
}

func newDedupCache(limit int, ttl time.Duration) *dedupCache {
	if limit <= 0 {
		limit = 256
	}
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	return &dedupCache{
		limit:   limit,
		ttl:     ttl,
		entries: make(map[string]dedupEntry, limit),
	}
}

func (c *dedupCache) Get(reqID string, now time.Time) (ResponseHeader, []byte, bool) {
	if reqID == "" {
		return ResponseHeader{}, nil, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[reqID]
	if !ok {
		return ResponseHeader{}, nil, false
	}
	if !e.expiresAt.IsZero() && now.After(e.expiresAt) {
		delete(c.entries, reqID)
		return ResponseHeader{}, nil, false
	}
	return e.header, append([]byte(nil), e.body...), true
}

func (c *dedupCache) Put(reqID string, hdr ResponseHeader, body []byte, now time.Time) {
	if reqID == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.entries[reqID]; !exists {
		if len(c.order) >= c.limit {
			evict := c.order[0]
			c.order = c.order[1:]
			delete(c.entries, evict)
		}
		c.order = append(c.order, reqID)
	}
	c.entries[reqID] = dedupEntry{
		header:    hdr,
		body:      append([]byte(nil), body...),
		expiresAt: now.Add(c.ttl),
	}
}

var (
	ErrSessionClosed = errors.New("kongnet session closed")
	ErrMethodUnknown = errors.New("unknown method")
	ErrOverloaded    = errors.New("server concurrency limit exceeded")
)
