//go:build ios || android

package main

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"

	"kong/internal/client/cloudmesh"
	"kong/internal/client/gateway"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
)

type mobileConnectedSession struct {
	cli  gateway.Client
	boot kongrpc.BootstrapOutput
	gw   gateway.BootstrapGateway
}

func (a *app) startServerRuntime() {
	dir := strings.TrimSpace(clientDataDir())
	if dir != "" {
		store := gateway.NewBootstrapGatewayStore(filepath.Join(dir, gateway.BootstrapGatewaysFileName), nil)
		_ = store.Load()
		_, _ = gateway.MigrateLegacyMobileFiles(dir, store)
		a.gw.mu.Lock()
		a.gw.bootstrapStore = store
		a.gw.mu.Unlock()
	}
	a.initClientCache()
	a.shell().MaybeOpenOnboardingAfterBootstrap(true)
	a.startOrUpdateMobileHostConnector(false)
	if pending := a.subsystems.pendingOpenURL; pending != "" {
		a.subsystems.pendingOpenURL = ""
		a.subsystems.devices.PairRemoteHostFromInput(pending)
	}
}

func (a *app) mobileLocalNetSnapshot(ctx context.Context) meshconn.LocalNetSnapshot {
	if svc := a.cloudMesh().EnsureService(); svc != nil {
		if np, ok := svc.(cloudmesh.NetSnapshotProvider); ok {
			if st, err := np.CurrentNetwork(ctx); err == nil {
				return meshconn.LocalNetSnapshot{
					HasAnyNetwork:  st.HasAnyNetwork,
					HasLAN:         st.HasLAN,
					TailscaleReady: st.TailscaleReady,
					PathSignature:  st.PathSignature,
				}
			}
		}
	}
	return meshconn.DetectLocalNetSnapshot()
}

// startOrUpdateMobileHostConnector binds a disciplined HostConnector strictly to
// the user-selected ingress gateway (never cross-host racing, never switching
// machines on disconnect).
func (a *app) startOrUpdateMobileHostConnector(manualRetry bool) {
	if a == nil || a.allowQuit {
		return
	}
	a.gw.mu.RLock()
	store := a.gw.bootstrapStore
	a.gw.mu.RUnlock()
	if store == nil {
		return
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		gw, ok := gateway.ResolveSelectedBootstrapGateway(ctx, store, a.cloudMesh().FetchPeerHosts)
		cancel()
		if !ok {
			mygo.RunOnMain(func() {
				a.server.connecting = false
				a.invalidateAllWindows()
			})
			return
		}

		a.gw.mu.Lock()
		prevID := a.gw.connectorGatewayID
		prevHC, _ := a.gw.mobileConnector.(*meshconn.HostConnector[*mobileConnectedSession])
		if prevHC != nil && strings.EqualFold(prevID, gw.ID) {
			a.gw.mu.Unlock()
			prevHC.UpdateInput(gateway.DialInputForBootstrapGateway(gw), manualRetry || !gw.AuthFailed)
			if manualRetry {
				prevHC.TriggerReconnect()
			}
			return
		}
		a.gw.connectorGatewayID = gw.ID
		a.gw.mu.Unlock()

		if prevHC != nil {
			prevHC.Stop()
		}

		mygo.RunOnMain(func() {
			a.server.gen++
			a.server.connecting = true
			a.invalidateAllWindows()
		})

		var hc *meshconn.HostConnector[*mobileConnectedSession]
		hc = meshconn.NewHostConnector(meshconn.HostConnectorConfig[*mobileConnectedSession]{
			InitialInput: gateway.DialInputForBootstrapGateway(gw),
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
			LocalNet: a.mobileLocalNetSnapshot,
			DialEndpoint: func(dCtx context.Context, _, ep string) (*mobileConnectedSession, error) {
				return a.dialMobileBootstrapEndpoint(dCtx, ep, store, gw, &hc)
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
				a.postHubUIUpdate(func() {
					a.gw.mu.Lock()
					a.gw.switching = false
					a.gw.switchErr = ""
					a.gw.ingressPresence = hostPresenceView{
						state:      kongproto.NodePresenceOnline,
						lastSeenMs: time.Now().UnixMilli(),
					}
					a.gw.mu.Unlock()
					a.applyConnectedGateway(sess.cli, sess.boot, updated.ID, updated.Label, classifyEndpointTransport(out.Endpoint), int64(out.RTTMs))
				})
			},
			OnDisconnected: func(dErr error, _ []meshconn.ChannelStatus) {
				pState, pReason, pSeenMs, pDormant := hc.PresenceSnapshot()
				a.postHubUIUpdate(func() {
					if a.allowQuit {
						return
					}
					a.server.connected = false
					a.server.connLife.lost = pState != kongproto.NodePresenceStopped && pState != kongproto.NodePresenceSleeping
					a.gw.mu.Lock()
					a.gw.ingressPresence = hostPresenceView{
						state:      pState,
						reason:     pReason,
						lastSeenMs: pSeenMs,
						dormant:    pDormant,
					}
					a.gw.mu.Unlock()
					if pState == kongproto.NodePresenceStopped || pState == kongproto.NodePresenceSleeping {
						a.server.lastErr = ""
					} else if dErr != nil {
						a.server.lastErr = dErr.Error()
					}
					a.onAgentServerDisconnected()
					a.term.OnServerDisconnected()
					a.mobileRuntime().SyncKeepAlive()
					a.invalidateAllWindows()
				})
			},
			OnStateChanged: func(state meshconn.HostState, _ []meshconn.ChannelStatus, lastErr string) {
				pState, pReason, pSeenMs, pDormant := hc.PresenceSnapshot()
				a.postHubUIUpdate(func() {
					a.server.connecting = state == meshconn.HostStateDialing
					a.gw.mu.Lock()
					a.gw.ingressPresence = hostPresenceView{
						state:      pState,
						reason:     pReason,
						lastSeenMs: pSeenMs,
						dormant:    pDormant,
					}
					switch state {
					case meshconn.HostStateOffline:
						a.gw.switching = false
						a.gw.switchErr = ""
						a.server.lastErr = ""
					case meshconn.HostStateAuthFailed:
						a.gw.switching = false
						if lastErr != "" {
							a.gw.switchErr = lastErr
							a.server.lastErr = lastErr
						}
					case meshconn.HostStateBackoffWait:
						a.gw.switching = false
						if lastErr != "" {
							a.server.lastErr = lastErr
						}
					}
					a.gw.mu.Unlock()
					if state == meshconn.HostStateOffline || state == meshconn.HostStateAuthFailed {
						a.mobileRuntime().SyncKeepAlive()
					}
					a.invalidateAllWindows()
				})
			},
			OnRefreshAuth: func(rCtx context.Context) (meshconn.HostDialInput, bool) {
				refreshed, rOK := gateway.ResolveSelectedBootstrapGateway(rCtx, store, a.cloudMesh().FetchPeerHosts)
				if !rOK || refreshed.Token == gw.Token {
					return meshconn.HostDialInput{}, false
				}
				gw = refreshed
				return gateway.DialInputForBootstrapGateway(refreshed), true
			},
			OnAuthFailed: func(authErr string) {
				store.SetAuthFailure(gw.ID, true, authErr)
			},
		})
		if gw.AuthFailed && !manualRetry {
			// Respect persisted auth circuit-breaker until credentials update or manual retry.
			hc.SetPaused(true)
		}
		a.gw.mu.Lock()
		a.gw.mobileConnector = hc
		a.gw.mu.Unlock()
		hc.Start(context.Background())
	}()
}

func (a *app) dialMobileBootstrapEndpoint(
	dCtx context.Context,
	ep string,
	store *gateway.BootstrapGatewayStore,
	gw gateway.BootstrapGateway,
	hcPtr **meshconn.HostConnector[*mobileConnectedSession],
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
	a.gw.mu.RLock()
	knownRev := a.gw.localAgentIndex.Revision
	a.gw.mu.RUnlock()
	knownInst := strings.TrimSpace(a.server.status.InstanceID)
	var dialedCli atomic.Pointer[kongrpc.Client]
	cli, err := kongrpc.ConnectControl(dCtx, kongrpc.ClientOptions{
		Endpoint:        ep,
		BearerToken:     rec.Token,
		RelayURL:        rec.RelayURL,
		TLSFingerprint:  rec.TLSFingerprint,
		IrohRelayURL:    rec.IrohRelayURL,
		IrohDirectAddrs: slices.Clone(rec.IrohDirectAddrs),
		ClientLabel:     a.remoteClientLabel(),
		AgentIndexDelta: true,
		Bootstrap: kongrpc.ClientBootstrapOptions{
			OmitArchived:       true,
			OmitMutationIndex:  true,
			KnownIndexRevision: knownRev,
			KnownInstanceID:    knownInst,
			KnownPeerRevisions: a.currentKnownPeerRevisions(),
		},
		ClientKind: "app",
		P2PDial:    a.hostTransportDialer(rec, ep),
		OnEvent: func(ev kongrpc.SequencedEvent) {
			a.handleGatewaySequencedEvent(a.server.gen, ev)
		},
		OnRTT: func(rttMs int) {
			mine := dialedCli.Load()
			if mine == nil || a.activeKongdClient() != mine {
				return
			}
			a.updateActiveGatewayRTT(curGW.ID, int64(rttMs))
			if hcPtr != nil && *hcPtr != nil {
				ep := mine.Endpoint()
				(*hcPtr).ReportLiveRTT(classifyEndpointTransport(ep), ep, rttMs)
			}
		},
		OnDisconnect: func(dErr error) {
			mine := dialedCli.Load()
			if mine == nil || a.activeKongdClient() != mine {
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
	sessCli := gateway.WrapKongdClient(cli)
	bootCtx, bootCancel := context.WithTimeout(dCtx, 10*time.Second)
	boot, bErr := sessCli.Bootstrap(bootCtx)
	bootCancel()
	if bErr != nil {
		_ = sessCli.Close(context.Background())
		return nil, bErr
	}
	return &mobileConnectedSession{cli: sessCli, boot: boot, gw: curGW}, nil
}

func (a *app) notifyMobileSessionLost(err error) {
	if a == nil || a.allowQuit {
		return
	}
	a.gw.mu.RLock()
	hc, _ := a.gw.mobileConnector.(*meshconn.HostConnector[*mobileConnectedSession])
	a.gw.mu.RUnlock()
	if hc != nil {
		hc.NotifySessionLost(err)
		return
	}
	a.startOrUpdateMobileHostConnector(true)
}

func (a *app) triggerMobileAutoConnectIfNeeded() {
	if a == nil || a.allowQuit || a.server.connected || a.server.connecting {
		return
	}
	a.gw.mu.RLock()
	hasConnector := a.gw.mobileConnector != nil
	a.gw.mu.RUnlock()
	if hasConnector {
		return
	}
	a.startOrUpdateMobileHostConnector(false)
}

func (a *app) notifyMobileIngressPresence(state kongproto.NodePresenceState, reason, epoch string, changedAtMs int64) {
	if a == nil || a.allowQuit {
		return
	}
	a.gw.mu.RLock()
	hc, _ := a.gw.mobileConnector.(*meshconn.HostConnector[*mobileConnectedSession])
	a.gw.mu.RUnlock()
	if hc != nil {
		hc.NotifyRemotePresence(state, reason, epoch, changedAtMs)
	}
}

func (a *app) updateMobileConnectorFromBootstrapStore() {
	if a == nil || a.allowQuit {
		return
	}
	a.gw.mu.RLock()
	hc, _ := a.gw.mobileConnector.(*meshconn.HostConnector[*mobileConnectedSession])
	store := a.gw.bootstrapStore
	connID := a.gw.connectorGatewayID
	a.gw.mu.RUnlock()
	if hc == nil || store == nil || strings.TrimSpace(connID) == "" {
		return
	}
	for _, g := range store.List() {
		if strings.EqualFold(g.ID, connID) || (g.HostID != "" && strings.EqualFold(g.HostID, connID)) {
			hc.UpdateInput(gateway.DialInputForBootstrapGateway(g), !g.AuthFailed)
			return
		}
	}
}

func (*app) isTestAutoQuit() bool                       { return false }
func (*app) applyDesktopServerPolicy(*daemonctl.Config) {}
func (*app) stopIsolatedServerIfIdle()                  {}

func (a *app) remoteHostStore() remoteHostStore {
	if cli := a.activeKongdClient(); cli != nil {
		return cli
	}
	return nil
}

func (*app) installRemoteServerOverSSH(_ string, onDone func(error)) {
	if onDone != nil {
		onDone(errors.New("SSH transport is unavailable on mobile"))
	}
}
