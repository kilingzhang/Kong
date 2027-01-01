package chat

import (
	"context"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/locales"
)

func agentSandboxIcon(mode string) kit.IconRef {
	switch agentproto.NormalizeRuntimeMode(mode) {
	case agentproto.RuntimeModeReadOnly:
		return kit.AgentShieldReadIcon
	case agentproto.RuntimeModeAuto:
		return kit.AgentSparkIcon
	case agentproto.RuntimeModeFullAccess:
		return kit.AgentShieldFullIcon
	default:
		return kit.AgentShieldWriteIcon
	}
}

func runtimeModeLimitsCacheKey(serverID, engine, cwd string) string {
	return pathfmt.NormalizeServerID(serverID) + "\x00" + agentproto.NormalizeEngine(engine) + "\x00" + strings.TrimSpace(cwd)
}

func (a *Controller) runtimeModeLimitsFor(serverID, engine, cwd string) ([]string, []agentproto.RuntimeModeLimit, bool) {
	if a == nil || a.State.StatCaches.runtimeModeLimits == nil {
		return nil, nil, false
	}
	entry := a.State.StatCaches.runtimeModeLimits[runtimeModeLimitsCacheKey(serverID, engine, cwd)]
	if entry == nil || entry.fetchedAt.IsZero() {
		return nil, nil, false
	}
	return entry.supported, entry.limits, true
}

func (a *Controller) ensureRuntimeModeLimitsAsync(serverID, engine, cwd string) {
	if a == nil {
		return
	}
	norm := agentproto.NormalizeEngine(engine)
	if !a.Host.ProviderCapabilitiesForServer(serverID, norm).SupportsRuntimeModeLimits {
		return
	}
	sid := pathfmt.NormalizeServerID(serverID)
	if !a.gwMgr.HasControlBackendFor(sid) {
		return
	}
	if a.State.StatCaches.runtimeModeLimits == nil {
		a.State.StatCaches.runtimeModeLimits = make(map[string]*agentRuntimeModeLimitEntry)
	}
	cleanCwd := strings.TrimSpace(cwd)
	key := runtimeModeLimitsCacheKey(sid, norm, cleanCwd)
	entry := a.State.StatCaches.runtimeModeLimits[key]
	if entry == nil {
		entry = &agentRuntimeModeLimitEntry{}
		a.State.StatCaches.runtimeModeLimits[key] = entry
	}
	if entry.inFlight || (!entry.fetchedAt.IsZero() && time.Since(entry.fetchedAt) < 30*time.Second) {
		return
	}
	entry.inFlight = true
	gen := a.gwMgr.ServerGenFor(sid)
	go func() {
		ctx := context.Background()
		var resp agentproto.RuntimeModeLimitsResponse
		err := a.gwMgr.CallServerNode(ctx, sid, "provider.runtime_mode_limits", map[string]any{
			"driver": norm,
			"cwd":    cleanCwd,
		}, &resp)
		a.Host.RunOnCodexBinaryMain(func() {
			if a.State.StatCaches.runtimeModeLimits == nil {
				a.State.StatCaches.runtimeModeLimits = make(map[string]*agentRuntimeModeLimitEntry)
			}
			cur := a.State.StatCaches.runtimeModeLimits[key]
			if cur == nil {
				cur = &agentRuntimeModeLimitEntry{}
				a.State.StatCaches.runtimeModeLimits[key] = cur
			}
			cur.inFlight = false
			if a.gwMgr.ServerGenFor(sid) != gen || !a.gwMgr.HasControlBackendFor(sid) {
				return
			}
			cur.fetchedAt = time.Now()
			if err != nil {
				return
			}
			changed := !slices.Equal(cur.supported, resp.SupportedModes) || !slices.Equal(cur.limits, resp.Limits)
			cur.supported = slices.Clone(resp.SupportedModes)
			cur.limits = slices.Clone(resp.Limits)
			if changed {
				a.Host.InvalidateAllWindows()
			}
		})
	}()
}

// sandboxChoice is what an agent may be allowed to do.
type sandboxChoice struct {
	Mode, Label string
	// Off says that the computer does not allow it, and Reason why.
	Off    bool
	Reason string
}

// sandboxChoices are what an agent may be allowed to do on a computer. The one
// it is allowed now is always among them.
func (a *Controller) sandboxChoices(tx locales.Messages, serverID, engine, cwd, now string) []sandboxChoice {
	norm := agentproto.NormalizeEngine(engine)
	supported, limits, known := a.runtimeModeLimitsFor(serverID, norm, cwd)
	auto := agentproto.NormalizeRuntimeMode(now) == agentproto.RuntimeModeAuto
	if !auto {
		modes := a.Host.SupportedRuntimeModesForServer(serverID, norm)
		if known && len(supported) > 0 && a.Host.ProviderCapabilitiesForServer(serverID, norm).SupportsRuntimeModeLimits {
			modes = supported
		}
		auto = slices.Contains(modes, agentproto.RuntimeModeAuto)
	}
	choices := []sandboxChoice{{Mode: agentproto.RuntimeModeFullAccess, Label: tx.AgentSandboxFullAccess()}}
	if auto {
		choices = append(choices, sandboxChoice{Mode: agentproto.RuntimeModeAuto, Label: tx.AgentSandboxAuto()})
	}
	choices = append(choices,
		sandboxChoice{Mode: agentproto.RuntimeModeWorkspaceWrite, Label: tx.AgentSandboxWorkspaceWrite()},
		sandboxChoice{Mode: agentproto.RuntimeModeReadOnly, Label: tx.AgentSandboxReadOnly()},
	)
	for _, limit := range limits {
		if !limit.Disabled {
			continue
		}
		for i := range choices {
			if choices[i].Mode == agentproto.NormalizeRuntimeMode(limit.Mode) {
				choices[i].Off, choices[i].Reason = true, strings.TrimSpace(limit.Reason)
			}
		}
	}
	return choices
}

func sandboxModeLabel(tx locales.Messages, choices []sandboxChoice, mode string) string {
	for _, choice := range choices {
		if choice.Mode == mode {
			return choice.Label
		}
	}
	return tx.AgentSandboxFullAccess()
}
