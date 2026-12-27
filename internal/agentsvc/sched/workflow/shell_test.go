//go:build !windows && !ios && !android

package workflow

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTheShellRunsACommandInTheFolder(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "here.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	sh := OSShell{}
	if res := sh.Run(context.Background(), dir, "test -f here.txt && echo found"); !res.OK || strings.TrimSpace(res.Output) != "found" {
		t.Fatalf("a command that ends well: %+v", res)
	}
	res := sh.Run(context.Background(), dir, "echo to-out; echo to-err 1>&2; exit 3")
	if res.OK || res.Stopped || !strings.Contains(res.Output, "to-out") || !strings.Contains(res.Output, "to-err") || res.Err != "" {
		t.Fatalf("a command that fails keeps what it printed: %+v", res)
	}
	if res := sh.Run(context.Background(), filepath.Join(dir, "gone"), "true"); res.OK || !strings.Contains(res.Err, "not there") {
		t.Fatalf("a folder that is gone: %+v", res)
	}
	// Only the end of a long output is kept.
	res = sh.Run(context.Background(), dir, "i=0; while [ $i -lt 4000 ]; do echo line-$i; i=$((i+1)); done")
	if !res.OK || len(res.Output) > maxShellTail || !strings.HasSuffix(strings.TrimSpace(res.Output), "line-3999") || strings.Contains(res.Output, "line-0\n") {
		t.Fatalf("the end of a long output: %d bytes, ends %q", len(res.Output), res.Output[max(0, len(res.Output)-20):])
	}
}

func TestStoppingACommandStopsWhatItStarted(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan ShellResult, 1)
	// The shell starts a child that would write a file after a while.
	go func() { done <- OSShell{}.Run(ctx, dir, "(sleep 1; echo late > late.txt) & wait") }()
	time.Sleep(150 * time.Millisecond)
	began := time.Now()
	cancel()
	res := <-done
	if !res.Stopped || res.OK || time.Since(began) > 3*time.Second {
		t.Fatalf("a stopped command: %+v after %s", res, time.Since(began))
	}
	time.Sleep(1200 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(dir, "late.txt")); err == nil {
		t.Fatal("what the command started went on after it was stopped")
	}
}

func TestACommandThatLeavesSomethingRunningStillEnds(t *testing.T) {
	began := time.Now()
	res := OSShell{}.Run(context.Background(), t.TempDir(), "sleep 30 & echo started")
	if !res.OK || !strings.Contains(res.Output, "started") || time.Since(began) > 10*time.Second {
		t.Fatalf("it ended well, whatever still holds its output: %+v after %s", res, time.Since(began))
	}
}
