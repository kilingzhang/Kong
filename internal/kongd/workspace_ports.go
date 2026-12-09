//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/resourcediag"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

func (s *Server) registerWorkspacePortMethods() {
	s.RegisterMethod("workspace.ports.list", func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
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

	s.RegisterMethod("workspace.ports.stop", func(ctx context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageDevice(p) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Stopping workspace processes requires an authenticated owner or paired device.")
		}
		var in kongrpc.WorkspacePortStopInput
		if err := json.Unmarshal(payload, &in); err != nil || in.PID <= 1 || strings.TrimSpace(in.RootPath) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "pid and root_path are required")
		}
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

func discoverWorkspaceListeningPorts(ctx context.Context, workspaceRoot string) []kongrpc.WorkspacePortEntry {
	listeners := resourcediag.DiscoverListeningPorts(ctx, workspaceRoot)
	if len(listeners) == 0 {
		return nil
	}
	out := make([]kongrpc.WorkspacePortEntry, 0, len(listeners))
	for _, listener := range listeners {
		out = append(out, kongrpc.WorkspacePortEntry{
			PID:     listener.PID,
			Port:    listener.Port,
			Command: listener.Command,
		})
	}
	return out
}
