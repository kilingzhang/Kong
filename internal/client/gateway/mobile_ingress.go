package gateway

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"kong/internal/irohp2p"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
	"kong/locales"
)

// mobileIngress keeps the phone's session with the computer the user
// selected. The phone's link owner keeps the one link to that computer up;
// the ingress waits for the link and opens the session on it. The session's
// events stream reopens by itself after a drop; the ingress opens a new
// session only when the computer refuses it or loses its state and cannot be
// fetched again. It never moves to another computer on its own.
type mobileIngress struct {
	g     *Manager
	store *BootstrapGatewayStore
	label func(context.Context) string

	ctx    context.Context
	cancel context.CancelFunc
	wake   chan struct{}

	mu        sync.Mutex
	gw        BootstrapGateway
	paused    bool // the computer refused the credential: wait for a new one or a retry
	connected bool
	shown     ingressState
}

// ingressState is what the ingress last showed.
type ingressState int

const (
	ingressNone ingressState = iota
	// ingressConnecting: the link is being dialed, or the session is opening.
	ingressConnecting
	// ingressUnreachable: no road to the computer works right now; the link
	// owner redials on its schedule.
	ingressUnreachable
	// ingressRetrying: the link is up but the session failed; it is opened
	// again on the session schedule.
	ingressRetrying
	// ingressAuthFailed: the computer refused the credential.
	ingressAuthFailed
)

func newMobileIngress(g *Manager, store *BootstrapGatewayStore, gw BootstrapGateway, label func(context.Context) string, paused bool) *mobileIngress {
	ctx, cancel := context.WithCancel(context.Background())
	return &mobileIngress{
		g:      g,
		store:  store,
		label:  label,
		ctx:    ctx,
		cancel: cancel,
		wake:   make(chan struct{}, 1),
		gw:     gw,
		paused: paused,
	}
}

func (m *mobileIngress) start() { go m.run() }

// stop ends the ingress and closes its session.
func (m *mobileIngress) stop() { m.cancel() }

func (m *mobileIngress) gatewayID() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.gw.ID
}

func (m *mobileIngress) isConnected() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.connected
}

// kick redials the link and retries the session at once; a manual retry also
// lifts a refused credential.
func (m *mobileIngress) kick(manual bool) {
	m.mu.Lock()
	if manual {
		m.paused = false
	}
	key, _ := bootstrapGatewayKey(m.gw)
	m.mu.Unlock()
	if key != "" {
		meshconn.KickClientLink(key)
	}
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// update takes the gateway's latest roads and credential. A new credential
// lifts a refusal unless the store still marks it refused.
func (m *mobileIngress) update(gw BootstrapGateway) {
	m.mu.Lock()
	tokenChanged := gw.Token != "" && gw.Token != m.gw.Token
	m.gw = gw
	if tokenChanged && !gw.AuthFailed {
		m.paused = false
	}
	m.mu.Unlock()
	go m.pin()
	if tokenChanged {
		m.kick(false)
	}
}

// pin keeps the link to the selected computer up, on its latest roads.
func (m *mobileIngress) pin() {
	m.mu.Lock()
	dev, ok := bootstrapGatewayDevice(m.gw)
	m.mu.Unlock()
	if !ok || m.ctx.Err() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(m.ctx, 15*time.Second)
	defer cancel()
	_ = meshconn.SetClientLinkDevices(ctx, []meshconn.Device{dev})
}

func (m *mobileIngress) run() {
	ctx := m.ctx
	m.pin()
	attempt := 0
	for ctx.Err() == nil {
		m.mu.Lock()
		gw, paused := m.gw, m.paused
		m.mu.Unlock()
		key, ok := bootstrapGatewayKey(gw)
		if paused || !ok {
			if !m.waitWake(ctx, 0) {
				return
			}
			continue
		}
		link := meshconn.PinnedClientLink(key)
		if !m.waitLinkUp(ctx, link) {
			return
		}
		m.show(ingressConnecting, "")
		sess, boot, ended, err := m.open(ctx, gw, key, link)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if kongrpc.IsAuthRejection(err) {
				if m.refreshCredential(ctx, gw) {
					attempt = 0
					continue
				}
				m.authRejected(gw, err)
				continue
			}
			m.show(ingressRetrying, err.Error())
			if !m.waitWake(ctx, meshconn.SessionRetryDelay(attempt)) {
				return
			}
			attempt++
			continue
		}
		attempt = 0
		m.onConnected(sess, boot, gw, link)
		sessCtx, endSession := context.WithCancel(ctx)
		go m.g.uploadJournal(sessCtx, sess.RawClient(), m.label)
		lostErr := m.waitSessionEnd(ctx, gw, link, ended)
		endSession()
		m.mu.Lock()
		m.connected = false
		m.shown = ingressNone
		m.mu.Unlock()
		_ = sess.Close(context.Background())
		if ctx.Err() != nil {
			return
		}
		m.g.onMobileIngressLost(lostErr)
		if kongrpc.IsAuthRejection(lostErr) {
			if !m.refreshCredential(ctx, gw) {
				m.authRejected(gw, lostErr)
			}
		}
	}
}

// waitSessionEnd waits until the session cannot go on, keeping the shown
// path, round trip time and loss current from the link meanwhile.
func (m *mobileIngress) waitSessionEnd(ctx context.Context, gw BootstrapGateway, link meshconn.Link, ended <-chan error) error {
	t := time.NewTicker(ingressRTTRefresh)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-ended:
			return err
		case <-t.C:
			if info, ok := meshconn.LinkPath(link); ok {
				m.g.UpdateActiveGatewayLink(gw.ID, info.PathKind, info.RTTMs, selectedPathLoss(info))
			}
		}
	}
}

// selectedPathLoss is the loss on the path a link's traffic takes.
func selectedPathLoss(info irohp2p.ConnInfo) int64 {
	for _, p := range info.Paths {
		if p.Selected {
			return p.LossPermille
		}
	}
	return 0
}

// ingressRTTRefresh is how often the shown path, round trip time and loss
// follow the link.
const ingressRTTRefresh = 10 * time.Second

// waitWake waits for a kick, for d when it is not zero, or until ctx ends.
func (m *mobileIngress) waitWake(ctx context.Context, d time.Duration) bool {
	var timer <-chan time.Time
	if d > 0 {
		t := time.NewTimer(d)
		defer t.Stop()
		timer = t.C
	}
	select {
	case <-ctx.Done():
		return false
	case <-m.wake:
	case <-timer:
	}
	return true
}

// waitLinkUp waits until the link carries streams, showing whether it is
// being dialed or unreachable meanwhile.
func (m *mobileIngress) waitLinkUp(ctx context.Context, link meshconn.Link) bool {
	for {
		changed := meshconn.LinkStateChanged(link)
		switch link.State() {
		case meshconn.LinkUp:
			return true
		case meshconn.LinkConnecting:
			m.show(ingressConnecting, "")
		case meshconn.LinkUpdateRequired:
			m.show(ingressUnreachable, locales.IngressNeedsKongUpdate())
		default:
			m.show(ingressUnreachable, "")
		}
		select {
		case <-ctx.Done():
			return false
		case <-changed:
		case <-m.wake:
			meshconn.KickClientLink(link.Peer())
		}
	}
}

// open opens the session on the link and bootstraps it. ended receives the
// reason once the session cannot go on.
func (m *mobileIngress) open(ctx context.Context, gw BootstrapGateway, key string, link meshconn.Link) (Client, kongrpc.BootstrapOutput, <-chan error, error) {
	g := m.g
	g.rt.Mu.RLock()
	knownRev := g.rt.LocalAgentIndex.Revision
	needLegacyPrefs := g.rt.NeedLegacyDevicePreferences
	g.rt.Mu.RUnlock()
	knownInst := strings.TrimSpace(g.srv.Status.InstanceID)
	var device *kongproto.PairingDeviceProof
	if gw.Source != "icloud" {
		// A manually paired credential is bound to this app when it connects.
		device, _ = PairingDeviceProof(kongproto.PairingProofConnection, gw.Token)
	}
	var dialed atomic.Pointer[kongrpc.Client]
	ended := make(chan error, 1)
	end := func(err error) {
		select {
		case ended <- err:
		default:
		}
	}
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Endpoint:        kongproto.FormatIrohP2PEndpoint(key),
		Link:            link,
		BearerToken:     gw.Token,
		ClientLabel:     m.label(ctx),
		PairingDevice:   device,
		AgentIndexDelta: true,
		Bootstrap: kongrpc.ClientBootstrapOptions{
			OmitArchived:                true,
			OmitMutationIndex:           true,
			KnownIndexRevision:          knownRev,
			KnownInstanceID:             knownInst,
			KnownPeerRevisions:          g.CurrentKnownPeerRevisions(),
			NeedLegacyDevicePreferences: needLegacyPrefs,
		},
		ClientKind: "app",
		OnFlood: func(rec kongrpc.FloodRecord) {
			g.recordFlood(rec)
			g.phoneJournal().AddLink(rec.Entry(key))
		},
		OnPause: func(rec kongrpc.PauseRecord) {
			g.recordPause(rec)
			g.phoneJournal().AddLink(rec.Entry(key))
		},
		OnRequest: func(rec kongrpc.RequestRecord) {
			g.recordPhoneRequest(key, rec)
		},
		OnEvent: func(ev kongrpc.SequencedEvent) {
			g.HandleGatewayClientEvent(dialed.Load(), ev)
		},
		OnDisconnect: func(dErr error) {
			if mine := dialed.Load(); mine != nil {
				g.onMobileStreamDown(mine, dErr)
			}
		},
		OnReconnect: func(reset bool) {
			mine := dialed.Load()
			if mine == nil {
				return
			}
			if !reset {
				g.onMobileStreamUp(mine)
				return
			}
			go func() {
				bootCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
				boot, bErr := mine.Bootstrap(bootCtx)
				cancel()
				if bErr != nil {
					end(fmt.Errorf("refetch after reset: %w", bErr))
					return
				}
				g.host.PostHubUIUpdate(func() {
					if g.ActiveKongdClient() == mine && !g.host.IsAllowQuit() {
						g.ApplyResetBootstrap(boot)
					}
				})
			}()
		},
		OnReopenError: func(rErr error) {
			if kongrpc.IsAuthRejection(rErr) {
				end(rErr)
			}
		},
	})
	if err != nil {
		return nil, kongrpc.BootstrapOutput{}, nil, err
	}
	dialed.Store(cli)
	sess := WrapKongdClient(cli)
	bootCtx, bootCancel := context.WithTimeout(ctx, 10*time.Second)
	boot, err := sess.Bootstrap(bootCtx)
	bootCancel()
	if err != nil {
		_ = sess.Close(context.Background())
		return nil, kongrpc.BootstrapOutput{}, nil, err
	}
	return sess, boot, ended, nil
}

// refreshCredential looks for a newer credential for the gateway (iCloud
// hands out a new one when the computer rotates it).
func (m *mobileIngress) refreshCredential(ctx context.Context, gw BootstrapGateway) bool {
	rCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	refreshed, ok := ResolveSelectedBootstrapGateway(rCtx, m.store, m.g.host.FetchCloudMeshPeerHosts)
	if !ok || !strings.EqualFold(refreshed.ID, gw.ID) || refreshed.Token == "" || refreshed.Token == gw.Token {
		return false
	}
	m.mu.Lock()
	m.gw = refreshed
	m.mu.Unlock()
	return true
}

func (m *mobileIngress) authRejected(gw BootstrapGateway, err error) {
	m.store.SetAuthFailure(gw.ID, true, err.Error())
	m.mu.Lock()
	m.paused = true
	m.mu.Unlock()
	m.show(ingressAuthFailed, err.Error())
}

func (m *mobileIngress) onConnected(sess Client, boot kongrpc.BootstrapOutput, gw BootstrapGateway, link meshconn.Link) {
	m.mu.Lock()
	m.connected = true
	m.shown = ingressNone
	m.mu.Unlock()
	updated := gw
	updated.AuthFailed = false
	updated.AuthError = ""
	updated.LastConnected = time.Now().UnixMilli()
	_ = m.store.Put(updated)
	var route string
	var rttMs int64
	if info, ok := meshconn.LinkPath(link); ok {
		route, rttMs = info.PathKind, info.RTTMs
	}
	g := m.g
	g.host.PostHubUIUpdate(func() {
		if m.ctx.Err() != nil {
			_ = sess.Close(context.Background())
			return
		}
		g.rt.Mu.Lock()
		g.rt.Switching = false
		g.rt.SwitchErr = ""
		g.rt.IngressPresence = HostPresenceView{
			State:      kongproto.NodePresenceOnline,
			LastSeenMs: time.Now().UnixMilli(),
		}
		g.rt.Mu.Unlock()
		g.ApplyConnectedGateway(sess, boot, updated.ID, updated.Label, route, rttMs)
	})
}

// show posts an ingress state to the UI when it changed.
func (m *mobileIngress) show(state ingressState, errText string) {
	m.mu.Lock()
	if m.shown == state && state != ingressRetrying && state != ingressAuthFailed {
		m.mu.Unlock()
		return
	}
	m.shown = state
	m.mu.Unlock()
	g := m.g
	g.host.PostHubUIUpdate(func() {
		if m.ctx.Err() != nil || g.host.IsAllowQuit() {
			return
		}
		prevConnecting := g.srv.Connecting
		prevLastErr := g.srv.LastErr
		g.srv.Connecting = state == ingressConnecting
		g.rt.Mu.Lock()
		prevSwitching := g.rt.Switching
		prevSwitchErr := g.rt.SwitchErr
		switch state {
		case ingressUnreachable:
			g.rt.Switching = false
			g.rt.SwitchErr = ""
			g.srv.LastErr = errText
		case ingressRetrying:
			g.rt.Switching = false
			g.srv.LastErr = errText
		case ingressAuthFailed:
			g.rt.Switching = false
			g.rt.SwitchErr = errText
			g.srv.LastErr = errText
		}
		changed := prevConnecting != g.srv.Connecting ||
			prevSwitching != g.rt.Switching ||
			prevSwitchErr != g.rt.SwitchErr ||
			prevLastErr != g.srv.LastErr
		g.rt.Mu.Unlock()
		if state == ingressUnreachable || state == ingressAuthFailed {
			g.host.SyncKeepAlive()
		}
		if changed {
			g.host.InvalidateAllWindows()
		}
	})
}

// onMobileStreamDown shows that the session's events stream dropped; it
// reopens by itself and the session's state stays.
func (g *Manager) onMobileStreamDown(cli *kongrpc.Client, err error) {
	g.host.PostHubUIUpdate(func() {
		if g.ActiveKongdClient() != cli || g.host.IsAllowQuit() {
			return
		}
		g.srv.Connected = false
		g.srv.ConnLife.Lost = true
		if err != nil {
			g.srv.LastErr = err.Error()
		}
		g.host.InvalidateAllWindows()
	})
}

// onMobileStreamUp takes the session back after its events stream reopened
// with every event it missed.
func (g *Manager) onMobileStreamUp(cli *kongrpc.Client) {
	g.host.PostHubUIUpdate(func() {
		if g.ActiveKongdClient() != cli || g.host.IsAllowQuit() {
			return
		}
		g.srv.Connected = true
		g.srv.Connecting = false
		g.srv.ConnLife.Lost = false
		g.srv.ConnLife.Resumed = true
		g.srv.LastErr = ""
		g.FlushServerEdits()
		g.profileSync().FlushPending()
		g.host.OnGatewayConnectedFlush()
		g.host.SyncKeepAlive()
		g.host.InvalidateAllWindows()
	})
}

// onMobileIngressLost shows that the session with the selected computer
// ended. A computer that said it is stopping or going to sleep is shown as
// such rather than as lost.
func (g *Manager) onMobileIngressLost(err error) {
	g.host.PostHubUIUpdate(func() {
		if g.host.IsAllowQuit() {
			return
		}
		g.rt.Mu.RLock()
		pState := g.rt.IngressPresence.State
		g.rt.Mu.RUnlock()
		resting := pState == kongproto.NodePresenceStopped || pState == kongproto.NodePresenceSleeping
		g.srv.Connected = false
		g.srv.ConnLife.Lost = !resting
		if resting {
			g.srv.LastErr = ""
		} else if err != nil {
			g.srv.LastErr = err.Error()
		}
		g.host.OnAgentServerDisconnected()
		g.host.OnTerminalsServerDisconnected()
		g.host.SyncKeepAlive()
		g.host.InvalidateAllWindows()
	})
}
