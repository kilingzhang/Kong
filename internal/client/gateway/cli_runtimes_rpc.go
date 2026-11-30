package gateway

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/pathfmt"
	"strings"
	"time"

	"kong/internal/kongproto"
)

func (g *Manager) EnsureExtCLIMaps() {
	if g.extB.ExtBinaries == nil {
		g.extB.ExtBinaries = make(map[string]agentproto.ProviderBinaryState)
	}
	if g.extB.ExtBinaryLoaded == nil {
		g.extB.ExtBinaryLoaded = make(map[string]bool)
	}
	if g.extB.ExtBinaryReqBusy == nil {
		g.extB.ExtBinaryReqBusy = make(map[string]bool)
	}
	if g.extB.ExtBinariesByServer == nil {
		g.extB.ExtBinariesByServer = make(map[string]map[string]agentproto.ProviderBinaryState)
	}
	if g.extB.ExtBinariesServerLoaded == nil {
		g.extB.ExtBinariesServerLoaded = make(map[string]bool)
	}
	if g.extB.ExtBinariesServerLoading == nil {
		g.extB.ExtBinariesServerLoading = make(map[string]bool)
	}
	if g.extB.ExtBinariesServerFailedAt == nil {
		g.extB.ExtBinariesServerFailedAt = make(map[string]time.Time)
	}
	if g.extB.ExtModels == nil {
		g.extB.ExtModels = make(map[string][]agentproto.ModelOption)
	}
	if g.extB.ExtModelsLoaded == nil {
		g.extB.ExtModelsLoaded = make(map[string]bool)
	}
	if g.extB.ExtModelsLoading == nil {
		g.extB.ExtModelsLoading = make(map[string]bool)
	}
	if g.extB.ExtModelsFailedAt == nil {
		g.extB.ExtModelsFailedAt = make(map[string]time.Time)
	}
}

func (g *Manager) CustomPathPrefForExtDriver(driver string) string {
	switch driver {
	case agentproto.EngineClaude:
		return g.prefs.Integrations.ClaudeBinaryPath
	case agentproto.EngineCursor:
		return g.prefs.Integrations.CursorBinaryPath
	case agentproto.EngineOpenCode:
		return g.prefs.Integrations.OpenCodeBinaryPath
	case agentproto.EngineGrok:
		return g.prefs.Integrations.GrokBinaryPath
	case agentproto.EnginePi:
		return g.prefs.Integrations.PiBinaryPath
	case agentproto.EngineKimi:
		return g.prefs.Integrations.KimiBinaryPath
	default:
		return ""
	}
}

func (g *Manager) CurrentExternalCLIBinaryState(driver string) agentproto.ProviderBinaryState {
	g.EnsureExtCLIMaps()
	if g.extB.ExtBinaryLoaded[driver] {
		return g.extB.ExtBinaries[driver]
	}
	customPath := g.CustomPathPrefForExtDriver(driver)
	mode := agentproto.BinaryModeAuto
	if customPath != "" {
		mode = agentproto.BinaryModeCustom
	}
	return agentproto.ProviderBinaryState{
		Driver: driver,
		Config: agentproto.ProviderBinaryConfig{
			Mode:               mode,
			CustomBinaryPath:   customPath,
			Channel:            agentproto.BinaryChannelStable,
			AutoUpdateEngines:  g.prefs.Integrations.AutoUpdateEngines,
			UpdatePolicy:       g.prefs.Integrations.RuntimeUpdatePolicy,
			CheckIntervalHours: g.prefs.Integrations.RuntimeCheckIntervalHours,
		},
		Phase: agentproto.BinaryPhaseIdle,
	}
}

func (g *Manager) ApplyExternalCLIBinaryState(st agentproto.ProviderBinaryState) {
	if st.Driver == "" {
		return
	}
	g.EnsureExtCLIMaps()
	g.extB.ExtBinaries[st.Driver] = st
	g.extB.ExtBinaryLoaded[st.Driver] = true
}

func (g *Manager) ApplyCLIRuntimeBinaryState(st agentproto.ProviderBinaryState) {
	switch st.Driver {
	case agentproto.EngineCodex:
		g.host.ApplyCodexBinaryState(st)
	case agentproto.EngineAntigravity:
		g.host.ApplyAntigravityBinaryState(st)
	default:
		g.ApplyExternalCLIBinaryState(st)
	}
}

func (g *Manager) CurrentCLIRuntimeBinaryState(driver string) agentproto.ProviderBinaryState {
	switch driver {
	case agentproto.EngineCodex:
		return g.host.CurrentCodexBinaryState()
	case agentproto.EngineAntigravity:
		return g.host.CurrentAntigravityBinaryState()
	default:
		g.EnsureExtCLIMaps()
		return g.extB.ExtBinaries[driver]
	}
}

func (g *Manager) SetCLIRuntimeReqBusy(driver string, busy bool) {
	switch driver {
	case agentproto.EngineCodex:
		g.host.SetCodexBinaryReqBusy(busy)
	case agentproto.EngineAntigravity:
		g.host.SetAntigravityBinaryReqBusy(busy)
	default:
		g.EnsureExtCLIMaps()
		g.extB.ExtBinaryReqBusy[driver] = busy
	}
}

const extBinariesRetryCooldown = 5 * time.Second

func (g *Manager) ExternalCLIBinaryStateForServer(serverID, driver string) (agentproto.ProviderBinaryState, bool) {
	g.EnsureExtCLIMaps()
	sid := pathfmt.NormalizeServerID(serverID)
	drv := agentproto.NormalizeEngine(driver)
	if sid == LocalServerID {
		return g.CurrentExternalCLIBinaryState(drv), g.extB.ExtBinaryLoaded[drv]
	}
	if byDrv := g.extB.ExtBinariesByServer[sid]; byDrv != nil {
		if st, ok := byDrv[drv]; ok {
			return st, true
		}
	}
	failedRecently := false
	if failedAt, ok := g.extB.ExtBinariesServerFailedAt[sid]; ok && time.Since(failedAt) < extBinariesRetryCooldown {
		failedRecently = true
	}
	if !g.extB.ExtBinariesServerLoaded[sid] && !g.extB.ExtBinariesServerLoading[sid] && !failedRecently {
		g.RefreshExternalCLIBinariesForServerAsync(sid)
	}
	return agentproto.ProviderBinaryState{Driver: drv, Phase: agentproto.BinaryPhaseIdle}, g.extB.ExtBinariesServerLoaded[sid]
}

func (g *Manager) RefreshExternalCLIBinariesForServerAsync(serverID string) {
	g.EnsureExtCLIMaps()
	sid := pathfmt.NormalizeServerID(serverID)
	if sid == LocalServerID {
		g.RefreshExternalCLIBinariesAsync()
		return
	}
	if g.extB.ExtBinariesServerLoading[sid] {
		return
	}
	if !g.HasControlBackendFor(sid) {
		return
	}
	gen := g.ServerGenFor(sid)
	g.extB.ExtBinariesServerLoading[sid] = true
	g.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var m map[string]agentproto.ProviderBinaryState
		_, err := g.CallServerNode(ctx, sid, "provider.binary.list", nil, &m)
		g.host.RunOnCodexBinaryMain(func() {
			g.EnsureExtCLIMaps()
			g.extB.ExtBinariesServerLoading[sid] = false
			if g.ServerGenFor(sid) != gen {
				return
			}
			if err != nil {
				g.extB.ExtBinariesServerFailedAt[sid] = time.Now()
				return
			}
			delete(g.extB.ExtBinariesServerFailedAt, sid)
			g.extB.ExtBinariesServerLoaded[sid] = true
			prev := g.extB.ExtBinariesByServer[sid]
			changed := len(prev) != len(m)
			if !changed {
				for k, v := range m {
					pv, ok := prev[k]
					if !ok || pv.Installed != v.Installed || pv.ExecutablePath != v.ExecutablePath ||
						pv.InstalledVersion != v.InstalledVersion || pv.AuthStatus != v.AuthStatus ||
						pv.Phase != v.Phase {
						changed = true
						break
					}
				}
			}
			g.extB.ExtBinariesByServer[sid] = m
			if changed {
				g.host.InvalidateAllWindows()
			}
		})
	})
}

func (g *Manager) ExternalEngineModelsKey(serverID, engine string) string {
	return pathfmt.NormalizeServerID(serverID) + "::" + agentproto.NormalizeEngine(engine)
}

const extModelsRetryCooldown = 15 * time.Second

func (g *Manager) ExternalEngineModelsLoadingForServer(serverID, engine string) bool {
	g.EnsureExtCLIMaps()
	sid := pathfmt.NormalizeServerID(serverID)
	eng := agentproto.NormalizeEngine(engine)
	return g.extB.ExtModelsLoading[g.ExternalEngineModelsKey(sid, eng)]
}

func (g *Manager) ExternalEngineModelsForServer(serverID, engine string) []agentproto.ModelOption {
	g.EnsureExtCLIMaps()
	sid := pathfmt.NormalizeServerID(serverID)
	eng := agentproto.NormalizeEngine(engine)
	key := g.ExternalEngineModelsKey(sid, eng)
	if models, ok := g.extB.ExtModels[key]; ok && len(models) > 0 {
		return models
	}
	failedRecently := false
	if failedAt, ok := g.extB.ExtModelsFailedAt[key]; ok && time.Since(failedAt) < extModelsRetryCooldown {
		failedRecently = true
	}
	if !g.extB.ExtModelsLoaded[key] && !g.extB.ExtModelsLoading[key] && !failedRecently {
		st, _ := g.ExternalCLIBinaryStateForServer(sid, eng)
		if st.Installed {
			g.RefreshExternalEngineModelsAsync(sid, eng, false)
		}
	}
	return g.extB.ExtModels[key]
}

func (g *Manager) RefreshExternalEngineModelsAsync(serverID, engine string, refresh bool) {
	g.EnsureExtCLIMaps()
	sid := pathfmt.NormalizeServerID(serverID)
	eng := agentproto.NormalizeEngine(engine)
	if !agentproto.IsSecondaryOptionalCLIDriver(eng) {
		return
	}
	key := g.ExternalEngineModelsKey(sid, eng)
	if g.extB.ExtModelsLoading[key] {
		return
	}
	if !g.HasControlBackendFor(sid) {
		return
	}
	gen := g.ServerGenFor(sid)
	g.extB.ExtModelsLoading[key] = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		var resp struct {
			Driver string                   `json:"driver"`
			Models []agentproto.ModelOption `json:"models"`
		}
		_, err := g.CallServerNode(ctx, sid, "provider.models.list", map[string]any{
			"driver":  eng,
			"refresh": refresh,
		}, &resp)
		g.host.RunOnCodexBinaryMain(func() {
			g.EnsureExtCLIMaps()
			g.extB.ExtModelsLoading[key] = false
			if g.ServerGenFor(sid) != gen {
				return
			}
			if err == nil {
				g.extB.ExtModelsLoaded[key] = true
				delete(g.extB.ExtModelsFailedAt, key)
				g.extB.ExtModels[key] = resp.Models
				g.host.InvalidateAllWindows()
			} else {
				g.extB.ExtModelsFailedAt[key] = time.Now()
				g.host.InvalidateAllWindows()
			}
		})
	}()
}

func (g *Manager) ApplyExternalCLIRuntimesMap(m map[string]agentproto.ProviderBinaryState) {
	if st, ok := m[agentproto.EngineCodex]; ok {
		g.host.ApplyCodexBinaryState(st)
	}
	if st, ok := m[agentproto.EngineAntigravity]; ok {
		g.host.ApplyAntigravityBinaryState(st)
	}
	for _, drv := range agentproto.ExternalCLIDrivers {
		if st, ok := m[drv]; ok {
			g.ApplyExternalCLIBinaryState(st)
		}
	}
}

func (g *Manager) RefreshExternalCLIBinariesAsync() {
	g.EnsureExtCLIMaps()
	if !g.HasControlBackendFor(LocalServerID) {
		return
	}
	gen := g.srv.Gen
	g.host.SetExtBinaryLoading(true)
	g.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var m map[string]agentproto.ProviderBinaryState
		_, err := g.CallServerNode(ctx, LocalServerID, "provider.binary.list", nil, &m)
		g.host.RunOnCodexBinaryMain(func() {
			if g.srv.Gen != gen {
				return
			}
			g.host.SetExtBinaryLoading(false)
			if err == nil {
				g.ApplyExternalCLIRuntimesMap(m)
			}
			g.host.InvalidateAllWindows()
		})
	})
}

func (g *Manager) ConfigureExternalCLISharedPolicy(policy string, intervalHours float64) {
	if !g.HasControlBackendFor(LocalServerID) {
		return
	}
	gen := g.srv.Gen
	payload := map[string]any{
		"driver":               "*",
		"update_policy":        policy,
		"check_interval_hours": intervalHours,
	}
	g.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var m map[string]agentproto.ProviderBinaryState
		_, err := g.CallServerNode(ctx, LocalServerID, "provider.binary.configure", payload, &m)
		g.host.RunOnCodexBinaryMain(func() {
			if g.srv.Gen != gen {
				return
			}
			if err == nil {
				g.ApplyExternalCLIRuntimesMap(m)
				g.host.InvalidateAllWindows()
			}
		})
	})
}

func (g *Manager) RunExternalCLIBinaryRPC(driver, method string, payload any, timeout time.Duration) {
	g.EnsureExtCLIMaps()
	if !g.HasControlBackendFor(LocalServerID) {
		return
	}
	gen := g.srv.Gen
	g.SetCLIRuntimeReqBusy(driver, true)
	g.host.InvalidateAllWindows()
	g.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		var st agentproto.ProviderBinaryState
		_, err := g.CallServerNode(ctx, LocalServerID, method, payload, &st)
		var refreshed agentproto.ProviderBinaryState
		var refreshedOK bool
		if err != nil {
			refCtx, refCancel := context.WithTimeout(context.Background(), 8*time.Second)
			if _, rErr := g.CallServerNode(refCtx, LocalServerID, "provider.binary.status", map[string]any{"driver": driver}, &refreshed); rErr == nil && refreshed.Driver != "" {
				refreshedOK = true
			}
			refCancel()
		}
		g.host.RunOnCodexBinaryMain(func() {
			if g.srv.Gen != gen {
				return
			}
			g.SetCLIRuntimeReqBusy(driver, false)
			if err == nil && agentchat.ShouldApplyBinaryRPCState(g.CurrentCLIRuntimeBinaryState(driver), st) {
				g.ApplyCLIRuntimeBinaryState(st)
			} else if err != nil {
				next := g.CurrentCLIRuntimeBinaryState(driver)
				if refreshedOK && agentchat.ShouldApplyBinaryRPCState(next, refreshed) {
					next = refreshed
				}
				if next.Driver == "" {
					next.Driver = driver
				}
				if next.ErrorKind == "" && !strings.HasSuffix(method, ".cancel") {
					next.ErrorKind = "rpc_failed"
					next.ErrorDetail = err.Error()
				}
				g.ApplyCLIRuntimeBinaryState(next)
			}
			g.host.InvalidateAllWindows()
		})
	})
}

func (g *Manager) InstallExternalCLIBinaryAsync(driver string) {
	g.RunExternalCLIBinaryRPC(driver, "provider.binary.install", map[string]any{"driver": driver}, 15*time.Second)
}

func APIErrorMessage(err error) string {
	if err == nil {
		return ""
	}
	var apiErr *kongproto.APIError
	if errors.As(err, &apiErr) && strings.TrimSpace(apiErr.Message) != "" {
		return strings.TrimSpace(apiErr.Message)
	}
	return err.Error()
}

func (g *Manager) ApplyKongCLIState(st agentproto.KongCLICommandState) {
	g.ApplyKongCLIStateForServer(LocalServerID, st)
}

func (g *Manager) ApplyKongCLIStateForServer(serverID string, st agentproto.KongCLICommandState) {
	sid := pathfmt.NormalizeServerID(serverID)
	kc, ok := g.host.GetKongCLIState(sid)
	if !ok && sid != LocalServerID {
		return
	}
	kc.State = st
	kc.Loaded = true
	if st.ErrorKind == "" && st.InstalledPath != "" {
		kc.ErrFallback = ""
	}
	g.host.SetKongCLIState(sid, kc)
}

func (g *Manager) KongCLIStateForServer(serverID string) (st agentproto.KongCLICommandState, loaded, loading, reqBusy bool, errFallback string) {
	sid := pathfmt.NormalizeServerID(serverID)
	if kc, ok := g.host.GetKongCLIState(sid); ok {
		return kc.State, kc.Loaded, kc.Loading, kc.ReqBusy, kc.ErrFallback
	}
	return agentproto.KongCLICommandState{}, false, false, false, ""
}

func (g *Manager) RefreshKongCLIStatusAsync() {
	g.RefreshKongCLIStatusForServerAsync(LocalServerID, true)
}

func (g *Manager) RefreshKongCLIStatusForServerAsync(serverID string, force bool) {
	sid := pathfmt.NormalizeServerID(serverID)
	if !g.HasControlBackendFor(sid) {
		return
	}
	kc, ok := g.host.GetKongCLIState(sid)
	if !ok {
		return
	}
	if sid != LocalServerID && (kc.Loading || (kc.Loaded && !force)) {
		return
	}
	kc.Loading = true
	g.host.SetKongCLIState(sid, kc)
	gen := g.ServerGenFor(sid)
	g.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var st agentproto.KongCLICommandState
		_, err := g.CallServerNode(ctx, sid, "kong.cli.status", nil, &st)
		g.host.RunOnCodexBinaryMain(func() {
			cur, curOK := g.host.GetKongCLIState(sid)
			if curOK {
				cur.Loading = false
				g.host.SetKongCLIState(sid, cur)
			}
			if g.ServerGenFor(sid) != gen {
				return
			}
			if err == nil {
				g.ApplyKongCLIStateForServer(sid, st)
			}
			g.host.InvalidateAllWindows()
		})
	})
}

func (g *Manager) RunKongCLIRPCForServer(serverID, method string) {
	sid := pathfmt.NormalizeServerID(serverID)
	if kc, ok := g.host.GetKongCLIState(sid); ok {
		kc.ErrFallback = ""
		kc.State.ErrorKind = ""
		kc.State.ErrorPath = ""
		kc.State.ErrorDetail = ""
		g.host.SetKongCLIState(sid, kc)
	}
	if !g.HasControlBackendFor(sid) {
		return
	}
	gen := g.ServerGenFor(sid)
	if kc, ok := g.host.GetKongCLIState(sid); ok {
		kc.ReqBusy = true
		g.host.SetKongCLIState(sid, kc)
	}
	g.host.InvalidateAllWindows()
	g.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var st agentproto.KongCLICommandState
		_, err := g.CallServerNode(ctx, sid, method, nil, &st)
		var refreshed agentproto.KongCLICommandState
		var refreshedOK bool
		if err != nil {
			refCtx, refCancel := context.WithTimeout(context.Background(), 8*time.Second)
			if _, rErr := g.CallServerNode(refCtx, sid, "kong.cli.status", nil, &refreshed); rErr == nil {
				refreshedOK = true
			}
			refCancel()
		}
		g.host.RunOnCodexBinaryMain(func() {
			if kc, ok := g.host.GetKongCLIState(sid); ok {
				kc.ReqBusy = false
				if err == nil && g.ServerGenFor(sid) == gen {
					kc.ErrFallback = ""
				}
				g.host.SetKongCLIState(sid, kc)
			}
			if g.ServerGenFor(sid) != gen {
				return
			}
			if err == nil {
				g.ApplyKongCLIStateForServer(sid, st)
			} else {
				if refreshedOK {
					g.ApplyKongCLIStateForServer(sid, refreshed)
				}
				cur, _, _, _, _ := g.KongCLIStateForServer(sid)
				fallback := ""
				if cur.ErrorKind == "" {
					fallback = APIErrorMessage(err)
				}
				if kc, ok := g.host.GetKongCLIState(sid); ok {
					kc.ErrFallback = fallback
					g.host.SetKongCLIState(sid, kc)
				}
			}
			g.host.InvalidateAllWindows()
		})
	})
}

func (g *Manager) InstallAntigravityBinaryAsync(reinstall bool) {
	g.host.RunAntigravityBinaryRPC("provider.binary.install", map[string]any{"driver": agentproto.EngineAntigravity, "reinstall": reinstall}, 10*time.Second)
}

func (g *Manager) CancelAntigravityBinaryInstallAsync() {
	g.host.RunAntigravityBinaryRPC("provider.binary.cancel", map[string]any{"driver": agentproto.EngineAntigravity, "operation_id": g.host.CurrentAntigravityBinaryState().OperationID}, 10*time.Second)
}
