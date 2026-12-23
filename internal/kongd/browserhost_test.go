//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
)

func newBrowserHostTestServer(t *testing.T) (*Server, *remoteHostTestEnv) {
	t.Helper()
	env := newRemoteHostTestEnv(t, true)
	srv, err := NewServer(daemonctl.Config{StateDir: t.TempDir()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)
	srv.remoteHost = env.mgr
	return srv, env
}

func pairedDesktopPrincipal(deviceID string) kongproto.Principal {
	if deviceID == "stranger" {
		return kongproto.Principal{}
	}
	return deviceTestPrincipal(testDeviceKey(0x51))
}
func addBrowserHostApp(srv *Server, id, transport string, actions ...string) *clientState {
	cl := &clientState{ID: id, Info: &kongproto.ClientSelfInfo{Label: id, Kind: "app", Actions: actions}, Principal: kongproto.Principal{Transport: transport, Kind: "peer"}, out: newEventOutbox(), stream: &eventsStream{}}
	srv.clients[id] = cl
	return cl
}
func replyToNextPerform(t *testing.T, srv *Server, cl *clientState, result any, errText string) <-chan kongproto.ClientPerformEvent {
	seen := make(chan kongproto.ClientPerformEvent, 1)
	go func() {
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			cl.out.mu.Lock()
			var raw []byte
			if len(cl.out.events) > 0 {
				raw = cl.out.events[0].frame
			}
			cl.out.mu.Unlock()
			if raw == nil {
				time.Sleep(time.Millisecond)
				continue
			}
			var env kongproto.EventMessage
			var ev kongproto.ClientPerformEvent
			if json.Unmarshal(raw, &env) != nil || json.Unmarshal(env.Payload.Payload, &ev) != nil {
				close(seen)
				return
			}
			seen <- ev
			out, _ := json.Marshal(result)
			_, _ = srv.handleClientReply(cl, browserHostJSON(t, kongproto.ClientReplyInput{RequestID: ev.RequestID, Result: out, Error: errText}))
			return
		}
		close(seen)
	}()
	return seen
}

func browserHostJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestBrowserHostRequiresOwnDevice(t *testing.T) {
	srv, _ := newBrowserHostTestServer(t)
	local := addBrowserHostApp(srv, "client:local", "unix", kongproto.BrowserHostAction)
	_, apiErr := srv.browserHostOpen(context.Background(), kongproto.Principal{}, browserHostJSON(t, kongproto.BrowserHostOpenInput{URL: "https://example.com", DisplayID: 7}))
	if apiErr == nil || apiErr.Code != kongproto.ErrCodeNotInDevices {
		t.Fatalf("unverified caller: %+v", apiErr)
	}
	if len(local.out.events) != 0 {
		t.Fatal("refused request reached app")
	}
}

func TestBrowserHostRejectsBadInputBeforeRelay(t *testing.T) {
	srv, _ := newBrowserHostTestServer(t)
	local := addBrowserHostApp(srv, "client:local", "unix", kongproto.BrowserHostAction)
	p := pairedDesktopPrincipal("dev-ctl")
	ctx := context.Background()

	for name, call := range map[string]func() *kongproto.APIError{
		"file url": func() *kongproto.APIError {
			_, e := srv.browserHostOpen(ctx, p, browserHostJSON(t, kongproto.BrowserHostOpenInput{URL: "file:///etc/passwd", DisplayID: 7}))
			return e
		},
		"no display": func() *kongproto.APIError {
			_, e := srv.browserHostOpen(ctx, p, browserHostJSON(t, kongproto.BrowserHostOpenInput{URL: "https://claude.ai/"}))
			return e
		},
		"javascript navigate": func() *kongproto.APIError {
			_, e := srv.browserHostCommand(ctx, p, browserHostJSON(t, kongproto.BrowserHostCommandInput{PageID: "page-1", Command: kongproto.BrowserHostCmdNavigate, URL: "javascript:alert(1)"}))
			return e
		},
		"unknown command": func() *kongproto.APIError {
			_, e := srv.browserHostCommand(ctx, p, browserHostJSON(t, kongproto.BrowserHostCommandInput{PageID: "page-1", Command: "eval"}))
			return e
		},
		"no page": func() *kongproto.APIError {
			_, e := srv.browserHostState(ctx, p, browserHostJSON(t, kongproto.BrowserHostStateInput{}))
			return e
		},
	} {
		if e := call(); e == nil || e.Status != 400 {
			t.Errorf("%s: got %+v, want 400", name, e)
		}
	}
	if len(local.out.events) != 0 {
		t.Fatalf("bad requests reached the app: %d", len(local.out.events))
	}
}

func TestBrowserHostRelaysOnlyToLocalApp(t *testing.T) {
	srv, _ := newBrowserHostTestServer(t)
	p := pairedDesktopPrincipal("dev-ctl")
	ctx := context.Background()
	open := browserHostJSON(t, kongproto.BrowserHostOpenInput{URL: "https://claude.ai/", DisplayID: 7})

	remote := addBrowserHostApp(srv, "client:remote", "p2p", kongproto.BrowserHostAction)
	if _, e := srv.browserHostOpen(ctx, p, open); e == nil || e.Code != kongproto.ErrCodeBrowserHostAppUnavailable {
		t.Fatalf("with only a remote app: %+v, want app unavailable", e)
	}

	old := addBrowserHostApp(srv, "client:old", "unix")
	if _, e := srv.browserHostOpen(ctx, p, open); e == nil || e.Code != kongproto.ErrCodeBrowserHostAppOutdated {
		t.Fatalf("with an app that cannot host pages: %+v, want outdated", e)
	}
	if len(old.out.events) != 0 {
		t.Fatal("an app without browser_host got the request")
	}
	delete(srv.clients, "client:old")

	local := addBrowserHostApp(srv, "client:local", "unix", kongproto.BrowserHostAction)
	want := kongproto.BrowserHostPageState{PageID: "page-1", URL: "https://claude.ai/", DisplayID: 7}
	seen := replyToNextPerform(t, srv, local, want, "")
	raw, e := srv.browserHostOpen(ctx, p, open)
	if e != nil {
		t.Fatalf("open: %+v", e)
	}
	var got kongproto.BrowserHostPageState
	if err := json.Unmarshal(raw.(json.RawMessage), &got); err != nil || got.PageID != want.PageID || got.DisplayID != 7 {
		t.Fatalf("open result = %s (%v)", raw, err)
	}
	ev := <-seen
	var req kongproto.BrowserHostRequest
	if ev.Action != kongproto.BrowserHostAction || json.Unmarshal(ev.Args, &req) != nil || req.Open == nil || req.Open.URL != "https://claude.ai/" {
		t.Fatalf("app got %+v", ev)
	}
	if len(remote.out.events) != 0 {
		t.Fatal("a remote app got a page request")
	}
}

func TestBrowserHostReportsClosedPage(t *testing.T) {
	srv, _ := newBrowserHostTestServer(t)
	local := addBrowserHostApp(srv, "client:local", "unix", kongproto.BrowserHostAction)

	replyToNextPerform(t, srv, local, nil, kongproto.ErrCodeBrowserHostPageGone)
	_, e := srv.browserHostState(context.Background(), pairedDesktopPrincipal("dev-ctl"), browserHostJSON(t, kongproto.BrowserHostStateInput{PageID: "page-9"}))
	if e == nil || e.Code != kongproto.ErrCodeBrowserHostPageGone || e.Status != 404 {
		t.Fatalf("closed page: %+v, want page gone", e)
	}
}

func TestClientPerformRefusesBrowserHost(t *testing.T) {
	srv, _ := newBrowserHostTestServer(t)
	local := addBrowserHostApp(srv, "client:local", "unix", kongproto.BrowserHostAction)
	srv.clients["client:local"].RemoteControl = true

	args := browserHostJSON(t, kongproto.BrowserHostRequest{Open: &kongproto.BrowserHostOpenInput{URL: "https://claude.ai/", DisplayID: 7}})
	payload := browserHostJSON(t, kongproto.ClientPerformInput{Action: kongproto.BrowserHostAction, Args: args})
	_, e := srv.handleClientPerform(context.Background(), nil, pairedDesktopPrincipal("dev-ctl"), payload)
	if e == nil || e.Code != kongproto.ErrCodeRefused {
		t.Fatalf("client.perform browser_host: %+v, want refused", e)
	}
	if len(local.out.events) != 0 {
		t.Fatal("client.perform reached the app with browser_host")
	}
}
