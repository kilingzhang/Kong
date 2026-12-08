//go:build ios || android

package gateway

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"

	"kong/internal/agentproto"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
)

func (g *Manager) StartServerRuntime() {
	dir := strings.TrimSpace(ClientDataDir())
	if dir != "" {
		EnsureClientIrohIdentity(dir)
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
	g.StartMobileIngress(false)
	g.host.PairPendingMobileURLIfAny()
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

// bootstrapGatewayPresence is the presence a gateway's card last reported.
func bootstrapGatewayPresence(gw BootstrapGateway) HostPresenceView {
	if gw.Card == nil {
		return HostPresenceView{}
	}
	state, seenMs, reason := gw.Card.EffectivePresence(time.Now())
	return HostPresenceView{
		State:      state,
		Reason:     reason,
		LastSeenMs: seenMs,
		Dormant:    kongproto.IsDormantPresenceState(state),
	}
}

// StartMobileIngress binds the phone's session to the computer the user
// selected (never racing computers, never switching on a disconnect). A
// manual retry also lifts a refused credential.
func (g *Manager) StartMobileIngress(manualRetry bool) {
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
			g.rt.Mu.Lock()
			prev := g.rt.MobileIngress
			g.rt.MobileIngress = nil
			g.rt.IngressGatewayID = ""
			g.rt.Mu.Unlock()
			if prev != nil {
				prev.stop()
			}
			_ = meshconn.SetClientLinkDevices(context.Background(), nil)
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
		prev := g.rt.MobileIngress
		if prev != nil && strings.EqualFold(prev.gatewayID(), gw.ID) {
			g.rt.Mu.Unlock()
			prev.update(gw)
			if manualRetry {
				if prev.isConnected() {
					g.host.PostHubUIUpdate(func() {
						g.rt.Mu.Lock()
						g.rt.Switching = false
						g.rt.SwitchErr = ""
						g.rt.Mu.Unlock()
						g.host.InvalidateAllWindows()
					})
					return
				}
				prev.kick(true)
			}
			return
		}
		switchedGateway := prev != nil
		paused := gw.AuthFailed && !manualRetry
		ing := newMobileIngress(g, store, gw, clientLabel, paused)
		g.rt.MobileIngress = ing
		g.rt.IngressGatewayID = gw.ID
		g.rt.Mu.Unlock()
		if prev != nil {
			prev.stop()
		}

		pres := bootstrapGatewayPresence(gw)
		g.prepareMobileIngressConnectOnMain(gw, switchedGateway, !paused && !pres.Dormant, pres)
		ing.start()
	}()
}

// NotifyMobileSessionLost ends a session that stopped answering and opens a
// new one at once.
func (g *Manager) NotifyMobileSessionLost(err error) {
	if g == nil || g.host.IsAllowQuit() {
		return
	}
	g.rt.Mu.RLock()
	ing := g.rt.MobileIngress
	g.rt.Mu.RUnlock()
	if ing != nil {
		ing.sessionLost(err)
		return
	}
	g.StartMobileIngress(true)
}

func (g *Manager) TriggerMobileAutoConnectIfNeeded() {
	if g == nil || g.host.IsAllowQuit() || g.srv.Connected || g.srv.Connecting {
		return
	}
	g.rt.Mu.RLock()
	hasIngress := g.rt.MobileIngress != nil
	g.rt.Mu.RUnlock()
	if hasIngress {
		return
	}
	g.StartMobileIngress(false)
}

// ProbeMobileIngressIfOffline redials the link to the selected computer at
// once (the app came to the front, or the network changed).
func (g *Manager) ProbeMobileIngressIfOffline() {
	if g == nil || g.host.IsAllowQuit() || g.srv.Connected {
		return
	}
	g.rt.Mu.RLock()
	ing := g.rt.MobileIngress
	g.rt.Mu.RUnlock()
	if ing == nil {
		g.TriggerMobileAutoConnectIfNeeded()
		return
	}
	ing.kick(false)
}

// UpdateMobileIngressFromBootstrapStore hands the selected computer's latest
// roads and credential to the ingress.
func (g *Manager) UpdateMobileIngressFromBootstrapStore() {
	if g == nil || g.host.IsAllowQuit() {
		return
	}
	g.rt.Mu.RLock()
	ing := g.rt.MobileIngress
	store := g.rt.BootstrapStore
	connID := g.rt.IngressGatewayID
	g.rt.Mu.RUnlock()
	if ing == nil || store == nil || strings.TrimSpace(connID) == "" {
		return
	}
	for _, gw := range store.List() {
		if !strings.EqualFold(gw.ID, connID) && (gw.HostID == "" || !strings.EqualFold(gw.HostID, connID)) {
			continue
		}
		ing.update(gw)
		if gw.ID != "" {
			g.rt.Mu.Lock()
			g.rt.IngressGatewayID = gw.ID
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
