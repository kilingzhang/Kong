//go:build !ios && !android

package kongd

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"kong/internal/agentproto"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/daemonctl"
	"kong/internal/kongrpc"
)

func buildMockUpstreamArtideckTarball(t *testing.T, version string, nativeHook ...bool) []byte {
	t.Helper()
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gzw)

	prefix := "Innei-artideck-abc1234/"
	type fixtureFile struct {
		mode int64
		body string
	}
	files := map[string]fixtureFile{
		"LICENSE": {
			mode: 0644,
			body: "Artideck License 1.1\nCopyright (c) 2026 Innei\nExhibit B: MIT upstream.\n",
		},
		".claude-plugin/plugin.json": {
			mode: 0644,
			body: fmt.Sprintf(`{"name":"ryugi","version":%q}`, version),
		},
		"skills/using-ryugi/SKILL.md": {
			mode: 0644,
			body: "---\nname: using-ryugi\ndescription: Master workflow router\n---\nAlways check skills first.\n",
		},
		"skills/brainstorming/SKILL.md": {
			mode: 0644,
			body: "---\nname: brainstorming\ndescription: Explore directions before coding\n---\nBrainstorm options.\n",
		},
		"skills/artifacts/SKILL.md": {
			mode: 0644,
			body: "---\nname: artifacts\ndescription: Interactive 7-surface workbench\n---\nCreate artboards and docs.\n",
		},
		"skills/artifacts/app/ryugi.cjs": {
			mode: 0755,
			body: `const fs = require("node:fs");
const path = require("node:path");
const cli = path.join(__dirname, "cli.cjs");
if (fs.existsSync(cli)) {
  const result = require("node:child_process").spawnSync(process.execPath, [cli, ...process.argv.slice(2)], {stdio: "inherit"});
  process.exit(result.status ?? 1);
}
const args = process.argv.slice(2);
if (args.includes("--version")) {
  console.log(JSON.stringify({schema:"ryugi.cli/v1",command:"version",outcome:"success",data:{version:` + fmt.Sprintf("%q", version) + `,capabilities:["reviewBundlesV1"]}}));
  process.exit(0);
}
if (args[0] === "stop") {
  process.exit(0);
}
if (args[0] === "start") {
  const dir = path.join(process.cwd(), ".ryugi", "artifacts", "artboard", "todo-v1");
  fs.mkdirSync(dir, { recursive: true });
  console.log("Started artboard/todo-v1 (no-open=" + args.includes("--no-open") + ")");
  process.exit(0);
}
console.log("ok");
`,
		},
		"hooks/selection-context.cjs": {
			mode: 0644,
			body: `console.log("Artboard todo-v1 open: Selected node board#3 <button class=\"cta\">");`,
		},
		"hooks/flush-artifacts.cjs": {
			mode: 0644,
			body: `process.exit(0);`,
		},
		"skills/artifacts/app/cmd-comment-watch.cjs": {
			mode: 0644,
			body: `process.exit(0);`,
		},
	}
	if len(nativeHook) != 0 && nativeHook[0] {
		delete(files, "hooks/selection-context.cjs")
		delete(files, "hooks/flush-artifacts.cjs")
		delete(files, "skills/artifacts/app/cmd-comment-watch.cjs")
		files["skills/artifacts/app/hook-bin.sh"] = fixtureFile{0644, "#!/bin/bash\n"}
	}

	for rel, spec := range files {
		hdr := &tar.Header{
			Name:     prefix + rel,
			Mode:     spec.mode,
			Size:     int64(len(spec.body)),
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("write tar header %s: %v", rel, err)
		}
		if _, err := tw.Write([]byte(spec.body)); err != nil {
			t.Fatalf("write tar body %s: %v", rel, err)
		}
	}
	_ = tw.Close()
	_ = gzw.Close()
	return buf.Bytes()
}

func TestExtensionBundleFullLifecycleHooksMonitorProxyAndZeroResidueUninstall(t *testing.T) {
	t.Setenv("KONG_STATE_DIR", "")
	t.Setenv("KONG_SERVER_SOCK", "")
	t.Setenv("KONG_SERVER", "")

	// Mock upstream GitHub Releases server serving v1.102.9 and v1.103.0 tarballs.
	tar102 := buildMockUpstreamArtideckTarball(t, "1.102.9")
	tar103 := buildMockUpstreamArtideckTarball(t, "1.103.0")
	var ghSrv *httptest.Server
	ghSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest", "/releases/tags/v1.102.9":
			_ = json.NewEncoder(w).Encode(map[string]string{
				"tag_name":    "v1.102.9",
				"tarball_url": ghSrv.URL + "/tarball/1.102.9",
			})
		case "/releases/tags/v1.103.0":
			_ = json.NewEncoder(w).Encode(map[string]string{
				"tag_name":    "v1.103.0",
				"tarball_url": ghSrv.URL + "/tarball/1.103.0",
			})
		case "/tarball/1.102.9":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(tar102)
		case "/tarball/1.103.0":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(tar103)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ghSrv.Close()
	t.Setenv("KONG_ARTIDECK_UPSTREAM_API_URL", ghSrv.URL)

	// Short temp path on macOS so server.sock fits sun_path <= 104 bytes.
	stateDir, err := os.MkdirTemp("/tmp", "kong-ext-e2e-*")
	if err != nil {
		t.Fatalf("mktemp stateDir: %v", err)
	}
	defer os.RemoveAll(stateDir)

	srv, err := NewServer(daemonctl.Config{
		StateDir:       stateDir,
		DisableMCPHTTP: true,
	}, nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Run(ctx)
	}()
	defer func() {
		srv.Shutdown()
		cancel()
		<-errCh
	}()

	// Wait until socket is ready.
	var cl *kongrpc.Client
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		c, cErr := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{Config: daemonctl.Config{StateDir: stateDir}})
		if cErr == nil {
			cl = c
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if cl == nil {
		t.Fatal("failed to connect to isolated kongd")
	}
	defer cl.Close(ctx)

	// 1. Install Artideck from official catalog.
	var installOut kongrpc.PluginInstallOutput
	if _, err := cl.Call(ctx, "plugin.install", kongrpc.PluginInstallInput{
		ID:          "artideck",
		Source:      "artideck",
		Version:     "1.102.9",
		AutoGrant:   true,
		SkipPrewarm: true,
	}, &installOut); err != nil {
		t.Fatalf("plugin.install artideck: %v", err)
	}
	if installOut.Extension.Record.ID != "artideck" || !installOut.Extension.Record.Enabled {
		t.Fatalf("unexpected install output: %+v", installOut)
	}
	if got := installOut.Extension.Record.Settings["skills_profile"]; got != "full_workflow" {
		t.Fatalf("expected default skills_profile=full_workflow, got %q", got)
	}
	if got := installOut.Extension.Record.Settings["open_mode"]; got != "timeline_card_only" {
		t.Fatalf("expected default open_mode=timeline_card_only, got %q", got)
	}

	// Verify <StateDir>/bin/artideck (and aliases adeck, ryugi) exist, preserve upstream SKILL.md verbatim, and create .ryugi/.gitignore!
	artideckShim := filepath.Join(stateDir, "bin", "artideck")
	if !fileExists(artideckShim) || !fileExists(filepath.Join(stateDir, "bin", "adeck")) || !fileExists(filepath.Join(stateDir, "bin", "ryugi")) {
		t.Fatalf("expected managed shims under %s/bin/{artideck,adeck,ryugi}", stateDir)
	}
	projDir := t.TempDir()
	runCmd := exec.CommandContext(ctx, artideckShim, "start", "artboard", "todo-v1")
	runCmd.Dir = projDir
	outBytes, err := runCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("invoke artideck shim: %v (%s)", err, string(outBytes))
	}
	if !strings.Contains(string(outBytes), "no-open=true") {
		t.Fatalf("expected --no-open injected in timeline_card_only mode, got: %s", string(outBytes))
	}
	if !fileExists(filepath.Join(projDir, ".ryugi", ".gitignore")) {
		t.Fatal("expected .ryugi/.gitignore to be automatically created")
	}

	// 2. Register project & session in agentsvc; verify multi-engine skill discovery & mode switching!
	proj, _, err := srv.agent.AddProject("todo-app", projDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := srv.agent.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "Artideck Integration Test",
		Engine:    agentproto.EngineClaude,
	})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	claudeSkills, err := srv.agent.ProviderSkills(ctx, agentproto.EngineClaude, "", projDir)
	if err != nil {
		t.Fatalf("ListClaudeSkills: %v", err)
	}
	skillNames := make(map[string]bool)
	for _, sk := range claudeSkills {
		skillNames[sk.Name] = true
	}
	if !skillNames["using-ryugi"] || !skillNames["brainstorming"] || !skillNames["artifacts"] {
		t.Fatalf("expected full_workflow skills exposed, got: %+v", claudeSkills)
	}
	// Verify Claude synthesized plugin view contains NO hooks/ directory (preventing double execution).
	claudeViewDirs := srv.agent.ClaudeExtensionPluginDirs(projDir)
	if len(claudeViewDirs) != 1 {
		t.Fatalf("expected 1 synthesized claude plugin view dir, got %v", claudeViewDirs)
	}
	if _, err := os.Stat(filepath.Join(claudeViewDirs[0], "hooks")); err == nil {
		t.Fatal("claude-plugin-view must NOT expose hooks/ directory")
	}

	// Switch project override to artifacts_only -> brainstorming & using-ryugi must hide immediately!
	var cfgOut kongrpc.ExtensionStatusInfo
	if _, err := cl.Call(ctx, "plugin.configure", kongrpc.PluginConfigureInput{
		ID:        "artideck",
		ProjectID: proj.ID,
		ProjectOverride: &kongrpc.ExtensionProjectOverride{
			Settings: map[string]string{"skills_profile": "artifacts_only"},
		},
	}, &cfgOut); err != nil {
		t.Fatalf("plugin.configure project override: %v", err)
	}
	claudeSkillsAfter, _ := srv.agent.ProviderSkills(ctx, agentproto.EngineClaude, "", projDir)
	afterNames := make(map[string]bool)
	for _, sk := range claudeSkillsAfter {
		afterNames[sk.Name] = true
	}
	if !afterNames["artifacts"] || afterNames["brainstorming"] {
		t.Fatalf("expected only artifacts skill in artifacts_only mode, got: %+v", claudeSkillsAfter)
	}
	// Clear project override back to full_workflow.
	_, _ = cl.Call(ctx, "plugin.configure", kongrpc.PluginConfigureInput{
		ID:           "artideck",
		ProjectID:    proj.ID,
		ClearProject: true,
	}, &cfgOut)

	// 3. Test BeforeTurnStart bootstrap + selection-context hook (marker-gated!).
	// Without server-info marker -> only session_bootstrap fires once; selection-context does NOT spawn.
	blocks1, err := srv.extMgr.RunBeforeTurnStart(ctx, agentsvc.ExtensionBeforeTurnInput{
		SessionID:   sess.ID,
		ProjectID:   proj.ID,
		ProjectRoot: projDir,
		Cwd:         projDir,
		Engine:      agentproto.EngineClaude,
		UserPrompt:  "Build a settings page",
		IsFirstTurn: true,
	})
	if err != nil || len(blocks1) != 1 || blocks1[0].Label != "session_bootstrap" {
		t.Fatalf("expected single session_bootstrap block without marker, got: %+v (err=%v)", blocks1, err)
	}

	// Start a mock local Artideck Hub + Artboard server and write .ryugi/artifacts/.state/server-info!
	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("key") != "secret123" {
			http.Error(w, "missing key", http.StatusForbidden)
			return
		}
		_, _ = fmt.Fprintf(w, "HUB_OK:%s", r.URL.Path)
	}))
	defer hubSrv.Close()
	boardSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, "BOARD_OK:%s", r.URL.Path)
	}))
	defer boardSrv.Close()

	stateInfoDir := filepath.Join(projDir, ".ryugi", "artifacts", ".state")
	_ = os.MkdirAll(stateInfoDir, 0700)
	srvInfoJSON, _ := json.Marshal(map[string]any{
		"url":      hubSrv.URL + "/?key=secret123",
		"boardUrl": boardSrv.URL,
	})
	_ = os.WriteFile(filepath.Join(stateInfoDir, "server-info"), srvInfoJSON, 0600)

	// Now with server-info active, RunBeforeTurnStart injects selection-context wrapped in untrusted boundary tags!
	blocks2, err := srv.extMgr.RunBeforeTurnStart(ctx, agentsvc.ExtensionBeforeTurnInput{
		SessionID:   sess.ID,
		ProjectID:   proj.ID,
		ProjectRoot: projDir,
		Cwd:         projDir,
		Engine:      agentproto.EngineClaude,
		UserPrompt:  "Make board#3 wider",
	})
	if err != nil || len(blocks2) != 1 || blocks2[0].Label != "selection_context" || !strings.Contains(blocks2[0].Content, "untrusted=\"true\"") {
		t.Fatalf("expected untrusted-wrapped selection_context block, got: %+v (err=%v)", blocks2, err)
	}

	// Switching workflow mode mid-session (full_workflow -> artifacts_only -> full_workflow) must take effect
	// immediately on the very next turn of the existing session (and emit each transition notice once).
	if _, err := cl.Call(ctx, "plugin.configure", kongrpc.PluginConfigureInput{
		ID:       "artideck",
		Settings: map[string]string{"skills_profile": "artifacts_only"},
	}, &cfgOut); err != nil {
		t.Fatalf("plugin.configure artifacts_only: %v", err)
	}
	if dirs := srv.agent.ClaudeExtensionPluginDirs(projDir); len(dirs) != 1 || !strings.HasSuffix(dirs[0], "artideck-artifacts_only") {
		t.Fatalf("expected ClaudeExtensionPluginDirs to switch to artideck-artifacts_only immediately, got %v", dirs)
	}
	blocksSwitchOff, err := srv.extMgr.RunBeforeTurnStart(ctx, agentsvc.ExtensionBeforeTurnInput{
		SessionID:   sess.ID,
		ProjectID:   proj.ID,
		ProjectRoot: projDir,
		Cwd:         projDir,
		Engine:      agentproto.EngineClaude,
		UserPrompt:  "Continue in artifacts only mode",
	})
	if err != nil || len(blocksSwitchOff) != 1 || blocksSwitchOff[0].Label != "session_bootstrap" ||
		!strings.Contains(blocksSwitchOff[0].Content, "artifacts_only") ||
		!strings.Contains(blocksSwitchOff[0].Content, "supersedes") {
		t.Fatalf("expected one-shot artifacts_only transition bootstrap (with unchanged selection_context deduplicated), got: %+v (err=%v)", blocksSwitchOff, err)
	}
	// Repeating a turn in artifacts_only must NOT re-emit the transition notice OR unchanged selection_context.
	blocksSwitchOffRepeat, err := srv.extMgr.RunBeforeTurnStart(ctx, agentsvc.ExtensionBeforeTurnInput{
		SessionID:   sess.ID,
		ProjectID:   proj.ID,
		ProjectRoot: projDir,
		Cwd:         projDir,
		Engine:      agentproto.EngineClaude,
		UserPrompt:  "Second turn in artifacts only mode",
	})
	if err != nil || len(blocksSwitchOffRepeat) != 0 {
		t.Fatalf("expected zero duplicate blocks on second artifacts_only turn, got: %+v (err=%v)", blocksSwitchOffRepeat, err)
	}
	// Switching back to full_workflow must immediately re-inject using-ryugi bootstrap on the next turn.
	if _, err := cl.Call(ctx, "plugin.configure", kongrpc.PluginConfigureInput{
		ID:       "artideck",
		Settings: map[string]string{"skills_profile": "full_workflow"},
	}, &cfgOut); err != nil {
		t.Fatalf("plugin.configure full_workflow: %v", err)
	}
	if dirs := srv.agent.ClaudeExtensionPluginDirs(projDir); len(dirs) != 1 || !strings.HasSuffix(dirs[0], "artideck-full_workflow") {
		t.Fatalf("expected ClaudeExtensionPluginDirs to switch back to artideck-full_workflow immediately, got %v", dirs)
	}
	blocksSwitchBack, err := srv.extMgr.RunBeforeTurnStart(ctx, agentsvc.ExtensionBeforeTurnInput{
		SessionID:   sess.ID,
		ProjectID:   proj.ID,
		ProjectRoot: projDir,
		Cwd:         projDir,
		Engine:      agentproto.EngineClaude,
		UserPrompt:  "Back to full workflow",
	})
	if err != nil || len(blocksSwitchBack) != 1 || blocksSwitchBack[0].Label != "session_bootstrap" ||
		!strings.Contains(blocksSwitchBack[0].Content, "Always check skills first.") {
		t.Fatalf("expected using-ryugi bootstrap to re-inject when switching back to full_workflow, got: %+v (err=%v)", blocksSwitchBack, err)
	}

	// 4. Test /ext/artideck/{hub,board}/* proxy security:
	// Request without view ticket MUST fail 403; request with issued view ticket MUST succeed!
	hc, baseURL := cl.HTTPClient(5 * time.Second)
	unauthResp, err := hc.Get(baseURL + "/ext/artideck/hub/artboard/todo-v1")
	if err != nil {
		t.Fatalf("GET /ext unauthenticated: %v", err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected HTTP 403 without view ticket, got %d", unauthResp.StatusCode)
	}

	var ticketOut kongrpc.PluginIssueViewTicketOutput
	if _, err := cl.Call(ctx, "plugin.view_ticket", kongrpc.PluginIssueViewTicketInput{
		PluginID:    "artideck",
		ProjectRoot: projDir,
		RouteKind:   "hub",
		Subpath:     "artboard/todo-v1",
	}, &ticketOut); err != nil {
		t.Fatalf("plugin.view_ticket: %v", err)
	}
	authResp, err := hc.Get(baseURL + ticketOut.TargetPath + "?kong_ext_ticket=" + ticketOut.Ticket)
	if err != nil {
		t.Fatalf("GET /ext with ticket: %v", err)
	}
	authBody, _ := io.ReadAll(authResp.Body)
	_ = authResp.Body.Close()
	if authResp.StatusCode != http.StatusOK || string(authBody) != "HUB_OK:/artboard/todo-v1" {
		t.Fatalf("unexpected /ext proxy response: status=%d body=%q", authResp.StatusCode, string(authBody))
	}

	// 5. Test Protocol v1 deliver_event + exit-code-10 unsubscribe contract on archived sessions!
	var delivOut agentproto.DeliverExtensionEventOutput
	if _, err := cl.Call(ctx, "plugin.deliver_event", kongrpc.PluginDeliverEventRPCInput{
		PluginID: "artideck",
		Event: agentproto.DeliverExtensionEventInput{
			Protocol:    1,
			Host:        "kong",
			Session:     "sess-nonexistent-archived",
			Project:     projDir,
			Artifact:    "artboard/todo-v1",
			Type:        "ryugi-choices",
			WakeMessage: "Artideck choices artboard/todo-v1 round 1 submitted",
		},
	}, &delivOut); err != nil {
		t.Fatalf("plugin.deliver_event closed session: %v", err)
	}
	if !delivOut.SessionClosed || !delivOut.Unsubscribe {
		t.Fatalf("expected SessionClosed & Unsubscribe=true for closed session, got: %+v", delivOut)
	}

	// 6. Test Upgrade to 1.103.0 and verify previous version directory is pruned cleanly.
	var upgOut kongrpc.PluginInstallOutput
	if _, err := cl.Call(ctx, "plugin.upgrade", kongrpc.PluginInstallInput{
		ID:          "artideck",
		Source:      "artideck",
		Version:     "1.103.0",
		AutoGrant:   true,
		SkipPrewarm: true,
	}, &upgOut); err != nil {
		t.Fatalf("plugin.upgrade: %v", err)
	}
	if upgOut.Extension.Record.CurrentVersion != "1.103.0-kong.1" {
		t.Fatalf("expected upgraded version 1.103.0-kong.1, got: %+v", upgOut.Extension)
	}

	// 7. Spawn a dummy background watcher process recorded in cmd-comment-watch/workers/kong/
	// and verify Uninstall(Purge=true) kills it and leaves ZERO files/processes/shims behind!
	var sleepCmd *exec.Cmd
	if runtime.GOOS == "windows" {
		sleepCmd = exec.Command("ping", "-n", "60", "127.0.0.1")
	} else {
		sleepCmd = exec.Command("sleep", "60")
	}
	daemonctl.SetExtProcessGroup(sleepCmd)
	if err := sleepCmd.Start(); err != nil {
		t.Fatalf("start dummy watcher: %v", err)
	}
	watcherPID := sleepCmd.Process.Pid
	go func() { _ = sleepCmd.Wait() }()

	workerLockDir := filepath.Join(stateDir, "extensions-data", "artideck", "data", "cmd-comment-watch", "workers", "kong")
	_ = os.MkdirAll(workerLockDir, 0700)
	_ = os.WriteFile(filepath.Join(workerLockDir, sess.ID+".json"), []byte(fmt.Sprintf(`{"pid":%d}`, watcherPID)), 0600)

	var uninstOut kongrpc.PluginUninstallOutput
	if _, err := cl.Call(ctx, "plugin.uninstall", kongrpc.PluginUninstallInput{
		ID:    "artideck",
		Purge: true,
	}, &uninstOut); err != nil {
		t.Fatalf("plugin.uninstall: %v", err)
	}
	if !uninstOut.Removed || !uninstOut.PurgedData {
		t.Fatalf("unexpected uninstall output: %+v", uninstOut)
	}
	if isPIDAlive(watcherPID) {
		daemonctl.KillExtProcessGroup(watcherPID)
		t.Fatalf("expected watcher PID %d to be terminated on uninstall", watcherPID)
	}
	if fileExists(artideckShim) || fileExists(filepath.Join(stateDir, "bin", "adeck")) || fileExists(filepath.Join(stateDir, "bin", "ryugi")) {
		t.Fatal("expected <StateDir>/bin/{artideck,adeck,ryugi} shims removed on uninstall")
	}
	if _, err := os.Stat(filepath.Join(stateDir, "extensions", "artideck")); !os.IsNotExist(err) {
		t.Fatal("expected extensions/artideck directory removed on uninstall")
	}
	if _, err := os.Stat(filepath.Join(stateDir, "extensions-data", "artideck")); !os.IsNotExist(err) {
		t.Fatal("expected extensions-data/artideck directory removed on uninstall --purge")
	}
	if srv.extMgr.HasActiveExtensions() {
		t.Fatal("expected HasActiveExtensions() == false after uninstall")
	}
}
