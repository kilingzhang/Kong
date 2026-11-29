package main

import (
	"context"
	"encoding/json"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/client/prefs"
	"strings"
	"sync"
	"time"

	"kong/internal/client/gateway"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

type serverRuntime struct {
	statusSeq    uint64
	scroll       ui.ScrollState
	pollSeq      uint64
	ops          srvOpState
	prefsSync    srvSettingsSyncState
	state        kongproto.StateSnapshot
	plugins      []kongproto.PluginInfo
	cfg          daemonctl.Config
	client       *kongrpc.Client
	connecting   bool
	connected    bool
	connLife     srvConnLifecycleState
	status       kongproto.ServerStatus
	clientID     string
	lastErr      string
	lastErrScope string
	gen          uint64
	connectMu    sync.Mutex
	connectCh    chan struct{}
	waitClient   *kongrpc.Client
}

// serverConnectionLost reports an established server connection that dropped
// and is being re-established. Initial startup connects are not reported,
// because the chat has no live content to lose yet.
func (a *app) serverConnectionLost() bool {
	return a.server.connLife.lost && !a.server.connected && !a.server.ops.stopping && !a.server.connLife.stopRequested && !a.allowQuit
}

func (a *app) invalidateAllWindows() {
	if a.shell().Dispatch.DeferInvalidate() {
		return
	}
	if a.win != nil && !a.win.IsDestroyed() {
		a.win.Invalidate()
	}
	if a.winLifecycle.settingsWin != nil && !a.winLifecycle.settingsWin.IsDestroyed() {
		a.winLifecycle.settingsWin.Invalidate()
	}
	if a.winLifecycle.desktopWin != nil && !a.winLifecycle.desktopWin.IsDestroyed() {
		a.winLifecycle.desktopWin.Invalidate()
	}
}

// Server errors render inside the card that owns the control that failed, so
// the reason stays next to the action instead of after the whole page.
const (
	serverErrScopeServer    = kit.ServerErrScopeServer
	serverErrScopeTailscale = kit.ServerErrScopeTailscale
	serverErrScopeClient    = kit.ServerErrScopeClient
)

func (a *app) beginLocalConnectWait() {
	a.server.connectMu.Lock()
	a.server.waitClient = nil
	if a.server.connectCh != nil {
		close(a.server.connectCh)
	}
	a.server.connectCh = make(chan struct{})
	a.server.connectMu.Unlock()
}

func (a *app) finishLocalConnectWait(client *kongrpc.Client) {
	a.server.connectMu.Lock()
	a.server.waitClient = client
	if a.server.connectCh != nil {
		close(a.server.connectCh)
		a.server.connectCh = nil
	}
	a.server.connectMu.Unlock()
}

func (a *app) awaitLocalConnectClient(ctx context.Context) (*kongrpc.Client, error) {
	a.server.connectMu.Lock()
	if a.server.connectCh == nil {
		a.server.connectMu.Unlock()
		return nil, nil
	}
	for a.server.connectCh != nil {
		ch := a.server.connectCh
		a.server.connectMu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		a.server.connectMu.Lock()
	}
	client := a.server.waitClient
	a.server.connectMu.Unlock()
	return client, nil
}

// ensureServerReadyForAction triggers a local server connection when the user
// explicitly invokes a local Codex mutation while Kong Server is stopped.
func (a *app) ensureServerReadyForAction(serverID string) {
	if normalizeServerID(serverID) != localServerID {
		return
	}
	if !a.winLifecycle.runtimeReady || a.allowQuit || a.isInlineTestGateway() {
		return
	}
	if !a.server.connected && !a.server.connecting && !a.server.ops.stopping {
		a.connectServerAsync()
	}
}

// scheduleExternalServerRestartProbes passively checks whether an external
// caller restarted the local daemon after broadcasting server_stopping, without
// auto-spawning a new server when the user intentionally ran `kong server stop`.
func (a *app) scheduleExternalServerRestartProbes(gen uint64) {
	for _, delay := range []time.Duration{1500 * time.Millisecond, 4 * time.Second} {
		d := delay
		time.AfterFunc(d, func() {
			mygo.RunOnMain(func() {
				if a.server.gen != gen || a.allowQuit || a.server.connected || a.server.connecting || a.server.ops.stopping {
					return
				}
				cfg := a.server.cfg
				go func() {
					pCtx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
					st, err := daemonctl.Status(pCtx, cfg)
					cancel()
					if err != nil || !st.Running {
						return
					}
					mygo.RunOnMain(func() {
						if a.server.gen != gen || a.allowQuit || a.server.connected || a.server.connecting || a.server.ops.stopping {
							return
						}
						a.connectServerAsync()
					})
				}()
			})
		})
	}
}

func (a *app) connectServerAsync() {
	if !kit.PlatformDesktop {
		a.triggerMobileAutoConnectIfNeeded()
		return
	}
	a.shell().RecordDiag("server", "connect_requested", map[string]any{
		"was_connected":  a.server.connected,
		"lost":           a.server.connLife.lost,
		"stop_requested": a.server.connLife.stopRequested,
	})
	a.server.gen++
	gen := a.server.gen
	a.server.lastErrScope = serverErrScopeServer
	a.server.connecting = true
	a.beginLocalConnectWait()
	a.server.ops.refreshing = false
	a.server.ops.busy = false
	a.server.connLife.networkObserved = false
	if a.server.prefsSync.settingsInFlight != nil {
		a.server.prefsSync.settingsQueued = true
	}
	if a.server.prefsSync.clientInFlight != nil {
		a.server.prefsSync.clientQueued = true
	}
	a.server.prefsSync.settingsInFlight = nil
	a.server.prefsSync.clientInFlight = nil
	a.server.connLife.stopRequested = false
	a.server.lastErr = ""
	if old := a.server.client; old != nil {
		a.server.client = nil
		a.setActiveGateway(nil, "", "", "", 0)
		go old.Close(context.Background())
	} else {
		a.setActiveGateway(nil, "", "", "", 0)
	}
	cfg := a.server.cfg
	label, remoteControl := a.prefs.Server.ClientLabel, a.prefs.Server.RemoteControl
	a.applyDesktopServerPolicy(&cfg)
	a.invalidateAllWindows()
	a.shell().SyncTrayMenu()

	a.gw.mu.RLock()
	knownRev := a.gw.localAgentIndex.Revision
	a.gw.mu.RUnlock()
	knownInst := strings.TrimSpace(a.server.status.InstanceID)
	knownPeers := a.currentKnownPeerRevisions()

	go func() {
		// Allow enough budget for helper bundle staging, trial verification,
		// permanent launchd startup (up to 20s), and initial bootstrap on a
		// busy machine without aborting mid-activation into a rollback loop.
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		client, boot, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
			Config:          cfg,
			ClientLabel:     label,
			RemoteControl:   remoteControl,
			AgentIndexDelta: true,
			Bootstrap: kongrpc.ClientBootstrapOptions{
				OmitArchived:       true,
				OmitMutationIndex:  true,
				KnownIndexRevision: knownRev,
				KnownInstanceID:    knownInst,
				KnownPeerRevisions: knownPeers,
			},
			AutoStart:  true,
			ClientKind: "app",
			Actions:    []string{"open_settings", "open_main_window", "toggle_sidebar"},
			OnFailure: func(f kongrpc.ClientFailure) {
				a.shell().RecordControlFailure(localServerID, f)
			},
			OnPerform: func(ctx context.Context, action string, args json.RawMessage) (any, error) {
				return a.handleClientPerformRequest(ctx, action, args)
			},
			OnEvent: func(ev kongrpc.SequencedEvent) {
				a.handleGatewaySequencedEvent(gen, ev)
			},
			OnDisconnect: func(dErr error) {
				a.postHubUIUpdate(func() {
					if a.server.gen != gen {
						return
					}
					wasConnected := a.server.connected
					a.server.connected = false
					if wasConnected && !a.server.connLife.stopRequested && !a.allowQuit {
						a.server.connLife.lost = true
					}
					a.onAgentServerDisconnected()
					a.term.OnServerDisconnected()
					if dErr != nil && !a.server.connLife.stopRequested {
						a.server.lastErr = dErr.Error()
					}
					a.shell().RecordDiag("server", "disconnected", map[string]any{"server_id": localServerID})
					a.invalidateAllWindows()
					a.shell().SyncTrayMenu()
					if !a.server.connLife.stopRequested && !a.allowQuit {
						a.superviseLocalServer()
						go a.reconnectLoop(gen)
					}
				})
			},
		})

		a.postHubUIUpdate(func() {
			if a.server.gen != gen {
				if client != nil {
					go client.Close(context.Background())
				}
				return
			}
			a.server.connecting = false
			if err != nil {
				a.server.connected = false
				a.server.lastErr = err.Error()
				a.finishLocalConnectWait(nil)
				a.shell().RecordDiag("server", "connect_failed", map[string]any{"server_id": localServerID})
				time.AfterFunc(3*time.Second, func() {
					mygo.RunOnMain(func() {
						if a.server.gen == gen && !a.server.connLife.stopRequested && !a.allowQuit {
							a.connectServerAsync()
						}
					})
				})
				a.superviseLocalServer()
				a.invalidateAllWindows()
				a.shell().SyncTrayMenu()
				return
			}
			_, adopted, resumed, _ := client.Info()
			sameEpoch := sameKongdProcessEpoch(a.server.status, boot.ServerStatus)
			a.server.client = client
			a.setActiveGateway(gateway.WrapKongdClient(client), localServerID, a.localDeviceName(), "local", 0)
			a.server.connected = true
			a.server.connLife.lost = false
			a.stopLocalServerSupervisor()
			a.server.connLife.adopted = adopted
			a.server.connLife.resumed = resumed
			a.server.clientID = boot.ClientID
			a.applyBootstrapSnapshot(boot)
			a.acceptServerStatus(boot.ServerStatus)
			a.server.lastErr = ""
			a.finishLocalConnectWait(client)
			a.shell().RecordDiag("server", "connected", map[string]any{
				"server_id":    localServerID,
				"client_id":    boot.ClientID,
				"instance_id":  boot.ServerStatus.InstanceID,
				"version":      boot.ServerStatus.Version,
				"api_revision": boot.ServerStatus.APIRevision,
				"adopted":      adopted,
				"resumed":      resumed,
			})
			a.server.plugins = boot.Plugins
			a.subsystems.extUI.ApplySnapshot(boot.Extensions, boot.ExtCatalog)
			a.applyServerState(boot.State)
			a.onAgentServerConnected(a.resolveBootstrapAgentIndex(boot), sameEpoch)
			a.term.OnServerConnected(boot.Terminals)
			if len(boot.Hosts) > 0 {
				a.applyHostsListOutput(kongproto.HostsListOutput{Hosts: boot.Hosts})
			} else if len(boot.MeshNodes) == 0 {
				a.syncRemoteHostsFromLocalServer()
			}
			a.creation.RefreshStatus()
			if resolved, resolveErr := daemonctl.ResolveConfig(daemonctl.Config{StateDir: a.server.cfg.StateDir}); resolveErr == nil {
				go func(stateDir string) {
					if metaErr := prefs.DefaultConfigMetaRegistry.WriteSnapshot(stateDir); metaErr != nil {
						a.shell().RecordDiag("config", "metadata_snapshot_failed", map[string]any{"error": metaErr.Error()})
					}
				}(resolved.StateDir)
			}
			a.pollServerStatus(gen)
			a.flushServerEdits()
			a.invalidateAllWindows()
			a.shell().SyncTrayMenu()
		})
	}()
}

func (a *app) handleGatewaySequencedEvent(gen uint64, ev kongrpc.SequencedEvent) {
	a.postHubUIUpdate(func() {
		if a.server.gen != gen {
			return
		}
		// Route peer-forwarded mesh events (`ev.NodeID != ""`) to the matching
		// peer node state over this single ingress connection.
		evSID := a.eventServerID(ev.NodeID)
		if evSID != localServerID {
			a.handleMeshNodeEvent(evSID, ev)
			return
		}
		if ev.Type == "remote_command" {
			var cmd kongproto.ClientCommand
			if json.Unmarshal(ev.Data, &cmd) == nil {
				a.handleServerCommand(cmd)
			}
			return
		}
		if ev.Type == "server_stopping" {
			a.handleGatewayStoppingEvent(gen, ev.Data)
			return
		}
		if ev.Type == "server_presence_changed" {
			a.handleGatewayPresenceEvent(ev.Data)
			return
		}
		if ev.Type == "server_settings_changed" || ev.Type == "network_changed" || ev.Type == "client_changed" {
			a.refreshServerStatus()
			if ev.Type == "network_changed" {
				a.notifyNetworkPathChanged()
			}
		}
		needRedraw := true
		switch ev.Type {
		case "agent_index_changed", "agent_index_delta", "agent_session_event", "agent_session_events_batch", "agent_title_event", "provider_binary_changed", "provider_status_changed", "kong_cli_changed", "agent_experimental_changed", "agent_archive_policy_changed", "agent_scheduled_tasks_changed", "agent/swarmBoardDelta", "worktree_setup_changed", "worktree_settings_changed":
			needRedraw = a.handleAgentServerEvent(ev.Type, ev.Data)
		case "terminal_index_changed", "terminal_event":
			a.term.HandleServerEvent(ev.Type, ev.Data)
		case "creation_changed":
			a.creation.HandleEvent(ev.Data)
		case "extensions_changed":
			a.subsystems.extUI.HandleExtensionsChangedEvent(ev.Data)
		case "device_state_changed":
			a.subsystems.simDevices.HandleStateChangedEvent(localServerID, ev.Data)
		case "mesh_profile_changed":
			var mp kongproto.MeshProfile
			if json.Unmarshal(ev.Data, &mp) == nil {
				a.applyServerMeshProfileLive(mp)
			}
		case "node_config_changed":
			var nc kongproto.NodeConfig
			if json.Unmarshal(ev.Data, &nc) == nil {
				a.storeNodeConfig(ev.NodeID, nc)
				if a.eventServerID(ev.NodeID) == localServerID {
					a.prefs.Interface.FavoriteModels = append([]string(nil), nc.Integrations.FavoriteModels...)
					if a.isDesktopPlatform() {
						a.shell().ApplyLocalNodeOnboarding(nc)
					}
				}
			}
		case "mesh_nodes_changed":
			var list kongrpc.MeshNodesListOutput
			if json.Unmarshal(ev.Data, &list) == nil {
				a.applyMeshNodesSnapshot(list.Nodes)
			}
		case "draft_changed":
			a.handleServerDraftChangedEvent(ev.NodeID, ev.Data)
		case "session_overlay_updated":
			a.handleServerOverlayUpdatedEvent(ev.NodeID, ev.Data)
		case "hosts_changed":
			var out kongproto.HostsListOutput
			if len(ev.Data) > 0 && json.Unmarshal(ev.Data, &out) == nil && (out.Hash != "" || len(out.Hosts) > 0) {
				a.applyHostsListOutput(out)
			} else {
				a.syncRemoteHostsFromLocalServer()
			}
		case "pairing_changed", "paired_client_changed":
			a.refreshIngressPairedClientsAsync()
			var pEv struct {
				PairedClient kongproto.PairedClientSummary `json:"paired_client"`
			}
			if json.Unmarshal(ev.Data, &pEv) == nil && pEv.PairedClient.ID != "" &&
				strings.TrimSpace(pEv.PairedClient.ICloudPeerID) == "" &&
				!pEv.PairedClient.IsSharedICloud() {
				lbl := strings.TrimSpace(pEv.PairedClient.Label)
				if lbl == "" {
					lbl = pEv.PairedClient.ID
				}
				a.subsystems.devices.NotePairedClientConnected(localServerID, lbl)
			}
			a.refreshServerStatus()
			a.syncRemoteHostsFromLocalServer()
		case "usage_settings_changed":
			var st kongproto.UsageSettings
			if json.Unmarshal(ev.Data, &st) == nil {
				a.usage.ApplySettingsEvent(localServerID, st)
			}
		case "account_rate_limits_updated":
			var lim kongproto.ProviderAccountLimits
			if json.Unmarshal(ev.Data, &lim) == nil {
				a.usage.ApplyRateLimitsEvent(localServerID, lim)
			}
		case "client_joined", "client_left":
			a.refreshServerStatus()
		}
		if needRedraw {
			a.invalidateAllWindows()
		}
		if ev.Type != "agent_session_event" && ev.Type != "agent_session_events_batch" && ev.Type != "terminal_event" {
			a.shell().SyncTrayMenu()
		}
	})
}

func (a *app) handleGatewayStoppingEvent(gen uint64, data json.RawMessage) {
	var stopEv kongproto.ServerStoppingEvent
	_ = json.Unmarshal(data, &stopEv)
	if !a.isDesktopPlatform() {
		state := stopEv.State
		if state == "" {
			if strings.EqualFold(strings.TrimSpace(stopEv.Reason), kongproto.StopReasonRestarting) {
				state = kongproto.NodePresenceRestarting
			} else {
				state = kongproto.NodePresenceStopped
			}
		}
		changedMs := stopEv.ChangedAtMs
		if changedMs == 0 {
			changedMs = time.Now().UnixMilli()
		}
		a.gw.mu.Lock()
		a.gw.ingressPresence = hostPresenceView{
			state:      state,
			reason:     strings.TrimSpace(stopEv.Reason),
			lastSeenMs: changedMs,
			dormant:    kongproto.IsDormantPresenceState(state),
		}
		a.gw.switchErr = ""
		a.gw.mu.Unlock()
		a.server.statusSeq++
		a.server.pollSeq++
		a.server.connected = false
		a.server.connecting = state == kongproto.NodePresenceRestarting
		a.server.connLife.lost = false
		a.server.lastErr = ""
		a.server.status.Running = false
		a.server.status.ClientCount = 0
		a.server.status.PID = 0
		a.onAgentServerDisconnected()
		a.term.OnServerDisconnected()
		a.notifyMobileIngressPresence(state, stopEv.Reason, stopEv.Epoch, changedMs)
		a.invalidateAllWindows()
		return
	}
	externalStop := !a.server.ops.stopping && !a.server.connLife.stopRequested
	a.server.statusSeq++
	a.server.pollSeq++
	a.server.ops.refreshing = false
	a.server.connLife.stopRequested = true
	a.stopLocalServerSupervisor()
	a.server.connected = false
	a.server.connLife.lost = false
	a.server.status.Running = false
	a.server.status.ClientCount = 0
	a.server.status.PID = 0
	a.onAgentServerDisconnected()
	a.term.OnServerDisconnected()
	if externalStop && !a.allowQuit {
		a.scheduleExternalServerRestartProbes(gen)
	}
	a.invalidateAllWindows()
	a.shell().SyncTrayMenu()
}

func (a *app) handleGatewayPresenceEvent(data json.RawMessage) {
	if a.isDesktopPlatform() {
		return
	}
	var presEv kongproto.ServerPresenceEvent
	if json.Unmarshal(data, &presEv) != nil || presEv.State == "" {
		return
	}
	changedMs := presEv.ChangedAtMs
	if changedMs == 0 {
		changedMs = time.Now().UnixMilli()
	}
	a.gw.mu.Lock()
	a.gw.ingressPresence = hostPresenceView{
		state:      presEv.State,
		reason:     strings.TrimSpace(presEv.Reason),
		lastSeenMs: changedMs,
		dormant:    kongproto.IsDormantPresenceState(presEv.State),
	}
	a.gw.switchErr = ""
	a.gw.mu.Unlock()
	a.notifyMobileIngressPresence(presEv.State, presEv.Reason, presEv.Epoch, changedMs)
	a.invalidateAllWindows()
}

func sameKongdProcessEpoch(prev, next kongproto.ServerStatus) bool {
	if prev.InstanceID != "" || next.InstanceID != "" {
		return prev.InstanceID != "" && prev.InstanceID == next.InstanceID
	}
	return prev.PID > 0 && prev.PID == next.PID && !prev.StartedAt.IsZero() && prev.StartedAt.Equal(next.StartedAt)
}

// recoverAfterUIUpdateDrop forces a clean index + open-session rehydrate if the
// main-thread UI freeze ever overflowed uiDispatch.queue and dropped older frames.
func (a *app) recoverAfterUIUpdateDrop(dropped uint64) {
	if a == nil || (!a.server.connected && len(a.agent.attached) == 0) {
		return
	}
	a.shell().RecordDiag("session", "ui_dispatch_drop_recover", map[string]any{
		"dropped":  dropped,
		"attached": len(a.agent.attached),
	})
	if a.server.connected {
		a.resyncAgentIndexAsync(localServerID)
	}
	a.gw.mu.RLock()
	remoteIDs := make([]string, 0, len(a.gw.nodes))
	for id, node := range a.gw.nodes {
		if node != nil && node.connected && !node.Summary.IsIngress {
			remoteIDs = append(remoteIDs, id)
		}
	}
	a.gw.mu.RUnlock()
	for _, rid := range remoteIDs {
		a.resyncAgentIndexAsync(rid)
	}
	for sid := range a.agent.attached {
		sv := a.agent.ensureSessionView(sid)
		sv.hydration.needsHydrate = true
		sv.hydration.attachSeq++
		if !sv.hydration.attachInFlight {
			a.agentAttachSession(sid, true)
		}
	}
}

func (a *app) restartServerAsync() {
	a.server.ops.restartRequested = true
	a.stopServerAsync()
}

func (a *app) runningSessionCount() int {
	n := 0
	for _, s := range a.agent.index.Sessions {
		if sid, _ := splitServerEntityID(s.ID); sid != localServerID {
			continue
		}
		if agentSessionHasActiveWork(s) {
			n++
		}
	}
	return n
}

// localServerActiveTurns returns the number of active sessions on the local
// device that a local Kong Server stop/restart would interrupt.
func (a *app) localServerActiveTurns() int {
	return max(a.runningSessionCount(), a.server.status.ActiveTurns)
}

// syncLocalServerActiveTurnsFromIndex reconciles the cached ServerStatus
// ActiveTurns snapshot with the live local session index after post-bootstrap
// local session updates, preventing completed turns from staying latched.
func (a *app) syncLocalServerActiveTurnsFromIndex() {
	if !a.agent.indexLoaded {
		return
	}
	a.server.status.ActiveTurns = a.runningSessionCount()
}

// serverStopDetail warns how many live sessions the stop will interrupt.
func (a *app) serverStopDetail() string {
	tx := a.msg()
	if n := a.server.status.ScreenViewers; n > 0 {
		return tx.ServerStopDetailSharing(n)
	}
	if n := a.server.status.ControlLeases; n > 0 {
		return tx.ServerStopDetailSharing(n)
	}
	if n := a.localServerActiveTurns(); n > 0 {
		return tx.ServerStopDetailActive(n)
	}
	return tx.ServerStopDetail()
}

func (a *app) confirmStopServer() {
	tx := a.msg()
	a.refreshServerStatus()
	a.subsystems.devices.ConfirmServerAction(tx.ServerStopTitle(), a.serverStopDetail(), tx.ServerStopConfirm(), a.stopServerAsync)
}

func (a *app) confirmRestartServer() {
	tx := a.msg()
	a.refreshServerStatus()
	a.subsystems.devices.ConfirmServerAction(tx.ServerRestartTitle(), a.serverStopDetail(), tx.ServerRestartConfirm(), a.restartServerAsync)
}

func (a *app) runServerMain(fn func()) {
	if a.winLifecycle.runtimeReady {
		mygo.RunOnMain(fn)
	} else {
		fn()
	}
}

func (a *app) openServerExternalURL(rawURL string) error {
	if a.subsystems.devices != nil && a.subsystems.devices.Tailscale.OpenExternalURL != nil {
		return a.subsystems.devices.Tailscale.OpenExternalURL(rawURL)
	}
	return mygo.Shell.OpenExternal(rawURL)
}
