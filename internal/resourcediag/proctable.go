package resourcediag

// ProcEntry describes one running OS process read via native kernel APIs
// without spawning external subprocesses (such as /bin/ps).
type ProcEntry struct {
	PID     int
	PPID    int
	PGID    int
	Started int64  // Unix microseconds when available
	Comm    string // executable name or full binary path
	Command string // full command line when includeCommand is true and readable
}

// SnapshotProcessTable reads the active OS process table in a single native pass
// (sysctl kern.proc.all on macOS, /proc on Linux) with 0 subprocess spawns.
// When includeCommand is true, Command is populated for readable processes.
func SnapshotProcessTable(includeCommand bool) ([]ProcEntry, error) {
	return snapshotProcessTable(includeCommand)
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
// using native OS inspection without spawning any subprocesses.
func ProcessHasEnvEntry(pid int, entry string) bool {
	if pid <= 0 || entry == "" {
		return false
	}
	return processHasEnvEntry(pid, entry)
}
