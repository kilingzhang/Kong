package kit

import (
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/locales"
)

func TestMountSetupResultText(t *testing.T) {
	tx := locales.In("en")
	unreachable := errors.New("not connected to host host:mini")
	cases := []struct {
		name   string
		err    error
		out    kongproto.WSFSOpenSettingsOutput
		silent bool
	}{
		{"settings opened on the device", nil, kongproto.WSFSOpenSettingsOutput{Opened: true}, true},
		{"user turned the system prompt down", nil, kongproto.WSFSOpenSettingsOutput{}, true},
		{"device reported why nothing opened", nil, kongproto.WSFSOpenSettingsOutput{OpenError: " extension missing "}, false},
		{"device did not answer", unreachable, kongproto.WSFSOpenSettingsOutput{Opened: true}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := MountSetupResultText(tx, "Mac mini", tc.err, tc.out)
			if (got == "") != tc.silent {
				t.Fatalf("MountSetupResultText() = %q, silent = %v", got, tc.silent)
			}
		})
	}
	if got := MountSetupResultText(tx, "Mac mini", nil, kongproto.WSFSOpenSettingsOutput{OpenError: " extension missing "}); got != tx.DevicePlacementSetupFailedFmt("Mac mini", "extension missing") {
		t.Fatalf("reason from the device = %q", got)
	}
	got := MountSetupResultText(tx, "Mac mini", unreachable, kongproto.WSFSOpenSettingsOutput{})
	if !strings.Contains(got, "Mac mini") || !strings.Contains(got, unreachable.Error()) {
		t.Fatalf("an unreachable device must be named with its reason: %q", got)
	}
	if got := MountSetupResultText(tx, "", unreachable, kongproto.WSFSOpenSettingsOutput{}); !strings.Contains(got, tx.DevicesPairedUnnamed()) {
		t.Fatalf("a device without a name needs the placeholder name: %q", got)
	}
}

func TestDevicePlacementShowsSetupFailureAndClearsItOnAnotherChoice(t *testing.T) {
	tx := locales.In("en")
	cards := []kongproto.NodeCard{
		{HostID: "host:local", Label: "MacBook", Capabilities: kongproto.NodeCapabilities{OS: "darwin", Hostname: "MacBook"}},
		{HostID: "host:mini", Label: "Mac mini", Capabilities: kongproto.NodeCapabilities{
			OS: "darwin", Hostname: "Mac mini", AttachedWorkspaceStatus: kongproto.AttachedWorkspaceStatusFSKitDisabled,
		}},
	}
	state := DevicePlacementState{TargetServerID: "host:mini", WorkspaceAttachMode: kongproto.WorkspaceAttachModeAttach, Open: true}
	state.SelectHost(LocalServerID)
	failure := MountSetupResultText(tx, "Mac mini", errors.New("not connected to host host:mini"), kongproto.WSFSOpenSettingsOutput{})
	state.MountSetupErr = failure
	tester := ui.NewTesterWith(func(c *ui.Context) {
		ui.Column(c).Fill().Padding(12).Children(func() {
			RenderDevicePlacement(c, "placement-setup-failure", Colors(false), tx, &state, DevicePlacementOptions{
				HostLabel:   "MacBook",
				LocalHostID: "host:local",
				Cards:       func() []kongproto.NodeCard { return cards },
			})
		})
	}, 480, 720, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	if !tester.HasText(failure) {
		t.Fatalf("the failure of the setup action is not shown; texts=%v", tester.Texts())
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		file, err := os.Create(filepath.Join(dir, "placement-setup-failure.png"))
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		if err := png.Encode(file, tester.Image()); err != nil {
			t.Fatal(err)
		}
	}

	// The message belongs to the device it was started for.
	local, ok := tester.AccessByRole(ui.RoleButton, tx.DevicePlacementThisDevice())
	if !ok {
		t.Fatalf("missing the local device row: %v", tester.Texts())
	}
	tester.ClickAt(local.Bounds.X+local.Bounds.W/2, local.Bounds.Y+local.Bounds.H/2)
	tester.Frame()
	if state.MountSetupErr != "" || tester.HasText(failure) {
		t.Fatalf("another device choice must drop the failure; state=%+v texts=%v", state, tester.Texts())
	}
}

// The action holds a system prompt open on the device until the user answers
// it, so a tap in that time would start a second prompt there.
func TestDevicePlacementHoldsTheSetupActionUntilTheDeviceAnswers(t *testing.T) {
	tx := locales.In("en")
	cards := []kongproto.NodeCard{
		{HostID: "host:local", Label: "MacBook", Capabilities: kongproto.NodeCapabilities{OS: "darwin", Hostname: "MacBook"}},
		{HostID: "host:pc", Label: "Gaming PC", Capabilities: kongproto.NodeCapabilities{
			OS: "windows", Hostname: "Gaming PC", AttachedWorkspaceStatus: kongproto.AttachedWorkspaceStatusWinFspMissing,
		}},
	}
	taps := 0
	render := func(busy bool) *ui.Tester {
		state := DevicePlacementState{
			TargetServerID: "host:pc", WorkspaceAttachMode: kongproto.WorkspaceAttachModeAttach, Open: true, MountSetupBusy: busy,
		}
		state.SelectHost(LocalServerID)
		return ui.NewTesterWith(func(c *ui.Context) {
			ui.Column(c).Fill().Padding(12).Children(func() {
				RenderDevicePlacement(c, "placement-setup-busy", Colors(false), tx, &state, DevicePlacementOptions{
					HostLabel:           "MacBook",
					LocalHostID:         "host:local",
					Cards:               func() []kongproto.NodeCard { return cards },
					OnOpenFSKitSettings: func(string) { taps++ },
				})
			})
		}, 480, 720, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	}

	label := tx.DevicePlacementInstallRemoteWinFspFmt("Gaming PC")
	tester := render(false)
	if err := tester.Click(label); err != nil {
		t.Fatalf("install button missing: %v; texts=%v", err, tester.Texts())
	}
	if taps != 1 {
		t.Fatalf("the tap started %d setups, want 1", taps)
	}

	tester = render(true)
	if waiting := tx.DevicePlacementSetupWaitingFmt("Gaming PC"); !tester.HasText(waiting) {
		t.Fatalf("the wait for the device is not shown; texts=%v", tester.Texts())
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		file, err := os.Create(filepath.Join(dir, "placement-setup-waiting.png"))
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		if err := png.Encode(file, tester.Image()); err != nil {
			t.Fatal(err)
		}
	}
	button, ok := tester.AccessByRole(ui.RoleButton, label)
	if !ok {
		t.Fatalf("install button missing while the device has not answered; texts=%v", tester.Texts())
	}
	if !button.Disabled {
		t.Fatalf("the setup action must wait for the device: %+v", button)
	}
	tester.ClickAt(button.Bounds.X+button.Bounds.W/2, button.Bounds.Y+button.Bounds.H/2)
	tester.Frame()
	if taps != 1 {
		t.Fatalf("a tap started %d setups while the device had not answered, want 1", taps)
	}
}
