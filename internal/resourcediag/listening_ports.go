//go:build !ios && !android

package resourcediag

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"kong/internal/childproc"
)

// ListeningPort describes one local TCP listener owned by a workspace process.
type ListeningPort struct {
	PID     int
	Port    int
	Command string
}

// DiscoverAllListeningPorts returns every non-Kong TCP listener on the host.
// Discovery is best effort and returns nil when the platform has no supported
// process-to-listener mapping.
func DiscoverAllListeningPorts(ctx context.Context) []ListeningPort {
	switch runtime.GOOS {
	case "windows":
		return discoverWindowsListeningPorts(ctx)
	case "linux":
		return discoverLinuxProcListeningPorts("", true)
	default:
		return discoverLsofListeningPorts(ctx, "")
	}
}

// DiscoverListeningPorts returns TCP listeners whose process cwd is
// workspaceRoot or one of its descendants. This backs the workspace Servers
// section and the idle-service safety net.
func DiscoverListeningPorts(ctx context.Context, workspaceRoot string) []ListeningPort {
	if workspaceRoot == "" {
		return nil
	}
	if resolved, err := filepath.EvalSymlinks(workspaceRoot); err == nil && resolved != "" {
		workspaceRoot = resolved
	}
	switch runtime.GOOS {
	case "windows":
		return discoverWindowsListeningPorts(ctx)
	case "linux":
		return discoverLinuxProcListeningPorts(workspaceRoot, false)
	default:
		return discoverLsofListeningPorts(ctx, workspaceRoot)
	}
}

// ProbeListeningDescendantPIDs reports listening PIDs inside rootPID's process
// tree at or below minDepth, plus processes that remain in rootPID's process
// group after being reparented. known is false when the process table or
// listener discovery could not complete; callers must not treat an empty
// result as "no service" in that case.
func ProbeListeningDescendantPIDs(ctx context.Context, rootPID, minDepth int) (pids []int, known bool) {
	if rootPID <= 1 {
		return nil, true
	}
	table, err := SnapshotProcessTable(false)
	if err != nil || len(table) == 0 {
		return nil, false
	}
	listeners, known := probeAllListeningPorts(ctx)
	if !known {
		return nil, false
	}
	return matchListeningDescendantPIDs(table, listeners, rootPID, minDepth), true
}

func matchListeningDescendantPIDs(table []ProcEntry, listeners []ListeningPort, rootPID, minDepth int) []int {
	protected := descendantPIDSetAtDepth(table, rootPID, minDepth)
	// Provider processes are spawned as process-group leaders. A backgrounded
	// dev server can be reparented to launchd/init while staying in that group,
	// and a group kill still terminates it. Protect every group member, not
	// only the current descendants.
	rootPGID := 0
	for _, entry := range table {
		if entry.PID == rootPID {
			rootPGID = entry.PGID
			break
		}
	}
	if rootPGID > 1 && rootPGID == rootPID {
		for _, entry := range table {
			if entry.PID > 1 && entry.PID != rootPID && entry.PGID == rootPGID {
				protected[entry.PID] = true
			}
		}
	}
	if len(protected) == 0 {
		return nil
	}
	var out []int
	for _, listener := range listeners {
		if listener.PID > 1 && protected[listener.PID] {
			out = append(out, listener.PID)
		}
	}
	sort.Ints(out)
	return out
}

func probeAllListeningPorts(ctx context.Context) ([]ListeningPort, bool) {
	switch runtime.GOOS {
	case "windows":
		return discoverWindowsListeningPortsWithStatus(ctx, true)
	case "linux":
		return discoverLinuxProcListeningPortsStatus("", true, true)
	default:
		return discoverLsofListeningPortsStatus(ctx, "", true)
	}
}

func descendantPIDSetAtDepth(entries []ProcEntry, rootPID, minDepth int) map[int]bool {
	out := make(map[int]bool)
	if rootPID <= 1 || minDepth < 1 {
		return out
	}
	queue := []struct {
		pid   int
		depth int
	}{{rootPID, 0}}
	children := make(map[int][]int, len(entries))
	for _, entry := range entries {
		if entry.PID <= 1 || entry.PPID <= 1 {
			continue
		}
		children[entry.PPID] = append(children[entry.PPID], entry.PID)
	}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		for _, child := range children[current.pid] {
			depth := current.depth + 1
			if depth >= minDepth {
				out[child] = true
			}
			if depth > 64 {
				continue
			}
			queue = append(queue, struct {
				pid   int
				depth int
			}{child, depth})
		}
	}
	return out
}

// DescendantPIDs returns the live descendants of rootPID. The root itself is
// not included.
func DescendantPIDs(rootPID int) []int {
	if rootPID <= 1 {
		return nil
	}
	table, err := SnapshotProcessTable(false)
	if err != nil || len(table) == 0 {
		return nil
	}
	set := descendantPIDSet(table, rootPID)
	out := make([]int, 0, len(set))
	for pid := range set {
		out = append(out, pid)
	}
	sort.Ints(out)
	return out
}

func descendantPIDSet(entries []ProcEntry, rootPID int) map[int]bool {
	children := make(map[int][]int, len(entries))
	for _, entry := range entries {
		if entry.PID <= 1 || entry.PPID <= 1 {
			continue
		}
		children[entry.PPID] = append(children[entry.PPID], entry.PID)
	}
	out := make(map[int]bool)
	queue := []int{rootPID}
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		for _, child := range children[pid] {
			if out[child] {
				continue
			}
			out[child] = true
			queue = append(queue, child)
		}
	}
	return out
}

func discoverLsofListeningPorts(ctx context.Context, workspaceRoot string) []ListeningPort {
	ports, _ := discoverLsofListeningPortsStatus(ctx, workspaceRoot, false)
	return ports
}

func discoverLsofListeningPortsStatus(ctx context.Context, workspaceRoot string, safetyProbe bool) ([]ListeningPort, bool) {
	lsofBin, err := exec.LookPath("lsof")
	if err != nil {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	var listenOut bytes.Buffer
	var listenErr bytes.Buffer
	cmd := childproc.Command(ctx, lsofBin, "-Pan", "-iTCP", "-sTCP:LISTEN", "-Fpcn")
	cmd.Stdout = &listenOut
	cmd.Stderr = &listenErr
	runErr := cmd.Run()
	if !lsofResultKnown(ctx, runErr, listenOut.Len(), listenErr.Len(), safetyProbe) {
		return nil, false
	}

	type rawListener struct {
		pid  int
		comm string
		port int
	}
	var listeners []rawListener
	pidSet := make(map[int]bool)
	selfPID := os.Getpid()
	curPID := 0
	curComm := ""
	for _, line := range strings.Split(listenOut.String(), "\n") {
		if len(line) < 2 {
			continue
		}
		switch line[0] {
		case 'p':
			curPID, _ = strconv.Atoi(line[1:])
			curComm = ""
		case 'c':
			curComm = line[1:]
		case 'n':
			if curPID <= 1 || curPID == selfPID || (!safetyProbe && (strings.EqualFold(curComm, "Kong") || strings.EqualFold(curComm, "kong"))) {
				continue
			}
			idx := strings.LastIndexByte(line, ':')
			if idx < 0 {
				continue
			}
			port, pErr := strconv.Atoi(line[idx+1:])
			if pErr != nil || port < minListeningPort(safetyProbe) || port > 65535 {
				continue
			}
			pidSet[curPID] = true
			listeners = append(listeners, rawListener{pid: curPID, comm: curComm, port: port})
		}
	}
	if len(listeners) == 0 {
		return nil, true
	}
	if workspaceRoot == "" {
		seenPorts := make(map[int]bool)
		out := make([]ListeningPort, 0, len(listeners))
		for _, listener := range listeners {
			if seenPorts[listener.port] {
				continue
			}
			seenPorts[listener.port] = true
			out = append(out, ListeningPort{
				PID:     listener.pid,
				Port:    listener.port,
				Command: path.Base(listener.comm),
			})
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Port < out[j].Port })
		return out, true
	}

	var pidArg strings.Builder
	first := true
	for pid := range pidSet {
		if !first {
			pidArg.WriteByte(',')
		}
		first = false
		pidArg.WriteString(strconv.Itoa(pid))
	}
	var cwdOut bytes.Buffer
	var cwdErr bytes.Buffer
	cwdCmd := childproc.Command(ctx, lsofBin, "-Pan", "-a", "-d", "cwd", "-p", pidArg.String(), "-Fn")
	cwdCmd.Stdout = &cwdOut
	cwdCmd.Stderr = &cwdErr
	cwdRunErr := cwdCmd.Run()
	if !lsofResultKnown(ctx, cwdRunErr, cwdOut.Len(), cwdErr.Len(), safetyProbe) {
		return nil, false
	}

	inWorkspace := make(map[int]bool)
	cleanRoot := strings.TrimRight(workspaceRoot, "/")
	curPID = 0
	for _, line := range strings.Split(cwdOut.String(), "\n") {
		if len(line) < 2 {
			continue
		}
		switch line[0] {
		case 'p':
			curPID, _ = strconv.Atoi(line[1:])
		case 'n':
			dir := strings.TrimRight(line[1:], "/")
			if curPID > 0 && (dir == cleanRoot || strings.HasPrefix(dir, cleanRoot+"/")) {
				inWorkspace[curPID] = true
			}
		}
	}

	seenPorts := make(map[int]bool)
	var entries []ListeningPort
	for _, listener := range listeners {
		if !inWorkspace[listener.pid] || seenPorts[listener.port] {
			continue
		}
		seenPorts[listener.port] = true
		entries = append(entries, ListeningPort{
			PID:     listener.pid,
			Port:    listener.port,
			Command: path.Base(listener.comm),
		})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Port < entries[j].Port })
	return entries, true
}

func lsofResultKnown(ctx context.Context, runErr error, stdoutLen, stderrLen int, strict bool) bool {
	if runErr == nil {
		return true
	}
	if ctx.Err() != nil {
		return false
	}
	if strict {
		var exitErr *exec.ExitError
		return errors.As(runErr, &exitErr) && exitErr.ExitCode() == 1 && stdoutLen == 0 && stderrLen == 0
	}
	if stdoutLen > 0 {
		return true
	}
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) && exitErr.ExitCode() == 1 && stderrLen == 0 {
		return true
	}
	return false
}

func discoverLinuxProcListeningPorts(workspaceRoot string, all bool) []ListeningPort {
	ports, _ := discoverLinuxProcListeningPortsStatus(workspaceRoot, all, false)
	return ports
}

func discoverLinuxProcListeningPortsStatus(workspaceRoot string, all, safetyProbe bool) ([]ListeningPort, bool) {
	inodesToPort := make(map[string]int)
	readAny := false
	for _, procNet := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		raw, err := os.ReadFile(procNet)
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return nil, false
			}
			continue
		}
		readAny = true
		for i, line := range strings.Split(string(raw), "\n") {
			if i == 0 {
				continue
			}
			fields := strings.Fields(line)
			if len(fields) < 10 || fields[3] != "0A" {
				continue
			}
			_, portHex, ok := strings.Cut(fields[1], ":")
			if !ok {
				continue
			}
			port64, err := strconv.ParseInt(portHex, 16, 32)
			if err != nil || port64 < int64(minListeningPort(safetyProbe)) || port64 > 65535 {
				continue
			}
			inodesToPort[fields[9]] = int(port64)
		}
	}
	if !readAny {
		return nil, false
	}
	if len(inodesToPort) == 0 {
		return nil, true
	}

	cleanRoot := strings.TrimRight(workspaceRoot, "/")
	procEntries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, false
	}
	selfPID := os.Getpid()
	seenPorts := make(map[int]bool)
	var out []ListeningPort
	for _, ent := range procEntries {
		if !ent.IsDir() {
			continue
		}
		pid, pErr := strconv.Atoi(ent.Name())
		if pErr != nil || pid <= 1 || pid == selfPID {
			continue
		}
		if !all {
			cwd, cErr := os.Readlink(filepath.Join("/proc", ent.Name(), "cwd"))
			if cErr != nil {
				continue
			}
			cwd = strings.TrimRight(cwd, "/")
			if cwd != cleanRoot && !strings.HasPrefix(cwd, cleanRoot+"/") {
				continue
			}
		}
		fds, fErr := os.ReadDir(filepath.Join("/proc", ent.Name(), "fd"))
		if fErr != nil {
			continue
		}
		commBytes, _ := os.ReadFile(filepath.Join("/proc", ent.Name(), "comm"))
		comm := strings.TrimSpace(string(commBytes))
		if !safetyProbe && strings.EqualFold(comm, "kong") {
			continue
		}
		for _, fd := range fds {
			target, tErr := os.Readlink(filepath.Join("/proc", ent.Name(), "fd", fd.Name()))
			if tErr != nil || !strings.HasPrefix(target, "socket:[") {
				continue
			}
			inode := strings.TrimSuffix(strings.TrimPrefix(target, "socket:["), "]")
			if port, ok := inodesToPort[inode]; ok && !seenPorts[port] {
				seenPorts[port] = true
				out = append(out, ListeningPort{PID: pid, Port: port, Command: comm})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Port < out[j].Port })
	return out, true
}

// minListeningPort keeps the Servers UI focused on user-level listeners while
// letting the provider-tree safety probe observe every TCP listener, including
// services bound to privileged ports.
func minListeningPort(safetyProbe bool) int {
	if safetyProbe {
		return 1
	}
	return 1024
}
