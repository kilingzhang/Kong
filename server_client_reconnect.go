package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/egoist/mygo"
	"kong/internal/client/prefs"
	"reflect"
	"strings"
	"time"

	"kong/internal/client/gateway"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
	"kong/internal/ui/kit"
)

func (a *app) reconnectLoop(gen uint64) {
	time.Sleep(time.Second)
	mygo.RunOnMain(func() {
		if a.server.gen != gen || a.server.connLife.stopRequested || a.allowQuit || a.server.connected || a.server.connecting {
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
				if a.server.gen != gen || a.server.connLife.stopRequested || a.allowQuit {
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
				a.setActiveGateway(gateway.WrapKongdClient(client), localServerID, a.localDeviceName(), "local", 0)
				a.server.connected = true
				a.server.connLife.lost = false
				a.stopLocalServerSupervisor()
				_, _, a.server.connLife.resumed, _ = client.Info()
				a.server.clientID = boot.ClientID
				a.applyBootstrapSnapshot(boot)
				a.acceptServerStatus(boot.ServerStatus)
				a.server.lastErr = ""
				a.finishLocalConnectWait(client)
				a.recordDiag("server", "reconnected", map[string]any{
					"server_id":   localServerID,
					"client_id":   boot.ClientID,
					"instance_id": boot.ServerStatus.InstanceID,
					"resumed":     a.server.connLife.resumed,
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
	if !kit.PlatformDesktop {
		return
	}
	autoUpdate := !force && a.server.domainUpd.updatePending
	a.server.gen++
	gen := a.server.gen
	a.server.lastErrScope = serverErrScopeServer
	a.server.connLife.stopRequested = true
	a.stopLocalServerSupervisor()
	a.server.connecting = false
	a.finishLocalConnectWait(nil)
	a.server.confirmModal.stopping = true
	a.server.connected = false
	a.server.connLife.lost = false
	a.server.connLife.networkObserved = false
	a.onAgentServerDisconnected()
	a.onTerminalServerDisconnected()
	cfg := a.server.cfg
	old := a.activeKongdClient()
	a.server.client = nil
	a.setActiveGateway(nil, "", "", "", 0)
	if old != nil {
		go old.Close(context.Background())
	}
	stopReason := kongproto.StopReasonStopping
	if a.server.confirmModal.restartRequested || autoUpdate || a.server.domainUpd.updateRestarting {
		stopReason = kongproto.StopReasonRestarting
	}
	a.invalidateAllWindows()
	a.syncTrayMenu()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		err := daemonctl.Stop(ctx, cfg, daemonctl.StopOptions{Force: force, Reason: stopReason})
		mygo.RunOnMain(func() {
			if a.server.gen != gen {
				return
			}
			a.server.confirmModal.stopping = false
			if err != nil {
				a.server.confirmModal.restartRequested = false
				// The update was armed for an idle server. A conflict means
				// work appeared between the status poll and the stop, so keep
				// the update pending and let the idle watcher try again.
				var apiErr *kongproto.APIError
				if autoUpdate && errors.As(err, &apiErr) && apiErr.Code == kongproto.ErrCodeConflict {
					a.server.connLife.stopRequested = false
					a.server.domainUpd.updateRestarting = false
					a.server.domainUpd.updateRestartAt = time.Time{}
					a.server.lastErr = ""
					a.connectServerAsync()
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
				if a.server.confirmModal.restartRequested {
					a.server.confirmModal.restartRequested = false
					a.connectServerAsync()
					return
				}
			}
			a.invalidateAllWindows()
			a.syncTrayMenu()
		})
	}()
}

// disconnectServerClient closes only the client's control/event connection.
// The background Kong server daemon intentionally keeps running in launchd.
func (a *app) disconnectServerClient() {
	a.server.gen++
	a.server.connLife.stopRequested = true
	a.stopLocalServerSupervisor()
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
	a.server.connLife.lost = false
}

func (a *app) clearActivityIfPresent(id string) {
	a.subsystems.notices.mu.Lock()
	_, exists := a.subsystems.notices.events[id]
	a.subsystems.notices.mu.Unlock()
	if exists {
		a.ClearActivity(id)
	}
}

func (a *app) observeTailscaleNotifications(wasObserved bool, prev, next kongproto.NetworkStatus, settings kongproto.ServerSettings) {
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

func (a *app) acceptServerStatus(st kongproto.ServerStatus) {
	if a.server.connLife.stopRequested && !a.server.connected {
		return
	}
	prevStatus := a.server.status
	prevNet := prevStatus.Network
	wasObserved := a.server.connLife.networkObserved
	a.server.connLife.networkObserved = true
	changed := !a.server.prefsSync.draftReady || !st.Settings.Equal(prevStatus.Settings)
	a.server.status = st
	if changed {
		a.adoptServerIrohRelaysIfPrefsEmpty(st.Settings)
		effCSV := meshconn.EffectiveIrohRelayDialCSV(st.Settings.IrohRelays, st.Settings.IrohRelayURL)
		meshconn.SetSharedIrohClientOptions(effCSV, st.Settings.IrohDisablePublicDiscovery, st.Settings.IrohDisableDefaultRelays)
	}
	if st.Network.SignedIn {
		a.server.tsSignIn.signingIn = false
		a.server.tsSignIn.signingOut = false
		a.server.tsSignIn.pendingAuthURL = ""
		a.server.tsSignIn.browserOpenFailed = false
	} else if !st.Settings.TailscaleEnabled || st.Network.State == "disabled" {
		if !a.server.confirmModal.busy {
			a.server.tsSignIn.signingIn = false
			a.server.tsSignIn.signingOut = false
			a.server.tsSignIn.pendingAuthURL = ""
			a.server.tsSignIn.browserOpenFailed = false
		}
	}
	a.observeTailscaleNotifications(wasObserved, prevNet, st.Network, st.Settings)
	if !a.server.confirmModal.busy && !a.server.prefsSync.settingsDirty && !a.server.prefsSync.settingsQueued && changed {
		a.server.prefsSync.draft = st.Settings
		a.server.prefsSync.draftReady = true
		a.server.tsSignIn.tagsInputErr = ""
	}
	for _, client := range st.Clients {
		if client.ID == a.server.clientID {
			a.server.prefsSync.clientSynced = prefs.ServerClientPreferences{ClientLabel: client.Label, RemoteControl: client.RemoteControl}
			a.server.prefsSync.clientSyncedKnown = true
			break
		}
	}
	a.syncRelaySelectionIfNeeded()
	a.syncPersonalIrohRelaysToServer()
	a.noteServerUpdateStatus(st)
}

func (a *app) pollServerStatus(gen uint64) {
	a.server.pollSeq++
	if !a.server.tsSignIn.signingIn && !a.server.tsSignIn.signingOut && !a.server.confirmModal.busy && a.server.lastErr == "" {
		// Healthy connected state relies on push events (server_settings_changed,
		// network_changed, client_joined/left/changed) and WS keepalive; avoid
		// periodic idle server.status RPC polling.
		return
	}
	seq := a.server.pollSeq
	time.AfterFunc(3*time.Second, func() {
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
	if client == nil || !a.server.connected || a.server.connLife.stopRequested || a.server.confirmModal.refreshing || a.server.confirmModal.busy {
		return
	}
	a.server.confirmModal.refreshing = true
	gen, seq := a.server.gen, a.server.statusSeq
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		st, err := client.GetStatus(ctx)
		mygo.RunOnMain(func() {
			if a.server.gen != gen {
				return
			}
			a.server.confirmModal.refreshing = false
			if a.server.statusSeq != seq {
				a.refreshServerStatus()
				return
			}
			prevStatus := a.server.status
			prevErr := a.server.lastErr
			prevErrScope := a.server.lastErrScope
			if err != nil {
				a.server.connLife.pollFailures++
				a.server.lastErrScope = serverErrScopeServer
				a.server.lastErr = err.Error()
				// A dead socket can stay half-open for a long time, so the
				// poll is what notices a vanished server. Recover instead of
				// waiting for an OnDisconnect that may never arrive.
				if a.server.connLife.pollFailures >= serverPollFailureLimit {
					a.recoverUnreachableServer(gen)
					return
				}
			} else {
				a.server.connLife.pollFailures = 0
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
	if a.server.gen != gen || a.server.connLife.stopRequested || a.server.confirmModal.stopping || a.allowQuit {
		return
	}
	a.recordDiag("server", "unreachable", map[string]any{"failures": a.server.connLife.pollFailures, "error": a.server.lastErr})
	a.server.connLife.pollFailures = 0
	a.server.connected = false
	a.server.connLife.lost = true
	a.server.status.Running = false
	a.server.status.ClientCount = 0
	a.onAgentServerDisconnected()
	a.onTerminalServerDisconnected()
	a.superviseLocalServer()
	a.connectServerAsync()
}

// stopLocalServerSupervisor cancels any pending disconnected fallback timer.
func (a *app) stopLocalServerSupervisor() {
	if a == nil || a.server.connLife.superviseTimer == nil {
		return
	}
	a.server.connLife.superviseTimer.Stop()
	a.server.connLife.superviseTimer = nil
}

// superviseLocalServer arms a disconnected fallback timer that keeps the local daemon
// alive when disconnected and the user did not stop the server. While connected,
// zero periodic timers run; OnDisconnect, connect failure, or unreachable recovery
// re-arms the supervisor on demand.
func (a *app) superviseLocalServer() {
	if !kit.PlatformDesktop || a == nil || a.allowQuit || a.server.connLife.stopRequested || a.server.confirmModal.stopping || a.server.connected {
		a.stopLocalServerSupervisor()
		return
	}
	if a.server.connLife.superviseTimer != nil {
		return
	}
	const interval = 5 * time.Second
	var timer *time.Timer
	timer = time.AfterFunc(interval, func() {
		mygo.RunOnMain(func() {
			if a.server.connLife.superviseTimer == timer {
				a.server.connLife.superviseTimer = nil
			}
			if !kit.PlatformDesktop || a.allowQuit || a.server.connLife.stopRequested || a.server.confirmModal.stopping || a.server.connected {
				return
			}
			if a.winLifecycle.runtimeReady && !a.server.connecting {
				a.connectServerAsync()
			}
			a.superviseLocalServer()
		})
	})
	a.server.connLife.superviseTimer = timer
}

func (a *app) runServerOperation(work func(context.Context, *kongrpc.Client) error) {
	client := a.activeKongdClient()
	if a.server.confirmModal.busy || client == nil {
		return
	}
	a.server.confirmModal.busy = true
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
			a.server.confirmModal.busy = false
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
	draft := a.server.prefsSync.draft
	if draft.Equal(a.server.status.Settings) {
		a.server.prefsSync.settingsDirty = false
		a.server.prefsSync.settingsQueued = false
		return
	}
	if pending := a.server.prefsSync.settingsInFlight; pending != nil && pending.Equal(draft) {
		return
	}
	a.server.prefsSync.settingsQueued = true
	a.flushServerEdits()
}

// flushServerEdits serializes deferred field commits with network operations.
// Each result is published only to the connection generation that submitted it.
func (a *app) flushServerEdits() {
	if a.server.confirmModal.busy || a.activeKongdClient() == nil || !a.server.connected || a.server.connecting || a.server.confirmModal.stopping {
		return
	}
	if a.server.prefsSync.settingsQueued {
		a.server.prefsSync.settingsQueued = false
		submitted := a.server.prefsSync.draft
		submitted.IrohRelays = append([]kongproto.CustomIrohRelay(nil), submitted.IrohRelays...)
		if submitted.Equal(a.server.status.Settings) {
			a.server.prefsSync.settingsDirty = false
			a.flushServerEdits()
			return
		}
		a.server.prefsSync.settingsInFlight = &submitted
		gen := a.server.gen
		a.runServerOperation(func(ctx context.Context, client *kongrpc.Client) error {
			st, err := client.UpdateSettings(ctx, submitted)
			mygo.RunOnMain(func() {
				if a.server.gen != gen {
					return
				}
				a.server.prefsSync.settingsInFlight = nil
				if err == nil {
					a.acceptServerStatus(st)
					if a.server.prefsSync.draft.Equal(submitted) {
						a.server.prefsSync.settingsDirty = false
						a.server.prefsSync.draft = st.Settings
						a.server.prefsSync.draftReady = true
					}
				}
			})
			return err
		})
		return
	}
	if a.server.prefsSync.clientQueued {
		a.server.prefsSync.clientQueued = false
		submitted := a.prefs.Server
		if a.server.prefsSync.clientSyncedKnown && submitted == a.server.prefsSync.clientSynced {
			return
		}
		a.server.prefsSync.clientInFlight = &submitted
		gen := a.server.gen
		a.runServerOperation(func(ctx context.Context, client *kongrpc.Client) error {
			st, err := client.UpdateClientPreferences(ctx, submitted.ClientLabel, submitted.RemoteControl)
			mygo.RunOnMain(func() {
				if a.server.gen != gen {
					return
				}
				a.server.prefsSync.clientInFlight = nil
				if err == nil {
					a.acceptServerStatus(st)
				}
			})
			return err
		})
	}
}

func (a *app) executeServerCommand(cmd kongproto.ClientCommand) error {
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

func (a *app) handleServerCommand(cmd kongproto.ClientCommand) {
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

// applyServerState is retained as a no-op while in-flight gateway_client.go edits settle.
func (a *app) applyServerState(_ kongproto.StateSnapshot) {}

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
	if a.server.p2pDiag.p2pProbing || !a.server.connected || cli == nil {
		return
	}
	a.server.p2pDiag.p2pProbing = true
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		res, err := cli.ProbeP2P(ctx, true)
		cancel()
		mygo.RunOnMain(func() {
			a.server.p2pDiag.p2pProbing = false
			if err == nil {
				a.server.p2pDiag.p2pProbe = res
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

func (a *app) hostTransportDialer(rec kongproto.HostRecord, ep string) func(context.Context) (meshconn.P2PDialResult, error) {
	dir := strings.TrimSpace(a.server.cfg.StateDir)
	if dir == "" {
		dir = strings.TrimSpace(clientDataDir())
	}
	return gateway.HostTransportDialer(dir, rec, ep)
}
