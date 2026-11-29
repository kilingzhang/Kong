package servercli

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongd"
	"kong/internal/kongrpc"
)

func runServerCLIWithIO(t *testing.T, stdinText string, args ...string) (int, string, string) {
	t.Helper()
	origStdin, origStdout, origStderr := os.Stdin, os.Stdout, os.Stderr
	defer func() {
		os.Stdin, os.Stdout, os.Stderr = origStdin, origStdout, origStderr
	}()

	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inW.WriteString(stdinText); err != nil {
		t.Fatal(err)
	}
	_ = inW.Close()

	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}

	os.Stdin = inR
	os.Stdout = outW
	os.Stderr = errW

	var outBuf, errBuf bytes.Buffer
	outDone := make(chan struct{})
	errDone := make(chan struct{})
	go func() {
		_, _ = io.Copy(&outBuf, outR)
		close(outDone)
	}()
	go func() {
		_, _ = io.Copy(&errBuf, errR)
		close(errDone)
	}()

	matched, code := Run(append([]string{"kong"}, args...))
	_ = outW.Close()
	_ = errW.Close()
	_ = inR.Close()
	<-outDone
	<-errDone
	_ = outR.Close()
	_ = errR.Close()

	if !matched {
		t.Fatalf("expected servercli.Run(%v) to match", args)
	}
	return code, outBuf.String(), errBuf.String()
}

func TestPluginCLIPackInstallDoctorDeliverEventAndUninstall(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell test")
	}

	t.Setenv("KONG_STATE_DIR", "")
	t.Setenv("KONG_SERVER_SOCK", "")
	t.Setenv("KONG_SERVER", "")

	// 1. Prepare a minimal upstream-shaped Artideck directory and test `kong plugin pack`.
	srcDir := filepath.Join(t.TempDir(), "artideck-src")
	mustWrite := func(rel string, mode os.FileMode, content string) {
		p := filepath.Join(srcDir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	mustWrite("LICENSE", 0o644, "Artideck License 1.1\nCopyright (c) 2026 Innei\n")
	mustWrite(".claude-plugin/plugin.json", 0o644, `{"name":"ryugi","version":"1.102.9"}`)
	for _, sk := range []string{"using-ryugi", "artifacts", "artboard"} {
		mustWrite(filepath.Join("skills", sk, "SKILL.md"), 0o644, "---\nname: "+sk+"\ndescription: test\n---\n")
	}
	mustWrite("hooks/session-start", 0o755, "#!/bin/sh\nprintf '{}'\n")
	mustWrite("hooks/selection-context.cjs", 0o644, "process.stdout.write('{}');\n")
	mustWrite("skills/artifacts/app/ryugi.cjs", 0o755, "#!/usr/bin/env node\nconsole.log('1.102.9');\n")
	mustWrite("skills/artifacts/app/cmd-comment-watch.cjs", 0o644, "process.exit(0);\n")

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("KONG_EXT_TRUSTED_PUBKEYS", "cli-test-key="+base64.StdEncoding.EncodeToString(pub))

	outDir := t.TempDir()
	code, packOut, packErr := runServerCLIWithIO(t, "",
		"plugin", "pack",
		"--artideck-overlay",
		"--out", outDir,
		"--key-id", "cli-test-key",
		"--signing-key-hex", hex.EncodeToString(priv),
		srcDir,
	)
	if code != 0 {
		t.Fatalf("plugin pack failed (code=%d): stderr=%s stdout=%s", code, packErr, packOut)
	}
	var packRes struct {
		Archive     string `json:"archive"`
		Attestation string `json:"attestation"`
	}
	if err := json.Unmarshal([]byte(packOut), &packRes); err != nil {
		t.Fatalf("unmarshal pack output: %v (%s)", err, packOut)
	}
	if _, err := os.Stat(packRes.Archive); err != nil {
		t.Fatalf("packed archive missing: %v", err)
	}
	if _, err := os.Stat(packRes.Attestation); err != nil {
		t.Fatalf("attestation sidecar missing: %v", err)
	}

	// 2. Boot an isolated kongd server on a short Unix socket.
	stateDir, err := os.MkdirTemp("/tmp", "kngcli-*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(stateDir)

	srv, err := kongd.NewServer(daemonctl.Config{
		StateDir:       stateDir,
		DisableMCPHTTP: true,
	}, nil)
	if err != nil {
		t.Fatalf("kongd.NewServer: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	doneCh := make(chan error, 1)
	go func() { doneCh <- srv.Run(ctx) }()
	defer func() {
		srv.Shutdown()
		cancel()
		select {
		case <-doneCh:
		case <-time.After(3 * time.Second):
		}
	}()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		c, cErr := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{Config: daemonctl.Config{StateDir: stateDir}})
		if cErr == nil {
			c.Close(ctx)
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	// 3. Catalog
	if rc, out, errStr := runServerCLIWithIO(t, "", "plugin", "catalog", "--state-dir", stateDir); rc != 0 || !strings.Contains(out, `"id": "artideck"`) {
		t.Fatalf("plugin catalog failed (rc=%d): out=%s err=%s", rc, out, errStr)
	}

	// 4. Install local packed archive
	if rc, out, errStr := runServerCLIWithIO(t, "", "plugin", "install", "--state-dir", stateDir, "--allow-local", "--skip-prewarm", "--yes", packRes.Archive); rc != 0 {
		t.Fatalf("plugin install failed (rc=%d): out=%s err=%s", rc, out, errStr)
	}

	// 5. Configure workflow mode
	if rc, out, errStr := runServerCLIWithIO(t, "", "plugin", "configure", "--state-dir", stateDir, "--profile", "artifacts_only", "artideck"); rc != 0 || !strings.Contains(out, "artifacts_only") {
		t.Fatalf("plugin configure failed (rc=%d): out=%s err=%s", rc, out, errStr)
	}

	// 6. Doctor
	rc, docOut, docErr := runServerCLIWithIO(t, "", "plugin", "doctor", "--state-dir", stateDir, "artideck")
	if rc != 0 {
		t.Fatalf("plugin doctor failed (rc=%d): out=%s err=%s", rc, docOut, docErr)
	}
	var docParsed kongrpc.PluginDoctorOutput
	if err := json.Unmarshal([]byte(docOut), &docParsed); err != nil {
		t.Fatalf("unmarshal doctor output: %v (%s)", err, docOut)
	}
	if len(docParsed.Checks) < 4 {
		t.Fatalf("expected >=4 doctor checks, got %+v", docParsed)
	}

	// 7. Deliver-event for closed/nonexistent session -> MUST return exit code 10 (Unsubscribe) for Artideck cmd-comment-watch.cjs!
	protoV1 := `{"protocol":1,"host":"kong","session":"sess-nonexistent-closed","project":"/tmp/demo","artifact":"document/spec","type":"comment_batch","wakeMessage":"LGTM"}`
	rcUnsub, _, _ := runServerCLIWithIO(t, protoV1, "plugin", "deliver-event", "--state-dir", stateDir, "--plugin", "artideck")
	if rcUnsub != agentproto.ExitCodeExtensionUnsubscribe {
		t.Fatalf("expected exit code %d (Unsubscribe) for closed session, got %d", agentproto.ExitCodeExtensionUnsubscribe, rcUnsub)
	}

	// Use the managed monitor's command and pin delivery to its owning daemon.
	hosts, err := os.ReadFile(filepath.Join(stateDir, "extensions-data", "artideck", "hosts.json"))
	if err != nil {
		t.Fatal(err)
	}
	var generated struct {
		Hosts map[string]struct{ Command []string } `json:"hosts"`
	}
	if err := json.Unmarshal(hosts, &generated); err != nil {
		t.Fatal(err)
	}
	command := generated.Hosts["kong"].Command
	if len(command) < 2 {
		t.Fatalf("missing delivery command in %s", hosts)
	}
	root := t.TempDir()
	project, _, err := srv.AgentService().AddProject("Artideck CLI", root)
	if err != nil {
		t.Fatal(err)
	}
	session, _, err := srv.AgentService().CreateSession(project.ID, "Artideck CLI", "", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("KONG_SERVER", "tcp://127.0.0.1:1")
	t.Setenv("KONG_SERVER_SOCK", filepath.Join(t.TempDir(), "wrong.sock"))
	submitted := fmt.Sprintf(`{"protocol":1,"host":"kong","session":%q,"project":%q,"artifact":"document/review","type":"ryugi-answers","delivery_mode":"notify_only","wakeMessage":"Artideck answers submitted.\nTheme → Dark","event":{"type":"ryugi-answers","project":%q,"artifact":"document/review","submit":"answers-1","questions":1}}`, session.ID, root, root)
	rc, receipt, detail := runServerCLIWithIO(t, submitted, command[1:]...)
	if rc != 0 || !strings.Contains(receipt, `"delivered":true`) {
		t.Fatalf("managed watcher delivery failed (rc=%d): %s %s", rc, receipt, detail)
	}
	var response agentproto.DeliverExtensionEventOutput
	if err := json.Unmarshal([]byte(receipt), &response); err != nil || response.SessionID != session.ID {
		t.Fatalf("watcher used wrong session: %s (%v)", receipt, err)
	}
	rc, receipt, detail = runServerCLIWithIO(t, submitted, command[1:]...)
	if rc != 0 || !strings.Contains(receipt, `"deduplicated":true`) {
		t.Fatalf("managed watcher duplicate failed (rc=%d): %s %s", rc, receipt, detail)
	}

	// Verify notify-artifact --prepare + --hook-json with --project-dir and ANTIGRAVITY_CONVERSATION_ID
	if _, err := srv.AgentService().UpdateSession(session.ID, func(st *agentproto.Session) {
		st.BindProviderThread(agentproto.DriverACP, "acp:antigravity", "", "75979b49-bcca-4c35-b794-fd94232355e7", 1)
	}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KONG_SESSION_ID", "")
	t.Setenv("ANTIGRAVITY_CONVERSATION_ID", "75979b49-bcca-4c35-b794-fd94232355e7")
	docXmlDir := filepath.Join(root, ".ryugi", "artifacts", "document", "hook-doc")
	if err := os.MkdirAll(docXmlDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(docXmlDir, "doc.xml"), []byte("<doc><h1>Hook Doc</h1></doc>"), 0o600); err != nil {
		t.Fatal(err)
	}
	rcPrep, prepJSON, prepErr := runServerCLIWithIO(t, "", "plugin", "notify-artifact", "--prepare", "--cwd", t.TempDir(), "--", "start", "--background", "--no-open", "--project-dir", root, "--artifact", "document/hook-doc")
	if rcPrep != 0 || strings.TrimSpace(prepJSON) == "" {
		t.Fatalf("notify-artifact --prepare failed (rc=%d): %s %s", rcPrep, prepJSON, prepErr)
	}
	rcHook, _, hookErr := runServerCLIWithIO(t, "", "plugin", "notify-artifact", "--state-dir", stateDir, "--server", "local", "--plugin", "artideck", "--hook-json", strings.TrimSpace(prepJSON))
	if rcHook != 0 {
		t.Fatalf("notify-artifact --hook-json failed (rc=%d): %s", rcHook, hookErr)
	}
	refs := srv.AgentService().SessionExtensionArtifactRefs(session.ID, "artideck")
	if len(refs) == 0 || refs[len(refs)-1] != "document/hook-doc" {
		t.Fatalf("expected document/hook-doc recorded on Antigravity session %s, got %v", session.ID, refs)
	}

	// Verify positional `-- <argv...>` preserves paths with spaces and notify-url falls back to cwd + provider thread ID.
	spacedRoot := filepath.Join(t.TempDir(), "My Spaced Project")
	if err := os.MkdirAll(filepath.Join(spacedRoot, ".ryugi", "artifacts", "document", "spaced-doc"), 0o700); err != nil {
		t.Fatal(err)
	}
	spacedProj, _, err := srv.AgentService().AddProject("Spaced Project", spacedRoot)
	if err != nil {
		t.Fatal(err)
	}
	spacedSess, _, err := srv.AgentService().CreateSession(spacedProj.ID, "Spaced Session", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.AgentService().UpdateSession(spacedSess.ID, func(st *agentproto.Session) {
		st.BindProviderThread(agentproto.DriverACP, "acp:antigravity", "", "spaced-conv-id-123", 1)
	}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANTIGRAVITY_CONVERSATION_ID", "spaced-conv-id-123")
	t.Setenv("KONG_PROJECT_ROOT", "")
	rcPos, _, posErr := runServerCLIWithIO(t, "", "plugin", "notify-artifact", "--state-dir", stateDir, "--server", "local", "--plugin", "artideck", "--cwd", t.TempDir(), "--", "start", "--project-dir", spacedRoot, "--artifact", "document/spaced-doc")
	if rcPos != 0 {
		t.Fatalf("notify-artifact positional argv failed (rc=%d): %s", rcPos, posErr)
	}
	if gotRefs := srv.AgentService().SessionExtensionArtifactRefs(spacedSess.ID, "artideck"); len(gotRefs) == 0 || gotRefs[len(gotRefs)-1] != "document/spaced-doc" {
		t.Fatalf("expected document/spaced-doc recorded with spaced path, got %v", gotRefs)
	}

	origWD, _ := os.Getwd()
	if err := os.Chdir(spacedRoot); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origWD) }()
	rcURL, _, urlErr := runServerCLIWithIO(t, "", "plugin", "notify-url", "--state-dir", stateDir, "--server", "local", "http://127.0.0.1:27319/artboard/url-board?key=secret")
	if rcURL != 0 {
		t.Fatalf("notify-url failed (rc=%d): %s", rcURL, urlErr)
	}
	if gotRefs := srv.AgentService().SessionExtensionArtifactRefs(spacedSess.ID, "artideck"); len(gotRefs) < 2 || gotRefs[len(gotRefs)-1] != "artboard/url-board" {
		t.Fatalf("expected artboard/url-board recorded via notify-url cwd fallback, got %v", gotRefs)
	}

	// 8. Full zero-residue uninstall
	if rc, out, errStr := runServerCLIWithIO(t, "", "plugin", "uninstall", "--state-dir", stateDir, "--purge=true", "artideck"); rc != 0 {
		t.Fatalf("plugin uninstall failed (rc=%d): out=%s err=%s", rc, out, errStr)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "extensions", "artideck")); !os.IsNotExist(err) {
		t.Fatalf("expected extensions/artideck removed after uninstall, err=%v", err)
	}
}
