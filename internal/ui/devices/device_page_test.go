package devices

import (
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// devicePageFixture is this Mac, a Mac mini on a relay with a chat
// running, a build box last seen two hours ago, and an iPhone nothing here
// dials.
func devicePageFixture(t *testing.T) (*fakeHost, *Controller) {
	t.Helper()
	h := newFakeHost()
	// Check Network asks this device's server, which the fake has none of,
	// so no test reaches the internet.
	h.gw = stubDevicesGatewayClient{}
	h.localSnap.Ops.Connected = true
	self, mini, build, phone := strings.Repeat("1a", 32), strings.Repeat("2b", 32), strings.Repeat("3c", 32), strings.Repeat("4d", 32)
	h.devices = kongproto.DevicesListOutput{Self: self, Devices: []kongproto.DeviceEntry{
		{Key: self, Name: "MacBook Pro", Kind: "darwin"},
		{Key: mini, Name: "Mac mini", Kind: "darwin", AddedVia: kongproto.DeviceAddedICloud, StateAtMs: 2},
		{Key: build, Name: "build-box", Kind: "linux", AddedVia: kongproto.DeviceAddedNearby, StateAtMs: 2},
		{Key: phone, Name: "iPhone", Kind: "ios", AddedVia: kongproto.DeviceAddedICloud, StateAtMs: 2},
	}}
	card := func(key string) *kongproto.NodeCard {
		c := &kongproto.NodeCard{}
		c.Channels.P2P.EndpointID = key
		return c
	}
	h.remoteHosts = []kongproto.HostRecord{
		{ID: "mini", HostID: "host:mini", Label: "Mac mini", Card: card(mini)},
		{ID: "build", HostID: "host:build", Label: "build-box", Card: card(build)},
	}
	h.remoteConns["mini"] = RemoteConnInfo{Connected: true, LinkPath: "relay", RTTMs: 90}
	h.remoteConns["build"] = RemoteConnInfo{Presence: PresenceView{State: kongproto.NodePresenceOffline, LastSeenMs: time.Now().Add(-2 * time.Hour).UnixMilli()}}
	h.chats = map[string][]DeviceChat{
		"mini": {
			{ID: "s1", Title: "Fix the flaky test", Running: true, UpdatedAtMs: time.Now().Add(-3 * time.Minute).UnixMilli()},
			{ID: "s2", Title: "Release notes", UpdatedAtMs: time.Now().Add(-50 * time.Minute).UnixMilli()},
			{ID: "s3", Title: "Refactor the store", UpdatedAtMs: time.Now().Add(-3 * time.Hour).UnixMilli()},
			{ID: "s4", Title: "Old one", UpdatedAtMs: time.Now().Add(-30 * time.Hour).UnixMilli()},
		},
	}
	if kongproto.NodeCardFromHostRecord(h.remoteHosts[0]).DeviceKey() != mini {
		t.Fatal("fixture card does not carry its device key")
	}
	return h, New(h)
}

func saveDeviceRender(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}

// The Devices page shows every device and its plain status, and
// everything about one device is on its page (docs/specs/devices.md 3.2,
// 3.3).
func TestDevicesPageListsEveryDeviceAndOpensItsPage(t *testing.T) {
	h, d := devicePageFixture(t)
	tx := h.Msg()
	theme := ui.LightTheme()
	tt := ui.NewTester(func() {
		live.From(func() *ui.Theme { return theme }, func(theme *ui.Theme) {
			c := ui.Current()
			*c.Theme() = *theme
			p := kit.Colors(c.Theme().Dark)
			bg, card, _, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
			ui.ScrollView().Key("devices-page-scroll").Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(bg)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(20, 24)).Children(func() {
					d.showSettings(p, card)
				})
			})
		})
	}, 680, 820)
	tt.Frame()
	texts := tt.Texts()
	for _, want := range []string{
		"MacBook Pro", tx.DevicesThisBadgeMac(), "Mac mini", "build-box", "iPhone",
		tx.DevicesStatusOnline() + " · " + tx.DevicesStatusSlowLink(),
		tx.DevicesStatusOfflineSeen(tx.RemoteLastSeenHoursFmt(2)),
		tx.DevicesChatsRunning(1), tx.DevicesListFootnote(), tx.DevicesNetworkTitle(),
	} {
		if !slices.Contains(texts, want) {
			t.Fatalf("the Devices page misses %q; texts=%v", want, texts)
		}
	}
	for _, gone := range []string{tx.RemoteImportConfig(), "Connections", "Configure", tx.DevicesRemove()} {
		if slices.Contains(texts, gone) {
			t.Fatalf("the Devices page still shows %q; texts=%v", gone, texts)
		}
	}
	if i, j := slices.Index(texts, "MacBook Pro"), slices.Index(texts, "Mac mini"); i < 0 || i > j {
		t.Fatalf("this device is not first; texts=%v", texts)
	}
	saveDeviceRender(t, tt, "desktop-devices-page-light")
	theme = ui.DarkTheme()
	tt.Frame()
	saveDeviceRender(t, tt, "desktop-devices-page-dark")
	theme = ui.LightTheme()

	if err := tt.Click("Mac mini"); err != nil {
		t.Fatalf("click Mac mini: %v", err)
	}
	if h.subpage != DevicePageSubpage("mini") {
		t.Fatalf("subpage = %q, want Mac mini's page", h.subpage)
	}
	tt.Frame()
	texts = tt.Texts()
	for _, want := range []string{
		tx.DevicesSlowSentence(), tx.DevicesCheckNetwork(), tx.DevicesNewChatHere(), tx.DevicesBrowseFiles(),
		tx.DevicesChatsOn("Mac mini"), "Fix the flaky test", "Release notes", "Refactor the store", tx.DevicesShowAll(),
		tx.DevicesSettingsOf("Mac mini"), tx.CatAgents(), tx.DevicesConnectionDetails(), tx.DevicesRemoveNamed("Mac mini"),
		tx.DevicesAddedViaICloud(),
	} {
		if !slices.Contains(texts, want) {
			t.Fatalf("Mac mini's page misses %q; texts=%v", want, texts)
		}
	}
	if slices.Contains(texts, "Old one") {
		t.Fatalf("the page lists more than the latest three chats; texts=%v", texts)
	}
	saveDeviceRender(t, tt, "desktop-device-page-light")
	if err := tt.Click("Fix the flaky test"); err != nil {
		t.Fatalf("click a chat: %v", err)
	}
	if len(h.openedChats) != 1 || h.openedChats[0] != "s1" {
		t.Fatalf("opened chats %v, want s1", h.openedChats)
	}
	if err := tt.Click(tx.DevicesShowAll()); err != nil {
		t.Fatalf("click Show All: %v", err)
	}
	if len(h.shownDeviceChats) != 1 || h.shownDeviceChats[0] != "mini" {
		t.Fatalf("Show All filtered to %v, want mini", h.shownDeviceChats)
	}
	if err := tt.Click(tx.DevicesCheckNetwork()); err != nil {
		t.Fatalf("click Check Network: %v", err)
	}
	if h.subpage != networkPage || !d.P2PDiag.CheckShown {
		t.Fatalf("Check Network opened %q, check shown %v", h.subpage, d.P2PDiag.CheckShown)
	}
	h.subpage = DevicePageSubpage("mini")
	tt.Frame()
	if err := tt.Click(tx.CatAgents()); err != nil {
		t.Fatalf("click Agents: %v", err)
	}
	if !slices.Equal(h.openedSettingsHosts, []string{"mini"}) {
		t.Fatalf("Agents opened the settings of %v, want mini", h.openedSettingsHosts)
	}

	// An offline device says what that means, and its actions wait for it.
	h.subpage = DevicePageSubpage("build")
	tt.Frame()
	if !tt.HasText(tx.DevicesOfflineSentence()) {
		t.Fatalf("build-box's page does not explain offline; texts=%v", tt.Texts())
	}
	// Its settings are read from it, so they wait for it too.
	if !slices.Contains(tt.Texts(), tx.DevicesSettingsWhenOnline("build-box")) {
		t.Fatalf("build-box's settings do not say they wait; texts=%v", tt.Texts())
	}
	_ = tt.Click(tx.CatAgents())
	if len(h.openedSettingsHosts) != 1 {
		t.Fatalf("an offline device's Agents opened %v", h.openedSettingsHosts)
	}
	saveDeviceRender(t, tt, "desktop-device-page-offline")
	if slices.Contains(tt.Texts(), tx.DevicesWake()) {
		t.Fatal("offers to wake a device that nobody can wake")
	}

	// Another device in its network can wake it.
	h.wakeable = map[string]bool{"build": true}
	tt.Frame()
	saveDeviceRender(t, tt, "desktop-device-page-wake")
	if err := tt.Click(tx.DevicesWake()); err != nil || !slices.Equal(h.woken, []string{"build"}) {
		t.Fatalf("Wake woke %v (%v), want build", h.woken, err)
	}
	h.wakeable, h.wakeState = nil, gateway.WakeTrying
	tt.Frame()
	if !tt.HasText(tx.DevicesStatusWaking()) || tt.HasText(tx.DevicesOfflineSentence()) {
		t.Fatalf("its page does not say that it is being woken; texts=%v", tt.Texts())
	}
	h.wakeable, h.wakeState = map[string]bool{"build": true}, gateway.WakeFailed
	tt.Frame()
	if !tt.HasText(tx.DevicesWakeFailedSentence()) || !tt.HasText(tx.DevicesWake()) {
		t.Fatalf("its page does not say that it stayed asleep; texts=%v", tt.Texts())
	}
	h.wakeable, h.wakeState = nil, gateway.WakeIdle

	// This device's own page offers its Sharing and no Remove; with its
	// server stopped it says so and offers Start.
	h.subpage = DevicePageSubpage(localServerID)
	h.localSnap.Ops.Connected = false
	tt.Frame()
	texts = tt.Texts()
	if !slices.Contains(texts, tx.DevicesNotRunningSentence()) || !slices.Contains(texts, tx.ServerStart()) {
		t.Fatalf("this Mac's stopped page is wrong; texts=%v", texts)
	}
	for _, text := range texts {
		if strings.HasPrefix(text, strings.TrimSuffix(tx.DevicesRemoveNamed(""), "…")) && text != "" {
			t.Fatalf("this device's page offers %q; texts=%v", text, texts)
		}
	}
	saveDeviceRender(t, tt, "desktop-device-page-self-stopped")
	before := h.connectCount
	if err := tt.Click(tx.ServerStart()); err != nil {
		t.Fatalf("click Start: %v", err)
	}
	if h.connectCount != before+1 {
		t.Fatal("Start did not start this device's server")
	}

	// A phone's page is what it is, how it came in, and Remove.
	h.localSnap.Ops.Connected = true
	h.subpage = DevicePageSubpage(deviceKeyPagePrefx + strings.Repeat("4d", 32))
	tt.Frame()
	texts = tt.Texts()
	if !slices.Contains(texts, tx.DevicesRemoveNamed("iPhone")) || slices.Contains(texts, tx.DevicesNewChatHere()) {
		t.Fatalf("the iPhone's page is wrong; texts=%v", texts)
	}
	if err := tt.Click(tx.DevicesRemoveNamed("iPhone")); err != nil {
		t.Fatalf("click Remove iPhone: %v", err)
	}
	if !d.ConfirmModal.ConfirmOpen || d.ConfirmModal.ConfirmTitle != tx.DevicesRemoveConfirmTitle("iPhone") {
		t.Fatalf("Remove did not ask first: %+v", d.ConfirmModal)
	}
}

// TestPhoneComputerPageOpensItsDesktop checks that the computer a phone goes
// through offers its screen on its page like the others, and that a computer's
// page for itself does not.
func TestPhoneComputerPageOpensItsDesktop(t *testing.T) {
	h, d := devicePageFixture(t)
	h.sharesDesktop = true
	h.hasIngress = true
	h.subpage = DevicePageSubpage(localServerID)
	tx := h.Msg()
	tt := ui.NewTester(func() {
		c := ui.Current()
		p := kit.Colors(c.Theme().Dark)
		bg, card, _, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(bg), s.Padding(20, 14)).Children(func() {
			d.showSettings(p, card)
		})
	}, 390, 844)

	h.desktop = true
	tt.Frame()
	if tt.HasText(tx.DevicesOpenDesktop()) {
		t.Fatalf("this computer offers to open its own screen; texts=%v", tt.Texts())
	}
	h.desktop = false
	tt.Frame()
	if err := tt.Click(tx.DevicesOpenDesktop()); err != nil {
		t.Fatalf("the phone's computer does not offer its screen: %v; texts=%v", err, tt.Texts())
	}
	if !slices.Equal(h.openedDesktopHosts, []string{localServerID}) {
		t.Fatalf("opened %v, want the phone's computer", h.openedDesktopHosts)
	}
	saveDeviceRender(t, tt, "phone-computer-page")
}

// The status button's popover lists every device with what it does, and
// opens a device's page (docs/specs/devices.md 3.7).
func TestStatusPopoverListsDevices(t *testing.T) {
	h, d := devicePageFixture(t)
	tx := h.Msg()
	open := true
	tt := ui.NewTester(func() {
		c := ui.Current()
		*c.Theme() = *ui.LightTheme()
		p := kit.Colors(c.Theme().Dark)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Pane), s.Justify(s.End), s.Padding(12)).Children(func() {
			btn := ui.ButtonBase().Key("status-btn").Style(s.Width(32), s.Height(32)).Label("status")
			d.RenderStatusPopover(p, btn, live.Field(func() *bool { return &open }))
		})
	}, 900, 520)
	// Let the popover finish appearing.
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	texts := tt.Texts()
	for _, want := range []string{
		"MacBook Pro", tx.DevicesThisBadgeMac(), tx.DevicesIdle(), "Mac mini", tx.DevicesRunningShort(1),
		"build-box", tx.DevicesStatusOffline(), "iPhone", tx.DevicesDetails(), tx.DevicesAddDevice(),
	} {
		if !slices.Contains(texts, want) {
			t.Fatalf("the status popover misses %q; texts=%v", want, texts)
		}
	}
	saveDeviceRender(t, tt, "status-popover-light")
	if err := tt.Click("build-box"); err != nil {
		t.Fatalf("click build-box: %v", err)
	}
	if open || h.subpage != DevicePageSubpage("build") {
		t.Fatalf("clicking a device left open=%v subpage=%q", open, h.subpage)
	}
}

// A window that does not have the devices list yet shows the saved
// computers: a missing list is not a list without them.
func TestSavedComputersShowBeforeTheListArrives(t *testing.T) {
	h, d := devicePageFixture(t)
	h.devices = kongproto.DevicesListOutput{}
	var names []string
	for _, item := range d.yourDeviceItems(h.Msg()) {
		names = append(names, item.name)
	}
	if !slices.Contains(names, "Mac mini") || !slices.Contains(names, "build-box") {
		t.Fatalf("without the list the devices are %v, want the saved computers too", names)
	}
}

// TestADeviceWhoseOpenFilesRunLowSaysSo: the list, the status popover's word
// and the device's page say it, and this device offers to restart its server.
func TestADeviceWhoseOpenFilesRunLowSaysSo(t *testing.T) {
	h, d := devicePageFixture(t)
	tx := h.Msg()
	word := tx.DevicesStatusOnline() + " · " + tx.DevicesStatusOpenFiles()
	tt := ui.NewTester(func() {
		c := ui.Current()
		*c.Theme() = *ui.LightTheme()
		p := kit.Colors(c.Theme().Dark)
		bg, card, _, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		ui.ScrollView().Key("devices-page-scroll").Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(bg)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(20, 24)).Children(func() {
				d.showSettings(p, card)
			})
		})
	}, 680, 820)
	tt.Frame()
	if slices.Contains(tt.Texts(), word) {
		t.Fatal("a device with files to spare counts as low")
	}
	h.remoteHosts[0].Card.Capabilities.OpenFilesLow = true
	tt.Frame()
	if !slices.Contains(tt.Texts(), word) {
		t.Fatalf("the list does not say it; texts=%v", tt.Texts())
	}
	saveDeviceRender(t, tt, "devices-open-files-low")
	h.subpage = DevicePageSubpage("mini")
	tt.Frame()
	if texts := tt.Texts(); !slices.Contains(texts, tx.DevicesOpenFilesSentence()) || slices.Contains(texts, tx.ServerRestart()) {
		t.Fatalf("another device's page is wrong; texts=%v", texts)
	}
	saveDeviceRender(t, tt, "device-page-open-files-low")

	own := kongproto.NodeCard{}
	own.Capabilities.OpenFilesLow = true
	h.localSnap.Status.NodeCard = &own
	h.subpage = DevicePageSubpage(localServerID)
	tt.Frame()
	if texts := tt.Texts(); !slices.Contains(texts, tx.DevicesOpenFilesSentence()) || !slices.Contains(texts, tx.ServerRestart()) {
		t.Fatalf("this device's page is wrong; texts=%v", texts)
	}
	saveDeviceRender(t, tt, "this-device-open-files-low")
}
