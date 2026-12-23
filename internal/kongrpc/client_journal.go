package kongrpc

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
	"kong/internal/transport/meshjournal"
)

// RequestRecord is a request to another device that got no answer from the
// device's method (its deadline passed, the link was lost, the device was
// restarting or overloaded), or took longer than 2 s or half its deadline:
// an entry of the request journal. A request answered with an error of the
// method itself, such as not_found, is not recorded unless it was slow. A
// bulk transfer takes as long as its size needs, so only its failures are.
type RequestRecord struct {
	At time.Time
	// Node is the device the request was for; "" is the server the client
	// connects to.
	Node string
	// PeerKind is the device's kind, from its hello.
	PeerKind string
	Method   string
	Lane     kongproto.Lane
	Took     time.Duration
	// Deadline is the request's budget; 0 without one.
	Deadline time.Duration
	// Outcome is "ok" for a slow request that succeeded, otherwise the
	// error code.
	Outcome string
	// Path is the path the link took when the request ended: "lan", "direct",
	// "tailnet", "relay", "ssh" or "local".
	Path string
	// Timing is where the time went.
	Timing RequestTiming
}

// RequestTiming is where one request's time went. A request that shared
// another's call reports that call's timing, from the call's start.
type RequestTiming struct {
	// Queued is how long it waited for its lane.
	Queued time.Duration
	// StreamWait is how long it then waited for a stream on the link.
	StreamWait time.Duration
	// ReplyStart is when the reply began, from the start; zero when no
	// reply came.
	ReplyStart time.Duration
	// Handler is how long the other device's handler ran, by its own
	// account.
	Handler time.Duration
	// ReplyBytes counts the reply's bytes that arrived.
	ReplyBytes int64
}

// replied notes the start of a reply at the time since started, and the
// handler time the reply reports.
func (t *RequestTiming) replied(started time.Time, h http.Header) {
	t.ReplyStart = max(time.Since(started), time.Millisecond)
	t.Handler = 0
	if ms, err := strconv.ParseInt(h.Get(kongproto.HeaderHandlerMs), 10, 64); err == nil && ms >= 0 {
		t.Handler = time.Duration(ms) * time.Millisecond
	}
}

// Entry is the request journal entry of the record. device names the device
// the request was for when the record's Node is the client's server.
func (r RequestRecord) Entry(device string) kongproto.RequestJournalEntry {
	if r.Node != "" {
		device = r.Node
	}
	return kongproto.RequestJournalEntry{
		AtMs:         r.At.UnixMilli(),
		Device:       device,
		DeviceKind:   r.PeerKind,
		Method:       r.Method,
		Lane:         r.Lane.String(),
		DurationMs:   r.Took.Milliseconds(),
		DeadlineMs:   r.Deadline.Milliseconds(),
		Outcome:      r.Outcome,
		Path:         r.Path,
		QueuedMs:     r.Timing.Queued.Milliseconds(),
		StreamWaitMs: r.Timing.StreamWait.Milliseconds(),
		ReplyStartMs: r.Timing.ReplyStart.Milliseconds(),
		HandlerMs:    r.Timing.Handler.Milliseconds(),
		ReplyBytes:   r.Timing.ReplyBytes,
	}
}

// observeRequest hands a request that belongs in the request journal to
// OnRequest.
func (c *Client) observeRequest(node string, spec kongproto.MethodSpec, started time.Time, deadline time.Duration, timing *RequestTiming, err error) {
	observe := c.opts.OnRequest
	if observe == nil {
		return
	}
	took := time.Since(started)
	outcome := "ok"
	unanswered := false
	if err != nil {
		outcome = "error"
		unanswered = true
		if apiErr, ok := kongproto.AsAPIError(err); ok {
			outcome = journalErrorCode(apiErr.Code)
			unanswered = unansweredCode(apiErr.Code)
		}
	}
	if !unanswered && (spec.Lane == kongproto.LaneBulk || !meshjournal.SlowRequest(took, deadline)) {
		return
	}
	kind := ""
	if h, ok := c.peerHello(node); ok {
		kind = h.Kind
	}
	observe(RequestRecord{
		At:       started,
		Node:     node,
		PeerKind: kind,
		Method:   spec.Name,
		Lane:     spec.Lane,
		Took:     took,
		Deadline: deadline,
		Outcome:  outcome,
		Path:     c.requestPath(node),
		Timing:   *timing,
	})
}

// unansweredCode reports whether an error code means the device's method
// never answered.
func unansweredCode(code string) bool {
	switch code {
	case kongproto.ErrCodeDeadlineExceeded, kongproto.ErrCodeStalled, kongproto.ErrCodeTimeout, kongproto.ErrCodeLinkLost,
		kongproto.ErrCodeRestarting, kongproto.ErrCodeOverloaded, kongproto.ErrCodeClientUnavailable,
		kongproto.ErrCodeUpdateRequired:
		return true
	default:
		return false
	}
}

// journalErrorCode keeps a standard code and names anything else "error",
// so a remote device cannot write arbitrary text into the journal.
func journalErrorCode(code string) string {
	if c := ControlDiagnosticErrorCode(code); c != "unknown" {
		return c
	}
	return "error"
}

// requestPath is the path the link to node takes now: "lan", "direct",
// "tailnet", "relay", or the link's kind without paths.
func (c *Client) requestPath(node string) string {
	path, _ := c.requestRoad(node)
	return path
}

// requestRoad is the path the link to node takes now and that path's delay
// in milliseconds (0 when not known).
func (c *Client) requestRoad(node string) (string, int64) {
	if node != "" && node == c.Node() {
		if info, ok := c.nodePath(); ok {
			return info.PathKind, info.RTTMs
		}
		return "", 0
	}
	l := c.currentLink()
	if l == nil {
		return "", 0
	}
	if info, ok := meshconn.LinkPath(l); ok {
		return info.PathKind, info.RTTMs
	}
	return l.Kind(), 0
}

// describeFailure names, on a transport error of the client's own hop, the
// device that did not answer and, for one that got no reply in time, the
// road its link took with that road's delay, so the error reads as a
// sentence. An error a forwarder passed on keeps the names it came with.
func (c *Client) describeFailure(node string, err error) error {
	apiErr, ok := err.(*kongproto.APIError)
	if none, is := err.(noStreamError); is {
		apiErr, ok = none.APIError, true
	}
	if !ok || apiErr == nil || !kongproto.IsTransportErrorCode(apiErr.Code) || apiErr.Device != "" {
		return err
	}
	out := *apiErr
	out.Device = c.deviceLabel(node)
	if out.Code == kongproto.ErrCodeDeadlineExceeded || out.Code == kongproto.ErrCodeStalled {
		if path, rtt := c.requestRoad(node); path != "local" {
			out.Road, out.RoadMs = path, rtt
		}
	}
	return &out
}

// deviceLabel is the name of the device a request to node is for, or ""
// when the client does not know it.
func (c *Client) deviceLabel(node string) string {
	if node != "" && node != c.Node() {
		return ""
	}
	if l := strings.TrimSpace(c.opts.HostLabel); l != "" {
		return l
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.TrimSpace(c.status.HostLabel)
}
