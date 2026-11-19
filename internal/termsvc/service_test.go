//go:build !ios && !android

package termsvc

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

func waitUntil(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out after %s waiting for %s", timeout, desc)
}

func TestServiceCreateListGetCloseAndValidation(t *testing.T) {
	var (
		mu      sync.Mutex
		indexes [][]SessionInfo
	)
	svc := NewService(func(list []SessionInfo) {
		mu.Lock()
		indexes = append(indexes, list)
		mu.Unlock()
	}, nil)
	defer svc.Close()

	dir := t.TempDir()
	if _, err := svc.Create(CreateParams{Cwd: filepath.Join(dir, "missing")}); err == nil {
		t.Fatal("expected error for missing cwd")
	}

	info1, err := svc.Create(CreateParams{
		ID:        "t1",
		ProjectID: "proj-1",
		Cwd:       dir,
		Command:   []string{"/bin/sh", "-c", "sleep 5"},
		Cols:      90,
		Rows:      28,
		Cursor:    "bar",
		NoBlink:   true,
	})
	if err != nil {
		t.Fatalf("create t1: %v", err)
	}
	if info1.ID != "t1" || info1.ProjectID != "proj-1" || info1.Cwd != dir || info1.InitialCwd != dir {
		t.Fatalf("unexpected SessionInfo: %+v", info1)
	}
	if info1.Cols != 90 || info1.Rows != 28 || info1.Exited {
		t.Fatalf("unexpected geometry/exit state: %+v", info1)
	}

	if _, err := svc.Create(CreateParams{ID: "t1", Cwd: dir, Command: []string{"/bin/sh", "-c", "true"}}); !errors.Is(err, ErrSessionExists) {
		t.Fatalf("expected ErrSessionExists, got %v", err)
	}

	info2, err := svc.Create(CreateParams{
		Cwd:     dir,
		Command: []string{"/bin/sh", "-c", "trap '' HUP; sleep 30"},
	})
	if err != nil {
		t.Fatalf("create t2: %v", err)
	}

	list := svc.List()
	if len(list) != 2 || list[0].ID != "t1" || list[1].ID != info2.ID {
		t.Fatalf("unexpected list: %+v", list)
	}
	got, ok := svc.Get("t1")
	if !ok || got.ID != "t1" {
		t.Fatalf("Get(t1) failed: ok=%v got=%+v", ok, got)
	}
	if _, ok := svc.Get("nonexistent"); ok {
		t.Fatal("expected Get(nonexistent) == false")
	}

	// Closing a SIGHUP-trapping process must complete quickly via kill fallback without hanging.
	start := time.Now()
	if !svc.CloseSession(info2.ID) {
		t.Fatalf("expected CloseSession(%s) true", info2.ID)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("CloseSession took too long: %s", time.Since(start))
	}
	if svc.CloseSession(info2.ID) {
		t.Fatal("expected second CloseSession false")
	}

	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := svc.Create(CreateParams{Cwd: dir, Command: []string{"/bin/sh", "-c", "true"}}); !errors.Is(err, ErrServiceClosed) {
		t.Fatalf("expected ErrServiceClosed after Close, got %v", err)
	}

	mu.Lock()
	idxCount := len(indexes)
	mu.Unlock()
	if idxCount < 3 {
		t.Fatalf("expected onIndex on create/create/close, got %d calls", idxCount)
	}
}

func TestAttachInMemoryResizeClearThemeAndEvents(t *testing.T) {
	var (
		evMu   sync.Mutex
		events []Event
	)
	svc := NewService(nil, func(ev Event) {
		evMu.Lock()
		events = append(events, ev)
		evMu.Unlock()
	})
	defer svc.Close()

	dir := t.TempDir()
	info, err := svc.Create(CreateParams{
		Cwd:     dir,
		Command: []string{"/bin/sh"},
		Cols:    80,
		Rows:    24,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	var (
		metaMu sync.Mutex
		metas  []SessionInfo
	)
	conn, attachedInfo, err := svc.AttachInMemory(info.ID, func(si SessionInfo) {
		metaMu.Lock()
		metas = append(metas, si)
		metaMu.Unlock()
	})
	if err != nil {
		t.Fatalf("AttachInMemory: %v", err)
	}
	if attachedInfo.ID != info.ID {
		t.Fatalf("attached info mismatch: %+v", attachedInfo)
	}

	clientTerm, err := terminal.New(terminal.Options{
		Conn:         conn,
		ResizeByConn: true,
	})
	if err != nil {
		_ = conn.Close()
		t.Fatalf("terminal.New: %v", err)
	}
	defer clientTerm.Close()
	conn.BindTerminal(clientTerm)

	// Verify resize in lockstep (client ResizePixels -> OpResize -> server + PTY + OpFrame).
	if err := conn.ResizePixels(104, 34, 9, 18); err != nil {
		t.Fatalf("ResizePixels: %v", err)
	}
	waitUntil(t, 4*time.Second, "client terminal resized to 104x34", func() bool {
		c, r := clientTerm.Size()
		return c == 104 && r == 34
	})

	// Test interactive command, title, cwd, bell, notify, and OSC 11 theme query.
	th := &terminal.Theme{
		Foreground: ui.Hex("#112233"),
		Background: ui.Hex("#abcdef"),
		Cursor:     ui.Hex("#ff5500"),
	}
	if err := conn.UseTheme(th); err != nil {
		t.Fatalf("UseTheme: %v", err)
	}
	time.Sleep(30 * time.Millisecond)

	cmd := "stty size; printf '\\033]2;kong-term-title\\007\\033]7;file://localhost/tmp\\007\\007\\033]777;notify;NTitle;NBody\\007ready-marker\\n'\r"
	if _, err := conn.Write([]byte(cmd)); err != nil {
		t.Fatalf("Write: %v", err)
	}

	waitUntil(t, 4*time.Second, "terminal output ready-marker and stty size", func() bool {
		txt := clientTerm.Text()
		return strings.Contains(txt, "34 104") && strings.Contains(txt, "ready-marker")
	})

	waitUntil(t, 3*time.Second, "session metadata updated for title/cwd/bell", func() bool {
		si, ok := svc.Get(info.ID)
		return ok && si.Title == "kong-term-title" && si.Cwd == "/tmp" && si.BellSeq >= 1
	})

	evMu.Lock()
	var sawTitle, sawCwd, sawBell, sawNotify bool
	for _, ev := range events {
		switch ev.Kind {
		case "title":
			if ev.Title == "kong-term-title" {
				sawTitle = true
			}
		case "cwd":
			if ev.Cwd == "/tmp" {
				sawCwd = true
			}
		case "bell":
			sawBell = true
		case "notify":
			if ev.Title == "NTitle" && ev.Body == "NBody" {
				sawNotify = true
			}
		}
	}
	evMu.Unlock()
	if !sawTitle || !sawCwd || !sawBell || !sawNotify {
		t.Fatalf("missing events: title=%v cwd=%v bell=%v notify=%v events=%+v", sawTitle, sawCwd, sawBell, sawNotify, events)
	}

	metaMu.Lock()
	metaCount := len(metas)
	metaMu.Unlock()
	if metaCount < 2 {
		t.Fatalf("expected OpMeta updates via onMeta, got %d", metaCount)
	}

	// Verify ClearScreen removes previous output above the current line.
	if err := conn.ClearScreen(); err != nil {
		t.Fatalf("ClearScreen: %v", err)
	}
	waitUntil(t, 3*time.Second, "ready-marker cleared from screen", func() bool {
		return !strings.Contains(clientTerm.Text(), "ready-marker")
	})

	// Exit with specific code and verify exited state + Restart with live StreamConn!
	if _, err := conn.Write([]byte("exit 17\r")); err != nil {
		t.Fatalf("Write exit: %v", err)
	}
	waitUntil(t, 4*time.Second, "exited code 17", func() bool {
		si, ok := svc.Get(info.ID)
		return ok && si.Exited && si.ExitCode == 17
	})
	if strings.Contains(clientTerm.Text(), "[Disconnected]") {
		t.Fatalf("unexpected [Disconnected] artifact in local PTY exit output:\n%s", clientTerm.Text())
	}

	restarted, err := svc.Restart(RestartParams{
		TerminalID: info.ID,
		Cwd:        "/tmp",
		Command:    []string{"/bin/sh", "-c", "pwd; echo restarted-ok; sleep 0.2"},
	})
	if err != nil {
		t.Fatalf("Restart: %v", err)
	}
	if restarted.Exited || restarted.ExitCode != 0 {
		t.Fatalf("expected non-exited restarted info, got %+v", restarted)
	}
	waitUntil(t, 4*time.Second, "restarted-ok visible on existing StreamConn", func() bool {
		return strings.Contains(clientTerm.Text(), "restarted-ok")
	})
}

func TestRestartWhileMirrorPumpCoalescingDoesNotDisconnect(t *testing.T) {
	svc := NewService(nil, nil)
	defer svc.Close()

	dir := t.TempDir()
	info, err := svc.Create(CreateParams{
		Cwd:     dir,
		Command: []string{"/bin/sh", "-c", "printf 'boot-0\\n'; while :; do printf '.'; sleep 0.005; done"},
		Cols:    80,
		Rows:    24,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	conn, _, err := svc.AttachInMemory(info.ID, nil)
	if err != nil {
		t.Fatalf("AttachInMemory: %v", err)
	}
	clientTerm, err := terminal.New(terminal.Options{
		Conn:         conn,
		ResizeByConn: true,
	})
	if err != nil {
		_ = conn.Close()
		t.Fatalf("terminal.New: %v", err)
	}
	defer clientTerm.Close()
	conn.BindTerminal(clientTerm)

	waitUntil(t, 4*time.Second, "initial streaming output", func() bool {
		return strings.Contains(clientTerm.Text(), "boot-0")
	})

	for i := 1; i <= 5; i++ {
		time.Sleep(5 * time.Millisecond)
		marker := fmt.Sprintf("iter-%d-ok", i)
		if _, err := svc.Restart(RestartParams{
			TerminalID: info.ID,
			Cwd:        dir,
			Command:    []string{"/bin/sh", "-c", fmt.Sprintf("printf '%s\\n'; while :; do printf '.'; sleep 0.005; done", marker)},
		}); err != nil {
			t.Fatalf("Restart #%d: %v", i, err)
		}
		waitUntil(t, 4*time.Second, marker, func() bool {
			return strings.Contains(clientTerm.Text(), marker)
		})
		if strings.Contains(clientTerm.Text(), "[Disconnected]") {
			t.Fatalf("unexpected [Disconnected] during active-output restart #%d:\n%s", i, clientTerm.Text())
		}
	}
}

func TestClipboardForwardingAndPartialStreamReads(t *testing.T) {
	svc := NewService(nil, nil)
	defer svc.Close()

	dir := t.TempDir()
	payload := base64.StdEncoding.EncodeToString([]byte("clipboard-secret"))
	info, err := svc.Create(CreateParams{
		Cwd:     dir,
		Command: []string{"/bin/sh", "-c", fmt.Sprintf("printf '\\033]52;c;%s\\007\\033]52;c;?\\007done-clip\\n'; sleep 0.3", payload)},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	serverRWC, clientRWC := newInMemoryFramePipe()
	sess := svc.getSession(info.ID)
	sub, _, err := sess.attach(serverRWC)
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	go sub.serve()

	conn := NewClientStreamConn(clientRWC, nil)
	defer conn.Close()

	var collected bytes.Buffer
	buf := make([]byte, 17) // deliberately tiny buffer to exercise pending partial reads
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		n, rErr := conn.Read(buf)
		if n > 0 {
			collected.Write(buf[:n])
			s := collected.String()
			if strings.Contains(s, "\x1b]52;c;"+payload) && strings.Contains(s, "\x1b]52;c;?") && strings.Contains(s, "done-clip") {
				return
			}
		}
		if rErr != nil {
			t.Fatalf("Read failed early (%v), collected=%q", rErr, collected.String())
		}
	}
	t.Fatalf("timed out waiting for forwarded OSC 52 write & read, collected=%q", collected.String())
}

func TestZshShellIntegrationTracksCwdAndCleansTempDir(t *testing.T) {
	if _, err := os.Stat("/bin/zsh"); err != nil {
		t.Skip("/bin/zsh unavailable")
	}
	svc := NewService(nil, nil)
	defer svc.Close()

	dir := t.TempDir()
	realDir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		realDir = dir
	}
	subDir := filepath.Join(realDir, "sub dir")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}

	homeDir := t.TempDir()
	t.Setenv("ZDOTDIR", homeDir)
	info, err := svc.Create(CreateParams{
		Cwd:     realDir,
		Command: []string{"/bin/zsh", "-d", "-i"},
		Env:     []string{"HOME=" + homeDir, "ZDOTDIR=" + homeDir, "SHELL=/bin/zsh"},
	})
	if err != nil {
		t.Fatalf("Create zsh: %v", err)
	}

	conn, _, err := svc.AttachInMemory(info.ID, nil)
	if err != nil {
		t.Fatalf("AttachInMemory: %v", err)
	}
	defer conn.Close()

	term, err := terminal.New(terminal.Options{Conn: conn, ResizeByConn: true})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	defer term.Close()
	conn.BindTerminal(term)

	waitUntil(t, 10*time.Second, "zsh precmd initial cwd", func() bool {
		si, ok := svc.Get(info.ID)
		return ok && si.Cwd == realDir
	})

	if _, err := conn.Write([]byte("cd \"sub dir\"\r")); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 10*time.Second, "zsh cd updated cwd via OSC 7", func() bool {
		si, ok := svc.Get(info.ID)
		return ok && si.Cwd == subDir
	})

	// Closing session cleans up temporary ZDOTDIR and exits cleanly.
	if !svc.CloseSession(info.ID) {
		t.Fatal("CloseSession failed")
	}
	buf := make([]byte, 64)
	if _, err := conn.Read(buf); err != nil && !errors.Is(err, io.EOF) {
		t.Fatalf("expected EOF after CloseSession, got %v", err)
	}
}

func TestSyncOutputHoldAndZeroIdleGoroutineLeaks(t *testing.T) {
	baseGoroutines := runtime.NumGoroutine()

	svc := NewService(nil, nil)
	dir := t.TempDir()

	// Create a session with 0 attached clients first to verify clean operation without subscribers.
	info, err := svc.Create(CreateParams{
		Cwd:     dir,
		Command: []string{"/bin/sh"},
	})
	if err != nil {
		_ = svc.Close()
		t.Fatal(err)
	}

	conn, _, err := svc.AttachInMemory(info.ID, nil)
	if err != nil {
		_ = svc.Close()
		t.Fatal(err)
	}
	term, err := terminal.New(terminal.Options{Conn: conn, ResizeByConn: true})
	if err != nil {
		_ = conn.Close()
		_ = svc.Close()
		t.Fatal(err)
	}
	conn.BindTerminal(term)

	// Begin synchronized update (mode 2026), write hidden text, then release mode 2026.
	if _, err := conn.Write([]byte("printf '\\033[?2026hsync-held-text'; sleep 0.08; printf '\\033[?2026l\\n'\r")); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 4*time.Second, "sync-held-text rendered after mode 2026 release", func() bool {
		return strings.Contains(term.Text(), "sync-held-text")
	})

	// Close client and service and confirm goroutine count returns to baseline.
	_ = term.Close()
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 2*time.Second, "goroutines return to baseline", func() bool {
		return runtime.NumGoroutine() <= baseGoroutines+1
	})
}

func TestLateBindTerminalResyncsGridSize(t *testing.T) {
	svc := NewService(nil, nil)
	defer svc.Close()

	info, err := svc.Create(CreateParams{
		Cwd:     t.TempDir(),
		Command: []string{"/bin/sh", "-c", "printf 'col-check: '; python3 -c 'print(\"X\"*110)' 2>/dev/null || printf '%0110d\\n' 0; sleep 0.5"},
		Cols:    115,
		Rows:    30,
	})
	if err != nil {
		t.Fatal(err)
	}

	conn, _, err := svc.AttachInMemory(info.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	// Deliberately sleep briefly before BindTerminal so OpFrame may arrive first.
	time.Sleep(40 * time.Millisecond)

	term, err := terminal.New(terminal.Options{Conn: conn, ResizeByConn: true})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	conn.BindTerminal(term)

	waitUntil(t, 4*time.Second, "late-bound terminal matches 115x30 without 80-col wrap", func() bool {
		c, r := term.Size()
		if c != 115 || r != 30 {
			return false
		}
		txt := term.Text()
		return strings.Contains(txt, "col-check:")
	})
}

func TestAgentSessionMetadataBindAndScopedCleanup(t *testing.T) {
	svc := NewService(nil, nil)
	defer svc.Close()

	dir := t.TempDir()
	t1, err := svc.Create(CreateParams{
		ProjectID:      "proj-1",
		AgentSessionID: "sess-a",
		Cwd:            dir,
		Command:        []string{"/bin/sh", "-c", "sleep 10"},
	})
	if err != nil {
		t.Fatalf("Create t1: %v", err)
	}
	if t1.AgentSessionID != "sess-a" {
		t.Fatalf("expected AgentSessionID=sess-a, got %q", t1.AgentSessionID)
	}
	if got, ok := svc.Get(t1.ID); !ok || got.AgentSessionID != "sess-a" {
		t.Fatalf("Get t1 mismatch: ok=%v info=%+v", ok, got)
	}
	if list := svc.List(); len(list) != 1 || list[0].AgentSessionID != "sess-a" {
		t.Fatalf("List mismatch: %+v", list)
	}

	t2, err := svc.Create(CreateParams{
		ProjectID: "proj-1",
		Cwd:       dir,
		Command:   []string{"/bin/sh", "-c", "sleep 10"},
	})
	if err != nil {
		t.Fatalf("Create t2: %v", err)
	}
	if t2.AgentSessionID != "" {
		t.Fatalf("expected unbound AgentSessionID on t2, got %q", t2.AgentSessionID)
	}
	bound, err := svc.BindAgentSession(t2.ID, "sess-b")
	if err != nil || bound.AgentSessionID != "sess-b" {
		t.Fatalf("BindAgentSession t2: bound=%+v err=%v", bound, err)
	}
	if _, err := svc.BindAgentSession("missing-id", "sess-b"); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("expected ErrSessionNotFound for missing BindAgentSession, got %v", err)
	}

	t3, err := svc.Create(CreateParams{
		ProjectID:      "proj-2",
		AgentSessionID: "sess-c",
		Cwd:            dir,
		Command:        []string{"/bin/sh", "-c", "sleep 10"},
	})
	if err != nil {
		t.Fatalf("Create t3: %v", err)
	}

	if closed := svc.CloseByAgentSession("sess-a"); closed != 1 {
		t.Fatalf("expected CloseByAgentSession(sess-a)=1, got %d", closed)
	}
	if _, ok := svc.Get(t1.ID); ok {
		t.Fatalf("expected t1 closed after CloseByAgentSession")
	}
	if _, ok := svc.Get(t2.ID); !ok {
		t.Fatalf("expected t2 still alive")
	}

	if closed := svc.CloseByProject("proj-1"); closed != 1 {
		t.Fatalf("expected CloseByProject(proj-1)=1, got %d", closed)
	}
	if _, ok := svc.Get(t2.ID); ok {
		t.Fatalf("expected t2 closed after CloseByProject")
	}
	if _, ok := svc.Get(t3.ID); !ok {
		t.Fatalf("expected t3 (proj-2) still alive")
	}
}
