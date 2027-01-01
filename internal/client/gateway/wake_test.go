package gateway

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"kong/internal/kongproto"
)

func TestWakeUntilUp(t *testing.T) {
	for name, tc := range map[string]struct {
		upAfter time.Duration // zero: never
		sendErr error
		want    bool
		sends   int
		takes   time.Duration
	}{
		"up already":                    {upAfter: -1, want: true, sends: 0, takes: 0},
		"a Mac is back in a moment":     {upAfter: 4 * time.Second, want: true, sends: 2, takes: 6 * time.Second},
		"a PC takes a minute":           {upAfter: 50 * time.Second, want: true, sends: 4, takes: 51 * time.Second},
		"it never comes":                {want: false, sends: 4, takes: 75 * time.Second},
		"no computer could send at all": {sendErr: errors.New("no peer"), want: false, sends: 4, takes: 24 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start, sends, knocks := time.Now(), 0, 0
				got := wakeUntilUp(func() error { sends++; return tc.sendErr }, func() { knocks++ }, func() bool {
					return tc.upAfter != 0 && time.Since(start) >= tc.upAfter
				})
				if took := time.Since(start); got != tc.want || sends != tc.sends || took != tc.takes {
					t.Fatalf("woken %v after %d packets in %v, want %v, %d, %v", got, sends, took, tc.want, tc.sends, tc.takes)
				}
				if want := int(tc.takes / wakeLookEvery); knocks != want {
					t.Fatalf("knocked %d times, want %d", knocks, want)
				}
			})
		})
	}
}

// wakeServer is a computer that is on. It wakes the others.
type wakeServer struct {
	Client
	woken atomic.Int32
	onWOL func(params map[string]any)
}

func (*wakeServer) Connected() bool { return true }
func (*wakeServer) HostID() string  { return "server" }

func (s *wakeServer) CallNode(_ context.Context, _, method string, params, _ any) error {
	if method == "mesh.wol.wake" {
		s.woken.Add(1)
		s.onWOL(params.(map[string]any))
	}
	return nil
}

type wakeHostApp struct {
	Host
	ready atomic.Pointer[string]
}

func (*wakeHostApp) PostHubUIUpdate(fn func())                         { fn() }
func (*wakeHostApp) InvalidateAllWindows()                             {}
func (h *wakeHostApp) NotifyRemoteDesktopNetworkOrHostReady(id string) { h.ready.Store(&id) }

func newWakeManager(srv *wakeServer) (*Manager, *wakeHostApp) {
	rt, host := NewRuntime(), &wakeHostApp{}
	rt.Client = srv
	return NewManager(ManagerConfig{RT: &rt, Host: host}), host
}

// Waking a computer sends what its network card listens to, and tells remote
// control the moment it is back.
func TestWakeDeviceConnectsWhenItIsBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		card := &kongproto.NodeCard{WOLTargets: []kongproto.WOLTarget{{MAC: "00:11:22:33:44:55", Broadcast: "192.0.2.255"}}}
		srv := &wakeServer{}
		g, host := newWakeManager(srv)
		g.srv.Status.NodeCard = card
		g.rt.Hosts = []kongproto.HostRecord{{ID: "host:nas", HostID: "nas", Card: card}}
		node := &MeshNodeState{ServerConnState: ServerConnState{Record: g.rt.Hosts[0]}}
		g.rt.Nodes = map[string]*MeshNodeState{"host:nas": node}
		srv.onWOL = func(params map[string]any) {
			if targets, _ := params["wol_targets"].([]kongproto.WOLTarget); params["node_id"] != "nas" || len(targets) != 1 {
				t.Errorf("asked to wake %v", params)
			}
		}

		g.WakeDevice("nas")
		g.WakeDevice("host:nas") // pressed twice
		time.Sleep(time.Second)
		if got := g.WakeStateOf("nas"); got != WakeTrying || srv.woken.Load() != 1 {
			t.Fatalf("state %q after %d packets", got, srv.woken.Load())
		}
		time.Sleep(time.Second)
		g.rt.Mu.Lock()
		node.Connected = true
		g.rt.Mu.Unlock()
		time.Sleep(wakeLookEvery)
		if got := g.WakeStateOf("nas"); got != WakeIdle {
			t.Fatalf("state %q once it is back", got)
		}
		if id := host.ready.Load(); id == nil || *id != "nas" {
			t.Fatal("remote control was not told that it is back")
		}

		// It falls asleep again and stays so.
		g.rt.Mu.Lock()
		node.Connected = false
		g.rt.Mu.Unlock()
		g.WakeDevice("nas")
		time.Sleep(wakePatience + time.Second)
		if got := g.WakeStateOf("nas"); got != WakeFailed {
			t.Fatalf("state %q after it never came", got)
		}
		time.Sleep(wakeFailedFor)
		if got := g.WakeStateOf("nas"); got != WakeIdle {
			t.Fatalf("state %q long after a try that failed", got)
		}
	})
}

// A computer can be woken while it is out of reach and another one of the
// user's in its network is on.
func TestCanWake(t *testing.T) {
	card := func(broadcast string) *kongproto.NodeCard {
		return &kongproto.NodeCard{WOLTargets: []kongproto.WOLTarget{
			{MAC: "00:11:22:33:44:55", Broadcast: broadcast},
			{MAC: "00:11:22:33:44:55", Broadcast: "255.255.255.255"},
		}}
	}
	const home, office = "192.0.2.255", "198.51.100.255"
	for name, tc := range map[string]struct {
		target, server, other *kongproto.NodeCard
		targetUp, otherUp     bool
		want                  bool
	}{
		"this computer's server is in its network": {target: card(home), server: card(home), want: true},
		"another computer is":                      {target: card(home), server: card(office), other: card(home), otherUp: true, want: true},
		"that other computer is asleep too":        {target: card(home), server: card(office), other: card(home)},
		"nobody is in its network":                 {target: card(home), server: card(office), other: card(office), otherUp: true},
		"it is on":                                 {target: card(home), server: card(home), targetUp: true},
		"it never said how":                        {target: &kongproto.NodeCard{}, server: card(home)},
	} {
		t.Run(name, func(t *testing.T) {
			g, _ := newWakeManager(&wakeServer{})
			g.srv.Status.NodeCard = tc.server
			g.rt.Hosts = []kongproto.HostRecord{
				{ID: "host:nas", HostID: "nas", Card: tc.target},
				{ID: "host:desk", HostID: "desk", Card: tc.other},
			}
			g.rt.Nodes = map[string]*MeshNodeState{
				"host:nas":  {ServerConnState: ServerConnState{Record: g.rt.Hosts[0], Connected: tc.targetUp}},
				"host:desk": {ServerConnState: ServerConnState{Record: g.rt.Hosts[1], Connected: tc.otherUp}},
			}
			for _, id := range []string{"host:nas", "nas"} {
				if got := g.CanWake(id); got != tc.want {
					t.Fatalf("CanWake(%q) = %v, want %v", id, got, tc.want)
				}
			}
			if g.CanWake("somebody else") {
				t.Fatal("a computer that is not known can be woken")
			}
		})
	}
}

// A computer that did not wake can be tried again.
func TestWakesKeepsOneTryPerComputer(t *testing.T) {
	var w wakes
	if !w.begin("nas") || w.begin("nas") {
		t.Fatal("a second try began while the first runs")
	}
	w.end("nas", WakeFailed)
	if got := w.get("nas"); got != WakeFailed {
		t.Fatalf("state = %q, want failed", got)
	}
	if !w.begin("nas") || w.get("nas") != WakeTrying {
		t.Fatal("it cannot be tried again")
	}
	w.end("nas", WakeIdle)
	if got := w.get("nas"); got != WakeIdle {
		t.Fatalf("state = %q, want idle", got)
	}
}
