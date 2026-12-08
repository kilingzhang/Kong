package kongd

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"

	"kong/internal/kongproto"
)

// testConn is a client with an open events stream whose events a test reads
// straight from the client's outbox.
type testConn struct {
	cl *clientState

	mu     sync.Mutex
	cursor uint64
	buf    [][]byte
}

func newTestConn(id string, p kongproto.Principal, info *kongproto.ClientSelfInfo, features ...string) *testConn {
	cl := newClientState(id, p, info, features)
	cl.stream = &eventsStream{cancel: func() {}, done: make(chan struct{})}
	return &testConn{cl: cl}
}

func (c *testConn) pullLocked() {
	frames, last, _ := c.cl.out.next(c.cursor)
	c.cursor = last
	c.buf = append(c.buf, frames...)
}

// queued reports how many events wait to be read.
func (c *testConn) queued() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pullLocked()
	return len(c.buf)
}

// testEvents is an events stream a test opened by hand over HTTP.
type testEvents struct {
	welcome kongproto.EventsWelcome
	body    io.ReadCloser
	lines   *bufio.Reader
	cancel  context.CancelFunc
}

// next reads the stream's next event of type evType, skipping others.
func (h *testEvents) next(t *testing.T, evType string) kongproto.EventMessage {
	t.Helper()
	for {
		line, err := h.lines.ReadBytes('\n')
		if err != nil {
			t.Fatalf("events stream ended waiting for %s: %v", evType, err)
		}
		var ev kongproto.EventMessage
		if json.Unmarshal(line, &ev) == nil && ev.Type == kongproto.EventsFrameEvent && ev.Payload.Type == evType {
			return ev
		}
	}
}

// unixHTTPClient sends every request over the unix socket at sock.
func unixHTTPClient(sock string) *http.Client {
	return &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", sock)
		},
	}}
}

// postTestRPC sends one request by hand as clientID and returns the reply
// status and body. hc nil uses the default client.
func postTestRPC(t *testing.T, hc *http.Client, base, token, clientID, method string, params any, header http.Header) (int, []byte) {
	t.Helper()
	var body []byte
	if params != nil {
		var err error
		if body, err = json.Marshal(params); err != nil {
			t.Fatal(err)
		}
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, base+kongproto.RPCPathPrefix+method, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range header {
		req.Header[k] = v
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if clientID != "" {
		req.Header.Set(kongproto.HeaderClient, clientID)
	}
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, out
}

// openTestEvents opens an events stream at base (http://host:port) with a
// bearer token, and reads its welcome. A refused open returns the status.
// hc nil uses the default client.
func openTestEvents(t *testing.T, hc *http.Client, base, token string, open kongproto.EventsOpen) (*testEvents, int) {
	t.Helper()
	body, err := json.Marshal(open)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+kongproto.EventsPath, bytes.NewReader(body))
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		cancel()
		return nil, resp.StatusCode
	}
	lines := bufio.NewReader(resp.Body)
	line, err := lines.ReadBytes('\n')
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	h := &testEvents{body: resp.Body, lines: lines, cancel: cancel}
	if err := json.Unmarshal(line, &h.welcome); err != nil || h.welcome.Type != kongproto.EventsFrameWelcome {
		cancel()
		t.Fatalf("bad welcome %q: %v", line, err)
	}
	t.Cleanup(h.drop)
	return h, http.StatusOK
}

// drop ends the stream without ending the client, as a lost link would.
func (h *testEvents) drop() {
	h.cancel()
	_ = h.body.Close()
}

// recv returns the next event frame, waiting up to timeout.
func (c *testConn) recv(timeout time.Duration) ([]byte, bool) {
	deadline := time.Now().Add(timeout)
	for {
		c.mu.Lock()
		c.pullLocked()
		if len(c.buf) > 0 {
			f := c.buf[0]
			c.buf = c.buf[1:]
			c.mu.Unlock()
			return f, true
		}
		c.mu.Unlock()
		rem := time.Until(deadline)
		if rem <= 0 {
			return nil, false
		}
		select {
		case <-c.cl.out.wake:
		case <-time.After(min(rem, 20*time.Millisecond)):
		}
	}
}
