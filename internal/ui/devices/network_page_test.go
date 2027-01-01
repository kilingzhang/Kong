package devices

import (
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/transport/p2p"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// networkJargon is the words of docs/specs/devices.md 3.1 that only
// Connection Details and Copy Report may use.
var networkJargon = regexp.MustCompile(`(?i)\b(pair|paired|pairing|trust|trusted|credential|credentials|token|grant|grants|machine|host|hosts|node|nodes|local|ingress|mesh|p2p|iroh|udp|target device|execution device)\b`)

// allowedJargon is the texts the spec names with one of those words.
var allowedJargon = []string{"Import SSH Hosts…"}

func assertNoNetworkJargon(t *testing.T, texts []string) {
	t.Helper()
	for _, s := range texts {
		if slices.Contains(allowedJargon, s) {
			continue
		}
		if w := networkJargon.FindString(s); w != "" {
			t.Errorf("the Network page says %q in %q", w, s)
		}
	}
}

func TestNetworkStatusLine(t *testing.T) {
	tx := newFakeHost().Msg()
	for _, tc := range []struct {
		s    networkSummary
		want string
	}{
		{networkSummary{}, "No other devices yet"},
		{networkSummary{total: 2}, "None of your devices is connected"},
		{networkSummary{total: 3, online: 3}, "All your devices are connected · 3 directly"},
		{networkSummary{total: 4, online: 4, relayed: 1}, "All your devices are connected · 3 directly, 1 through a relay"},
		{networkSummary{total: 3, online: 1, relayed: 1}, "1 of 3 devices are connected · 1 through a relay, 2 offline"},
	} {
		if got := networkStatusLine(tx, tc.s); got != tc.want {
			t.Errorf("networkStatusLine(%+v) = %q, want %q", tc.s, got, tc.want)
		}
	}
}

func TestNetworkCheckLines(t *testing.T) {
	h := newFakeHost()
	d := New(h)
	tx := h.Msg()
	relay := "https://aps1-1.relay.n0.iroh.link/"
	healthy := p2p.ProbeResult{
		Relays:         []kongproto.IrohRelayStatus{{URL: relay, Connected: true}},
		HasPublicAddr:  true,
		HolePunchReady: true,
		RelayProbes:    []p2p.RelayProbeResult{{URL: relay, Reachable: true, RTTMs: 42}},
	}
	states := func(lines []netCheckLine) []netCheckState {
		var out []netCheckState
		for _, l := range lines {
			out = append(out, l.state)
		}
		return out
	}
	all := networkSummary{total: 2, online: 2}

	lines := d.networkCheckLines(tx, healthy, all, "", netInternetUnknown)
	if got := states(lines); !slices.Equal(got, []netCheckState{netCheckOK, netCheckOK, netCheckOK, netCheckOK}) {
		t.Fatalf("a healthy network checks %v", got)
	}
	if lines[2].text != "Connected to Kong's relay in Asia Pacific · 42 ms" || lines[3].text != "All 2 online devices link directly." {
		t.Fatalf("healthy lines say %q and %q", lines[2].text, lines[3].text)
	}

	// A proxy app's fake addresses: name it, and offer its rules.
	fake := healthy
	fake.HasPublicAddr, fake.HolePunchReady, fake.FakeIPTUNDetected = false, false, true
	lines = d.networkCheckLines(tx, fake, networkSummary{total: 2, online: 2, relayed: 1, relayedNames: []string{"Mac mini"}}, "ClashX", netInternetUp)
	if lines[1].state != netCheckWarn || !lines[1].copyRules || !strings.HasPrefix(lines[1].text, "ClashX gives out fake addresses") {
		t.Fatalf("fake addresses check as %+v", lines[1])
	}
	if lines[3].text != "Through a relay: Mac mini." || lines[3].fix != "" {
		t.Fatalf("with this network to blame, Direct links says %+v", lines[3])
	}

	// Other devices on a relay while this network is fine: the other side.
	lines = d.networkCheckLines(tx, healthy, networkSummary{total: 1, online: 1, relayed: 1, relayedNames: []string{"build-box"}}, "", netInternetUp)
	if lines[3].state != netCheckWarn || lines[3].fix == "" {
		t.Fatalf("a relayed device on a good network checks as %+v", lines[3])
	}

	// No internet: the rest waits for it, whether the internet check or
	// the relays said so.
	unreachable := p2p.ProbeResult{RelayProbes: []p2p.RelayProbeResult{{URL: relay, Error: "no route"}}}
	for _, inet := range []netInternet{netInternetDown, netInternetUnknown} {
		lines = d.networkCheckLines(tx, unreachable, networkSummary{}, "", inet)
		if got := states(lines); !slices.Equal(got, []netCheckState{netCheckFail, netCheckSkipped, netCheckSkipped, netCheckSkipped}) {
			t.Fatalf("no internet (%v) checks %v", inet, got)
		}
	}

	// The internet works but the relays are blocked: blame the relays,
	// not the internet.
	lines = d.networkCheckLines(tx, unreachable, networkSummary{}, "", netInternetUp)
	if lines[0].state != netCheckOK || lines[2].state != netCheckFail || lines[2].text != tx.NetworkRelaysFail() {
		t.Fatalf("blocked relays check as %+v", lines)
	}

	// The probe found nothing, as while this device's server starts its
	// links: say the check didn't work, not that the internet is down.
	lines = d.networkCheckLines(tx, p2p.ProbeResult{}, networkSummary{}, "", netInternetUnknown)
	if lines[0].state != netCheckSkipped || lines[0].text != tx.NetworkCouldNotCheck() || lines[2].text != tx.NetworkCouldNotCheck() {
		t.Fatalf("an empty probe checks as %+v", lines)
	}

	// Reaches a relay but holds none.
	lines = d.networkCheckLines(tx, p2p.ProbeResult{RelayProbes: []p2p.RelayProbeResult{{URL: relay, Reachable: true, RTTMs: 50}}}, networkSummary{}, "", netInternetUp)
	if lines[2].state != netCheckFail || lines[2].fix == "" {
		t.Fatalf("no relay checks as %+v", lines[2])
	}

	// A slow home relay, named by the name the user gave it.
	h.prefs.Network.IrohRelays = []kongproto.CustomIrohRelay{{ID: "r1", Name: "Shenzhen", URL: "https://relay.example.cn/", Enabled: true}}
	slow := healthy
	slow.Relays = []kongproto.IrohRelayStatus{{URL: "https://relay.example.cn/", Connected: true}}
	slow.RelayProbes = []p2p.RelayProbeResult{{URL: "https://relay.example.cn/", Reachable: true, RTTMs: 420}}
	slow.Warnings = []string{p2p.WarnHighRelayLatency}
	lines = d.networkCheckLines(tx, slow, all, "", netInternetUp)
	if lines[2].state != netCheckWarn || lines[2].text != "Shenzhen is slow to answer (420 ms)." {
		t.Fatalf("a slow relay checks as %+v", lines[2])
	}
	for _, l := range lines {
		assertNoNetworkJargon(t, []string{l.title, l.text, l.fix})
	}
}

// The Network page: the status line, Check Network and its checklist,
// accounts, relays, privacy, and This Mac, in plain words.
func TestNetworkPageChecksTheNetwork(t *testing.T) {
	h, d := devicePageFixture(t)
	h.hasControl = true
	h.localShell = true
	h.subpage = networkPage
	h.localSnap.Status.Network = kongproto.NetworkStatus{
		IrohRelays:   []kongproto.IrohRelayStatus{{URL: "https://aps1-1.relay.n0.iroh.link/", Connected: true}},
		P2PAddresses: []string{"kong+p2p://" + strings.Repeat("1a", 32)},
	}
	h.localSnap.Status.Version = "0.2.69"
	h.localSnap.Status.StartedAt = time.Now().Add(-3 * time.Hour)
	tx := h.Msg()
	renderTheme := ui.LightTheme()
	tt := ui.NewTester(func() {
		live.From(func() *ui.Theme { return renderTheme }, func(theme *ui.Theme) {
			c := ui.Current()
			*c.Theme() = *theme
			p := kit.Colors(c.Theme().Dark)
			bg, card, _, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
			ui.ScrollView().Key("network-test-scroll").Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(bg)).Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.Padding(16)).Children(func() {
					d.showSettings(p, card)
				})
			})
		})
	}, 760, 1500)
	tt.Frame()

	for _, want := range []string{
		"1 of 2 devices are connected · 1 through a relay, 1 offline",
		tx.DevicesCheckNetwork(), tx.DevicesConnectionDetails(),
		tx.NetworkAccountsHeading(), "iCloud", "Tailscale",
		tx.NetworkPublicRelays(), tx.NetworkOwnRelays(), tx.NetworkRelaysFootnote(),
		tx.NetworkStayOffLookup(), tx.DevicesThisBadgeMac(), tx.NetworkServer(),
		tx.ProxySettingsTitle(), tx.RemoteImportConfig(), tx.NetworkAddress(),
	} {
		if !slices.Contains(tt.Texts(), want) {
			t.Errorf("the Network page lacks %q", want)
		}
	}
	if tt.HasText(tx.NetworkCheckInternet()) {
		t.Fatal("the checklist shows before a check ran")
	}
	// Without relays of their own, the public ones cannot be turned off.
	if sw, ok := tt.AccessByRole(ui.RoleSwitch, tx.NetworkPublicRelays()); !ok || !sw.Disabled {
		t.Fatalf("the public relays switch is %+v, want disabled", sw)
	}
	assertNoNetworkJargon(t, tt.Texts())
	saveDeviceRender(t, tt, "network-page-light")

	if err := tt.Click(tx.DevicesCheckNetwork()); err != nil {
		t.Fatal(err)
	}
	if !d.P2PDiag.CheckShown {
		t.Fatal("Check Network did not run")
	}
	// What this device's server would answer: a proxy app's fake addresses.
	d.P2PDiag.P2PProbe = p2p.ProbeResult{
		Relays:            []kongproto.IrohRelayStatus{{URL: "https://aps1-1.relay.n0.iroh.link/", Connected: true}},
		FakeIPTUNDetected: true,
		RelayProbes:       []p2p.RelayProbeResult{{URL: "https://aps1-1.relay.n0.iroh.link/", Reachable: true, RTTMs: 61, FakeIP: true}},
		Warnings:          []string{p2p.WarnFakeIPTUNBlockingQAD},
	}
	d.P2PDiag.ProxyApp = "ClashX"
	tt.Frame()
	for _, want := range []string{
		tx.NetworkCheckInternet(), tx.NetworkInternetOK(),
		tx.NetworkCheckThisNetwork(), tx.NetworkThisFakeApp("ClashX"), tx.NetworkCopyRules(),
		"Connected to Kong's relay in Asia Pacific · 61 ms",
		tx.NetworkCheckDirect(), tx.NetworkDirectSome("Mac mini"),
		tx.NetworkCheckAgain(), tx.NetworkCopyReport(),
	} {
		if !slices.Contains(tt.Texts(), want) {
			t.Errorf("the checklist lacks %q; texts=%v", want, tt.Texts())
		}
	}
	assertNoNetworkJargon(t, tt.Texts())
	saveDeviceRender(t, tt, "network-check-light")
	renderTheme = ui.DarkTheme()
	tt.Frame()
	// Buttons ease into the new theme's colors.
	tt.Advance(time.Second)
	saveDeviceRender(t, tt, "network-check-dark")
	renderTheme = ui.LightTheme()
	tt.Frame()

	if err := tt.Click(tx.NetworkCopyRules()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(tt.Clipboard(), "DOMAIN-SUFFIX,iroh.link,DIRECT") {
		t.Fatalf("Copy Rules copied %q", tt.Clipboard())
	}
	if err := tt.Click(tx.NetworkCopyReport()); err != nil {
		t.Fatal(err)
	}
	report := tt.Clipboard()
	for _, want := range []string{"Kong Network Report", "This network: warning", "[FAKE-IP]", "Proxy App: ClashX", "Mac mini"} {
		if !strings.Contains(report, want) {
			t.Errorf("the report lacks %q:\n%s", want, report)
		}
	}

	// While a check runs, every line says so.
	d.P2PDiag.P2PProbing = true
	tt.Frame()
	if !tt.HasText(tx.NetworkChecking()) || tt.HasText(tx.NetworkCopyReport()) {
		t.Fatalf("a running check shows %v", tt.Texts())
	}
	d.P2PDiag.P2PProbing = false

	// The connection monitor's Check Network opens this page and runs it.
	d.P2PDiag.CheckShown = false
	h.subpage = ""
	d.OpenNetworkCheck()
	if h.subpage != networkPage || !d.P2PDiag.CheckShown {
		t.Fatalf("OpenNetworkCheck went to %q, shown %v", h.subpage, d.P2PDiag.CheckShown)
	}
}

// A phone without a server of its own: the status, the accounts, relays,
// and its keep-alive; none of a computer's settings.
func TestNetworkPageOnAPhone(t *testing.T) {
	h := newFakeHost()
	h.desktop = false
	h.hasControl = false
	h.gw = stubDevicesGatewayClient{}
	h.localSnap.Ops.Connected = true
	h.subpage = networkPage
	d := New(h)
	tx := h.Msg()
	tt := ui.NewTester(func() {
		c := ui.Current()
		p := kit.Colors(c.Theme().Dark)
		bg, card, _, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		ui.ScrollView().Key("network-phone-scroll").Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(bg)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Padding(16)).Children(func() {
				d.showSettings(p, card)
			})
		})
	}, 390, 1100)
	tt.Frame()
	for _, want := range []string{tx.DevicesCheckNetwork(), tx.NetworkRelays(), tx.ServerBackgroundKeepAlive()} {
		if !tt.HasText(want) {
			t.Errorf("the phone's Network page lacks %q; texts=%v", want, tt.Texts())
		}
	}
	for _, unwanted := range []string{tx.NetworkStayOffLookup(), tx.NetworkServer(), tx.RemoteImportConfig()} {
		if tt.HasText(unwanted) {
			t.Errorf("the phone's Network page shows %q", unwanted)
		}
	}
	assertNoNetworkJargon(t, tt.Texts())
	saveDeviceRender(t, tt, "network-page-phone")
}

// Network › This iPhone names the computer the phone goes through and lets
// the user pin one; Automatic is the default (docs/specs/devices.md 3.10).
func TestNetworkThisPhonePinsAComputer(t *testing.T) {
	for _, tc := range []struct {
		loc  string
		dark bool
	}{{"en", false}, {"zh-Hans", true}} {
		h := newFakeHost()
		h.locale = tc.loc
		h.desktop = false
		h.hasControl = false
		h.hasIngress = true
		h.gw = stubDevicesGatewayClient{}
		h.localSnap.Ops.Connected = true
		h.gatewayID = "icloud:studio"
		h.gatewayLabel = "Mac Studio"
		h.gatewayRoute = "direct"
		h.ingressCandidates = []IngressGatewayOption{
			{ID: "studio", Label: "Mac Studio", Active: true},
			{ID: "mini", Label: "Mac mini"},
		}
		h.subpage = networkPage
		d := New(h)
		tx := h.Msg()
		tt := ui.NewTester(func() {
			kit.InLook(nil, func() {
				c := ui.Current()
				p := kit.Colors(c.Theme().Dark)
				bg, card, _, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
				ui.ScrollView().Key("network-phone-scroll").Style(style.Width(style.Fill), style.Height(style.Fill), style.Background(bg)).Children(func() {
					ui.Column().Style(style.Width(style.Fill), style.Padding(16)).Children(func() {
						d.showSettings(p, card)
					})
				})
			})
		}, 390, 1100)
		tt.SetDark(tc.dark)
		tt.Frame()

		for _, want := range []string{tx.DeviceThisIphone(), tx.NetworkGoesThrough(), tx.NetworkGoesThroughNote()} {
			if !tt.HasText(want) {
				t.Fatalf("%s: the phone's Network page lacks %q; texts=%v", tc.loc, want, tt.Texts())
			}
		}
		pick, ok := tt.AccessByRole(ui.RolePopUpButton, tx.NetworkGoesThrough())
		if !ok || !slices.Contains(tt.Texts(), tx.NetworkGoesThroughAutomatic()) {
			t.Fatalf("%s: Goes Through should read Automatic; texts=%v", tc.loc, tt.Texts())
		}
		if !slices.ContainsFunc(tt.Texts(), func(s string) bool { return strings.HasPrefix(s, "Mac Studio · ") }) {
			t.Fatalf("%s: the row does not name the computer it goes through: %v", tc.loc, tt.Texts())
		}
		assertNoNetworkJargon(t, tt.Texts())
		saveDeviceRender(t, tt, "network-this-iphone-"+tc.loc)

		tt.ClickAt(ui.Point{X: pick.Bounds.X + pick.Bounds.W/2, Y: pick.Bounds.Y + pick.Bounds.H/2})
		tt.Advance(time.Second)
		saveDeviceRender(t, tt, "network-this-iphone-pick-"+tc.loc)
		if err := tt.Click("Mac mini"); err != nil {
			t.Fatalf("%s: pick Mac mini: %v; texts=%v", tc.loc, err, tt.Texts())
		}
		tt.Advance(time.Second)
		if h.pinnedGatewayID != "mini" {
			t.Fatalf("%s: pinned %q, want mini", tc.loc, h.pinnedGatewayID)
		}

		// Pinned to the computer it goes through, the pop-up names it.
		h.pinnedGatewayID = "icloud:studio"
		tt.Frame()
		tt.Advance(time.Second)
		if !slices.Contains(tt.Texts(), "Mac Studio") {
			t.Fatalf("%s: pinned, the pop-up should read Mac Studio; texts=%v", tc.loc, tt.Texts())
		}

		// Out of reach, it offers Retry and still no other choice.
		h.localSnap.Ops.Connected = false
		h.ingressPresence = PresenceView{State: kongproto.NodePresenceSleeping}
		tt.Frame()
		tt.Advance(time.Second)
		if !slices.Contains(buttonNames(tt), tx.RemoteRetry()) {
			t.Fatalf("%s: no Retry while the computer sleeps: %v", tc.loc, buttonNames(tt))
		}
		saveDeviceRender(t, tt, "network-this-iphone-asleep-"+tc.loc)
	}
}
