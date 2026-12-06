package resourcediag

import (
	"os"
	"runtime"
	"testing"
)

func TestSnapshotProcessTableFindsSelfWithoutSubprocess(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("native kernel process table test applies to darwin, linux, and windows")
	}
	selfPID := os.Getpid()
	rows, err := SnapshotProcessTable(true)
	if err != nil {
		t.Fatalf("SnapshotProcessTable: %v", err)
	}
	var found *ProcEntry
	for i := range rows {
		if rows[i].PID == selfPID {
			found = &rows[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("expected self pid %d in SnapshotProcessTable (%d rows)", selfPID, len(rows))
	}
	if found.PPID <= 0 || found.Comm == "" || found.Command == "" {
		t.Fatalf("incomplete ProcEntry for self: %+v", *found)
	}

	cmdLine, ok := ProcessCommandLine(selfPID)
	if !ok || cmdLine == "" {
		t.Fatalf("ProcessCommandLine(%d) returned (%q, %v)", selfPID, cmdLine, ok)
	}

	if runtime.GOOS == "darwin" || runtime.GOOS == "linux" {
		if envs := os.Environ(); len(envs) > 0 && !ProcessHasEnvEntry(selfPID, envs[0]) {
			t.Fatalf("ProcessHasEnvEntry(%d, %q) = false, want true", selfPID, envs[0])
		}
		if ProcessHasEnvEntry(selfPID, "KONG_DEFINITELY_MISSING_MARKER_12345=1") {
			t.Fatal("ProcessHasEnvEntry returned true for missing marker")
		}
	}
}
