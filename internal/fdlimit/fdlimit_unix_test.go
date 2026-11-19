//go:build unix

package fdlimit_test

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"kong/internal/fdlimit"
)

func TestRaisePropagatesHighOpenFileLimitToChildProcesses(t *testing.T) {
	if os.Getenv("KONG_FDLIMIT_HELPER") == "1" {
		out, err := exec.Command("/bin/sh", "-c", `printf "%s %s\n" "$(ulimit -Sn)" "$(ulimit -Hn)"`).CombinedOutput()
		if err != nil {
			fmt.Fprintf(os.Stderr, "grandchild failed: %v: %s\n", err, out)
			os.Exit(1)
		}
		var self syscall.Rlimit
		if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &self); err != nil {
			fmt.Fprintf(os.Stderr, "getrlimit failed: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("SELF=%d/%d CHILD=%s", self.Cur, self.Max, string(out))
		os.Exit(0)
	}

	lim, err := fdlimit.Raise()
	if err != nil {
		t.Fatalf("Raise() failed: %v", err)
	}
	wantMin := fdlimit.MaxOpenFiles()
	if wantMin < 10240 {
		t.Fatalf("expected OS max open files >= 10240, got %d", wantMin)
	}
	if lim.Cur < wantMin {
		t.Fatalf("expected current soft limit >= %d, got %d", wantMin, lim.Cur)
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	cmd := exec.Command(
		"/bin/sh",
		"-c",
		`ulimit -Sn 256 && exec "$1" -test.run=^TestRaisePropagatesHighOpenFileLimitToChildProcesses$`,
		"fdlimit-helper",
		exe,
	)
	cmd.Env = append(os.Environ(), "KONG_FDLIMIT_HELPER=1")
	raw, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("helper failed under ulimit -Sn 256: %v\n%s", err, raw)
	}

	var childSoftStr, childHardStr string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if idx := strings.Index(line, "CHILD="); idx >= 0 {
			fields := strings.Fields(strings.TrimSpace(line[idx+len("CHILD="):]))
			if len(fields) >= 2 {
				childSoftStr, childHardStr = fields[0], fields[1]
			}
		}
	}
	if childSoftStr == "" {
		t.Fatalf("missing CHILD output in %q", string(raw))
	}
	childSoft, err := strconv.ParseUint(childSoftStr, 10, 64)
	if err != nil {
		t.Fatalf("parse child soft limit %q: %v", childSoftStr, err)
	}
	if childSoft < wantMin {
		t.Fatalf("expected spawned child soft limit >= %d (not 256), got %d (hard=%s, raw=%q)", wantMin, childSoft, childHardStr, string(raw))
	}
}
