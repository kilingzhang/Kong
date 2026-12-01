//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"os"
	"strings"
)

var ErrTaskDeviceUnavailable = errors.New("task device unavailable")

func (s *Service) selectSessionDevice(ctx context.Context, opts agentproto.CreateSessionOptions, project agentproto.Project) (agentproto.CreateSessionOptions, error) {
	profile := agentproto.NewUserSelectionProfile(opts.Engine, opts.Model, opts.ReasoningEffort, opts.ServiceTier)
	profile.ContextWindow = opts.ContextWindow
	profile.AlwaysThinking = opts.AlwaysThinking
	profile.Ultracode = opts.Ultracode
	if opts.UserSelection != nil {
		profile = opts.UserSelection.Clone()
	}
	requirements := opts.DeviceRequirements
	if requirements == nil {
		requirements = profile.DeviceRequirements
	}
	if requirements == nil || strings.TrimSpace(profile.ServerID) != "" {
		return opts, nil
	}
	if project.ID == "" {
		return opts, ErrProjectNotFound
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return opts, err
	}
	if s.selectTaskDevice == nil {
		return opts, fmt.Errorf("%w: automatic selection is not configured", ErrTaskDeviceUnavailable)
	}
	cwd := s.resolveSessionCwd(agentproto.Session{WorktreePath: opts.WorktreePath, WorktreeLeaseID: opts.WorktreeLeaseID}, project)
	if opts.WorktreeLeaseID != "" {
		manager := s.Worktrees()
		if manager == nil {
			return opts, fmt.Errorf("%w: worktree manager is unavailable", ErrTaskDeviceUnavailable)
		}
		if lease, ok := manager.Get(opts.WorktreeLeaseID); !ok || strings.TrimSpace(lease.Path) == "" {
			return opts, fmt.Errorf("%w: worktree lease is unavailable", ErrTaskDeviceUnavailable)
		}
	}
	if info, err := os.Stat(cwd); err != nil || !info.IsDir() {
		return opts, fmt.Errorf("%w: execution workspace %q is unavailable", ErrTaskDeviceUnavailable, cwd)
	}
	serverID, err := s.selectTaskDevice(ctx, *agentproto.CloneDeviceRequirements(requirements), cwd)
	if err != nil {
		return opts, fmt.Errorf("%w: %w", ErrTaskDeviceUnavailable, err)
	}
	serverID = strings.TrimSpace(serverID)
	if serverID == "" {
		return opts, fmt.Errorf("%w: no matching device", ErrTaskDeviceUnavailable)
	}
	profile.ServerID = serverID
	profile.DeviceRequirements = agentproto.CloneDeviceRequirements(requirements)
	opts.UserSelection = &profile
	return opts, nil
}

func preserveTaskDevice(session agentproto.Session, profile agentproto.ExecutionProfile) agentproto.ExecutionProfile {
	if session.UserSelection.DeviceRequirements != nil {
		profile.ServerID = session.UserSelection.ServerID
		profile.DeviceRequirements = agentproto.CloneDeviceRequirements(session.UserSelection.DeviceRequirements)
	}
	return profile
}
