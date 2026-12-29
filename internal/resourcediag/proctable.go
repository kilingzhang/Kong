package resourcediag

import (
	"bytes"
	"runtime"
)

// ProcEntry describes one running OS process read via native kernel APIs
// without spawning external subprocesses (such as /bin/ps).
type ProcEntry struct {
	PID     int
	PPID    int
	PGID    int
	Started int64  // Unix microseconds when available
	Ended   bool   // a zombie its parent has not collected
	Comm    string // executable name or full binary path
	Command string // full command line when includeCommand is true and readable
}

// SnapshotProcessTable reads the active OS process table in a single native pass
// (sysctl kern.proc.all on macOS, /proc on Linux) with 0 subprocess spawns.
// When includeCommand is true, Command is populated for readable processes.
func SnapshotProcessTable(includeCommand bool) ([]ProcEntry, error) {
	return snapshotProcessTable(includeCommand)
}

// ProcessRuns reports whether pid still is the process that started then. One
// that ended and only waits for its parent does not run.
func ProcessRuns(pid int, started int64) bool {
	table, err := snapshotProcessTable(false)
	if err != nil {
		return true
	}
	for _, entry := range table {
		if entry.PID == pid {
			return (started <= 0 || entry.Started <= 0 || entry.Started == started) && !entry.Ended
		}
	}
	return false
}

// ProcessCommandLine returns the command line (or executable path fallback) for
// a single PID with 0 subprocess spawns.
func ProcessCommandLine(pid int) (string, bool) {
	if pid <= 0 {
		return "", false
	}
	return processCommandLine(pid)
}

// ProcessHasEnvEntry reports whether pid's process environment contains an exact `KEY=VALUE` entry,
// using native OS inspection without spawning any subprocesses. Its callers end
// the process then, which Windows leaves to its job objects.
func ProcessHasEnvEntry(pid int, entry string) bool {
	if pid <= 0 || entry == "" || runtime.GOOS == "windows" {
		return false
	}
	found := false
	visitProcessEnv(pid, func(e []byte) bool {
		found = string(e) == entry
		return !found
	})
	return found
}

// visitEnvBlock passes on each entry of a NUL separated block until visit
// returns false.
func visitEnvBlock(block []byte, visit func(entry []byte) bool) {
	for entry := range bytes.SplitSeq(block, []byte{0}) {
		if len(entry) > 0 && !visit(entry) {
			return
		}
	}
}
