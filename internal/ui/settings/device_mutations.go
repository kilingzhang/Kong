package settings

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/skip2/go-qrcode"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/p2p"
	"kong/internal/ui/kit"
)

// HandleRemoteDeviceSettingsEvent keeps cached remote device settings fresh on
// live server push events without polling.
func (s *Controller) HandleRemoteDeviceSettingsEvent(serverID string, ev kongrpc.SequencedEvent) bool {
	switch ev.Type {
	case "worktree_settings_changed":
		var ws agentproto.WorktreeSettings
		if json.Unmarshal(ev.Data, &ws) == nil {
			s.host.ApplyRemoteWorktreeSettings(serverID, ws)
			return true
		}
		return false
	case "agent_archive_policy_changed":
		s.InvalidateArchiveCache()
		return true
	}
	if s.RemoteDevices == nil {
		return false
	}
	st := s.RemoteDevices[serverID]
	if st == nil {
		return false
	}
	gw := s.host.GWMgr()
	switch ev.Type {
	case "server_settings_changed", "network_changed":
		if st.SrvConn.StatusLoaded {
			s.RefreshRemoteDeviceStatusAsync(serverID, true)
		}
		return true
	case "paired_device_connections_changed":
		if st.SrvConn.PairedLoaded || st.SrvConn.PairedLoading {
			s.RefreshRemoteDevicePairedClientsAsync(serverID, true)
		}
		return false
	case "pairing_changed", "paired_client_changed":
		var pEv struct {
			PairedClient kongproto.PairedClientSummary `json:"paired_client"`
		}
		if json.Unmarshal(ev.Data, &pEv) == nil && pEv.PairedClient.ID != "" &&
			strings.TrimSpace(pEv.PairedClient.ICloudPeerID) == "" &&
			!strings.EqualFold(strings.TrimSpace(pEv.PairedClient.Label), "iCloud Mesh") {
			lbl := kit.FirstDisplayHostLabelOr(s.host.Msg().DevicesPairedUnnamedMobile(), pEv.PairedClient.Label)
			s.host.NotePairedClientConnected(serverID, lbl)
		}
		if st.SrvConn.PairedLoaded {
			s.RefreshRemoteDevicePairedClientsAsync(serverID, true)
		}
		return true
	case "provider_binary_changed":
		var bin agentproto.ProviderBinaryState
		if json.Unmarshal(ev.Data, &bin) == nil && bin.Driver != "" {
			switch agentproto.NormalizeEngine(bin.Driver) {
			case agentproto.EngineCodex:
				s.ApplyRemoteCodexBinaryState(serverID, st, bin)
			case agentproto.EngineAntigravity:
				s.ApplyRemoteAntigravityBinaryState(serverID, st, bin)
			default:
				if st.ExtKongBins.ExtCLIs == nil {
					st.ExtKongBins.ExtCLIs = make(map[string]agentproto.ProviderBinaryState)
				}
				st.ExtKongBins.ExtCLIs[bin.Driver] = bin
				st.ExtKongBins.ExtCLILoaded = true
				s.MirrorRemoteExternalCLIBinary(serverID, bin)
			}
			return true
		}
	case "extensions_changed":
		var snap kongrpc.PluginCatalogOutput
		if json.Unmarshal(ev.Data, &snap) == nil {
			st.ExtCatalogState.Extensions = snap.Extensions
			if len(snap.Catalog) > 0 {
				st.ExtCatalogState.ExtCatalog = snap.Catalog
			}
			st.ExtCatalogState.ExtLoaded = true
			if st.ExtCatalogState.ExtDoctorPluginID != "" {
				stillInstalled := false
				for _, ext := range st.ExtCatalogState.Extensions {
					if ext.Record.ID == st.ExtCatalogState.ExtDoctorPluginID {
						stillInstalled = true
						break
					}
				}
				if !stillInstalled {
					st.ExtCatalogState.ExtDoctorPluginID = ""
					st.ExtCatalogState.ExtDoctorHealthy = false
					st.ExtCatalogState.ExtDoctorChecks = nil
				}
			}
			return true
		}
	case "node_config_changed":
		var nc kongproto.NodeConfig
		if json.Unmarshal(ev.Data, &nc) == nil {
			if gw != nil {
				gw.StoreNodeConfig(serverID, nc)
			}
			return true
		}
	case "kong_cli_changed":
		var cli agentproto.KongCLICommandState
		if json.Unmarshal(ev.Data, &cli) == nil {
			st.ExtKongBins.KongCLI = cli
			st.ExtKongBins.KongCLILoaded = true
			st.ExtKongBins.KongCLILoading = false
			st.ExtKongBins.KongCLIReqBusy = false
			st.ExtKongBins.KongCLIErrFallback = ""
			return true
		}
	case "agent_experimental_changed":
		return true
	case "mesh_profile_changed":
		var mp kongproto.MeshProfile
		if json.Unmarshal(ev.Data, &mp) == nil {
			s.host.ApplyServerMeshProfileLive(mp)
			return true
		}
	}
	return false
}

// --- Disconnect-Risk Safety Guard for Remote Server Mutations ---

func (s *Controller) remoteActiveTransportForGuard(serverID string) string {
	gw := s.host.GWMgr()
	if gw == nil {
		return ""
	}
	conn, ok := gw.RemoteConnSnapshot(serverID)
	if !ok || !conn.Connected {
		return ""
	}
	return gw.HostTransportKind(conn.Record, conn)
}

func (s *Controller) remoteSettingDisconnectRisk(serverID string, cur, next kongproto.ServerSettings) (risky bool, transport string) {
	tk := s.remoteActiveTransportForGuard(serverID)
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

func (s *Controller) confirmRemoteDisconnectAction(serverID, transport string, customDetail string, apply func()) {
	tx := s.host.Msg()
	devLabel := s.SettingsTargetLabel(tx, serverID)
	detail := customDetail
	if detail == "" {
		detail = tx.SettingsRemoteDisconnectGuardDetail(devLabel, kit.TransportBadgeText(tx, transport))
	}
	s.host.OpenDeviceConfirmModal(tx.SettingsRemoteDisconnectGuardTitle(devLabel), detail, tx.SettingsRemoteDisconnectGuardConfirm(), apply)
}

func (s *Controller) ApplyRemoteServerSettings(serverID string, next kongproto.ServerSettings, confirmed bool) {
	gw := s.host.GWMgr()
	st := s.RemoteDeviceSettings(serverID)
	if st == nil {
		return
	}
	if !confirmed {
		if risky, tk := s.remoteSettingDisconnectRisk(serverID, st.Status.Settings, next); risky {
			// Revert draft visually until confirmed; confirm callback re-applies.
			st.FormState.Draft = st.Status.Settings
			s.confirmRemoteDisconnectAction(serverID, tk, "", func() {
				st.FormState.Draft = next
				s.ApplyRemoteServerSettings(serverID, next, true)
			})
			return
		}
	}
	if gw == nil || !gw.HasControlBackendFor(serverID) {
		st.LastErr = s.host.Msg().SidebarNotConnected()
		st.FormState.LastErrScope = kit.ServerErrScopeServer
		s.host.InvalidateAllWindows()
		return
	}
	st.FormState.Draft = next
	if next.Equal(st.Status.Settings) {
		st.FormState.SettingsDirty = false
		return
	}
	submitted := next
	submitted.IrohRelays = append([]kongproto.CustomIrohRelay(nil), next.IrohRelays...)
	st.FormState.Busy = true
	st.LastErr = ""
	st.FormState.SettingsInFlight = &submitted
	gen := gw.ServerGenFor(serverID)
	s.host.InvalidateAllWindows()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		var updated kongproto.ServerStatus
		_, err := gw.CallServerNode(ctx, serverID, "management.settings.update", submitted, &updated)
		gw.RunServerMain(func() {
			if gw.ServerGenFor(serverID) != gen {
				st.FormState.Busy = false
				st.FormState.SettingsInFlight = nil
				return
			}
			st.FormState.Busy = false
			st.FormState.SettingsInFlight = nil
			if err != nil {
				st.LastErr = err.Error()
				st.FormState.LastErrScope = kit.ServerErrScopeTailscale
				st.FormState.Draft = st.Status.Settings
			} else {
				s.AcceptRemoteDeviceStatus(serverID, updated)
				st.FormState.SettingsDirty = false
				st.FormState.Draft = updated.Settings
				st.FormState.DraftReady = true
			}
			s.host.InvalidateAllWindows()
		})
	}()
}

func (s *Controller) RemoteServerSubmitTailnetSignIn(serverID, normHost, normTags, normControl, authKey string) {
	gw := s.host.GWMgr()
	st := s.RemoteDeviceSettings(serverID)
	if gw == nil || st == nil || !gw.HasControlBackendFor(serverID) || st.FormState.Busy {
		return
	}
	next := st.FormState.Draft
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
	st.FormState.Draft = persistedDraft
	st.FormState.SettingsDirty = false
	st.FormState.Busy = true
	st.FormState.SigningIn = true
	st.FormState.PendingAuthURL = ""
	st.LastErr = ""
	st.FormState.LastErrScope = kit.ServerErrScopeTailscale
	gen := gw.ServerGenFor(serverID)
	s.host.InvalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var updated kongproto.ServerStatus
		_, err := gw.CallServerNode(ctx, serverID, "management.settings.update", next, &updated)
		var authURL string
		if err == nil {
			if authKey != "" {
				for i := 0; i < 20 && !updated.Network.SignedIn && ctx.Err() == nil; i++ {
					time.Sleep(150 * time.Millisecond)
					var polled kongproto.ServerStatus
					if _, pErr := gw.CallServerNode(ctx, serverID, "management.status", nil, &polled); pErr == nil {
						updated = polled
					}
				}
			} else if !updated.Network.SignedIn {
				var loginOut struct {
					URL string `json:"url"`
				}
				_, err = gw.CallServerNode(ctx, serverID, "management.network.login", nil, &loginOut)
				authURL = loginOut.URL
				if err == nil && authURL != "" {
					_ = gw.OpenServerExternalURL(authURL)
				}
				var polled kongproto.ServerStatus
				if _, sErr := gw.CallServerNode(ctx, serverID, "management.status", nil, &polled); sErr == nil {
					updated = polled
				}
			}
		}
		gw.RunServerMain(func() {
			if gw.ServerGenFor(serverID) != gen {
				st.FormState.Busy = false
				st.FormState.SigningIn = false
				s.host.InvalidateAllWindows()
				return
			}
			st.FormState.Busy = false
			if err != nil {
				st.FormState.SigningIn = false
				st.LastErr = err.Error()
				st.FormState.LastErrScope = kit.ServerErrScopeTailscale
			} else {
				s.AcceptRemoteDeviceStatus(serverID, updated)
				if authURL != "" && !st.Status.Network.SignedIn {
					st.FormState.PendingAuthURL = authURL
				}
			}
			s.host.InvalidateAllWindows()
		})
	}()
}

func (s *Controller) RemoteServerCancelTailscaleLogin(serverID string) {
	gw := s.host.GWMgr()
	st := s.RemoteDeviceSettings(serverID)
	if st == nil {
		return
	}
	st.FormState.SigningIn = false
	st.FormState.PendingAuthURL = ""
	st.LastErr = ""
	st.FormState.LastErrScope = kit.ServerErrScopeTailscale
	if gw == nil || !gw.HasControlBackendFor(serverID) {
		s.host.InvalidateAllWindows()
		return
	}
	gen := gw.ServerGenFor(serverID)
	s.host.InvalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := gw.CallServerNode(ctx, serverID, "management.network.logout", nil, nil)
		var latest kongproto.ServerStatus
		_, stErr := gw.CallServerNode(ctx, serverID, "management.status", nil, &latest)
		gw.RunServerMain(func() {
			if gw.ServerGenFor(serverID) != gen {
				return
			}
			if err != nil {
				st.LastErr = err.Error()
				st.FormState.LastErrScope = kit.ServerErrScopeTailscale
			} else if stErr == nil {
				s.AcceptRemoteDeviceStatus(serverID, latest)
			}
			s.host.InvalidateAllWindows()
		})
	}()
}

func (s *Controller) RemoteServerLogoutTailscale(serverID string, confirmed bool) {
	gw := s.host.GWMgr()
	st := s.RemoteDeviceSettings(serverID)
	if gw == nil || st == nil || !gw.HasControlBackendFor(serverID) || st.FormState.Busy {
		return
	}
	if !confirmed {
		if tk := s.remoteActiveTransportForGuard(serverID); tk == "tailscale" {
			s.confirmRemoteDisconnectAction(serverID, tk, "", func() {
				s.RemoteServerLogoutTailscale(serverID, true)
			})
			return
		}
	}
	st.FormState.Busy = true
	st.FormState.SigningOut = true
	st.LastErr = ""
	st.FormState.LastErrScope = kit.ServerErrScopeTailscale
	gen := gw.ServerGenFor(serverID)
	s.host.InvalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_, err := gw.CallServerNode(ctx, serverID, "management.network.logout", nil, nil)
		var latest kongproto.ServerStatus
		_, stErr := gw.CallServerNode(ctx, serverID, "management.status", nil, &latest)
		gw.RunServerMain(func() {
			if gw.ServerGenFor(serverID) != gen {
				st.FormState.Busy = false
				st.FormState.SigningOut = false
				s.host.InvalidateAllWindows()
				return
			}
			st.FormState.Busy = false
			st.FormState.SigningOut = false
			if err != nil {
				st.LastErr = err.Error()
				st.FormState.LastErrScope = kit.ServerErrScopeTailscale
			} else if stErr == nil {
				s.AcceptRemoteDeviceStatus(serverID, latest)
			}
			s.host.InvalidateAllWindows()
		})
	}()
}

func (s *Controller) RemoteServerCreatePairing(serverID string) {
	gw := s.host.GWMgr()
	st := s.RemoteDeviceSettings(serverID)
	if gw == nil || st == nil || !gw.HasControlBackendFor(serverID) || st.FormState.Busy {
		return
	}
	st.FormState.Busy = true
	st.LastErr = ""
	st.FormState.LastErrScope = kit.ServerErrScopeServer
	gen := gw.ServerGenFor(serverID)
	s.host.InvalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var pair kongproto.PairingInfo
		_, err := gw.CallServerNode(ctx, serverID, "management.pairing.create", nil, &pair)
		var bitmap *ui.Bitmap
		if err == nil {
			if code, qErr := qrcode.New(pair.Code, qrcode.Medium); qErr == nil {
				bitmap = ui.NewBitmap(code.Image(448))
			} else {
				err = qErr
			}
		}
		gw.RunServerMain(func() {
			if gw.ServerGenFor(serverID) != gen {
				st.FormState.Busy = false
				s.host.InvalidateAllWindows()
				return
			}
			st.FormState.Busy = false
			if err != nil {
				st.LastErr = err.Error()
				st.FormState.LastErrScope = kit.ServerErrScopeServer
				s.host.InvalidateAllWindows()
				return
			}
			s.host.ShowDevicePairingModal(serverID, pair, bitmap)
		})
	}()
}

func (s *Controller) RemoteServerRevokePairedClient(serverID, pairedID string, confirmed bool) {
	gw := s.host.GWMgr()
	st := s.RemoteDeviceSettings(serverID)
	if gw == nil || st == nil || !gw.HasControlBackendFor(serverID) || st.FormState.Busy {
		return
	}
	isSelf := st.Status.You != nil && strings.TrimSpace(st.Status.You.PairedClientID) == strings.TrimSpace(pairedID)
	if isSelf && !confirmed {
		tx := s.host.Msg()
		s.confirmRemoteDisconnectAction(serverID, "", tx.SettingsRemoteRevokeSelfDetail(gw.ServerLabel(serverID)), func() {
			s.RemoteServerRevokePairedClient(serverID, pairedID, true)
		})
		return
	}
	st.FormState.Busy = true
	st.LastErr = ""
	gen := gw.ServerGenFor(serverID)
	s.host.InvalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var out struct {
			Revoked bool                            `json:"revoked"`
			Clients []kongproto.PairedClientSummary `json:"clients"`
		}
		_, err := gw.CallServerNode(ctx, serverID, "management.pairing.revoke", map[string]string{"id": pairedID}, &out)
		gw.RunServerMain(func() {
			if gw.ServerGenFor(serverID) != gen {
				st.FormState.Busy = false
				s.host.InvalidateAllWindows()
				return
			}
			st.FormState.Busy = false
			if err != nil {
				st.LastErr = err.Error()
				st.FormState.LastErrScope = kit.ServerErrScopeServer
			} else {
				st.SrvConn.PairedClients = out.Clients
				st.SrvConn.PairedLoaded = true
			}
			s.host.InvalidateAllWindows()
		})
	}()
}

func (s *Controller) RemoteServerSetDevicePermissions(serverID, clientID string, view, control bool) {
	gw := s.host.GWMgr()
	st := s.RemoteDeviceSettings(serverID)
	if gw == nil || st == nil || !gw.HasControlBackendFor(serverID) || st.FormState.Busy {
		return
	}
	st.FormState.Busy = true
	st.LastErr = ""
	gen := gw.ServerGenFor(serverID)
	s.host.InvalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := gw.CallServerNode(ctx, serverID, "remotehost.device.set_permissions", map[string]any{
			"client_id":            clientID,
			"host_screen_view":     view,
			"host_desktop_control": control,
		}, nil)
		var listOut struct {
			Clients []kongproto.PairedClientSummary `json:"clients"`
		}
		var listErr error
		if err == nil {
			_, listErr = gw.CallServerNode(ctx, serverID, "management.pairing.list", nil, &listOut)
		}
		gw.RunServerMain(func() {
			if gw.ServerGenFor(serverID) != gen {
				st.FormState.Busy = false
				s.host.InvalidateAllWindows()
				return
			}
			st.FormState.Busy = false
			if err != nil {
				st.LastErr = err.Error()
				st.FormState.LastErrScope = kit.ServerErrScopeServer
			} else if listErr == nil {
				st.SrvConn.PairedClients = listOut.Clients
				st.SrvConn.PairedLoaded = true
			}
			s.host.InvalidateAllWindows()
		})
	}()
}

func (s *Controller) RemoteServerConfigureUnlock(serverID string, cfg kongproto.RemoteHostUnlockConfig) {
	gw := s.host.GWMgr()
	st := s.RemoteDeviceSettings(serverID)
	if gw == nil || st == nil || !gw.HasControlBackendFor(serverID) || st.ExtCatalogState.RemoteHostBusy {
		return
	}
	st.ExtCatalogState.RemoteHostBusy = true
	st.SrvConn.RemoteHostErr = ""
	gen := gw.ServerGenFor(serverID)
	s.host.InvalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var status kongproto.RemoteHostStatus
		_, err := gw.CallServerNode(ctx, serverID, "remotehost.unlock.configure", cfg, &status)
		gw.RunServerMain(func() {
			if gw.ServerGenFor(serverID) != gen {
				st.ExtCatalogState.RemoteHostBusy = false
				return
			}
			st.ExtCatalogState.RemoteHostBusy = false
			if err != nil {
				st.SrvConn.RemoteHostErr = err.Error()
			} else {
				st.RemoteHost = status
				st.SrvConn.RemoteHostLoaded = true
			}
			s.host.InvalidateAllWindows()
		})
	}()
}

func (s *Controller) RemoteServerStopAllSharing(serverID string) {
	gw := s.host.GWMgr()
	st := s.RemoteDeviceSettings(serverID)
	if gw == nil || st == nil || !gw.HasControlBackendFor(serverID) {
		return
	}
	st.ExtCatalogState.RemoteHostBusy = true
	st.SrvConn.RemoteHostErr = ""
	gen := gw.ServerGenFor(serverID)
	s.host.InvalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, err := gw.CallServerNode(ctx, serverID, "remotehost.stop_all", map[string]any{}, nil)
		gw.RunServerMain(func() {
			if gw.ServerGenFor(serverID) != gen {
				st.ExtCatalogState.RemoteHostBusy = false
				return
			}
			st.ExtCatalogState.RemoteHostBusy = false
			if err != nil {
				st.SrvConn.RemoteHostErr = err.Error()
			}
			s.RefreshRemoteDeviceHostStatusAsync(serverID, true)
			s.host.InvalidateAllWindows()
		})
	}()
}

func (s *Controller) RemoteServerProbeP2P(serverID string) {
	gw := s.host.GWMgr()
	st := s.RemoteDeviceSettings(serverID)
	if gw == nil || st == nil || !gw.HasControlBackendFor(serverID) || st.P2PProbing {
		return
	}
	st.P2PProbing = true
	gen := gw.ServerGenFor(serverID)
	s.host.InvalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var res p2p.ProbeResult
		_, err := gw.CallServerNode(ctx, serverID, "p2p.probe", kongproto.P2PProbeInput{Force: true}, &res)
		gw.RunServerMain(func() {
			if gw.ServerGenFor(serverID) != gen {
				st.P2PProbing = false
				return
			}
			st.P2PProbing = false
			if err == nil {
				st.P2PProbe = res
			} else {
				st.LastErr = err.Error()
				s.host.QueueToast("error", err.Error(), "")
			}
			s.host.InvalidateAllWindows()
		})
	}()
}

// --- Remote Device Mutation Runner ---

func (s *Controller) FanOutDeviceMutationTimeout(serverIDs []string, timeout time.Duration, work func(ctx context.Context, serverID string) error) {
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

func (s *Controller) ApplyRemoteCodexBinaryState(serverID string, st *RemoteDeviceSettingsState, bin agentproto.ProviderBinaryState) {
	if st == nil || bin.Driver == "" {
		return
	}
	prev := st.CodexAgyBins.CodexBinary
	wasLoaded := st.CodexAgyBins.CodexBinaryLoaded
	st.CodexAgyBins.CodexBinary = bin
	st.CodexAgyBins.CodexBinaryLoaded = true
	if wasLoaded && ((bin.Phase == agentproto.BinaryPhaseSucceeded && prev.Phase != agentproto.BinaryPhaseSucceeded) ||
		(prev.RestartRequired && !bin.RestartRequired) ||
		bin.ExecutablePath != prev.ExecutablePath ||
		bin.InstalledVersion != prev.InstalledVersion) {
		s.host.RefreshCodexStatusForServerAsync(serverID)
	}
}

func (s *Controller) ApplyRemoteAntigravityBinaryState(serverID string, st *RemoteDeviceSettingsState, bin agentproto.ProviderBinaryState) {
	if st == nil || bin.Driver == "" {
		return
	}
	prev := st.CodexAgyBins.AgyBinary
	wasLoaded := st.CodexAgyBins.AgyBinaryLoaded
	st.CodexAgyBins.AgyBinary = bin
	st.CodexAgyBins.AgyBinaryLoaded = true
	if wasLoaded && ((bin.Phase == agentproto.BinaryPhaseSucceeded && prev.Phase != agentproto.BinaryPhaseSucceeded) ||
		bin.ExecutablePath != prev.ExecutablePath ||
		bin.InstalledVersion != prev.InstalledVersion) {
		s.host.RefreshAntigravityStatusForServerAsync(serverID)
	}
}
