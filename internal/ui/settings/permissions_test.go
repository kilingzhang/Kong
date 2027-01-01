package settings

import (
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func TestSystemPermissionsSubpageGroupsAndTriggers(t *testing.T) {
	host := newFakeHost()
	var triggered []string
	hostSnap := SystemPermissionsSnapshot{
		TargetServerID: kit.LocalServerID,
		TargetLabel:    "MacBook Pro",
		PendingCount:   3,
		Items: []SystemPermissionItem{
			{ID: "fskit", Group: SystemPermGroupRemote, State: SystemPermStateDenied, DetailCode: "fskit_disabled", Action: SystemPermActionGuide},
			{ID: "screen_recording", Group: SystemPermGroupRemote, State: SystemPermStateGranted, Action: SystemPermActionOpenSettings},
			{ID: "accessibility", Group: SystemPermGroupRemote, State: SystemPermStateDenied, Action: SystemPermActionGuide},
			{ID: "local_network", Group: SystemPermGroupRemote, State: SystemPermStateOnDemand, Action: SystemPermActionOpenSettings},
			{ID: "microphone", Group: SystemPermGroupMedia, State: SystemPermStateNotDetermined, Action: SystemPermActionRequest},
			{ID: "camera", Group: SystemPermGroupMedia, State: SystemPermStateGranted, Action: SystemPermActionOpenSettings},
			{ID: "notifications", Group: SystemPermGroupNotices, State: SystemPermStateDenied, Action: SystemPermActionOpenSettings},
		},
	}

	tx := locales.In("zh-Hans")
	ctrl := New(&permFakeHost{
		fakeHost: host,
		tx:       tx,
		snap:     hostSnap,
		onTrigger: func(target, permID, action string) {
			triggered = append(triggered, target+":"+permID+":"+action)
		},
	})
	p := kit.Colors(false)

	tester := ui.NewTesterWith(func() {
		ui.ScrollView().Key("perm-test-scroll").Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Canvas)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(20, 24)).Children(func() {
				ctrl.openPage().generalPermissionsSubpage(p, p.SurfaceRaised)
			})
		})
	}, 820, 740, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})

	if !tester.HasText(tx.PermGroupRemote()) || !tester.HasText(tx.PermGroupMedia()) || !tester.HasText(tx.PermGroupNotices()) {
		t.Fatalf("expected all 3 permission groups rendered; texts=%v", tester.Texts())
	}
	if !tester.HasText(tx.PermSummaryPendingFmt("3")) {
		t.Fatalf("expected pending count summary 3")
	}
	if err := tester.Click(tx.PermActionRequest()); err != nil {
		t.Fatalf("click request microphone button: %v", err)
	}
	if len(triggered) != 1 || triggered[0] != kit.LocalServerID+":microphone:request" {
		t.Fatalf("unexpected triggered action: %+v", triggered)
	}

	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		f, err := os.Create(filepath.Join(dir, "pc-system-permissions.png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tester.Image()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSystemPermissionsMissingFSKitHasNoEnableAction(t *testing.T) {
	host := newFakeHost()
	hostSnap := SystemPermissionsSnapshot{
		TargetServerID: kit.LocalServerID,
		TargetLabel:    "MacBook Pro",
		Items: []SystemPermissionItem{
			{ID: "fskit", Group: SystemPermGroupRemote, State: SystemPermStateMissing, DetailCode: "fskit_missing", Action: SystemPermActionGuide},
		},
	}

	tx := locales.In("zh-Hans")
	ctrl := New(&permFakeHost{fakeHost: host, tx: tx, snap: hostSnap})
	p := kit.Colors(false)

	tester := ui.NewTesterWith(func() {
		ui.ScrollView().Key("perm-test-scroll").Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Canvas)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(20, 24)).Children(func() {
				ctrl.openPage().generalPermissionsSubpage(p, p.SurfaceRaised)
			})
		})
	}, 820, 740, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})

	if !tester.HasText(tx.PermStatusMissing()) {
		t.Fatalf("expected missing status badge; texts=%v", tester.Texts())
	}
	if !tester.HasText(tx.PermFSKitDescMacMissing()) {
		t.Fatalf("expected missing extension description; texts=%v", tester.Texts())
	}
	if tester.HasText(tx.PermActionGuide()) {
		t.Fatalf("missing extension must not offer an enable action; texts=%v", tester.Texts())
	}
}

type permFakeHost struct {
	*fakeHost
	tx        locales.Messages
	snap      SystemPermissionsSnapshot
	onTrigger func(target, permID, action string)
}

func (p *permFakeHost) Tx() locales.Messages {
	return p.tx
}
func (p *permFakeHost) SystemPermissionsForTarget(_ string) SystemPermissionsSnapshot {
	return p.snap
}
func (p *permFakeHost) TriggerSystemPermission(target, permID, action string) {
	if p.onTrigger != nil {
		p.onTrigger(target, permID, action)
	}
}

func TestMountPermissionActionsPerComponent(t *testing.T) {
	cases := []struct {
		name       string
		status     string
		ready      bool
		wantState  string
		wantAction string
	}{
		{"mac extension turned off", kongproto.AttachedWorkspaceStatusFSKitDisabled, false, SystemPermStateDenied, SystemPermActionGuide},
		{"mac build without the extension", kongproto.AttachedWorkspaceStatusFSKitMissing, false, SystemPermStateMissing, SystemPermActionNone},
		{"windows without WinFsp installs the bundled MSI", kongproto.AttachedWorkspaceStatusWinFspMissing, false, SystemPermStateMissing, SystemPermActionInstall},
		{"linux without fuse has no in-app fix", kongproto.AttachedWorkspaceStatusFuseUnavailable, false, SystemPermStateMissing, SystemPermActionNone},
		{"ready mount", kongproto.AttachedWorkspaceStatusReady, true, SystemPermStateGranted, SystemPermActionOpenSettings},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			state := MountPermissionState(tc.status, tc.ready)
			if state != tc.wantState {
				t.Fatalf("state = %q, want %q", state, tc.wantState)
			}
			if got := PermissionActionForState("fskit", state, tc.status); got != tc.wantAction {
				t.Fatalf("action = %q, want %q", got, tc.wantAction)
			}
		})
	}
}

func TestSystemPermissionsShowsInstallButtonOnlyWhenFixable(t *testing.T) {
	tx := locales.In("en")
	p := kit.Colors(false)
	render := func(action string) (*ui.Tester, *[]string) {
		var triggered []string
		ctrl := New(&permFakeHost{
			fakeHost: newFakeHost(),
			tx:       tx,
			snap: SystemPermissionsSnapshot{
				TargetServerID: kit.LocalServerID,
				PendingCount:   1,
				Items: []SystemPermissionItem{{
					ID: "fskit", Group: SystemPermGroupRemote, OS: "windows",
					DetailCode: kongproto.AttachedWorkspaceStatusWinFspMissing,
					State:      SystemPermStateMissing, Action: action,
				}},
			},
			onTrigger: func(target, permID, act string) { triggered = append(triggered, target+":"+permID+":"+act) },
		})
		tester := ui.NewTesterWith(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(20)).Children(func() {
				ctrl.openPage().generalPermissionsSubpage(p, p.SurfaceRaised)
			})
		}, 820, 400, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
		return tester, &triggered
	}

	tester, triggered := render(SystemPermActionInstall)
	if err := tester.Click(tx.PermActionInstallWinFsp()); err != nil {
		t.Fatalf("install button missing: %v; texts=%v", err, tester.Texts())
	}
	if len(*triggered) != 1 || (*triggered)[0] != kit.LocalServerID+":fskit:"+SystemPermActionInstall {
		t.Fatalf("triggered = %v", *triggered)
	}

	tester, _ = render(SystemPermActionNone)
	// The description also says "Install WinFsp ..."; a button is a text of exactly the label.
	if slices.Contains(tester.Texts(), tx.PermActionInstallWinFsp()) {
		t.Fatalf("a component Kong cannot install must not offer an install button; texts=%v", tester.Texts())
	}
}

func TestSystemPermissionsRowShowsWhyAnActionDidNothing(t *testing.T) {
	tx := locales.In("en")
	p := kit.Colors(false)
	failure := tx.DevicePlacementSetupNoAnswerFmt("Mac mini", "not connected to host host:mac-mini")
	ctrl := New(&permFakeHost{
		fakeHost: newFakeHost(),
		tx:       tx,
		snap: SystemPermissionsSnapshot{
			TargetServerID: "host:mac-mini", TargetLabel: "Mac mini", IsRemote: true, PendingCount: 1,
			Items: []SystemPermissionItem{{
				ID: "fskit", Group: SystemPermGroupRemote, OS: "darwin",
				DetailCode: kongproto.AttachedWorkspaceStatusFSKitDisabled,
				State:      SystemPermStateDenied, Action: SystemPermActionGuide, Err: failure,
			}},
		},
	})
	tester := ui.NewTesterWith(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(20)).Children(func() {
			ctrl.openPage().generalPermissionsSubpage(p, p.SurfaceRaised)
		})
	}, 820, 400, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	if !tester.HasText(failure) {
		t.Fatalf("the reason the action did nothing is missing; texts=%v", tester.Texts())
	}
	if !tester.HasText(tx.PermFSKitDescMacOff()) {
		t.Fatalf("the row must name the switch to turn on; texts=%v", tester.Texts())
	}
}

func TestPermissionCopyNamesTheSwitchOnlyWhileOff(t *testing.T) {
	tx := locales.In("en")
	off := SystemPermissionItem{
		ID: "fskit", OS: "darwin", State: SystemPermStateDenied,
		DetailCode: kongproto.AttachedWorkspaceStatusFSKitDisabled,
	}
	if _, desc := permissionCopy(tx, off); desc != tx.PermFSKitDescMacOff() {
		t.Fatalf("an off extension is described by %q, want %q", desc, tx.PermFSKitDescMacOff())
	}
	on := off
	on.State = SystemPermStateGranted
	if _, desc := permissionCopy(tx, on); desc != tx.PermFSKitDescMac() {
		t.Fatalf("a ready extension is described by %q", desc)
	}
	linux := off
	linux.OS = "linux"
	if _, desc := permissionCopy(tx, linux); desc != tx.PermFSKitDescLinux() {
		t.Fatalf("Linux without a working mount is described by %q", desc)
	}
}

// Kong Server refuses to ask for the screen and input permissions for another
// device, so a paired Mac must not offer a button that can only fail.
func TestPairedMacNamesTheDeviceInsteadOfOfferingAButton(t *testing.T) {
	tx := locales.In("en")
	p := kit.Colors(false)
	ctrl := New(&permFakeHost{
		fakeHost: newFakeHost(),
		tx:       tx,
		snap: SystemPermissionsSnapshot{
			TargetServerID: "host:mac-mini", TargetLabel: "Mac mini", IsRemote: true, PendingCount: 1,
			Items: []SystemPermissionItem{
				{ID: "screen_recording", Group: SystemPermGroupRemote, OS: "darwin", State: SystemPermStateDenied, Action: SystemPermActionOnDevice},
				{ID: "accessibility", Group: SystemPermGroupRemote, OS: "darwin", State: SystemPermStateGranted, Action: SystemPermActionNone},
			},
		},
		onTrigger: func(target, permID, action string) { t.Errorf("asked %s for %s (%s)", target, permID, action) },
	})
	tester := ui.NewTesterWith(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(20)).Children(func() {
			ctrl.openPage().generalPermissionsSubpage(p, p.SurfaceRaised)
		})
	}, 820, 400, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	if !tester.HasText(tx.SettingsTargetLocalMacOnly("Mac mini")) {
		t.Fatalf("the row must say where to allow it; texts=%v", tester.Texts())
	}
	for _, label := range []string{tx.PermActionGuide(), tx.PermActionRequest(), tx.PermActionOpenSettings()} {
		if slices.Contains(tester.Texts(), label) {
			t.Fatalf("a paired Mac offers %q, which its server refuses; texts=%v", label, tester.Texts())
		}
	}
}

// The "local" target of a phone is the computer it is connected to, so a phone
// that lists its own permissions must not file them under a computer's name.
func TestPhoneListsItsOwnPermissionsOnly(t *testing.T) {
	host := newFakeHost()
	ctrl := New(host)
	ctrl.Scope.TargetServerID = "host:mac-mini"
	if got := ctrl.permissionsTarget(); got != "host:mac-mini" || !ctrl.isNodeScopedPage("general", "permissions") {
		t.Fatalf("a computer shows the device picked in the header, got %q", got)
	}
	host.desktop = false
	if got := ctrl.permissionsTarget(); got != kit.LocalServerID || ctrl.isNodeScopedPage("general", "permissions") {
		t.Fatalf("a phone shows its own permissions and no device to pick, got %q", got)
	}
	if ctrl.isNodeScopedPage("devices", "") {
		t.Fatal("the Devices page offers a device to pick; it lists every device, each with its own page")
	}
}

func TestPermissionCopyNamesTheProgramThatHoldsTheGrant(t *testing.T) {
	for _, locale := range []string{"en", "zh-Hans"} {
		tx := locales.In(locale)
		for _, id := range []string{"screen_recording", "accessibility", "local_network"} {
			if _, desc := permissionCopy(tx, SystemPermissionItem{ID: id, OS: "darwin"}); !strings.Contains(desc, "Kong Server") {
				t.Errorf("%s: macOS lists %s under Kong Server, the row says %q", locale, id, desc)
			}
		}
		if _, desc := permissionCopy(tx, SystemPermissionItem{ID: "local_network", OS: "ios"}); strings.Contains(desc, "Kong Server") {
			t.Errorf("%s: a phone has no Kong Server, the row says %q", locale, desc)
		}
		for name, text := range map[string]string{
			"permission stage": tx.RemoteDesktopPermissionDetail(),
			"control detail":   tx.RemoteDesktopAccessibilityNeeded(),
			"app notice":       tx.RemoteDesktopAppNoticeAccessibility(),
		} {
			if !strings.Contains(text, "Kong Server") {
				t.Errorf("%s: the remote desktop %s asks to allow the wrong program: %q", locale, name, text)
			}
		}
	}
}

func TestWindowsSharedDesktopPageShowsNoMacOnlySettings(t *testing.T) {
	tx := locales.In("en")
	autoUnlock := locales.Catalog.Format("en", "remoteHostAutoUnlock", nil)
	render := func(platform string) *ui.Tester {
		host := newFakeHost()
		ctrl := New(&permFakeHost{fakeHost: host, tx: tx})
		ctrl.RemoteDeviceSettings("host:pc").RemoteHost = kongproto.RemoteHostStatus{
			Platform:        platform,
			ScreenRecording: kongproto.RemoteHostPermissionGranted, Accessibility: kongproto.RemoteHostPermissionGranted,
		}
		p := kit.Colors(false)
		return ui.NewTesterWith(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(20)).Children(func() {
				ctrl.RenderRemoteNodeSharedDesktopSubpage(p, p.SurfaceRaised, "host:pc")
			})
		}, 820, 700, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	}
	mac := render("darwin")
	if !mac.HasText(autoUnlock) || !mac.HasText(tx.SettingsTargetLocalMacOnlyHint()) {
		t.Fatalf("a Mac shows auto-unlock and where to approve it; texts=%v", mac.Texts())
	}
	pc := render("windows")
	if pc.HasText(autoUnlock) || pc.HasText(tx.SettingsTargetLocalMacOnlyHint()) {
		t.Fatalf("a Windows PC shows settings only a Mac has; texts=%v", pc.Texts())
	}
}

// A device's pages sit under Devices: Devices › {device} › Sharing.
func TestDevicePagesSitUnderDevices(t *testing.T) {
	ctrl := New(newFakeHost())
	tx := ctrl.host.Tx()
	if got := subpageParent("device:mini/sharing"); got != "device:mini" {
		t.Fatalf("parent of a device's Sharing page = %q", got)
	}
	if got := subpageParent("device:mini"); got != "" {
		t.Fatalf("a device's page has parent %q, want Devices itself", got)
	}
	if got := ctrl.pageTitle(tx, pageRef{index: CategoryIndex("devices"), subpage: "device:mini"}); got != "title of device:mini" {
		t.Fatalf("a device's page is titled %q", got)
	}
}
