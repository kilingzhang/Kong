package main

import (
	"context"
	"encoding/json"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"strings"
	"sync"
	"time"

	"kong/internal/client/gateway"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

type serverClientPreferences struct {
	ClientLabel   string `json:"client_label"`
	RemoteControl bool   `json:"remote_control"`
}

type serverRuntime struct {
	statusSeq    uint64
	scroll       ui.ScrollState
	pollSeq      uint64
	confirmModal srvConfirmDialogState
	prefsSync    srvSettingsSyncState
	pairModal    srvPairingModalState
	p2pDiag      srvP2PDiagState
	tsSignIn     srvTailscaleSignInState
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
	domainUpd    srvDomainUpdateState
}

// serverConnectionLost reports an established server connection that dropped
// and is being re-established. Initial startup connects are not reported,
// because the chat has no live content to lose yet.
func (a *app) serverConnectionLost() bool {
	return a.server.connLife.lost && !a.server.connected && !a.server.confirmModal.stopping && !a.server.connLife.stopRequested && !a.allowQuit
}

func (a *app) invalidateAllWindows() {
	if a.subsystems.uiDispatch.deferInvalidate() {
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
	serverErrScopeServer    = "server"
	serverErrScopeTailscale = "tailscale"
	serverErrScopeClient    = "client"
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
	if !a.server.connected && !a.server.connecting && !a.server.confirmModal.stopping {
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
				if a.server.gen != gen || a.allowQuit || a.server.connected || a.server.connecting || a.server.confirmModal.stopping {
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
						if a.server.gen != gen || a.allowQuit || a.server.connected || a.server.connecting || a.server.confirmModal.stopping {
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
	a.recordDiag("server", "connect_requested", map[string]any{
		"was_connected":  a.server.connected,
		"lost":           a.server.connLife.lost,
		"stop_requested": a.server.connLife.stopRequested,
	})
	a.server.gen++
	gen := a.server.gen
	a.server.lastErrScope = serverErrScopeServer
	a.server.connecting = true
	a.beginLocalConnectWait()
	a.server.confirmModal.refreshing = false
	a.server.confirmModal.busy = false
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
	a.syncTrayMenu()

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
				a.recordControlFailure(localServerID, f)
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
					a.onTerminalServerDisconnected()
					if dErr != nil && !a.server.connLife.stopRequested {
						a.server.lastErr = dErr.Error()
					}
					a.recordDiag("server", "disconnected", map[string]any{"server_id": localServerID})
					a.invalidateAllWindows()
					a.syncTrayMenu()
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
				a.recordDiag("server", "connect_failed", map[string]any{"server_id": localServerID})
				time.AfterFunc(3*time.Second, func() {
					mygo.RunOnMain(func() {
						if a.server.gen == gen && !a.server.connLife.stopRequested && !a.allowQuit {
							a.connectServerAsync()
						}
					})
				})
				a.superviseLocalServer()
				a.invalidateAllWindows()
				a.syncTrayMenu()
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
			a.recordDiag("server", "connected", map[string]any{
				"server_id":    localServerID,
				"client_id":    boot.ClientID,
				"instance_id":  boot.ServerStatus.InstanceID,
				"version":      boot.ServerStatus.Version,
				"api_revision": boot.ServerStatus.APIRevision,
				"adopted":      adopted,
				"resumed":      resumed,
			})
			a.server.plugins = boot.Plugins
			a.applyExtensionsSnapshot(boot.Extensions, boot.ExtCatalog)
			a.applyServerState(boot.State)
			a.onAgentServerConnected(a.resolveBootstrapAgentIndex(boot), sameEpoch)
			a.onTerminalServerConnected(boot.Terminals)
			if len(boot.Hosts) > 0 {
				a.applyHostsListOutput(kongproto.HostsListOutput{Hosts: boot.Hosts})
			} else if len(boot.MeshNodes) == 0 {
				a.syncRemoteHostsFromLocalServer()
			}
			a.refreshCreationStatus()
			if resolved, resolveErr := daemonctl.ResolveConfig(daemonctl.Config{StateDir: a.server.cfg.StateDir}); resolveErr == nil {
				go func(stateDir string) {
					if metaErr := defaultConfigMetaRegistry.WriteSnapshot(stateDir); metaErr != nil {
						a.recordDiag("config", "metadata_snapshot_failed", map[string]any{"error": metaErr.Error()})
					}
				}(resolved.StateDir)
			}
			a.pollServerStatus(gen)
			a.flushServerEdits()
			a.invalidateAllWindows()
			a.syncTrayMenu()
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
			a.handleTerminalServerEvent(ev.Type, ev.Data)
		case "creation_changed":
			a.handleCreationEvent(ev.Data)
		case "extensions_changed":
			a.handleExtensionsChangedEvent(ev.Data)
		case "device_state_changed":
			a.handleDeviceStateChangedEvent(localServerID, ev.Data)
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
						a.applyLocalNodeOnboarding(nc)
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
				a.server.pairModal.pairOpen &&
				(a.server.pairModal.pairTargetServerID == "" || a.server.pairModal.pairTargetServerID == localServerID) &&
				strings.TrimSpace(pEv.PairedClient.ICloudPeerID) == "" &&
				!pEv.PairedClient.IsSharedICloud() {
				lbl := strings.TrimSpace(pEv.PairedClient.Label)
				if lbl == "" {
					lbl = pEv.PairedClient.ID
				}
				a.server.pairModal.pairedConfirmClient = lbl
			}
			a.refreshServerStatus()
			a.syncRemoteHostsFromLocalServer()
		case "usage_settings_changed":
			var st kongproto.UsageSettings
			if json.Unmarshal(ev.Data, &st) == nil {
				a.applyUsageSettingsEvent(localServerID, st)
			}
		case "account_rate_limits_updated":
			var lim kongproto.ProviderAccountLimits
			if json.Unmarshal(ev.Data, &lim) == nil {
				a.applyUsageRateLimitsEvent(localServerID, lim)
			}
		case "client_joined", "client_left":
			a.refreshServerStatus()
		}
		if needRedraw {
			a.invalidateAllWindows()
		}
		if ev.Type != "agent_session_event" && ev.Type != "agent_session_events_batch" && ev.Type != "terminal_event" {
			a.syncTrayMenu()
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
		a.onTerminalServerDisconnected()
		a.notifyMobileIngressPresence(state, stopEv.Reason, stopEv.Epoch, changedMs)
		a.invalidateAllWindows()
		return
	}
	externalStop := !a.server.confirmModal.stopping && !a.server.connLife.stopRequested
	a.server.statusSeq++
	a.server.pollSeq++
	a.server.confirmModal.refreshing = false
	a.server.connLife.stopRequested = true
	a.stopLocalServerSupervisor()
	a.server.connected = false
	a.server.connLife.lost = false
	a.server.status.Running = false
	a.server.status.ClientCount = 0
	a.server.status.PID = 0
	a.onAgentServerDisconnected()
	a.onTerminalServerDisconnected()
	if externalStop && !a.allowQuit {
		a.scheduleExternalServerRestartProbes(gen)
	}
	a.invalidateAllWindows()
	a.syncTrayMenu()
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
