package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/client/cloudmesh"
	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/testpreview"
	devicesui "kong/internal/ui/devices"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
)

func textsContainSubstr(texts []string, sub string) bool {
	for _, txt := range texts {
		if strings.Contains(txt, sub) {
			return true
		}
	}
	return false
}

func TestDevicesPresenceRemoteHostCardsCalmStatesAndRetryCTA(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)

	now := time.Now()
	stoppedRec := kongproto.HostRecord{ID: "h-stopped", Label: "mac-studio", Endpoints: []string{"https://studio.ts.test"}}
	sleepingRec := kongproto.HostRecord{ID: "h-sleeping", Label: "macbook-air", Endpoints: []string{"https://air.ts.test"}}
	restartingRec := kongproto.HostRecord{ID: "h-restarting", Label: "mac-mini", Endpoints: []string{"https://mini.ts.test"}}
	offlineRec := kongproto.HostRecord{ID: "h-offline", Label: "workstation", Endpoints: []string{"https://ws.ts.test"}}
	authRec := kongproto.HostRecord{
		ID:         "h-auth",
		Label:      "locked-mac",
		Endpoints:  []string{"https://locked.ts.test"},
		AuthFailed: true,
		AuthError:  "HTTP 401 unauthorized",
	}

	a.gw.Mu.Lock()
	a.gw.Hosts = []kongproto.HostRecord{stoppedRec, sleepingRec, restartingRec, offlineRec, authRec}
	a.gw.Nodes["h-stopped"] = &meshNodeState{ServerConnState: serverConnState{
		Record: stoppedRec,
		Presence: hostPresenceView{
			State:      kongproto.NodePresenceStopped,
			LastSeenMs: now.Add(-15 * time.Minute).UnixMilli(),
			Dormant:    true,
		},
		LastErr: "unexpected EOF",
	}}
	a.gw.Nodes["h-sleeping"] = &meshNodeState{ServerConnState: serverConnState{
		Record: sleepingRec,
		Presence: hostPresenceView{
			State:      kongproto.NodePresenceSleeping,
			LastSeenMs: now.Add(-2 * time.Hour).UnixMilli(),
			Dormant:    true,
		},
		LastErr: "connection reset",
	}}
	a.gw.Nodes["h-restarting"] = &meshNodeState{ServerConnState: serverConnState{
		Record:   restartingRec,
		Presence: hostPresenceView{State: kongproto.NodePresenceRestarting},
	}}
	a.gw.Nodes["h-offline"] = &meshNodeState{ServerConnState: serverConnState{
		Record: offlineRec,
		Presence: hostPresenceView{
			State:      kongproto.NodePresenceOffline,
			LastSeenMs: now.Add(-20 * time.Minute).UnixMilli(),
			Dormant:    true,
		},
		LastErr: "dial tcp 10.0.0.5:8421: i/o timeout",
	}}
	a.gw.Nodes["h-auth"] = &meshNodeState{ServerConnState: serverConnState{
		Record:     authRec,
		AuthFailed: true,
		AuthErr:    "HTTP 401 unauthorized",
		LastErr:    "HTTP 401 unauthorized",
	}}
	a.gw.Mu.Unlock()

	view := func(c *ui.Context) {
		p := kit.Colors(c.Theme().Dark)
		_, _, card, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		ui.Column(c).Fill().Background(p.Canvas).Padding(18, 16).Children(func() {
			a.subsystems.devices.RenderRemoteHostsSettings(c, p, card)
		})
	}
	tt := testpreview.NewTester(t, view, 900, 980)
	tt.Frame()

	verifyTheme := func(dark bool, snapName string) {
		tt.SetDark(dark)
		tt.Frame()
		texts := tt.Texts()
		for _, want := range []string{
			"Stopped · Last seen 15m ago",
			"Sleeping · Last seen 2h ago",
			"Restarting…",
			"Offline · Last seen 20m ago",
			"HTTP 401 unauthorized",
		} {
			if !textsContainSubstr(texts, want) {
				t.Fatalf("dark=%v missing %q in %v", dark, want, texts)
			}
		}
		for _, noisy := range []string{"unexpected EOF", "connection reset", "i/o timeout"} {
			if textsContainSubstr(texts, noisy) {
				t.Fatalf("dark=%v normal offline host leaked noisy error %q in %v", dark, noisy, texts)
			}
		}
		if _, ok := tt.AccessByRole(ui.RoleButton, "Retry"); !ok {
			t.Fatalf("dark=%v expected Retry CTA button, got %v", dark, texts)
		}

		pal := kit.Colors(dark)
		checks := []struct {
			label string
			want  ui.Color
		}{
			{"mac-studio · Retry", pal.Muted},
			{"macbook-air · Retry", pal.Muted},
			{"mac-mini · Retry", pal.Warning},
			{"workstation · Retry", pal.Muted},
			{"locked-mac · Retry", pal.Danger},
		}
		for _, ch := range checks {
			dot, ok := tt.AccessByRole(ui.RoleButton, ch.label)
			if !ok {
				t.Fatalf("dark=%v missing status dot button %q", dark, ch.label)
			}
			assertDotColor(t, tt, dot.Bounds, ch.want)
		}
		saveSnapshot(t, tt, snapName)
	}

	verifyTheme(false, "devices-presence-cards-light")
	verifyTheme(true, "devices-presence-cards-dark")
}

func TestDevicesPresenceChatOfflineStripAndMobileOnlineSwitch(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	// 1. Desktop remote session top strip across Stopped / Sleeping / Offline.
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)

	studioRec := kongproto.HostRecord{ID: "host-studio", Label: "Mac Studio", Endpoints: []string{"https://studio.ts.test"}}
	a.gw.Mu.Lock()
	a.gw.Hosts = []kongproto.HostRecord{studioRec}
	a.gw.Nodes["host-studio"] = &meshNodeState{ServerConnState: serverConnState{
		Record: studioRec,
		Presence: hostPresenceView{
			State:      kongproto.NodePresenceStopped,
			LastSeenMs: time.Now().Add(-12 * time.Minute).UnixMilli(),
			Dormant:    true,
		},
	}}
	a.gw.Mu.Unlock()

	deskBlk := &UIBlock{ID: "blk-desk", ServerID: "host-studio"}
	deskView := func(c *ui.Context) {
		tTheme := c.Theme()
		p := kit.Colors(tTheme.Dark)
		tx := a.tx(c)
		tones := a.agentChatTones(tTheme, p)
		ui.Column(c).Fill().Background(p.Canvas).Padding(16).Children(func() {
			a.subsystems.devices.RenderChatHostOfflineStrip(c, devicesui.OfflineStripOpts{
				Palette:       p,
				Tx:            tx,
				CardBorder:    tones.CardBorder,
				TextSecondary: tones.Secondary,
				BlockID:       deskBlk.ID,
				ServerID:      deskBlk.ServerID,
				SidePad:       16,
				ColMaxW:       720,
			})
		})
	}
	deskTester := testpreview.NewTester(t, deskView, 760, 180)
	deskTester.Frame()
	if !textsContainSubstr(deskTester.Texts(), "Mac Studio is stopped · Viewing cached history · Last seen 12m ago") {
		t.Fatalf("expected stopped chat banner, got %v", deskTester.Texts())
	}
	if _, ok := deskTester.AccessByRole(ui.RoleButton, "Check online"); !ok {
		t.Fatalf("expected Check online button in desktop strip, got %v", deskTester.Texts())
	}
	saveSnapshot(t, deskTester, "devices-presence-chat-strip-desktop")

	a.gw.Mu.Lock()
	a.gw.Nodes["host-studio"].Presence.State = kongproto.NodePresenceSleeping
	a.gw.Mu.Unlock()
	deskTester.Frame()
	if !textsContainSubstr(deskTester.Texts(), "Mac Studio is sleeping · Viewing cached history") {
		t.Fatalf("expected sleeping chat banner, got %v", deskTester.Texts())
	}

	a.gw.Mu.Lock()
	a.gw.Nodes["host-studio"].Presence.State = kongproto.NodePresenceOffline
	a.gw.Mu.Unlock()
	deskTester.Frame()
	if !textsContainSubstr(deskTester.Texts(), "Mac Studio is offline · Viewing cached history") {
		t.Fatalf("expected offline chat banner, got %v", deskTester.Texts())
	}

	// 2. Mobile offline ingress + one-tap Switch to Mac mini pill in strip & gateway card.
	mob, _, _, _, mobBlk, _ := newMobileAdaptiveTestApp(t, false)
	mob.prefs.Interface.Language = "en"
	mob.prefs.Interface.Motion = int(kit.MotionOff)
	mob.motion = int(kit.MotionOff)
	mob.server.Connected = false
	mob.server.Connecting = false
	mob.server.LastErr = ""

	store := gateway.NewBootstrapGatewayStore(filepath.Join(t.TempDir(), "bootstrap_gateways.json"), nil)
	_ = store.Put(gateway.BootstrapGateway{
		ID:        "icloud:hostid-studio",
		HostID:    "hostid-studio",
		Label:     "Mac Studio",
		Endpoints: []string{"https://studio.ts.net"},
		Source:    "icloud",
		Token:     "tok-studio",
	})
	miniCard := kongproto.NodeCard{
		HostID: "hostid-mini",
		Label:  "Mac mini",
		TLSFP:  "fp-mini",
		Presence: kongproto.NodePresence{
			State:         kongproto.NodePresenceOnline,
			HeartbeatAtMs: time.Now().UnixMilli(),
		},
	}
	_ = store.Put(gateway.BootstrapGateway{
		ID:             "icloud:hostid-mini",
		HostID:         "hostid-mini",
		Label:          "Mac mini",
		Endpoints:      []string{"https://mini.ts.net"},
		TLSFingerprint: "fp-mini",
		Card:           &miniCard,
		Source:         "icloud",
		Token:          "tok-mini",
	})
	_ = store.SetSelectedGatewayID("icloud:hostid-studio")

	mob.gw.Mu.Lock()
	mob.gw.BootstrapStore = store
	mob.gw.ActiveGatewayID = "icloud:hostid-studio"
	mob.gw.ActiveGatewayLabel = "Mac Studio"
	mob.gw.IngressPresence = hostPresenceView{
		State:      kongproto.NodePresenceStopped,
		LastSeenMs: time.Now().Add(-8 * time.Minute).UnixMilli(),
		Dormant:    true,
	}
	mob.gw.Mu.Unlock()
	cm := mob.cloudMesh()
	cm.Mu.Lock()
	cm.Registry = []cloudmesh.CloudRegistryHost{{
		HostID:         "hostid-mini",
		Label:          "Mac mini",
		Endpoints:      []string{"https://mini.ts.net"},
		TLSFingerprint: "fp-mini",
		Token:          "tok-mini",
		Card:           miniCard,
	}}
	cm.Mu.Unlock()

	mobBlk.ServerID = ""
	mob.settings.Navigate(settingsui.CategoryIndex("devices"))
	mob.settings.NavigateSubpage("")
	mobView := func(c *ui.Context) {
		tTheme := c.Theme()
		p := kit.Colors(tTheme.Dark)
		_, _, card, _, _, _, _, _ := kit.SettingsSurfacesFor(tTheme)
		tx := mob.tx(c)
		tones := mob.agentChatTones(tTheme, p)
		ui.Column(c).Fill().Background(p.Canvas).Padding(12).Gap(16).Children(func() {
			mob.subsystems.devices.RenderChatHostOfflineStrip(c, devicesui.OfflineStripOpts{
				Palette:       p,
				Tx:            tx,
				CardBorder:    tones.CardBorder,
				TextSecondary: tones.Secondary,
				BlockID:       mobBlk.ID,
				ServerID:      mobBlk.ServerID,
				SidePad:       12,
				ColMaxW:       396,
			})
			mob.subsystems.devices.RenderDevicesSettings(c, p, card)
		})
	}
	mobTester := testpreview.NewTester(t, mobView, 430, 860)
	mobTester.Frame()

	mobTexts := mobTester.Texts()
	for _, want := range []string{
		"Mac Studio is stopped · Viewing cached history · Last seen 8m ago",
		"Stopped · Last seen 8m ago",
		"Switch to Mac mini",
		"Check online",
		"Retry",
	} {
		if !textsContainSubstr(mobTexts, want) {
			t.Fatalf("mobile offline view missing %q in %v", want, mobTexts)
		}
	}
	saveSnapshot(t, mobTester, "devices-presence-mobile-switch")

	if err := mobTester.Click("Switch to Mac mini"); err != nil {
		t.Fatalf("click Switch to Mac mini: %v", err)
	}
	if got := store.SelectedGatewayID(); got != "icloud:hostid-mini" {
		t.Fatalf("expected SelectedGatewayID to switch to icloud:hostid-mini, got %q", got)
	}
}

func TestWakeIdleRemoteHostConnectSkipsStoppedAndProbesUncertainOnce(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	gw := newFakeGateway("host:local")
	a.setTestGateway(gw)

	a.gw.Mu.Lock()
	a.gw.Nodes["host-stopped"] = &meshNodeState{ServerConnState: serverConnState{
		Record:   kongproto.HostRecord{ID: "host-stopped"},
		Presence: hostPresenceView{State: kongproto.NodePresenceStopped, Dormant: true},
	}}
	a.gw.Nodes["host-sleeping"] = &meshNodeState{ServerConnState: serverConnState{
		Record:   kongproto.HostRecord{ID: "host-sleeping"},
		Presence: hostPresenceView{State: kongproto.NodePresenceSleeping, Dormant: true},
	}}
	a.gw.Nodes["host-disabled"] = &meshNodeState{ServerConnState: serverConnState{
		Record:   kongproto.HostRecord{ID: "host-disabled", Disabled: true},
		Presence: hostPresenceView{State: kongproto.NodePresenceOffline, Dormant: true},
	}}
	a.gw.Nodes["host-auth"] = &meshNodeState{ServerConnState: serverConnState{
		Record:     kongproto.HostRecord{ID: "host-auth"},
		AuthFailed: true,
		Presence:   hostPresenceView{State: kongproto.NodePresenceOffline, Dormant: true},
	}}
	a.gw.Nodes["host-connected"] = &meshNodeState{ServerConnState: serverConnState{
		Record:    kongproto.HostRecord{ID: "host-connected"},
		Connected: true,
		Presence:  hostPresenceView{State: kongproto.NodePresenceOnline},
	}}
	a.gw.Nodes["host-uncertain"] = &meshNodeState{ServerConnState: serverConnState{
		Record:   kongproto.HostRecord{ID: "host-uncertain"},
		Presence: hostPresenceView{State: kongproto.NodePresenceOffline, Dormant: true},
	}}
	a.gw.Mu.Unlock()

	for _, id := range []string{"host-stopped", "host-sleeping", "host-disabled", "host-auth", "host-connected"} {
		a.gwMgr().WakeIdleRemoteHostConnect(id)
	}
	time.Sleep(40 * time.Millisecond)
	if n := gw.CallCount("mesh.peers.reconcile"); n != 0 {
		t.Fatalf("expected 0 reconcile calls for skipped host states, got %d (%+v)", n, gw.Calls())
	}

	a.gwMgr().WakeIdleRemoteHostConnect("host-uncertain")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && gw.CallCount("mesh.peers.reconcile") == 0 {
		time.Sleep(15 * time.Millisecond)
	}
	if n := gw.CallCount("mesh.peers.reconcile"); n != 1 {
		t.Fatalf("expected 1 reconcile call for uncertain offline host, got %d", n)
	}

	// Second immediate session click must stay throttled.
	a.gwMgr().WakeIdleRemoteHostConnect("host-uncertain")
	time.Sleep(40 * time.Millisecond)
	if n := gw.CallCount("mesh.peers.reconcile"); n != 1 {
		t.Fatalf("expected throttle to suppress repeat reconcile call, got %d", n)
	}

	var params kongrpc.MeshPeersReconcileInput
	for _, call := range gw.Calls() {
		if call.Method != "mesh.peers.reconcile" {
			continue
		}
		if err := json.Unmarshal(call.Params, &params); err != nil {
			t.Fatalf("unmarshal reconcile params: %v", err)
		}
	}
	if params.HostID != "host-uncertain" || !params.ProbeOnce {
		t.Fatalf("expected host_id=host-uncertain probe_once=true, got %+v", params)
	}
}
