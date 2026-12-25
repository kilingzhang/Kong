package kongrpc

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"kong/internal/kongproto"
	"kong/internal/testrpc"
)

// A server of version 0.2.69-beta.6 closes the stream of a terminal it does not
// have, whatever the request says of beginning one.
func TestTerminalOpensOnAServerThatOnlyAttaches(t *testing.T) {
	const id = "term-1"
	var (
		mu     sync.Mutex
		exists bool
		seen   []string
	)
	note := func(what string) {
		mu.Lock()
		defer mu.Unlock()
		seen = append(seen, what)
	}
	fake := &testrpc.Server{
		Handle: func(req testrpc.Request) (any, *kongproto.APIError) {
			if req.Method != "terminal.create" {
				return map[string]any{}, nil
			}
			note("create")
			mu.Lock()
			defer mu.Unlock()
			exists = true
			return kongproto.SessionInfo{ID: id}, nil
		},
		Other: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			note("attach " + r.URL.Query().Get("terminal_id"))
			ws, err := UpgradeWebSocketWithOptions(w, r, WsUpgradeOptions{AllowedSubprotocols: []string{kongproto.TerminalDataSubprotocol}})
			if err != nil {
				return
			}
			mu.Lock()
			there := exists
			mu.Unlock()
			if !there {
				_ = ws.CloseWithStatus(kongproto.WSCloseBlockClosed, "terminal closed")
				return
			}
			rwc := &WsFrameRWC{WS: ws, ServerSide: true}
			_ = rwc.WriteFrame(kongproto.EncodeMetaMsg(kongproto.SessionInfo{ID: id, Cwd: "/srv"}))
			_ = rwc.WriteFrame(kongproto.EncodeFrameMsg(80, 24, []byte("hello")))
			_, _ = rwc.ReadFrame()
		}),
	}
	ts := httptest.NewServer(fake)
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cli, err := ConnectControl(ctx, ClientOptions{Endpoint: ts.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close(ctx)

	for range 2 {
		conn, info, err := cli.OpenNodeTerminal(ctx, "", kongproto.CreateParams{ID: id}, nil)
		if err != nil {
			t.Fatal(err)
		}
		if info.ID != id || info.Cwd != "/srv" {
			t.Fatalf("opened %+v", info)
		}
		text := make([]byte, 5)
		if _, err := io.ReadFull(conn, text); err != nil || string(text) != "hello" {
			t.Fatalf("read %q, %v", text, err)
		}
		_ = conn.Close()
	}
	want := []string{"attach " + id, "create", "attach " + id, "attach " + id}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(seen, want) {
		t.Fatalf("the server got %q, want %q", seen, want)
	}
}

func TestTerminalThatNeverSaysWhatItIsGivesUp(t *testing.T) {
	fake := &testrpc.Server{Other: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := UpgradeWebSocketWithOptions(w, r, WsUpgradeOptions{AllowedSubprotocols: []string{kongproto.TerminalDataSubprotocol}})
		if err != nil {
			return
		}
		_, _, _ = ws.ReadMessage()
	})}
	ts := httptest.NewServer(fake)
	defer ts.Close()
	cli, err := ConnectControl(context.Background(), ClientOptions{Endpoint: ts.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close(context.Background())
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, _, err := cli.OpenNodeTerminal(ctx, "", kongproto.CreateParams{ID: "term-1"}, nil); err == nil {
		t.Fatal("a terminal opened that said nothing")
	}
}
