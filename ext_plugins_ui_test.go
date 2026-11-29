package main

import (
	chat "kong/internal/ui/chat"
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"kong/internal/agentproto"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/daemonctl"
	"kong/internal/kongd"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/nodebridge"
	"kong/internal/testpreview"
	extensionsui "kong/internal/ui/extensions"
	"kong/internal/ui/kit"
)

type artideckUIFixtureFile struct {
	mode int64
	body string
}

func buildMockUpstreamArtideckTarballForUI(t *testing.T, version string) []byte {
	t.Helper()
	return buildArtideckUITarball(t, "Innei-artideck-ui1234/", map[string]artideckUIFixtureFile{
		"LICENSE": {
			mode: 0o644,
			body: "Artideck License 1.1\nCopyright (c) 2026 Innei\nExhibit B: MIT upstream.\n",
		},
		".claude-plugin/plugin.json": {
			mode: 0o644,
			body: fmt.Sprintf(`{"name":"ryugi","version":%q}`, version),
		},
		"skills/using-ryugi/SKILL.md": {
			mode: 0o644,
			body: "---\nname: using-ryugi\ndescription: Master workflow router\n---\nAlways check skills first.\n",
		},
		"skills/artifacts/SKILL.md": {
			mode: 0o644,
			body: "---\nname: artifacts\ndescription: Interactive 7-surface workbench\n---\nCreate artboards and docs.\n",
		},
		"skills/artboard/SKILL.md": {
			mode: 0o644,
			body: "---\nname: artboard\ndescription: Infinite canvas\n---\nArtboard skill.\n",
		},
		"skills/artifacts/app/ryugi.cjs": {
			mode: 0o755,
			body: `const cli = require("node:path").join(__dirname, "cli.cjs");
if (require("node:fs").existsSync(cli)) require(cli);
`,
		},
		"skills/artifacts/app/cmd-comment-watch.cjs": {
			mode: 0o644,
			body: "process.exit(0);\n",
		},
		"hooks/session-start": {
			mode: 0o755,
			body: "#!/bin/sh\nprintf '{}'\n",
		},
		"hooks/selection-context.cjs": {
			mode: 0o644,
			body: "process.stdout.write('{}');\n",
		},
		"hooks/flush-artifacts.cjs": {
			mode: 0o644,
			body: "process.exit(0);\n",
		},
	})
}

func buildArtideckUITarball(t *testing.T, prefix string, files map[string]artideckUIFixtureFile) []byte {
	t.Helper()
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gzw)

	for rel, spec := range files {
		hdr := &tar.Header{
			Name:     prefix + rel,
			Mode:     spec.mode,
			Size:     int64(len(spec.body)),
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(spec.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gzw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func startMockArtideckRegistryForUI(t *testing.T, version string) *httptest.Server {
	t.Helper()
	tarBytes := buildMockUpstreamArtideckTarballForUI(t, version)
	runtimeFixture := buildArtideckUITarball(t, "package/", map[string]artideckUIFixtureFile{
		"package.json": {0o644, fmt.Sprintf(`{"name":"artideck","version":%q}`, version)},
		"dist/cli.cjs": {0o644, fmt.Sprintf(`const fs = require("node:fs");
const version = %q;
const args = process.argv.slice(2);
let command = args[0];
let data = {};
if (command === "--version") {
  command = "version";
  data = {version, capabilities: ["reviewBundlesV1"]};
} else if (command === "start") {
  data = {cliVersion: version, serverVersion: version, status: "running"};
} else if (command === "comment") {
  command += "." + args[1];
  if (args[1] === "add") fs.writeFileSync("review-comment.txt", args[args.indexOf("--text") + 1]);
  if (args[1] === "list") data = {text: fs.readFileSync("review-comment.txt", "utf8")};
}
console.log(JSON.stringify({schema: "ryugi.cli/v1", command, outcome: "success", data}));
`, version)},
	})
	runtimeDigest := sha512.Sum512(runtimeFixture)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest", "/releases/tags/v" + version:
			_ = json.NewEncoder(w).Encode(map[string]string{
				"tag_name":    "v" + version,
				"tarball_url": srv.URL + "/tarball/" + version,
			})
		case "/tarball/" + version:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(tarBytes)
		case "/artideck/latest":
			_, _ = fmt.Fprintf(w, `{"name":"artideck","version":%q,"dist":{"tarball":%q,"integrity":%q}}`,
				version, srv.URL+"/runtime/"+version, "sha512-"+base64.StdEncoding.EncodeToString(runtimeDigest[:]))
		case "/runtime/" + version:
			_, _ = w.Write(runtimeFixture)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func maybeSaveUISnapshot(t *testing.T, tt interface{ Image() *image.RGBA }, name string) {
	t.Helper()
	renderDir := strings.TrimSpace(os.Getenv("KONG_RENDER_DIR"))
	if renderDir == "" {
		return
	}
	if err := os.MkdirAll(renderDir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(renderDir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

func startIsolatedTestKongd(t *testing.T) (srv *kongd.Server, cli *kongrpc.Client, stateDir string, cleanup func()) {
	t.Helper()
	// Plugin fixtures execute JavaScript. Expose Node alone, even when the
	// developer installed agent CLIs alongside it in the same bin directory.
	binDir := t.TempDir()
	if node, err := exec.LookPath("node"); err == nil {
		link := filepath.Join(binDir, filepath.Base(node))
		if err := os.Symlink(node, link); err != nil {
			if err := os.Link(node, link); err != nil {
				t.Fatalf("isolate Node executable: %v", err)
			}
		}
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PATH", binDir)
	t.Setenv("KONG_CODEX_PURE_PATH", "1")
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, ".claude"))
	t.Setenv("CLAUDE_BINARY_PATH", "")
	t.Setenv("CLAUDE_USAGE_LIMITS_DISABLE", "1")
	t.Setenv("KONG_STATE_DIR", "")
	t.Setenv("KONG_SERVER_SOCK", "")
	t.Setenv("KONG_SERVER", "")

	var err error
	stateDir, err = os.MkdirTemp("/tmp", "kngui-*")
	if err != nil {
		t.Fatal(err)
	}

	srv, err = kongd.NewServer(daemonctl.Config{
		StateDir:       stateDir,
		DisableMCPHTTP: true,
	}, nil)
	if err != nil {
		_ = os.RemoveAll(stateDir)
		t.Fatalf("kongd.NewServer: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	doneCh := make(chan error, 1)
	go func() {
		doneCh <- srv.Run(ctx)
	}()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		c, cErr := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
			Config: daemonctl.Config{StateDir: stateDir},
		})
		if cErr == nil {
			cli = c
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if cli == nil {
		srv.Shutdown()
		cancel()
		_ = os.RemoveAll(stateDir)
		t.Fatalf("failed to connect to isolated kongd")
	}

	cleanup = func() {
		cli.Close(context.Background())
		srv.Shutdown()
		cancel()
		select {
		case <-doneCh:
		case <-time.After(3 * time.Second):
		}
		_ = os.RemoveAll(stateDir)
	}
	return srv, cli, stateDir, cleanup
}

func TestIsolatedKongdDoesNotProbeHostClaude(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX CLI fixture")
	}
	hostHome := t.TempDir()
	hostBin := filepath.Join(hostHome, ".local", "bin")
	if err := os.MkdirAll(hostBin, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(hostHome, "claude-started")
	t.Setenv("KONG_TEST_CLAUDE_MARKER", marker)
	fake := filepath.Join(hostBin, "claude")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\n: > \"$KONG_TEST_CLAUDE_MARKER\"\necho '2.1.329 (Claude Code)'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", hostHome)
	t.Setenv("PATH", hostBin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("CLAUDE_BINARY_PATH", fake)
	_, cli, _, cleanup := startIsolatedTestKongd(t)
	defer cleanup()

	var status agentproto.ProviderBinaryState
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := cli.Call(ctx, "provider.binary.status", map[string]string{"driver": agentproto.EngineClaude}, &status); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) || status.Installed {
		t.Fatalf("host Claude reached from isolated server: marker stat = %v, installed = %v", err, status.Installed)
	}
}

func TestExtViewBridgeDualOriginIsolationAndWebSocket(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket test")
	}

	ghSrv := startMockArtideckRegistryForUI(t, "1.102.9")
	t.Setenv("KONG_ARTIDECK_UPSTREAM_API_URL", ghSrv.URL)
	t.Setenv("KONG_ARTIDECK_NPM_REGISTRY_URL", ghSrv.URL)

	_, cli, _, cleanup := startIsolatedTestKongd(t)
	defer cleanup()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var instOut kongrpc.PluginInstallOutput
	if _, err := cli.Call(ctx, "plugin.install", kongrpc.PluginInstallInput{
		ID:          "artideck",
		Source:      "artideck",
		AutoGrant:   true,
		SkipPrewarm: true,
	}, &instOut); err != nil {
		t.Fatalf("plugin.install: %v", err)
	}

	// Start mock Artideck Hub HTTP+WebSocket server and separate Artboard HTTP server.
	var hubOrigin, boardOrigin string
	var submissions atomic.Int32
	hubBackend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/review" {
			submissions.Add(1)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.URL.Path == "/api/artifacts/artboard/settings-page" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"canvas":{"title":"Settings"},"boardPort":27329,"boardPath":"/c/settings/","contentBase":"/content/artboard/settings-page/"}`)
			return
		}
		if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			hj, ok := w.(http.Hijacker)
			if !ok {
				http.Error(w, "no hijacker", http.StatusInternalServerError)
				return
			}
			conn, rw, err := hj.Hijack()
			if err != nil {
				return
			}
			defer conn.Close()
			_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
			_ = rw.Flush()
			line, _ := rw.ReadString('\n')
			_, _ = rw.WriteString("ws-ack:" + line)
			_ = rw.Flush()
			return
		}
		w.Header().Set("Content-Security-Policy", "frame-src "+boardOrigin)
		w.Header().Set("Content-Type", "text/plain")
		_, _ = fmt.Fprintf(w, "hub-surface:%s", r.URL.Path)
	}))
	defer hubBackend.Close()
	hubOrigin = hubBackend.URL

	boardBackend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "frame-ancestors "+hubOrigin)
		w.Header().Set("Content-Type", "text/plain")
		_, _ = fmt.Fprintf(w, "board-surface:%s", r.URL.Path)
	}))
	defer boardBackend.Close()
	boardOrigin = boardBackend.URL

	hubParsed, _ := url.Parse(hubBackend.URL)
	_, hubPortStr, _ := net.SplitHostPort(hubParsed.Host)
	boardParsed, _ := url.Parse(boardBackend.URL)
	_, boardPortStr, _ := net.SplitHostPort(boardParsed.Host)

	projRoot := t.TempDir()
	stateFile := filepath.Join(projRoot, ".ryugi", "artifacts", ".state", "server-info")
	if err := os.MkdirAll(filepath.Dir(stateFile), 0o755); err != nil {
		t.Fatal(err)
	}
	serverInfoJSON := fmt.Sprintf(`{"url":%q,"boardUrl":%q,"port":%s,"boardPort":%s}`, hubBackend.URL+"/?key=testkey", boardBackend.URL, hubPortStr, boardPortStr)
	if err := os.WriteFile(stateFile, []byte(serverInfoJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	var ticketOut kongrpc.PluginIssueViewTicketOutput
	if _, err := cli.Call(ctx, "plugin.view_ticket", kongrpc.PluginIssueViewTicketInput{
		PluginID:    "artideck",
		ProjectRoot: projRoot,
		RouteKind:   "hub",
		Subpath:     "document/arch-spec",
	}, &ticketOut); err != nil {
		t.Fatalf("plugin.view_ticket: %v", err)
	}

	var bridge nodebridge.Bridge
	defer bridge.CloseExtPlugin("")

	resolveClient := func(_ string) *kongrpc.Client { return cli }
	hubURLStr, err := bridge.EnsureExtOriginURL(resolveClient, localServerID, kongrpc.PluginIssueViewTicketInput{PluginID: "artideck", ProjectRoot: projRoot, RouteKind: "hub", Subpath: "document/arch-spec"}, ticketOut)
	if err != nil {
		t.Fatalf("EnsureExtOriginURL(hub): %v", err)
	}
	boardURLStr, err := bridge.EnsureExtOriginURL(resolveClient, localServerID, kongrpc.PluginIssueViewTicketInput{PluginID: "artideck", ProjectRoot: projRoot, RouteKind: "board", Subpath: "canvas-1"}, ticketOut)
	if err != nil {
		t.Fatalf("EnsureExtOriginURL(board): %v", err)
	}

	uHub, _ := url.Parse(hubURLStr)
	uBoard, _ := url.Parse(boardURLStr)
	if uHub.Host == uBoard.Host {
		t.Fatalf("expected distinct RFC 6454 origins for Hub vs Board, both bound to %s", uHub.Host)
	}

	// 1. Kong's control API is blocked while Artideck can load the artboard metadata.
	apiResp, err := http.Get("http://" + uHub.Host + "/api/control")
	if err != nil {
		t.Fatalf("GET /api/control: %v", err)
	}
	_ = apiResp.Body.Close()
	if apiResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden on /api/control, got %d", apiResp.StatusCode)
	}
	metaResp, err := http.Get("http://" + uHub.Host + "/api/artifacts/artboard/settings-page")
	if err != nil {
		t.Fatal(err)
	}
	defer metaResp.Body.Close()
	if metaResp.StatusCode != http.StatusOK {
		t.Fatalf("Artideck artboard bootstrap API returned %d", metaResp.StatusCode)
	}
	var meta struct {
		BoardPort int
		BoardPath string
		Canvas    struct{ Title string }
	}
	if err := json.NewDecoder(metaResp.Body).Decode(&meta); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(meta.BoardPort) != uBoard.Port() || meta.BoardPath != "/c/settings/" || meta.Canvas.Title != "Settings" {
		t.Fatalf("artboard metadata = %+v, want canvas served through isolated board origin %s", meta, uBoard.Host)
	}

	// Idle reviews renew their credentials before forwarding the user's write.
	bridgeKey := [3]string{localServerID, "artideck", projRoot}
	bridge.ExpireExtTicketForTest(bridgeKey, "expired", time.Now().Add(-time.Minute).UnixMilli())
	resSubmit, err := http.Post("http://"+uHub.Host+"/api/review", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	resSubmit.Body.Close()
	if resSubmit.StatusCode != http.StatusNoContent || submissions.Load() != 1 || bridge.ExtTicketFor(bridgeKey) == "expired" {
		t.Fatalf("idle submit status=%d writes=%d", resSubmit.StatusCode, submissions.Load())
	}

	// 2. Verify HTTP GET works on both isolated Hub and Board origins.
	resHub, err := http.Get(hubURLStr)
	if err != nil {
		t.Fatalf("GET hubURL: %v", err)
	}
	hubBody, _ := io.ReadAll(resHub.Body)
	_ = resHub.Body.Close()
	if resHub.StatusCode != http.StatusOK || !strings.Contains(string(hubBody), "hub-surface:/document/arch-spec") {
		t.Fatalf("unexpected hub response (%d): %q", resHub.StatusCode, string(hubBody))
	}
	if got := resHub.Header.Get("Content-Security-Policy"); got != "frame-src http://"+uBoard.Host {
		t.Fatalf("hub frame policy = %q", got)
	}

	resBoard, err := http.Get(boardURLStr)
	if err != nil {
		t.Fatalf("GET boardURL: %v", err)
	}
	boardBody, _ := io.ReadAll(resBoard.Body)
	_ = resBoard.Body.Close()
	if resBoard.StatusCode != http.StatusOK || !strings.Contains(string(boardBody), "board-surface:/canvas-1") {
		t.Fatalf("unexpected board response (%d): %q", resBoard.StatusCode, string(boardBody))
	}
	if got := resBoard.Header.Get("Content-Security-Policy"); got != "frame-ancestors http://"+uHub.Host {
		t.Fatalf("board frame policy = %q", got)
	}

	// 3. Verify WebSocket upgrade & bidirectional frame forwarding across bridge -> kongd -> Hub.
	wsConn, err := net.DialTimeout("tcp", uHub.Host, 3*time.Second)
	if err != nil {
		t.Fatalf("dial bridge for websocket: %v", err)
	}
	wsReq := "GET /ws HTTP/1.1\r\nHost: " + uHub.Host + "\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\nhello-artideck\n"
	if _, err := wsConn.Write([]byte(wsReq)); err != nil {
		_ = wsConn.Close()
		t.Fatal(err)
	}
	br := bufio.NewReader(wsConn)
	statusLine, err := br.ReadString('\n')
	if err != nil || !strings.Contains(statusLine, "101") {
		_ = wsConn.Close()
		t.Fatalf("expected 101 Switching Protocols, got %q (err=%v)", statusLine, err)
	}
	for {
		hdrLine, hErr := br.ReadString('\n')
		if hErr != nil || hdrLine == "\r\n" {
			break
		}
	}
	echoLine, err := br.ReadString('\n')
	_ = wsConn.Close()
	if err != nil || strings.TrimSpace(echoLine) != "ws-ack:hello-artideck" {
		t.Fatalf("expected ws-ack:hello-artideck, got %q (err=%v)", echoLine, err)
	}

	// 4. Verify CloseExtPlugin tears down both loopback ports immediately (zero idle ports).
	bridge.CloseExtPlugin("artideck")
	if c, dErr := net.DialTimeout("tcp", uHub.Host, 150*time.Millisecond); dErr == nil {
		_ = c.Close()
		t.Fatalf("expected hub loopback listener %s to be closed after ClosePlugin", uHub.Host)
	}
	if c, dErr := net.DialTimeout("tcp", uBoard.Host, 150*time.Millisecond); dErr == nil {
		_ = c.Close()
		t.Fatalf("expected board loopback listener %s to be closed after ClosePlugin", uBoard.Host)
	}
}

func TestExtensionPluginsSettingsLifecycleAndBilingualUI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell test")
	}

	ghSrv := startMockArtideckRegistryForUI(t, "1.102.9")
	t.Setenv("KONG_ARTIDECK_UPSTREAM_API_URL", ghSrv.URL)
	t.Setenv("KONG_ARTIDECK_NPM_REGISTRY_URL", ghSrv.URL)
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))

	_, cli, stateDir, cleanup := startIsolatedTestKongd(t)
	defer cleanup()

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.server.Client = cli

	var (
		qMu   sync.Mutex
		queue []func()
	)
	enqueue := func(fn func()) {
		qMu.Lock()
		queue = append(queue, fn)
		qMu.Unlock()
	}
	drain := func() {
		for {
			qMu.Lock()
			if len(queue) == 0 {
				qMu.Unlock()
				return
			}
			cur := append([]func(){}, queue...)
			queue = nil
			qMu.Unlock()
			for _, fn := range cur {
				fn()
			}
		}
	}
	a.subsystems.extDispatchMain = enqueue
	a.chatCtrl().State.BinCodex.BinaryDispatchMain = enqueue

	// Tall viewport so Extension Plugins + Advanced plugin diagnostics are visible without clipping.
	tt := testpreview.NewTester(t, a.settingsView, 980, 1680)
	pumpUntil := func(timeout time.Duration, pred func() bool) {
		t.Helper()
		deadline := time.Now().Add(timeout)
		for time.Now().Before(deadline) {
			drain()
			tt.Frame()
			if pred() {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for UI condition; visible texts=%v", tt.Texts())
	}

	click(t, tt, "Plugins & Tools")
	drain()
	tt.Frame()

	for _, want := range []string{"Extension Plugins", "Artideck", "Install"} {
		if !tt.HasText(want) {
			t.Fatalf("missing uninstalled Artideck text %q in Settings -> Plugins & Tools; texts=%v", want, tt.Texts())
		}
	}
	for _, label := range tt.Texts() {
		if label == "v1.102.9" || label == "v" {
			t.Fatalf("uninstalled Artideck advertised version %q", label)
		}
	}
	maybeSaveUISnapshot(t, tt, "settings-integrations-artideck-uninstalled-en")

	// Click Install -> installs official Artideck bundle into isolated StateDir, then drill into Manage subpage.
	click(t, tt, "Install")
	pumpUntil(25*time.Second, func() bool {
		return tt.HasText("Manage")
	})
	click(t, tt, "Manage")
	pumpUntil(5*time.Second, func() bool {
		return tt.HasText("Workflow Mode") && tt.HasText("Full Workflow (All 10 Skills)") &&
			tt.HasText("New Artifact Display") && tt.HasText("Preview in the Conversation") &&
			tt.HasText("Diagnostics") && tt.HasText("Uninstall") && tt.HasText("Bundled runtime v1.102.9") &&
			tt.HasText("by Innei")
	})
	maybeSaveUISnapshot(t, tt, "settings-integrations-artideck-installed-en")

	// Run Diagnostics -> verifies manifest, cli_shim, claude_view, hosts_config checks appear.
	click(t, tt, "Diagnostics")
	pumpUntil(5*time.Second, func() bool {
		return len(a.subsystems.extUI.CatalogSnapshot().DoctorChecks) >= 4
	})

	// Switch UI language to Simplified Chinese and verify bilingual strings render cleanly.
	a.prefs.Interface.Language = "zh-Hans"
	tt.Frame()
	for _, wantZH := range []string{
		"插件与工具", "Artideck", "作者：Innei", "工作流模式", "全套工程流程（全部 10 个 Skill）",
		"新产物展示方式", "在会话中预览", "运行自检", "卸载",
	} {
		if !tt.HasText(wantZH) {
			t.Fatalf("missing zh-Hans text %q; texts=%v", wantZH, tt.Texts())
		}
	}
	maybeSaveUISnapshot(t, tt, "settings-integrations-artideck-installed-zh")

	// Switch back to English and perform zero-residue Full Uninstall.
	a.prefs.Interface.Language = "en"
	tt.Frame()
	click(t, tt, "Uninstall")
	tt.Frame()
	if !tt.HasText("Confirm Full Uninstall") {
		t.Fatalf("expected inline Confirm Full Uninstall confirmation button; texts=%v", tt.Texts())
	}
	click(t, tt, "Confirm Full Uninstall")
	pumpUntil(20*time.Second, func() bool {
		return tt.HasText("Install") && !tt.HasText("Workflow Mode")
	})

	if _, err := os.Stat(filepath.Join(stateDir, "extensions", "artideck")); !os.IsNotExist(err) {
		t.Fatalf("expected extensions/artideck directory to be purged, stat err=%v", err)
	}
	for _, shimName := range []string{"artideck", "adeck", "ryugi"} {
		if _, err := os.Stat(filepath.Join(stateDir, "bin", shimName)); !os.IsNotExist(err) {
			t.Fatalf("expected bin/%s shim to be purged, stat err=%v", shimName, err)
		}
	}
}

func TestArtideckSettingsShowRuntimeAndUpdateStatus(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	srv, cli, _, cleanup := startIsolatedTestKongd(t)
	defer cleanup()
	a := newApp()
	a.prefs.Interface.Language = "en"
	tt := testpreview.NewTester(t, a.settingsView, 960, 1680)
	click(t, tt, "Plugins & Tools")
	a.settings.NavigateSubpage("plugin_artideck")
	setStatus := func(state, detail string) {
		t.Helper()
		ext := kongrpc.ExtensionStatusInfo{
			Record: kongrpc.ExtensionRecord{
				ID:             "artideck",
				CurrentVersion: "1.102.9+artifacts.2.4.0",
				Enabled:        true,
				Source:         "official_catalog",
			},
			RuntimeVersion: "2.4.0",
			UpdateState:    state,
			UpdateError:    detail,
		}
		a.subsystems.extUI.ApplySnapshot([]kongrpc.ExtensionStatusInfo{ext}, nil)
		tt.Frame()
	}
	mustHave := func(want ...string) {
		t.Helper()
		for _, label := range want {
			if !tt.HasText(label) {
				t.Fatalf("missing %q in Artideck settings; texts=%v", label, tt.Texts())
			}
		}
	}

	setStatus("waiting_for_idle", "")
	mustHave("v1.102.9", "Bundled runtime v2.4.0", "Waiting for Artideck activity to finish before updating",
		"Force Restart & Update")
	if tt.HasText("Restore Previous Plugin and Runtime") {
		t.Fatal("rollback button should not appear in Artideck settings")
	}
	if tt.HasText("Check for Updates") {
		t.Fatal("waiting_for_idle should show Force Restart & Update instead of Check for Updates")
	}
	if tt.HasText("v1.102.9+artifacts.2.4.0") {
		t.Fatal("storage version appeared in Artideck settings")
	}
	maybeSaveUISnapshot(t, tt, "settings-integrations-artideck-update-waiting-en")
	a.prefs.Interface.Language = "zh-Hans"
	tt.Frame()
	mustHave("内置运行时 v2.4.0", "正在等待 Artideck 完成当前活动，随后自动更新", "强制重启更新")
	maybeSaveUISnapshot(t, tt, "settings-integrations-artideck-update-waiting-zh")
	a.prefs.Interface.Language = "en"
	tt.Frame()

	setStatus("checking", "")
	mustHave("Checking for updates…")
	setStatus("applying", "")
	mustHave("Installing update…")
	setStatus("current", "")
	mustHave("Up to date", "Check for Updates")
	setStatus("updated", "")
	mustHave("Update installed")
	setStatus("failed", "Release server unavailable")
	mustHave("Update failed", "Release server unavailable", "Check for Updates", "Force Restart & Update")
	a.prefs.Interface.Language = "zh-Hans"
	tt.Frame()
	mustHave("内置运行时 v2.4.0", "更新失败", "检查更新", "强制重启更新")
	if tt.HasText("恢复上一版插件和运行时") {
		t.Fatal("rollback button should not appear in localized Artideck settings")
	}
	maybeSaveUISnapshot(t, tt, "settings-integrations-artideck-update-failed-zh")

	a.prefs.Interface.Language = "en"
	ext, _ := a.subsystems.extUI.InstalledByID("artideck")
	ext.Record.Enabled = false
	a.subsystems.extUI.ApplySnapshot([]kongrpc.ExtensionStatusInfo{ext}, nil)
	tt.Frame()
	mustHave("Enable Artideck to check for updates")

	setStatus("current", "")
	a.server.Client = cli
	called := make(chan kongrpc.PluginCheckUpdateInput, 2)
	completed := make(chan func(), 2)
	a.subsystems.extDispatchMain = func(fn func()) { completed <- fn }
	updated, _ := a.subsystems.extUI.InstalledByID("artideck")
	updated.UpdateState = "updated"
	srv.RegisterMethod("plugin.check_update", "Check for an update", true, func(_ context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		var in kongrpc.PluginCheckUpdateInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, http.StatusBadRequest, err.Error())
		}
		called <- in
		return updated, nil
	})
	srv.RegisterMethod("plugin.catalog", "Read extension status", false, func(context.Context, kongproto.Principal, json.RawMessage) (any, *kongproto.APIError) {
		return kongrpc.PluginCatalogOutput{Extensions: []kongrpc.ExtensionStatusInfo{updated}}, nil
	})
	click(t, tt, "Check for Updates")
	mustHave("Checking for updates…")
	select {
	case req := <-called:
		if req.ID != "artideck" || req.Force {
			t.Fatalf("checked extension %+v, want artideck with force=false", req)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("manual update check RPC did not arrive")
	}
	select {
	case finish := <-completed:
		finish()
	case <-time.After(5 * time.Second):
		t.Fatal("manual update check did not refresh the extension catalog")
	}
	tt.Frame()
	mustHave("Update installed")

	// Waiting for idle -> clicking Force Restart & Update sends force=true and refreshes catalog.
	setStatus("waiting_for_idle", "")
	click(t, tt, "Force Restart & Update")
	mustHave("Installing update…")
	select {
	case req := <-called:
		if req.ID != "artideck" || !req.Force {
			t.Fatalf("forced update sent %+v, want artideck with force=true", req)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("forced update RPC did not arrive")
	}
	select {
	case finish := <-completed:
		finish()
	case <-time.After(5 * time.Second):
		t.Fatal("forced update did not refresh the extension catalog")
	}
	tt.Frame()
	mustHave("Update installed")

	// When an update changes Artideck's runtime version while a preview tab is open,
	// applyExtensionsSnapshot must automatically reload the preview with a fresh ticket.
	reloadedTickets := make(chan kongrpc.PluginIssueViewTicketInput, 1)
	srv.RegisterMethod("plugin.view_ticket", "Issue refreshed ticket", false, func(_ context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		var in kongrpc.PluginIssueViewTicketInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, http.StatusBadRequest, err.Error())
		}
		reloadedTickets <- in
		return kongrpc.PluginIssueViewTicketOutput{Ticket: "fresh-ticket", ProjectRoot: in.ProjectRoot}, nil
	})
	preview := &extensionsui.ArtifactPreview{
		ServerID: localServerID,
		Card:     agentproto.ArtifactCardMeta{PluginID: "artideck", Kind: "document", Slug: "spec", Title: "Spec", ProjectRoot: "/tmp/demo"},
	}
	a.subsystems.extUI.ActionWindows = map[extensionsui.ActionWindowKey]*extensionsui.PageSurface{
		{PluginID: "artideck", ActionID: "home"}: {
			Title:            "Artideck",
			BrowserURL:       "http://127.0.0.1:41234/",
			SidebarAction:    &kongrpc.ExtensionSidebarAction{ID: "home", Label: "Artideck", RouteKind: "hub"},
			ExtensionPreview: preview,
		},
	}
	upgraded := updated
	upgraded.Manifest = &kongrpc.ExtensionManifest{
		UI: &kongrpc.ExtensionUISpec{
			SidebarActions: []kongrpc.ExtensionSidebarAction{{ID: "home", Label: "Artideck", RouteKind: "hub"}},
		},
	}
	upgraded.Record.CurrentVersion = "1.102.9+artifacts.2.5.0"
	upgraded.RuntimeVersion = "2.5.0"
	a.subsystems.extUI.ApplySnapshot([]kongrpc.ExtensionStatusInfo{upgraded}, nil)
	select {
	case req := <-reloadedTickets:
		if req.PluginID != "artideck" || req.SidebarActionID != "home" {
			t.Fatalf("unexpected preview reload ticket request: %+v", req)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("open Artideck preview was not reloaded after runtime update")
	}
	select {
	case finish := <-completed:
		finish()
	case <-time.After(5 * time.Second):
		t.Fatal("preview reload did not finish")
	}
	a.nodeBridge.CloseExtPlugin("artideck")
}

func TestAgentExtensionTimelineCardsAndRightPanelPreview(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)

	proj, _, err := h.svc.AddProject("demo-repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Architecture Workshop", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)

	tt := newTester(t, a)
	tt.SetSize(1240, 780)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true})
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	chatBlockID := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	projID := proj.ID
	projRoot := h.repoDir
	sessID := sess.ID
	nowMs := tt.Now().UnixMilli()

	artMeta := &agentproto.ArtifactCardMeta{
		ID:           "art-artideck-artboard-arch-flow",
		PluginID:     "artideck",
		PluginName:   "Artideck",
		Kind:         "artboard",
		Slug:         "arch-flow",
		Title:        "System Architecture Artboard",
		Summary:      "Interactive multi-service topology",
		Status:       "review_requested",
		ProjectID:    projID,
		ProjectRoot:  projRoot,
		PreviewRoute: "/ext/artideck/hub/artboard/arch-flow",
		BoardRoute:   "/ext/artideck/board/arch-flow",
		CreatedAtMs:  nowMs,
		UpdatedAtMs:  nowMs,
	}
	evMeta := &agentproto.ExtensionEventMeta{
		EventID:    "extevt-1",
		PluginID:   "artideck",
		PluginName: "Artideck",
		EventType:  "comment_batch",
		Title:      "Artideck: artboard/arch-flow (comment_batch)",
		Body:       "Comment 1: Split gateway from auth worker\nComment 2: Highlight Redis failover edge",
		SessionID:  sessID,
		Artifact:   artMeta,
	}

	sv := a.chatCtrl().State.EnsureSessionView(sessID)
	sv.Hydration.Hydrated = true
	sv.Status = "idle"
	sv.Items = []*chat.AgentRenderItem{
		{
			ID:        "u-1",
			TurnID:    "turn-1",
			Kind:      "user",
			Text:      "Draw the system architecture on an interactive artboard.",
			SentAtMs:  nowMs - 4000,
			Completed: true,
			Status:    "completed",
		},
		{
			ID:          "th-1",
			TurnID:      "turn-1",
			Kind:        "thought",
			Text:        "Designing service boundaries before creating the Artideck artboard.",
			Completed:   true,
			Status:      "completed",
			StartedAtMs: nowMs - 3000,
		},
		{
			ID:           "art-item-1",
			TurnID:       "turn-1",
			Kind:         agentproto.TurnItemKindExtensionArtifact,
			Text:         artMeta.Title,
			Status:       "review_requested",
			Completed:    true,
			ArtifactCard: artMeta,
			StartedAtMs:  nowMs - 2000,
		},
		{
			ID:             "evt-item-1",
			TurnID:         "turn-1",
			Kind:           agentproto.TurnItemKindExtensionEvent,
			Text:           evMeta.Body,
			Status:         "completed",
			Completed:      true,
			ExtensionEvent: evMeta,
			StartedAtMs:    nowMs - 1000,
		},
	}
	sv.ContentSeq++
	tt.Frame()
	maybeSaveUISnapshot(t, tt, "timeline-artideck-artifact-and-event-cards")

	for _, want := range []string{
		"Artideck · Artboard",
		"System Architecture Artboard",
		"Interactive multi-service topology",
		"Open Preview",
		"Artideck: artboard/arch-flow (comment_batch)",
		"Comment 1: Split gateway from auth worker\nComment 2: Highlight Redis failover edge",
	} {
		if !tt.HasText(want) {
			t.Fatalf("missing timeline card text %q; visible texts=%v", want, tt.Texts())
		}
	}

	// Verify strict chronological vertical order: user < artifact card < extension review event card.
	userRect, okUser := tt.Find("Draw the system architecture on an interactive artboard.")
	artRect, okArt := tt.Find("System Architecture Artboard")
	evtRect, okEvt := tt.Find("Artideck: artboard/arch-flow (comment_batch)")
	if !okUser || !okArt || !okEvt {
		t.Fatalf("expected user (%v), artifact (%v), and event (%v) cards to have layout bounds", okUser, okArt, okEvt)
	}
	if !(userRect.Y < artRect.Y && artRect.Y < evtRect.Y) {
		t.Fatalf("chronological ordering violated: user.Y=%.1f, artifact.Y=%.1f, event.Y=%.1f", userRect.Y, artRect.Y, evtRect.Y)
	}

	// Simulate opening an extension Right Panel browser tab and verify disabling/uninstalling closes it cleanly.
	surfID := a.wsCtrl().OpenRightPanelSurface(chatBlockID, rpKindBrowser, "http://127.0.0.1:59999/artboard/arch-flow")
	if surfID == "" {
		t.Fatalf("expected openRightPanelSurface to create a browser surface")
	}
	for _, rp := range a.wsCtrl().RightPanels {
		for _, s := range rp.Surfaces {
			if s.ID == surfID {
				s.Title = artMeta.Title
				s.RelPath = "ext:artideck"
			}
		}
	}
	a.subsystems.extUI.ApplySnapshot(nil, kongrpc.BuiltInExtensionCatalog())
	for _, rp := range a.wsCtrl().RightPanels {
		for _, s := range rp.Surfaces {
			if strings.Contains(s.RelPath, "ext:artideck") {
				t.Fatalf("expected disabling/uninstalling artideck to close Right Panel tab %q", s.ID)
			}
		}
	}
}

func TestArtideckPreviewReopensExistingTab(t *testing.T) {
	registry := startMockArtideckRegistryForUI(t, "1.102.9")
	t.Setenv("KONG_ARTIDECK_UPSTREAM_API_URL", registry.URL)
	_, cli, _, cleanup := startIsolatedTestKongd(t)
	defer cleanup()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if _, err := cli.Call(ctx, "plugin.install", kongrpc.PluginInstallInput{ID: "artideck", AutoGrant: true, SkipPrewarm: true}, nil); err != nil {
		t.Fatal(err)
	}
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.server.Client = cli
	t.Cleanup(func() { a.nodeBridge.CloseExtPlugin("") })
	updates := make(chan func(), 4)
	a.subsystems.extDispatchMain = func(fn func()) { updates <- fn }
	anchor := a.wsCtrl().EnsureLayout().ActiveWindow().FocusedBlockID
	card := agentproto.ArtifactCardMeta{PluginID: "artideck", Kind: "artboard", Slug: "settings-page", Title: "Settings artboard", ProjectRoot: t.TempDir()}
	for range 2 {
		a.subsystems.extUI.OpenArtifactPreview(anchor, localServerID, card)
		select {
		case update := <-updates:
			update()
		case <-ctx.Done():
			t.Fatal("timed out opening Artideck preview")
		}
	}
	var tabs []*rightPanelSurface
	for _, rp := range a.wsCtrl().RightPanels {
		tabs = append(tabs, rp.Surfaces...)
	}
	if len(tabs) != 1 || tabs[0].Title != card.Title {
		t.Fatalf("opening the same Artideck preview twice created %d tabs", len(tabs))
	}
	tab, _ := tabs[0].Page.(*extensionsui.PageSurface)
	if tab == nil {
		t.Fatal("expected *extensionsui.PageSurface")
	}
	bridgeKey := [3]string{localServerID, card.PluginID, card.ProjectRoot}
	beforeTicket := a.nodeBridge.ExtTicketFor(bridgeKey)
	beforeURL := tab.BrowserURL
	tt := newTester(t, a)
	tt.SetSize(1240, 780)
	tt.Frame()
	click(t, tt, "Reload Preview")
	select {
	case update := <-updates:
		update()
	case <-ctx.Done():
		t.Fatal("timed out reloading Artideck preview")
	}
	afterTicket := a.nodeBridge.ExtTicketFor(bridgeKey)
	if afterTicket == beforeTicket || tab.BrowserURL != beforeURL || tab.BrowserErr != "" || tab.BrowserRefreshing {
		t.Fatalf("reload did not renew the preview in its existing tab: %+v", tab)
	}
}

func TestArtideckLegacyMarkdownOpensOnOwningServer(t *testing.T) {
	srv, cli, _, cleanup := startIsolatedTestKongd(t)
	defer cleanup()
	requests := make(chan kongrpc.PluginIssueViewTicketInput, 4)
	var rejectTicket atomic.Bool
	projectRoot := t.TempDir()
	var projectResult struct{ Project agentproto.Project }
	if _, err := cli.Call(context.Background(), "agent.project.add", map[string]string{
		"name": "Remote project", "root_path": projectRoot,
	}, &projectResult); err != nil {
		t.Fatal(err)
	}
	var sessionResult struct{ Session agentproto.Session }
	if _, err := cli.Call(context.Background(), "agent.session.create", map[string]string{
		"project_id": projectResult.Project.ID, "title": "Remote review", "engine": "codex",
	}, &sessionResult); err != nil {
		t.Fatal(err)
	}
	srv.RegisterMethod("plugin.view_ticket", "Test artifact preview", false, func(_ context.Context, _ kongproto.Principal, raw json.RawMessage) (any, *kongproto.APIError) {
		var in kongrpc.PluginIssueViewTicketInput
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, http.StatusBadRequest, err.Error())
		}
		requests <- in
		if rejectTicket.Load() {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeClientUnavailable, http.StatusServiceUnavailable, "Test ticket temporarily unavailable")
		}
		return kongrpc.PluginIssueViewTicketOutput{Ticket: "preview-ticket", ProjectRoot: projectRoot}, nil
	})

	for _, desktop := range []bool{false, true} {
		name := "phone"
		if desktop {
			name = "desktop"
		}
		t.Run(name, func(t *testing.T) {
			a := newApp()
			a.wsCtrl().NavB.PlatformDesktopOverride = &desktop
			a.prefs.Interface.Language = "en"
			a.motion = int(kit.MotionOff)
			const serverID = "artideck-remote-test"
			a.gw.Nodes[serverID] = &meshNodeState{ServerConnState: serverConnState{Client: cli, Connected: true}}
			defer a.nodeBridge.CloseExtPlugin("")
			updates := make(chan func(), 4)
			a.subsystems.extDispatchMain = func(fn func()) { updates <- fn }

			proj, sess := projectResult.Project, sessionResult.Session
			proj.ID = qualifyServerEntityID(serverID, proj.ID)
			sess.ID, sess.ProjectID = qualifyServerEntityID(serverID, sess.ID), proj.ID
			sess.MessageCount = 1
			a.chatCtrl().ApplyAgentIndex(agentproto.IndexSnapshot{Projects: []agentproto.Project{proj}, Sessions: []agentproto.Session{sess}})
			tt := newTester(t, a)
			if desktop {
				tt.SetSize(1240, 780)
			} else {
				tt.SetSize(390, 844)
			}
			a.chatCtrl().BindActivePaneToSession(sess.ID)
			a.wsCtrl().EnterPhoneThreadView()
			sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
			sv.Hydration.Hydrated, sv.Status = true, "idle"
			const legacyURL = "http://localhost:27320/document/SdS69ImT5fQoRBwZzVboX"
			sv.Items = []*chat.AgentRenderItem{
				{ID: "u", TurnID: "turn", Kind: "user", Text: "Open this review", Completed: true},
				{ID: "a", TurnID: "turn", Kind: "assistant", Text: legacyURL, Completed: true},
			}
			sv.ContentSeq++
			tt.SetWindowHidden(true)
			tt.Frame()
			for _, page := range a.subsystems.extUI.InlineArtideck.Previews {
				if page.Surface.BrowserRefreshing || page.Surface.BrowserURL != "" {
					t.Fatal("hidden window automatically loaded the review")
				}
			}
			tt.SetWindowHidden(false)
			tt.Frame()
			waitForPreview := func() {
				t.Helper()
				select {
				case update := <-updates:
					update()
				case <-time.After(5 * time.Second):
					t.Fatal("Artideck preview did not finish")
				}
				select {
				case in := <-requests:
					if in.SessionID != sessionResult.Session.ID || in.ProjectRoot != proj.RootPath || in.Subpath != "document/SdS69ImT5fQoRBwZzVboX" {
						t.Fatalf("remote preview requested %+v", in)
					}
				default:
					t.Fatal("preview did not reach the owning server")
				}
				tt.Frame()
			}
			waitForPreview()
			if len(a.subsystems.extUI.InlineArtideck.Previews) != 1 {
				t.Fatalf("expected one legacy inline preview, got %d", len(a.subsystems.extUI.InlineArtideck.Previews))
			}
			var page *extensionsui.InlineArtideckPreview
			for _, page = range a.subsystems.extUI.InlineArtideck.Previews {
			}
			tab := page.Surface
			if page.Hosted() || tab.ExtensionPreview.ServerID != serverID || tab.BrowserErr != "" ||
				!strings.HasSuffix(tab.BrowserURL, "/document/SdS69ImT5fQoRBwZzVboX") {
				t.Fatalf("legacy preview did not open inline in Kong: %+v", tab)
			}
			click(t, tt, "Collapse Preview")
			link, ok := tt.AccessByRole(ui.RoleLink, legacyURL)
			if !ok || link.Offscreen {
				t.Fatalf("missing legacy Artideck link, texts=%v", tt.Texts())
			}
			tt.ClickAt(link.Bounds.X+link.Bounds.W/2, link.Bounds.Y+link.Bounds.H/2)
			click(t, tt, "Open Larger Preview")
			if !page.Hosted() || (desktop && (page.RightPanelID == "" || a.subsystems.extUI.MobilePreview != nil)) ||
				(!desktop && a.subsystems.extUI.MobilePreview != tab) {
				t.Fatalf("larger preview did not reuse the inline page: %+v", page)
			}
			tab.BrowserDraft = "the loaded page must survive a failed ticket refresh"
			rejectTicket.Store(true)
			click(t, tt, "Reload Preview")
			waitForPreview()
			if !tab.ExtensionTicketErr || tab.BrowserErr == "" {
				t.Fatal("failed ticket refresh did not expose an error")
			}
			rejectTicket.Store(false)
			click(t, tt, "Retry")
			waitForPreview()
			if tab.BrowserErr != "" || !strings.HasPrefix(tab.BrowserDraft, "the loaded page") {
				t.Fatalf("retry navigated the live page again: %+v", tab)
			}
			a.subsystems.extUI.ApplySnapshot(nil, kongrpc.BuiltInExtensionCatalog())
			if !page.Hosted() {
				t.Fatal("local extension snapshot closed the remote preview")
			}
			if desktop {
				rp := a.wsCtrl().RightPanels[page.RightPanelID]
				for _, s := range rp.Surfaces {
					if s.Page == page.Surface {
						a.wsCtrl().CloseRightPanelSurface(page.RightPanelID, rp, s.ID)
						break
					}
				}
			} else {
				maybeSaveUISnapshot(t, tt, "artideck-mobile-preview")
				click(t, tt, "Back")
			}
			tt.Frame()
			if page.Hosted() || a.subsystems.extUI.InlineArtideck.Previews[page.Key] != page || !tt.HasText("Open this review") {
				t.Fatalf("closing the larger view did not return the page to the chat, texts=%v", tt.Texts())
			}
		})
	}
}

func TestExtensionsChangedInvalidatesClientSkillsCache(t *testing.T) {
	a := newApp()
	const remoteServer = "srv-remote-skills"
	localProjID := "proj-local"
	remoteProjID := qualifyServerEntityID(remoteServer, "proj-remote")

	a.chatCtrl().State.StatCaches.SkillsByProject[localProjID] = []agentproto.SkillMeta{
		{Name: "artifacts", Enabled: true},
		{Name: "brainstorming", Enabled: true},
	}
	a.chatCtrl().State.StatCaches.SkillsLoading[localProjID] = true
	a.chatCtrl().State.StatCaches.SkillsByProject[remoteProjID] = []agentproto.SkillMeta{
		{Name: "artifacts", Enabled: true},
		{Name: "brainstorming", Enabled: true},
	}
	a.chatCtrl().State.StatCaches.SkillsLoading[remoteProjID] = true

	// Local extensions_changed clears only local project skill caches and bumps local generation.
	snapBytes, err := json.Marshal(kongrpc.PluginCatalogOutput{
		Extensions: []kongrpc.ExtensionStatusInfo{{
			Record: kongrpc.ExtensionRecord{
				ID:       "artideck",
				Enabled:  true,
				State:    kongrpc.ExtStateActive,
				Settings: map[string]string{"skills_profile": "artifacts_only"},
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	a.subsystems.extUI.HandleExtensionsChangedEvent(snapBytes)

	if _, ok := a.chatCtrl().State.StatCaches.SkillsByProject[localProjID]; ok {
		t.Fatal("expected local skillsByProject entry to be invalidated on local extensions_changed")
	}
	if a.chatCtrl().State.StatCaches.SkillsLoading[localProjID] {
		t.Fatal("expected local skillsLoading flag to be cleared on local extensions_changed")
	}
	if a.chatCtrl().State.StatCaches.SkillsCacheGen[localServerID] != 1 {
		t.Fatalf("expected local skillsCacheGen=1, got %d", a.chatCtrl().State.StatCaches.SkillsCacheGen[localServerID])
	}
	if _, ok := a.chatCtrl().State.StatCaches.SkillsByProject[remoteProjID]; !ok {
		t.Fatal("expected remote skillsByProject entry to remain intact on local extensions_changed")
	}

	// Remote invalidation clears only that remote host's skill caches.
	a.chatCtrl().InvalidateAgentSkillsForServer(remoteServer)
	if _, ok := a.chatCtrl().State.StatCaches.SkillsByProject[remoteProjID]; ok {
		t.Fatal("expected remote skillsByProject entry to be invalidated")
	}
	if a.chatCtrl().State.StatCaches.SkillsLoading[remoteProjID] {
		t.Fatal("expected remote skillsLoading flag to be cleared")
	}
	if a.chatCtrl().State.StatCaches.SkillsCacheGen[remoteServer] != 1 {
		t.Fatalf("expected remote skillsCacheGen=1, got %d", a.chatCtrl().State.StatCaches.SkillsCacheGen[remoteServer])
	}
}

func TestWorkflowModeSwitchAppliesImmediatelyInUIAndInvalidatesSkills(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	srv, cli, _, cleanup := startIsolatedTestKongd(t)
	defer cleanup()

	a := newApp()
	a.prefs.Interface.Language = "zh-Hans"
	a.server.Client = cli
	a.chatCtrl().State.StatCaches.SkillsByProject["proj-local"] = []agentproto.SkillMeta{
		{Name: "artifacts", Enabled: true},
		{Name: "brainstorming", Enabled: true},
	}
	ext := kongrpc.ExtensionStatusInfo{
		Record: kongrpc.ExtensionRecord{
			ID:             "artideck",
			CurrentVersion: "1.105.3-kong.1",
			Enabled:        true,
			State:          kongrpc.ExtStateActive,
			Source:         "official_catalog",
			Settings:       map[string]string{"skills_profile": "full_workflow"},
		},
		RuntimeVersion: "1.105.4",
	}
	a.subsystems.extUI.ApplySnapshot([]kongrpc.ExtensionStatusInfo{ext}, nil)

	configured := make(chan kongrpc.PluginConfigureInput, 2)
	completed := make(chan func(), 2)
	a.subsystems.extDispatchMain = func(fn func()) { completed <- fn }
	srv.RegisterMethod("plugin.configure", "Configure plugin", true, func(_ context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		var in kongrpc.PluginConfigureInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, http.StatusBadRequest, err.Error())
		}
		configured <- in
		ext.Record.Settings["skills_profile"] = in.Settings["skills_profile"]
		return ext, nil
	})
	srv.RegisterMethod("plugin.catalog", "Read extension catalog", false, func(context.Context, kongproto.Principal, json.RawMessage) (any, *kongproto.APIError) {
		return kongrpc.PluginCatalogOutput{Extensions: []kongrpc.ExtensionStatusInfo{ext}}, nil
	})

	a.subsystems.extUI.ConfigureTargetSetting("artideck", "skills_profile", "artifacts_only")

	// Before the RPC even returns, cached UI setting and client skills cache must update immediately,
	// without putting the card into a blocking "Working..." busy state.
	gotExt, ok := a.subsystems.extUI.InstalledByID("artideck")
	if !ok || gotExt.Record.Settings["skills_profile"] != "artifacts_only" {
		t.Fatalf("expected optimistic skills_profile=artifacts_only, got %+v", gotExt.Record.Settings)
	}
	if a.subsystems.extUI.CatalogSnapshot().BusyID != "" {
		t.Fatalf("workflow mode switch should not replace header toggle with busy spinner; busyID=%q", a.subsystems.extUI.CatalogSnapshot().BusyID)
	}
	if _, stillCached := a.chatCtrl().State.StatCaches.SkillsByProject["proj-local"]; stillCached {
		t.Fatal("expected client skills cache to invalidate immediately upon switching workflow mode")
	}

	select {
	case req := <-configured:
		if req.ID != "artideck" || req.Settings["skills_profile"] != "artifacts_only" {
			t.Fatalf("unexpected plugin.configure payload: %+v", req)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("plugin.configure RPC did not arrive")
	}
	select {
	case finish := <-completed:
		finish()
	case <-time.After(5 * time.Second):
		t.Fatal("plugin.configure UI callback did not run")
	}
}
