//go:build (darwin && !ios) || linux

package fdlimit_test

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"

	"kong/internal/fdlimit"
)

func TestInUseCountsOpenFiles(t *testing.T) {
	before, limit := fdlimit.InUse()
	if before == 0 || limit < before {
		t.Fatalf("InUse = %d of %d", before, limit)
	}
	const more = 300
	files := make([]*os.File, more)
	for i := range files {
		f, err := os.Open(os.DevNull)
		if err != nil {
			t.Fatal(err)
		}
		files[i] = f
	}
	// The first ones go again, which leaves holes below the others.
	for _, f := range files[:100] {
		_ = f.Close()
	}
	after, _ := fdlimit.InUse()
	for _, f := range files[100:] {
		_ = f.Close()
	}
	if got := int(after) - int(before); got < 190 || got > 210 {
		t.Fatalf("200 more open files count as %d", got)
	}
}

// TestSpareStartsAProgramWithoutFilesLeft fills up a process of its own.
func TestSpareStartsAProgramWithoutFilesLeft(t *testing.T) {
	if os.Getenv("KONG_FDLIMIT_FULL") == "1" {
		if err := fillAndStart(); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		fmt.Println("STARTED")
		os.Exit(0)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestSpareStartsAProgramWithoutFilesLeft$")
	cmd.Env = append(os.Environ(), "KONG_FDLIMIT_FULL=1")
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "STARTED") {
		t.Fatalf("%v: %s", err, out)
	}
}

func fillAndStart() error {
	lim := syscall.Rlimit{}
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &lim); err != nil {
		return err
	}
	lim.Cur = 256
	if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &lim); err != nil {
		return err
	}
	run := func() (string, error) {
		cmd := exec.Command("/bin/echo", "hello")
		cmd.Stdin = strings.NewReader("")
		out := new(strings.Builder)
		cmd.Stdout, cmd.Stderr = out, new(strings.Builder)
		if err := fdlimit.WithSpare(cmd.Start); err != nil {
			return "", err
		}
		err := cmd.Wait()
		return out.String(), err
	}
	fill := func() {
		for {
			if _, err := syscall.Open(os.DevNull, syscall.O_RDONLY, 0); err != nil {
				return
			}
		}
	}
	if _, err := run(); err != nil {
		return fmt.Errorf("before it is full: %w", err)
	}
	fdlimit.KeepSpare()
	fill()
	if used, limit := fdlimit.InUse(); used < limit-1 {
		return fmt.Errorf("a full process counts %d of %d", used, limit)
	}
	if err := exec.Command("/bin/echo").Start(); !errors.Is(err, syscall.EMFILE) {
		return fmt.Errorf("the process is not full: %v", err)
	}
	for i := range 20 {
		out, err := run()
		if err != nil || out != "hello\n" {
			return fmt.Errorf("start %d in a full process: %q, %w", i, out, err)
		}
		fdlimit.KeepSpare()
	}
	return nil
}
