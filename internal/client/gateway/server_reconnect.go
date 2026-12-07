package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/egoist/mygo"
	"kong/internal/client/prefs"
	"reflect"
	"slices"
	"strings"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
)

func (g *Manager) ReconnectLoop(gen uint64) {
	time.Sleep(time.Second)
	mygo.RunOnMain(func() {
		if g.srv.Gen != gen || g.srv.ConnLife.StopRequested || g.host.IsAllowQuit() || g.srv.Connected || g.srv.Connecting {
			return
		}
		client := g.ActiveKongdClient()
		if client == nil {
			g.ConnectServerAsync()
			return
		}
		g.srv.Connecting = true
		g.BeginLocalConnectWait()
		g.host.InvalidateAllWindows()
		g.host.SyncTrayMenu()
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
			defer cancel()
			boot, err := client.Reconnect(ctx)
			mygo.RunOnMain(func() {
				if g.srv.Gen != gen || g.srv.ConnLife.StopRequested || g.host.IsAllowQuit() {
					if g.srv.Gen == gen {
						g.srv.Connecting = false
						g.FinishLocalConnectWait(nil)
					}
					return
				}
				g.srv.Connecting = false
				if err != nil {
					g.ConnectServerAsync()
					return
				}
				sameEpoch := SameKongdProcessEpoch(g.srv.Status, boot.ServerStatus)
				g.srv.Client = client
				g.SetActiveGateway(WrapKongdClient(client), LocalServerID, g.ConnectServerLabel(), "local", 0)
				g.srv.Connected = true
				g.srv.ConnLife.Lost = false
				g.StopLocalServerSupervisor()
				_, _, g.srv.ConnLife.Resumed, _ = client.Info()
				g.srv.ClientID = boot.ClientID
				g.ApplyBootstrapSnapshot(boot)
				g.AcceptServerStatus(boot.ServerStatus)
				g.srv.LastErr = ""
				g.FinishLocalConnectWait(client)
				g.host.RecordDiag("server", "reconnected", map[string]any{
					"server_id":   LocalServerID,
					"client_id":   boot.ClientID,
					"instance_id": boot.ServerStatus.InstanceID,
					"resumed":     g.srv.ConnLife.Resumed,
				})
				g.ApplyServerState(boot.State)
				g.host.OnAgentServerConnected(g.ResolveBootstrapAgentIndex(boot), sameEpoch)
				g.host.OnTerminalsServerConnected(boot.Terminals)
				if len(boot.Hosts) > 0 {
					g.ApplyHostsListOutput(kongproto.HostsListOutput{Hosts: boot.Hosts})
				} else if len(boot.MeshNodes) == 0 {
					g.SyncRemoteHostsFromLocalServer()
				}
				g.PollServerStatus(gen)
				g.FlushServerEdits()
				g.profileSync().FlushPending()
				g.host.OnGatewayConnectedFlush()
				g.host.InvalidateAllWindows()
				g.host.SyncTrayMenu()
			})
		}()
	})
}

func (g *Manager) StopServerAsync() {
	g.StopServerAsyncWithForce(true)
}

// stopServerAsyncWithForce drives server.stop. Automatic restarts pass false
// so a share or an active turn that started after the client's last status
// poll still wins; explicit user actions pass true because the user already
// confirmed the interruption.
func (g *Manager) StopServerAsyncWithForce(force bool) {
	if !g.host.IsDesktopPlatform() {
		return
	}
	autoUpdate := !force && g.host.IsServerUpdatePending()
	g.srv.Gen++
	gen := g.srv.Gen
	g.srv.LastErrScope = serverErrScopeServer
	g.srv.ConnLife.StopRequested = true
	g.StopLocalServerSupervisor()
	g.srv.Connecting = false
	g.FinishLocalConnectWait(nil)
	g.srv.Ops.Stopping = true
	g.srv.Connected = false
	g.srv.ConnLife.Lost = false
	g.srv.ConnLife.NetworkObserved = false
	g.host.OnAgentServerDisconnected()
	g.host.OnTerminalsServerDisconnected()
	cfg := g.srv.Cfg
	old := g.ActiveKongdClient()
	g.srv.Client = nil
	g.SetActiveGateway(nil, "", "", "", 0)
	if old != nil {
		go old.Close(context.Background())
	}
	stopReason := kongproto.StopReasonStopping
	if g.srv.Ops.RestartRequested || autoUpdate || g.host.IsServerUpdateRestarting() {
		stopReason = kongproto.StopReasonRestarting
	}
	g.host.InvalidateAllWindows()
	g.host.SyncTrayMenu()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err := daemonctl.Stop(ctx, cfg, daemonctl.StopOptions{Force: force, Reason: stopReason})
		mygo.RunOnMain(func() {
			if g.srv.Gen != gen {
				return
			}
			g.srv.Ops.Stopping = false
			if err != nil {
				g.srv.Ops.RestartRequested = false
				// The update was armed for an idle server. A conflict means
				// work appeared between the status poll and the stop, so keep
				// the update pending and let the idle watcher try again.
				var apiErr *kongproto.APIError
				if autoUpdate && errors.As(err, &apiErr) && apiErr.Code == kongproto.ErrCodeConflict {
					g.srv.ConnLife.StopRequested = false
					g.host.ResetServerUpdateRestarting()
					g.srv.LastErr = ""
					g.ConnectServerAsync()
					g.host.InvalidateAllWindows()
					g.host.SyncTrayMenu()
					return
				}
			}
			if err == nil {
				g.srv.Connected = false
				g.srv.Status.Running = false
				g.srv.Status.PID = 0
				g.srv.Status.InstanceID = ""
				g.srv.Status.ClientCount = 0
			}
			if err != nil {
				g.srv.LastErr = err.Error()
			} else {
				g.srv.LastErr = ""
				if g.srv.Ops.RestartRequested {
					g.srv.Ops.RestartRequested = false
					g.ConnectServerAsync()
					return
				}
			}
			g.host.InvalidateAllWindows()
			g.host.SyncTrayMenu()
		})
	}()
}

// disconnectServerClient closes only the client's control/event connection.
// The background Kong server daemon intentionally keeps running in launchd.
func (g *Manager) DisconnectServerClient() {
	g.srv.Gen++
	g.srv.ConnLife.StopRequested = true
	g.StopLocalServerSupervisor()
	g.srv.Connecting = false
	g.host.StopPairCountdownLocked()
	g.FinishLocalConnectWait(nil)
	client := g.ActiveKongdClient()
	g.srv.Client = nil
	g.SetActiveGateway(nil, "", "", "", 0)
	if client != nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		client.Close(ctx)
		cancel()
	}
	g.srv.Connected = false
	g.srv.ConnLife.Lost = false
}

func (g *Manager) ObserveTailscaleNotifications(wasObserved bool, prev, next kongproto.NetworkStatus, settings kongproto.ServerSettings) {
	tx := g.host.Msg()
	enabled := settings.TailscaleEnabled && settings.TailscaleMode != "off"

	if enabled && next.State == "signed-out" {
		if g.prefs.Notifications.TailscaleSignIn && (!wasObserved && next.AuthURL != "" || (wasObserved && prev.State != "signed-out")) {
			g.host.HandleActivity("tailscale-signin", tx.NotifTailscaleSignIn(), tx.TailscaleNotSignedIn(), "blocked")
		}
	} else {
		g.host.ClearActivityIfPresent("tailscale-signin")
	}

	if enabled && next.NeedsMachineAuth {
		if g.prefs.Notifications.TailscaleApproval && (!wasObserved || !prev.NeedsMachineAuth) {
			body := next.DNSName
			if body == "" {
				body = settings.Hostname
			}
			g.host.HandleActivity("tailscale-approval", tx.NotifTailscaleApproval(), body, "blocked")
		}
	} else {
		g.host.ClearActivityIfPresent("tailscale-approval")
	}

	if enabled && next.Error != "" {
		if g.prefs.Notifications.TailscaleFailures && (!wasObserved || next.Error != prev.Error) {
			g.host.HandleActivity("tailscale-failure", tx.NotifTailscaleFailures(), next.Error, "error")
		}
	} else {
		g.host.ClearActivityIfPresent("tailscale-failure")
	}
}

func (g *Manager) AcceptServerStatus(st kongproto.ServerStatus) {
	if g.srv.ConnLife.StopRequested && !g.srv.Connected {
		return
	}
	prevStatus := g.srv.Status
	prevNet := prevStatus.Network
	wasObserved := g.srv.ConnLife.NetworkObserved
	g.srv.ConnLife.NetworkObserved = true
	changed := !g.srv.PrefsSync.DraftReady || !st.Settings.Equal(prevStatus.Settings)
	displayChanged := !strings.EqualFold(strings.TrimSpace(prevStatus.HostID), strings.TrimSpace(st.HostID)) ||
		strings.TrimSpace(prevStatus.HostLabel) != strings.TrimSpace(st.HostLabel) ||
		strings.TrimSpace(prevStatus.Settings.Hostname) != strings.TrimSpace(st.Settings.Hostname) ||
		serverStatusNodeCardName(prevStatus.NodeCard) != serverStatusNodeCardName(st.NodeCard)
	routeNetChanged := !slices.Equal(prevNet.SubnetRoutes, st.Network.SubnetRoutes) ||
		strings.TrimSpace(prevNet.DNSName) != strings.TrimSpace(st.Network.DNSName) ||
		strings.TrimSpace(prevNet.Address) != strings.TrimSpace(st.Network.Address)
	g.srv.Status = st
	if routeNetChanged {
		g.rt.Mu.Lock()
		for _, node := range g.rt.Nodes {
			if node == nil {
				continue
			}
			for i := range node.Routes {
				node.Routes[i].Transport = ClassifyEndpointTransportWithNetwork(node.Routes[i].Endpoint, st.Network)
				node.Routes[i].SubnetRouted = EndpointUsesTailnetSubnet(node.Routes[i].Endpoint, st.Network)
			}
		}
		g.rt.Mu.Unlock()
		if !displayChanged {
			g.BumpStateRev()
		}
		if g.host != nil {
			g.host.InvalidateAllWindows()
		}
	}
	if displayChanged {
		if g.host != nil && !g.host.IsDesktopPlatform() {
			if lbl := hostDisplayName(st.HostLabel, st.Settings.Hostname); lbl != "" {
				g.rt.Mu.Lock()
				if g.rt.ActiveGatewayID == "" || strings.EqualFold(strings.TrimSpace(g.rt.ActiveGatewayID), LocalServerID) {
					g.rt.ActiveGatewayLabel = lbl
				}
				g.rt.Mu.Unlock()
			}
		}
		g.BumpStateRev()
	}
	if changed {
		g.host.AdoptServerIrohRelaysIfPrefsEmpty(st.Settings)
		effCSV, disableDefaults := meshconn.IrohRelayDialConfig(
			st.Settings.IrohRelays, st.Settings.IrohRelayURL, st.Settings.IrohFixedRelayURL, st.Settings.IrohDisableDefaultRelays)
		meshconn.SetSharedIrohClientOptions(effCSV, st.Settings.IrohDisablePublicDiscovery, disableDefaults)
	}
	g.host.SyncTailscaleStatus(st, g.srv.Ops.Busy)
	g.ObserveTailscaleNotifications(wasObserved, prevNet, st.Network, st.Settings)
	if !g.srv.Ops.Busy && !g.srv.PrefsSync.SettingsDirty && !g.srv.PrefsSync.SettingsQueued && changed {
		g.srv.PrefsSync.Draft = st.Settings
		g.srv.PrefsSync.DraftReady = true
		if g.prefs != nil {
			g.prefs.Network.IrohFixedRelayURL = strings.TrimSpace(st.Settings.IrohFixedRelayURL)
		}
	}
	for _, client := range st.Clients {
		if client.ID == g.srv.ClientID {
			g.srv.PrefsSync.ClientSynced = prefs.ServerClientPreferences{ClientLabel: client.Label, RemoteControl: client.RemoteControl}
			g.srv.PrefsSync.ClientSyncedKnown = true
			break
		}
	}
	g.host.SyncPersonalIrohRelaysToServer()
	g.host.NoteServerUpdateStatus(st.ServerDomain)
}

func (g *Manager) PollServerStatus(gen uint64) {
	g.srv.PollSeq++
	if !g.host.IsTailscaleBusy() && !g.srv.Ops.Busy && g.srv.LastErr == "" {
		// Healthy connected state relies on push events (server_settings_changed,
		// network_changed, client_joined/left/changed) and WS keepalive; avoid
		// periodic idle server.status RPC polling.
		return
	}
	seq := g.srv.PollSeq
	time.AfterFunc(3*time.Second, func() {
		mygo.RunOnMain(func() {
			if g.srv.Gen != gen || g.srv.PollSeq != seq || !g.srv.Connected || g.host.IsAllowQuit() {
				return
			}
			g.RefreshServerStatus()
			g.PollServerStatus(gen)
		})
	})
}

func (g *Manager) RefreshServerStatus() {
	client := g.ActiveKongdClient()
	if client == nil || !g.srv.Connected || g.srv.ConnLife.StopRequested || g.srv.Ops.Refreshing || g.srv.Ops.Busy {
		return
	}
	g.srv.Ops.Refreshing = true
	gen, seq := g.srv.Gen, g.srv.StatusSeq
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		st, err := client.GetStatus(ctx)
		mygo.RunOnMain(func() {
			if g.srv.Gen != gen {
				return
			}
			g.srv.Ops.Refreshing = false
			if g.srv.StatusSeq != seq {
				g.RefreshServerStatus()
				return
			}
			prevStatus := g.srv.Status
			prevErr := g.srv.LastErr
			prevErrScope := g.srv.LastErrScope
			if err != nil {
				g.srv.ConnLife.PollFailures++
				g.srv.LastErrScope = serverErrScopeServer
				g.srv.LastErr = err.Error()
				// A dead socket can stay half-open for a long time, so the
				// poll is what notices a vanished server. Recover instead of
				// waiting for an OnDisconnect that may never arrive.
				if g.srv.ConnLife.PollFailures >= serverPollFailureLimit {
					g.RecoverUnreachableServer(gen)
					return
				}
			} else {
				g.srv.ConnLife.PollFailures = 0
				if g.srv.LastErrScope == serverErrScopeServer {
					g.srv.LastErr = ""
					g.srv.LastErrScope = ""
				}
				g.AcceptServerStatus(st)
			}
			if g.srv.LastErr != prevErr || g.srv.LastErrScope != prevErrScope || !reflect.DeepEqual(g.srv.Status, prevStatus) {
				g.host.InvalidateAllWindows()
				g.host.SyncTrayMenu()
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
func (g *Manager) RecoverUnreachableServer(gen uint64) {
	if g.srv.Gen != gen || g.srv.ConnLife.StopRequested || g.srv.Ops.Stopping || g.host.IsAllowQuit() {
		return
	}
	g.host.RecordDiag("server", "unreachable", map[string]any{"failures": g.srv.ConnLife.PollFailures, "error": g.srv.LastErr})
	g.srv.ConnLife.PollFailures = 0
	g.srv.Connected = false
	g.srv.ConnLife.Lost = true
	g.srv.Status.Running = false
	g.srv.Status.ClientCount = 0
	g.host.OnAgentServerDisconnected()
	g.host.OnTerminalsServerDisconnected()
	g.SuperviseLocalServer()
	g.ConnectServerAsync()
}

// stopLocalServerSupervisor cancels any pending disconnected fallback timer.
func (g *Manager) StopLocalServerSupervisor() {
	if g == nil || g.srv.ConnLife.SuperviseTimer == nil {
		return
	}
	g.srv.ConnLife.SuperviseTimer.Stop()
	g.srv.ConnLife.SuperviseTimer = nil
}

// superviseLocalServer arms a disconnected fallback timer that keeps the local daemon
// alive when disconnected and the user did not stop the server. While connected,
// zero periodic timers run; OnDisconnect, connect failure, or unreachable recovery
// re-arms the supervisor on demand.
func (g *Manager) SuperviseLocalServer() {
	if !g.host.IsDesktopPlatform() || g == nil || g.host.IsAllowQuit() || g.srv.ConnLife.StopRequested || g.srv.Ops.Stopping || g.srv.Connected {
		g.StopLocalServerSupervisor()
		return
	}
	if g.srv.ConnLife.SuperviseTimer != nil {
		return
	}
	const interval = 5 * time.Second
	var timer *time.Timer
	timer = time.AfterFunc(interval, func() {
		mygo.RunOnMain(func() {
			if g.srv.ConnLife.SuperviseTimer == timer {
				g.srv.ConnLife.SuperviseTimer = nil
			}
			if !g.host.IsDesktopPlatform() || g.host.IsAllowQuit() || g.srv.ConnLife.StopRequested || g.srv.Ops.Stopping || g.srv.Connected {
				return
			}
			if g.host.IsRuntimeReady() && !g.srv.Connecting {
				g.ConnectServerAsync()
			}
			g.SuperviseLocalServer()
		})
	})
	g.srv.ConnLife.SuperviseTimer = timer
}

func (g *Manager) RunServerOperation(work func(context.Context, *kongrpc.Client) error) {
	client := g.ActiveKongdClient()
	if g.srv.Ops.Busy || client == nil {
		return
	}
	g.srv.Ops.Busy = true
	g.srv.StatusSeq++
	g.srv.LastErr = ""
	gen := g.srv.Gen
	g.host.InvalidateAllWindows()
	g.host.SyncTrayMenu()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		err := work(ctx, client)
		mygo.RunOnMain(func() {
			if g.srv.Gen != gen {
				return
			}
			g.srv.Ops.Busy = false
			if err != nil {
				g.srv.LastErr = err.Error()
			}
			g.FlushServerEdits()
			g.RefreshServerStatus()
			g.host.SyncTrayMenu()
			g.host.InvalidateAllWindows()
			g.host.SyncTrayMenu()
		})
	}()
}

func (g *Manager) ApplyServerSettings() {
	g.srv.LastErrScope = serverErrScopeTailscale
	draft := g.srv.PrefsSync.Draft
	if draft.Equal(g.srv.Status.Settings) {
		g.srv.PrefsSync.SettingsDirty = false
		g.srv.PrefsSync.SettingsQueued = false
		return
	}
	if pending := g.srv.PrefsSync.SettingsInFlight; pending != nil && pending.Equal(draft) {
		return
	}
	g.srv.PrefsSync.SettingsQueued = true
	g.FlushServerEdits()
}

// flushServerEdits serializes deferred field commits with network operations.
// Each result is published only to the connection generation that submitted it.
func (g *Manager) FlushServerEdits() {
	if g.srv.Ops.Busy || g.ActiveKongdClient() == nil || !g.srv.Connected || g.srv.Connecting || g.srv.Ops.Stopping {
		return
	}
	if g.srv.PrefsSync.SettingsQueued {
		g.srv.PrefsSync.SettingsQueued = false
		submitted := g.srv.PrefsSync.Draft
		submitted.IrohRelays = append([]kongproto.CustomIrohRelay(nil), submitted.IrohRelays...)
		if submitted.Equal(g.srv.Status.Settings) {
			g.srv.PrefsSync.SettingsDirty = false
			g.FlushServerEdits()
			return
		}
		g.srv.PrefsSync.SettingsInFlight = &submitted
		gen := g.srv.Gen
		g.RunServerOperation(func(ctx context.Context, client *kongrpc.Client) error {
			st, err := client.UpdateSettings(ctx, submitted)
			mygo.RunOnMain(func() {
				if g.srv.Gen != gen {
					return
				}
				g.srv.PrefsSync.SettingsInFlight = nil
				if err == nil {
					g.AcceptServerStatus(st)
					if g.srv.PrefsSync.Draft.Equal(submitted) {
						g.srv.PrefsSync.SettingsDirty = false
						g.srv.PrefsSync.Draft = st.Settings
						g.srv.PrefsSync.DraftReady = true
					}
				}
			})
			return err
		})
		return
	}
	if g.srv.PrefsSync.ClientQueued {
		g.srv.PrefsSync.ClientQueued = false
		submitted := g.prefs.Server
		if g.srv.PrefsSync.ClientSyncedKnown && submitted == g.srv.PrefsSync.ClientSynced {
			return
		}
		g.srv.PrefsSync.ClientInFlight = &submitted
		gen := g.srv.Gen
		g.RunServerOperation(func(ctx context.Context, client *kongrpc.Client) error {
			st, err := client.UpdateClientPreferences(ctx, submitted.ClientLabel, submitted.RemoteControl)
			mygo.RunOnMain(func() {
				if g.srv.Gen != gen {
					return
				}
				g.srv.PrefsSync.ClientInFlight = nil
				if err == nil {
					g.AcceptServerStatus(st)
				}
			})
			return err
		})
	}
}

func (g *Manager) ExecuteServerCommand(cmd kongproto.ClientCommand) error {
	if !g.prefs.Server.RemoteControl {
		return errors.New("Remote Control is disabled")
	}
	if cmd.Argument != "" && cmd.Action != "workspace.navigate" {
		return errors.New("Unexpected command argument")
	}
	switch cmd.Action {
	case "app.show":
		g.host.OpenMainWindow()
	case "settings.show":
		g.host.ClearBackgrounded()
		g.host.UpdateDockVisibility()
		g.host.OpenSettings()
	case "sidebar.toggle":
		g.host.ToggleSidebar()
	case "workspace.navigate":
		if err := g.host.SetWorkspaceSection(cmd.Argument); err != nil {
			return err
		}
	default:
		return fmt.Errorf("Unsupported client action: %s", cmd.Action)
	}
	g.host.InvalidateAllWindows()
	return nil
}

func (g *Manager) HandleServerCommand(cmd kongproto.ClientCommand) {
	if cmd.TargetID != g.srv.ClientID {
		return
	}
	err := g.ExecuteServerCommand(cmd)
	client := g.ActiveKongdClient()
	if client == nil {
		return
	}
	gen := g.srv.Gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		ackErr := client.AckCommand(ctx, cmd.ID, err)
		if ackErr != nil {
			mygo.RunOnMain(func() {
				if g.srv.Gen == gen {
					g.srv.LastErr = ackErr.Error()
					g.host.InvalidateAllWindows()
				}
			})
		}
	}()
}

// applyServerState is retained as a no-op while in-flight gateway_client.go edits settle.
func (g *Manager) ApplyServerState(_ kongproto.StateSnapshot) {}

// handleClientPerformRequest handles trusted local reverse RPC on the UI thread.
func (g *Manager) HandleClientPerformRequest(ctx context.Context, action string, args json.RawMessage) (any, error) {
	type result struct {
		value any
		err   error
	}
	done := make(chan result, 1)
	mygo.RunOnMain(func() {
		switch action {
		case "open_settings":
			g.host.ClearBackgrounded()
			g.host.UpdateDockVisibility()
			g.host.OpenSettings()
			done <- result{value: map[string]any{"opened": "settings"}}
		case "open_main_window":
			g.host.OpenMainWindow()
			done <- result{value: map[string]any{"opened": "main"}}
		case "toggle_sidebar":
			collapsed := g.host.ToggleSidebar()
			done <- result{value: map[string]any{"collapsed": collapsed}}
		case "relaunch_app":
			// Answer before quitting so the installer sees the acknowledgement,
			// then relaunch into the bundle that replaced this one on disk.
			done <- result{value: map[string]any{"relaunching": true}}
			time.AfterFunc(300*time.Millisecond, func() {
				mygo.RunOnMain(func() { g.host.RelaunchForInstall() })
			})
		case kongproto.BrowserHostAction:
			var req kongproto.BrowserHostRequest
			if err := json.Unmarshal(args, &req); err != nil {
				done <- result{err: err}
				return
			}
			state, err := g.host.HostBrowserPage(req)
			done <- result{value: state, err: err}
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

func (g *Manager) HostTransportDialer(rec kongproto.HostRecord, ep string) func(context.Context) (meshconn.P2PDialResult, error) {
	dir := strings.TrimSpace(g.srv.Cfg.StateDir)
	if dir == "" {
		dir = strings.TrimSpace(ClientDataDir())
	}
	return HostTransportDialer(dir, rec, ep)
}
