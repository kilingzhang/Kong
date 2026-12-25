package kongrpc

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
)

// maxReplyBytes bounds one reply read into memory.
const maxReplyBytes = 256 << 20

// callOptions are the per-request header fields beyond the method.
type callOptions struct {
	nodeID    string
	forwarded bool
	// local sends a node client's request to its own server, for the
	// client's session itself.
	local bool
	// idempotencyKey is sent with a request that is not idempotent by
	// itself, so its one retry cannot apply it twice.
	idempotencyKey string
	// firstSent is when a request whose stream broke was first sent, set on
	// its retry.
	firstSent time.Time
	// zstd offers a compressed reply.
	zstd bool
}

// toAnotherDevice reports whether a request crosses the network: the client
// reaches its server over a link, or the request names another node.
func (c *Client) toAnotherDevice(o callOptions) bool {
	return c.usesLink() || c.target(o) != ""
}

// target is the node a request goes to: "" for the server itself.
func (c *Client) target(o callOptions) string {
	if o.nodeID != "" || o.local {
		return o.nodeID
	}
	return c.Node()
}

// CallNode sends an RPC targeted at a specific mesh node_id (empty targets the
// ingress server itself) and decodes the response into out when non-nil.
func (c *Client) CallNode(ctx context.Context, nodeID, method string, params any, out any) error {
	var decode func(json.RawMessage) error
	if out != nil {
		decode = func(raw json.RawMessage) error {
			return json.Unmarshal(raw, out)
		}
	}
	_, err := c.call(ctx, callOptions{nodeID: strings.TrimSpace(nodeID)}, method, params, decode)
	return err
}

// CallNodeRaw sends an RPC targeted at nodeID and returns the raw JSON response.
func (c *Client) CallNodeRaw(ctx context.Context, nodeID, method string, params any) (json.RawMessage, error) {
	return c.call(ctx, callOptions{nodeID: strings.TrimSpace(nodeID)}, method, params, nil)
}

func (c *Client) CallRaw(ctx context.Context, method string, params any) (json.RawMessage, error) {
	return c.call(ctx, callOptions{}, method, params, nil)
}

func (c *Client) Call(ctx context.Context, method string, params any, target any) error {
	if target == nil {
		return c.CallWithDecoder(ctx, method, params, nil)
	}
	return c.CallWithDecoder(ctx, method, params, func(raw json.RawMessage) error {
		return json.Unmarshal(raw, target)
	})
}

// CallWithDecoder keeps response decoding in the request's diagnostic scope.
func (c *Client) CallWithDecoder(ctx context.Context, method string, params any, decode func(json.RawMessage) error) error {
	_, err := c.call(ctx, callOptions{}, method, params, decode)
	return err
}

// CallForwarded sends a request on behalf of the server's own clients, such
// as attaching a peer session they watch. It runs as an external caller on
// the peer and is never forwarded again.
func (c *Client) CallForwarded(ctx context.Context, method string, params any, out any) error {
	var decode func(json.RawMessage) error
	if out != nil {
		decode = func(raw json.RawMessage) error {
			return json.Unmarshal(raw, out)
		}
	}
	_, err := c.call(ctx, callOptions{forwarded: true}, method, params, decode)
	return err
}

// ForwardedReply is the reply to a request a server forwards for one of its
// clients: the status, the headers to pass on, and the body as the peer sent
// them.
type ForwardedReply struct {
	Status int
	Header http.Header
	// Size is the length of Body, or -1 when the peer did not say.
	Size int64
	Body io.ReadCloser
}

// forwardedHeader keeps the reply headers a forwarder passes on. A
// compressed reply stays compressed: the forwarder passes its bytes through.
func forwardedHeader(h http.Header) http.Header {
	out := http.Header{}
	for _, k := range []string{kongproto.HeaderHandlerMs, "Content-Encoding", "Content-Type"} {
		if v := h.Get(k); v != "" {
			out.Set(k, v)
		}
	}
	return out
}

// Forward sends a request on behalf of one of the server's own clients and
// returns the peer's reply unread, so the caller can pass it straight on.
// The request runs as an external caller on the peer and is never forwarded
// again. ctx carries the caller's cancel and, as its deadline, the budget the
// request has left; once the peer's reply starts, it fails only when it
// stalls. idempotencyKey is the caller's key for a request that is not
// idempotent by itself, passed on so the peer answers a retry from the first
// result. acceptZstd passes on the caller's offer of a compressed reply,
// which then reaches the caller as the peer sent it.
func (c *Client) Forward(ctx context.Context, method string, body []byte, idempotencyKey string, acceptZstd bool) (_ ForwardedReply, err error) {
	spec := methodSpec(method)
	o := callOptions{forwarded: true, idempotencyKey: idempotencyKey, zstd: acceptZstd}
	budget := c.budgetOf(spec)
	if dl, ok := ctx.Deadline(); ok {
		budget = max(time.Until(dl), time.Millisecond)
	}
	started, clock := time.Now(), c.methodClock(ctx, spec, budget, "")
	timing := &RequestTiming{}
	// An answered request ends when the caller has read and closed the
	// reply, so a reply that arrives slowly counts toward its time.
	answered := false
	defer func() {
		if !answered {
			clock.end()
			c.observeRequest("", spec, started, budget, timing, err)
			err = c.describeFailure("", err)
		}
	}()
	if !c.peerServes("", method) {
		return ForwardedReply{}, kongproto.ErrUnsupportedByPeer(method)
	}
	done, err := c.admit(clock.ctx, "", spec)
	if err != nil {
		return ForwardedReply{}, err
	}
	timing.Queued = time.Since(started)
	for attempt := 0; ; attempt++ {
		req, err := c.newRPCRequest(clock, o, method, body)
		if err != nil {
			done(err, false)
			return ForwardedReply{}, err
		}
		sent := time.Now()
		resp, err := c.sessionHTTP().Do(req)
		if err == nil {
			answered = true
			clock.replyStarted()
			timing.StreamWait, _ = clock.waitedForStream()
			timing.replied(started, resp.Header)
			c.peerTakesZstd.Store(OffersZstd(resp.Header))
			body := &cancelOnClose{ReadCloser: clock.body(resp.Body), keepHead: resp.StatusCode != http.StatusOK}
			body.cancel = func() {
				err := body.err
				if err != nil {
					err = transportError(clock.ctx, err)
				}
				clock.end()
				if err == nil && body.keepHead {
					done(forwardedError(resp, body.head), true)
				} else {
					done(err, false)
				}
				timing.ReplyBytes = body.n
				c.observeRequest("", spec, started, budget, timing, err)
			}
			return ForwardedReply{Status: resp.StatusCode, Header: forwardedHeader(resp.Header), Size: resp.ContentLength, Body: body}, nil
		}
		err = clock.exchangeError(err, timing)
		if attempt > 0 || !c.mayRetry(clock, spec, o, err) {
			done(err, false)
			return ForwardedReply{}, err
		}
		o.noteBrokenStream(sent, err)
	}
}

// cancelOnClose counts a reply's bytes, keeps the error that ended its
// reading, and calls cancel when it is closed.
type cancelOnClose struct {
	io.ReadCloser
	cancel func()
	n      int64
	err    error
	// keepHead keeps the first maxErrorReplyBytes of the reply in head: an
	// error reply, which the breaker reads once it has passed through.
	keepHead bool
	head     []byte
}

// maxErrorReplyBytes bounds how much of a forwarded error reply is kept to
// read its code; error replies are a few hundred bytes.
const maxErrorReplyBytes = 64 << 10

// forwardedError is the error a forwarded reply with a status other than
// 200 carries, read from its first bytes.
func forwardedError(resp *http.Response, head []byte) error {
	plain, err := DecodeReply(resp.Header, head)
	if err != nil {
		plain = nil
	}
	return decodeAPIError(resp.StatusCode, plain)
}

func (b *cancelOnClose) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if b.keepHead && len(b.head) < maxErrorReplyBytes {
		b.head = append(b.head, p[:min(n, maxErrorReplyBytes-len(b.head))]...)
	}
	b.n += int64(n)
	if err != nil && err != io.EOF {
		b.err = err
	}
	return n, err
}

func (b *cancelOnClose) Close() error {
	err := b.ReadCloser.Close()
	b.cancel()
	return err
}

// newIdempotencyKey returns a fresh random idempotency key.
func newIdempotencyKey() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// mayRetry reports whether a request that failed with err gets its one
// retry, and waits until it can go: only after this hop's own stream broke
// (link_lost) or the receiver is restarting, only for a request that cannot
// apply twice, and only inside its budget. A request that waits for its
// link to come back keeps its budget.
func (c *Client) mayRetry(clock *requestClock, spec kongproto.MethodSpec, o callOptions, err error) bool {
	apiErr, ok := kongproto.AsAPIError(err)
	if !ok || (apiErr.Code != kongproto.ErrCodeLinkLost && apiErr.Code != kongproto.ErrCodeRestarting) {
		return false
	}
	if !spec.Idempotent && o.idempotencyKey == "" {
		return false
	}
	if !clock.again() {
		return false
	}
	if l := c.currentLink(); l != nil && l.State() != meshconn.LinkUp && meshconn.LinkReportsState(l) {
		for l.State() != meshconn.LinkUp {
			select {
			case <-clock.ctx.Done():
				return false
			case <-meshconn.LinkStateChanged(l):
			}
		}
	}
	return true
}

// noteBrokenStream marks the retry of a request sent at sent whose stream
// broke: the receiver may have run it. One that answered restarting did not.
func (o *callOptions) noteBrokenStream(sent time.Time, err error) {
	if apiErr, ok := kongproto.AsAPIError(err); ok && apiErr.Code == kongproto.ErrCodeLinkLost {
		o.firstSent = sent
	}
}

// errClientClosed answers a request sent on a client that was closed.
func errClientClosed() *kongproto.APIError {
	return &kongproto.APIError{Code: kongproto.ErrCodeCancelled, Status: 499, Message: "client closed"}
}

func methodSpec(method string) kongproto.MethodSpec {
	if spec, ok := kongproto.LookupMethod(method); ok {
		return spec
	}
	return kongproto.MethodSpec{Name: method, Lane: kongproto.LaneNormal}
}

// budgetOf is the budget of a request for spec: the method table's.
func (c *Client) budgetOf(spec kongproto.MethodSpec) time.Duration {
	if c.testBudget != nil {
		if d, ok := c.testBudget[spec.Name]; ok {
			return d
		}
	}
	return spec.Budget()
}

// newRPCRequest builds one exchange of a request on its clock.
func (c *Client) newRPCRequest(clock *requestClock, o callOptions, method string, body []byte) (*http.Request, error) {
	if c.life != nil && c.life.Err() != nil {
		return nil, errClientClosed()
	}
	compressed := false
	if c.peerTakesZstd.Load() && c.usesLink() {
		body, compressed = compressBody(body)
	}
	spec := methodSpec(method)
	ctx := clock.openingStream(meshconn.WithLane(clock.ctx, spec.DataLane(int64(len(body)))))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+c.endpointHostHeader()+kongproto.RPCPathPrefix+method, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	for k, v := range c.authHeaders() {
		req.Header[k] = v
	}
	req.Header.Set("Content-Type", "application/json")
	if compressed {
		req.Header.Set("Content-Encoding", encodingZstd)
	}
	req.Header.Set(kongproto.HeaderLane, spec.Lane.String())
	req.Header.Set(kongproto.HeaderClient, c.id)
	if left := clock.remaining(); left > 0 {
		req.Header.Set(kongproto.HeaderBudgetMs, strconv.FormatInt(left.Milliseconds(), 10))
	}
	if node := c.target(o); node != "" {
		req.Header.Set(kongproto.HeaderNode, node)
	}
	if o.forwarded {
		req.Header.Set(kongproto.HeaderForwarded, "1")
		req.Header.Set(kongproto.HeaderOmitIndex, "1")
	}
	if o.idempotencyKey != "" {
		req.Header.Set(kongproto.HeaderIdempotencyKey, o.idempotencyKey)
	}
	if !o.firstSent.IsZero() {
		req.Header.Set(kongproto.HeaderFirstSentMs, strconv.FormatInt(time.Since(o.firstSent).Milliseconds(), 10))
	}
	if o.zstd {
		OfferZstd(req.Header)
	}
	return req, nil
}

func (c *Client) call(ctx context.Context, o callOptions, method string, params any, decode func(json.RawMessage) error) (_ json.RawMessage, err error) {
	reqID := strconv.FormatUint(c.reqCounter.Add(1), 10)
	stage := "params_encode"
	if c.opts.OnFailure != nil {
		started := time.Now()
		defer func() {
			c.observeFailure(ClientFailure{
				Stage: stage, Method: method, RequestID: reqID, ClientID: c.id,
				Duration: time.Since(started), Err: err,
			})
		}()
	}
	var body []byte
	if params != nil {
		switch v := params.(type) {
		case json.RawMessage:
			body = v
		default:
			b, err := json.Marshal(params)
			if err != nil {
				return nil, err
			}
			body = b
		}
	}

	if c.life != nil && c.life.Err() != nil {
		stage = "closed"
		return nil, errClientClosed()
	}

	spec := methodSpec(method)
	node := c.target(o)
	o.zstd = c.toAnotherDevice(o)
	budget := c.budgetOf(spec)
	started := time.Now()
	timing := &RequestTiming{}
	defer func() { c.observeRequest(node, spec, started, budget, timing, err) }()
	defer func() { err = c.describeFailure(node, err) }()
	if !c.peerServes(node, method) {
		stage = "unsupported"
		return nil, kongproto.ErrUnsupportedByPeer(method)
	}
	if !spec.Idempotent && o.idempotencyKey == "" {
		o.idempotencyKey = newIdempotencyKey()
	}
	var data json.RawMessage
	if spec.Shared {
		// The shared call runs on its own clock; each caller waits for it
		// until it cancels.
		stage = "shared"
		wait, stop := cancelOnly(ctx)
		defer stop()
		data, err = c.shared(wait, node+"\x00"+method+"\x00"+string(body), timing, func(ctx context.Context, t *RequestTiming) (json.RawMessage, error) {
			clock := c.methodClock(ctx, spec, budget, node)
			defer clock.end()
			data, _, err := c.guardedSend(clock, o, node, spec, body, time.Now(), t)
			return data, err
		})
	} else {
		if spec.Order != "" {
			// The budget starts with the turn: those before it have budgets of
			// their own.
			stage = "ordered_wait"
			wait := c.methodClock(ctx, spec, 0, node)
			defer wait.end()
			pass, err := c.turns.Take(wait.ctx, node+"\x00"+spec.Order)
			if err != nil {
				return nil, contextError(wait.ctx)
			}
			defer pass()
		}
		clock := c.methodClock(ctx, spec, budget, node)
		defer clock.end()
		data, stage, err = c.guardedSend(clock, o, node, spec, body, started, timing)
	}
	if err != nil {
		return nil, err
	}
	if decode != nil && len(data) > 0 {
		stage = "response_decode"
		if err := decode(data); err != nil {
			return nil, err
		}
	}
	return data, nil
}

// guardedSend sends one request through the client's admission, with its
// one retry, on its clock, and notes its timing from started. It returns
// the stage it ended in.
func (c *Client) guardedSend(clock *requestClock, o callOptions, node string, spec kongproto.MethodSpec, body []byte, started time.Time, timing *RequestTiming) (json.RawMessage, string, error) {
	done, err := c.admit(clock.ctx, node, spec)
	if err != nil {
		return nil, "admission", err
	}
	timing.Queued = time.Since(started)
	for attempt := 0; ; attempt++ {
		sent := time.Now()
		data, stage, err := c.sendOnce(clock, o, spec.Name, body, started, timing)
		if err == nil || attempt > 0 || stage == "response_error" && !isRestarting(err) || !c.mayRetry(clock, spec, o, err) {
			done(err, stage == "response_error")
			return data, stage, err
		}
		o.noteBrokenStream(sent, err)
	}
}

func isRestarting(err error) bool {
	apiErr, ok := kongproto.AsAPIError(err)
	return ok && apiErr.Code == kongproto.ErrCodeRestarting
}

// sendOnce makes one exchange on its own stream. An error reply ends in
// stage "response_error"; any other failure is this hop's own.
func (c *Client) sendOnce(clock *requestClock, o callOptions, method string, body []byte, started time.Time, timing *RequestTiming) (json.RawMessage, string, error) {
	req, err := c.newRPCRequest(clock, o, method, body)
	if err != nil {
		return nil, "request", err
	}
	resp, err := c.sessionHTTP().Do(req)
	if err != nil {
		return nil, "request", clock.exchangeError(err, timing)
	}
	defer resp.Body.Close()
	clock.replyStarted()
	timing.StreamWait, _ = clock.waitedForStream()
	timing.replied(started, resp.Header)
	c.peerTakesZstd.Store(OffersZstd(resp.Header))
	data, err := io.ReadAll(io.LimitReader(clock.body(resp.Body), maxReplyBytes))
	timing.ReplyBytes = int64(len(data))
	if err != nil {
		return nil, "reply_read", transportError(clock.ctx, err)
	}
	if data, err = DecodeReply(resp.Header, data); err != nil {
		return nil, "reply_read", kongproto.NewAPIError(kongproto.ErrCodeInternal, http.StatusBadGateway, "reply could not be decompressed: "+err.Error())
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "response_error", decodeAPIError(resp.StatusCode, data)
	}
	if len(data) > 0 && !json.Valid(data) {
		// A reply that ends before its JSON does was cut on the way, by a
		// stream closed early or a hop that gave up. It is the link's
		// failure, not the method's: it is repeated once like a lost link
		// and ends as one, never as a JSON error the caller cannot read.
		timing.ReplyBytes = int64(len(data))
		return nil, "reply_incomplete", kongproto.ErrLinkLost("the reply ended before its end")
	}
	return data, "reply_read", nil
}

// decodeAPIError reads an error reply.
func decodeAPIError(status int, data []byte) *kongproto.APIError {
	var apiErr kongproto.APIError
	if json.Unmarshal(data, &apiErr) == nil && apiErr.Code != "" {
		if apiErr.Status == 0 {
			apiErr.Status = status
		}
		return &apiErr
	}
	msg := strings.TrimSpace(string(data))
	if len(msg) > 512 {
		msg = msg[:512]
	}
	if msg == "" {
		msg = http.StatusText(status)
	}
	code := kongproto.ErrCodeInternal
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		code = kongproto.ErrCodeRefused
	case http.StatusNotFound:
		code = kongproto.ErrCodeNotFound
	}
	return kongproto.NewAPIError(code, status, msg)
}

// contextError reports why ctx ended as a transport error.
func contextError(ctx context.Context) *kongproto.APIError {
	cause := context.Cause(ctx)
	switch {
	case errors.Is(cause, errBudgetPassed), errors.Is(ctx.Err(), context.DeadlineExceeded):
		return kongproto.ErrDeadlineExceeded("no reply within the budget")
	case errors.Is(cause, errReplyStalled):
		return kongproto.ErrStalled("the reply stopped arriving")
	}
	if apiErr, ok := kongproto.AsAPIError(cause); ok {
		return apiErr
	}
	return &kongproto.APIError{Code: kongproto.ErrCodeCancelled, Status: 499, Message: "cancelled"}
}

// transportError maps a failed exchange to the closed set of transport
// errors: the request's own deadline or cancel, else a lost link.
func transportError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return contextError(ctx)
	}
	if apiErr, ok := kongproto.AsAPIError(err); ok {
		return apiErr
	}
	return kongproto.ErrLinkLost(err.Error())
}
