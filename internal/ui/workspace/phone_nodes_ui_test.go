package workspace

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

type phoneNodesTestHost struct {
	*fakeWorkspaceHost
	tx        locales.Messages
	cards     []kit.MobileHostCardItem
	residents []kit.MobileResidentRDInfo
	opened    []string
	joins     int
	pages     []string
}

func (h *phoneNodesTestHost) Tx(*ui.Context) locales.Messages { return h.tx }
func (h *phoneNodesTestHost) AnySessionRunning() bool         { return true }
func (h *phoneNodesTestHost) Material() int                   { return 1 }
func (h *phoneNodesTestHost) AgentChatTones(t *ui.Theme, p kit.Palette) kit.AgentTones {
	return kit.AgentChatTones(1, t, p)
}
func (h *phoneNodesTestHost) MobileHostCards(locales.Messages) []kit.MobileHostCardItem {
	return h.cards
}
func (h *phoneNodesTestHost) MobileResidentRemoteDesktops() []kit.MobileResidentRDInfo {
	return h.residents
}
func (h *phoneNodesTestHost) MobileOpenRemoteDesktopHost(hostID, viewMode string) {
	h.opened = append(h.opened, hostID+":"+viewMode)
}
func (h *phoneNodesTestHost) MobileOpenJoinEntry() { h.joins++ }
func (h *phoneNodesTestHost) MobileOpenDevicePage(id string) {
	h.pages = append(h.pages, id)
}

func newPhoneNodesTestHost(tx locales.Messages) *phoneNodesTestHost {
	return &phoneNodesTestHost{
		fakeWorkspaceHost: newFakeWorkspaceHost(),
		tx:                tx,
		cards: []kit.MobileHostCardItem{
			{ID: "dev", Label: "dev", Platform: "macos", Chip: "Apple M4", MemoryLabel: "16 GB",
				TransportLabel: tx.RemoteTransportRelay(), Online: true, RunningCount: 11},
			{ID: "studio-mac", Label: "studio-mac", Platform: "macos", Chip: "Apple M4", MemoryLabel: "16 GB",
				TransportLabel: tx.RemoteTransportInternetDirect(), Online: true},
			{ID: "build-pc", Label: "build-pc", Platform: "windows",
				Chip: "13th Gen Intel(R) Core(TM) i9-13900K CPU @ 3.00GHz", MemoryLabel: "64 GB",
				TransportLabel: tx.RemoteTransportRelay(), Online: true, RunningCount: 2},
			{ID: "game", Label: "game", Platform: "macos", Chip: "Apple M4", MemoryLabel: "16 GB"},
		},
		residents: []kit.MobileResidentRDInfo{{
			Key: "dev", HostID: "dev", Label: "dev", Phase: "live", Active: true, PiP: true,
		}},
	}
}

func renderPhoneNodesTester(t *testing.T, host *phoneNodesTestHost, ctrl *Controller, dark bool) *ui.Tester {
	t.Helper()
	return renderPhoneNodesTesterOpts(t, host, ctrl, dark, true)
}

func renderPhoneNodesTesterOpts(t *testing.T, host *phoneNodesTestHost, ctrl *Controller, dark, reduceMotion bool) *ui.Tester {
	t.Helper()
	host.viewport = kit.ViewportProfile{
		WindowW: 402, WindowH: 874, SafeTop: 59, SafeBottom: 34,
		UsableW: 402, UsableH: 781, PhoneLayout: true,
	}
	tt := ui.NewTesterWith(func(c *ui.Context) {
		kit.SetWorkspacePresentation(c, true, false, false)
		p := kit.Colors(c.Theme().Dark)
		ui.Column(c).Fill().Background(kit.PhonePageCanvas(c.Theme().Dark, p)).Children(func() {
			ctrl.RenderPhoneNodesTab(c, c.Theme(), p, kit.Metrics(true), 44)
		})
	}, 402, 874, ui.TesterOptions{
		Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: reduceMotion},
		Dark:        dark,
	})
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	return tt
}

func TestPhoneNodesEmptyAndSingleDeviceStates(t *testing.T) {
	tx := locales.In("zh-Hans")

	emptyHost := newPhoneNodesTestHost(tx)
	emptyHost.cards = nil
	emptyHost.residents = nil
	emptyCtrl := New(emptyHost)
	nonDesktop := false
	emptyCtrl.NavB.PlatformDesktopOverride = &nonDesktop
	emptyTT := renderPhoneNodesTester(t, emptyHost, emptyCtrl, false)
	for _, want := range []string{
		tx.MobileNodesEmptyTitle(),
		tx.MobileNodesEmptyHint(),
		tx.MobileNodesPairScan(),
	} {
		if _, ok := emptyTT.Find(want); !ok {
			t.Fatalf("missing empty Nodes text %q; texts=%v", want, emptyTT.Texts())
		}
	}
	saveWorkspaceTestSnapshot(t, emptyTT, "phone-nodes-redesign-empty")

	singleHost := newPhoneNodesTestHost(tx)
	singleHost.residents = nil
	singleHost.cards = []kit.MobileHostCardItem{{
		ID: "local", Label: "此设备", Platform: "macos", Chip: "Apple M4",
		MemoryLabel: "16 GB", Online: true, IsLocal: true,
	}}
	singleCtrl := New(singleHost)
	singleCtrl.NavB.PlatformDesktopOverride = &nonDesktop
	singleTT := renderPhoneNodesTester(t, singleHost, singleCtrl, false)
	for _, want := range []string{
		"此设备",
		tx.DevicesThisBadgeMac(),
		tx.MobileNodesEmptyHint(),
		tx.MobileNodesOnlineFmt(1, 1),
	} {
		if _, ok := singleTT.Find(want); !ok {
			t.Fatalf("missing single-device Nodes text %q; texts=%v", want, singleTT.Texts())
		}
	}
	saveWorkspaceTestSnapshot(t, singleTT, "phone-nodes-redesign-single")
}

func TestPhoneNodesPullToRefresh(t *testing.T) {
	tx := locales.In("en")
	host := newPhoneNodesTestHost(tx)
	ctrl := New(host)
	nonDesktop := false
	ctrl.NavB.PlatformDesktopOverride = &nonDesktop
	tt := renderPhoneNodesTesterOpts(t, host, ctrl, false, false)

	settle := func() {
		for range 30 {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
	}
	rowY := func() float32 {
		t.Helper()
		n, ok := tt.Find("macOS · Apple M4 · 16 GB")
		if !ok {
			t.Fatalf("missing device row; texts=%v", tt.Texts())
		}
		return n.Y
	}
	settle()
	restY := rowY()

	host.refreshControl.Refreshing = true
	settle()
	if heldY := rowY(); heldY < restY+40 {
		t.Fatalf("refresh hold did not move the device list down: rest y=%.1f held y=%.1f", restY, heldY)
	}

	ctrl.PhoneShell.NodesScroll.Y = 120
	tt.Frame()
	if host.refreshControl.Refreshing {
		t.Fatal("refresh indicator stayed pinned after the device list scrolled away")
	}
	ctrl.PhoneShell.NodesScroll.Y = 0
	settle()
	if afterY := rowY(); afterY > restY+2 {
		t.Fatalf("device list kept the refresh hold after finishing: rest y=%.1f after y=%.1f", restY, afterY)
	}
}

func nodesClickAccessCenter(t *testing.T, tt *ui.Tester, role ui.Role, label string) ui.Rect {
	t.Helper()
	node, ok := tt.AccessByRole(role, label)
	if !ok {
		t.Fatalf("missing accessibility node role=%v label=%q; texts=%v", role, label, tt.Texts())
	}
	tt.ClickAt(node.Bounds.X+node.Bounds.W/2, node.Bounds.Y+node.Bounds.H/2)
	tt.Frame()
	return node.Bounds
}

func nodesClickAccessCoveringY(t *testing.T, tt *ui.Tester, role ui.Role, label string, y float32) ui.Rect {
	t.Helper()
	for _, info := range tt.AccessAll() {
		if info.Role == role && info.Name == label && info.Bounds.W > 0 && info.Bounds.H > 0 &&
			info.Bounds.Y <= y && info.Bounds.Y+info.Bounds.H >= y {
			tt.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
			tt.Frame()
			return info.Bounds
		}
	}
	t.Fatalf("missing accessibility node covering y=%v role=%v label=%q; texts=%v", y, role, label, tt.Texts())
	return ui.Rect{}
}

func TestPhoneNodesRedesign(t *testing.T) {
	tx := locales.In("en")
	host := newPhoneNodesTestHost(tx)
	ctrl := New(host)
	nonDesktop := false
	ctrl.NavB.PlatformDesktopOverride = &nonDesktop

	tt := renderPhoneNodesTester(t, host, ctrl, false)
	for _, want := range []string{
		tx.MobileNodesOnlineFmt(3, 4),
		tx.MobileNodesRunningCountFmt(13),
		"macOS · Apple M4 · 16 GB",
		"Windows · Core i9-13900K · 64 GB",
		tx.RemoteTransportRelay(),
		tx.RemoteTransportInternetDirect(),
		tx.RemoteStatusOffline(),
		tx.MobileNodesInPiP(),
		tx.MobileNodesPairScan(),
	} {
		if _, ok := tt.Find(want); !ok {
			t.Fatalf("missing redesigned Nodes text %q; texts=%v", want, tt.Texts())
		}
	}
	saveWorkspaceTestSnapshot(t, tt, "phone-nodes-redesign-light")

	// The card opens App Mode; the trailing more button exposes the explicit
	// desktop mode and the computer's Device Page in the action sheet.
	specR, ok := tt.Find("macOS · Apple M4 · 16 GB")
	if !ok {
		t.Fatalf("missing dev card spec; texts=%v", tt.Texts())
	}
	rowY := specR.Y + specR.H/2
	nodesClickAccessCoveringY(t, tt, ui.RoleButton, tx.MobileNodesSnugControl(), rowY)
	if len(host.opened) != 1 || host.opened[0] != "dev:app" {
		t.Fatalf("expected dev app mode, got %v", host.opened)
	}
	nodesClickAccessCoveringY(t, tt, ui.RoleButton, tx.FilePreviewMoreActions(), rowY)
	if _, ok := tt.Find(tx.MobileNodesDesktopControl()); !ok {
		t.Fatalf("missing desktop mode in device action sheet; texts=%v", tt.Texts())
	}
	if !tt.HasText(tx.ChatDevicePage()) || tt.HasText(tx.ConnMonitorTitle()) {
		t.Fatalf("the device action sheet should offer Device Page, not the connection monitor; texts=%v", tt.Texts())
	}
	saveWorkspaceTestSnapshot(t, tt, "phone-nodes-redesign-actions")
	nodesClickAccessCenter(t, tt, ui.RoleButton, tx.MobileNodesDesktopControl())
	if len(host.opened) != 2 || host.opened[1] != "dev:desktop" {
		t.Fatalf("expected dev desktop mode, got %v", host.opened)
	}
	nodesClickAccessCoveringY(t, tt, ui.RoleButton, tx.FilePreviewMoreActions(), rowY)
	nodesClickAccessCenter(t, tt, ui.RoleButton, tx.ChatDevicePage())
	if len(host.pages) != 1 || host.pages[0] != "dev" {
		t.Fatalf("Device Page opened %v, want dev's page", host.pages)
	}

	nodesClickAccessCenter(t, tt, ui.RoleButton, tx.MobileNodesPairScan())
	if host.joins != 1 {
		t.Fatalf("expected one join action, got %d", host.joins)
	}

	darkTT := renderPhoneNodesTester(t, host, ctrl, true)
	saveWorkspaceTestSnapshot(t, darkTT, "phone-nodes-redesign-dark")

	zh := locales.In("zh-Hans")
	zhHost := newPhoneNodesTestHost(zh)
	zhCtrl := New(zhHost)
	zhCtrl.NavB.PlatformDesktopOverride = &nonDesktop
	zhTT := renderPhoneNodesTester(t, zhHost, zhCtrl, false)
	for _, want := range []string{
		zh.MobileNodesOnlineFmt(3, 4),
		zh.MobileNodesRunningCountFmt(13),
		zh.MobileNodesPairScan(),
		zh.RemoteStatusOffline(),
	} {
		if _, ok := zhTT.Find(want); !ok {
			t.Fatalf("missing zh-Hans Nodes text %q; texts=%v", want, zhTT.Texts())
		}
	}
	saveWorkspaceTestSnapshot(t, zhTT, "phone-nodes-redesign-zh")
}
