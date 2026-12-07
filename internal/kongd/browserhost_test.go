//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"testing"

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
	return kongproto.Principal{Kind: "paired_bearer", Admission: kongproto.AdmissionPairedBearer, Transport: "tsnet", Path: "tailscale", PairedClientID: deviceID}
}

func addBrowserHostApp(srv *Server, id, transport string, actions ...string) *controlConn {
	conn := &controlConn{outCh: make(chan []byte, 8)}
	srv.clients[id] = &clientState{
		ID:         id,
		Info:       &kongproto.ClientSelfInfo{Label: id, Kind: "app", Actions: actions},
		Principal:  kongproto.Principal{Transport: transport, Kind: "peer"},
		ActiveConn: conn,
	}
	return conn
}

// replyToNextPerform answers the next reverse RPC queued on conn with result
// or errText, and reports the request it saw.
func replyToNextPerform(t *testing.T, srv *Server, conn *controlConn, result any, errText string) <-chan kongproto.ClientPerformEvent {
	t.Helper()
	seen := make(chan kongproto.ClientPerformEvent, 1)
	go func() {
		raw := <-conn.outCh
		var env kongproto.EventMessage
		var ev kongproto.ClientPerformEvent
		if json.Unmarshal(raw, &env) != nil || json.Unmarshal(env.Payload.Payload, &ev) != nil {
			close(seen)
			return
		}
		seen <- ev
		out, _ := json.Marshal(result)
		_, _ = srv.handleClientReply(conn, mustJSON(t, kongproto.ClientReplyInput{RequestID: ev.RequestID, Result: out, Error: errText}))
	}()
	return seen
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestBrowserHostRequiresDesktopControl(t *testing.T) {
	srv, env := newBrowserHostTestServer(t)
	env.addDevice("dev-view", "Viewer", true, false)
	local := addBrowserHostApp(srv, "client:local", "unix", kongproto.BrowserHostAction)

	payload := mustJSON(t, kongproto.BrowserHostOpenInput{URL: "https://claude.ai/", DisplayID: 7})
	_, apiErr := srv.browserHostOpen(context.Background(), pairedDesktopPrincipal("dev-view"), payload)
	if apiErr == nil || apiErr.Code != kongproto.ErrCodeRemoteDisabled {
		t.Fatalf("view-only device opened a page: %+v", apiErr)
	}
	_, apiErr = srv.browserHostOpen(context.Background(), pairedDesktopPrincipal("stranger"), payload)
	if apiErr == nil || apiErr.Code != kongproto.ErrCodeDesktopIdentityRequired {
		t.Fatalf("unpaired device opened a page: %+v", apiErr)
	}
	if len(local.outCh) != 0 {
		t.Fatalf("refused requests reached the app: %d", len(local.outCh))
	}
}

func TestBrowserHostRejectsBadInputBeforeRelay(t *testing.T) {
	srv, env := newBrowserHostTestServer(t)
	env.addDevice("dev-ctl", "Controller", true, true)
	local := addBrowserHostApp(srv, "client:local", "unix", kongproto.BrowserHostAction)
	p := pairedDesktopPrincipal("dev-ctl")
	ctx := context.Background()

	for name, call := range map[string]func() *kongproto.APIError{
		"file url": func() *kongproto.APIError {
			_, e := srv.browserHostOpen(ctx, p, mustJSON(t, kongproto.BrowserHostOpenInput{URL: "file:///etc/passwd", DisplayID: 7}))
			return e
		},
		"no display": func() *kongproto.APIError {
			_, e := srv.browserHostOpen(ctx, p, mustJSON(t, kongproto.BrowserHostOpenInput{URL: "https://claude.ai/"}))
			return e
		},
		"javascript navigate": func() *kongproto.APIError {
			_, e := srv.browserHostCommand(ctx, p, mustJSON(t, kongproto.BrowserHostCommandInput{PageID: "page-1", Command: kongproto.BrowserHostCmdNavigate, URL: "javascript:alert(1)"}))
			return e
		},
		"unknown command": func() *kongproto.APIError {
			_, e := srv.browserHostCommand(ctx, p, mustJSON(t, kongproto.BrowserHostCommandInput{PageID: "page-1", Command: "eval"}))
			return e
		},
		"no page": func() *kongproto.APIError {
			_, e := srv.browserHostState(ctx, p, mustJSON(t, kongproto.BrowserHostStateInput{}))
			return e
		},
	} {
		if e := call(); e == nil || e.Status != 400 {
			t.Errorf("%s: got %+v, want 400", name, e)
		}
	}
	if len(local.outCh) != 0 {
		t.Fatalf("bad requests reached the app: %d", len(local.outCh))
	}
}

func TestBrowserHostRelaysOnlyToLocalApp(t *testing.T) {
	srv, env := newBrowserHostTestServer(t)
	env.addDevice("dev-ctl", "Controller", true, true)
	p := pairedDesktopPrincipal("dev-ctl")
	ctx := context.Background()
	open := mustJSON(t, kongproto.BrowserHostOpenInput{URL: "https://claude.ai/", DisplayID: 7})

	remote := addBrowserHostApp(srv, "client:remote", "p2p", kongproto.BrowserHostAction)
	if _, e := srv.browserHostOpen(ctx, p, open); e == nil || e.Code != kongproto.ErrCodeBrowserHostAppUnavailable {
		t.Fatalf("with only a remote app: %+v, want app unavailable", e)
	}

	old := addBrowserHostApp(srv, "client:old", "unix")
	if _, e := srv.browserHostOpen(ctx, p, open); e == nil || e.Code != kongproto.ErrCodeBrowserHostAppOutdated {
		t.Fatalf("with an app that cannot host pages: %+v, want outdated", e)
	}
	if len(old.outCh) != 0 {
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
	if len(remote.outCh) != 0 {
		t.Fatal("a remote app got a page request")
	}
}

func TestBrowserHostReportsClosedPage(t *testing.T) {
	srv, env := newBrowserHostTestServer(t)
	env.addDevice("dev-ctl", "Controller", true, true)
	local := addBrowserHostApp(srv, "client:local", "unix", kongproto.BrowserHostAction)

	replyToNextPerform(t, srv, local, nil, kongproto.ErrCodeBrowserHostPageGone)
	_, e := srv.browserHostState(context.Background(), pairedDesktopPrincipal("dev-ctl"), mustJSON(t, kongproto.BrowserHostStateInput{PageID: "page-9"}))
	if e == nil || e.Code != kongproto.ErrCodeBrowserHostPageGone || e.Status != 404 {
		t.Fatalf("closed page: %+v, want page gone", e)
	}
}

func TestClientPerformRefusesBrowserHost(t *testing.T) {
	srv, _ := newBrowserHostTestServer(t)
	local := addBrowserHostApp(srv, "client:local", "unix", kongproto.BrowserHostAction)
	srv.clients["client:local"].RemoteControl = true

	args := mustJSON(t, kongproto.BrowserHostRequest{Open: &kongproto.BrowserHostOpenInput{URL: "https://claude.ai/", DisplayID: 7}})
	payload := mustJSON(t, kongproto.ClientPerformInput{Action: kongproto.BrowserHostAction, Args: args})
	_, e := srv.handleClientPerform(context.Background(), nil, pairedDesktopPrincipal("dev-ctl"), payload)
	if e == nil || e.Code != kongproto.ErrCodeRefused {
		t.Fatalf("client.perform browser_host: %+v, want refused", e)
	}
	if len(local.outCh) != 0 {
		t.Fatal("client.perform reached the app with browser_host")
	}
}
