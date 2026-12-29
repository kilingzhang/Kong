package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/egoist/mygo"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/pathfmt"
	"strings"
	"sync"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

type ServerRuntime struct {
	StatusSeq uint64
	// StatusPoll refreshes the status while an operation runs or the last
	// refresh failed.
	StatusPoll *kongrpc.Scheduled
	Ops        SrvOpState
	PrefsSync  SrvSettingsSyncState
	State      kongproto.StateSnapshot
	Cfg        daemonctl.Config
	Client     *kongrpc.Client
	Connecting bool
	Connected  bool
	// Outdated is set while this machine runs a server from before this
	// protocol (kongproto.ErrOutdatedServer). The app cannot connect to it;
	// Status holds what its status page reports, for the update policy.
	Outdated     bool
	ConnLife     SrvConnLifecycleState
	Status       kongproto.ServerStatus
	ClientID     string
	LastErr      string
	LastErrScope string
	Gen          uint64
	ConnectMu    sync.Mutex
	ConnectCh    chan struct{}
	WaitClient   *kongrpc.Client
}

// serverConnectionLost reports an established server connection that dropped
// and is being re-established. Initial startup connects are not reported,
// because the chat has no live content to lose yet.
func (g *Manager) ServerConnectionLost() bool {
	return g.srv.ConnLife.Lost && !g.srv.Connected && !g.srv.Ops.Stopping && !g.srv.ConnLife.StopRequested && !g.host.IsAllowQuit()
}

// ServerConnecting reports an in-progress local connection, including the
// first connect before any stream has been established.
func (g *Manager) ServerConnecting() bool {
	return g.srv.Connecting && !g.srv.Connected && !g.srv.Ops.Stopping && !g.srv.ConnLife.StopRequested && !g.host.IsAllowQuit()
}

// Server errors render inside the card that owns the control that failed, so
// the reason stays next to the action instead of after the whole page.
const (
	serverErrScopeServer    = kongproto.ServerErrScopeServer
	serverErrScopeTailscale = kongproto.ServerErrScopeTailscale
	serverErrScopeClient    = kongproto.ServerErrScopeClient
)

func (g *Manager) BeginLocalConnectWait() {
	g.srv.ConnectMu.Lock()
	g.srv.WaitClient = nil
	if g.srv.ConnectCh != nil {
		close(g.srv.ConnectCh)
	}
	g.srv.ConnectCh = make(chan struct{})
	g.srv.ConnectMu.Unlock()
}

func (g *Manager) FinishLocalConnectWait(client *kongrpc.Client) {
	g.srv.ConnectMu.Lock()
	g.srv.WaitClient = client
	if g.srv.ConnectCh != nil {
		close(g.srv.ConnectCh)
		g.srv.ConnectCh = nil
	}
	g.srv.ConnectMu.Unlock()
}

func (g *Manager) AwaitLocalConnectClient(ctx context.Context) (*kongrpc.Client, error) {
	g.srv.ConnectMu.Lock()
	if g.srv.ConnectCh == nil {
		g.srv.ConnectMu.Unlock()
		return nil, nil
	}
	for g.srv.ConnectCh != nil {
		ch := g.srv.ConnectCh
		g.srv.ConnectMu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		g.srv.ConnectMu.Lock()
	}
	client := g.srv.WaitClient
	g.srv.ConnectMu.Unlock()
	return client, nil
}

// ensureServerReadyForAction triggers a local server connection when the user
// explicitly invokes a local Codex mutation while Kong Server is stopped.
func (g *Manager) EnsureServerReadyForAction(serverID string) {
	if pathfmt.NormalizeServerID(serverID) != LocalServerID {
		return
	}
	if !g.host.IsRuntimeReady() || g.host.IsAllowQuit() || g.IsInlineTestGateway() {
		return
	}
	if !g.srv.Connected && !g.srv.Connecting && !g.srv.Ops.Stopping {
		g.ConnectServerAsync()
	}
}

// After an external stop the app looks for a local server that someone else
// restarted every externalRestartProbeEvery for externalRestartProbeFor.
const (
	externalRestartProbeEvery = 1500 * time.Millisecond
	externalRestartProbeFor   = 4500 * time.Millisecond
)

// ScheduleExternalServerRestartProbes checks, without starting a server
// itself, whether an external caller restarted the local server after it
// broadcast server_stopping. A user who ran `kong server stop` keeps it
// stopped.
func (g *Manager) ScheduleExternalServerRestartProbes(gen uint64) {
	kongrpc.Schedule(kongrpc.Job{
		Feature: "gateway.server_restart_probe",
		Every:   externalRestartProbeEvery,
		Until:   time.Now().Add(externalRestartProbeFor),
		Run: func(ctx context.Context) error {
			var cfg daemonctl.Config
			wanted := make(chan bool, 1)
			mygo.RunOnMain(func() {
				ok := g.awaitingExternalRestart(gen)
				if ok {
					cfg = g.srv.Cfg
				}
				wanted <- ok
			})
			select {
			case ok := <-wanted:
				if !ok {
					return kongrpc.ErrJobDone
				}
			case <-ctx.Done():
				return ctx.Err()
			}
			pCtx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
			st, err := daemonctl.Status(pCtx, cfg)
			cancel()
			if err != nil || !st.Running {
				return nil
			}
			mygo.RunOnMain(func() {
				if g.awaitingExternalRestart(gen) {
					g.ConnectServerAsync()
				}
			})
			return kongrpc.ErrJobDone
		},
	})
}

func (g *Manager) awaitingExternalRestart(gen uint64) bool {
	return g.srv.Gen == gen && !g.host.IsAllowQuit() && !g.srv.Connected && !g.srv.Connecting && !g.srv.Ops.Stopping
}

func (g *Manager) ConnectServerAsync() {
	if !g.host.IsDesktopPlatform() {
		g.TriggerMobileAutoConnectIfNeeded()
		return
	}
	g.host.RecordDiag("server", "connect_requested", map[string]any{
		"was_connected":  g.srv.Connected,
		"lost":           g.srv.ConnLife.Lost,
		"stop_requested": g.srv.ConnLife.StopRequested,
	})
	g.srv.Gen++
	gen := g.srv.Gen
	g.srv.LastErrScope = serverErrScopeServer
	g.srv.Connecting = true
	g.BeginLocalConnectWait()
	g.srv.Ops.Refreshing = false
	g.srv.Ops.Busy = false
	g.srv.ConnLife.NetworkObserved = false
	g.srv.PrefsSync.SettingsQueued = g.srv.PrefsSync.SettingsQueued || g.srv.PrefsSync.SettingsInFlight != nil
	g.srv.PrefsSync.ClientQueued = g.srv.PrefsSync.ClientQueued || g.srv.PrefsSync.ClientInFlight != nil
	g.srv.PrefsSync.SettingsInFlight = nil
	g.srv.PrefsSync.ClientInFlight = nil
	g.srv.ConnLife.StopRequested = false
	g.srv.LastErr = ""
	if old := g.srv.Client; old != nil {
		g.srv.Client = nil
		g.SetActiveGateway(nil, "", "", "", 0)
		go old.Close(context.Background())
	} else {
		g.SetActiveGateway(nil, "", "", "", 0)
	}
	cfg := g.srv.Cfg
	label, remoteControl := g.prefs.Server.ClientLabel, g.prefs.Server.RemoteControl
	g.ApplyDesktopServerPolicy(&cfg)
	g.host.InvalidateAllWindows()
	g.host.SyncTrayMenu()

	go func() {
		// Allow enough budget for helper bundle staging, trial verification,
		// permanent launchd startup (up to 20s), and initial bootstrap on a
		// busy machine without aborting mid-activation into a rollback loop.
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		_, _, err := kongrpc.Connect(ctx, kongrpc.ClientOptions{
			Config:            cfg,
			ClientLabel:       label,
			RemoteControl:     remoteControl,
			AgentIndexDelta:   true,
			OmitMutationIndex: true,
			Bootstrap:         g.bootstrapInput,
			OnBootstrap: func(client *kongrpc.Client, boot kongrpc.BootstrapOutput) {
				g.host.PostHubUIUpdate(func() { g.onServerBootstrap(gen, client, boot) })
			},
			AutoStart:  true,
			ClientKind: "app",
			Actions:    []string{"open_settings", "open_main_window", "toggle_sidebar", kongproto.BrowserHostAction},
			OnFailure: func(f kongrpc.ClientFailure) {
				g.host.RecordControlFailure(LocalServerID, f)
			},
			OnFlood: g.recordFlood,
			OnPerform: func(ctx context.Context, action string, args json.RawMessage) (any, error) {
				return g.HandleClientPerformRequest(ctx, action, args)
			},
			OnEvent: func(ev kongrpc.SequencedEvent) {
				g.HandleGatewaySequencedEvent(gen, ev)
			},
			OnDisconnect: func(dErr error) {
				g.host.PostHubUIUpdate(func() {
					if g.srv.Gen != gen {
						return
					}
					g.onServerStreamDown(dErr)
				})
			},
			OnReconnect: func(bool) {
				g.host.PostHubUIUpdate(func() {
					if g.srv.Gen != gen {
						return
					}
					g.onServerStreamUp()
				})
			},
		})
		if err == nil {
			return
		}
		outdated := errors.Is(err, kongproto.ErrOutdatedServer)
		var outdatedStatus kongproto.ServerStatus
		if outdated {
			outdatedStatus, _ = daemonctl.Status(ctx, cfg)
		}
		g.host.PostHubUIUpdate(func() {
			if g.srv.Gen != gen {
				return
			}
			g.srv.Connecting = false
			g.srv.Connected = false
			g.srv.LastErr = err.Error()
			g.FinishLocalConnectWait(nil)
			g.host.RecordDiag("server", "connect_failed", map[string]any{"server_id": LocalServerID, "outdated": outdated})
			g.SuperviseLocalServer()
			if outdated {
				g.noteOutdatedServer(outdatedStatus)
			}
			g.host.InvalidateAllWindows()
			g.host.SyncTrayMenu()
		})
	}()
}

// onServerBootstrap takes the local server's state over from client: when it
// connects, and when its events stream came back without the events before it.
func (g *Manager) onServerBootstrap(gen uint64, client *kongrpc.Client, boot kongrpc.BootstrapOutput) {
	if g.srv.Gen != gen {
		go client.Close(context.Background())
		return
	}
	if g.srv.Client == client {
		g.onServerEventsLost(gen, boot)
		return
	}
	g.srv.Connecting = false
	g.srv.Outdated = false
	_, adopted, resumed, _ := client.Info()
	sameEpoch := SameKongdProcessEpoch(g.srv.Status, boot.ServerStatus)
	g.srv.Client = client
	g.SetActiveGateway(WrapKongdClient(client), LocalServerID, g.ConnectServerLabel(), "local", 0)
	g.srv.Connected = true
	g.srv.ConnLife.Lost = false
	g.StopLocalServerSupervisor()
	g.srv.ConnLife.Adopted = adopted
	g.srv.ConnLife.Resumed = resumed
	g.srv.ClientID = boot.ClientID
	g.ApplyBootstrapSnapshot(boot)
	g.AcceptServerStatus(boot.ServerStatus)
	g.srv.LastErr = ""
	g.FinishLocalConnectWait(client)
	g.host.NotifyRemoteDesktopNetworkOrHostReady("")
	g.host.RecordDiag("server", "connected", map[string]any{
		"server_id":   LocalServerID,
		"client_id":   boot.ClientID,
		"instance_id": boot.ServerStatus.InstanceID,
		"version":     boot.ServerStatus.Version,
		"adopted":     adopted,
		"resumed":     resumed,
	})
	g.ApplyServerState(boot.State)
	g.host.OnAgentServerConnected(g.ResolveBootstrapAgentIndex(boot, sameEpoch), sameEpoch)
	g.host.OnTerminalsServerConnected(boot.Terminals)
	if len(boot.Hosts) > 0 {
		g.ApplyHostsListOutput(kongproto.HostsListOutput{Hosts: boot.Hosts})
	} else if len(boot.MeshNodes) == 0 {
		g.SyncRemoteHostsFromLocalServer()
	}
	g.host.RefreshCreationStatus()
	if resolved, err := daemonctl.ResolveConfig(daemonctl.Config{StateDir: g.srv.Cfg.StateDir}); err == nil {
		go func() {
			if err := prefs.DefaultConfigMetaRegistry.WriteSnapshot(resolved.StateDir); err != nil {
				g.host.RecordDiag("config", "metadata_snapshot_failed", map[string]any{"error": err.Error()})
			}
		}()
	}
	g.PollServerStatus(gen)
	g.FlushServerEdits()
	g.profileSync().FlushPending()
	g.host.OnGatewayConnectedFlush()
	g.host.InvalidateAllWindows()
	g.host.SyncTrayMenu()
}

// HandleGatewayClientEvent routes an incoming gateway event only while cli
// remains the active kongrpc client, avoiding g.srv.Gen races on fast switches.
func (g *Manager) HandleGatewayClientEvent(cli *kongrpc.Client, ev kongrpc.SequencedEvent) {
	if g == nil || cli == nil {
		return
	}
	g.host.PostHubUIUpdate(func() {
		if g.ActiveKongdClient() != cli {
			return
		}
		g.handleGatewaySequencedEventOnMain(ev)
	})
}

func (g *Manager) HandleGatewaySequencedEvent(gen uint64, ev kongrpc.SequencedEvent) {
	g.host.PostHubUIUpdate(func() {
		if g.srv.Gen != gen {
			return
		}
		g.handleGatewaySequencedEventOnMain(ev)
	})
}

func (g *Manager) handleGatewaySequencedEventOnMain(ev kongrpc.SequencedEvent) {
	// Route peer-forwarded mesh events (`ev.NodeID != ""`) to the matching
	// peer node state over this single ingress connection.
	evSID := g.EventServerID(ev.NodeID)
	if evSID != LocalServerID {
		g.HandleMeshNodeEvent(evSID, ev)
		return
	}
	if ev.Type == "remote_command" {
		var cmd kongproto.ClientCommand
		if json.Unmarshal(ev.Data, &cmd) == nil {
			g.HandleServerCommand(cmd)
		}
		return
	}
	if ev.Type == "server_stopping" {
		g.HandleGatewayStoppingEvent(g.srv.Gen, ev.Data)
		return
	}
	if ev.Type == "server_presence_changed" {
		g.HandleGatewayPresenceEvent(ev.Data)
		return
	}
	if ev.Type == "server_settings_changed" || ev.Type == "network_changed" || ev.Type == "client_changed" {
		g.RefreshServerStatus()
		if ev.Type == "network_changed" {
			g.NotifyNetworkPathChanged()
		}
	}
	needRedraw := true
	switch ev.Type {
	case "agent_index_changed", "agent_index_delta", "agent_session_event", "agent_session_events_batch", "agent_title_event", "provider_binary_changed", "provider_status_changed", "kong_cli_changed", "agent_experimental_changed", "agent_archive_policy_changed", "agent_scheduled_tasks_changed", "agent_bots_changed", "agent_bot_notice", "agent_bot_device_call", "agent_bot_screen", "agent_room_changed", "agent_issue_changed", "agent_flow_changed", "agent_flow_shelf_changed", "agent_flow_notice", "worktree_setup_changed", "worktree_settings_changed":
		needRedraw = g.host.HandleAgentServerEvent(ev.Type, ev.Data)
	case "terminal_index_changed", "terminal_event":
		g.host.HandleTerminalServerEvent(ev.Type, ev.Data)
	case "creation_changed":
		g.host.HandleCreationEvent(ev.Data)
	case "device_state_changed":
		g.host.HandleDeviceStateChangedEvent(LocalServerID, ev.Data)
	case "mesh_profile_changed":
		var mp kongproto.MeshProfile
		if json.Unmarshal(ev.Data, &mp) == nil {
			g.host.ApplyServerMeshProfileLive(mp)
		}
	case "node_config_changed":
		var nc kongproto.NodeConfig
		if json.Unmarshal(ev.Data, &nc) == nil {
			g.StoreNodeConfig(ev.NodeID, nc)
			if g.EventServerID(ev.NodeID) == LocalServerID {
				g.profileSync().NoteServerNodeConfig(LocalServerID, nc)
				ApplyLocalNodeConfigToPrefs(g.prefs, nc)
				if g.host.IsDesktopPlatform() {
					g.host.ApplyLocalNodeOnboarding(nc)
				}
			} else {
				g.profileSync().NoteServerNodeConfig(g.EventServerID(ev.NodeID), nc)
			}
		}
	case "node_card_changed":
		// The server this app talks to says what its computer can do now, such
		// as that macOS no longer lets it open the files of other computers.
		// Chats there say so at once instead of after the next status.
		var card kongproto.NodeCard
		if json.Unmarshal(ev.Data, &card) == nil && g.EventServerID(ev.NodeID) == LocalServerID {
			g.ApplyDeviceNodeCard(LocalServerID, card)
		}
	case "mesh_nodes_changed":
		var list kongrpc.MeshNodesListOutput
		if json.Unmarshal(ev.Data, &list) == nil {
			g.ApplyMeshNodesSnapshot(list.Nodes)
		}
	case "draft_changed":
		g.host.HandleServerDraftChangedEvent(LocalServerID, ev.Data)
	case "session_overlay_updated":
		g.HandleServerOverlayUpdatedEvent(LocalServerID, ev.Data)
	case "hosts_changed":
		var out kongproto.HostsListOutput
		if len(ev.Data) > 0 && json.Unmarshal(ev.Data, &out) == nil && (out.Hash != "" || len(out.Hosts) > 0) {
			g.ApplyHostsListOutput(out)
		} else {
			g.SyncRemoteHostsFromLocalServer()
		}
	case kongproto.DevicesChangedEvent:
		var out kongproto.DevicesListOutput
		if json.Unmarshal(ev.Data, &out) == nil && out.Self != "" {
			g.ApplyDevicesChanged(out)
		} else {
			g.RefreshDevicesAsync()
		}
		g.SyncRemoteHostsFromLocalServer()
	case kongproto.DevicesJoinedEvent:
		var entry kongproto.DeviceEntry
		if json.Unmarshal(ev.Data, &entry) == nil && entry.Valid() {
			g.host.NoteDeviceJoined(LocalServerID, entry)
		}
		g.RefreshDevicesAsync()
	case kongproto.DevicesAsksEvent:
		var asks kongproto.DevicesAsks
		if json.Unmarshal(ev.Data, &asks) == nil {
			g.host.ApplyDevicesAsks(LocalServerID, asks)
		}
	case "usage_settings_changed":
		var st kongproto.UsageSettings
		if json.Unmarshal(ev.Data, &st) == nil {
			g.host.ApplyUsageSettingsEvent(LocalServerID, st)
		}
	case "account_rate_limits_updated":
		var lim kongproto.ProviderAccountLimits
		if json.Unmarshal(ev.Data, &lim) == nil {
			g.host.ApplyUsageRateLimitsEvent(LocalServerID, lim)
		}
	case "client_joined", "client_left":
		g.RefreshServerStatus()
	}
	if needRedraw {
		g.host.InvalidateAllWindows()
	}
	if ev.Type != "agent_session_event" && ev.Type != "agent_session_events_batch" && ev.Type != "terminal_event" {
		g.host.SyncTrayMenu()
	}
}

func (g *Manager) HandleGatewayStoppingEvent(gen uint64, data json.RawMessage) {
	var stopEv kongproto.ServerStoppingEvent
	_ = json.Unmarshal(data, &stopEv)
	if !g.host.IsDesktopPlatform() {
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
		g.rt.Mu.Lock()
		g.rt.IngressPresence = HostPresenceView{
			State:      state,
			Reason:     strings.TrimSpace(stopEv.Reason),
			LastSeenMs: changedMs,
			Dormant:    kongproto.IsDormantPresenceState(state),
		}
		g.rt.SwitchErr = ""
		g.rt.Mu.Unlock()
		g.srv.StatusSeq++
		g.stopStatusPoll()
		g.srv.Connected = false
		g.srv.Connecting = state == kongproto.NodePresenceRestarting
		g.srv.ConnLife.Lost = false
		g.srv.LastErr = ""
		g.srv.Status.Running = false
		g.srv.Status.ClientCount = 0
		g.srv.Status.PID = 0
		// A restarting computer hands this session to its next server
		// process: what is on screen stays and resumes with the events
		// stream. Should the session not survive, the reset fetches it all.
		if state != kongproto.NodePresenceRestarting {
			g.host.OnAgentServerDisconnected()
			g.host.OnTerminalsServerDisconnected()
		}
		g.host.InvalidateAllWindows()
		return
	}
	externalStop := !g.srv.Ops.Stopping && !g.srv.ConnLife.StopRequested
	g.srv.StatusSeq++
	g.stopStatusPoll()
	g.srv.Ops.Refreshing = false
	g.srv.ConnLife.StopRequested = true
	g.StopLocalServerSupervisor()
	g.srv.Connected = false
	g.srv.ConnLife.Lost = false
	g.srv.Status.Running = false
	g.srv.Status.ClientCount = 0
	g.srv.Status.PID = 0
	g.host.OnAgentServerDisconnected()
	g.host.OnTerminalsServerDisconnected()
	if externalStop && !g.host.IsAllowQuit() {
		g.ScheduleExternalServerRestartProbes(gen)
	}
	g.host.InvalidateAllWindows()
	g.host.SyncTrayMenu()
}

func (g *Manager) HandleGatewayPresenceEvent(data json.RawMessage) {
	if g.host.IsDesktopPlatform() {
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
	g.rt.Mu.Lock()
	g.rt.IngressPresence = HostPresenceView{
		State:      presEv.State,
		Reason:     strings.TrimSpace(presEv.Reason),
		LastSeenMs: changedMs,
		Dormant:    kongproto.IsDormantPresenceState(presEv.State),
	}
	g.rt.SwitchErr = ""
	g.rt.Mu.Unlock()
	g.host.InvalidateAllWindows()
}

func SameKongdProcessEpoch(prev, next kongproto.ServerStatus) bool {
	if prev.InstanceID != "" || next.InstanceID != "" {
		return prev.InstanceID != "" && prev.InstanceID == next.InstanceID
	}
	return prev.PID > 0 && prev.PID == next.PID && !prev.StartedAt.IsZero() && prev.StartedAt.Equal(next.StartedAt)
}

// recoverAfterUIUpdateDrop forces a clean index + open-session rehydrate if the
// main-thread UI freeze ever overflowed uiDispatch.queue and dropped older frames.
func (g *Manager) RecoverAfterUIUpdateDrop(dropped uint64) {
	attached := g.host.AttachedSessionIDs()
	if g == nil || (!g.srv.Connected && len(attached) == 0) {
		return
	}
	g.host.RecordDiag("session", "ui_dispatch_drop_recover", map[string]any{
		"dropped":  dropped,
		"attached": len(attached),
	})
	if g.srv.Connected {
		g.ResyncAgentIndexAsync(LocalServerID)
	}
	g.rt.Mu.RLock()
	remoteIDs := make([]string, 0, len(g.rt.Nodes))
	for id, node := range g.rt.Nodes {
		if node != nil && node.Connected && !node.Summary.IsIngress {
			remoteIDs = append(remoteIDs, id)
		}
	}
	g.rt.Mu.RUnlock()
	for _, rid := range remoteIDs {
		g.ResyncAgentIndexAsync(rid)
	}
	for _, sid := range attached {
		sv := g.host.EnsureSessionCore(sid)
		sv.Hydration.NeedsHydrate = true
		sv.Hydration.AttachSeq++
		if !sv.Hydration.AttachInFlight {
			g.host.AttachSession(sid, true)
		}
	}
}

// noteOutdatedServer hands a server this app cannot connect to (one from
// before this protocol) to the update policy, from its status page st: it
// restarts on its own when idle and asks first when it has running work.
// The supervisor keeps reconnecting, so st stays fresh until it is replaced.
func (g *Manager) noteOutdatedServer(st kongproto.ServerStatus) {
	g.srv.Outdated = true
	g.srv.LastErr = g.host.Msg().ServerUpdatePendingDetail()
	g.srv.Status.Running = st.Running
	g.srv.Status.PID = st.PID
	g.srv.Status.Version = st.Version
	g.srv.Status.ServerDomain = st.ServerDomain
	g.srv.Status.ActiveTurns = st.ActiveTurns
	g.srv.Status.ScreenViewers = st.ScreenViewers
	g.srv.Status.ControlLeases = st.ControlLeases
	g.host.NoteServerUpdateStatus(st.ServerDomain)
}

func (g *Manager) RestartServerAsync() {
	g.srv.Ops.RestartRequested = true
	g.StopServerAsync()
}

// RunningSessionCount counts the busy sessions this computer holds, and those of
// other computers that work in a folder of this one.
func (g *Manager) RunningSessionCount() int {
	n := 0
	for _, s := range g.host.IndexSessions() {
		if sid, _ := pathfmt.SplitServerEntityID(s.ID); sid != LocalServerID {
			folder, _ := pathfmt.SplitServerEntityID(s.ProjectID)
			if s.ProjectHost == "" || folder != LocalServerID {
				continue
			}
		}
		if agentproto.SessionHasActiveWork(s) || s.PinnedByService {
			n++
		}
	}
	return n
}

// LocalServerActiveTurns returns the number of sessions that a local Kong
// Server stop/restart would interrupt: running turns, background work, and
// sessions pinned by an unmanaged service in the provider process tree.
// Detached session services survive the restart and do not block it.
func (g *Manager) LocalServerActiveTurns() int {
	return max(g.RunningSessionCount(), g.srv.Status.ActiveTurns)
}

// syncLocalServerActiveTurnsFromIndex reconciles the cached ServerStatus
// ActiveTurns snapshot with the live local session index after post-bootstrap
// local session updates, preventing completed turns from staying latched.
func (g *Manager) SyncLocalServerActiveTurnsFromIndex() {
	if !g.host.IsAgentIndexLoaded() {
		return
	}
	g.srv.Status.ActiveTurns = g.RunningSessionCount()
}

// serverStopDetail warns how many live sessions the stop will interrupt.
func (g *Manager) ServerStopDetail() string {
	tx := g.host.Msg()
	if n := g.srv.Status.ScreenViewers; n > 0 {
		return tx.ServerStopDetailSharing(n)
	}
	if n := g.srv.Status.ControlLeases; n > 0 {
		return tx.ServerStopDetailSharing(n)
	}
	if n := g.LocalServerActiveTurns(); n > 0 {
		return tx.ServerStopDetailActive(n)
	}
	return tx.ServerStopDetail()
}

func (g *Manager) ConfirmStopServer() {
	tx := g.host.Msg()
	g.RefreshServerStatus()
	g.host.ConfirmServerAction(tx.ServerStopTitle(), g.ServerStopDetail(), tx.ServerStopConfirm(), g.StopServerAsync)
}

func (g *Manager) ConfirmRestartServer() {
	tx := g.host.Msg()
	g.RefreshServerStatus()
	g.host.ConfirmServerAction(tx.ServerRestartTitle(), g.ServerStopDetail(), tx.ServerRestartConfirm(), g.RestartServerAsync)
}

func (g *Manager) RunServerMain(fn func()) {
	if g.host.IsRuntimeReady() {
		mygo.RunOnMain(fn)
	} else {
		fn()
	}
}

func (g *Manager) OpenServerExternalURL(rawURL string) error {
	return g.host.OpenExternalURL(rawURL)
}
