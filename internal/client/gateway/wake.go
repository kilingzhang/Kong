package gateway

import (
	"context"
	"strings"
	"sync"
	"time"

	"kong/internal/kongproto"
	"kong/internal/pathfmt"
)

// Waking a computer that sleeps. The packet that does it only travels inside
// one network, so another of the user's computers there, one that is awake,
// has to send it (mesh.wol.wake).

// WakeState is how waking a computer goes.
type WakeState string

const (
	WakeIdle   WakeState = ""
	WakeTrying WakeState = "trying"
	WakeFailed WakeState = "failed"
)

const (
	// wakePatience is how long a computer gets to come back. A Mac takes a few
	// seconds, a PC that starts from hibernation up to a minute.
	wakePatience = 75 * time.Second
	// wakeLookEvery is how often Kong knocks to see whether it is back. A
	// computer that rests is not asked again on its own for a long while.
	wakeLookEvery = 3 * time.Second
	// wakeFailedFor is how long a try that failed is news.
	wakeFailedFor = 5 * time.Minute
)

// wakeSends are the moments a packet goes out. One may get lost, and a network
// card that has just fallen asleep misses the first.
var wakeSends = []time.Duration{0, 3 * time.Second, 9 * time.Second, 24 * time.Second}

// wakes are the computers being woken, by wakeKey.
type wakes struct {
	mu   sync.Mutex
	last map[string]wake
}

type wake struct {
	state WakeState
	since time.Time
}

func (w *wakes) get(key string) WakeState {
	w.mu.Lock()
	defer w.mu.Unlock()
	last := w.last[key]
	if last.state == WakeFailed && time.Since(last.since) > wakeFailedFor {
		return WakeIdle
	}
	return last.state
}

// begin reports false when the computer is being woken already.
func (w *wakes) begin(key string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.last[key].state == WakeTrying {
		return false
	}
	if w.last == nil {
		w.last = make(map[string]wake)
	}
	w.last[key] = wake{state: WakeTrying, since: time.Now()}
	return true
}

func (w *wakes) end(key string, state WakeState) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.last[key] = wake{state: state, since: time.Now()}
}

// wakeHost finds the computer serverID names, by its ID or its host ID.
func (g *Manager) wakeHost(serverID string) (kongproto.HostRecord, bool) {
	id := strings.TrimSpace(serverID)
	if id == "" {
		return kongproto.HostRecord{}, false
	}
	for _, rec := range g.RemoteHostsSnapshot() {
		if strings.EqualFold(rec.ID, id) || strings.EqualFold(rec.HostID, id) {
			return rec, true
		}
	}
	return kongproto.HostRecord{}, false
}

func wakeKey(rec kongproto.HostRecord) string {
	return strings.ToLower(pathfmt.FirstNonEmptyString(rec.HostID, rec.ID))
}

// hostIsUp reports whether the computer can be reached now.
func (g *Manager) hostIsUp(rec kongproto.HostRecord) bool {
	conn, ok := g.RemoteConnSnapshot(rec.ID)
	return ok && conn.Connected
}

// CanWake reports whether a computer that is out of reach can be woken: it told
// how, and another of the user's computers in its network is on.
func (g *Manager) CanWake(serverID string) bool {
	rec, ok := g.wakeHost(serverID)
	if !ok || rec.Disabled || rec.Card == nil || len(rec.Card.WOLTargets) == 0 ||
		!g.HasControlBackendFor(LocalServerID) || g.hostIsUp(rec) {
		return false
	}
	helps := func(card *kongproto.NodeCard) bool {
		return card != nil && len(kongproto.SharedWakeTargets(card.WOLTargets, rec.Card.WOLTargets)) > 0
	}
	if helps(g.srv.Status.NodeCard) {
		return true
	}
	for _, other := range g.RemoteHostsSnapshot() {
		if wakeKey(other) != wakeKey(rec) && helps(other.Card) && g.hostIsUp(other) {
			return true
		}
	}
	return false
}

// WakeStateOf tells how waking a computer goes.
func (g *Manager) WakeStateOf(serverID string) WakeState {
	rec, ok := g.wakeHost(serverID)
	if !ok {
		return WakeIdle
	}
	state := g.waking.get(wakeKey(rec))
	if state == WakeFailed && g.hostIsUp(rec) {
		return WakeIdle
	}
	return state
}

// WakeDevice wakes a computer and connects to it once it is back. It does
// nothing while that is under way.
func (g *Manager) WakeDevice(serverID string) {
	rec, ok := g.wakeHost(serverID)
	if !ok || !g.CanWake(serverID) || !g.waking.begin(wakeKey(rec)) {
		return
	}
	g.host.InvalidateAllWindows()
	go func() {
		send := func() error {
			return g.CallServerNode(context.Background(), LocalServerID, "mesh.wol.wake", map[string]any{
				"node_id":     pathfmt.FirstNonEmptyString(rec.HostID, rec.ID),
				"label":       rec.Label,
				"wol_targets": rec.Card.WOLTargets,
			}, nil)
		}
		state := WakeFailed
		if wakeUntilUp(send, func() { g.probeRemoteHost(rec.ID) }, func() bool { return g.hostIsUp(rec) }) {
			state = WakeIdle
		}
		g.host.PostHubUIUpdate(func() {
			g.waking.end(wakeKey(rec), state)
			if state == WakeIdle {
				g.host.NotifyRemoteDesktopNetworkOrHostReady(pathfmt.FirstNonEmptyString(rec.HostID, rec.ID))
			}
			g.host.InvalidateAllWindows()
		})
	}()
}

// wakeUntilUp sends the packets and knocks until the computer is up. It gives
// up at once when no packet could be sent at all.
func wakeUntilUp(send func() error, knock func(), up func() bool) bool {
	start := time.Now()
	sent, sends := false, wakeSends
	for !up() {
		if len(sends) > 0 && time.Since(start) >= sends[0] {
			sends = sends[1:]
			if send() == nil {
				sent = true
			}
		}
		if !sent && len(sends) == 0 || time.Since(start) >= wakePatience {
			return false
		}
		knock()
		time.Sleep(wakeLookEvery)
	}
	return true
}
