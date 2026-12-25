//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/resourcediag"
	"kong/internal/wsfsclient"
)

type serverMemoryOutput struct {
	resourcediag.ServerMemory
	// ProfilePath is where the heap profile is on this computer.
	ProfilePath string `json:"profile_path,omitempty"`
}

// serverMemory says what the memory of this server is made of.
func (s *Server) serverMemory() resourcediag.ServerMemory {
	memory := resourcediag.ReadServerMemory()
	if s.agent != nil {
		memory.Histories, memory.HistoryBytes = s.agent.HistoryMemory()
	}
	memory.FolderBytes = wsfsclient.MemoryUsed()
	return memory
}

// releaseMemory lets go of everything the server can read again.
func (s *Server) releaseMemory() {
	if s.agent != nil {
		s.agent.ReleaseMemory()
	}
	wsfsclient.ReleaseMemory()
}

func (s *Server) handleServerMemory(_ context.Context, p kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
	if apiErr := yourDeviceRequired(p); apiErr != nil {
		return nil, apiErr
	}
	var in kongrpc.ServerMemoryInput
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
	}
	out := serverMemoryOutput{ServerMemory: s.serverMemory()}
	if in.Profile {
		path, err := resourcediag.WriteHeapProfile(s.cfg.StateDir)
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
		}
		out.ProfilePath = path
	}
	return out, nil
}
