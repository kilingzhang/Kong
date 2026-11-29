//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"encoding/json"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func (s *Server) registerWorkspacePortMethods() {
	s.RegisterMethod("workspace.ports.list", "Inspect listening TCP ports whose working directory belongs to a workspace root (on demand).", false, func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Listing workspace ports requires an authenticated owner or paired device.")
		}
		var in kongrpc.WorkspacePortsListInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.RootPath) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "root_path is required")
		}
		ports := discoverWorkspaceListeningPorts(ctx, filepath.Clean(strings.TrimSpace(in.RootPath)))
		if ports == nil {
			ports = []kongrpc.WorkspacePortEntry{}
		}
		return kongrpc.WorkspacePortsListOutput{Ports: ports}, nil
	})

	s.RegisterMethod("workspace.ports.stop", "Gracefully terminate a listening dev-server PID verified to belong to root_path.", true, func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Stopping workspace processes requires an authenticated owner or paired device.")
		}
		var in kongrpc.WorkspacePortStopInput
		if err := json.Unmarshal(payload, &in); err != nil || in.PID <= 1 || strings.TrimSpace(in.RootPath) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "pid and root_path are required")
		}
		// Verify PID actually belongs to root_path before signaling.
		ports := discoverWorkspaceListeningPorts(ctx, filepath.Clean(strings.TrimSpace(in.RootPath)))
		owned := false
		for _, entry := range ports {
			if entry.PID == in.PID {
				owned = true
				break
			}
		}
		if !owned {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, "pid is not a listening process inside root_path")
		}
		proc, err := os.FindProcess(in.PID)
		if err != nil || proc == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, "process not found")
		}
		if runtime.GOOS == "windows" {
			_ = proc.Kill()
		} else {
			_ = proc.Signal(syscall.SIGTERM)
		}
		return map[string]any{"stopped": true, "pid": in.PID}, nil
	})
}

func discoverWorkspaceListeningPorts(parentCtx context.Context, workspaceRoot string) []kongrpc.WorkspacePortEntry {
	if runtime.GOOS == "windows" || workspaceRoot == "" {
		return nil
	}
	if resolved, err := filepath.EvalSymlinks(workspaceRoot); err == nil && resolved != "" {
		workspaceRoot = resolved
	}
	if runtime.GOOS == "linux" {
		if entries := discoverLinuxProcListeningPorts(workspaceRoot); entries != nil {
			return entries
		}
	}
	return discoverLsofListeningPorts(parentCtx, workspaceRoot)
}

// discoverLsofListeningPorts uses two single batched lsof passes (zero loops).
func discoverLsofListeningPorts(parentCtx context.Context, workspaceRoot string) []kongrpc.WorkspacePortEntry {
	lsofBin, err := exec.LookPath("lsof")
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(parentCtx, 2*time.Second)
	defer cancel()

	var listenOut bytes.Buffer
	cmd := exec.CommandContext(ctx, lsofBin, "-Pan", "-iTCP", "-sTCP:LISTEN", "-Fpcn")
	cmd.Stdout = &listenOut
	_ = cmd.Run()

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
			if curPID <= 1 || curPID == selfPID || strings.EqualFold(curComm, "Kong") || strings.EqualFold(curComm, "kong") {
				continue
			}
			idx := strings.LastIndexByte(line, ':')
			if idx < 0 {
				continue
			}
			port, pErr := strconv.Atoi(line[idx+1:])
			if pErr != nil || port < 1024 || port > 65535 {
				continue
			}
			pidSet[curPID] = true
			listeners = append(listeners, rawListener{pid: curPID, comm: curComm, port: port})
		}
	}
	if len(listeners) == 0 {
		return nil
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
	cwdCmd := exec.CommandContext(ctx, lsofBin, "-Pan", "-a", "-d", "cwd", "-p", pidArg.String(), "-Fn")
	cwdCmd.Stdout = &cwdOut
	_ = cwdCmd.Run()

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
	var entries []kongrpc.WorkspacePortEntry
	for _, l := range listeners {
		if !inWorkspace[l.pid] || seenPorts[l.port] {
			continue
		}
		seenPorts[l.port] = true
		entries = append(entries, kongrpc.WorkspacePortEntry{
			PID:     l.pid,
			Port:    l.port,
			Command: path.Base(l.comm),
		})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Port < entries[j].Port })
	return entries
}

// discoverLinuxProcListeningPorts reads /proc/net/tcp{,6} and /proc/<pid>/cwd
// directly with zero external subprocess spawns on Linux hosts.
func discoverLinuxProcListeningPorts(workspaceRoot string) []kongrpc.WorkspacePortEntry {
	inodesToPort := make(map[string]int)
	for _, procNet := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		raw, err := os.ReadFile(procNet)
		if err != nil {
			continue
		}
		for i, line := range strings.Split(string(raw), "\n") {
			if i == 0 {
				continue
			}
			fields := strings.Fields(line)
			if len(fields) < 10 || fields[3] != "0A" { // 0A == TCP_LISTEN
				continue
			}
			_, portHex, ok := strings.Cut(fields[1], ":")
			if !ok {
				continue
			}
			port64, err := strconv.ParseInt(portHex, 16, 32)
			if err != nil || port64 < 1024 || port64 > 65535 {
				continue
			}
			inodesToPort[fields[9]] = int(port64)
		}
	}
	if len(inodesToPort) == 0 {
		return nil
	}

	cleanRoot := strings.TrimRight(workspaceRoot, "/")
	procEntries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	selfPID := os.Getpid()
	seenPorts := make(map[int]bool)
	var out []kongrpc.WorkspacePortEntry
	for _, ent := range procEntries {
		if !ent.IsDir() {
			continue
		}
		pid, pErr := strconv.Atoi(ent.Name())
		if pErr != nil || pid <= 1 || pid == selfPID {
			continue
		}
		cwd, cErr := os.Readlink(filepath.Join("/proc", ent.Name(), "cwd"))
		if cErr != nil {
			continue
		}
		cwd = strings.TrimRight(cwd, "/")
		if cwd != cleanRoot && !strings.HasPrefix(cwd, cleanRoot+"/") {
			continue
		}
		fds, fErr := os.ReadDir(filepath.Join("/proc", ent.Name(), "fd"))
		if fErr != nil {
			continue
		}
		commBytes, _ := os.ReadFile(filepath.Join("/proc", ent.Name(), "comm"))
		comm := strings.TrimSpace(string(commBytes))
		if strings.EqualFold(comm, "kong") {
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
				out = append(out, kongrpc.WorkspacePortEntry{PID: pid, Port: port, Command: comm})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Port < out[j].Port })
	return out
}
