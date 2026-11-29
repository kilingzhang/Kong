package chat

import (
	"kong/internal/client/gateway"
	"kong/internal/pathfmt"
	"context"
	"github.com/egoist/mygo"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"time"
)

func (a *Controller) ApplyCodexStatus(serverID string, st agentproto.DaemonStatus) {
	sid := pathfmt.NormalizeServerID(serverID)
	now := time.Now()
	if a != nil {
		a.State.ProviderStat.Catalog.ApplyStatusSnapshot(sid, agentproto.BuildCodexProviderStatusSnapshot(st))
	}
	if sid == gateway.LocalServerID {
		if len(st.Models) == 0 && st.Error != "" && len(a.State.ProviderStat.Daemon.Models) > 0 {
			st.Models = a.State.ProviderStat.Daemon.Models
		}
		a.State.ProviderStat.DaemonErr = ""
		a.State.ProviderStat.Daemon = st
		a.State.ProviderStat.DaemonLoaded = true
		a.State.ProviderStat.DaemonLoading = false
		a.State.ProviderStat.DaemonUpdatedAt = now
		return
	}
	a.gw.Mu.Lock()
	if cur := a.gw.Nodes[sid]; cur != nil {
		if len(st.Models) == 0 && st.Error != "" && len(cur.Providers.DaemonStatus.Models) > 0 {
			st.Models = cur.Providers.DaemonStatus.Models
		}
		cur.Providers.DaemonStatus = st
		cur.Providers.DaemonLoaded = true
		cur.Providers.DaemonLoading = false
		cur.Providers.DaemonUpdatedAt = now
	}
	a.gw.Mu.Unlock()
}

func (a *Controller) CodexStatusForServer(serverID string) (agentproto.DaemonStatus, bool) {
	sid := pathfmt.NormalizeServerID(serverID)
	if sid == gateway.LocalServerID {
		return a.State.ProviderStat.Daemon, a.State.ProviderStat.DaemonLoaded || len(a.State.ProviderStat.Daemon.Models) > 0
	}
	a.gw.Mu.RLock()
	defer a.gw.Mu.RUnlock()
	if cur := a.gw.Nodes[sid]; cur != nil {
		return cur.Providers.DaemonStatus, cur.Providers.DaemonLoaded || len(cur.Providers.DaemonStatus.Models) > 0
	}
	return agentproto.DaemonStatus{}, false
}

func (a *Controller) CodexLoadingForServer(serverID string) bool {
	sid := pathfmt.NormalizeServerID(serverID)
	if sid == gateway.LocalServerID {
		return a.State.ProviderStat.DaemonLoading
	}
	a.gw.Mu.RLock()
	defer a.gw.Mu.RUnlock()
	if cur := a.gw.Nodes[sid]; cur != nil {
		return cur.Providers.DaemonLoading
	}
	return false
}

func (a *Controller) codexStatusStaleForServer(serverID string, maxAge time.Duration) bool {
	sid := pathfmt.NormalizeServerID(serverID)
	var updatedAt time.Time
	if sid == gateway.LocalServerID {
		updatedAt = a.State.ProviderStat.DaemonUpdatedAt
	} else {
		a.gw.Mu.RLock()
		if cur := a.gw.Nodes[sid]; cur != nil {
			updatedAt = cur.Providers.DaemonUpdatedAt
		}
		a.gw.Mu.RUnlock()
	}
	return updatedAt.IsZero() || time.Since(updatedAt) >= maxAge
}

func (a *Controller) RefreshCodexStatusAsync() {
	a.RefreshCodexStatusForServerAsync(gateway.LocalServerID)
}

// ensureModelCatalogsForServerAsync refreshes missing or stale engine model
// catalogs for serverID on demand (when selecting a remote project/session,
// opening the model picker, or reconnecting an active pane's peer).
func (a *Controller) EnsureModelCatalogsForServerAsync(serverID string) {
	sid := pathfmt.NormalizeServerID(serverID)
	if !a.gwMgr.HasControlBackendFor(sid) {
		return
	}
	if cxSt, ok := a.CodexStatusForServer(sid); !ok || len(cxSt.Models) == 0 || a.codexStatusStaleForServer(sid, 60*time.Second) {
		a.RefreshCodexStatusForServerAsync(sid)
	}
	if agySt, ok := a.AntigravityStatusForServer(sid); !ok || !agySt.Account.SignedIn || len(agySt.Models) == 0 || a.antigravityStatusStaleForServer(sid, 60*time.Second) {
		a.RefreshAntigravityStatusForServerAsync(sid)
	}
	if clSt, ok := a.Host.ClaudeStatusForServer(sid); !ok || !clSt.Probed || len(clSt.Models) == 0 {
		a.Host.RefreshClaudeStatusForServerAsync(sid, false)
	}
	if a.Host.FakeAgentSandboxEnabledForServer(sid) && len(a.Host.ModelsForEngine(sid, agentproto.EngineFake)) == 0 {
		a.RefreshFakeProviderStatusForServerAsync(sid)
	}
	if sid != gateway.LocalServerID {
		a.Host.ProfileSync().EnsureNodeConfigLoadedAsync(sid, false)
		a.gwMgr.EnsureExtCLIMaps()
		if !a.State.BinExtB.ExtBinariesServerLoaded[sid] {
			a.gwMgr.RefreshExternalCLIBinariesForServerAsync(sid)
		}
	}
}

// ensureModelCatalogForScopeAsync triggers a targeted catalog refresh when the
// user switches to an agent tab or Favorites inside the model picker.
func (a *Controller) EnsureModelCatalogForScopeAsync(serverID, scope string) {
	sid := pathfmt.NormalizeServerID(serverID)
	if !a.gwMgr.HasControlBackendFor(sid) {
		return
	}
	switch scope {
	case "", ComposerScopeFavorites:
		a.EnsureModelCatalogsForServerAsync(sid)
	case ComposerScopeOrchestration:
		return
	case agentproto.EngineCodex:
		if cxSt, ok := a.CodexStatusForServer(sid); !ok || len(cxSt.Models) == 0 || a.codexStatusStaleForServer(sid, 60*time.Second) {
			a.RefreshCodexStatusForServerAsync(sid)
		}
	case agentproto.EngineAntigravity:
		if agySt, ok := a.AntigravityStatusForServer(sid); !ok || !agySt.Account.SignedIn || len(agySt.Models) == 0 || a.antigravityStatusStaleForServer(sid, 60*time.Second) {
			a.RefreshAntigravityStatusForServerAsync(sid)
		}
	case agentproto.EngineClaude:
		if clSt, ok := a.Host.ClaudeStatusForServer(sid); !ok || !clSt.Probed || len(clSt.Models) == 0 {
			a.Host.RefreshClaudeStatusForServerAsync(sid, false)
		}
	case agentproto.EngineFake:
		if a.Host.FakeAgentSandboxEnabledForServer(sid) && len(a.Host.ModelsForEngine(sid, agentproto.EngineFake)) == 0 {
			a.RefreshFakeProviderStatusForServerAsync(sid)
		}
	default:
		if kit.IsSecondaryOptionalCLIDriver(scope) {
			a.gwMgr.EnsureExtCLIMaps()
			if sid != gateway.LocalServerID && !a.State.BinExtB.ExtBinariesServerLoaded[sid] {
				a.gwMgr.RefreshExternalCLIBinariesForServerAsync(sid)
			}
			key := a.gwMgr.ExternalEngineModelsKey(sid, scope)
			if !a.State.BinExtB.ExtModelsLoaded[key] && !a.State.BinExtB.ExtModelsLoading[key] {
				a.gwMgr.RefreshExternalEngineModelsAsync(sid, scope, false)
			}
		}
	}
}

func (a *Controller) HasOpenPaneForServer(serverID string) bool {
	sid := pathfmt.NormalizeServerID(serverID)
	if a == nil || a.Host.WorkspaceLayout() == nil {
		return false
	}
	for _, blk := range a.Host.WorkspaceLayout().Blocks {
		if blk == nil || blk.Kind != kit.BlockKindAgentChat {
			continue
		}
		if a.Host.BlockWorkspaceServerID(blk) == sid {
			return true
		}
		if proj, ok := a.AgentPaneProject(blk); ok && proj.ID != "" {
			if psid, _ := kit.SplitServerEntityID(proj.ID); psid == sid {
				return true
			}
		}
	}
	return false
}

func (a *Controller) ensureModelCatalogsForOpenPanes() {
	if a == nil {
		return
	}
	seen := make(map[string]bool)
	checkSID := func(sid string) {
		norm := pathfmt.NormalizeServerID(sid)
		if norm == gateway.LocalServerID || seen[norm] {
			return
		}
		seen[norm] = true
		a.EnsureModelCatalogsForServerAsync(norm)
	}
	if a.Host.WorkspaceLayout() != nil {
		for _, blk := range a.Host.WorkspaceLayout().Blocks {
			if blk == nil || blk.Kind != kit.BlockKindAgentChat {
				continue
			}
			checkSID(a.Host.BlockWorkspaceServerID(blk))
			if proj, ok := a.AgentPaneProject(blk); ok && proj.ID != "" {
				psid, _ := kit.SplitServerEntityID(proj.ID)
				checkSID(psid)
			}
		}
	}
	if pid := a.State.SidebarSearch.SelectedProjectID; pid != "" && !a.State.SidebarSearch.SelectedProjectAuto {
		psid, _ := kit.SplitServerEntityID(pid)
		checkSID(psid)
	}
}

func (a *Controller) RefreshCodexStatusForServerAsync(serverID string) {
	sid := pathfmt.NormalizeServerID(serverID)
	if !a.gwMgr.HasControlBackendFor(sid) {
		return
	}
	alreadyHasModels := false
	if sid == gateway.LocalServerID {
		if a.State.ProviderStat.DaemonLoading {
			return
		}
		alreadyHasModels = len(a.State.ProviderStat.Daemon.Models) > 0
		a.State.ProviderStat.DaemonLoading = true
	} else {
		a.gw.Mu.Lock()
		cur := a.gw.Nodes[sid]
		if cur == nil || cur.Providers.DaemonLoading {
			a.gw.Mu.Unlock()
			return
		}
		alreadyHasModels = len(cur.Providers.DaemonStatus.Models) > 0
		cur.Providers.DaemonLoading = true
		a.gw.Mu.Unlock()
	}
	gen := a.gwMgr.ServerGenFor(sid)
	cachedTimeout := 3 * time.Second
	liveTimeout := 12 * time.Second
	if sid != gateway.LocalServerID {
		cachedTimeout = 8 * time.Second
		liveTimeout = 25 * time.Second
	}
	a.gwMgr.RunAgentRPC(func() {
		// Stage 1 (SWR fast path): fetch disk/memory cached Codex models immediately
		// without waiting for codex app-server cold startup when client has no models yet.
		if !alreadyHasModels {
			fastCtx, fastCancel := context.WithTimeout(context.Background(), cachedTimeout)
			var cachedSnap agentproto.ProviderStatusSnapshot
			_, cacheErr := a.gwMgr.CallServerNode(fastCtx, sid, "provider.status", map[string]any{
				"driver": agentproto.EngineCodex,
				"cached": true,
			}, &cachedSnap)
			fastCancel()
			cached, _ := agentproto.DecodeProviderStatusDetail[agentproto.DaemonStatus](cachedSnap)
			if cacheErr == nil && len(cached.Models) > 0 {
				snap := cached
				applyCached := func() {
					if a.gwMgr.ServerGenFor(sid) != gen {
						return
					}
					if sid == gateway.LocalServerID {
						if len(a.State.ProviderStat.Daemon.Models) == 0 {
							a.State.ProviderStat.Daemon = snap
							a.State.ProviderStat.DaemonLoaded = true
						}
					} else {
						a.gw.Mu.Lock()
						if cur := a.gw.Nodes[sid]; cur != nil && len(cur.Providers.DaemonStatus.Models) == 0 {
							cur.Providers.DaemonStatus = snap
							cur.Providers.DaemonLoaded = true
						}
						a.gw.Mu.Unlock()
					}
					a.Host.InvalidateAllWindows()
				}
				if a.Host.RuntimeReady() {
					mygo.RunOnMain(applyCached)
				} else {
					applyCached()
				}
			}
		}

		// Stage 2: live provider.status refresh for Codex.
		ctx, cancel := context.WithTimeout(context.Background(), liveTimeout)
		defer cancel()
		var liveSnap agentproto.ProviderStatusSnapshot
		_, err := a.gwMgr.CallServerNode(ctx, sid, "provider.status", map[string]any{
			"driver": agentproto.EngineCodex,
		}, &liveSnap)
		st, _ := agentproto.DecodeProviderStatusDetail[agentproto.DaemonStatus](liveSnap)
		apply := func() {
			if a.gwMgr.ServerGenFor(sid) != gen {
				if sid != gateway.LocalServerID {
					a.gw.Mu.Lock()
					if cur := a.gw.Nodes[sid]; cur != nil {
						cur.Providers.DaemonLoading = false
					}
					a.gw.Mu.Unlock()
				}
				return
			}
			if sid == gateway.LocalServerID {
				a.State.ProviderStat.DaemonLoading = false
				if err != nil {
					a.State.ProviderStat.DaemonErr = err.Error()
				} else {
					a.ApplyCodexStatus(sid, st)
				}
			} else {
				a.gw.Mu.Lock()
				if cur := a.gw.Nodes[sid]; cur != nil {
					cur.Providers.DaemonLoading = false
				}
				a.gw.Mu.Unlock()
				if err == nil {
					a.ApplyCodexStatus(sid, st)
				}
			}
			a.Host.InvalidateAllWindows()
		}
		if a.Host.RuntimeReady() {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	})
}

func (a *Controller) RefreshFakeProviderStatusForServerAsync(serverID string) {
	sid := pathfmt.NormalizeServerID(serverID)
	if !a.gwMgr.HasControlBackendFor(sid) {
		return
	}
	gen := a.gwMgr.ServerGenFor(sid)
	locale := a.Host.CurrentLocale()
	a.gwMgr.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var snap agentproto.ProviderStatusSnapshot
		_, err := a.gwMgr.CallServerNode(ctx, sid, "provider.configure", map[string]any{
			"driver": agentproto.EngineFake,
			"config": map[string]any{"locale": locale},
		}, &snap)
		if err != nil {
			_, err = a.gwMgr.CallServerNode(ctx, sid, "provider.status", map[string]any{
				"driver": agentproto.EngineFake,
			}, &snap)
		}
		if err != nil {
			return
		}
		apply := func() {
			if a.gwMgr.ServerGenFor(sid) != gen {
				return
			}
			if a.ApplyProviderStatusSnapshot(sid, snap) {
				a.Host.InvalidateAllWindows()
			}
		}
		if a.Host.RuntimeReady() {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	})
}
