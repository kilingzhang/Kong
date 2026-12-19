package gateway

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
)

// The phone goes through whichever of the user's computers is online, the
// one it used last first, unless the user pinned one (docs/specs/devices.md
// 3.10). The ingress keeps the computer it has while it can reach it; once
// it has not reached it for a while, the phone dials the others in turn and
// moves to the first that answers. It moves only to a computer it reached,
// so a phone with no network stays where it is and keeps what it shows.

const (
	// ingressMoveAfter is how long the computer may stay out of reach
	// before the phone looks for another.
	ingressMoveAfter = 10 * time.Second
	// ingressMoveMaxWait caps the wait between looks while none answers.
	ingressMoveMaxWait = 5 * time.Minute
	// ingressMoveProbe is how long one other computer gets to answer.
	ingressMoveProbe = 8 * time.Second
)

// markReachable records whether the computer's link is up. The time it
// went out of reach starts the wait before the phone looks for another.
func (m *mobileIngress) markReachable(up bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case up:
		m.downSince = time.Time{}
	case m.downSince.IsZero():
		m.downSince = time.Now()
		select {
		case m.down <- struct{}{}:
		default:
		}
	}
}

// watchMove calls move once this computer has been out of reach for the
// wait, doubling the wait while move finds none that answers. It ends when
// move moved the phone, or the ingress stops.
func (m *mobileIngress) watchMove(move func() bool) {
	for {
		m.mu.Lock()
		since, wait := m.downSince, m.moveWait
		m.mu.Unlock()
		if since.IsZero() {
			select {
			case <-m.ctx.Done():
				return
			case <-m.down:
			}
			continue
		}
		if left := wait - time.Since(since); left > 0 {
			t := time.NewTimer(left)
			select {
			case <-m.ctx.Done():
				t.Stop()
				return
			case <-m.down:
				t.Stop()
			case <-t.C:
			}
			continue
		}
		if move() {
			return
		}
		m.mu.Lock()
		if !m.downSince.IsZero() {
			m.downSince = time.Now()
		}
		m.moveWait = min(m.moveWait*2, ingressMoveMaxWait)
		m.mu.Unlock()
	}
}

// moveIngressOff dials the user's other computers in turn and moves the
// phone to the first that answers. It reports whether the ingress ended:
// it moved, or it was stopped meanwhile. A pinned computer is never left.
func (g *Manager) moveIngressOff(m *mobileIngress) bool {
	if m.store.PinnedGatewayID() != "" {
		return false
	}
	for _, gw := range g.ingressAlternatives(m.gatewayID(), time.Now()) {
		dev, ok := bootstrapGatewayDevice(gw)
		if !ok {
			continue
		}
		ctx, cancel := context.WithTimeout(m.ctx, ingressMoveProbe)
		_, err := meshconn.ClientLink(ctx, dev)
		cancel()
		if m.ctx.Err() != nil {
			if err == nil {
				meshconn.ReleaseClientLink(dev.Key)
			}
			return true
		}
		if err != nil {
			continue
		}
		m.mu.Lock()
		back := m.downSince.IsZero()
		m.mu.Unlock()
		if back || m.store.PinnedGatewayID() != "" {
			meshconn.ReleaseClientLink(dev.Key)
			return false
		}
		// The new computer's link becomes the ingress's before the probe
		// lets go of it, so it is not dialed twice.
		m.stop()
		pinCtx, pinCancel := context.WithTimeout(context.Background(), ingressMoveProbe)
		_ = meshconn.SetClientLinkDevices(pinCtx, []meshconn.Device{dev})
		pinCancel()
		meshconn.ReleaseClientLink(dev.Key)
		g.host.PostHubUIUpdate(func() {
			if g.host.IsAllowQuit() {
				return
			}
			_ = m.store.Put(gw)
			_ = m.store.SetSelectedGatewayID(gw.ID)
			g.StartMobileIngress(false)
		})
		return true
	}
	return false
}

// ingressAlternatives are the user's other computers the phone can go
// through, those last seen online first and then the ones it used most
// recently. A computer that said it stopped, sleeps, or went offline is
// left out.
func (g *Manager) ingressAlternatives(currentID string, now time.Time) []BootstrapGateway {
	g.rt.Mu.RLock()
	store := g.rt.BootstrapStore
	g.rt.Mu.RUnlock()
	var current BootstrapGateway
	var all []BootstrapGateway
	if store != nil {
		for _, gw := range store.List() {
			if gatewayIs(gw, currentID) {
				current = gw
				continue
			}
			all = append(all, gw)
		}
	}
	for _, rec := range g.RemoteHostsSnapshot() {
		if rec.Disabled {
			continue
		}
		if gw, ok := linkedBootstrapGateway(rec); ok && !gatewayIs(gw, currentID) {
			all = append(all, gw)
		}
	}
	currentKey, _ := bootstrapGatewayKey(current)
	seen := make(map[string]bool, len(all))
	type candidate struct {
		gw     BootstrapGateway
		online bool
	}
	var out []candidate
	for _, gw := range all {
		key, ok := bootstrapGatewayKey(gw)
		if !ok || key == currentKey || seen[key] {
			continue
		}
		online := false
		if gw.Card != nil {
			if kongproto.IsPhoneDeviceKind(gw.Card.Platform) {
				continue
			}
			switch gw.Card.Normalized().Presence.State {
			case kongproto.NodePresenceStopped, kongproto.NodePresenceSleeping, kongproto.NodePresenceOffline:
				continue
			}
			state, _, _ := gw.Card.EffectivePresence(now)
			online = state == kongproto.NodePresenceOnline
		}
		seen[key] = true
		out = append(out, candidate{gw: gw, online: online})
	}
	slices.SortStableFunc(out, func(a, b candidate) int {
		if a.online != b.online {
			if a.online {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(b.gw.LastConnected, a.gw.LastConnected); c != 0 {
			return c
		}
		return strings.Compare(a.gw.ID, b.gw.ID)
	})
	gws := make([]BootstrapGateway, len(out))
	for i, c := range out {
		gws[i] = c.gw
	}
	return gws
}

// IngressPinnedID is the computer the user pinned the phone to, or "" when
// the phone picks one by itself.
func (g *Manager) IngressPinnedID() string {
	if g == nil {
		return ""
	}
	g.rt.Mu.RLock()
	store := g.rt.BootstrapStore
	g.rt.Mu.RUnlock()
	return store.PinnedGatewayID()
}

// PinIngressGateway pins the phone to a computer and goes through it; ""
// lets the phone pick again, moving on at once when its computer is out of
// reach.
func (g *Manager) PinIngressGateway(id string) {
	if g == nil || g.host.IsDesktopPlatform() {
		return
	}
	g.rt.Mu.RLock()
	store := g.rt.BootstrapStore
	ing := g.rt.MobileIngress
	g.rt.Mu.RUnlock()
	if store == nil {
		return
	}
	id = strings.TrimSpace(id)
	if id == "" {
		_ = store.SetPinnedGatewayID("")
		if ing != nil {
			ing.lookNow()
		}
		g.host.InvalidateAllWindows()
		return
	}
	gw, _, ok := g.LookupBootstrapGatewayForSwitch(id)
	if !ok {
		return
	}
	_ = store.Put(gw)
	_ = store.SetPinnedGatewayID(gw.ID)
	g.SwitchIngressGatewayAsync(gw.ID)
}

// lookNow makes a computer that is out of reach count as out of reach long
// enough, so the phone looks for another at once.
func (m *mobileIngress) lookNow() {
	m.mu.Lock()
	if !m.downSince.IsZero() {
		m.downSince = time.Now().Add(-m.moveWait)
	}
	m.mu.Unlock()
	select {
	case m.down <- struct{}{}:
	default:
	}
}
