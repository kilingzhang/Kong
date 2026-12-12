package transport

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type lineRecorder struct {
	lines [][]byte
}

func TestConnControlRoundTripAndExitFailure(t *testing.T) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	errR, errW := io.Pipe()

	exitCh := make(chan error, 1)
	var rec lineRecorder

	conn, err := Start(context.Background(), func(_ context.Context, _ LaunchSpec) (ProcessPipes, error) {
		return ProcessPipes{
			PID:    4242,
			Stdin:  inW,
			Stdout: outR,
			Stderr: errR,
			Kill: func() error {
				_ = inR.Close()
				_ = outW.Close()
				_ = errW.Close()
				return nil
			},
		}, nil
	}, LaunchSpec{}, Options{
		RequestPrefix: "test-ctl-",
		OnLine: func(line []byte) {
			cp := append([]byte(nil), line...)
			rec.lines = append(rec.lines, cp)
		},
		OnExit: func(_ *Conn, exitErr error) {
			exitCh <- exitErr
		},
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer conn.Close()

	if conn.PID() != 4242 || !conn.Alive() {
		t.Fatalf("unexpected conn state pid=%d alive=%v", conn.PID(), conn.Alive())
	}

	// Simulate child reading stdin control_request and writing control_response.
	go func() {
		sc := bufio.NewScanner(inR)
		if sc.Scan() {
			var req struct {
				RequestID string `json:"request_id"`
			}
			_ = json.Unmarshal(sc.Bytes(), &req)
			_, _ = io.WriteString(outW, `{"type":"assistant","ok":true}`+"\n")
			_, _ = io.WriteString(outW, `{"type":"control_response","response":{"subtype":"success","request_id":"`+req.RequestID+`","response":{"model":"claude-sonnet-4-6"}}}`+"\n")
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	resp, err := conn.SendControlRequest(ctx, map[string]any{"subtype": "set_model", "model": "claude-sonnet-4-6"})
	if err != nil {
		t.Fatalf("SendControlRequest: %v", err)
	}
	if !strings.Contains(string(resp), "claude-sonnet-4-6") {
		t.Fatalf("unexpected control response: %s", resp)
	}
	if len(rec.lines) != 1 || !strings.Contains(string(rec.lines[0]), `"assistant"`) {
		t.Fatalf("expected non-control line forwarded, got %q", rec.lines)
	}

	_, _ = io.WriteString(errW, "fatal tail line\n")
	_ = errW.Close()
	_ = outW.Close()

	select {
	case <-exitCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for OnExit")
	}
	if conn.Alive() {
		t.Fatal("expected Alive() == false after stdout EOF")
	}
	if !strings.Contains(conn.StderrTail(), "fatal tail line") {
		t.Fatalf("expected stderr tail preserved, got %q", conn.StderrTail())
	}
}

func TestReadBoundedNDJSONLineAndRingTailBuffer(t *testing.T) {
	r := bufio.NewReader(strings.NewReader("{\"a\":1}\n" + strings.Repeat("x", 100) + "\n"))
	line, err := ReadBoundedNDJSONLine(r, 32)
	if err != nil || string(line) != `{"a":1}` {
		t.Fatalf("first line=%q err=%v", line, err)
	}
	if _, err := ReadBoundedNDJSONLine(r, 32); err == nil {
		t.Fatal("expected oversized line error")
	}

	rb := NewRingTailBuffer(5)
	_, _ = rb.Write([]byte("abcdefg\n"))
	if got := rb.String(); got != "defg" {
		t.Fatalf("RingTailBuffer.String() = %q, want %q", got, "defg")
	}
}

func TestSpawnProcessGroupKillsChildTree(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX process-group test")
	}
	pipes, err := SpawnProcessGroup(context.Background(), LaunchSpec{
		ExecutablePath: "/bin/sh",
		Args:           []string{"-c", "sleep 30"},
		Dir:            t.TempDir(),
		Env:            os.Environ(),
	})
	if err != nil {
		t.Fatalf("SpawnProcessGroup: %v", err)
	}
	if !IsProcessAlive(pipes.PID) {
		t.Fatalf("expected spawned pid %d alive", pipes.PID)
	}
	_ = pipes.Kill()
	if pipes.Wait != nil {
		_ = pipes.Wait()
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !IsProcessAlive(pipes.PID) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("expected process %d terminated after Kill", pipes.PID)
}

type signalWriteCloser struct {
	once  sync.Once
	wrote chan struct{}
}

func (w *signalWriteCloser) Write(p []byte) (int, error) {
	w.once.Do(func() { close(w.wrote) })
	return len(p), nil
}

func (w *signalWriteCloser) Close() error { return nil }

type gatedWriteCloser struct {
	writes    atomic.Int32
	first     chan struct{}
	blocked   chan struct{}
	release   chan struct{}
	firstOnce sync.Once
	blockOnce sync.Once
}

func (w *gatedWriteCloser) Write(p []byte) (int, error) {
	if w.writes.Add(1) == 1 {
		w.firstOnce.Do(func() { close(w.first) })
		return len(p), nil
	}
	w.blockOnce.Do(func() { close(w.blocked) })
	<-w.release
	return 0, errors.New("write released")
}

func (w *gatedWriteCloser) Close() error { return nil }

func TestControlCallsFailBeforeProcessWait(t *testing.T) {
	waitRelease := make(chan struct{})
	var killOnce sync.Once
	wrote := make(chan struct{})
	stdoutR, stdoutW := io.Pipe()
	exitCh := make(chan error, 1)

	conn, err := Start(context.Background(), func(_ context.Context, _ LaunchSpec) (ProcessPipes, error) {
		return ProcessPipes{
			PID:    88,
			Stdin:  &signalWriteCloser{wrote: wrote},
			Stdout: stdoutR,
			Stderr: io.NopCloser(strings.NewReader("")),
			Wait: func() error {
				<-waitRelease
				return nil
			},
			Kill: func() error {
				killOnce.Do(func() { close(waitRelease) })
				return nil
			},
		}, nil
	}, LaunchSpec{}, Options{
		OnExit: func(_ *Conn, exitErr error) { exitCh <- exitErr },
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer conn.Close()

	reqCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	errCh := make(chan error, 1)
	go func() {
		_, sendErr := conn.SendControlRequest(reqCtx, map[string]any{"subtype": "initialize"})
		errCh <- sendErr
	}()
	select {
	case <-wrote:
	case <-time.After(time.Second):
		t.Fatal("control request was not written")
	}

	// Child stdout ends while Wait is still blocked on the process.
	_ = stdoutW.Close()

	select {
	case sendErr := <-errCh:
		if sendErr == nil {
			t.Fatal("expected control request failure after stdout EOF")
		}
		if strings.Contains(sendErr.Error(), "deadline") {
			t.Fatalf("control request stayed pending until its deadline: %v", sendErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("control request stayed pending while process Wait blocked")
	}
	select {
	case <-exitCh:
	case <-time.After(time.Second):
		t.Fatal("OnExit was not called before process Wait completed")
	}
}

func TestCloseDoesNotBlockOnStuckWrite(t *testing.T) {
	stdoutR, stdoutW := io.Pipe()
	stdin := &gatedWriteCloser{
		first:   make(chan struct{}),
		blocked: make(chan struct{}),
		release: make(chan struct{}),
	}
	var releaseOnce sync.Once
	releaseWrite := func() { releaseOnce.Do(func() { close(stdin.release) }) }

	conn, err := Start(context.Background(), func(_ context.Context, _ LaunchSpec) (ProcessPipes, error) {
		return ProcessPipes{
			PID:    89,
			Stdin:  stdin,
			Stdout: stdoutR,
			Stderr: io.NopCloser(strings.NewReader("")),
			Wait:   func() error { return nil },
			Kill: func() error {
				releaseWrite()
				_ = stdoutW.Close()
				return nil
			},
		}, nil
	}, LaunchSpec{}, Options{})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	firstDone := make(chan error, 1)
	go func() {
		_, sendErr := conn.SendControlRequest(context.Background(), map[string]any{"subtype": "initialize"})
		firstDone <- sendErr
	}()
	<-stdin.first

	secondDone := make(chan error, 1)
	go func() {
		_, sendErr := conn.SendControlRequest(context.Background(), map[string]any{"subtype": "set_model"})
		secondDone <- sendErr
	}()
	select {
	case <-stdin.blocked:
	case <-time.After(2 * time.Second):
		releaseWrite()
		t.Fatal("expected the second stdin write to block")
	}

	_ = stdoutW.Close()

	closeDone := make(chan error, 1)
	go func() { closeDone <- conn.Close() }()
	select {
	case err := <-closeDone:
		if err != nil {
			releaseWrite()
			t.Fatalf("Close: %v", err)
		}
	case <-time.After(3 * time.Second):
		releaseWrite()
		t.Fatal("Close blocked behind a stuck stdin write")
	}
	releaseWrite()
	select {
	case <-secondDone:
	case <-time.After(time.Second):
		t.Fatal("stuck control request did not resolve after Close")
	}
	select {
	case <-firstDone:
	case <-time.After(time.Second):
		t.Fatal("pending control request did not resolve after stdout EOF")
	}
}
