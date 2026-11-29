//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"os"
	"strings"
	"sync"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/kongproto"
	"kong/internal/resourcediag"
)

// Configure the recorder before providers can report their first child.
type hostResourceProtection struct {
	policies  *resourcePolicies
	markers   *resourcediag.SessionMarkers
	refreshMu sync.Mutex
	workers   sync.WaitGroup
}

func (s *Server) configureResourceProtection() error {
	if s.resources == nil {
		return nil
	}
	policies, err := openResourcePolicies(s.cfg.StateDir)
	if err != nil {
		return err
	}
	p := &hostResourceProtection{policies: policies, markers: resourcediag.NewSessionMarkers(s.cfg.StateDir)}
	s.protection = p
	policies.onChanged = func() {
		p.refreshMu.Lock()
		defer p.refreshMu.Unlock()
		doc := policies.snapshot()
		anyEnabled := doc.Default.Mode != resourcediag.ModeOff
		for _, override := range doc.Sessions {
			anyEnabled = anyEnabled || override.Mode != resourcediag.ModeOff
		}
		if err := p.markers.SetPolicy(anyEnabled, func(id string) bool { return policies.limits(id).Mode != resourcediag.ModeOff }); err != nil {
			s.logger.Printf("session tool markers: %v", err)
		}
		s.resources.RefreshProtection()
	}
	policies.onChanged()
	s.resources.SetDiscovery(p.markers.Discover)
	return nil
}

func (s *Server) startResourceProtection(parent context.Context) func() {
	if s.protection == nil {
		return func() {}
	}
	ctx, cancel := context.WithCancel(parent)
	p := s.protection
	actions := agentsvc.ResourceProtectionActions{Cleanup: s.cleanResourceProcesses, Recheck: s.resources.Recheck, RecordTransition: s.resources.RecordProtectionTransition}
	s.resources.ConfigureProtection(resourcediag.ProtectionOptions{HostID: s.hostID, Limits: p.policies.limits, OnExceeded: func(e resourcediag.Exceedance) {
		p.workers.Add(1)
		go func() {
			defer p.workers.Done()
			e.MarkerProofs = p.markers.Proofs(e.SessionID, e.Processes)
			if err := s.terms.RememberResourceTerminals(e, s.cfg.ServerDir(), s.instanceID); err != nil {
				s.logger.Printf("terminal ownership evidence: %v", err)
			}
			if err := s.agent.ProtectSessionResources(ctx, e, actions); err != nil && ctx.Err() == nil {
				s.logger.Printf("resource protection for session %s: %v", e.SessionID, err)
			}
		}()
	}})
	stop := s.resources.Start()
	p.workers.Add(1)
	go func() {
		defer p.workers.Done()
		s.agent.RestoreSessionResourceProtection(ctx, actions)
	}()
	return func() {
		cancel()
		stop()
		p.workers.Wait()
	}
}

func (s *Server) resourceTerminalCommand(sessionID, path string, argv []string) (string, []string, bool, error) {
	p := s.protection
	if p == nil || sessionID == "" || len(argv) == 0 {
		return path, argv, false, nil
	}
	doc := p.policies.snapshot()
	spec, ok := doc.Tools[path]
	if !ok || doc.effectiveLimits(sessionID).Mode != resourcediag.ModeEnforce {
		return path, argv, false, nil
	}
	helper, args, err := resourcediag.LimitedToolCommand(s.responsiblePath, path, argv[1:], resourcediag.ToolLimits{AddressSpaceBytes: spec.AddressSpaceBytes, CPUSeconds: spec.CPUSeconds})
	if err != nil {
		return "", nil, false, err
	}
	return helper, append([]string{helper}, args...), true, nil
}

// Resample before each signal round to account for exits, rebinding and new descendants.
func (s *Server) cleanResourceProcesses(ctx context.Context, event resourcediag.Exceedance) error {
	if err := s.terms.RestoreResourceTerminals(event, s.cfg.ServerDir(), s.instanceID); err != nil {
		return err
	}
	owned, err := s.resources.OwnedProcesses(ctx, event)
	if err != nil || len(owned) == 0 {
		return err
	}
	if err := s.signalResourceProcesses(ctx, event.SessionID, owned, false); err != nil {
		return err
	}
	grace := time.NewTimer(400 * time.Millisecond)
	defer grace.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-grace.C:
	}
	for {
		owned, err = s.resources.OwnedProcesses(ctx, event)
		if err != nil || len(owned) == 0 {
			return err
		}
		if err := s.signalResourceProcesses(ctx, event.SessionID, owned, true); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}

func (s *Server) registerResourceProtectionMethods() {
	if s.protection == nil {
		return
	}
	register := func(name, desc string, ordered bool, h func(context.Context, json.RawMessage) (any, *kongproto.APIError)) {
		s.RegisterMethod("resource.protection."+name, desc, ordered, func(ctx context.Context, p kongproto.Principal, in json.RawMessage) (any, *kongproto.APIError) {
			if !canManageDevice(p) {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Resource protection requires a local owner or paired device.")
			}
			return h(ctx, in)
		})
	}
	register("get", "Read this execution host's session budgets and tool limits.", false, func(_ context.Context, _ json.RawMessage) (any, *kongproto.APIError) {
		return s.protection.policies.snapshot(), nil
	})
	register("set", "Set this host's default, one session override, or one executable's kernel limits.", true, func(_ context.Context, in json.RawMessage) (any, *kongproto.APIError) {
		var edit resourcePolicyEdit
		decoder := json.NewDecoder(bytes.NewReader(in))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&edit); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		doc, err := s.protection.policies.apply(edit)
		if err != nil {
			var pathErr *os.PathError
			if errors.As(err, &pathErr) {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
			}
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
		}
		return doc, nil
	})
	register("resume", "Recheck and release a manually paused session on its execution host.", true, func(ctx context.Context, in json.RawMessage) (any, *kongproto.APIError) {
		var req struct {
			SessionID string `json:"session_id"`
		}
		if err := json.Unmarshal(in, &req); err != nil || strings.TrimSpace(req.SessionID) == "" {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "session_id is required")
		}
		if err := s.agent.ResumeResourcePausedSession(ctx, req.SessionID); err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 409, err.Error())
		}
		return map[string]bool{"resumed": true}, nil
	})
}

func (s *Server) resourceTerminalAdmission(id string) *kongproto.APIError {
	if id != "" && s.protection != nil {
		if session, _, ok := s.agent.FindSession(id); ok && session.ResourcePaused() {
			return kongproto.NewAPIError(kongproto.ErrCodeRefused, 409, agentproto.ErrResourcePaused.Error())
		}
	}
	return nil
}
