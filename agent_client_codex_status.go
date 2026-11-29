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
		a.agent.providerStat.catalog.ApplyStatusSnapshot(sid, agentproto.BuildCodexProviderStatusSnapshot(st))
	}
	if sid == localServerID {
		if len(st.Models) == 0 && st.Error != "" && len(a.agent.providerStat.daemon.Models) > 0 {
			st.Models = a.agent.providerStat.daemon.Models
		}
		a.agent.providerStat.daemonErr = ""
		a.agent.providerStat.daemon = st
		a.agent.providerStat.daemonLoaded = true
		a.agent.providerStat.daemonLoading = false
		a.agent.providerStat.daemonUpdatedAt = now
		return
	}
	a.gw.mu.Lock()
	if cur := a.gw.nodes[sid]; cur != nil {
		if len(st.Models) == 0 && st.Error != "" && len(cur.providers.daemonStatus.Models) > 0 {
			st.Models = cur.providers.daemonStatus.Models
		}
		cur.providers.daemonStatus = st
		cur.providers.daemonLoaded = true
		cur.providers.daemonLoading = false
		cur.providers.daemonUpdatedAt = now
	}
	a.gw.mu.Unlock()
}

func (a *app) codexStatusForServer(serverID string) (agentproto.DaemonStatus, bool) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return a.agent.providerStat.daemon, a.agent.providerStat.daemonLoaded || len(a.agent.providerStat.daemon.Models) > 0
	}
	a.gw.mu.RLock()
	defer a.gw.mu.RUnlock()
	if cur := a.gw.nodes[sid]; cur != nil {
		return cur.providers.daemonStatus, cur.providers.daemonLoaded || len(cur.providers.daemonStatus.Models) > 0
	}
	return agentproto.DaemonStatus{}, false
}

func (a *app) codexLoadingForServer(serverID string) bool {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return a.agent.providerStat.daemonLoading
	}
	a.gw.mu.RLock()
	defer a.gw.mu.RUnlock()
	if cur := a.gw.nodes[sid]; cur != nil {
		return cur.providers.daemonLoading
	}
	return false
}

func (a *app) codexStatusStaleForServer(serverID string, maxAge time.Duration) bool {
	sid := normalizeServerID(serverID)
	var updatedAt time.Time
	if sid == localServerID {
		updatedAt = a.agent.providerStat.daemonUpdatedAt
	} else {
		a.gw.mu.RLock()
		if cur := a.gw.nodes[sid]; cur != nil {
			updatedAt = cur.providers.daemonUpdatedAt
		}
		a.gw.mu.RUnlock()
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
	if !a.hasControlBackendFor(sid) {
		return
	}
	if cxSt, ok := a.codexStatusForServer(sid); !ok || len(cxSt.Models) == 0 || a.codexStatusStaleForServer(sid, 60*time.Second) {
		a.refreshCodexStatusForServerAsync(sid)
	}
	if agySt, ok := a.antigravityStatusForServer(sid); !ok || !agySt.Account.SignedIn || len(agySt.Models) == 0 || a.antigravityStatusStaleForServer(sid, 60*time.Second) {
		a.refreshAntigravityStatusForServerAsync(sid)
	}
	if clSt, ok := a.claudeStatusForServer(sid); !ok || !clSt.Probed || len(clSt.Models) == 0 {
		a.refreshClaudeStatusForServerAsync(sid, false)
	}
	if a.fakeAgentSandboxEnabledForServer(sid) && len(a.modelsForEngine(sid, agentproto.EngineFake)) == 0 {
		a.refreshFakeProviderStatusForServerAsync(sid)
	}
	if sid != localServerID {
		a.profileSync().EnsureNodeConfigLoadedAsync(sid, false)
		a.ensureExtCLIMaps()
		if !a.agent.binExtB.extBinariesServerLoaded[sid] {
			a.refreshExternalCLIBinariesForServerAsync(sid)
		}
	}
}

// ensureModelCatalogForScopeAsync triggers a targeted catalog refresh when the
// user switches to an agent tab or Favorites inside the model picker.
func (a *app) ensureModelCatalogForScopeAsync(serverID, scope string) {
	sid := normalizeServerID(serverID)
	if !a.hasControlBackendFor(sid) {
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
		if clSt, ok := a.claudeStatusForServer(sid); !ok || !clSt.Probed || len(clSt.Models) == 0 {
			a.refreshClaudeStatusForServerAsync(sid, false)
		}
	case agentproto.EngineFake:
		if a.fakeAgentSandboxEnabledForServer(sid) && len(a.modelsForEngine(sid, agentproto.EngineFake)) == 0 {
			a.refreshFakeProviderStatusForServerAsync(sid)
		}
	default:
		if kit.IsSecondaryOptionalCLIDriver(scope) {
			a.ensureExtCLIMaps()
			if sid != localServerID && !a.agent.binExtB.extBinariesServerLoaded[sid] {
				a.refreshExternalCLIBinariesForServerAsync(sid)
			}
			key := a.externalEngineModelsKey(sid, scope)
			if !a.agent.binExtB.extModelsLoaded[key] && !a.agent.binExtB.extModelsLoading[key] {
				a.refreshExternalEngineModelsAsync(sid, scope, false)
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
	if !a.hasControlBackendFor(sid) {
		return
	}
	alreadyHasModels := false
	if sid == localServerID {
		if a.agent.providerStat.daemonLoading {
			return
		}
		alreadyHasModels = len(a.agent.providerStat.daemon.Models) > 0
		a.agent.providerStat.daemonLoading = true
	} else {
		a.gw.mu.Lock()
		cur := a.gw.nodes[sid]
		if cur == nil || cur.providers.daemonLoading {
			a.gw.mu.Unlock()
			return
		}
		alreadyHasModels = len(cur.providers.daemonStatus.Models) > 0
		cur.providers.daemonLoading = true
		a.gw.mu.Unlock()
	}
	gen := a.serverGenFor(sid)
	cachedTimeout := 3 * time.Second
	liveTimeout := 12 * time.Second
	if sid != localServerID {
		cachedTimeout = 8 * time.Second
		liveTimeout = 25 * time.Second
	}
	a.runAgentRPC(func() {
		// Stage 1 (SWR fast path): fetch disk/memory cached Codex models immediately
		// without waiting for codex app-server cold startup when client has no models yet.
		if !alreadyHasModels {
			fastCtx, fastCancel := context.WithTimeout(context.Background(), cachedTimeout)
			var cachedSnap agentproto.ProviderStatusSnapshot
			_, cacheErr := a.callServerNode(fastCtx, sid, "provider.status", map[string]any{
				"driver": agentproto.EngineCodex,
				"cached": true,
			}, &cachedSnap)
			fastCancel()
			cached, _ := agentproto.DecodeProviderStatusDetail[agentproto.DaemonStatus](cachedSnap)
			if cacheErr == nil && len(cached.Models) > 0 {
				snap := cached
				applyCached := func() {
					if a.serverGenFor(sid) != gen {
						return
					}
					if sid == localServerID {
						if len(a.agent.providerStat.daemon.Models) == 0 {
							a.agent.providerStat.daemon = snap
							a.agent.providerStat.daemonLoaded = true
						}
					} else {
						a.gw.mu.Lock()
						if cur := a.gw.nodes[sid]; cur != nil && len(cur.providers.daemonStatus.Models) == 0 {
							cur.providers.daemonStatus = snap
							cur.providers.daemonLoaded = true
						}
						a.gw.mu.Unlock()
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
		_, err := a.callServerNode(ctx, sid, "provider.status", map[string]any{
			"driver": agentproto.EngineCodex,
		}, &liveSnap)
		st, _ := agentproto.DecodeProviderStatusDetail[agentproto.DaemonStatus](liveSnap)
		apply := func() {
			if a.serverGenFor(sid) != gen {
				if sid != localServerID {
					a.gw.mu.Lock()
					if cur := a.gw.nodes[sid]; cur != nil {
						cur.providers.daemonLoading = false
					}
					a.gw.mu.Unlock()
				}
				return
			}
			if sid == localServerID {
				a.agent.providerStat.daemonLoading = false
				if err != nil {
					a.agent.providerStat.daemonErr = err.Error()
				} else {
					a.applyCodexStatus(sid, st)
				}
			} else {
				a.gw.mu.Lock()
				if cur := a.gw.nodes[sid]; cur != nil {
					cur.providers.daemonLoading = false
				}
				a.gw.mu.Unlock()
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
	if !a.hasControlBackendFor(sid) {
		return
	}
	gen := a.serverGenFor(sid)
	locale := a.currentLocale()
	a.runAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var snap agentproto.ProviderStatusSnapshot
		_, err := a.callServerNode(ctx, sid, "provider.configure", map[string]any{
			"driver": agentproto.EngineFake,
			"config": map[string]any{"locale": locale},
		}, &snap)
		if err != nil {
			_, err = a.callServerNode(ctx, sid, "provider.status", map[string]any{
				"driver": agentproto.EngineFake,
			}, &snap)
		}
		if err != nil {
			return
		}
		apply := func() {
			if a.serverGenFor(sid) != gen {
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
