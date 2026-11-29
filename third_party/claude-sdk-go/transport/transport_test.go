package transport

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"runtime"
	"strings"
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
