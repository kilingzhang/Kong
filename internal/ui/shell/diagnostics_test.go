package shell

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/resourcediag"
)

func TestDiagnosticResourceLogUsageAndClearRespectAllowlist(t *testing.T) {
	stateDir := t.TempDir()
	fh := newFakeHost()
	fh.serverSnap.StateDir = stateDir
	fh.prefs.Developer.Enabled = false
	ctl := New(fh)

	resourceDir := filepath.Join(stateDir, "resource-diagnostics")
	if err := os.Mkdir(resourceDir, 0700); err != nil {
		t.Fatal(err)
	}
	const record = "{}\n"
	names := []string{"server.jsonl", "server.previous.jsonl", "ui.jsonl", "ui.previous.jsonl", "unrelated.jsonl"}
	knownCount := len(names) - 1
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(resourceDir, name), []byte(record), 0600); err != nil {
			t.Fatal(err)
		}
	}
	expired := time.Now().Add(-8 * 24 * time.Hour)
	if err := os.Chtimes(filepath.Join(resourceDir, "ui.previous.jsonl"), expired, expired); err != nil {
		t.Fatal(err)
	}
	if bytes, count := diagnosticsUsage(stateDir); bytes != int64(knownCount*len(record)) || count != knownCount {
		t.Fatalf("expected usage for all four known files, got %d bytes in %d files", bytes, count)
	}
	if files := resourcediag.Files(stateDir); len(files) != knownCount-1 {
		t.Fatalf("export included an expired or unrelated resource log: %v", files)
	}
	if removed := ctl.clearDiagnosticLogs(); removed != knownCount {
		t.Fatalf("clear removed %d files, want %d", removed, knownCount)
	}
	if bytes, count := diagnosticsUsage(stateDir); bytes != 0 || count != 0 {
		t.Fatalf("expected cleared resource usage, got %d bytes in %d files", bytes, count)
	}
	if data, err := os.ReadFile(filepath.Join(resourceDir, "unrelated.jsonl")); err != nil || string(data) != record {
		t.Fatalf("clear modified an unrelated log: %q, %v", data, err)
	}

	linkedStateDir := t.TempDir()
	fh.serverSnap.StateDir = linkedStateDir
	if err := os.WriteFile(filepath.Join(resourceDir, "ui.jsonl"), []byte(record), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(resourceDir, filepath.Join(linkedStateDir, "resource-diagnostics")); err != nil {
		if errors.Is(err, os.ErrPermission) {
			t.Skipf("creating a directory symlink is unavailable: %v", err)
		}
		t.Fatal(err)
	}
	if bytes, count := diagnosticsUsage(linkedStateDir); bytes != 0 || count != 0 {
		t.Fatalf("usage traversed a linked directory: %d bytes in %d files", bytes, count)
	}
	if removed := ctl.clearDiagnosticLogs(); removed != 0 {
		t.Fatalf("clear traversed a linked directory and removed %d files", removed)
	}
	if data, err := os.ReadFile(filepath.Join(resourceDir, "ui.jsonl")); err != nil || string(data) != record {
		t.Fatalf("clear modified a file through a linked directory: %q, %v", data, err)
	}
}

func TestClearDiagnosticLogsRemovesClientBuildAndServerLogs(t *testing.T) {
	stateDir := t.TempDir()
	fh := newFakeHost()
	fh.serverSnap.StateDir = stateDir
	fh.prefs.Developer.Enabled = true
	ctl := New(fh)
	ctl.SyncDiagnosticsCollection()
	t.Cleanup(ctl.CloseDiagnostics)

	diagDir := filepath.Join(stateDir, "diagnostics")
	if err := os.WriteFile(filepath.Join(diagDir, "client-123.log.gz"), []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(diagDir, "builds"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(diagDir, "builds", "build.log"), []byte("old build"), 0600); err != nil {
		t.Fatal(err)
	}

	cfg, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	serverLog := cfg.LogPath()
	if err := os.MkdirAll(filepath.Dir(serverLog), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(serverLog, []byte("old server line\n"), 0600); err != nil {
		t.Fatal(err)
	}
	rotated := strings.TrimSuffix(serverLog, ".log") + "-123.log.gz"
	if err := os.WriteFile(rotated, []byte("gz"), 0600); err != nil {
		t.Fatal(err)
	}

	if removed := ctl.clearDiagnosticLogs(); removed < 4 {
		t.Fatalf("clearDiagnosticLogs removed %d files, want at least 4", removed)
	}

	for _, gone := range []string{
		filepath.Join(diagDir, "client-123.log.gz"),
		filepath.Join(diagDir, "builds", "build.log"),
		rotated,
	} {
		if _, statErr := os.Stat(gone); !os.IsNotExist(statErr) {
			t.Fatalf("expected %s to be deleted after clearDiagnosticLogs, got err=%v", gone, statErr)
		}
	}
	serverData, err := os.ReadFile(serverLog)
	if err != nil || len(serverData) != 0 {
		t.Fatalf("expected %s truncated to 0 bytes, got len=%d err=%v", serverLog, len(serverData), err)
	}
	logBytes, err := os.ReadFile(filepath.Join(diagDir, "client.log"))
	if err != nil {
		t.Fatalf("read client.log: %v", err)
	}
	logText := string(logBytes)
	if !strings.Contains(logText, `"event":"logs_cleared"`) {
		t.Fatalf("expected logs_cleared marker in the fresh client log:\n%s", logText)
	}
	if !strings.Contains(logText, `"event":"collection_started"`) {
		t.Fatalf("expected collection to restart after clearing:\n%s", logText)
	}
}

func TestPrepareGoCrashOutputRotatesPreviousTrace(t *testing.T) {
	stateDir := t.TempDir()
	f1, path1, err := prepareGoCrashOutputFile(stateDir)
	if err != nil {
		t.Fatalf("first prepareGoCrashOutputFile: %v", err)
	}
	if _, err := f1.WriteString("panic: simulated trace\n"); err != nil {
		_ = f1.Close()
		t.Fatalf("write simulated crash: %v", err)
	}
	_ = f1.Close()

	f2, path2, err := prepareGoCrashOutputFile(stateDir)
	if err != nil {
		t.Fatalf("second prepareGoCrashOutputFile: %v", err)
	}
	_ = f2.Close()
	if path1 != path2 {
		t.Fatalf("crash output path changed: %q vs %q", path1, path2)
	}
	rotated, err := os.ReadFile(path1 + ".1")
	if err != nil {
		t.Fatalf("expected rotated go-crash.log.1: %v", err)
	}
	if string(rotated) != "panic: simulated trace\n" {
		t.Fatalf("unexpected rotated content: %q", string(rotated))
	}
	fresh, err := os.ReadFile(path2)
	if err != nil {
		t.Fatalf("read fresh go-crash.log: %v", err)
	}
	if len(fresh) != 0 {
		t.Fatalf("expected fresh go-crash.log to be empty, got %d bytes", len(fresh))
	}
}

// MyGo takes the runtime's crash output as the app starts to run. The panic has
// to reach Kong's own log all the same, for the next launch reports from there.
func TestGoCrashOutputIsTakenBackOnceTheAppIsReady(t *testing.T) {
	if stateDir := os.Getenv("KONG_TEST_CRASH_STATE_DIR"); stateDir != "" {
		fh := newFakeHost()
		fh.serverSnap.StateDir = stateDir
		ctl := New(fh)
		ctl.InstallGoCrashOutput()
		mygoLog, err := os.Create(filepath.Join(stateDir, "mygo-crash.log"))
		if err != nil {
			t.Fatal(err)
		}
		if err := debug.SetCrashOutput(mygoLog, debug.CrashOptions{}); err != nil {
			t.Fatal(err)
		}
		ctl.InstallGoCrashOutput()
		done := make(chan struct{})
		go func() { panic("simulated UI panic") }()
		<-done
	}
	stateDir := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$")
	cmd.Env = append(os.Environ(), "KONG_TEST_CRASH_STATE_DIR="+stateDir)
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("the child did not crash:\n%s", out)
	}
	// The next launch rotates the log and finds the crash in it.
	f, _, err := prepareGoCrashOutputFile(stateDir)
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	found := detectPendingCrashReport(DetectCrashOpts{StateDir: stateDir, Now: time.Now()})
	if found == nil || !strings.Contains(found.Trace, "simulated UI panic") {
		t.Fatalf("the next launch did not find the crash: %+v", found)
	}
}

func TestControlRPCDiagnosticOmitsRawError(t *testing.T) {
	logFile, err := os.Create(filepath.Join(t.TempDir(), "client.log"))
	if err != nil {
		t.Fatal(err)
	}
	defer logFile.Close()
	ctl := New(newFakeHost())
	ctl.Diag.LogFile = logFile
	ctl.Diag.enabled.Store(true)
	const rawError = "provider error contains request content"
	ctl.RecordControlFailure("local", kongrpc.ClientFailure{
		Method: "agent.sidechat.create", Stage: "response_error",
		RequestID: "17", ClientID: "client-42", Duration: time.Second,
		Err: kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, rawError),
	})
	data, err := os.ReadFile(logFile.Name())
	if err != nil {
		t.Fatal(err)
	}
	var event map[string]any
	if err := json.Unmarshal(data, &event); err != nil {
		t.Fatalf("invalid JSON diagnostic: %v", err)
	}
	if event["category"] != "control_rpc" || event["event"] != "request_failed" ||
		event["method"] != "agent.sidechat.create" || event["stage"] != "response_error" ||
		event["request_id"] != "17" || event["client_id"] != "client-42" ||
		event["code"] != kongproto.ErrCodeBadRequest || event["status"] != float64(400) {
		t.Fatalf("missing RPC fields: %+v", event)
	}
	if strings.Contains(string(data), rawError) {
		t.Fatal("diagnostic included the raw RPC error body")
	}
}

func TestDiagnosticLogRotationCompresses(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "client.log")
	file, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	fixed := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	runtime := &DiagnosticsRuntime{
		logDir:        dir,
		logPath:       logPath,
		LogFile:       file,
		maxFileBytes:  256,
		maxTotalBytes: 4096,
		retention:     24 * time.Hour,
		now:           func() time.Time { return fixed },
		logDay:        fixed.Format("2006-01-02"),
	}
	runtime.enabled.Store(true)
	for i := 0; i < 20; i++ {
		runtime.writeEntry("test", "event", map[string]any{"message": strings.Repeat("x", 80), "n": i})
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	compressed := 0
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".log.gz") {
			continue
		}
		compressed++
		path := filepath.Join(dir, entry.Name())
		raw, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		reader, err := gzip.NewReader(raw)
		if err != nil {
			_ = raw.Close()
			t.Fatalf("rotated log %s is not valid gzip: %v", entry.Name(), err)
		}
		_, _ = io.Copy(io.Discard, reader)
		_ = reader.Close()
		_ = raw.Close()
	}
	if compressed == 0 {
		t.Fatal("expected at least one compressed rotated log")
	}
}

func TestDiagnosticLogPruneHonorsRetentionAndCap(t *testing.T) {
	dir := t.TempDir()
	active := filepath.Join(dir, "client.log")
	if err := os.WriteFile(active, []byte("active"), 0600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		path := filepath.Join(dir, fmt.Sprintf("client-%d.log", i))
		if err := os.WriteFile(path, bytes.Repeat([]byte("x"), 1000), 0600); err != nil {
			t.Fatal(err)
		}
		mod := now.Add(-time.Duration(i) * time.Hour)
		if err := os.Chtimes(path, mod, mod); err != nil {
			t.Fatal(err)
		}
	}
	expired := filepath.Join(dir, "client-expired.log")
	if err := os.WriteFile(expired, bytes.Repeat([]byte("old"), 10), 0600); err != nil {
		t.Fatal(err)
	}
	old := now.Add(-48 * time.Hour)
	if err := os.Chtimes(expired, old, old); err != nil {
		t.Fatal(err)
	}

	runtime := &DiagnosticsRuntime{
		logDir:        dir,
		logPath:       active,
		maxTotalBytes: 2500,
		retention:     24 * time.Hour,
	}
	runtime.pruneLocked(now)

	if _, err := os.Stat(expired); !os.IsNotExist(err) {
		t.Fatalf("expired log was not removed: %v", err)
	}
	total := int64(0)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			continue
		}
		total += info.Size()
	}
	if total > 2500 {
		t.Fatalf("diagnostics total %d exceeds cap 2500", total)
	}
}
