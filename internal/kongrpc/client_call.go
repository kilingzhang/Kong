package kongrpc

import (
	"bytes"
	"context"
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
	omitIndex bool
	// local sends a node client's request to its own server, for the
	// client's session itself.
	local bool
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
// clients: the status and body as the peer sent them.
type ForwardedReply struct {
	Status int
	Body   io.ReadCloser
}

// Forward sends a request on behalf of one of the server's own clients and
// returns the peer's reply unread, so the caller can pass it straight on.
// The request runs as an external caller on the peer and is never forwarded
// again. ctx carries the caller's remaining budget and cancel.
func (c *Client) Forward(ctx context.Context, method string, body []byte, omitIndex bool) (ForwardedReply, error) {
	req, cancel, err := c.newRPCRequest(ctx, callOptions{forwarded: true, omitIndex: omitIndex}, method, body)
	if err != nil {
		return ForwardedReply{}, err
	}
	resp, err := c.sessionHTTP().Do(req)
	if err != nil {
		cancel()
		return ForwardedReply{}, transportError(req.Context(), err)
	}
	return ForwardedReply{Status: resp.StatusCode, Body: &cancelOnClose{ReadCloser: resp.Body, cancel: cancel}}, nil
}

type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *cancelOnClose) Close() error {
	err := b.ReadCloser.Close()
	b.cancel()
	return err
}

// errClientClosed answers a request sent on a client that was closed.
func errClientClosed() *kongproto.APIError {
	return &kongproto.APIError{Code: kongproto.ErrCodeCancelled, Status: 499, Message: "client closed"}
}

// requestBudget returns ctx bounded by the method's default budget when the
// caller set no earlier deadline. A bulk method has no total budget.
func requestBudget(ctx context.Context, spec kongproto.MethodSpec) (context.Context, context.CancelFunc) {
	budget := spec.Budget()
	if budget <= 0 {
		return context.WithCancel(ctx)
	}
	if dl, ok := ctx.Deadline(); ok && time.Until(dl) <= budget {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, budget)
}

func methodSpec(method string) kongproto.MethodSpec {
	if spec, ok := kongproto.LookupMethod(method); ok {
		return spec
	}
	return kongproto.MethodSpec{Name: method, Lane: kongproto.LaneNormal}
}

// newRPCRequest builds the request for method. The returned cancel releases
// the request's budget and must be called once the reply is read.
func (c *Client) newRPCRequest(ctx context.Context, o callOptions, method string, body []byte) (*http.Request, context.CancelFunc, error) {
	if c.life != nil && c.life.Err() != nil {
		return nil, nil, errClientClosed()
	}
	spec := methodSpec(method)
	ctx, cancel := requestBudget(ctx, spec)
	if c.life != nil {
		stop := context.AfterFunc(c.life, cancel)
		release := cancel
		cancel = func() { stop(); release() }
	}
	ctx = meshconn.WithLane(ctx, spec.Lane)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+c.endpointHostHeader()+kongproto.RPCPathPrefix+method, bytes.NewReader(body))
	if err != nil {
		cancel()
		return nil, nil, err
	}
	for k, v := range c.authHeaders() {
		req.Header[k] = v
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(kongproto.HeaderLane, spec.Lane.String())
	req.Header.Set(kongproto.HeaderClient, c.id)
	if dl, ok := ctx.Deadline(); ok {
		req.Header.Set(kongproto.HeaderBudgetMs, strconv.FormatInt(max(1, time.Until(dl).Milliseconds()), 10))
	}
	node := o.nodeID
	if node == "" && !o.local {
		node = c.Node()
	}
	if node != "" {
		req.Header.Set(kongproto.HeaderNode, node)
	}
	if o.forwarded {
		req.Header.Set(kongproto.HeaderForwarded, "1")
	}
	if o.omitIndex {
		req.Header.Set(kongproto.HeaderOmitIndex, "1")
	}
	return req, cancel, nil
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

	if methodSpec(method).Ordered {
		stage = "ordered_wait"
		select {
		case <-c.ordered:
			defer func() { c.ordered <- struct{}{} }()
		case <-ctx.Done():
			return nil, contextError(ctx)
		}
	}

	stage = "request"
	req, cancel, err := c.newRPCRequest(ctx, o, method, body)
	if err != nil {
		return nil, err
	}
	defer cancel()
	resp, err := c.sessionHTTP().Do(req)
	if err != nil {
		return nil, transportError(req.Context(), err)
	}
	defer resp.Body.Close()
	stage = "reply_read"
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxReplyBytes))
	if err != nil {
		return nil, transportError(req.Context(), err)
	}
	if resp.StatusCode != http.StatusOK {
		stage = "response_error"
		return nil, decodeAPIError(resp.StatusCode, data)
	}
	if decode != nil && len(data) > 0 {
		stage = "response_decode"
		if err := decode(data); err != nil {
			return nil, err
		}
	}
	return data, nil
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
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return kongproto.ErrDeadlineExceeded("deadline exceeded")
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
