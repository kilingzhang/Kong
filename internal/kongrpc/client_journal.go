package kongrpc

import (
	"net/http"
	"strconv"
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
		ReplyStartMs: r.Timing.ReplyStart.Milliseconds(),
		HandlerMs:    r.Timing.Handler.Milliseconds(),
		ReplyBytes:   r.Timing.ReplyBytes,
	}
}

// requestDeadline is the budget a request starting now has: the method's
// default or the caller's earlier deadline.
func requestDeadline(ctx interface{ Deadline() (time.Time, bool) }, spec kongproto.MethodSpec) time.Duration {
	budget := spec.Budget()
	if dl, ok := ctx.Deadline(); ok {
		if left := time.Until(dl); budget <= 0 || left < budget {
			return left
		}
	}
	return budget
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
	case kongproto.ErrCodeDeadlineExceeded, kongproto.ErrCodeTimeout, kongproto.ErrCodeLinkLost,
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

// requestPath names the path a request to node travels now.
func (c *Client) requestPath(node string) string {
	if node != "" && node == c.Node() {
		if info, ok := c.nodePath(); ok {
			return info.PathKind
		}
		return ""
	}
	l := c.currentLink()
	if l == nil {
		return ""
	}
	if info, ok := meshconn.LinkPath(l); ok {
		return info.PathKind
	}
	return l.Kind()
}
