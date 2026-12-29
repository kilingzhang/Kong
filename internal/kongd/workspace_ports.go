//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/resourcediag"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"
)

func (s *Server) registerWorkspacePortMethods() {
	s.RegisterMethod("workspace.ports.list", func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !isYourDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Listing workspace ports is only for your devices.")
		}
		var in kongrpc.WorkspacePortsListInput
		if err := json.Unmarshal(payload, &in); err != nil || strings.TrimSpace(in.RootPath) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "root_path is required")
		}
		ports := []kongrpc.WorkspacePortEntry{}
		for _, server := range s.workspaceServers(ctx, in.RootPath, in.SessionID) {
			ports = append(ports, kongrpc.WorkspacePortEntry{
				PID: server.PID, Port: server.Port, Command: server.Command,
				SessionID: server.SessionID, ServiceID: server.ServiceID,
			})
		}
		return kongrpc.WorkspacePortsListOutput{Ports: ports}, nil
	})

	s.RegisterMethod("workspace.ports.stop", func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !isYourDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Stopping workspace processes is only for your devices.")
		}
		var in kongrpc.WorkspacePortStopInput
		if err := json.Unmarshal(payload, &in); err != nil || in.PID <= 1 || strings.TrimSpace(in.RootPath) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "pid and root_path are required")
		}
		servers := s.workspaceServers(ctx, in.RootPath, in.SessionID)
		at := slices.IndexFunc(servers, func(server resourcediag.WorkspaceServer) bool { return server.PID == in.PID })
		if at < 0 {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, "This server is not running any more.")
		}
		if err := stopWorkspaceServer(ctx, in.PID, servers[at].Started); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, "The server could not be stopped: "+err.Error())
		}
		return map[string]any{"stopped": true, "pid": in.PID}, nil
	})
}

func (s *Server) workspaceServers(ctx context.Context, root, sessionID string) []resourcediag.WorkspaceServer {
	return resourcediag.DiscoverWorkspaceServers(ctx, resourcediag.ServerScope{
		Root: filepath.Clean(strings.TrimSpace(root)), SessionID: strings.TrimSpace(sessionID),
		Owners: s.resources.SessionOwners,
	})
}

// workspaceServerGrace is how long a server may take to end by itself.
const workspaceServerGrace = 3 * time.Second

// stopWorkspaceServer returns once the process is gone, so a list asked for
// afterwards no longer holds it. started guards against a reused number.
func stopWorkspaceServer(ctx context.Context, pid int, started int64) error {
	proc, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	defer proc.Release()
	end := func(signal os.Signal) error {
		if !resourcediag.ProcessRuns(pid, started) {
			return nil
		}
		if err := proc.Signal(signal); err != nil && !errors.Is(err, os.ErrProcessDone) {
			return err
		}
		return nil
	}
	gone := func(within time.Duration) bool {
		for deadline := time.Now().Add(within); time.Now().Before(deadline); {
			if !resourcediag.ProcessRuns(pid, started) {
				return true
			}
			select {
			case <-ctx.Done():
				return false
			case <-time.After(50 * time.Millisecond):
			}
		}
		return false
	}
	if runtime.GOOS != "windows" { // which has no polite way for a program without a window
		if err := end(syscall.SIGTERM); err != nil {
			return err
		}
		if gone(workspaceServerGrace) {
			return nil
		}
	}
	if err := end(os.Kill); err != nil {
		return err
	}
	if !gone(time.Second) {
		return errors.New("it is still running")
	}
	return nil
}
