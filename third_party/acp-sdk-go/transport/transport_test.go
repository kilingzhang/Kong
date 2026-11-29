package transport

import (
	"bufio"
	"context"
	"io"
	"strings"
	"testing"
)

func TestReadBoundedLineChunksAndCap(t *testing.T) {
	// Small internal bufio buffer (16B) forces multi-fragment accumulation.
	r := bufio.NewReaderSize(strings.NewReader("{\"ok\":\"12345678901234567890\"}\nsecond\r\n"), 16)
	line1, err := ReadBoundedLine(r, 1024)
	if err != nil || string(line1) != `{"ok":"12345678901234567890"}` {
		t.Fatalf("line1 = (%q, %v)", string(line1), err)
	}
	line2, err := ReadBoundedLine(r, 1024)
	if err != nil || string(line2) != "second" {
		t.Fatalf("line2 = (%q, %v)", string(line2), err)
	}
	_, err = ReadBoundedLine(r, 1024)
	if err != io.EOF {
		t.Fatalf("expected io.EOF, got %v", err)
	}

	over := bufio.NewReaderSize(strings.NewReader("0123456789abcdef\n"), 16)
	if _, err := ReadBoundedLine(over, 8); err == nil || !strings.Contains(err.Error(), "exceeded 8 bytes") {
		t.Fatalf("expected bounded size error, got %v", err)
	}
}

func TestSpawnProcessGroupEchoAndKill(t *testing.T) {
	pipes, err := SpawnProcessGroup(context.Background(), SpawnSpec{
		Backend:        "test",
		ExecutablePath: "/bin/cat",
	})
	if err != nil {
		t.Skipf("unable to spawn /bin/cat: %v", err)
	}
	if pipes.PID <= 0 {
		t.Fatalf("expected positive PID, got %d", pipes.PID)
	}
	if _, err := io.WriteString(pipes.Stdin, "ping\n"); err != nil {
		t.Fatalf("write stdin: %v", err)
	}
	_ = pipes.Stdin.Close()
	out, err := io.ReadAll(pipes.Stdout)
	if err != nil || strings.TrimSpace(string(out)) != "ping" {
		t.Fatalf("stdout = (%q, %v)", string(out), err)
	}
	_ = pipes.Wait()
	_ = pipes.Kill()
}
