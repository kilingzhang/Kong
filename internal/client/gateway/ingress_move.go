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
// it has not reached it for a while, the phone dials the others and moves to
// the first that answers. It moves only to a computer it reached, so a phone
// with no network stays where it is and keeps what it shows.

const (
	// ingressMoveAfter is how long the computer may stay out of reach
	// before the phone looks for another.
	ingressMoveAfter = 10 * time.Second
	// ingressMoveMaxWait caps the wait between looks while none answers.
	ingressMoveMaxWait = 5 * time.Minute
	// ingressMoveProbe is how long one other computer gets to answer, and
	// ingressMoveNext how long the phone waits for it before it dials the
	// next one beside it.
	ingressMoveProbe = 8 * time.Second
	ingressMoveNext  = 500 * time.Millisecond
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

// moveIngressOff dials the user's other computers and moves the phone to the
// first that answers. It reports whether the ingress ended: it moved, or it
// was stopped meanwhile. A pinned computer is never left.
func (g *Manager) moveIngressOff(m *mobileIngress) bool {
	if m.store.PinnedGatewayID() != "" {
		return false
	}
	var gws []BootstrapGateway
	var devs []meshconn.Device
	for _, gw := range g.ingressAlternatives(m.gatewayID(), time.Now()) {
		if dev, ok := bootstrapGatewayDevice(gw); ok {
			gws, devs = append(gws, gw), append(devs, dev)
		}
	}
	first := firstToAnswer(m.ctx, len(devs), func(ctx context.Context, i int) bool {
		_, err := meshconn.ClientLink(ctx, devs[i])
		return err == nil
	}, func(i int) { meshconn.ReleaseClientLink(devs[i].Key) })
	if m.ctx.Err() != nil {
		if first >= 0 {
			meshconn.ReleaseClientLink(devs[first].Key)
		}
		return true
	}
	if first < 0 {
		return false
	}
	gw, dev := gws[first], devs[first]
	m.mu.Lock()
	back := m.downSince.IsZero()
	m.mu.Unlock()
	if back || m.store.PinnedGatewayID() != "" {
		meshconn.ReleaseClientLink(dev.Key)
		return false
	}
	// The new computer's link becomes the ingress's before the probe lets go
	// of it, so it is not dialed twice.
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

// firstToAnswer dials n computers in their order, the next one once those
// before it have failed or not answered for a while, and returns the first
// that answers, or -1. release lets go of any other that answered.
func firstToAnswer(ctx context.Context, n int, dial func(ctx context.Context, i int) bool, release func(i int)) int {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type answer struct {
		i  int
		ok bool
	}
	answers := make(chan answer, n)
	started, open, first := 0, 0, -1
	next := time.NewTimer(0)
	defer next.Stop()
	for first < 0 && (started < n || open > 0) {
		if open == 0 {
			next.Reset(0)
		}
		select {
		case <-next.C:
			if started == n {
				continue
			}
			i := started
			started, open = started+1, open+1
			go func() {
				dialCtx, dialed := context.WithTimeout(ctx, ingressMoveProbe)
				defer dialed()
				answers <- answer{i, dial(dialCtx, i)}
			}()
			next.Reset(ingressMoveNext)
		case a := <-answers:
			open--
			if a.ok {
				first = a.i
			}
		}
	}
	go func() {
		for range open {
			if a := <-answers; a.ok {
				release(a.i)
			}
		}
	}()
	return first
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
