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

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
)

type mobileConnectedSession struct {
	cli  Client
	boot kongrpc.BootstrapOutput
	gw   BootstrapGateway
}

func (g *Manager) StartServerRuntime() {
	dir := strings.TrimSpace(ClientDataDir())
	if dir != "" {
		store := NewBootstrapGatewayStore(filepath.Join(dir, BootstrapGatewaysFileName), nil)
		_ = store.Load()
		_, _ = MigrateLegacyMobileFiles(dir, store)
		g.rt.Mu.Lock()
		g.rt.BootstrapStore = store
		g.rt.Mu.Unlock()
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

// startOrUpdateMobileHostConnector binds a disciplined HostConnector strictly to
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
		gw, ok := ResolveSelectedBootstrapGateway(ctx, store, g.host.FetchCloudMeshPeerHosts)
		cancel()
		if !ok {
			mygo.RunOnMain(func() {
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
				prevHC.TriggerReconnect()
			}
			return
		}
		g.rt.ConnectorGatewayID = gw.ID
		g.rt.Mu.Unlock()

		if prevHC != nil {
			prevHC.Stop()
		}

		mygo.RunOnMain(func() {
			g.srv.Gen++
			g.srv.Connecting = true
			g.host.InvalidateAllWindows()
		})

		var hc *meshconn.HostConnector[*mobileConnectedSession]
		hc = meshconn.NewHostConnector(meshconn.HostConnectorConfig[*mobileConnectedSession]{
			InitialInput: DialInputForBootstrapGateway(gw),
			MeasureRTT: func(sess *mobileConnectedSession) (int, bool) {
				if sess == nil || sess.cli == nil {
					return 0, false
				}
				if raw := sess.cli.RawClient(); raw != nil {
					return raw.LatestRTTMs(), true
				}
				return 0, false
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
			OnConnected: func(out meshconn.HostDialOutcome[*mobileConnectedSession], _ bool) {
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
					g.rt.IngressPresence = HostPresenceView{
						State:      kongproto.NodePresenceOnline,
						LastSeenMs: time.Now().UnixMilli(),
					}
					g.rt.Mu.Unlock()
					g.ApplyConnectedGateway(sess.cli, sess.boot, updated.ID, updated.Label, ClassifyEndpointTransport(out.Endpoint), int64(out.RTTMs))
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
					g.srv.Connecting = state == meshconn.HostStateDialing
					g.rt.Mu.Lock()
					g.rt.IngressPresence = HostPresenceView{
						State:      pState,
						Reason:     pReason,
						LastSeenMs: pSeenMs,
						Dormant:    pDormant,
					}
					switch state {
					case meshconn.HostStateOffline:
						g.rt.Switching = false
						g.rt.SwitchErr = ""
						g.srv.LastErr = ""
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
					g.rt.Mu.Unlock()
					if state == meshconn.HostStateOffline || state == meshconn.HostStateAuthFailed {
						g.host.SyncKeepAlive()
					}
					g.host.InvalidateAllWindows()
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
		if gw.AuthFailed && !manualRetry {
			// Respect persisted auth circuit-breaker until credentials update or manual retry.
			hc.SetPaused(true)
		}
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
			OmitArchived:       true,
			OmitMutationIndex:  true,
			KnownIndexRevision: knownRev,
			KnownInstanceID:    knownInst,
			KnownPeerRevisions: g.CurrentKnownPeerRevisions(),
		},
		ClientKind: "app",
		P2PDial:    g.HostTransportDialer(rec, ep),
		OnEvent: func(ev kongrpc.SequencedEvent) {
			g.HandleGatewaySequencedEvent(g.srv.Gen, ev)
		},
		OnRTT: func(rttMs int) {
			mine := dialedCli.Load()
			if mine == nil || g.ActiveKongdClient() != mine {
				return
			}
			g.UpdateActiveGatewayRTT(curGW.ID, int64(rttMs))
			if hcPtr != nil && *hcPtr != nil {
				ep := mine.Endpoint()
				(*hcPtr).ReportLiveRTT(ClassifyEndpointTransport(ep), ep, rttMs)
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
	return &mobileConnectedSession{cli: sessCli, boot: boot, gw: curGW}, nil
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
	for _, g := range store.List() {
		if strings.EqualFold(g.ID, connID) || (g.HostID != "" && strings.EqualFold(g.HostID, connID)) {
			hc.UpdateInput(DialInputForBootstrapGateway(g), !g.AuthFailed)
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
