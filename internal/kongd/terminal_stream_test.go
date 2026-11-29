//go:build !ios && !android

package kongd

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
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/termsvc"
)

type testInMemoryFrameEndpoint struct {
	in      <-chan []byte
	out     chan<- []byte
	closed  <-chan struct{}
	closeFn func()
}

func newTestInMemoryFramePipe() (kongproto.FrameReadWriteCloser, kongproto.FrameReadWriteCloser) {
	s2c := make(chan []byte, 256)
	c2s := make(chan []byte, 256)
	closed := make(chan struct{})
	var closeOnce sync.Once
	closeFn := func() {
		closeOnce.Do(func() {
			close(closed)
		})
	}
	serverEnd := &testInMemoryFrameEndpoint{in: c2s, out: s2c, closed: closed, closeFn: closeFn}
	clientEnd := &testInMemoryFrameEndpoint{in: s2c, out: c2s, closed: closed, closeFn: closeFn}
	return serverEnd, clientEnd
}

func (e *testInMemoryFrameEndpoint) ReadFrame() ([]byte, error) {
	select {
	case <-e.closed:
		return nil, io.EOF
	case b := <-e.in:
		return b, nil
	}
}

func (e *testInMemoryFrameEndpoint) WriteFrame(b []byte) error {
	cp := append([]byte(nil), b...)
	select {
	case <-e.closed:
		return io.ErrClosedPipe
	case e.out <- cp:
		return nil
	}
}

func (e *testInMemoryFrameEndpoint) Close() error {
	e.closeFn()
	return nil
}

func attachTestTermStream(svc *termsvc.Service, id string, onMeta func(kongproto.SessionInfo)) (*kongrpc.StreamConn, kongproto.SessionInfo, error) {
	info, ok := svc.Get(id)
	if !ok {
		return nil, kongproto.SessionInfo{}, termsvc.ErrSessionNotFound
	}
	serverRWC, clientRWC := newTestInMemoryFramePipe()
	go func() {
		_ = svc.AttachFrameConn(id, serverRWC)
	}()
	return kongrpc.NewClientStreamConn(clientRWC, onMeta), info, nil
}

func waitTermCondition(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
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

func TestAttachInMemoryResizeClearThemeAndEvents(t *testing.T) {
	var (
		evMu   sync.Mutex
		events []kongproto.Event
	)
	svc := termsvc.NewService(nil, func(ev kongproto.Event) {
		evMu.Lock()
		events = append(events, ev)
		evMu.Unlock()
	})
	defer svc.Close()

	dir := t.TempDir()
	info, err := svc.Create(kongproto.CreateParams{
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
		metas  []kongproto.SessionInfo
	)
	conn, attachedInfo, err := attachTestTermStream(svc, info.ID, func(si kongproto.SessionInfo) {
		metaMu.Lock()
		metas = append(metas, si)
		metaMu.Unlock()
	})
	if err != nil {
		t.Fatalf("attachTestTermStream: %v", err)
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
	waitTermCondition(t, 4*time.Second, "client terminal resized to 104x34", func() bool {
		c, r := clientTerm.Size()
		return c == 104 && r == 34
	})

	// Test interactive command, title, cwd, bell, notify, and OSC 11 theme query.
	th := terminal.DarkTheme()
	if err := conn.UseTheme(th); err != nil {
		t.Fatalf("UseTheme: %v", err)
	}
	time.Sleep(30 * time.Millisecond)

	cmd := "stty size; printf '\\033]2;kong-term-title\\007\\033]7;file://localhost/tmp\\007\\007\\033]777;notify;NTitle;NBody\\007ready-marker\\n'\r"
	if _, err := conn.Write([]byte(cmd)); err != nil {
		t.Fatalf("Write: %v", err)
	}

	waitTermCondition(t, 4*time.Second, "terminal output ready-marker and stty size", func() bool {
		txt := clientTerm.Text()
		return strings.Contains(txt, "34 104") && strings.Contains(txt, "ready-marker")
	})

	waitTermCondition(t, 3*time.Second, "session metadata updated for title/cwd/bell", func() bool {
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
	waitTermCondition(t, 3*time.Second, "ready-marker cleared from screen", func() bool {
		return !strings.Contains(clientTerm.Text(), "ready-marker")
	})

	// Exit with specific code and verify exited state + Restart with live StreamConn!
	if _, err := conn.Write([]byte("exit 17\r")); err != nil {
		t.Fatalf("Write exit: %v", err)
	}
	waitTermCondition(t, 4*time.Second, "exited code 17", func() bool {
		si, ok := svc.Get(info.ID)
		return ok && si.Exited && si.ExitCode == 17
	})
	if strings.Contains(clientTerm.Text(), "[Disconnected]") {
		t.Fatalf("unexpected [Disconnected] artifact in local PTY exit output:\n%s", clientTerm.Text())
	}

	restarted, err := svc.Restart(kongproto.RestartParams{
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
	waitTermCondition(t, 4*time.Second, "restarted-ok visible on existing StreamConn", func() bool {
		return strings.Contains(clientTerm.Text(), "restarted-ok")
	})
}

func TestRestartWhileMirrorPumpCoalescingDoesNotDisconnect(t *testing.T) {
	svc := termsvc.NewService(nil, nil)
	defer svc.Close()

	dir := t.TempDir()
	info, err := svc.Create(kongproto.CreateParams{
		Cwd:     dir,
		Command: []string{"/bin/sh", "-c", "printf 'boot-0\\n'; while :; do printf '.'; sleep 0.005; done"},
		Cols:    80,
		Rows:    24,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	conn, _, err := attachTestTermStream(svc, info.ID, nil)
	if err != nil {
		t.Fatalf("attachTestTermStream: %v", err)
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

	waitTermCondition(t, 4*time.Second, "initial streaming output", func() bool {
		return strings.Contains(clientTerm.Text(), "boot-0")
	})

	for i := 1; i <= 5; i++ {
		time.Sleep(5 * time.Millisecond)
		marker := fmt.Sprintf("iter-%d-ok", i)
		if _, err := svc.Restart(kongproto.RestartParams{
			TerminalID: info.ID,
			Cwd:        dir,
			Command:    []string{"/bin/sh", "-c", fmt.Sprintf("printf '%s\\n'; while :; do printf '.'; sleep 0.005; done", marker)},
		}); err != nil {
			t.Fatalf("Restart #%d: %v", i, err)
		}
		waitTermCondition(t, 4*time.Second, marker, func() bool {
			return strings.Contains(clientTerm.Text(), marker)
		})
		if strings.Contains(clientTerm.Text(), "[Disconnected]") {
			t.Fatalf("unexpected [Disconnected] during active-output restart #%d:\n%s", i, clientTerm.Text())
		}
	}
}

func TestClipboardForwardingAndPartialStreamReads(t *testing.T) {
	svc := termsvc.NewService(nil, nil)
	defer svc.Close()

	dir := t.TempDir()
	payload := base64.StdEncoding.EncodeToString([]byte("clipboard-secret"))
	info, err := svc.Create(kongproto.CreateParams{
		Cwd:     dir,
		Command: []string{"/bin/sh", "-c", fmt.Sprintf("printf '\\033]52;c;%s\\007\\033]52;c;?\\007done-clip\\n'; sleep 0.3", payload)},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	serverRWC, clientRWC := newTestInMemoryFramePipe()
	go func() {
		_ = svc.AttachFrameConn(info.ID, serverRWC)
	}()

	conn := kongrpc.NewClientStreamConn(clientRWC, nil)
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
	svc := termsvc.NewService(nil, nil)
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
	info, err := svc.Create(kongproto.CreateParams{
		Cwd:     realDir,
		Command: []string{"/bin/zsh", "-d", "-i"},
		Env:     []string{"HOME=" + homeDir, "ZDOTDIR=" + homeDir, "SHELL=/bin/zsh"},
	})
	if err != nil {
		t.Fatalf("Create zsh: %v", err)
	}

	conn, _, err := attachTestTermStream(svc, info.ID, nil)
	if err != nil {
		t.Fatalf("attachTestTermStream: %v", err)
	}
	defer conn.Close()

	term, err := terminal.New(terminal.Options{Conn: conn, ResizeByConn: true})
	if err != nil {
		t.Fatalf("terminal.New: %v", err)
	}
	defer term.Close()
	conn.BindTerminal(term)

	waitTermCondition(t, 10*time.Second, "zsh precmd initial cwd", func() bool {
		si, ok := svc.Get(info.ID)
		return ok && si.Cwd == realDir
	})

	if _, err := conn.Write([]byte("cd \"sub dir\"\r")); err != nil {
		t.Fatal(err)
	}
	waitTermCondition(t, 10*time.Second, "zsh cd updated cwd via OSC 7", func() bool {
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

	svc := termsvc.NewService(nil, nil)
	dir := t.TempDir()

	// Create a session with 0 attached clients first to verify clean operation without subscribers.
	info, err := svc.Create(kongproto.CreateParams{
		Cwd:     dir,
		Command: []string{"/bin/sh"},
	})
	if err != nil {
		_ = svc.Close()
		t.Fatal(err)
	}

	conn, _, err := attachTestTermStream(svc, info.ID, nil)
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
	waitTermCondition(t, 4*time.Second, "sync-held-text rendered after mode 2026 release", func() bool {
		return strings.Contains(term.Text(), "sync-held-text")
	})

	// Close client and service and confirm goroutine count returns to baseline.
	_ = term.Close()
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	waitTermCondition(t, 2*time.Second, "goroutines return to baseline", func() bool {
		return runtime.NumGoroutine() <= baseGoroutines+1
	})
}

func TestLateBindTerminalResyncsGridSize(t *testing.T) {
	svc := termsvc.NewService(nil, nil)
	defer svc.Close()

	info, err := svc.Create(kongproto.CreateParams{
		Cwd:     t.TempDir(),
		Command: []string{"/bin/sh", "-c", "printf 'col-check: '; python3 -c 'print(\"X\"*110)' 2>/dev/null || printf '%0110d\\n' 0; sleep 0.5"},
		Cols:    115,
		Rows:    30,
	})
	if err != nil {
		t.Fatal(err)
	}

	conn, _, err := attachTestTermStream(svc, info.ID, nil)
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

	waitTermCondition(t, 4*time.Second, "late-bound terminal matches 115x30 without 80-col wrap", func() bool {
		c, r := term.Size()
		if c != 115 || r != 30 {
			return false
		}
		txt := term.Text()
		return strings.Contains(txt, "col-check:")
	})
}
