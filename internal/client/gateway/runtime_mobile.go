//go:build ios || android

package gateway

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"

	"kong/internal/agentproto"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
)

type mobileConnectedSession struct {
	cli        Client
	boot       kongrpc.BootstrapOutput
	gw         BootstrapGateway
	probeRTTMs int
}

// mobileLostRetryDelay paces sparse re-probes after a lost mobile gateway
// connection. The connector's own ladder is finite (1s..15s) and then parks
// offline waiting for an external wake; a server restart while the app stays
// in front produces no network or foreground event, so the chat would show
// "reconnecting…" forever without this retry.
const mobileLostRetryDelay = 15 * time.Second

// scheduleMobileLostRetry arms one sparse re-probe while an established
// gateway connection is still lost. The chain stops once the gateway
// reconnects, the app quits, or the connector needs a manual credential fix.
func (g *Manager) scheduleMobileLostRetry(hc *meshconn.HostConnector[*mobileConnectedSession]) {
	if g == nil || hc == nil {
		return
	}
	g.rt.Mu.Lock()
	g.rt.MobileLostRetryGen++
	gen := g.rt.MobileLostRetryGen
	g.rt.Mu.Unlock()
	time.AfterFunc(mobileLostRetryDelay, func() {
		mygo.RunOnMain(func() {
			if g.host.IsAllowQuit() || g.srv.Connected || !g.srv.ConnLife.Lost {
				return
			}
			g.rt.Mu.RLock()
			sameGen := g.rt.MobileLostRetryGen == gen
			cur, _ := g.rt.MobileConnector.(*meshconn.HostConnector[*mobileConnectedSession])
			g.rt.Mu.RUnlock()
			if !sameGen || cur != hc {
				return
			}
			state, _, _, _, authFailed, _, _, _ := hc.Snapshot()
			if authFailed || state == meshconn.HostStatePaused || state == meshconn.HostStateConnected || state == meshconn.HostStateDialing {
				return
			}
			g.scheduleMobileLostRetry(hc)
			hc.ProbeOnceIfOffline()
		})
	})
}

func (g *Manager) StartServerRuntime() {
	dir := strings.TrimSpace(ClientDataDir())
	if dir != "" {
		store := NewBootstrapGatewayStore(filepath.Join(dir, BootstrapGatewaysFileName), nil)
		_ = store.Load()
		_, _ = MigrateLegacyMobileFiles(dir, store)
		keepAlive := store.BackgroundKeepAlive()
		g.rt.Mu.Lock()
		g.rt.BootstrapStore = store
		g.rt.Mu.Unlock()
		if g.prefs != nil {
			g.prefs.Network.BackgroundKeepAlive = keepAlive
		}
	}
	g.InitClientCache()
	g.host.MaybeOpenOnboardingAfterBootstrap(true)
	g.StartOrUpdateMobileHostConnector(false)
	g.host.PairPendingMobileURLIfAny()
}

func (g *Manager) MobileLocalNetSnapshot(ctx context.Context) meshconn.LocalNetSnapshot {
	if snap, ok := g.host.EnsureCloudMeshNetSnapshot(ctx); ok {
		return snap
	}
	return meshconn.DetectLocalNetSnapshot()
}

func (g *Manager) resolveMobileBootstrapGateway(ctx context.Context, store *BootstrapGatewayStore) (BootstrapGateway, bool) {
	if gw, ok := ResolveSelectedBootstrapGateway(ctx, store, nil); ok {
		return gw, true
	}
	return ResolveSelectedBootstrapGateway(ctx, store, g.host.FetchCloudMeshPeerHosts)
}

func (g *Manager) prepareMobileIngressConnectOnMain(gw BootstrapGateway, switchedGateway, connecting bool, pres HostPresenceView) {
	mygo.RunOnMain(func() {
		g.srv.Gen++
		if switchedGateway {
			oldGW := g.Gateway()
			g.srv.Client = nil
			g.srv.Connected = false
			g.srv.ConnLife.Lost = false
			g.srv.Status = kongproto.ServerStatus{}
			g.rt.Mu.Lock()
			g.rt.Nodes = make(map[string]*MeshNodeState)
			clear(g.rt.NodeConfigs)
			g.rt.Hosts = nil
			g.rt.HostsHash = ""
			g.rt.LocalAgentIndex = agentproto.IndexSnapshot{}
			g.rt.Mu.Unlock()
			g.BumpStateRev()
			g.rt.Cache.Mu.Lock()
			if t := g.rt.Cache.IndexTimers[LocalServerID]; t != nil {
				t.Stop()
				delete(g.rt.Cache.IndexTimers, LocalServerID)
			}
			cacheStore := g.rt.Cache.Store
			g.rt.Cache.Mu.Unlock()
			if cacheStore != nil {
				go func() { _ = cacheStore.DeleteNodeIndex(LocalServerID) }()
			}
			if oldGW != nil {
				go func(old Client) {
					_ = old.Close(context.Background())
				}(oldGW)
			}
			g.profileSync().ResetOnGatewaySwitch()
			g.host.ResetUsageForGatewaySwitch()
			g.host.OnAgentServerDisconnected()
			g.host.OnTerminalsServerDisconnected()
			g.RebuildMergedAgentIndex()
		}
		if !g.srv.Connected {
			g.SetActiveGateway(nil, gw.ID, bootstrapGatewayDisplayLabel(gw), "", 0)
		}
		g.srv.Connecting = connecting
		g.rt.Mu.Lock()
		g.rt.IngressPresence = pres
		g.rt.Mu.Unlock()
		g.BumpStateRev()
		g.host.InvalidateAllWindows()
	})
}

func (g *Manager) newMobileHostConnector(
	store *BootstrapGatewayStore,
	gw BootstrapGateway,
	clientLabel func(context.Context) string,
) *meshconn.HostConnector[*mobileConnectedSession] {
	var hc *meshconn.HostConnector[*mobileConnectedSession]
	hc = meshconn.NewHostConnector(meshconn.HostConnectorConfig[*mobileConnectedSession]{
		InitialInput: DialInputForBootstrapGateway(gw),
		MeasureRTT: func(sess *mobileConnectedSession) (int, bool) {
			if sess == nil || sess.cli == nil {
				return 0, false
			}
			if sess.probeRTTMs > 0 {
				return sess.probeRTTMs, true
			}
			if raw := sess.cli.RawClient(); raw != nil {
				return raw.LatestRTTMs(), true
			}
			return 0, false
		},
		IsRelayedConn: func(sess *mobileConnectedSession) bool {
			if sess == nil || sess.cli == nil {
				return false
			}
			raw := sess.cli.RawClient()
			if raw == nil {
				return false
			}
			pi, ok := raw.IrohPathInfo()
			return ok && strings.EqualFold(strings.TrimSpace(pi.PathKind), "relay")
		},
		Source:   gw.Source,
		LocalNet: g.MobileLocalNetSnapshot,
		DialEndpoint: func(dCtx context.Context, _, ep string) (*mobileConnectedSession, error) {
			return g.DialMobileBootstrapEndpoint(dCtx, ep, store, gw, &hc, clientLabel)
		},
		CloseConn: func(s *mobileConnectedSession) {
			if s != nil && s.cli != nil {
				_ = s.cli.Close(context.Background())
			}
		},
		OnConnected: func(out meshconn.HostDialOutcome[*mobileConnectedSession], upgraded bool) {
			sess := out.Conn
			if sess == nil || sess.cli == nil {
				return
			}
			updated := sess.gw
			updated.AuthFailed = false
			updated.AuthError = ""
			updated.LastConnected = time.Now().UnixMilli()
			_ = store.Put(updated)
			g.host.PostHubUIUpdate(func() {
				g.rt.Mu.Lock()
				g.rt.Switching = false
				g.rt.SwitchErr = ""
				g.rt.MobileLostRetryGen++
				g.rt.IngressPresence = HostPresenceView{
					State:      kongproto.NodePresenceOnline,
					LastSeenMs: time.Now().UnixMilli(),
				}
				g.rt.Mu.Unlock()
				g.ApplyConnectedGateway(sess.cli, sess.boot, updated.ID, updated.Label, ClassifyEndpointTransport(out.Endpoint), int64(out.RTTMs))
				if upgraded {
					g.host.NotifyRemoteDesktopHostRouteChanged(updated.ID, updated.HostID, out.Channel, out.Endpoint)
				}
			})
		},
		OnDisconnected: func(dErr error, _ []meshconn.ChannelStatus) {
			pState, pReason, pSeenMs, pDormant := hc.PresenceSnapshot()
			g.host.PostHubUIUpdate(func() {
				if g.host.IsAllowQuit() {
					return
				}
				g.srv.Connected = false
				g.srv.ConnLife.Lost = pState != kongproto.NodePresenceStopped && pState != kongproto.NodePresenceSleeping
				g.rt.Mu.Lock()
				g.rt.IngressPresence = HostPresenceView{
					State:      pState,
					Reason:     pReason,
					LastSeenMs: pSeenMs,
					Dormant:    pDormant,
				}
				g.rt.Mu.Unlock()
				if pState == kongproto.NodePresenceStopped || pState == kongproto.NodePresenceSleeping {
					g.srv.LastErr = ""
				} else if dErr != nil {
					g.srv.LastErr = dErr.Error()
				}
				g.host.OnAgentServerDisconnected()
				g.host.OnTerminalsServerDisconnected()
				g.host.SyncKeepAlive()
				g.host.InvalidateAllWindows()
			})
		},
		OnStateChanged: func(state meshconn.HostState, _ []meshconn.ChannelStatus, lastErr string) {
			pState, pReason, pSeenMs, pDormant := hc.PresenceSnapshot()
			g.host.PostHubUIUpdate(func() {
				nextConnecting := state == meshconn.HostStateDialing
				nextPresence := HostPresenceView{
					State:      pState,
					Reason:     pReason,
					LastSeenMs: pSeenMs,
					Dormant:    pDormant,
				}
				prevConnecting := g.srv.Connecting
				prevLastErr := g.srv.LastErr
				g.srv.Connecting = nextConnecting
				g.rt.Mu.Lock()
				prevPresence := g.rt.IngressPresence
				prevSwitching := g.rt.Switching
				prevSwitchErr := g.rt.SwitchErr
				g.rt.IngressPresence = nextPresence
				switch state {
				case meshconn.HostStateOffline, meshconn.HostStatePaused:
					g.rt.Switching = false
					g.rt.SwitchErr = ""
					if state == meshconn.HostStateOffline {
						g.srv.LastErr = ""
					}
				case meshconn.HostStateAuthFailed:
					g.rt.Switching = false
					if lastErr != "" {
						g.rt.SwitchErr = lastErr
						g.srv.LastErr = lastErr
					}
				case meshconn.HostStateBackoffWait:
					g.rt.Switching = false
					if lastErr != "" {
						g.srv.LastErr = lastErr
					}
				}
				changed := prevConnecting != g.srv.Connecting ||
					prevPresence != g.rt.IngressPresence ||
					prevSwitching != g.rt.Switching ||
					prevSwitchErr != g.rt.SwitchErr ||
					prevLastErr != g.srv.LastErr
				g.rt.Mu.Unlock()
				if state == meshconn.HostStateOffline && g.srv.ConnLife.Lost && !g.host.IsAllowQuit() {
					g.scheduleMobileLostRetry(hc)
				}
				if state == meshconn.HostStateOffline || state == meshconn.HostStateAuthFailed {
					g.host.SyncKeepAlive()
				}
				if changed {
					g.host.InvalidateAllWindows()
				}
			})
		},
		OnRefreshAuth: func(rCtx context.Context) (meshconn.HostDialInput, bool) {
			refreshed, rOK := ResolveSelectedBootstrapGateway(rCtx, store, g.host.FetchCloudMeshPeerHosts)
			if !rOK || refreshed.Token == gw.Token {
				return meshconn.HostDialInput{}, false
			}
			gw = refreshed
			return DialInputForBootstrapGateway(refreshed), true
		},
		OnAuthFailed: func(authErr string) {
			store.SetAuthFailure(gw.ID, true, authErr)
		},
	})
	return hc
}

// StartOrUpdateMobileHostConnector binds a disciplined HostConnector strictly to
// the user-selected ingress gateway (never cross-host racing, never switching
// machines on disconnect).
func (g *Manager) StartOrUpdateMobileHostConnector(manualRetry bool) {
	if g == nil || g.host.IsAllowQuit() {
		return
	}
	g.rt.Mu.RLock()
	store := g.rt.BootstrapStore
	g.rt.Mu.RUnlock()
	if store == nil {
		return
	}

	clientLabel := g.RemoteClientLabelLookup()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		gw, ok := g.resolveMobileBootstrapGateway(ctx, store)
		cancel()
		if !ok {
			mygo.RunOnMain(func() {
				g.rt.Mu.Lock()
				g.rt.Switching = false
				g.rt.Mu.Unlock()
				g.srv.Connecting = false
				g.host.InvalidateAllWindows()
			})
			return
		}

		g.rt.Mu.Lock()
		prevID := g.rt.ConnectorGatewayID
		prevHC, _ := g.rt.MobileConnector.(*meshconn.HostConnector[*mobileConnectedSession])
		if prevHC != nil && strings.EqualFold(prevID, gw.ID) {
			g.rt.Mu.Unlock()
			prevHC.UpdateInput(DialInputForBootstrapGateway(gw), manualRetry || !gw.AuthFailed)
			if manualRetry {
				prevState, _, _, _, _, _, _, _ := prevHC.Snapshot()
				if prevState == meshconn.HostStateConnected {
					g.host.PostHubUIUpdate(func() {
						g.rt.Mu.Lock()
						g.rt.Switching = false
						g.rt.SwitchErr = ""
						g.rt.Mu.Unlock()
						g.host.InvalidateAllWindows()
					})
					return
				}
				prevHC.TriggerReconnect()
			}
			return
		}
		switchedGateway := prevHC != nil && prevID != "" && !strings.EqualFold(prevID, gw.ID)
		g.rt.ConnectorGatewayID = gw.ID
		g.rt.Mu.Unlock()

		if prevHC != nil {
			prevHC.Stop()
		}

		hc := g.newMobileHostConnector(store, gw, clientLabel)
		switch {
		case manualRetry:
			hc.TriggerReconnect()
		case gw.AuthFailed:
			// Respect persisted auth circuit-breaker until credentials update or manual retry.
			hc.SetPaused(true)
		default:
			if pState, _, _, pDormant := hc.PresenceSnapshot(); pDormant && pState != kongproto.NodePresenceStopped && pState != kongproto.NodePresenceSleeping {
				hc.ProbeOnceIfOffline()
			}
		}

		pState, pReason, pSeenMs, pDormant := hc.PresenceSnapshot()
		connecting := !pDormant && !(gw.AuthFailed && !manualRetry)
		g.prepareMobileIngressConnectOnMain(gw, switchedGateway, connecting, HostPresenceView{
			State:      pState,
			Reason:     pReason,
			LastSeenMs: pSeenMs,
			Dormant:    pDormant,
		})

		g.rt.Mu.Lock()
		g.rt.MobileConnector = hc
		g.rt.Mu.Unlock()
		hc.Start(context.Background())
	}()
}

func (g *Manager) DialMobileBootstrapEndpoint(
	dCtx context.Context,
	ep string,
	store *BootstrapGatewayStore,
	gw BootstrapGateway,
	hcPtr **meshconn.HostConnector[*mobileConnectedSession],
	clientLabel func(context.Context) string,
) (*mobileConnectedSession, error) {
	curGW := gw
	for _, item := range store.List() {
		if strings.EqualFold(item.ID, gw.ID) {
			curGW = item
			break
		}
	}
	rec := kongproto.HostRecord{
		ID:              curGW.ID,
		HostID:          curGW.HostID,
		Label:           curGW.Label,
		Endpoints:       slices.Clone(curGW.Endpoints),
		TLSFingerprint:  curGW.TLSFingerprint,
		IrohRelayURL:    curGW.IrohRelayURL,
		IrohDirectAddrs: slices.Clone(curGW.IrohDirectAddrs),
		RelayURL:        curGW.RelayURL,
		Token:           curGW.Token,
		RoutePolicy:     curGW.RoutePolicy,
		P2PPolicy:       curGW.P2PPolicy,
	}
	g.rt.Mu.RLock()
	knownRev := g.rt.LocalAgentIndex.Revision
	g.rt.Mu.RUnlock()
	knownInst := strings.TrimSpace(g.srv.Status.InstanceID)
	var device *kongproto.PairingDeviceProof
	if curGW.Source != "icloud" {
		// A legacy manual token can be associated with this app when it reconnects.
		device, _ = PairingDeviceProof(kongproto.PairingProofConnection, rec.Token)
	}
	var dialedCli atomic.Pointer[kongrpc.Client]
	cli, err := kongrpc.ConnectControl(dCtx, kongrpc.ClientOptions{
		Endpoint:        ep,
		BearerToken:     rec.Token,
		RelayURL:        rec.RelayURL,
		TLSFingerprint:  rec.TLSFingerprint,
		IrohRelayURL:    rec.IrohRelayURL,
		IrohDirectAddrs: slices.Clone(rec.IrohDirectAddrs),
		ClientLabel:     clientLabel(dCtx),
		PairingDevice:   device,
		AgentIndexDelta: true,
		Bootstrap: kongrpc.ClientBootstrapOptions{
			OmitArchived:                true,
			OmitMutationIndex:           true,
			KnownIndexRevision:          knownRev,
			KnownInstanceID:             knownInst,
			KnownPeerRevisions:          g.CurrentKnownPeerRevisions(),
			NeedLegacyDevicePreferences: g.rt.NeedLegacyDevicePreferences,
		},
		ClientKind: "app",
		P2PDial:    g.HostTransportDialer(rec, ep),
		OnEvent: func(ev kongrpc.SequencedEvent) {
			g.HandleGatewayClientEvent(dialedCli.Load(), ev)
		},
		OnRTT: func(rttMs int) {
			mine := dialedCli.Load()
			if mine == nil || g.ActiveKongdClient() != mine {
				return
			}
			g.UpdateActiveGatewayRTT(curGW.ID, int64(rttMs))
			if hcPtr != nil && *hcPtr != nil {
				ep := mine.Endpoint()
				ch := ClassifyEndpointTransport(ep)
				if pi, ok := mine.IrohPathInfo(); ok {
					(*hcPtr).ReportLivePathRelayed(ch, ep, strings.EqualFold(strings.TrimSpace(pi.PathKind), "relay"))
				}
				(*hcPtr).ReportLiveRTT(ch, ep, rttMs)
			}
		},
		OnDisconnect: func(dErr error) {
			mine := dialedCli.Load()
			if mine == nil || g.ActiveKongdClient() != mine {
				return
			}
			if hcPtr != nil && *hcPtr != nil {
				(*hcPtr).NotifySessionLost(dErr)
			}
		},
	})
	if err != nil {
		return nil, err
	}
	dialedCli.Store(cli)
	sessCli := WrapKongdClient(cli)
	bootCtx, bootCancel := context.WithTimeout(dCtx, 10*time.Second)
	boot, bErr := sessCli.Bootstrap(bootCtx)
	bootCancel()
	if bErr != nil {
		_ = sessCli.Close(context.Background())
		return nil, bErr
	}
	probeRTTMs := cli.HandshakeRTTMs()
	if probeRTTMs >= 180 {
		pingCtx, pingCancel := context.WithTimeout(dCtx, 2*time.Second)
		pingStart := time.Now()
		if cli.Ping(pingCtx) == nil {
			warmRTT := int(time.Since(pingStart).Milliseconds())
			if warmRTT <= 0 {
				warmRTT = 1
			}
			probeRTTMs = warmRTT
		}
		pingCancel()
	}
	return &mobileConnectedSession{cli: sessCli, boot: boot, gw: curGW, probeRTTMs: probeRTTMs}, nil
}

func (g *Manager) NotifyMobileSessionLost(err error) {
	if g == nil || g.host.IsAllowQuit() {
		return
	}
	g.rt.Mu.RLock()
	hc, _ := g.rt.MobileConnector.(*meshconn.HostConnector[*mobileConnectedSession])
	g.rt.Mu.RUnlock()
	if hc != nil {
		hc.NotifySessionLost(err)
		return
	}
	g.StartOrUpdateMobileHostConnector(true)
}

func (g *Manager) TriggerMobileAutoConnectIfNeeded() {
	if g == nil || g.host.IsAllowQuit() || g.srv.Connected || g.srv.Connecting {
		return
	}
	g.rt.Mu.RLock()
	hasConnector := g.rt.MobileConnector != nil
	g.rt.Mu.RUnlock()
	if hasConnector {
		return
	}
	g.StartOrUpdateMobileHostConnector(false)
}

func (g *Manager) ProbeMobileIngressIfOffline() {
	if g == nil || g.host.IsAllowQuit() || g.srv.Connected || g.srv.Connecting {
		return
	}
	g.rt.Mu.RLock()
	hc, _ := g.rt.MobileConnector.(*meshconn.HostConnector[*mobileConnectedSession])
	g.rt.Mu.RUnlock()
	if hc == nil {
		g.TriggerMobileAutoConnectIfNeeded()
		return
	}
	if _, _, _, dormant := hc.PresenceSnapshot(); dormant {
		hc.ProbeOnceIfOffline()
	}
}

func (g *Manager) NotifyMobileIngressPresence(state kongproto.NodePresenceState, reason, epoch string, changedAtMs int64) {
	if g == nil || g.host.IsAllowQuit() {
		return
	}
	g.rt.Mu.RLock()
	hc, _ := g.rt.MobileConnector.(*meshconn.HostConnector[*mobileConnectedSession])
	g.rt.Mu.RUnlock()
	if hc != nil {
		hc.NotifyRemotePresence(state, reason, epoch, changedAtMs)
	}
}

func (g *Manager) UpdateMobileConnectorFromBootstrapStore() {
	if g == nil || g.host.IsAllowQuit() {
		return
	}
	g.rt.Mu.RLock()
	hc, _ := g.rt.MobileConnector.(*meshconn.HostConnector[*mobileConnectedSession])
	store := g.rt.BootstrapStore
	connID := g.rt.ConnectorGatewayID
	g.rt.Mu.RUnlock()
	if hc == nil || store == nil || strings.TrimSpace(connID) == "" {
		return
	}
	for _, gw := range store.List() {
		if strings.EqualFold(gw.ID, connID) || (gw.HostID != "" && strings.EqualFold(gw.HostID, connID)) {
			hc.UpdateInput(DialInputForBootstrapGateway(gw), !gw.AuthFailed)
			if gw.ID != "" {
				g.rt.Mu.Lock()
				if g.rt.ConnectorGatewayID != gw.ID {
					g.rt.ConnectorGatewayID = gw.ID
				}
				g.rt.Mu.Unlock()
			}
			mygo.RunOnMain(func() {
				if g.srv.Connected {
					return
				}
				nextLabel := bootstrapGatewayDisplayLabel(gw)
				g.rt.Mu.Lock()
				curID := strings.TrimSpace(g.rt.ActiveGatewayID)
				matches := curID == "" ||
					strings.EqualFold(curID, connID) ||
					strings.EqualFold(curID, gw.ID) ||
					(gw.HostID != "" && strings.EqualFold(curID, gw.HostID))
				changed := false
				if matches && (g.rt.ActiveGatewayID != gw.ID || g.rt.ActiveGatewayLabel != nextLabel) {
					g.rt.ActiveGatewayID = gw.ID
					g.rt.ActiveGatewayLabel = nextLabel
					changed = true
				}
				g.rt.Mu.Unlock()
				if changed {
					g.host.InvalidateAllWindows()
				}
			})
			return
		}
	}
}

func (*Manager) IsTestAutoQuit() bool                       { return false }
func (*Manager) ApplyDesktopServerPolicy(*daemonctl.Config) {}
func (*Manager) StopIsolatedServerIfIdle()                  {}

func (g *Manager) RemoteHostStore() RemoteHostStore {
	if cli := g.ActiveKongdClient(); cli != nil {
		return cli
	}
	return nil
}

func (*Manager) InstallRemoteServerOverSSH(_ string, onDone func(error)) {
	if onDone != nil {
		onDone(errors.New("SSH transport is unavailable on mobile"))
	}
}
