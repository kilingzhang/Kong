//go:build !ios && !android

package resourcediag

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// WorkspaceServer is a program that answers on this computer's localhost and
// belongs to a chat or to its folder.
type WorkspaceServer struct {
	ListeningPort
	Started int64 // with PID, the identity of the process
	// SessionID is the chat whose agent, terminal or service started the
	// program; empty when a person did.
	SessionID string
	// ServiceID names the managed service the program is part of.
	ServiceID string
}

// ServerScope says whose servers to look for.
type ServerScope struct {
	Root string
	// SessionID leaves out what other chats started. What this chat started
	// counts wherever it runs. Empty means everything inside Root.
	SessionID string
	// Owners adds what is known about processes without their environment.
	Owners func([]ProcEntry) map[int]string
}

// DiscoverWorkspaceServers returns the servers of a chat, ordered by port.
func DiscoverWorkspaceServers(ctx context.Context, scope ServerScope) []WorkspaceServer {
	listeners, _ := discoverListeningPorts(ctx, false)
	if len(listeners) == 0 {
		return nil
	}
	table, err := SnapshotProcessTable(false)
	if err != nil {
		return nil
	}
	owners := processOwners{byPID: make(map[int]ProcEntry, len(table)), self: os.Getpid(), env: sessionFromEnv}
	for _, entry := range table {
		owners.byPID[entry.PID] = entry
	}
	if scope.Owners != nil {
		owners.known = scope.Owners(table)
	}
	return selectServers(listeners, scope, &owners, processFolder)
}

func selectServers(listeners []ListeningPort, scope ServerScope, owners *processOwners, folderOf func(int) string) []WorkspaceServer {
	root := scope.Root
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	// Everything a person runs is inside their home folder, so a chat there
	// owns only what it started.
	home, _ := os.UserHomeDir()
	wholeHome := scope.SessionID != "" && home != "" && insideFolder(home, root)

	holders := make(map[[2]int]bool, len(listeners))
	for _, l := range listeners {
		holders[[2]int{l.PID, l.Port}] = true
	}
	var out []WorkspaceServer
	taken := make(map[int]bool)
	for _, l := range listeners {
		// The workers of a server share its socket: the first process stands
		// for all of them.
		if !l.Localhost || taken[l.Port] || holders[[2]int{owners.byPID[l.PID].PPID, l.Port}] {
			continue
		}
		claim := owners.of(l.PID)
		switch {
		case scope.SessionID != "" && claim.session != "":
			if claim.session != scope.SessionID {
				continue
			}
		case wholeHome || !insideFolder(folderOf(l.PID), root):
			continue
		}
		taken[l.Port] = true
		out = append(out, WorkspaceServer{
			ListeningPort: l, Started: owners.byPID[l.PID].Started,
			SessionID: claim.session, ServiceID: claim.service,
		})
	}
	return out
}

func insideFolder(dir, root string) bool {
	if dir == "" || root == "" {
		return false
	}
	if runtime.GOOS == "windows" {
		dir, root = strings.ToLower(dir), strings.ToLower(root)
	}
	rel, err := filepath.Rel(root, dir)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

type processClaim struct{ session, service string }

// processOwners finds the chat that started a process. Kong names the chat in
// the environment of its agents, which every program below them inherits, also
// one that was detached and outlived its parent.
type processOwners struct {
	byPID map[int]ProcEntry
	known map[int]string
	self  int
	env   func(pid int) processClaim
}

func (o *processOwners) of(pid int) processClaim {
	if claim := o.above(pid); claim.session != "" {
		return claim
	}
	// A shell that ended leaves its process group behind.
	if group := o.byPID[pid].PGID; group > 1 && group != pid {
		return o.above(group)
	}
	return processClaim{}
}

func (o *processOwners) above(pid int) processClaim {
	for range 64 {
		entry, ok := o.byPID[pid]
		if !ok || pid <= 1 || pid == o.self {
			break
		}
		if claim := o.env(pid); claim.session != "" {
			return claim
		}
		if session := o.known[pid]; session != "" {
			return processClaim{session: session}
		}
		// A parent that is younger only has the number of the real one.
		if parent := o.byPID[entry.PPID]; parent.Started > entry.Started {
			break
		}
		pid = entry.PPID
	}
	return processClaim{}
}

func sessionFromEnv(pid int) processClaim {
	var claim processClaim
	visitProcessEnv(pid, func(entry []byte) bool {
		if value, ok := strings.CutPrefix(string(entry), "KONG_SESSION_ID="); ok {
			claim.session = value
		} else if value, ok := strings.CutPrefix(string(entry), "KONG_SESSION_SERVICE_ID="); ok {
			claim.service = value
		}
		return true
	})
	return claim
}

// SessionOwners names the chat of each process that descends from an agent or
// a terminal Kong started for it.
func (r *Recorder) SessionOwners(table []ProcEntry) map[int]string {
	if r == nil {
		return nil
	}
	processes := make([]Process, len(table))
	for i, entry := range table {
		processes[i] = Process{PID: entry.PID, PPID: entry.PPID, Started: entry.Started}
	}
	out := make(map[int]string)
	r.mu.Lock()
	roots := make(map[int]Event, len(r.roots))
	for pid, root := range r.roots {
		roots[pid] = root
	}
	for _, process := range processes {
		if owner, ok := r.ownership.owners[Identity{PID: process.PID, Started: process.Started}]; ok {
			out[process.PID] = owner.sessionID
		}
	}
	r.mu.Unlock()
	for _, process := range attributeOwnedProcesses(processes, roots, nil, r.discover) {
		if process.SessionID != "" {
			out[process.PID] = process.SessionID
		}
	}
	return out
}
