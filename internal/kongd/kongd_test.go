package kongd

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == "server" && os.Args[2] == "run" {
		fs := flag.NewFlagSet("server run", flag.ContinueOnError)
		listen := fs.String("listen", "", "")
		stateDir := fs.String("state-dir", "", "")
		exitEmpty := fs.Bool("exit-empty", false, "")
		allowAnon := fs.Bool("allow-anonymous", false, "")
		var extra multiFlag
		fs.Var(&extra, "extra-listen", "")
		_ = fs.Parse(os.Args[3:])

		sockPath, _ := ParseUnixEndpoint(*listen)
		srv, err := NewServer(Config{
			StateDir:       *stateDir,
			SocketPath:     sockPath,
			Endpoint:       *listen,
			ExtraListeners: extra,
			AllowAnonymous: *allowAnon,
			ExitEmpty:      *exitEmpty,
		}, log.New(io.Discard, "", 0))
		if err != nil {
			os.Exit(2)
		}
		if err := srv.Run(context.Background()); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	// Every endpoint on one desktop shares the graphical-session control
	// lock. Tests run many isolated StateDirs, so give the whole test process
	// its own lock directory instead of contending with the daily Kong.
	if strings.TrimSpace(os.Getenv(EnvRemoteHostLockDir)) == "" {
		lockDir, err := os.MkdirTemp("", "kong-remotehost-lock-test-")
		if err == nil {
			_ = os.Setenv(EnvRemoteHostLockDir, lockDir)
			code := m.Run()
			_ = os.RemoveAll(lockDir)
			os.Exit(code)
		}
	}
	os.Exit(m.Run())
}

func startTestDaemon(t *testing.T, stateDir string) Config {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := ResolveConfig(Config{
		StateDir:   stateDir,
		Executable: exe,
		DetachMode: "setsid",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		_ = Stop(ctx, resolved, StopOptions{})
	})
	return resolved
}

func TestDaemonAdoptionAndSharedStateSync(t *testing.T) {
	resolved := startTestDaemon(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// 1. Client 1 starts daemon via kong.control.v1 WebSocket + server.bootstrap.
	c1, boot1, err := Connect(ctx, ClientOptions{
		Config:      resolved,
		ClientLabel: "client-1",
		AutoStart:   true,
	})
	if err != nil {
		t.Fatalf("connect 1: %v", err)
	}
	if boot1.ServerStatus.PID == os.Getpid() {
		t.Fatalf("expected detached PID, got test PID %d", os.Getpid())
	}
	if boot1.ServerStatus.You == nil || boot1.ServerStatus.You.Kind != "peer" {
		t.Fatalf("expected kernel peer Principal on unix socket, got %+v", boot1.ServerStatus.You)
	}

	// Patch shared server state via state.patch.
	var patched StateSnapshot
	if _, err := c1.Call(ctx, "state.patch", map[string]any{
		"patch": map[string]any{"ping_count": 2, "section": "workspace"},
	}, &patched); err != nil {
		t.Fatalf("state.patch: %v", err)
	}
	if patched.Revision != 2 {
		t.Fatalf("expected state revision 2, got %d", patched.Revision)
	}

	// 2. Client 1 closes cleanly (1000). Daemon stays alive; Start() adopts it.
	c1.Close(ctx)
	startRes, err := Start(ctx, resolved)
	if err != nil || !startRes.Adopted || startRes.Started {
		t.Fatalf("expected idempotent adoption, got %+v err=%v", startRes, err)
	}

	// 3. Client 2 connects to the adopted daemon and sees the live shared state.
	c2, boot2, err := Connect(ctx, ClientOptions{
		Config:      resolved,
		ClientLabel: "client-2",
		AutoStart:   false,
	})
	if err != nil {
		t.Fatalf("connect 2: %v", err)
	}
	defer c2.Close(ctx)

	if boot2.ServerStatus.InstanceID != boot1.ServerStatus.InstanceID {
		t.Fatal("expected adopted instance_id to match")
	}
	if v, _ := boot2.State.Data["ping_count"].(float64); int(v) != 2 {
		t.Fatalf("expected ping_count=2 on adopted daemon, got %+v", boot2.State.Data)
	}
}

func TestReconnectTokenCausalSeqAndReverseRPC(t *testing.T) {
	resolved := startTestDaemon(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	var events []SequencedEvent
	c1, boot1, err := Connect(ctx, ClientOptions{
		Config:      resolved,
		ClientLabel: "ui-app",
		ClientKind:  "app",
		Actions:     []string{"toggle_sidebar"},
		AutoStart:   true,
		OnEvent: func(ev SequencedEvent) {
			events = append(events, ev)
		},
		OnPerform: func(_ context.Context, action string, args json.RawMessage) (any, error) {
			if action == "toggle_sidebar" {
				return map[string]any{"collapsed": true, "echo": string(args)}, nil
			}
			return nil, fmt.Errorf("unsupported action %s", action)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c1.Close(ctx)

	// Simulate abnormal transport drop (no 1000 close frame) and resume with reconnect_token.
	c1.SimulateAbnormalDrop()
	time.Sleep(40 * time.Millisecond)

	bootResumed, err := c1.Reconnect(ctx)
	if err != nil {
		t.Fatalf("reconnect failed: %v", err)
	}
	cid, _, resumed, _ := c1.Info()
	if !resumed || cid != boot1.ClientID || bootResumed.ClientID != boot1.ClientID {
		t.Fatalf("expected resumed client %s, got cid=%s resumed=%v", boot1.ClientID, cid, resumed)
	}

	// Second CLI client invokes Reverse RPC `client.perform` on c1!
	c2, err := ConnectControl(ctx, ClientOptions{
		Config:      resolved,
		ClientLabel: "cli-caller",
		ClientKind:  "cli",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c2.Close(ctx)

	var perfRes struct {
		Collapsed bool `json:"collapsed"`
	}
	seq, err := c2.Call(ctx, "client.perform", ClientPerformInput{
		ClientID: boot1.ClientID,
		Action:   "toggle_sidebar",
		Args:     json.RawMessage(`{"source":"cli"}`),
	}, &perfRes)
	if err != nil {
		t.Fatalf("reverse RPC client.perform failed: %v", err)
	}
	if !perfRes.Collapsed {
		t.Fatalf("unexpected reverse RPC result: %+v (seq=%d)", perfRes, seq)
	}

	if err := Stop(ctx, resolved, StopOptions{IfIdle: true}); err == nil {
		t.Fatal("expected Stop(if_idle=true) to refuse while clients are connected")
	}
}

func TestGoMethodRegistryAndMoeJSPluginsAndScripting(t *testing.T) {
	stateDir := t.TempDir()
	pluginsDir := filepath.Join(stateDir, "plugins")
	if err := os.MkdirAll(pluginsDir, 0700); err != nil {
		t.Fatal(err)
	}

	// 1. Write a helper TypeScript module + a TypeScript plugin using MoeForge/moejs!
	helperTS := `
export function formatItem(prefix: string, title: string): string {
	return prefix + ": " + title.trim();
}
`
	pluginTS := `
import { formatItem } from "./_helper.ts";

interface TodoState {
	items: string[];
	hash?: string;
}

export const manifest = {
	name: "com.kong.todo",
	description: "Sandboxed TypeScript Plugin powered by MoeForge/moejs",
	timeout_ms: 80,
	methods: {
		add: "Add a todo item",
		list: "List todo items",
		infinite: "Test timeout interruption",
	},
	events: ["todo_added"],
};

export function init(): TodoState {
	return { items: [formatItem("TASK", "Initial item")] };
}

export function call(ctx: { method: string }, args: { title?: string }, state: TodoState) {
	if (ctx.method === "add") {
		if (!args?.title) {
			throw new Error("bad_request: title is required");
		}
		const formatted = formatItem("TASK", args.title);
		const nextItems = [...state.items, formatted];
		const nextState: TodoState = {
			items: nextItems,
			hash: kong.sha256(formatted).slice(0, 8),
		};
		return {
			result: { count: nextItems.length, latest: formatted, hash: nextState.hash },
			state: nextState,
			events: [{ name: "todo_added", payload: { count: nextItems.length, latest: formatted } }],
		};
	}
	if (ctx.method === "list") {
		return { result: state };
	}
	if (ctx.method === "infinite") {
		for (;;) {}
	}
	throw new Error("unknown");
}
`
	if err := os.WriteFile(filepath.Join(pluginsDir, "_helper.ts"), []byte(helperTS), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pluginsDir, "todo.plugin.ts"), []byte(pluginTS), 0600); err != nil {
		t.Fatal(err)
	}

	// 2. Write a server-level `init.ts` configuration script binding keys & custom actions via moejs!
	initTS := `
kong.action.register("custom.add_todo", (_ctx: any, args: { title?: string }) => {
	return kong.call("com.kong.todo.add", { title: args?.title ?? "From Keymap" });
});

kong.keymap.set("ctrl+shift+t", "custom.add_todo");
`
	if err := os.WriteFile(filepath.Join(stateDir, "init.ts"), []byte(initTS), 0600); err != nil {
		t.Fatal(err)
	}

	// Start in-process server with custom Go RegisterMethod + file-loaded moejs plugins!
	cfg, err := ResolveConfig(Config{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(cfg, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	srv.RegisterMethod("go.echo", "Native Go demo RPC method", false, func(_ context.Context, _ Principal, raw json.RawMessage) (any, *APIError) {
		var in map[string]any
		_ = json.Unmarshal(raw, &in)
		return map[string]any{"echo": in, "runtime": "go"}, nil
	})

	srvCtx, srvCancel := context.WithCancel(context.Background())
	defer srvCancel()
	srvDone := make(chan error, 1)
	go func() { srvDone <- srv.Run(srvCtx) }()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if st, pErr := ProbeStatus(srvCtx, cfg.SocketPath); pErr == nil && st.Running {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	eventCh := make(chan SequencedEvent, 16)
	c, boot, err := Connect(ctx, ClientOptions{
		Config:      cfg,
		ClientLabel: "moejs-tester",
		AutoStart:   false,
		OnEvent: func(ev SequencedEvent) {
			if ev.Type == "plugin_event" {
				select {
				case eventCh <- ev:
				default:
				}
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(ctx)

	// Verify both `go.host` and `com.kong.todo` appear in plugins!
	foundGo, foundTS := false, false
	for _, pl := range boot.Plugins {
		if pl.Name == "go.host" && pl.Runtime == "go" {
			foundGo = true
		}
		if pl.Name == "com.kong.todo" && pl.Runtime == "moejs" {
			foundTS = true
		}
	}
	if !foundGo || !foundTS {
		t.Fatalf("expected both go.host and com.kong.todo plugins, got %+v", boot.Plugins)
	}

	// Call native Go method!
	var echoOut struct {
		Runtime string `json:"runtime"`
	}
	if _, err := c.Call(ctx, "go.echo", map[string]any{"hello": "kong"}, &echoOut); err != nil || echoOut.Runtime != "go" {
		t.Fatalf("go.echo failed: %+v err=%v", echoOut, err)
	}

	// Trigger server `init.ts` keybinding `ctrl+shift+t` via `client.key` -> invokes `com.kong.todo.add`!
	var keyOut struct {
		Count  int    `json:"count"`
		Latest string `json:"latest"`
		Hash   string `json:"hash"`
	}
	if _, err := c.Call(ctx, "client.key", map[string]any{"key": "ctrl+shift+t"}, &keyOut); err != nil {
		t.Fatalf("client.key ctrl+shift+t failed: %v", err)
	}
	if keyOut.Count != 2 || keyOut.Latest != "TASK: From Keymap" || len(keyOut.Hash) != 8 {
		t.Fatalf("unexpected moejs plugin key result: %+v", keyOut)
	}

	select {
	case ev := <-eventCh:
		if !strings.Contains(string(ev.Data), "todo_added") {
			t.Fatalf("unexpected plugin_event payload: %s", string(ev.Data))
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for todo_added plugin_event from moejs plugin")
	}

	// Verify infinite loop inside moejs plugin is interrupted on the server side with 504 timeout!
	_, loopErr := c.CallRaw(ctx, "com.kong.todo.infinite", nil)
	apiTimeoutErr, ok := loopErr.(*APIError)
	if !ok || apiTimeoutErr.Code != ErrCodeTimeout || apiTimeoutErr.Status != 504 {
		t.Fatalf("expected server-side 504 timeout error on infinite loop, got %v", loopErr)
	}

	// Load per-client TypeScript via `client.set_script` (including syntax diagnostic test).
	var badDiagOut SetScriptOutput
	if _, err := c.Call(ctx, "client.set_script", SetScriptInput{
		Scripts: []ScriptSource{{Name: "broken.ts", Source: "const x: number = ;"}},
	}, &badDiagOut); err != nil {
		t.Fatalf("client.set_script diagnostic call failed: %v", err)
	}
	if len(badDiagOut.Diagnostics) == 0 || !strings.HasPrefix(badDiagOut.Diagnostics[0].Source, "broken.ts:") {
		t.Fatalf("expected file:line diagnostic for broken.ts, got %+v", badDiagOut)
	}

	var goodScriptOut SetScriptOutput
	if _, err := c.Call(ctx, "client.set_script", SetScriptInput{
		Scripts: []ScriptSource{{
			Name: "client-keys.ts",
			Source: `
				kong.keymap.set("alt+l", () => kong.call("com.kong.todo.list", {}));
			`,
		}},
	}, &goodScriptOut); err != nil {
		t.Fatal(err)
	}
	if len(goodScriptOut.Bindings) != 1 || goodScriptOut.Bindings[0] != "alt+l" {
		t.Fatalf("expected alt+l binding, got %+v", goodScriptOut)
	}

	var keyCallOut struct {
		Handled bool   `json:"handled"`
		Source  string `json:"source"`
		Result  struct {
			Items []string `json:"items"`
		} `json:"result"`
	}
	if _, err := c.Call(ctx, "client.key", map[string]any{"key": "alt+l"}, &keyCallOut); err != nil {
		t.Fatalf("client.key alt+l: %v", err)
	}
	if !keyCallOut.Handled || keyCallOut.Source != "client" || len(keyCallOut.Result.Items) != 2 {
		t.Fatalf("unexpected client moejs key result: %+v", keyCallOut)
	}

	srvCancel()
	<-srvDone
}

func TestDetachedChildSurvivesSpawningClientProcessExit(t *testing.T) {
	if os.Getenv("KONG_TEST_SPAWN_HELPER") == "1" {
		cfg := Config{
			StateDir:   os.Getenv("KONG_STATE_DIR"),
			Executable: os.Args[0],
			DetachMode: "setsid",
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		c, _, err := Connect(ctx, ClientOptions{Config: cfg, ClientLabel: "spawner", AutoStart: true})
		if err != nil {
			fmt.Fprintf(os.Stderr, "helper connect failed: %v\n", err)
			os.Exit(2)
		}
		_, _ = c.CallRaw(ctx, "state.patch", map[string]any{
			"patch": map[string]any{"survived": true},
		})
		c.Close(ctx)
		os.Exit(0)
	}

	stateDir := t.TempDir()
	resolved := startTestDaemon(t, stateDir)
	exe, _ := os.Executable()

	cmd := exec.Command(exe, "-test.run=^TestDetachedChildSurvivesSpawningClientProcessExit$")
	cmd.Env = append(os.Environ(), "KONG_TEST_SPAWN_HELPER=1", "KONG_STATE_DIR="+stateDir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("helper failed: %v\n%s", err, string(out))
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, boot, err := Connect(ctx, ClientOptions{
		Config:      resolved,
		ClientLabel: "next-client",
		AutoStart:   false,
	})
	if err != nil {
		t.Fatalf("next client connect failed: %v", err)
	}
	defer c.Close(ctx)
	if survived, _ := boot.State.Data["survived"].(bool); !survived {
		t.Fatalf("expected survived=true after spawner exited, got %+v", boot.State.Data)
	}
}

func TestBidirectionalCompatTranslator(t *testing.T) {
	resolved := startTestDaemon(t, t.TempDir())
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// 1. Connect an older revision-0 client against the revision-1 server.
	rev0 := 0
	cOld, err := ConnectControl(ctx, ClientOptions{
		Config:      resolved,
		ClientLabel: "legacy-rev0-client",
		APIRevision: &rev0,
		AutoStart:   true,
	})
	if err != nil {
		t.Fatalf("rev0 connect failed: %v", err)
	}
	defer cOld.Close(ctx)

	if cOld.NegotiatedRevision() != 0 {
		t.Fatalf("expected negotiated revision 0, got %d", cOld.NegotiatedRevision())
	}

	// Request Upgrade: rev 0 omits `merge` in state.patch -> upgraded to merge:true automatically!
	if _, err := cOld.CallRaw(ctx, "state.patch", map[string]any{
		"patch": map[string]any{"legacy_key": "ok"},
	}); err != nil {
		t.Fatalf("rev0 state.patch upgrade failed: %v", err)
	}

	// Response Downgrade: rev 0 response must have `listeners` stripped from server.bootstrap / server.status!
	rawBoot, err := cOld.CallRaw(ctx, "server.bootstrap", nil)
	if err != nil {
		t.Fatalf("rev0 server.bootstrap failed: %v", err)
	}
	if strings.Contains(string(rawBoot), `"listeners"`) {
		t.Fatalf("expected DowngradeResponse to strip listeners for rev0 client, got %s", string(rawBoot))
	}

	// Calling a method that requires rev >= 1 (`plugin.reload`) must return `revision_too_low` (400)!
	_, reloadErr := cOld.CallRaw(ctx, "plugin.reload", nil)
	apiErr, ok := reloadErr.(*APIError)
	if !ok || apiErr.Code != ErrCodeRevisionTooLow || apiErr.Status != 400 {
		t.Fatalf("expected revision_too_low (400) for rev0 client calling plugin.reload, got %v", reloadErr)
	}

	// 2. A modern rev-1 client sees `listeners` in `server.status` and can call `plugin.reload`.
	cNew, err := ConnectControl(ctx, ClientOptions{
		Config:      resolved,
		ClientLabel: "modern-rev1-client",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer cNew.Close(ctx)
	if cNew.NegotiatedRevision() != CurrentAPIRevision {
		t.Fatalf("expected negotiated revision %d, got %d", CurrentAPIRevision, cNew.NegotiatedRevision())
	}
	rawStatus, err := cNew.CallRaw(ctx, "server.status", nil)
	if err != nil || !strings.Contains(string(rawStatus), `"listeners"`) {
		t.Fatalf("expected listeners on rev1 server.status, got %s err=%v", string(rawStatus), err)
	}
	if _, err := cNew.CallRaw(ctx, "plugin.reload", nil); err != nil {
		t.Fatalf("rev1 plugin.reload failed: %v", err)
	}

	// 3. A future client requiring api_min_revision: 99 must be rejected on handshake (1008).
	min99 := 99
	rev99 := 99
	if _, err := ConnectControl(ctx, ClientOptions{
		Config:         resolved,
		APIRevision:    &rev99,
		APIMinRevision: &min99,
	}); err == nil {
		t.Fatal("expected handshake failure when client api_min_revision exceeds server")
	}
}

func TestControlConnEventStreamDoesNotLeakBacklogBytes(t *testing.T) {
	stateDir, err := os.MkdirTemp("", "kong-backlog-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(stateDir) })

	resolved, err := ResolveConfig(Config{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(resolved, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	srvCtx, srvCancel := context.WithCancel(context.Background())
	srvDone := make(chan error, 1)
	go func() {
		srvDone <- srv.Run(srvCtx)
	}()
	t.Cleanup(func() {
		srvCancel()
		<-srvDone
	})

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if st, err := ProbeStatus(context.Background(), resolved.SocketPath); err == nil && st.Running {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	evCh := make(chan SequencedEvent, 256)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	c, _, err := Connect(ctx, ClientOptions{
		Config:      resolved,
		ClientLabel: "backlog-stream-reader",
		OnEvent: func(ev SequencedEvent) {
			evCh <- ev
		},
	})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer c.Close(ctx)

	// Stream 128 events x 96 KiB (> 12 MiB > MaxEventBacklog 8 MiB) in 4 bursts.
	// A healthy reader must never trigger 1008 backlog disconnect once writes decrement backlogBytes.
	chunk := strings.Repeat("x", 96*1024)
	received := 0
	for batch := range 4 {
		srv.mu.Lock()
		for i := range 32 {
			srv.broadcastAllLocked("bulk_chunk", map[string]any{
				"seq":  batch*32 + i,
				"data": chunk,
			})
		}
		srv.mu.Unlock()
		for range 32 {
			select {
			case <-evCh:
				received++
			case <-time.After(4 * time.Second):
				t.Fatalf("timed out draining bulk event %d", received)
			}
		}
	}

	if received != 128 {
		t.Fatalf("expected 128 events, got %d", received)
	}

	var status ServerStatus
	if _, err := c.Call(ctx, "server.status", nil, &status); err != nil {
		t.Fatalf("expected connection healthy after >12 MiB stream, got %v", err)
	}

	srv.mu.Lock()
	var activeCC *controlConn
	for _, cl := range srv.clients {
		if cl.ActiveConn != nil {
			activeCC = cl.ActiveConn
			break
		}
	}
	srv.mu.Unlock()
	if activeCC == nil {
		t.Fatal("expected active controlConn")
	}

	activeCC.mu.Lock()
	rem := activeCC.backlogBytes
	activeCC.mu.Unlock()
	if rem != 0 {
		t.Fatalf("expected drained backlogBytes=0, got %d", rem)
	}

	flushCtx, flushCancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer flushCancel()
	startFlush := time.Now()
	activeCC.flushOutgoing(flushCtx)
	if elapsed := time.Since(startFlush); elapsed > 100*time.Millisecond {
		t.Fatalf("expected flushOutgoing to return immediately on drained conn, took %v", elapsed)
	}
}

func startInProcessExitEmptyServer(t *testing.T, overrides exitEmptyTiming) (Config, <-chan error) {
	t.Helper()
	t.Setenv(EnvRemoteHostLockDir, t.TempDir())
	cfg, err := ResolveConfig(Config{
		StateDir:  t.TempDir(),
		ExitEmpty: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(cfg, log.New(io.Discard, "", 0))
	if err != nil {
		t.Fatal(err)
	}
	srv.exitEmptyOverrides = overrides
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if st, err := ProbeStatus(ctx, cfg.SocketPath); err == nil && st.Running {
			return cfg, done
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for in-process ExitEmpty server")
	return Config{}, nil
}

func TestServerExitEmptyLifecycle(t *testing.T) {
	fast := exitEmptyTiming{
		reapInterval:      25 * time.Millisecond,
		cleanEmptyGrace:   80 * time.Millisecond,
		abnormalDropGrace: 140 * time.Millisecond,
		startupGrace:      120 * time.Millisecond,
	}

	t.Run("exits when no client ever connects", func(t *testing.T) {
		_, done := startInProcessExitEmptyServer(t, fast)
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("server returned error: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("ExitEmpty server did not exit after startup grace with no clients")
		}
	})

	t.Run("exits after last client cleanly disconnects", func(t *testing.T) {
		cfg, done := startInProcessExitEmptyServer(t, fast)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c1, _, err := Connect(ctx, ClientOptions{Config: cfg, ClientLabel: "e2e-1", AutoStart: false})
		if err != nil {
			t.Fatal(err)
		}
		c2, _, err := Connect(ctx, ClientOptions{Config: cfg, ClientLabel: "e2e-2", AutoStart: false})
		if err != nil {
			t.Fatal(err)
		}
		c1.Close(ctx)
		select {
		case err := <-done:
			t.Fatalf("server exited while second client was still connected: %v", err)
		case <-time.After(200 * time.Millisecond):
		}
		c2.Close(ctx)
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("server returned error: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("ExitEmpty server did not exit after last client cleanly disconnected")
		}
	})

	t.Run("exits after abnormal client drop", func(t *testing.T) {
		cfg, done := startInProcessExitEmptyServer(t, fast)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c, _, err := Connect(ctx, ClientOptions{Config: cfg, ClientLabel: "e2e-kill", AutoStart: false})
		if err != nil {
			t.Fatal(err)
		}
		c.SimulateAbnormalDrop()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("server returned error: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("ExitEmpty server did not exit after abnormal client drop")
		}
	})
}
