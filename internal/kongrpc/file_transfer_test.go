package kongrpc

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
)

// newLaneTestClient is a client whose every connection notes the lane it was
// opened for.
func newLaneTestClient(t *testing.T, lanes chan<- kongproto.Lane, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return &Client{opts: ClientOptions{CustomDial: func(ctx context.Context) (net.Conn, error) {
		lanes <- meshconn.LaneFrom(ctx)
		var d net.Dialer
		return d.DialContext(ctx, "tcp", srv.Listener.Addr().String())
	}}}
}

// A large piece of a file is sent behind everything else, whatever the lane
// of its method. A small one, and a large request without file content, go at
// their method's lane.
func TestFileContentIsSentBehindEverythingElse(t *testing.T) {
	large := strings.Repeat("x", 200<<10)
	for _, tc := range []struct {
		name string
		call func(c *Client) error
		want kongproto.Lane
	}{
		{"small write", func(c *Client) error {
			return c.Call(context.Background(), "wsfs.write", map[string]string{"data": "x"}, nil)
		}, kongproto.LaneNormal},
		{"large write", func(c *Client) error {
			return c.Call(context.Background(), "wsfs.write", map[string]string{"data": large}, nil)
		}, kongproto.LaneBulk},
		{"large message", func(c *Client) error {
			return c.Call(context.Background(), "agent.turn.start", map[string]string{"prompt": large}, nil)
		}, methodSpec("agent.turn.start").Lane},
		{"download", func(c *Client) error {
			_, err := c.DownloadFileStream(context.Background(), "/a", io.Discard)
			return err
		}, kongproto.LaneBulk},
		{"upload", func(c *Client) error {
			_, err := c.UploadAttachmentBytes(context.Background(), "a", "", []byte(large))
			return err
		}, kongproto.LaneBulk},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lanes := make(chan kongproto.Lane, 4)
			c := newLaneTestClient(t, lanes, func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				_, _ = w.Write([]byte(`{}`))
			})
			if err := tc.call(c); err != nil {
				t.Fatal(err)
			}
			if got := <-lanes; got != tc.want {
				t.Fatalf("sent at %s priority, want %s", got, tc.want)
			}
		})
	}
}

// A file that keeps arriving, or keeps being sent, is never cut off for
// taking long: neither by the caller's deadline nor by a limit of its own.
func TestFileTransferTakesTheTimeItNeeds(t *testing.T) {
	c := newGuardTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			time.Sleep(300 * time.Millisecond)
			_, _ = w.Write([]byte(`{"path":"/kept"}`))
			return
		}
		for range 10 {
			_, _ = w.Write([]byte("0123456789"))
			w.(http.Flusher).Flush()
			time.Sleep(50 * time.Millisecond)
		}
	}), ClientOptions{})
	c.testStall = 250 * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	var got bytes.Buffer
	if n, err := c.DownloadFileStream(ctx, "/a", &got); err != nil || n != 100 {
		t.Fatalf("download: %d bytes, %v", n, err)
	}
	if path, err := c.UploadAttachmentBytes(ctx, "a", "", []byte("x")); err != nil || path != "/kept" {
		t.Fatalf("upload: %q, %v", path, err)
	}
}

// A download that goes silent fails, and says so.
func TestSilentDownloadFails(t *testing.T) {
	end := make(chan struct{})
	c := newGuardTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("half"))
		w.(http.Flusher).Flush()
		<-end
	}), ClientOptions{})
	t.Cleanup(func() { close(end) })
	c.testStall = 100 * time.Millisecond
	_, err := c.DownloadFileStream(context.Background(), "/a", io.Discard)
	if apiErr, ok := kongproto.AsAPIError(err); !ok || apiErr.Code != kongproto.ErrCodeStalled {
		t.Fatalf("got %v, want stalled", err)
	}
}

// A model that thinks between two words is silent for longer than any other
// reply may be. That is no sign of a dead road.
func TestModelReplyMayBeSilent(t *testing.T) {
	c := newGuardTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("one "))
		w.(http.Flusher).Flush()
		time.Sleep(300 * time.Millisecond)
		_, _ = w.Write([]byte("two"))
	}), ClientOptions{})
	c.testStall = 100 * time.Millisecond
	reply, err := c.Forward(context.Background(), "ai.proxy.stream", []byte(`{}`), "", false)
	if err != nil {
		t.Fatal(err)
	}
	defer reply.Body.Close()
	if got, err := io.ReadAll(reply.Body); err != nil || string(got) != "one two" {
		t.Fatalf("got %q, %v", got, err)
	}
}
