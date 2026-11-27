package main

import (
	"context"
	"encoding/json"
	"github.com/egoist/mygo/ui"
	"github.com/skip2/go-qrcode"
	"kong/internal/agentsvc"
	"kong/internal/kongd"
	"kong/internal/kongd/p2p"
	"strings"
	"sync"
	"time"
)

// handleRemoteDeviceSettingsEvent keeps cached remote device settings fresh on
// live server push events without polling.
func (a *app) handleRemoteDeviceSettingsEvent(serverID string, ev kongd.SequencedEvent) bool {
	if a.settings.remoteDevices == nil {
		return false
	}
	st := a.settings.remoteDevices[serverID]
	if st == nil {
		return false
	}
	switch ev.Type {
	case "server_settings_changed", "network_changed":
		if st.srvConn.statusLoaded {
			a.refreshRemoteDeviceStatusAsync(serverID, true)
		}
		return true
	case "pairing_changed", "paired_client_changed":
		var pEv struct {
			PairedClient kongd.PairedClientSummary `json:"paired_client"`
		}
		if json.Unmarshal(ev.Data, &pEv) == nil && pEv.PairedClient.ID != "" &&
			a.server.pairModal.pairOpen && a.server.pairModal.pairTargetServerID == serverID &&
			strings.TrimSpace(pEv.PairedClient.ICloudPeerID) == "" &&
			!strings.EqualFold(strings.TrimSpace(pEv.PairedClient.Label), "iCloud Mesh") {
			lbl := strings.TrimSpace(pEv.PairedClient.Label)
			if lbl == "" {
				lbl = pEv.PairedClient.ID
			}
			a.server.pairModal.pairedConfirmClient = lbl
		}
		if st.srvConn.pairedLoaded {
			a.refreshRemoteDevicePairedClientsAsync(serverID, true)
		}
		return true
	case "provider_binary_changed":
		var bin agentsvc.CodexBinaryState
		if json.Unmarshal(ev.Data, &bin) == nil && bin.Driver != "" {
			switch agentsvc.NormalizeEngine(bin.Driver) {
			case agentsvc.EngineCodex:
				a.applyRemoteCodexBinaryState(serverID, st, bin)
			case agentsvc.EngineAntigravity:
				a.applyRemoteAntigravityBinaryState(serverID, st, bin)
			default:
				if st.extKongBins.extCLIs == nil {
					st.extKongBins.extCLIs = make(map[string]agentsvc.CodexBinaryState)
				}
				st.extKongBins.extCLIs[bin.Driver] = bin
				st.extKongBins.extCLILoaded = true
				a.mirrorRemoteExternalCLIBinary(serverID, bin)
			}
			return true
		}
	case "extensions_changed":
		var snap kongd.PluginCatalogOutput
		if json.Unmarshal(ev.Data, &snap) == nil {
			st.extCatalogState.extensions = snap.Extensions
			if len(snap.Catalog) > 0 {
				st.extCatalogState.extCatalog = snap.Catalog
			}
			st.extCatalogState.extLoaded = true
			if st.extCatalogState.extDoctorPluginID != "" {
				stillInstalled := false
				for _, ext := range st.extCatalogState.extensions {
					if ext.Record.ID == st.extCatalogState.extDoctorPluginID {
						stillInstalled = true
						break
					}
				}
				if !stillInstalled {
					st.extCatalogState.extDoctorPluginID = ""
					st.extCatalogState.extDoctorHealthy = false
					st.extCatalogState.extDoctorChecks = nil
				}
			}
			return true
		}
	case "node_config_changed":
		var nc kongd.NodeConfig
		if json.Unmarshal(ev.Data, &nc) == nil {
			a.storeNodeConfig(serverID, nc)
			return true
		}
	case "mesh_profile_changed":
		var mp kongd.MeshProfile
		if json.Unmarshal(ev.Data, &mp) == nil {
			a.applyServerMeshProfileLive(mp)
			return true
		}
	}
	return false
}

// --- Disconnect-Risk Safety Guard for Remote Server Mutations ---

func (a *app) remoteActiveTransportForGuard(serverID string) string {
	conn, ok := a.remoteConnSnapshot(serverID)
	if !ok || !conn.connected {
		return ""
	}
	return a.hostTransportKind(conn.record, conn)
}

func (a *app) remoteSettingDisconnectRisk(serverID string, cur, next kongd.ServerSettings) (risky bool, transport string) {
	tk := a.remoteActiveTransportForGuard(serverID)
	switch tk {
	case "lan", "tcp", "https":
		if cur.LANEnabled && !next.LANEnabled {
			return true, tk
		}
	case "p2p":
		if cur.P2PEnabled && !next.P2PEnabled {
			return true, tk
		}
	case "tailscale":
		curTS := cur.TailscaleEnabled && cur.TailscaleMode != "off"
		nextTS := next.TailscaleEnabled && next.TailscaleMode != "off"
		if (curTS && !nextTS) || (cur.Serve && !next.Serve) {
			return true, tk
		}
	case "relay":
		if strings.TrimSpace(cur.RelayURL) != "" && strings.TrimSpace(next.RelayURL) == "" {
			return true, tk
		}
	}
	return false, ""
}

func (a *app) confirmRemoteDisconnectAction(serverID, transport string, customDetail string, apply func()) {
	tx := a.msg()
	devLabel := a.serverLabel(serverID)
	detail := customDetail
	if detail == "" {
		detail = tx.SettingsRemoteDisconnectGuardDetail(devLabel, transportBadgeText(tx, transport))
	}
	a.server.confirmModal.confirmTitle = tx.SettingsRemoteDisconnectGuardTitle(devLabel)
	a.server.confirmModal.confirmDetail = detail
	a.server.confirmModal.confirmLabel = tx.SettingsRemoteDisconnectGuardConfirm()
	a.server.confirmModal.confirmAction = apply
	a.server.confirmModal.confirmOpen = true
	a.invalidateAllWindows()
}

func (a *app) applyRemoteServerSettings(serverID string, next kongd.ServerSettings, confirmed bool) {
	st := a.remoteDeviceSettings(serverID)
	if st == nil {
		return
	}
	if !confirmed {
		if risky, tk := a.remoteSettingDisconnectRisk(serverID, st.status.Settings, next); risky {
			// Revert draft visually until confirmed; confirm callback re-applies.
			st.formState.draft = st.status.Settings
			a.confirmRemoteDisconnectAction(serverID, tk, "", func() {
				st.formState.draft = next
				a.applyRemoteServerSettings(serverID, next, true)
			})
			return
		}
	}
	if !a.hasControlBackendFor(serverID) {
		st.lastErr = a.msg().SidebarNotConnected()
		st.formState.lastErrScope = serverErrScopeServer
		a.invalidateAllWindows()
		return
	}
	st.formState.draft = next
	if next.Equal(st.status.Settings) {
		st.formState.settingsDirty = false
		return
	}
	submitted := next
	submitted.IrohRelays = append([]kongd.CustomIrohRelay(nil), next.IrohRelays...)
	st.formState.busy = true
	st.lastErr = ""
	st.formState.settingsInFlight = &submitted
	gen := a.serverGenFor(serverID)
	a.invalidateAllWindows()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		var updated kongd.ServerStatus
		_, err := a.callServerNode(ctx, serverID, "management.settings.update", submitted, &updated)
		a.runServerMain(func() {
			if a.serverGenFor(serverID) != gen {
				st.formState.busy = false
				st.formState.settingsInFlight = nil
				return
			}
			st.formState.busy = false
			st.formState.settingsInFlight = nil
			if err != nil {
				st.lastErr = err.Error()
				st.formState.lastErrScope = serverErrScopeTailscale
				st.formState.draft = st.status.Settings
			} else {
				a.acceptRemoteDeviceStatus(serverID, updated)
				st.formState.settingsDirty = false
				st.formState.draft = updated.Settings
				st.formState.draftReady = true
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) remoteServerSubmitTailnetSignIn(serverID, normHost, normTags, normControl, authKey string) {
	st := a.remoteDeviceSettings(serverID)
	if st == nil || !a.hasControlBackendFor(serverID) || st.formState.busy {
		return
	}
	next := st.formState.draft
	next.TailscaleEnabled = true
	next.TailscaleMode = "tsnet"
	next.Serve = true
	next.Hostname = normHost
	next.AdvertiseTags = normTags
	next.ControlURL = normControl
	next.AuthKey = authKey
	if normTags != "" {
		next.RestrictAccount = false
		next.AllowTailnetMembers = true
	} else if !next.AllowTailnetMembers {
		next.RestrictAccount = true
		next.AllowTailnetMembers = false
	}
	persistedDraft := next
	persistedDraft.AuthKey = ""
	st.formState.draft = persistedDraft
	st.formState.settingsDirty = false
	st.formState.busy = true
	st.formState.signingIn = true
	st.formState.pendingAuthURL = ""
	st.lastErr = ""
	st.formState.lastErrScope = serverErrScopeTailscale
	gen := a.serverGenFor(serverID)
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var updated kongd.ServerStatus
		_, err := a.callServerNode(ctx, serverID, "management.settings.update", next, &updated)
		var authURL string
		if err == nil {
			if authKey != "" {
				for i := 0; i < 20 && !updated.Network.SignedIn && ctx.Err() == nil; i++ {
					time.Sleep(150 * time.Millisecond)
					var polled kongd.ServerStatus
					if _, pErr := a.callServerNode(ctx, serverID, "management.status", nil, &polled); pErr == nil {
						updated = polled
					}
				}
			} else if !updated.Network.SignedIn {
				var loginOut struct {
					URL string `json:"url"`
				}
				_, err = a.callServerNode(ctx, serverID, "management.network.login", nil, &loginOut)
				authURL = loginOut.URL
				if err == nil && authURL != "" {
					_ = a.openServerExternalURL(authURL)
				}
				var polled kongd.ServerStatus
				if _, sErr := a.callServerNode(ctx, serverID, "management.status", nil, &polled); sErr == nil {
					updated = polled
				}
			}
		}
		a.runServerMain(func() {
			if a.serverGenFor(serverID) != gen {
				st.formState.busy = false
				return
			}
			st.formState.busy = false
			if err != nil {
				st.formState.signingIn = false
				st.lastErr = err.Error()
				st.formState.lastErrScope = serverErrScopeTailscale
			} else {
				a.acceptRemoteDeviceStatus(serverID, updated)
				if authURL != "" && !st.status.Network.SignedIn {
					st.formState.pendingAuthURL = authURL
				}
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) remoteServerCancelTailscaleLogin(serverID string) {
	st := a.remoteDeviceSettings(serverID)
	if st == nil {
		return
	}
	st.formState.signingIn = false
	st.formState.pendingAuthURL = ""
	st.lastErr = ""
	st.formState.lastErrScope = serverErrScopeTailscale
	if !a.hasControlBackendFor(serverID) {
		a.invalidateAllWindows()
		return
	}
	gen := a.serverGenFor(serverID)
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := a.callServerNode(ctx, serverID, "management.network.logout", nil, nil)
		var latest kongd.ServerStatus
		_, stErr := a.callServerNode(ctx, serverID, "management.status", nil, &latest)
		a.runServerMain(func() {
			if a.serverGenFor(serverID) != gen {
				return
			}
			if err != nil {
				st.lastErr = err.Error()
				st.formState.lastErrScope = serverErrScopeTailscale
			} else if stErr == nil {
				a.acceptRemoteDeviceStatus(serverID, latest)
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) remoteServerLogoutTailscale(serverID string, confirmed bool) {
	st := a.remoteDeviceSettings(serverID)
	if st == nil || !a.hasControlBackendFor(serverID) || st.formState.busy {
		return
	}
	if !confirmed {
		if tk := a.remoteActiveTransportForGuard(serverID); tk == "tailscale" {
			a.confirmRemoteDisconnectAction(serverID, tk, "", func() {
				a.remoteServerLogoutTailscale(serverID, true)
			})
			return
		}
	}
	st.formState.busy = true
	st.formState.signingOut = true
	st.lastErr = ""
	st.formState.lastErrScope = serverErrScopeTailscale
	gen := a.serverGenFor(serverID)
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_, err := a.callServerNode(ctx, serverID, "management.network.logout", nil, nil)
		var latest kongd.ServerStatus
		_, stErr := a.callServerNode(ctx, serverID, "management.status", nil, &latest)
		a.runServerMain(func() {
			if a.serverGenFor(serverID) != gen {
				return
			}
			st.formState.busy = false
			st.formState.signingOut = false
			if err != nil {
				st.lastErr = err.Error()
				st.formState.lastErrScope = serverErrScopeTailscale
			} else if stErr == nil {
				a.acceptRemoteDeviceStatus(serverID, latest)
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) remoteServerCreatePairing(serverID string) {
	st := a.remoteDeviceSettings(serverID)
	if st == nil || !a.hasControlBackendFor(serverID) || st.formState.busy {
		return
	}
	st.formState.busy = true
	st.lastErr = ""
	st.formState.lastErrScope = serverErrScopeServer
	gen := a.serverGenFor(serverID)
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var pair kongd.PairingInfo
		_, err := a.callServerNode(ctx, serverID, "management.pairing.create", nil, &pair)
		var bitmap *ui.Bitmap
		if err == nil {
			if code, qErr := qrcode.New(pair.Code, qrcode.Medium); qErr == nil {
				bitmap = ui.NewBitmap(code.Image(448))
			} else {
				err = qErr
			}
		}
		a.runServerMain(func() {
			if a.serverGenFor(serverID) != gen {
				st.formState.busy = false
				return
			}
			st.formState.busy = false
			if err != nil {
				st.lastErr = err.Error()
				st.formState.lastErrScope = serverErrScopeServer
				a.invalidateAllWindows()
				return
			}
			a.stopPairCountdownLocked()
			a.server.pairModal.pairTargetServerID = serverID
			a.server.pairModal.pairing = pair
			a.server.pairModal.qr = bitmap
			a.server.pairModal.pairedConfirmClient = ""
			a.server.pairModal.pairOpen = true
			a.startPairCountdownLocked(pair.ExpiresAt)
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) remoteServerRevokePairedClient(serverID, pairedID string, confirmed bool) {
	st := a.remoteDeviceSettings(serverID)
	if st == nil || !a.hasControlBackendFor(serverID) || st.formState.busy {
		return
	}
	isSelf := st.status.You != nil && strings.TrimSpace(st.status.You.PairedClientID) == strings.TrimSpace(pairedID)
	if isSelf && !confirmed {
		tx := a.msg()
		a.confirmRemoteDisconnectAction(serverID, "", tx.SettingsRemoteRevokeSelfDetail(a.serverLabel(serverID)), func() {
			a.remoteServerRevokePairedClient(serverID, pairedID, true)
		})
		return
	}
	st.formState.busy = true
	st.lastErr = ""
	gen := a.serverGenFor(serverID)
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var out struct {
			Revoked bool                        `json:"revoked"`
			Clients []kongd.PairedClientSummary `json:"clients"`
		}
		_, err := a.callServerNode(ctx, serverID, "management.pairing.revoke", map[string]string{"id": pairedID}, &out)
		a.runServerMain(func() {
			if a.serverGenFor(serverID) != gen {
				st.formState.busy = false
				return
			}
			st.formState.busy = false
			if err != nil {
				st.lastErr = err.Error()
				st.formState.lastErrScope = serverErrScopeServer
			} else {
				st.srvConn.pairedClients = out.Clients
				st.srvConn.pairedLoaded = true
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) remoteServerSetDevicePermissions(serverID, clientID string, view, control bool) {
	st := a.remoteDeviceSettings(serverID)
	if st == nil || !a.hasControlBackendFor(serverID) || st.formState.busy {
		return
	}
	st.formState.busy = true
	st.lastErr = ""
	gen := a.serverGenFor(serverID)
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := a.callServerNode(ctx, serverID, "remotehost.device.set_permissions", map[string]any{
			"client_id":            clientID,
			"host_screen_view":     view,
			"host_desktop_control": control,
		}, nil)
		var listOut struct {
			Clients []kongd.PairedClientSummary `json:"clients"`
		}
		var listErr error
		if err == nil {
			_, listErr = a.callServerNode(ctx, serverID, "management.pairing.list", nil, &listOut)
		}
		a.runServerMain(func() {
			if a.serverGenFor(serverID) != gen {
				st.formState.busy = false
				return
			}
			st.formState.busy = false
			if err != nil {
				st.lastErr = err.Error()
				st.formState.lastErrScope = serverErrScopeServer
			} else if listErr == nil {
				st.srvConn.pairedClients = listOut.Clients
				st.srvConn.pairedLoaded = true
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) remoteServerConfigureUnlock(serverID string, cfg kongd.RemoteHostUnlockConfig) {
	st := a.remoteDeviceSettings(serverID)
	if st == nil || !a.hasControlBackendFor(serverID) || st.extCatalogState.remoteHostBusy {
		return
	}
	st.extCatalogState.remoteHostBusy = true
	st.srvConn.remoteHostErr = ""
	gen := a.serverGenFor(serverID)
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var status kongd.RemoteHostStatus
		_, err := a.callServerNode(ctx, serverID, "remotehost.unlock.configure", cfg, &status)
		a.runServerMain(func() {
			if a.serverGenFor(serverID) != gen {
				st.extCatalogState.remoteHostBusy = false
				return
			}
			st.extCatalogState.remoteHostBusy = false
			if err != nil {
				st.srvConn.remoteHostErr = err.Error()
			} else {
				st.remoteHost = status
				st.srvConn.remoteHostLoaded = true
			}
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) remoteServerStopAllSharing(serverID string) {
	st := a.remoteDeviceSettings(serverID)
	if st == nil || !a.hasControlBackendFor(serverID) {
		return
	}
	st.extCatalogState.remoteHostBusy = true
	st.srvConn.remoteHostErr = ""
	gen := a.serverGenFor(serverID)
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := a.callServerNode(ctx, serverID, "remotehost.stop_all", map[string]any{}, nil)
		a.runServerMain(func() {
			if a.serverGenFor(serverID) != gen {
				st.extCatalogState.remoteHostBusy = false
				return
			}
			st.extCatalogState.remoteHostBusy = false
			if err != nil {
				st.srvConn.remoteHostErr = err.Error()
			}
			a.refreshRemoteDeviceHostStatusAsync(serverID, true)
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) remoteServerProbeP2P(serverID string) {
	st := a.remoteDeviceSettings(serverID)
	if st == nil || !a.hasControlBackendFor(serverID) || st.p2pProbing {
		return
	}
	st.p2pProbing = true
	gen := a.serverGenFor(serverID)
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var res p2p.ProbeResult
		_, err := a.callServerNode(ctx, serverID, "p2p.probe", kongd.P2PProbeInput{Force: true}, &res)
		a.runServerMain(func() {
			if a.serverGenFor(serverID) != gen {
				st.p2pProbing = false
				return
			}
			st.p2pProbing = false
			if err == nil {
				st.p2pProbe = res
			}
			a.invalidateAllWindows()
		})
	}()
}

// --- Remote Device Mutation Runner ---

func (a *app) fanOutDeviceMutationTimeout(serverIDs []string, timeout time.Duration, work func(ctx context.Context, serverID string) error) {
	if len(serverIDs) == 0 {
		return
	}
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	ids := append([]string(nil), serverIDs...)
	go func() {
		var wg sync.WaitGroup
		for _, sid := range ids {
			sid := sid
			wg.Add(1)
			go func() {
				defer wg.Done()
				ctx, cancel := context.WithTimeout(context.Background(), timeout)
				defer cancel()
				_ = work(ctx, sid)
			}()
		}
		wg.Wait()
	}()
}

func (a *app) applyRemoteCodexBinaryState(serverID string, st *remoteDeviceSettingsState, bin agentsvc.CodexBinaryState) {
	if st == nil || bin.Driver == "" {
		return
	}
	prev := st.codexAgyBins.codexBinary
	wasLoaded := st.codexAgyBins.codexBinaryLoaded
	st.codexAgyBins.codexBinary = bin
	st.codexAgyBins.codexBinaryLoaded = true
	if wasLoaded && ((bin.Phase == agentsvc.BinaryPhaseSucceeded && prev.Phase != agentsvc.BinaryPhaseSucceeded) ||
		(prev.RestartRequired && !bin.RestartRequired) ||
		bin.ExecutablePath != prev.ExecutablePath ||
		bin.InstalledVersion != prev.InstalledVersion) {
		a.refreshCodexStatusForServerAsync(serverID)
	}
}

func (a *app) applyRemoteAntigravityBinaryState(serverID string, st *remoteDeviceSettingsState, bin agentsvc.CodexBinaryState) {
	if st == nil || bin.Driver == "" {
		return
	}
	prev := st.codexAgyBins.agyBinary
	wasLoaded := st.codexAgyBins.agyBinaryLoaded
	st.codexAgyBins.agyBinary = bin
	st.codexAgyBins.agyBinaryLoaded = true
	if wasLoaded && ((bin.Phase == agentsvc.BinaryPhaseSucceeded && prev.Phase != agentsvc.BinaryPhaseSucceeded) ||
		bin.ExecutablePath != prev.ExecutablePath ||
		bin.InstalledVersion != prev.InstalledVersion) {
		a.refreshAntigravityStatusForServerAsync(serverID)
	}
}
