//go:build !ios && !android

package resourcediag

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"kong/internal/childproc"
)

// ListeningPort describes one TCP listener and the process that holds it. A
// socket shared by several processes has one entry for each.
type ListeningPort struct {
	PID     int
	Port    int
	Command string
	// Localhost is whether an address of localhost reaches the listener.
	Localhost bool
}

// DiscoverAllListeningPorts returns every non-Kong TCP listener on the host,
// ordered by port. Discovery is best effort and returns nil when the platform
// has no supported process-to-listener mapping.
func DiscoverAllListeningPorts(ctx context.Context) []ListeningPort {
	ports, _ := discoverListeningPorts(ctx, false)
	return ports
}

func discoverListeningPorts(ctx context.Context, safetyProbe bool) (ports []ListeningPort, known bool) {
	switch runtime.GOOS {
	case "windows":
		ports, known = discoverWindowsListeningPorts(ctx, safetyProbe)
	case "linux":
		ports, known = discoverLinuxProcListeningPorts(safetyProbe)
	default:
		ports, known = discoverLsofListeningPorts(ctx, safetyProbe)
	}
	slices.SortStableFunc(ports, func(a, b ListeningPort) int {
		return cmp.Or(cmp.Compare(a.Port, b.Port), cmp.Compare(a.PID, b.PID))
	})
	return ports, known
}

// localhostReaches reports whether a listener on host answers on localhost.
func localhostReaches(host string) bool {
	host = strings.Trim(host, "[]")
	if host == "*" || host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsUnspecified() || ip.IsLoopback())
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
	listeners, known := discoverListeningPorts(ctx, true)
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

func discoverLsofListeningPorts(ctx context.Context, safetyProbe bool) ([]ListeningPort, bool) {
	lsofBin, err := exec.LookPath("lsof")
	if err != nil {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	var listenOut, listenErr bytes.Buffer
	cmd := childproc.Command(ctx, lsofBin, "-Pan", "-iTCP", "-sTCP:LISTEN", "-Fpcn")
	cmd.Stdout = &listenOut
	cmd.Stderr = &listenErr
	runErr := cmd.Run()
	if !lsofResultKnown(ctx, runErr, listenOut.Len(), listenErr.Len(), safetyProbe) {
		return nil, false
	}
	return parseLsofListeners(listenOut.String(), os.Getpid(), safetyProbe), true
}

// parseLsofListeners reads `lsof -Fpcn` output.
func parseLsofListeners(out string, selfPID int, safetyProbe bool) []ListeningPort {
	var listeners listenerSet
	pid, comm := 0, ""
	for line := range strings.SplitSeq(out, "\n") {
		if len(line) < 2 {
			continue
		}
		switch line[0] {
		case 'p':
			pid, _ = strconv.Atoi(line[1:])
			comm = ""
		case 'c':
			comm = line[1:]
		case 'n':
			if pid <= 1 || pid == selfPID || (!safetyProbe && strings.EqualFold(comm, "kong")) {
				continue
			}
			idx := strings.LastIndexByte(line, ':')
			if idx < 1 {
				continue
			}
			port, err := strconv.Atoi(line[idx+1:])
			if err != nil || port < minListeningPort(safetyProbe) || port > 65535 {
				continue
			}
			listeners.add(ListeningPort{PID: pid, Port: port, Command: path.Base(comm), Localhost: localhostReaches(line[1:idx])})
		}
	}
	return listeners.ports
}

// listenerSet joins the addresses one process listens on under one port.
type listenerSet struct {
	ports []ListeningPort
	index map[[2]int]int
}

func (s *listenerSet) add(entry ListeningPort) {
	key := [2]int{entry.PID, entry.Port}
	if at, ok := s.index[key]; ok {
		s.ports[at].Localhost = s.ports[at].Localhost || entry.Localhost
		return
	}
	if s.index == nil {
		s.index = make(map[[2]int]int)
	}
	s.index[key] = len(s.ports)
	s.ports = append(s.ports, entry)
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

func discoverLinuxProcListeningPorts(safetyProbe bool) ([]ListeningPort, bool) {
	type socket struct {
		port      int
		localhost bool
	}
	sockets := make(map[string]socket) // by inode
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
			ipHex, portHex, ok := strings.Cut(fields[1], ":")
			if !ok {
				continue
			}
			port, err := strconv.ParseInt(portHex, 16, 32)
			if err != nil || port < int64(minListeningPort(safetyProbe)) || port > 65535 {
				continue
			}
			sockets[fields[9]] = socket{port: int(port), localhost: procNetLocalhost(ipHex)}
		}
	}
	if !readAny {
		return nil, false
	}
	if len(sockets) == 0 {
		return nil, true
	}
	procEntries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, false
	}
	selfPID := os.Getpid()
	var out listenerSet
	for _, ent := range procEntries {
		pid, err := strconv.Atoi(ent.Name())
		if err != nil || pid <= 1 || pid == selfPID {
			continue
		}
		fds, err := os.ReadDir(filepath.Join("/proc", ent.Name(), "fd"))
		if err != nil {
			continue
		}
		commBytes, _ := os.ReadFile(filepath.Join("/proc", ent.Name(), "comm"))
		comm := strings.TrimSpace(string(commBytes))
		if !safetyProbe && strings.EqualFold(comm, "kong") {
			continue
		}
		for _, fd := range fds {
			target, err := os.Readlink(filepath.Join("/proc", ent.Name(), "fd", fd.Name()))
			if err != nil || !strings.HasPrefix(target, "socket:[") {
				continue
			}
			inode := strings.TrimSuffix(strings.TrimPrefix(target, "socket:["), "]")
			if found, ok := sockets[inode]; ok {
				out.add(ListeningPort{PID: pid, Port: found.port, Command: comm, Localhost: found.localhost})
			}
		}
	}
	return out.ports, true
}

// procNetLocalhost reads an address of /proc/net/tcp or tcp6, which is the
// kernel's words in hex.
func procNetLocalhost(ipHex string) bool {
	return strings.Trim(ipHex, "0") == "" ||
		(len(ipHex) == 8 && strings.HasSuffix(ipHex, "7F")) ||
		ipHex == "00000000000000000000000001000000"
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
