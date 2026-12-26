//go:build !windows

package childproc

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"testing"
	"time"
)

// leavesOneBehind says "done" and ends, but a program it started keeps the
// output open for much longer.
const leavesOneBehind = "sleep 20 & echo done"

func within(t *testing.T, limit time.Duration, do func()) {
	t.Helper()
	start := time.Now()
	do()
	if took := time.Since(start); took > limit {
		t.Fatalf("took %v", took)
	}
}

func TestAProgramLeftBehindDoesNotHoldTheCaller(t *testing.T) {
	t.Parallel()
	within(t, 10*time.Second, func() {
		out, err := Command(context.Background(), "/bin/sh", "-c", leavesOneBehind).Output()
		if err != nil || string(out) != "done\n" {
			t.Errorf("%q, %v", out, err)
		}
	})
}

func TestTheLimitHoldsWithAProgramLeftBehind(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	within(t, 10*time.Second, func() {
		if err := Command(ctx, "/bin/sh", "-c", "sleep 20 & sleep 20").Run(); err == nil {
			t.Error("a program that was ended counts as done")
		}
	})
}

func TestReadingAPipeEndsWithTheLimit(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	cmd := Command(ctx, "/bin/sh", "-c", "echo said; sleep 20 & sleep 20")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	within(t, 10*time.Second, func() {
		said, _ := io.ReadAll(out)
		if string(said) != "said\n" {
			t.Errorf("read %q", said)
		}
		_ = cmd.Wait()
	})
}

func TestAFailureStaysAFailure(t *testing.T) {
	t.Parallel()
	var exit *exec.ExitError
	if err := Command(context.Background(), "/bin/sh", "-c", "sleep 20 & exit 3").Run(); !errors.As(err, &exit) || exit.ExitCode() != 3 {
		t.Fatalf("got %v", err)
	}
}
