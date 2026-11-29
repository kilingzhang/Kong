package main

import (
	"context"
	"github.com/egoist/mygo"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"time"
)

func (a *app) applyCodexStatus(serverID string, st agentproto.DaemonStatus) {
	sid := normalizeServerID(serverID)
	now := time.Now()
	if a != nil {
		a.agent.providerStat.Catalog.ApplyStatusSnapshot(sid, agentproto.BuildCodexProviderStatusSnapshot(st))
	}
	if sid == localServerID {
		if len(st.Models) == 0 && st.Error != "" && len(a.agent.providerStat.Daemon.Models) > 0 {
			st.Models = a.agent.providerStat.Daemon.Models
		}
		a.agent.providerStat.DaemonErr = ""
		a.agent.providerStat.Daemon = st
		a.agent.providerStat.DaemonLoaded = true
		a.agent.providerStat.DaemonLoading = false
		a.agent.providerStat.DaemonUpdatedAt = now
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

func (a *app) codexStatusForServer(serverID string) (agentproto.DaemonStatus, bool) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return a.agent.providerStat.Daemon, a.agent.providerStat.DaemonLoaded || len(a.agent.providerStat.Daemon.Models) > 0
	}
	a.gw.Mu.RLock()
	defer a.gw.Mu.RUnlock()
	if cur := a.gw.Nodes[sid]; cur != nil {
		return cur.Providers.DaemonStatus, cur.Providers.DaemonLoaded || len(cur.Providers.DaemonStatus.Models) > 0
	}
	return agentproto.DaemonStatus{}, false
}

func (a *app) codexLoadingForServer(serverID string) bool {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return a.agent.providerStat.DaemonLoading
	}
	a.gw.Mu.RLock()
	defer a.gw.Mu.RUnlock()
	if cur := a.gw.Nodes[sid]; cur != nil {
		return cur.Providers.DaemonLoading
	}
	return false
}

func (a *app) codexStatusStaleForServer(serverID string, maxAge time.Duration) bool {
	sid := normalizeServerID(serverID)
	var updatedAt time.Time
	if sid == localServerID {
		updatedAt = a.agent.providerStat.DaemonUpdatedAt
	} else {
		a.gw.Mu.RLock()
		if cur := a.gw.Nodes[sid]; cur != nil {
			updatedAt = cur.Providers.DaemonUpdatedAt
		}
		a.gw.Mu.RUnlock()
	}
	return updatedAt.IsZero() || time.Since(updatedAt) >= maxAge
}

func (a *app) refreshCodexStatusAsync() {
	a.refreshCodexStatusForServerAsync(localServerID)
}

// ensureModelCatalogsForServerAsync refreshes missing or stale engine model
// catalogs for serverID on demand (when selecting a remote project/session,
// opening the model picker, or reconnecting an active pane's peer).
func (a *app) ensureModelCatalogsForServerAsync(serverID string) {
	sid := normalizeServerID(serverID)
	if !a.gwMgr().HasControlBackendFor(sid) {
		return
	}
	if cxSt, ok := a.codexStatusForServer(sid); !ok || len(cxSt.Models) == 0 || a.codexStatusStaleForServer(sid, 60*time.Second) {
		a.refreshCodexStatusForServerAsync(sid)
	}
	if agySt, ok := a.antigravityStatusForServer(sid); !ok || !agySt.Account.SignedIn || len(agySt.Models) == 0 || a.antigravityStatusStaleForServer(sid, 60*time.Second) {
		a.refreshAntigravityStatusForServerAsync(sid)
	}
	if clSt, ok := a.settingsCtrl().ClaudeStatusForServer(sid); !ok || !clSt.Probed || len(clSt.Models) == 0 {
		a.settingsCtrl().RefreshClaudeStatusForServerAsync(sid, false)
	}
	if a.settingsCtrl().FakeAgentSandboxEnabledForServer(sid) && len(a.settingsCtrl().ModelsForEngine(sid, agentproto.EngineFake)) == 0 {
		a.refreshFakeProviderStatusForServerAsync(sid)
	}
	if sid != localServerID {
		a.profileSync().EnsureNodeConfigLoadedAsync(sid, false)
		a.gwMgr().EnsureExtCLIMaps()
		if !a.agent.binExtB.ExtBinariesServerLoaded[sid] {
			a.gwMgr().RefreshExternalCLIBinariesForServerAsync(sid)
		}
	}
}

// ensureModelCatalogForScopeAsync triggers a targeted catalog refresh when the
// user switches to an agent tab or Favorites inside the model picker.
func (a *app) ensureModelCatalogForScopeAsync(serverID, scope string) {
	sid := normalizeServerID(serverID)
	if !a.gwMgr().HasControlBackendFor(sid) {
		return
	}
	switch scope {
	case "", composerScopeFavorites:
		a.ensureModelCatalogsForServerAsync(sid)
	case composerScopeOrchestration:
		return
	case agentproto.EngineCodex:
		if cxSt, ok := a.codexStatusForServer(sid); !ok || len(cxSt.Models) == 0 || a.codexStatusStaleForServer(sid, 60*time.Second) {
			a.refreshCodexStatusForServerAsync(sid)
		}
	case agentproto.EngineAntigravity:
		if agySt, ok := a.antigravityStatusForServer(sid); !ok || !agySt.Account.SignedIn || len(agySt.Models) == 0 || a.antigravityStatusStaleForServer(sid, 60*time.Second) {
			a.refreshAntigravityStatusForServerAsync(sid)
		}
	case agentproto.EngineClaude:
		if clSt, ok := a.settingsCtrl().ClaudeStatusForServer(sid); !ok || !clSt.Probed || len(clSt.Models) == 0 {
			a.settingsCtrl().RefreshClaudeStatusForServerAsync(sid, false)
		}
	case agentproto.EngineFake:
		if a.settingsCtrl().FakeAgentSandboxEnabledForServer(sid) && len(a.settingsCtrl().ModelsForEngine(sid, agentproto.EngineFake)) == 0 {
			a.refreshFakeProviderStatusForServerAsync(sid)
		}
	default:
		if kit.IsSecondaryOptionalCLIDriver(scope) {
			a.gwMgr().EnsureExtCLIMaps()
			if sid != localServerID && !a.agent.binExtB.ExtBinariesServerLoaded[sid] {
				a.gwMgr().RefreshExternalCLIBinariesForServerAsync(sid)
			}
			key := a.gwMgr().ExternalEngineModelsKey(sid, scope)
			if !a.agent.binExtB.ExtModelsLoaded[key] && !a.agent.binExtB.ExtModelsLoading[key] {
				a.gwMgr().RefreshExternalEngineModelsAsync(sid, scope, false)
			}
		}
	}
}

func (a *app) hasOpenPaneForServer(serverID string) bool {
	sid := normalizeServerID(serverID)
	if a == nil || a.layout == nil {
		return false
	}
	for _, blk := range a.layout.Blocks {
		if blk == nil || blk.Kind != blockKindAgentChat {
			continue
		}
		if a.blockWorkspaceServerID(blk) == sid {
			return true
		}
		if proj, ok := a.agentPaneProject(blk); ok && proj.ID != "" {
			if psid, _ := splitServerEntityID(proj.ID); psid == sid {
				return true
			}
		}
	}
	return false
}

func (a *app) ensureModelCatalogsForOpenPanes() {
	if a == nil {
		return
	}
	seen := make(map[string]bool)
	checkSID := func(sid string) {
		norm := normalizeServerID(sid)
		if norm == localServerID || seen[norm] {
			return
		}
		seen[norm] = true
		a.ensureModelCatalogsForServerAsync(norm)
	}
	if a.layout != nil {
		for _, blk := range a.layout.Blocks {
			if blk == nil || blk.Kind != blockKindAgentChat {
				continue
			}
			checkSID(a.blockWorkspaceServerID(blk))
			if proj, ok := a.agentPaneProject(blk); ok && proj.ID != "" {
				psid, _ := splitServerEntityID(proj.ID)
				checkSID(psid)
			}
		}
	}
	if pid := a.agent.sidebarSearch.SelectedProjectID; pid != "" && !a.agent.sidebarSearch.SelectedProjectAuto {
		psid, _ := splitServerEntityID(pid)
		checkSID(psid)
	}
}

func (a *app) refreshCodexStatusForServerAsync(serverID string) {
	sid := normalizeServerID(serverID)
	if !a.gwMgr().HasControlBackendFor(sid) {
		return
	}
	alreadyHasModels := false
	if sid == localServerID {
		if a.agent.providerStat.DaemonLoading {
			return
		}
		alreadyHasModels = len(a.agent.providerStat.Daemon.Models) > 0
		a.agent.providerStat.DaemonLoading = true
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
	gen := a.gwMgr().ServerGenFor(sid)
	cachedTimeout := 3 * time.Second
	liveTimeout := 12 * time.Second
	if sid != localServerID {
		cachedTimeout = 8 * time.Second
		liveTimeout = 25 * time.Second
	}
	a.gwMgr().RunAgentRPC(func() {
		// Stage 1 (SWR fast path): fetch disk/memory cached Codex models immediately
		// without waiting for codex app-server cold startup when client has no models yet.
		if !alreadyHasModels {
			fastCtx, fastCancel := context.WithTimeout(context.Background(), cachedTimeout)
			var cachedSnap agentproto.ProviderStatusSnapshot
			_, cacheErr := a.gwMgr().CallServerNode(fastCtx, sid, "provider.status", map[string]any{
				"driver": agentproto.EngineCodex,
				"cached": true,
			}, &cachedSnap)
			fastCancel()
			cached, _ := agentproto.DecodeProviderStatusDetail[agentproto.DaemonStatus](cachedSnap)
			if cacheErr == nil && len(cached.Models) > 0 {
				snap := cached
				applyCached := func() {
					if a.gwMgr().ServerGenFor(sid) != gen {
						return
					}
					if sid == localServerID {
						if len(a.agent.providerStat.Daemon.Models) == 0 {
							a.agent.providerStat.Daemon = snap
							a.agent.providerStat.DaemonLoaded = true
						}
					} else {
						a.gw.Mu.Lock()
						if cur := a.gw.Nodes[sid]; cur != nil && len(cur.Providers.DaemonStatus.Models) == 0 {
							cur.Providers.DaemonStatus = snap
							cur.Providers.DaemonLoaded = true
						}
						a.gw.Mu.Unlock()
					}
					a.invalidateAllWindows()
				}
				if a.winLifecycle.runtimeReady {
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
		_, err := a.gwMgr().CallServerNode(ctx, sid, "provider.status", map[string]any{
			"driver": agentproto.EngineCodex,
		}, &liveSnap)
		st, _ := agentproto.DecodeProviderStatusDetail[agentproto.DaemonStatus](liveSnap)
		apply := func() {
			if a.gwMgr().ServerGenFor(sid) != gen {
				if sid != localServerID {
					a.gw.Mu.Lock()
					if cur := a.gw.Nodes[sid]; cur != nil {
						cur.Providers.DaemonLoading = false
					}
					a.gw.Mu.Unlock()
				}
				return
			}
			if sid == localServerID {
				a.agent.providerStat.DaemonLoading = false
				if err != nil {
					a.agent.providerStat.DaemonErr = err.Error()
				} else {
					a.applyCodexStatus(sid, st)
				}
			} else {
				a.gw.Mu.Lock()
				if cur := a.gw.Nodes[sid]; cur != nil {
					cur.Providers.DaemonLoading = false
				}
				a.gw.Mu.Unlock()
				if err == nil {
					a.applyCodexStatus(sid, st)
				}
			}
			a.invalidateAllWindows()
		}
		if a.winLifecycle.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	})
}

func (a *app) refreshFakeProviderStatusForServerAsync(serverID string) {
	sid := normalizeServerID(serverID)
	if !a.gwMgr().HasControlBackendFor(sid) {
		return
	}
	gen := a.gwMgr().ServerGenFor(sid)
	locale := a.currentLocale()
	a.gwMgr().RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var snap agentproto.ProviderStatusSnapshot
		_, err := a.gwMgr().CallServerNode(ctx, sid, "provider.configure", map[string]any{
			"driver": agentproto.EngineFake,
			"config": map[string]any{"locale": locale},
		}, &snap)
		if err != nil {
			_, err = a.gwMgr().CallServerNode(ctx, sid, "provider.status", map[string]any{
				"driver": agentproto.EngineFake,
			}, &snap)
		}
		if err != nil {
			return
		}
		apply := func() {
			if a.gwMgr().ServerGenFor(sid) != gen {
				return
			}
			if a.applyProviderStatusSnapshot(sid, snap) {
				a.invalidateAllWindows()
			}
		}
		if a.winLifecycle.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	})
}
