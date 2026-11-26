package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongd"
	"kong/internal/kongd/p2p"
	"kong/internal/usagesvc"
	"kong/locales"
)

type serverClientPreferences struct {
	ClientLabel   string `json:"client_label"`
	RemoteControl bool   `json:"remote_control"`
}

type serverRuntime struct {
	statusSeq           uint64
	scroll              ui.ScrollState
	pollSeq             uint64
	confirmOpen         bool
	confirmTitle        string
	confirmDetail       string
	confirmLabel        string
	confirmAction       func()
	confirmCancel       ui.Handle
	restartRequested    bool
	busy                bool
	stopping            bool
	refreshing          bool
	draft               kongd.ServerSettings
	draftReady          bool
	settingsDirty       bool
	settingsQueued      bool
	settingsInFlight    *kongd.ServerSettings
	clientQueued        bool
	clientInFlight      *serverClientPreferences
	clientSynced        serverClientPreferences
	clientSyncedKnown   bool
	infoOpen            bool
	pairOpen            bool
	pairTargetServerID  string
	pairing             kongd.PairingInfo
	qr                  *ui.Bitmap
	pairedConfirmClient string
	pairCopyTokenUntil  time.Time
	pairCopyPINUntil    time.Time
	pairTickStop        chan struct{}
	copiedUntil         time.Time
	relayCopiedUntil    time.Time
	p2pProbing           bool
	p2pProbe             p2p.ProbeResult
	p2pDiagOpen          bool
	p2pDiagCopiedUntil   time.Time
	p2pBypassCopiedUntil time.Time
	p2pDiagScroll        ui.ScrollState
	p2pDiagManageRelays  bool
	p2pRelayEditorOpen   bool
	p2pRelayEditID       string
	p2pRelayDraftName    string
	p2pRelayDraftURL     string
	p2pRelayDraftToken   string
	p2pRelayDraftErr     string
	p2pRelayTesting      bool
	p2pRelayTestResult   *p2p.RelayProbeResult
	p2pRelaysCopiedUntil time.Time
	remoteP2PProbes      map[string]p2p.ProbeResult
	remoteP2PProbing     map[string]bool

	tagsInput           string
	tagsInputErr        string
	signInOpen          bool
	signInHostname      string
	signInTags          string
	signInTagInput      string
	signInControlURL    string
	signInAuthKeyOpen   bool
	signInAuthKey       string
	signInErrKind       string
	signInCancel        context.CancelFunc
	signingIn           bool
	signingOut          bool
	pendingAuthURL      string
	browserOpenFailed   bool
	openExternalURL     func(string) error

	state           kongd.StateSnapshot
	plugins         []kongd.PluginInfo
	cfg             kongd.Config
	client          *kongd.Client
	connecting      bool
	connected       bool
	adopted         bool
	resumed         bool
	status          kongd.ServerStatus
	networkObserved bool
	clientID        string
	lastErr         string
	lastErrScope    string
	stopRequested   bool
	lost            bool
	pollFailures    int
	ensureScheduled bool
	gen             uint64
	connectMu       sync.Mutex
	connectCh       chan struct{}
	waitClient      *kongd.Client

	// Graceful server updates: the app bundle's server domain is compared with
	// the running server's, so a UI-only update keeps the server running while
	// a server change restarts it when idle (or after the user confirms).
	localDomain      string
	localDomainReady bool
	runningDomain    string
	updatePending    bool
	updatePrompted   bool
	updatePromptOpen bool
	updateManual     bool
	updateRestarting bool
	updateRestartAt  time.Time
}

// serverConnectionLost reports an established server connection that dropped
// and is being re-established. Initial startup connects are not reported,
// because the chat has no live content to lose yet.
func (a *app) serverConnectionLost() bool {
	return a.server.lost && !a.server.connected && !a.server.stopping && !a.server.stopRequested && !a.allowQuit
}

func (a *app) serverSidebarSubtitle(tx locales.Messages) string {
	switch {
	case a.server.connected:
		return tx.ServerRunning()
	case a.server.connecting:
		return tx.SidebarConnecting()
	default:
		return tx.SidebarNotConnected()
	}
}

func (a *app) invalidateAllWindows() {
	if a.uiDispatch.deferInvalidate() {
		return
	}
	if a.win != nil && !a.win.IsDestroyed() {
		a.win.Invalidate()
	}
	if a.settingsWin != nil && !a.settingsWin.IsDestroyed() {
		a.settingsWin.Invalidate()
	}
	if a.desktopWin != nil && !a.desktopWin.IsDestroyed() {
		a.desktopWin.Invalidate()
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

func (a *app) finishLocalConnectWait(client *kongd.Client) {
	a.server.connectMu.Lock()
	a.server.waitClient = client
	if a.server.connectCh != nil {
		close(a.server.connectCh)
		a.server.connectCh = nil
	}
	a.server.connectMu.Unlock()
}

func (a *app) awaitLocalConnectClient(ctx context.Context) (*kongd.Client, error) {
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
	if !a.runtimeReady || a.allowQuit || a.isInlineTestGateway() {
		return
	}
	if !a.server.connected && !a.server.connecting && !a.server.stopping {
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
				if a.server.gen != gen || a.allowQuit || a.server.connected || a.server.connecting || a.server.stopping {
					return
				}
				cfg := a.server.cfg
				go func() {
					pCtx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
					st, err := kongd.Status(pCtx, cfg)
					cancel()
					if err != nil || !st.Running {
						return
					}
					mygo.RunOnMain(func() {
						if a.server.gen != gen || a.allowQuit || a.server.connected || a.server.connecting || a.server.stopping {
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
	if !platformDesktop {
		a.triggerMobileAutoConnectIfNeeded()
		return
	}
	a.recordDiag("server", "connect_requested", map[string]any{
		"was_connected":  a.server.connected,
		"lost":           a.server.lost,
		"stop_requested": a.server.stopRequested,
	})
	a.server.gen++
	gen := a.server.gen
	a.server.lastErrScope = serverErrScopeServer
	a.server.connecting = true
	a.beginLocalConnectWait()
	a.server.refreshing = false
	a.server.busy = false
	a.server.networkObserved = false
	if a.server.settingsInFlight != nil {
		a.server.settingsQueued = true
	}
	if a.server.clientInFlight != nil {
		a.server.clientQueued = true
	}
	a.server.settingsInFlight = nil
	a.server.clientInFlight = nil
	a.server.stopRequested = false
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

	go func() {
		// Allow enough budget for helper bundle staging, trial verification,
		// permanent launchd startup (up to 20s), and initial bootstrap on a
		// busy machine without aborting mid-activation into a rollback loop.
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		client, boot, err := kongd.Connect(ctx, kongd.ClientOptions{
			Config:          cfg,
			ClientLabel:     label,
			RemoteControl:   remoteControl,
			AgentIndexDelta: true,
			AutoStart:       true,
			ClientKind:      "app",
			Actions:       []string{"open_settings", "open_main_window", "toggle_sidebar"},
			OnFailure: func(f kongd.ClientFailure) {
				a.recordControlFailure(localServerID, f)
			},
			OnPerform: func(ctx context.Context, action string, args json.RawMessage) (any, error) {
				return a.handleClientPerformRequest(ctx, action, args)
			},
			OnEvent: func(ev kongd.SequencedEvent) {
				a.handleGatewaySequencedEvent(gen, ev)
			},
			OnDisconnect: func(dErr error) {
				a.postHubUIUpdate(func() {
					if a.server.gen != gen {
						return
					}
					wasConnected := a.server.connected
					a.server.connected = false
					if wasConnected && !a.server.stopRequested && !a.allowQuit {
						a.server.lost = true
					}
					a.onAgentServerDisconnected()
					a.onTerminalServerDisconnected()
					if dErr != nil && !a.server.stopRequested {
						a.server.lastErr = dErr.Error()
					}
					a.recordDiag("server", "disconnected", map[string]any{"server_id": localServerID})
					a.invalidateAllWindows()
					a.syncTrayMenu()
					if !a.server.stopRequested && !a.allowQuit {
						go a.reconnectLoop(gen)
					}
				})
			},
		})

		mygo.RunOnMain(func() {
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
						if a.server.gen == gen && !a.server.stopRequested && !a.allowQuit {
							a.connectServerAsync()
						}
					})
				})
				a.invalidateAllWindows()
				a.syncTrayMenu()
				return
			}
			_, adopted, resumed, _ := client.Info()
			sameEpoch := sameKongdProcessEpoch(a.server.status, boot.ServerStatus)
			a.server.client = client
			a.setActiveGateway(wrapKongdClient(client), localServerID, a.localDeviceName(), "local", 0)
			a.server.connected = true
			a.server.lost = false
			a.server.adopted = adopted
			a.server.resumed = resumed
			a.server.clientID = boot.ClientID
			a.applyBootstrapV2(boot)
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
			a.onAgentServerConnected(boot.AgentIndex, sameEpoch)
			a.onTerminalServerConnected(boot.Terminals)
			a.syncRemoteHostsFromLocalServer()
			a.refreshCreationStatus()
			if resolved, resolveErr := kongd.ResolveConfig(kongd.Config{StateDir: a.server.cfg.StateDir}); resolveErr == nil {
				go func(stateDir string) {
					if metaErr := writeConfigMetaSnapshot(stateDir); metaErr != nil {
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

func (a *app) handleGatewaySequencedEvent(gen uint64, ev kongd.SequencedEvent) {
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
			var cmd kongd.ClientCommand
			if json.Unmarshal(ev.Data, &cmd) == nil {
				a.handleServerCommand(cmd)
			}
			return
		}
		if ev.Type == "server_stopping" {
			externalStop := !a.server.stopping && !a.server.stopRequested
			a.server.statusSeq++
			a.server.pollSeq++
			a.server.refreshing = false
			a.server.stopRequested = true
			a.server.connected = false
			a.server.lost = false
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
		case "state_changed":
			var snap kongd.StateSnapshot
			if json.Unmarshal(ev.Data, &snap) == nil {
				a.applyServerState(snap)
			}
		case "agent_index_changed", "agent_index_delta", "agent_session_event", "agent_session_events_batch", "agent_title_event", "codex_binary_changed", "codex_status_changed", "antigravity_binary_changed", "antigravity_status_changed", "claude_status_changed", "external_cli_changed", "kong_cli_changed", "agent_experimental_changed", "agent_archive_policy_changed", "agent_scheduled_tasks_changed", "agent/swarmBoardDelta", "worktree_setup_changed", "worktree_settings_changed":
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
			var mp kongd.MeshProfile
			if json.Unmarshal(ev.Data, &mp) == nil {
				a.applyServerMeshProfileLive(mp)
			}
		case "node_config_changed":
			var nc kongd.NodeConfig
			if json.Unmarshal(ev.Data, &nc) == nil {
				a.storeNodeConfig(ev.NodeID, nc)
				if normalizeServerID(ev.NodeID) == localServerID && a.isDesktopPlatform() {
					a.applyLocalNodeOnboarding(nc)
				}
			}
		case "mesh_nodes_changed":
			var list kongd.MeshNodesListOutput
			if json.Unmarshal(ev.Data, &list) == nil {
				a.applyMeshNodesSnapshot(list.Nodes)
			}
		case "draft_changed":
			a.handleServerDraftChangedEvent(ev.NodeID, ev.Data)
		case "session_overlay_updated":
			a.handleServerOverlayUpdatedEvent(ev.NodeID, ev.Data)
		case "hosts_changed":
			a.syncRemoteHostsFromLocalServer()
		case "pairing_changed", "paired_client_changed":
			a.refreshIngressPairedClientsAsync()
			var pEv struct {
				PairedClient kongd.PairedClientSummary `json:"paired_client"`
			}
			if json.Unmarshal(ev.Data, &pEv) == nil && pEv.PairedClient.ID != "" &&
				a.server.pairOpen &&
				(a.server.pairTargetServerID == "" || a.server.pairTargetServerID == localServerID) &&
				strings.TrimSpace(pEv.PairedClient.ICloudPeerID) == "" &&
				!strings.EqualFold(strings.TrimSpace(pEv.PairedClient.Label), "iCloud Mesh") {
				lbl := strings.TrimSpace(pEv.PairedClient.Label)
				if lbl == "" {
					lbl = pEv.PairedClient.ID
				}
				a.server.pairedConfirmClient = lbl
			}
			a.refreshServerStatus()
			a.syncRemoteHostsFromLocalServer()
		case "usage_settings_changed":
			var st usagesvc.UsageSettings
			if json.Unmarshal(ev.Data, &st) == nil {
				a.applyUsageSettingsEvent(localServerID, st)
			}
		case "account_rate_limits_updated":
			var lim usagesvc.ProviderAccountLimits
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

func sameKongdProcessEpoch(prev, next kongd.ServerStatus) bool {
	if prev.InstanceID != "" || next.InstanceID != "" {
		return prev.InstanceID != "" && prev.InstanceID == next.InstanceID
	}
	return prev.PID > 0 && prev.PID == next.PID && !prev.StartedAt.IsZero() && prev.StartedAt.Equal(next.StartedAt)
}

func (a *app) reconnectLoop(gen uint64) {
	time.Sleep(time.Second)
	mygo.RunOnMain(func() {
		if a.server.gen != gen || a.server.stopRequested || a.allowQuit || a.server.connected || a.server.connecting {
			return
		}
		client := a.activeKongdClient()
		if client == nil {
			a.connectServerAsync()
			return
		}
		a.server.connecting = true
		a.beginLocalConnectWait()
		a.invalidateAllWindows()
		a.syncTrayMenu()
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			boot, err := client.Reconnect(ctx)
			mygo.RunOnMain(func() {
				if a.server.gen != gen || a.server.stopRequested || a.allowQuit {
					if a.server.gen == gen {
						a.server.connecting = false
						a.finishLocalConnectWait(nil)
					}
					return
				}
				a.server.connecting = false
				if err != nil {
					a.connectServerAsync()
					return
				}
				sameEpoch := sameKongdProcessEpoch(a.server.status, boot.ServerStatus)
				a.server.client = client
				a.setActiveGateway(wrapKongdClient(client), localServerID, a.localDeviceName(), "local", 0)
				a.server.connected = true
				a.server.lost = false
				_, _, a.server.resumed, _ = client.Info()
				a.server.clientID = boot.ClientID
				a.applyBootstrapV2(boot)
				a.acceptServerStatus(boot.ServerStatus)
				a.server.lastErr = ""
				a.finishLocalConnectWait(client)
				a.recordDiag("server", "reconnected", map[string]any{
					"server_id":   localServerID,
					"client_id":   boot.ClientID,
					"instance_id": boot.ServerStatus.InstanceID,
					"resumed":     a.server.resumed,
				})
				a.server.plugins = boot.Plugins
				a.applyExtensionsSnapshot(boot.Extensions, boot.ExtCatalog)
				a.applyServerState(boot.State)
				a.onAgentServerConnected(boot.AgentIndex, sameEpoch)
				a.onTerminalServerConnected(boot.Terminals)
				a.syncRemoteHostsFromLocalServer()
				a.pollServerStatus(gen)
				a.flushServerEdits()
				a.invalidateAllWindows()
				a.syncTrayMenu()
			})
		}()
	})
}

func (a *app) stopServerAsync() {
	a.stopServerAsyncWithForce(true)
}

// stopServerAsyncWithForce drives server.stop. Automatic restarts pass false
// so a share or an active turn that started after the client's last status
// poll still wins; explicit user actions pass true because the user already
// confirmed the interruption.
func (a *app) stopServerAsyncWithForce(force bool) {
	if !platformDesktop {
		return
	}
	autoUpdate := !force && a.server.updatePending
	a.server.gen++
	gen := a.server.gen
	a.server.lastErrScope = serverErrScopeServer
	a.server.stopRequested = true
	a.server.connecting = false
	a.finishLocalConnectWait(nil)
	a.server.stopping = true
	a.server.connected = false
	a.server.lost = false
	a.server.networkObserved = false
	a.onAgentServerDisconnected()
	a.onTerminalServerDisconnected()
	cfg := a.server.cfg
	old := a.activeKongdClient()
	a.server.client = nil
	a.setActiveGateway(nil, "", "", "", 0)
	if old != nil {
		go old.Close(context.Background())
	}
	a.invalidateAllWindows()
	a.syncTrayMenu()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err := kongd.Stop(ctx, cfg, kongd.StopOptions{Force: force})
		mygo.RunOnMain(func() {
			if a.server.gen != gen {
				return
			}
			a.server.stopping = false
			if err != nil {
				a.server.restartRequested = false
				// The update was armed for an idle server. A conflict means
				// work appeared between the status poll and the stop, so keep
				// the update pending and let the idle watcher try again.
				var apiErr *kongd.APIError
				if autoUpdate && errors.As(err, &apiErr) && apiErr.Code == kongd.ErrCodeConflict {
					a.server.updateRestarting = false
					a.server.updateRestartAt = time.Time{}
					a.server.lastErr = ""
					a.invalidateAllWindows()
					a.syncTrayMenu()
					return
				}
			}
			if err == nil {
				a.server.connected = false
				a.server.status.Running = false
				a.server.status.PID = 0
				a.server.status.InstanceID = ""
				a.server.status.ClientCount = 0
			}
			if err != nil {
				a.server.lastErr = err.Error()
			} else {
				a.server.lastErr = ""
				if a.server.restartRequested {
					a.server.restartRequested = false
					a.connectServerAsync()
					return
				}
			}
			a.invalidateAllWindows()
			a.syncTrayMenu()
		})
	}()
}

func (a *app) syncServerPing() {
	client := a.activeKongdClient()
	if client == nil {
		if !a.runtimeReady {
			a.pingCount++
		}
		return
	}
	a.pingCount++
	next, gen := a.pingCount, a.server.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		var snap kongd.StateSnapshot
		_, err := client.Call(ctx, "state.patch", map[string]any{"patch": map[string]any{"ping_count": next}}, &snap)
		mygo.RunOnMain(func() {
			if a.server.gen != gen {
				return
			}
			if err != nil {
				a.server.lastErrScope = serverErrScopeServer
				a.server.lastErr = err.Error()
				a.applyServerState(a.server.state)
			} else {
				a.applyServerState(snap)
				tx := a.msg()
				a.HandleActivity(ActivityEvent{ID: "workspace", Title: tx.AppName(), Body: tx.WorkspaceActionCompleted(), Status: "done"})
			}
			a.invalidateAllWindows()
		})
	}()
}

// disconnectServerClient closes only the client's control/event connection.
// The background Kong server daemon intentionally keeps running in launchd.
func (a *app) disconnectServerClient() {
	a.server.gen++
	a.server.stopRequested = true
	a.server.connecting = false
	a.stopPairCountdownLocked()
	a.finishLocalConnectWait(nil)
	client := a.activeKongdClient()
	a.server.client = nil
	a.setActiveGateway(nil, "", "", "", 0)
	if client != nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		client.Close(ctx)
		cancel()
	}
	a.server.connected = false
	a.server.lost = false
}

func (a *app) clearActivityIfPresent(id string) {
	a.notices.mu.Lock()
	_, exists := a.notices.events[id]
	a.notices.mu.Unlock()
	if exists {
		a.ClearActivity(id)
	}
}

func (a *app) observeTailscaleNotifications(wasObserved bool, prev, next kongd.NetworkStatus, settings kongd.ServerSettings) {
	tx := a.msg()
	enabled := settings.TailscaleEnabled && settings.TailscaleMode != "off"

	if enabled && next.State == "signed-out" {
		if a.prefs.Notifications.TailscaleSignIn && (!wasObserved && next.AuthURL != "" || (wasObserved && prev.State != "signed-out")) {
			a.HandleActivity(ActivityEvent{
				ID:     "tailscale-signin",
				Title:  tx.NotifTailscaleSignIn(),
				Body:   tx.TailscaleNotSignedIn(),
				Status: "blocked",
			})
		}
	} else {
		a.clearActivityIfPresent("tailscale-signin")
	}

	if enabled && next.NeedsMachineAuth {
		if a.prefs.Notifications.TailscaleApproval && (!wasObserved || !prev.NeedsMachineAuth) {
			body := next.DNSName
			if body == "" {
				body = settings.Hostname
			}
			a.HandleActivity(ActivityEvent{
				ID:     "tailscale-approval",
				Title:  tx.NotifTailscaleApproval(),
				Body:   body,
				Status: "blocked",
			})
		}
	} else {
		a.clearActivityIfPresent("tailscale-approval")
	}

	if enabled && next.Error != "" {
		if a.prefs.Notifications.TailscaleFailures && (!wasObserved || next.Error != prev.Error) {
			a.HandleActivity(ActivityEvent{
				ID:     "tailscale-failure",
				Title:  tx.NotifTailscaleFailures(),
				Body:   next.Error,
				Status: "error",
			})
		}
	} else {
		a.clearActivityIfPresent("tailscale-failure")
	}
}

func (a *app) acceptServerStatus(st kongd.ServerStatus) {
	if a.server.stopRequested && !a.server.connected {
		return
	}
	prevStatus := a.server.status
	prevNet := prevStatus.Network
	wasObserved := a.server.networkObserved
	a.server.networkObserved = true
	changed := !a.server.draftReady || !st.Settings.Equal(prevStatus.Settings)
	a.server.status = st
	if changed {
		a.adoptServerIrohRelaysIfPrefsEmpty(st.Settings)
		effCSV := kongd.EffectiveIrohRelayDialCSV(st.Settings.IrohRelays, st.Settings.IrohRelayURL)
		kongd.SetSharedIrohClientOptions(effCSV, st.Settings.IrohDisablePublicDiscovery, st.Settings.IrohDisableDefaultRelays)
	}
	if st.Network.SignedIn {
		a.server.signingIn = false
		a.server.signingOut = false
		a.server.pendingAuthURL = ""
		a.server.browserOpenFailed = false
	} else if !st.Settings.TailscaleEnabled || st.Network.State == "disabled" {
		if !a.server.busy {
			a.server.signingIn = false
			a.server.signingOut = false
			a.server.pendingAuthURL = ""
			a.server.browserOpenFailed = false
		}
	}
	a.observeTailscaleNotifications(wasObserved, prevNet, st.Network, st.Settings)
	if !a.server.busy && !a.server.settingsDirty && !a.server.settingsQueued && changed {
		a.server.draft = st.Settings
		a.server.draftReady = true
		a.server.tagsInputErr = ""
	}
	for _, client := range st.Clients {
		if client.ID == a.server.clientID {
			a.server.clientSynced = serverClientPreferences{ClientLabel: client.Label, RemoteControl: client.RemoteControl}
			a.server.clientSyncedKnown = true
			break
		}
	}
	a.syncRelaySelectionIfNeeded()
	a.syncPersonalIrohRelaysToServer()
	a.noteServerUpdateStatus(st)
}
func (a *app) pollServerStatus(gen uint64) {
	a.server.pollSeq++
	seq := a.server.pollSeq
	interval := 10 * time.Second
	if a.server.signingIn || a.server.signingOut || a.server.busy || a.server.lastErr != "" {
		interval = 3 * time.Second
	}
	time.AfterFunc(interval, func() {
		mygo.RunOnMain(func() {
			if a.server.gen != gen || a.server.pollSeq != seq || !a.server.connected || a.allowQuit {
				return
			}
			a.refreshServerStatus()
			a.pollServerStatus(gen)
		})
	})
}
func (a *app) refreshServerStatus() {
	client := a.activeKongdClient()
	if client == nil || !a.server.connected || a.server.stopRequested || a.server.refreshing || a.server.busy {
		return
	}
	a.server.refreshing = true
	gen, seq := a.server.gen, a.server.statusSeq
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		st, err := client.GetStatus(ctx)
		mygo.RunOnMain(func() {
			if a.server.gen != gen {
				return
			}
			a.server.refreshing = false
			if a.server.statusSeq != seq {
				a.refreshServerStatus()
				return
			}
			prevStatus := a.server.status
			prevErr := a.server.lastErr
			prevErrScope := a.server.lastErrScope
			if err != nil {
				a.server.pollFailures++
				a.server.lastErrScope = serverErrScopeServer
				a.server.lastErr = err.Error()
				// A dead socket can stay half-open for a long time, so the
				// poll is what notices a vanished server. Recover instead of
				// waiting for an OnDisconnect that may never arrive.
				if a.server.pollFailures >= serverPollFailureLimit {
					a.recoverUnreachableServer(gen)
					return
				}
			} else {
				a.server.pollFailures = 0
				if a.server.lastErrScope == serverErrScopeServer {
					a.server.lastErr = ""
					a.server.lastErrScope = ""
				}
				a.acceptServerStatus(st)
			}
			if a.server.lastErr != prevErr || a.server.lastErrScope != prevErrScope || !reflect.DeepEqual(a.server.status, prevStatus) {
				a.invalidateAllWindows()
				a.syncTrayMenu()
			}
		})
	}()
}

// serverPollFailureLimit is the number of consecutive failed status polls
// before the control channel is treated as dead.
const serverPollFailureLimit = 2

// recoverUnreachableServer drops a control channel that stopped answering and
// rebuilds it, starting the daemon again when it is gone. Deliberate stops are
// excluded so a stopped server is never resurrected behind the user's back.
func (a *app) recoverUnreachableServer(gen uint64) {
	if a.server.gen != gen || a.server.stopRequested || a.server.stopping || a.allowQuit {
		return
	}
	a.recordDiag("server", "unreachable", map[string]any{"failures": a.server.pollFailures, "error": a.server.lastErr})
	a.server.pollFailures = 0
	a.server.connected = false
	a.server.lost = true
	a.server.status.Running = false
	a.server.status.ClientCount = 0
	a.onAgentServerDisconnected()
	a.onTerminalServerDisconnected()
	a.connectServerAsync()
}

// superviseLocalServer is the periodic fallback that keeps the local daemon
// alive: every few seconds, when the app is disconnected and the user did not
// stop the server, it reconnects and starts the daemon if the process died.
func (a *app) superviseLocalServer() {
	if !platformDesktop {
		return
	}
	const interval = 5 * time.Second
	time.AfterFunc(interval, func() {
		mygo.RunOnMain(func() {
			a.superviseLocalServer()
			if !a.runtimeReady || a.allowQuit || a.server.stopRequested || a.server.stopping || a.server.connecting || a.server.connected {
				return
			}
			a.connectServerAsync()
		})
	})
}

func (a *app) runServerOperation(work func(context.Context, *kongd.Client) error) {
	client := a.activeKongdClient()
	if a.server.busy || client == nil {
		return
	}
	a.server.busy = true
	a.server.statusSeq++
	a.server.lastErr = ""
	gen := a.server.gen
	a.invalidateAllWindows()
	a.syncTrayMenu()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		err := work(ctx, client)
		mygo.RunOnMain(func() {
			if a.server.gen != gen {
				return
			}
			a.server.busy = false
			if err != nil {
				a.server.lastErr = err.Error()
			}
			a.flushServerEdits()
			a.refreshServerStatus()
			a.syncTrayMenu()
			a.invalidateAllWindows()
			a.syncTrayMenu()
		})
	}()
}
func (a *app) applyServerSettings() {
	a.server.lastErrScope = serverErrScopeTailscale
	draft := a.server.draft
	if draft.Equal(a.server.status.Settings) {
		a.server.settingsDirty = false
		a.server.settingsQueued = false
		return
	}
	if pending := a.server.settingsInFlight; pending != nil && pending.Equal(draft) {
		return
	}
	a.server.settingsQueued = true
	a.flushServerEdits()
}
func (a *app) updateServerClientPreferences() {
	a.server.lastErrScope = serverErrScopeClient
	desired := a.prefs.Server
	if a.server.clientSyncedKnown && desired == a.server.clientSynced {
		a.server.clientQueued = false
		return
	}
	if pending := a.server.clientInFlight; pending != nil && *pending == desired {
		return
	}
	a.server.clientQueued = true
	a.preferencesChanged()
	a.flushServerEdits()
}

// flushServerEdits serializes deferred field commits with network operations.
// Each result is published only to the connection generation that submitted it.
func (a *app) flushServerEdits() {
	if a.server.busy || a.activeKongdClient() == nil || !a.server.connected || a.server.connecting || a.server.stopping {
		return
	}
	if a.server.settingsQueued {
		a.server.settingsQueued = false
		submitted := a.server.draft
		submitted.IrohRelays = append([]kongd.CustomIrohRelay(nil), submitted.IrohRelays...)
		if submitted.Equal(a.server.status.Settings) {
			a.server.settingsDirty = false
			a.flushServerEdits()
			return
		}
		a.server.settingsInFlight = &submitted
		gen := a.server.gen
		a.runServerOperation(func(ctx context.Context, client *kongd.Client) error {
			st, err := client.UpdateSettings(ctx, submitted)
			mygo.RunOnMain(func() {
				if a.server.gen != gen {
					return
				}
				a.server.settingsInFlight = nil
				if err == nil {
					a.acceptServerStatus(st)
					if a.server.draft.Equal(submitted) {
						a.server.settingsDirty = false
						a.server.draft = st.Settings
						a.server.draftReady = true
					}
				}
			})
			return err
		})
		return
	}
	if a.server.clientQueued {
		a.server.clientQueued = false
		submitted := a.prefs.Server
		if a.server.clientSyncedKnown && submitted == a.server.clientSynced {
			return
		}
		a.server.clientInFlight = &submitted
		gen := a.server.gen
		a.runServerOperation(func(ctx context.Context, client *kongd.Client) error {
			st, err := client.UpdateClientPreferences(ctx, submitted.ClientLabel, submitted.RemoteControl)
			mygo.RunOnMain(func() {
				if a.server.gen != gen {
					return
				}
				a.server.clientInFlight = nil
				if err == nil {
					a.acceptServerStatus(st)
				}
			})
			return err
		})
	}
}
func (a *app) executeServerCommand(cmd kongd.ClientCommand) error {
	if !a.prefs.Server.RemoteControl {
		return errors.New("Remote Control is disabled")
	}
	if cmd.Argument != "" && cmd.Action != "workspace.navigate" {
		return errors.New("Unexpected command argument")
	}
	switch cmd.Action {
	case "app.show":
		a.openMainWindow()
	case "settings.show":
		a.backgrounded = false
		a.updateDockVisibility()
		a.openSettings()
	case "sidebar.toggle":
		a.toggleSidebar()
	case "workspace.navigate":
		if cmd.Argument != sectionWorkspace && cmd.Argument != sectionAppearance {
			return errors.New("Unknown workspace")
		}
		a.section = cmd.Argument
	default:
		return fmt.Errorf("Unsupported client action: %s", cmd.Action)
	}
	a.invalidateAllWindows()
	return nil
}
func (a *app) handleServerCommand(cmd kongd.ClientCommand) {
	if cmd.TargetID != a.server.clientID {
		return
	}
	err := a.executeServerCommand(cmd)
	client := a.activeKongdClient()
	if client == nil {
		return
	}
	gen := a.server.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		ackErr := client.AckCommand(ctx, cmd.ID, err)
		if ackErr != nil {
			mygo.RunOnMain(func() {
				if a.server.gen == gen {
					a.server.lastErr = ackErr.Error()
					a.invalidateAllWindows()
				}
			})
		}
	}()
}

func (a *app) applyServerState(snap kongd.StateSnapshot) {
	if snap.Revision < a.server.state.Revision {
		return
	}
	a.server.state = snap
	if v, ok := snap.Data["ping_count"].(float64); ok {
		a.pingCount = int(v)
	} else if v, ok := snap.Data["ping_count"].(int); ok {
		a.pingCount = v
	}
}

// handleClientPerformRequest handles trusted local reverse RPC on the UI thread.
func (a *app) handleClientPerformRequest(ctx context.Context, action string, _ json.RawMessage) (any, error) {
	type result struct {
		value any
		err   error
	}
	done := make(chan result, 1)
	mygo.RunOnMain(func() {
		switch action {
		case "open_settings":
			a.backgrounded = false
			a.updateDockVisibility()
			a.openSettings()
			done <- result{value: map[string]any{"opened": "settings"}}
		case "open_main_window":
			a.openMainWindow()
			done <- result{value: map[string]any{"opened": "main"}}
		case "toggle_sidebar":
			a.toggleSidebar()
			done <- result{value: map[string]any{"collapsed": a.collapsed}}
		case "relaunch_app":
			// Answer before quitting so the installer sees the acknowledgement,
			// then relaunch into the bundle that replaced this one on disk.
			done <- result{value: map[string]any{"relaunching": true}}
			time.AfterFunc(300*time.Millisecond, func() {
				mygo.RunOnMain(func() { a.relaunchForInstall() })
			})
		default:
			done <- result{err: fmt.Errorf("unsupported UI action %q", action)}
		}
	})
	select {
	case v := <-done:
		return v.value, v.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (a *app) probeP2PAsync() {
	cli := a.activeKongdClient()
	if a.server.p2pProbing || !a.server.connected || cli == nil {
		return
	}
	a.server.p2pProbing = true
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		res, err := cli.ProbeP2P(ctx, true)
		cancel()
		mygo.RunOnMain(func() {
			a.server.p2pProbing = false
			if err == nil {
				a.server.p2pProbe = res
				if res.IrohEndpointID != "" {
					a.server.status.Network.IrohEndpointID = res.IrohEndpointID
				}
				if res.IrohRelayURL != "" {
					a.server.status.Network.IrohRelayURL = res.IrohRelayURL
				}
				a.server.status.Network.IrohDirectAddrs = append([]string(nil), res.DirectAddrs...)
				a.server.status.Network.IrohHasPublicAddr = res.HasPublicAddr
				a.server.status.Network.IrohFakeIPTUN = res.FakeIPTUNDetected
				a.server.status.Network.IrohRelayConnected = res.RelayConnected
				a.server.status.Network.IrohRelayError = res.RelayError
			}
			a.invalidateAllWindows()
		})
	}()
}
