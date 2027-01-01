package kit

import (
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/ui/live"
	"kong/locales"
)

func TestDevicePlacementMemoryMinimum(t *testing.T) {
	var memory uint64
	tester := ui.NewTesterWith(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12)).Children(func() {
			renderDeviceMemoryMinimum("memory", Colors(false), "Minimum memory", "No minimum", func() *uint64 { return &memory }, func() bool { return false })
		})
	}, 360, 556, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	if err := tester.Click("No minimum"); err != nil {
		t.Fatal(err)
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		file, err := os.Create(filepath.Join(dir, "placement-memory.png"))
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		if err := png.Encode(file, tester.Image()); err != nil {
			t.Fatal(err)
		}
	}
	if err := tester.Click("16 GiB"); err != nil {
		t.Fatal(err)
	}
	if memory != 16<<30 {
		t.Fatalf("wrong byte minimum: %d", memory)
	}
}

func TestDevicePlacementHardwareFiltersUseAdvertisedValues(t *testing.T) {
	tx := locales.In("en")
	req := kongproto.DeviceRequirements{Model: "Offline model"}
	card := kongproto.NodeCard{
		Capabilities: kongproto.NodeCapabilities{OS: "darwin", Arch: "arm64"},
		Hardware:     &kongproto.DeviceHardware{Model: "Mac16,9", Chip: "Apple M4 Pro", GPU: "Virtual Display; Apple M4 Pro", CPUCores: 12},
	}
	tester := ui.NewTesterWith(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(12), s.Gap(8)).Children(func() {
			renderDeviceHardwareFilters("hw", Colors(false), tx, func() *kongproto.DeviceRequirements { return &req }, func() []kongproto.NodeCard { return []kongproto.NodeCard{card} }, func() bool { return false })
		})
	}, 640, 760, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	choose := func(field, value string) {
		t.Helper()
		control, ok := tester.AccessByRole(ui.RolePopUpButton, field)
		if !ok {
			t.Fatalf("missing filter %s", field)
		}
		tester.ClickAt(ui.Point{X: control.Bounds.X + control.Bounds.W/2, Y: control.Bounds.Y + control.Bounds.H/2})
		item, ok := tester.AccessByRole(ui.RoleListItem, value)
		if !ok {
			t.Fatalf("missing option %s for %s", value, field)
		}
		tester.ClickAt(ui.Point{X: item.Bounds.X + item.Bounds.W/2, Y: item.Bounds.Y + item.Bounds.H/2})
	}
	if !tester.HasText("Offline model") {
		t.Fatal("a saved filter disappeared when its device was offline")
	}
	choose(tx.DeviceAttributeOS(), "macos")
	choose(tx.DeviceAttributeModel(), "Mac16,9")
	choose(tx.DeviceAttributeGPU(), "Apple M4 Pro")
	choose(tx.DevicePlacementMinCores(), "12")
	choose(tx.DevicePlacementMinDisk(), "16 GiB")
	if req.OS != "macos" || req.Model != "Mac16,9" || req.GPU != "Apple M4 Pro" || req.MinCPUCores != 12 || req.MinFreeDiskBytes != 16<<30 {
		t.Fatalf("incorrect hardware requirements: %+v", req)
	}
}

func TestDevicePlacementLabelsRetainUnavailableSelections(t *testing.T) {
	labels := DevicePlacementLabels([]kongproto.NodeCard{{Labels: []string{"build", "build", ""}}}, []string{"offline"})
	if !slices.Equal(labels, []string{"build", "offline"}) {
		t.Fatalf("unexpected labels: %v", labels)
	}
}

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
	if got := MountSetupResultText(tx, "", unreachable, kongproto.WSFSOpenSettingsOutput{}); !strings.Contains(got, tx.DevicesUnnamed()) {
		t.Fatalf("a device without a name needs the placeholder name: %q", got)
	}
}

// runElsewhereTester renders Run on Another Device open over an anchor.
func runElsewhereTester(tx locales.Messages, state *DevicePlacementState, options DevicePlacementOptions, prefs ...ui.Preferences) *ui.Tester {
	pref := ui.Preferences{ReduceMotion: true}
	if len(prefs) > 0 {
		pref = prefs[0]
	}
	return ui.NewTesterWith(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Justify(s.End)).Children(func() {
			anchor := ui.Button("chip").Key("chip")
			RenderDevicePlacementPanel("run-elsewhere", Colors(false), tx, state, anchor, func() DevicePlacementOptions { return options })
		})
	}, 1000, 720, ui.TesterOptions{Preferences: pref})
}

func clickRole(t *testing.T, tester *ui.Tester, role ui.AccessRole, name string) ui.AccessInfo {
	t.Helper()
	info, ok := tester.AccessByRole(role, name)
	if !ok {
		t.Fatalf("missing %q; texts=%v", name, tester.Texts())
	}
	tester.ClickAt(ui.Point{X: info.Bounds.X + info.Bounds.W/2, Y: info.Bounds.Y + info.Bounds.H/2})
	tester.Frame()
	return info
}

func saveRunElsewhereRender(t *testing.T, tester *ui.Tester, name string) {
	t.Helper()
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		return
	}
	file, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := png.Encode(file, tester.Image()); err != nil {
		t.Fatal(err)
	}
}

func runElsewhereCards() []kongproto.NodeCard {
	return []kongproto.NodeCard{
		{HostID: "host:local", Label: "MacBook", Capabilities: kongproto.NodeCapabilities{OS: "darwin", Hostname: "MacBook"}},
		{HostID: "host:studio", Label: "Mac Studio", Labels: []string{"build", "gpu"}, Capabilities: kongproto.NodeCapabilities{
			OS: "darwin", Hostname: "Mac Studio", SupportsAttachedWorkspace: true, AttachedWorkspaceStatus: kongproto.AttachedWorkspaceStatusReady,
		}, Hardware: &kongproto.DeviceHardware{Chip: "Apple M4 Max", MemoryBytes: 64 << 30}},
		{HostID: "host:mini", Label: "Mac mini", Capabilities: kongproto.NodeCapabilities{
			OS: "darwin", Hostname: "Mac mini", AttachedWorkspaceStatus: kongproto.AttachedWorkspaceStatusFSKitDisabled,
		}},
		{HostID: "host:old", Label: "Old iMac", Capabilities: kongproto.NodeCapabilities{
			OS: "darwin", Hostname: "Old iMac", AttachedWorkspaceStatus: kongproto.AttachedWorkspaceStatusUnsupportedOS,
		}},
		{HostID: "host:away", Label: "Travel Mac", Capabilities: kongproto.NodeCapabilities{OS: "darwin", Hostname: "Travel Mac"}},
	}
}

// Run on Another Device lists the project's device first, every other
// online device with its hardware, and Let Kong Pick; picking one changes
// what the chip says.
func TestRunElsewhereListsOnlineDevicesAndChangesTheChip(t *testing.T) {
	tx := locales.In("en")
	cards := runElsewhereCards()
	state := DevicePlacementState{Open: true}
	state.SelectHost(LocalServerID)
	options := DevicePlacementOptions{
		LocalHostID: "host:local",
		Cards:       func() []kongproto.NodeCard { return cards },
		Online:      func(hostID string) bool { return hostID != "host:away" },
	}
	tester := runElsewhereTester(tx, &state, options)
	texts := tester.Texts()
	for _, want := range []string{tx.RunElsewhereTitle(), tx.DevicePlacementThisDevice(), tx.RunElsewhereFilesHere(), "Mac Studio", "Apple M4 Max · 64 GiB", "Mac mini", tx.RunElsewhereNeedsAccess(), "Old iMac", tx.RunElsewhereLetKongPick()} {
		if !slices.Contains(texts, want) {
			t.Fatalf("missing %q; texts=%v", want, texts)
		}
	}
	if slices.Contains(texts, "Travel Mac") || slices.Contains(texts, "MacBook") {
		t.Fatalf("an offline device or this one listed twice; texts=%v", texts)
	}
	if old, ok := tester.AccessByRole(ui.RoleButton, "Old iMac"); !ok || !old.Disabled {
		t.Fatalf("a device that cannot open the files must not be picked: %+v", old)
	}
	if got := DevicePlacementRunner(tx, &state, cards); got != "" {
		t.Fatalf("the project's device runs the chat by default, chip says %q", got)
	}
	saveRunElsewhereRender(t, tester, "run-elsewhere-desktop.png")

	clickRole(t, tester, ui.RoleButton, "Mac Studio")
	if state.Target() != "host:studio" {
		t.Fatalf("picking a device did not record it: %+v", state)
	}
	if got := DevicePlacementRunner(tx, &state, cards); got != tx.ChatChipOn("Mac Studio") {
		t.Fatalf("chip runner = %q", got)
	}
	if state.Open || tester.HasText(tx.DevicePlacementDone()) {
		t.Fatal("one press picks a device and closes the panel")
	}

	state.Open = true
	live.Changed()
	tester.Frame()
	saveRunElsewhereRender(t, tester, "run-elsewhere-picked.png")
	clickRole(t, tester, ui.RoleButton, tx.RunElsewhereLetKongPick())
	if state.Requirements == nil || state.Target() != "" {
		t.Fatalf("Let Kong Pick did not switch to labels: %+v", state)
	}
	if got := DevicePlacementRunner(tx, &state, cards); got != tx.ChatChipOnKongPicks() {
		t.Fatalf("chip runner = %q", got)
	}
	clickRole(t, tester, ui.RoleCheckBox, "build")
	clickRole(t, tester, ui.RoleCheckBox, "gpu")
	clickRole(t, tester, ui.RoleCheckBox, "build")
	if !slices.Equal(state.Requirements.Labels, []string{"gpu"}) {
		t.Fatalf("labels asked for = %v", state.Requirements.Labels)
	}
	saveRunElsewhereRender(t, tester, "run-elsewhere-kong-picks.png")
	if err := tester.Click(tx.DevicePlacementDone()); err != nil || state.Open || state.Requirements == nil {
		t.Fatalf("Done did not close the panel with its requirements: %v %+v", err, state)
	}

	state.Open = true
	live.Changed()
	tester.Frame()
	clickRole(t, tester, ui.RoleButton, tx.DevicePlacementThisDevice())
	if state.Requirements != nil || state.Target() != "" || state.Open {
		t.Fatalf("the project's device did not take the chat back: %+v", state)
	}
}

// Set Up asks a device for the file access it lacks and picks it; the
// warning under the list says why, and waits for the device's answer.
func TestRunElsewhereSetUpAsksTheDevice(t *testing.T) {
	tx := locales.In("en")
	cards := runElsewhereCards()
	state := DevicePlacementState{Open: true}
	state.SelectHost(LocalServerID)
	asked, checked := "", ""
	options := DevicePlacementOptions{
		LocalHostID:  "host:local",
		Cards:        func() []kongproto.NodeCard { return cards },
		OnSetUp:      func(serverID string) { asked = serverID; state.MountSetupBusy = true },
		OnCheckAgain: func(serverID string) { checked = serverID },
	}
	tester := runElsewhereTester(tx, &state, options)
	clickRole(t, tester, ui.RoleButton, tx.RunElsewhereSetUp())
	if asked != "host:mini" || state.Target() != "host:mini" {
		t.Fatalf("Set Up asked %q, target %q", asked, state.Target())
	}
	if !tester.HasText(tx.DevicePlacementFSKitDisabled()) || !tester.HasText(tx.DevicePlacementSetupWaitingFmt("Mac mini")) {
		t.Fatalf("the warning and the wait are not shown; texts=%v", tester.Texts())
	}
	if setUp, ok := tester.AccessByRole(ui.RoleButton, tx.RunElsewhereSetUp()); !ok || !setUp.Disabled {
		t.Fatalf("a second Set Up while the device has not answered: %+v", setUp)
	}
	saveRunElsewhereRender(t, tester, "run-elsewhere-set-up.png")
	if err := tester.Click(tx.DevicePlacementRefreshStatus()); err != nil || checked != "host:mini" {
		t.Fatalf("Check Again asked %q: %v", checked, err)
	}

	state.MountSetupBusy = false
	state.MountSetupErr = MountSetupResultText(tx, "Mac mini", errors.New("not connected"), kongproto.WSFSOpenSettingsOutput{})
	live.Changed()
	tester.Frame()
	if !tester.HasText(state.MountSetupErr) {
		t.Fatalf("the failed Set Up is not explained; texts=%v", tester.Texts())
	}
	clickRole(t, tester, ui.RoleButton, "Mac Studio")
	if state.MountSetupErr != "" || state.Open {
		t.Fatalf("another choice must drop the failure: %+v", state)
	}
}

// Only Windows can install WinFsp; another system with the same status
// cannot be set up from here.
func TestRunElsewhereSetUpOnlyWhereItCanWork(t *testing.T) {
	tx := locales.In("en")
	cards := []kongproto.NodeCard{
		{HostID: "host:win", Label: "Gaming PC", Capabilities: kongproto.NodeCapabilities{
			OS: "windows", Hostname: "Gaming PC", AttachedWorkspaceStatus: kongproto.AttachedWorkspaceStatusWinFspMissing,
		}},
		{HostID: "host:linux", Label: "Build Box", Capabilities: kongproto.NodeCapabilities{
			OS: "linux", Hostname: "Build Box", AttachedWorkspaceStatus: kongproto.AttachedWorkspaceStatusWinFspMissing,
		}},
	}
	state := DevicePlacementState{Open: true}
	state.SelectHost(LocalServerID)
	asked := ""
	tester := runElsewhereTester(tx, &state, DevicePlacementOptions{
		Cards: func() []kongproto.NodeCard { return cards }, OnSetUp: func(serverID string) { asked = serverID },
	})
	clickRole(t, tester, ui.RoleButton, tx.RunElsewhereSetUp())
	if asked != "host:win" {
		t.Fatalf("Set Up asked %q, want host:win", asked)
	}
	if box, ok := tester.AccessByRole(ui.RoleButton, "Build Box"); !ok || !box.Disabled {
		t.Fatalf("Build Box cannot install WinFsp: %+v", box)
	}
}

// This computer is no other device for a project of its own, and a target
// saved as its host ID falls back to it. It can run a chat in a project
// elsewhere.
func TestRunElsewhereOmitsThisMachine(t *testing.T) {
	tx := locales.In("en")
	cards := []kongproto.NodeCard{
		{HostID: "hostid:local-machine", Label: "Local Duplicate"},
		{HostID: "hostid:studio", Label: "Mac Studio", Capabilities: kongproto.NodeCapabilities{SupportsAttachedWorkspace: true}},
	}
	state := DevicePlacementState{TargetServerID: "hostid:local-machine", Open: true}
	state.SelectHost(LocalServerID)
	tester := runElsewhereTester(tx, &state, DevicePlacementOptions{LocalHostID: "hostid:local-machine", Cards: func() []kongproto.NodeCard { return cards }})
	if state.TargetServerID != "" {
		t.Fatalf("stale local target must be cleared, got %q", state.TargetServerID)
	}
	if tester.HasText("Local Duplicate") || !tester.HasText("Mac Studio") {
		t.Fatalf("texts=%v", tester.Texts())
	}

	state = DevicePlacementState{Open: true}
	state.SelectHost("hostid:studio")
	tester = runElsewhereTester(tx, &state, DevicePlacementOptions{HostLabel: "Mac Studio", LocalHostID: "hostid:local-machine", Cards: func() []kongproto.NodeCard { return cards }})
	clickRole(t, tester, ui.RoleButton, "Local Duplicate")
	if state.Target() != "hostid:local-machine" {
		t.Fatalf("this computer cannot run a chat in a project of Mac Studio: %+v", state)
	}
}

// On a phone the project's device is the computer, named, never "This
// device", and the panel is a sheet.
func TestRunElsewhereOnAPhone(t *testing.T) {
	tx := locales.In("en")
	cards := []kongproto.NodeCard{
		{HostID: "host:studio", Label: "Studio Mac"},
		{HostID: "host:mini", Label: "Mac mini", Capabilities: kongproto.NodeCapabilities{SupportsAttachedWorkspace: true}},
	}
	state := DevicePlacementState{Open: true}
	state.SelectHost(LocalServerID)
	prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tester := ui.NewTesterWith(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Justify(s.End)).Children(func() {
			anchor := ui.Button("chip").Key("chip")
			RenderDevicePlacementPanel("run-elsewhere-phone", Colors(false), tx, &state, anchor, func() DevicePlacementOptions {
				return DevicePlacementOptions{
					HostLabel: "Studio Mac", HideLocalDevice: true, Cards: func() []kongproto.NodeCard { return cards },
				}
			})
		})
	}, 402, 874, ui.TesterOptions{Preferences: prefs})
	tester.Advance(time.Second)
	texts := tester.Texts()
	if slices.Contains(texts, tx.DevicePlacementThisDevice()) {
		t.Fatalf("a phone's project lives on its computer; texts=%v", texts)
	}
	count := func(name string) (n int) {
		for _, info := range tester.AccessAll() {
			if info.Role == ui.RoleButton && info.Name == name {
				n++
			}
		}
		return n
	}
	if count("Studio Mac") != 1 || count("Mac mini") != 1 {
		t.Fatalf("the computer must be listed once, as the project's device; texts=%v", texts)
	}
	saveRunElsewhereRender(t, tester, "run-elsewhere-phone.png")
}

// With no other device online the panel says so instead of an empty list.
func TestRunElsewhereSaysWhenNoOtherDeviceIsOnline(t *testing.T) {
	tx := locales.In("zh-Hans")
	state := DevicePlacementState{Open: true}
	state.SelectHost(LocalServerID)
	tester := runElsewhereTester(tx, &state, DevicePlacementOptions{HostLabel: tx.DevicesUnnamed()})
	if !tester.HasText(tx.RunElsewhereNoOthers()) || !tester.HasText(tx.DevicePlacementThisDevice()) {
		t.Fatalf("texts=%v", tester.Texts())
	}
	saveRunElsewhereRender(t, tester, "run-elsewhere-none-zh.png")
}

// A raw host ID or a placeholder never stands for a device's name.
func TestRunElsewhereNamesDevices(t *testing.T) {
	tx := locales.In("en")
	cards := []kongproto.NodeCard{{HostID: "hostid:abc", Label: "kong-Build Mac"}}
	state := DevicePlacementState{Open: true}
	state.SelectHost("hostid:abc")
	tester := runElsewhereTester(tx, &state, DevicePlacementOptions{HostLabel: "hostid:abc", Cards: func() []kongproto.NodeCard { return cards }, HideLocalDevice: true})
	if tester.HasText("hostid:abc") || !tester.HasText("Build Mac") {
		t.Fatalf("texts=%v", tester.Texts())
	}
	state = DevicePlacementState{Open: true}
	state.SelectHost("node")
	tester = runElsewhereTester(tx, &state, DevicePlacementOptions{HostLabel: tx.GatewayIngressTitle(), HideLocalDevice: true})
	if tester.HasText(tx.GatewayIngressTitle()) || !tester.HasText(tx.DevicesUnnamed()) {
		t.Fatalf("texts=%v", tester.Texts())
	}
}

// When no device has the chosen labels the draft says so, and the next
// choice in the panel takes the message away.
func TestRunElsewhereNoMatchStaysWithTheDraft(t *testing.T) {
	tx := locales.In("en")
	state := DevicePlacementState{Requirements: &kongproto.DeviceRequirements{}, NoMatch: true}
	tester := ui.NewTesterWith(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Justify(s.End)).Children(func() {
			RenderDevicePlacementNoMatch("placement", Colors(false), tx, &state)
			anchor := ui.Button("chip").Key("chip").OnClick(func() { state.Open = true })
			RenderDevicePlacementPanel("placement", Colors(false), tx, &state, anchor, func() DevicePlacementOptions { return DevicePlacementOptions{} })
		})
	}, 520, 720, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	if !tester.HasText(tx.DevicePlacementNoMatch()) {
		t.Fatalf("texts=%v", tester.Texts())
	}
	if err := tester.Click("chip"); err != nil {
		t.Fatal(err)
	}
	clickRole(t, tester, ui.RoleButton, tx.DevicePlacementThisDevice())
	if state.NoMatch || tester.HasText(tx.DevicePlacementNoMatch()) {
		t.Fatalf("a new choice must drop the old failure: %+v", state)
	}
}

// The card of an agent has the devices it can run on side by side, and says
// what the picked one needs.
func TestRunElsewhereInACard(t *testing.T) {
	tx := locales.In("en")
	cards := runElsewhereCards()
	state := DevicePlacementState{}
	state.SelectHost("host:studio")
	options := DevicePlacementOptions{HostLabel: "Mac Studio", Cards: func() []kongproto.NodeCard { return cards }}
	tester := ui.NewTesterWith(func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16)).Children(func() {
			RenderDevicePlacementPicks("sched", Colors(false), tx, &state, func() DevicePlacementOptions { return options })
		})
	}, 520, 720, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	on := func() string {
		t.Helper()
		tester.Frame()
		for _, n := range tester.AccessAll() {
			if n.Role == ui.RoleRadio && n.Checked {
				return n.Name
			}
		}
		return ""
	}
	if got := on(); got != "Mac Studio" || DevicePlacementName(tx, &state, options) != "" {
		t.Fatalf("it runs on %q, and the line names a device only when it is another one", got)
	}
	clickRole(t, tester, ui.RoleRadio, "Mac mini")
	if got := on(); got != "Mac mini" || DevicePlacementName(tx, &state, options) != "Mac mini" || !tester.HasText(tx.DevicePlacementFSKitDisabled()) {
		t.Fatalf("it runs on %q, and a device without file access must say how to get it; texts=%v", got, tester.Texts())
	}
	clickRole(t, tester, ui.RoleRadio, tx.RunElsewhereKongPicks())
	if got := on(); got != tx.RunElsewhereKongPicks() || state.Target() != "" || state.Requirements == nil || !tester.HasText(tx.DevicePlacementHint()) {
		t.Fatalf("it runs on %q, and what Kong picks by does not show; texts=%v", got, tester.Texts())
	}
	clickRole(t, tester, ui.RoleRadio, "Mac Studio")
	if got := on(); got != "Mac Studio" || state.Requirements != nil {
		t.Fatalf("back on the project's device it runs on %q", got)
	}

	// With a single device there is nothing to pick, and no name to say.
	state, options = DevicePlacementState{}, DevicePlacementOptions{}
	if on() != "" || DevicePlacementName(tx, &state, options) != "" {
		t.Fatalf("with one device another one is offered: %v", tester.Texts())
	}
}

// Every device is one line of the same height, its name and hardware within
// it, whatever the length of either.
func TestRunElsewhereKeepsEachDeviceOnOneLine(t *testing.T) {
	tx := locales.In("zh-Hans")
	mac := func(id, label string) kongproto.NodeCard {
		return kongproto.NodeCard{HostID: id, Label: label, Capabilities: kongproto.NodeCapabilities{OS: "darwin", Hostname: label, SupportsAttachedWorkspace: true},
			Hardware: &kongproto.DeviceHardware{Chip: "Apple M4", MemoryBytes: 16 << 30}}
	}
	magic := kongproto.NodeCard{HostID: "host:workshop", Label: "workshop", Capabilities: kongproto.NodeCapabilities{OS: "windows", Hostname: "workshop", SupportsAttachedWorkspace: true},
		Hardware: &kongproto.DeviceHardware{Chip: "13th Gen Intel(R) Core(TM) i9-13900K", MemoryBytes: 64 << 30}}
	long := mac("host:long", "a-computer-with-quite-a-long-name-in-the-office")
	for _, tc := range []struct {
		name, project, target string
		cards                 []kongproto.NodeCard
		dark                  bool
	}{
		{"run-elsewhere-lines-zh", "host:workshop", "host:dev-remote", []kongproto.NodeCard{magic, mac("host:dev", "dev"), mac("host:dev-remote", "dev-remote"), mac("host:game", "game")}, false},
		{"run-elsewhere-lines-zh-dark", "host:workshop", "host:dev-remote", []kongproto.NodeCard{magic, mac("host:dev", "dev"), mac("host:dev-remote", "dev-remote"), mac("host:game", "game")}, true},
		{"run-elsewhere-lines-long", "host:dev", "", []kongproto.NodeCard{magic, mac("host:dev", "dev"), long}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := DevicePlacementState{Open: true, TargetServerID: tc.target}
			state.SelectHost(tc.project)
			tester := ui.NewTesterWith(func() {
				ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Background(Colors(tc.dark).Canvas)).Children(func() {
					anchor := ui.Button("chip").Key("chip")
					RenderDevicePlacementPanel("lines", Colors(tc.dark), tx, &state, anchor, func() DevicePlacementOptions {
						return DevicePlacementOptions{Cards: func() []kongproto.NodeCard { return tc.cards }}
					})
				})
			}, 1000, 720, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}, Dark: tc.dark})
			tester.SetScale(2)
			tester.Frame()
			saveRunElsewhereRender(t, tester, tc.name+".png")
			height := float32(0)
			for _, card := range tc.cards {
				row, ok := tester.AccessByRole(ui.RoleButton, card.Label)
				if !ok {
					t.Fatalf("missing %s; texts=%v", card.Label, tester.Texts())
				}
				if height == 0 {
					height = row.Bounds.H
				}
				if row.Bounds.H != height || row.Bounds.H > 34 {
					t.Fatalf("%s is %v tall, the first device %v", card.Label, row.Bounds.H, height)
				}
			}
		})
	}
}

// What unfolds under a long list of devices scrolls into view above Done.
func TestRunElsewhereShowsTheRequirementsItUnfolds(t *testing.T) {
	tx := locales.In("zh-Hans")
	var cards []kongproto.NodeCard
	for _, name := range []string{"dev", "dev-remote", "game", "studio", "mini", "office", "attic", "travel"} {
		cards = append(cards, kongproto.NodeCard{HostID: "host:" + name, Label: name, Labels: []string{"构建", "gpu"},
			Capabilities: kongproto.NodeCapabilities{OS: "darwin", SupportsAttachedWorkspace: true}, Hardware: &kongproto.DeviceHardware{Chip: "Apple M4", MemoryBytes: 16 << 30}})
	}
	state := DevicePlacementState{Open: true}
	state.SelectHost("host:dev")
	tester := runElsewhereTester(tx, &state, DevicePlacementOptions{Cards: func() []kongproto.NodeCard { return cards }})
	above := func(role ui.AccessRole, name string) {
		t.Helper()
		tester.Advance(time.Second)
		tester.Frame()
		done, ok := tester.AccessByRole(ui.RoleButton, tx.DevicePlacementDone())
		control, found := tester.AccessByRole(role, name)
		if !ok || !found || control.Bounds.Y+control.Bounds.H > done.Bounds.Y {
			t.Fatalf("%q is out of sight: %+v, Done %+v", name, control.Bounds, done.Bounds)
		}
	}
	clickRole(t, tester, ui.RoleButton, tx.RunElsewhereLetKongPick())
	above(ui.RoleButton, tx.DevicePlacementHardware())
	clickRole(t, tester, ui.RoleButton, tx.DevicePlacementHardware())
	above(ui.RolePopUpButton, tx.DevicePlacementMinDisk())
	saveRunElsewhereRender(t, tester, "run-elsewhere-hardware-zh.png")
}

func TestShortChipName(t *testing.T) {
	for chip, want := range map[string]string{
		"Apple M4 Max":                              "Apple M4 Max",
		"13th Gen Intel(R) Core(TM) i9-13900K":      "Intel Core i9-13900K",
		"Intel(R) Xeon(R) CPU E5-2680 v4 @ 2.40GHz": "Intel Xeon CPU E5-2680 v4",
		"Intel(R) Core(TM) i7-8700 CPU @ 3.20GHz":   "Intel Core i7-8700",
		"AMD Ryzen 9 7950X 16-Core Processor":       "AMD Ryzen 9 7950X",
		"":                                          "",
	} {
		if got := shortChipName(chip); got != want {
			t.Errorf("shortChipName(%q) = %q, want %q", chip, got, want)
		}
	}
}
