package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"kong/internal/agentproto"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

func startInProcessServer(t *testing.T, extraTCP bool, allowAnon bool) (*Server, daemonctl.Config, context.CancelFunc, <-chan error, <-chan struct{}) {
	t.Helper()
	cfg := daemonctl.Config{
		StateDir:       t.TempDir(),
		AllowAnonymous: allowAnon,
	}
	if extraTCP {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := ln.Addr().String()
		_ = ln.Close()
		cfg.ExtraListeners = []string{"tcp://" + addr}
	}
	resolved, err := daemonctl.ResolveConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(resolved, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	doneCh := make(chan struct{})
	go func() {
		errCh <- srv.Run(ctx)
		close(doneCh)
	}()

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		pCtx, pCancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		st, pErr := daemonctl.ProbeStatus(pCtx, resolved.SocketPath)
		pCancel()
		if pErr == nil && st.Running {
			t.Cleanup(func() {
				cancel()
				select {
				case <-doneCh:
				case <-time.After(5 * time.Second):
				}
			})
			return srv, resolved, cancel, errCh, doneCh
		}
		time.Sleep(15 * time.Millisecond)
	}
	cancel()
	t.Fatal("in-process server did not become ready")
	return nil, daemonctl.Config{}, nil, nil, nil
}

func waitCond(t *testing.T, timeout time.Duration, desc string, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out after %s waiting for %s", timeout, desc)
}

func TestTerminalRPCsStreamBootstrapAndCloseCode(t *testing.T) {
	_, cfg, _, _, _ := startInProcessServer(t, false, false)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var (
		evMu       sync.Mutex
		indexCount int
		events     []kongproto.Event
	)
	c1, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      cfg,
		ClientLabel: "term-client-1",
		OnEvent: func(ev kongrpc.SequencedEvent) {
			evMu.Lock()
			defer evMu.Unlock()
			switch ev.Type {
			case "terminal_index_changed":
				var payload struct {
					Terminals []kongproto.SessionInfo `json:"terminals"`
				}
				if json.Unmarshal(ev.Data, &payload) == nil {
					indexCount++
				}
			case "terminal_event":
				var te kongproto.Event
				if json.Unmarshal(ev.Data, &te) == nil {
					events = append(events, te)
				}
			}
		},
	})
	if err != nil {
		t.Fatalf("Connect c1: %v", err)
	}
	defer c1.Close(ctx)

	dir := t.TempDir()
	var created kongproto.SessionInfo
	if _, err := c1.Call(ctx, "terminal.create", kongproto.CreateParams{
		ProjectID: "p1",
		Cwd:       dir,
		Command:   []string{"/bin/sh"},
		Cols:      80,
		Rows:      24,
	}, &created); err != nil {
		t.Fatalf("terminal.create: %v", err)
	}
	if created.ID == "" || created.ProjectID != "p1" || created.Cwd != dir {
		t.Fatalf("unexpected created SessionInfo: %+v", created)
	}

	// Second client connecting sees created terminal in BootstrapOutput.Terminals!
	c2, boot2, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
		Config:      cfg,
		ClientLabel: "term-client-2",
	})
	if err != nil {
		t.Fatalf("Connect c2: %v", err)
	}
	defer c2.Close(ctx)
	if len(boot2.Terminals) != 1 || boot2.Terminals[0].ID != created.ID {
		t.Fatalf("expected BootstrapOutput.Terminals to include %s, got %+v", created.ID, boot2.Terminals)
	}

	var listResp struct {
		Terminals []kongproto.SessionInfo `json:"terminals"`
	}
	if _, err := c1.Call(ctx, "terminal.list", nil, &listResp); err != nil {
		t.Fatalf("terminal.list: %v", err)
	}
	if len(listResp.Terminals) != 1 || listResp.Terminals[0].ID != created.ID {
		t.Fatalf("unexpected terminal.list: %+v", listResp)
	}

	var gotInfo kongproto.SessionInfo
	if _, err := c1.Call(ctx, "terminal.get", map[string]string{"terminal_id": created.ID}, &gotInfo); err != nil {
		t.Fatalf("terminal.get: %v", err)
	}
	if gotInfo.ID != created.ID {
		t.Fatalf("unexpected terminal.get: %+v", gotInfo)
	}
	if _, err := c1.Call(ctx, "terminal.get", map[string]string{"terminal_id": "missing-id"}, &gotInfo); err == nil {
		t.Fatal("expected error for missing terminal_id")
	}

	// Attach binary WebSocket stream /api/data?terminal_id=...
	var (
		metaMu   sync.Mutex
		lastMeta kongproto.SessionInfo
	)
	stream, err := c1.DialTerminalStream(ctx, created.ID, func(si kongproto.SessionInfo) {
		metaMu.Lock()
		lastMeta = si
		metaMu.Unlock()
	})
	if err != nil {
		t.Fatalf("DialTerminalStream: %v", err)
	}
	clientTerm, err := terminal.New(terminal.Options{
		Conn:         stream,
		ResizeByConn: true,
	})
	if err != nil {
		_ = stream.Close()
		t.Fatalf("terminal.New: %v", err)
	}
	defer clientTerm.Close()
	stream.BindTerminal(clientTerm)

	// Resize via RPC and verify PTY/client update.
	var resized kongproto.SessionInfo
	if _, err := c1.Call(ctx, "terminal.resize", kongproto.ResizeParams{
		TerminalID: created.ID,
		Cols:       110,
		Rows:       32,
		CellWidth:  8,
		CellHeight: 16,
	}, &resized); err != nil {
		t.Fatalf("terminal.resize: %v", err)
	}
	if resized.Cols != 110 || resized.Rows != 32 {
		t.Fatalf("unexpected resized info: %+v", resized)
	}
	waitCond(t, 4*time.Second, "clientTerm resized to 110x32", func() bool {
		c, r := clientTerm.Size()
		return c == 110 && r == 32
	})

	if _, err := stream.Write([]byte("stty size; printf '\\033]2;kongd-title\\007\\007ws-live-ok\\n'\r")); err != nil {
		t.Fatalf("stream.Write: %v", err)
	}
	waitCond(t, 4*time.Second, "ws-live-ok and stty size output", func() bool {
		txt := clientTerm.Text()
		return strings.Contains(txt, "32 110") && strings.Contains(txt, "ws-live-ok")
	})

	waitCond(t, 3*time.Second, "terminal_event title & bell", func() bool {
		evMu.Lock()
		defer evMu.Unlock()
		var tOK, bOK bool
		for _, e := range events {
			if e.TerminalID == created.ID && e.Kind == "title" && e.Title == "kongd-title" {
				tOK = true
			}
			if e.TerminalID == created.ID && e.Kind == "bell" {
				bOK = true
			}
		}
		return tOK && bOK
	})

	var clearResp struct {
		Cleared bool `json:"cleared"`
	}
	if _, err := c1.Call(ctx, "terminal.clear", map[string]string{"terminal_id": created.ID}, &clearResp); err != nil || !clearResp.Cleared {
		t.Fatalf("terminal.clear: resp=%+v err=%v", clearResp, err)
	}
	waitCond(t, 3*time.Second, "ws-live-ok cleared", func() bool {
		return !strings.Contains(clientTerm.Text(), "ws-live-ok")
	})

	// Exit & restart over existing stream.
	if _, err := stream.Write([]byte("exit 9\r")); err != nil {
		t.Fatal(err)
	}
	waitCond(t, 4*time.Second, "terminal_event exited code 9", func() bool {
		evMu.Lock()
		defer evMu.Unlock()
		for _, e := range events {
			if e.TerminalID == created.ID && e.Kind == "exited" && e.ExitCode == 9 {
				return true
			}
		}
		return false
	})

	var restarted kongproto.SessionInfo
	if _, err := c1.Call(ctx, "terminal.restart", kongproto.RestartParams{
		TerminalID: created.ID,
		Command:    []string{"/bin/sh", "-c", "echo restarted-ws-ok; sleep 5"},
	}, &restarted); err != nil {
		t.Fatalf("terminal.restart: %v", err)
	}
	if restarted.Exited {
		t.Fatalf("expected restarted Exited=false, got %+v", restarted)
	}
	waitCond(t, 4*time.Second, "restarted-ws-ok visible", func() bool {
		return strings.Contains(clientTerm.Text(), "restarted-ws-ok")
	})

	metaMu.Lock()
	gotMetaID := lastMeta.ID
	metaMu.Unlock()
	if gotMetaID != created.ID {
		t.Fatalf("expected onMeta ID=%s, got %q", created.ID, gotMetaID)
	}

	// Open a raw second stream and verify closing terminal sends WSCloseBlockClosed (4000).
	wsRaw, err := kongrpc.DialWebSocketWithOptions(ctx, c1.DialRaw, "/api/data?terminal_id="+created.ID, kongrpc.WsDialOptions{Host: "localhost", Subprotocol: kongproto.TerminalDataSubprotocol})
	if err != nil {
		t.Fatalf("dial raw data WS: %v", err)
	}
	defer wsRaw.ForceClose()

	var closeResp struct {
		Closed bool `json:"closed"`
	}
	if _, err := c1.Call(ctx, "terminal.close", map[string]string{"terminal_id": created.ID}, &closeResp); err != nil || !closeResp.Closed {
		t.Fatalf("terminal.close: resp=%+v err=%v", closeResp, err)
	}

	readErrCh := make(chan error, 1)
	go func() {
		for {
			_, _, rErr := wsRaw.ReadMessage()
			if rErr != nil {
				readErrCh <- rErr
				return
			}
		}
	}()
	select {
	case rErr := <-readErrCh:
		var wsErr *kongrpc.WSCloseError
		if !errors.As(rErr, &wsErr) || wsErr.Code != kongproto.WSCloseBlockClosed {
			t.Fatalf("expected WSCloseBlockClosed (4000), got %v", rErr)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for WSCloseBlockClosed on terminal.close")
	}

	evMu.Lock()
	idxTotal := indexCount
	evMu.Unlock()
	if idxTotal < 2 {
		t.Fatalf("expected terminal_index_changed broadcasts, got %d", idxTotal)
	}
}

func TestDataWSAdmissionAndTeardown(t *testing.T) {
	srv, cfg, cancelSrv, errCh, _ := startInProcessServer(t, false, false)

	// Anonymous TCP principal must be rejected with 403 on /api/data just like /api/control.
	req := httptest.NewRequest(http.MethodGet, "/api/data?terminal_id=t1", nil)
	req = req.WithContext(context.WithValue(req.Context(), ctxKeyPrincipal{}, kongproto.Principal{
		Kind:      "anonymous",
		Transport: "tcp",
		Display:   "127.0.0.1:1234",
	}))
	rec := httptest.NewRecorder()
	srv.handleDataWS(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unauthorized /api/data, got %d", rec.Code)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{Config: cfg, ClientLabel: "teardown-test"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)

	var created kongproto.SessionInfo
	if _, err := c.Call(ctx, "terminal.create", kongproto.CreateParams{
		Cwd:     t.TempDir(),
		Command: []string{"/bin/sh", "-c", "sleep 30"},
	}, &created); err != nil {
		t.Fatalf("terminal.create: %v", err)
	}

	// Trigger Server.Run teardown and ensure srv.terms.Close() exits cleanly without hanging.
	cancelSrv()
	select {
	case runErr := <-errCh:
		if runErr != nil {
			t.Fatalf("Server.Run teardown error: %v", runErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Server.Run hung during teardown with active terminal")
	}
}

func TestDialMissingTerminalReturnsBlockClosed(t *testing.T) {
	_, cfg, _, _, _ := startInProcessServer(t, false, false)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	c, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{Config: cfg, ClientLabel: "missing-term"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)

	stream, err := c.DialTerminalStream(ctx, "does-not-exist", nil)
	if err != nil {
		t.Fatalf("DialTerminalStream handshake: %v", err)
	}
	defer stream.Close()

	buf := make([]byte, 64)
	_, rErr := stream.Read(buf)
	var wsErr *kongrpc.WSCloseError
	if !errors.As(rErr, &wsErr) || wsErr.Code != kongproto.WSCloseBlockClosed {
		t.Fatalf("expected WSCloseBlockClosed (4000) for missing terminal, got %v", rErr)
	}
}

func TestTerminalBindSessionBootstrapSettleAndArchiveCleanup(t *testing.T) {
	_, cfg, _, _, _ := startInProcessServer(t, false, false)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	c1, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{Config: cfg, ClientLabel: "term-bind-1"})
	if err != nil {
		t.Fatalf("Connect c1: %v", err)
	}
	defer c1.Close(ctx)

	dir1 := t.TempDir()
	dir2 := t.TempDir()
	var proj1Resp, proj2Resp struct {
		Project agentproto.Project `json:"project"`
	}
	if _, err := c1.Call(ctx, "agent.project.add", map[string]any{"name": "P1", "root_path": dir1}, &proj1Resp); err != nil {
		t.Fatalf("add P1: %v", err)
	}
	if _, err := c1.Call(ctx, "agent.project.add", map[string]any{"name": "P2", "root_path": dir2}, &proj2Resp); err != nil {
		t.Fatalf("add P2: %v", err)
	}

	createSess := func(projID, title string) string {
		var resp struct {
			Session agentproto.Session `json:"session"`
		}
		if _, callErr := c1.Call(ctx, "agent.session.create", map[string]any{"project_id": projID, "title": title}, &resp); callErr != nil {
			t.Fatalf("create session %s: %v", title, callErr)
		}
		return resp.Session.ID
	}
	sessA := createSess(proj1Resp.Project.ID, "Sess A")
	sessB := createSess(proj1Resp.Project.ID, "Sess B")
	sessC := createSess(proj2Resp.Project.ID, "Sess C")

	var termA, termB, termC kongproto.SessionInfo
	if _, err := c1.Call(ctx, "terminal.create", kongproto.CreateParams{
		ProjectID:      proj1Resp.Project.ID,
		AgentSessionID: sessA,
		Cwd:            dir1,
		Command:        []string{"/bin/sh", "-c", "sleep 20"},
	}, &termA); err != nil {
		t.Fatalf("create termA: %v", err)
	}
	if _, err := c1.Call(ctx, "terminal.create", kongproto.CreateParams{
		ProjectID: proj1Resp.Project.ID,
		Cwd:       dir1,
		Command:   []string{"/bin/sh", "-c", "sleep 20"},
	}, &termB); err != nil {
		t.Fatalf("create termB: %v", err)
	}
	var boundB kongproto.SessionInfo
	if _, err := c1.Call(ctx, "terminal.bind_session", map[string]any{
		"terminal_id": termB.ID,
		"session_id":  sessB,
	}, &boundB); err != nil || boundB.AgentSessionID != sessB {
		t.Fatalf("terminal.bind_session B: info=%+v err=%v", boundB, err)
	}
	if _, err := c1.Call(ctx, "terminal.create", kongproto.CreateParams{
		ProjectID:      proj2Resp.Project.ID,
		AgentSessionID: sessC,
		Cwd:            dir2,
		Command:        []string{"/bin/sh", "-c", "sleep 20"},
	}, &termC); err != nil {
		t.Fatalf("create termC: %v", err)
	}

	c2, boot2, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{Config: cfg, ClientLabel: "term-bind-2"})
	if err != nil {
		t.Fatalf("Connect c2: %v", err)
	}
	defer c2.Close(ctx)
	byID := make(map[string]kongproto.SessionInfo, len(boot2.Terminals))
	for _, ti := range boot2.Terminals {
		byID[ti.ID] = ti
	}
	if byID[termA.ID].AgentSessionID != sessA || byID[termB.ID].AgentSessionID != sessB || byID[termC.ID].AgentSessionID != sessC {
		t.Fatalf("BootstrapOutput.Terminals did not preserve AgentSessionID: %+v", boot2.Terminals)
	}

	// Settling sessA preserves its bound terminal.
	if _, err := c1.Call(ctx, "agent.session.settle", map[string]any{"session_id": sessA, "settled": true}, nil); err != nil {
		t.Fatalf("agent.session.settle: %v", err)
	}
	var gotA kongproto.SessionInfo
	if _, err := c1.Call(ctx, "terminal.get", map[string]string{"terminal_id": termA.ID}, &gotA); err != nil {
		t.Fatalf("expected termA alive after settle: %v", err)
	}

	// Archiving sessA closes termA while keeping termB and termC alive.
	if _, err := c1.Call(ctx, "agent.session.archive", map[string]any{"session_id": sessA}, nil); err != nil {
		t.Fatalf("agent.session.archive: %v", err)
	}
	if _, err := c1.Call(ctx, "terminal.get", map[string]string{"terminal_id": termA.ID}, &gotA); err == nil {
		t.Fatalf("expected termA closed after agent.session.archive")
	}
	if _, err := c1.Call(ctx, "terminal.get", map[string]string{"terminal_id": termB.ID}, &gotA); err != nil {
		t.Fatalf("expected termB still alive after archiving sessA: %v", err)
	}

	// Removing proj1 closes termB while keeping termC alive.
	if _, err := c1.Call(ctx, "agent.project.remove", map[string]any{"project_id": proj1Resp.Project.ID}, nil); err != nil {
		t.Fatalf("agent.project.remove: %v", err)
	}
	if _, err := c1.Call(ctx, "terminal.get", map[string]string{"terminal_id": termB.ID}, &gotA); err == nil {
		t.Fatalf("expected termB closed after agent.project.remove")
	}
	if _, err := c1.Call(ctx, "terminal.get", map[string]string{"terminal_id": termC.ID}, &gotA); err != nil {
		t.Fatalf("expected termC still alive after removing proj1: %v", err)
	}
}
