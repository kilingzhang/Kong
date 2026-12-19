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

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/locales"
)

func TestDevicePlacementExecutionDeviceUsesResolvedSelection(t *testing.T) {
	session := agentproto.Session{ID: QualifyServerEntityID("owner", "session"), UserSelection: agentproto.ExecutionProfile{ServerID: "worker"}}
	if got := ExecutionDeviceServerID(session); got != "worker" {
		t.Fatalf("execution device = %q, want worker", got)
	}
	session.UserSelection.ServerID = ""
	if got := ExecutionDeviceServerID(session); got != "owner" {
		t.Fatalf("implicit execution device = %q, want owner", got)
	}
}

func TestDevicePlacementMemoryMinimum(t *testing.T) {
	var memory uint64
	tester := ui.NewTesterWith(func(c *ui.Context) {
		ui.Column(c).Fill().Padding(12).Children(func() {
			renderDeviceMemoryMinimum(c, "memory", Colors(false), "Minimum memory", "No minimum", &memory, false)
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
	tester := ui.NewTesterWith(func(c *ui.Context) {
		ui.Column(c).Fill().Padding(12).Gap(8).Children(func() {
			renderDeviceHardwareFilters(c, "hw", Colors(false), tx, &req, []kongproto.NodeCard{card}, false)
		})
	}, 640, 760, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	choose := func(field, value string) {
		t.Helper()
		control, ok := tester.AccessByRole(ui.RolePopUpButton, field)
		if !ok {
			t.Fatalf("missing filter %s", field)
		}
		tester.ClickAt(control.Bounds.X+control.Bounds.W/2, control.Bounds.Y+control.Bounds.H/2)
		item, ok := tester.AccessByRole(ui.RoleOption, value)
		if !ok {
			t.Fatalf("missing option %s for %s", value, field)
		}
		tester.ClickAt(item.Bounds.X+item.Bounds.W/2, item.Bounds.Y+item.Bounds.H/2)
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
	return ui.NewTesterWith(func(c *ui.Context) {
		ui.Column(c).Fill().Padding(16).Justify(ui.End).Children(func() {
			anchor := ui.Button(c.Key("chip"), "chip")
			RenderDevicePlacementPanel(c, "run-elsewhere", Colors(false), tx, state, anchor, options)
		})
	}, 1000, 720, ui.TesterOptions{Preferences: pref})
}

func clickRole(t *testing.T, tester *ui.Tester, role ui.Role, name string) ui.AccessInfo {
	t.Helper()
	info, ok := tester.AccessByRole(role, name)
	if !ok {
		t.Fatalf("missing %q; texts=%v", name, tester.Texts())
	}
	tester.ClickAt(info.Bounds.X+info.Bounds.W/2, info.Bounds.Y+info.Bounds.H/2)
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
		{HostID: "host:studio", Label: "Mac Studio", Capabilities: kongproto.NodeCapabilities{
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
	for _, want := range []string{tx.RunElsewhereTitle(), tx.DevicePlacementThisDevice(), tx.RunElsewhereFilesHere(), "Mac Studio", "Apple M4 Max · 64 GiB · macOS", "Mac mini", tx.RunElsewhereNeedsAccess(), "Old iMac", tx.RunElsewhereLetKongPick()} {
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
	if state.Target() != "host:studio" || state.WorkspaceAttachMode != kongproto.WorkspaceAttachModeAttach {
		t.Fatalf("picking a device did not record it: %+v", state)
	}
	if got := DevicePlacementRunner(tx, &state, cards); got != tx.ChatChipOn("Mac Studio") {
		t.Fatalf("chip runner = %q", got)
	}

	clickRole(t, tester, ui.RoleButton, tx.RunElsewhereLetKongPick())
	if state.Requirements == nil || state.Target() != "" {
		t.Fatalf("Let Kong Pick did not switch to labels: %+v", state)
	}
	if got := DevicePlacementRunner(tx, &state, cards); got != tx.ChatChipOnKongPicks() {
		t.Fatalf("chip runner = %q", got)
	}
	if !tester.HasText(tx.DeviceLabelsTitle()) {
		t.Fatalf("Let Kong Pick shows the labels to choose; texts=%v", tester.Texts())
	}
	saveRunElsewhereRender(t, tester, "run-elsewhere-kong-picks.png")

	clickRole(t, tester, ui.RoleButton, tx.DevicePlacementThisDevice())
	if state.Requirements != nil || state.Target() != "" {
		t.Fatalf("the project's device did not take the chat back: %+v", state)
	}
	if err := tester.Click(tx.DevicePlacementDone()); err != nil || state.Open {
		t.Fatalf("Done did not close the panel: %v", err)
	}
}

// Set Up asks a device for the file access it lacks and picks it; the
// warning under the list says why, and waits for the device's answer.
func TestRunElsewhereSetUpAsksTheDevice(t *testing.T) {
	tx := locales.In("en")
	cards := runElsewhereCards()
	state := DevicePlacementState{Open: true}
	state.SelectHost(LocalServerID)
	asked, refreshed := "", false
	options := DevicePlacementOptions{
		LocalHostID:      "host:local",
		Cards:            func() []kongproto.NodeCard { return cards },
		OnSetUp:          func(serverID string) { asked = serverID; state.MountSetupBusy = true },
		OnRefreshDevices: func() { refreshed = true },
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
	if err := tester.Click(tx.DevicePlacementRefreshStatus()); err != nil || !refreshed {
		t.Fatalf("Check Again did not refresh: %v", err)
	}

	state.MountSetupBusy = false
	state.MountSetupErr = MountSetupResultText(tx, "Mac mini", errors.New("not connected"), kongproto.WSFSOpenSettingsOutput{})
	tester.Frame()
	if !tester.HasText(state.MountSetupErr) {
		t.Fatalf("the failed Set Up is not explained; texts=%v", tester.Texts())
	}
	clickRole(t, tester, ui.RoleButton, "Mac Studio")
	if state.MountSetupErr != "" {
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

// This computer is never offered as another device, and a target saved as
// its host ID falls back to it.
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
	tester := ui.NewTesterWith(func(c *ui.Context) {
		ui.Column(c).Fill().Justify(ui.End).Children(func() {
			anchor := ui.Button(c.Key("chip"), "chip")
			RenderDevicePlacementPanel(c, "run-elsewhere-phone", Colors(false), tx, &state, anchor, DevicePlacementOptions{
				HostLabel: "Studio Mac", HideLocalDevice: true, Cards: func() []kongproto.NodeCard { return cards },
			})
		})
	}, 402, 874, ui.TesterOptions{Preferences: prefs})
	tester.Advance(time.Second)
	texts := tester.Texts()
	if slices.Contains(texts, tx.DevicePlacementThisDevice()) {
		t.Fatalf("a phone's project lives on its computer; texts=%v", texts)
	}
	count := func(name string) (n int) {
		for _, text := range texts {
			if text == name {
				n++
			}
		}
		return n
	}
	if count("Studio Mac") != count("Mac mini") || count("Mac mini") == 0 {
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
	tester := ui.NewTesterWith(func(c *ui.Context) {
		ui.Column(c).Fill().Padding(16).Justify(ui.End).Children(func() {
			RenderDevicePlacementNoMatch(c, "placement", Colors(false), tx, &state)
			anchor := ui.Button(c.Key("chip"), "chip").OnClick(func() { state.Open = true })
			RenderDevicePlacementPanel(c, "placement", Colors(false), tx, &state, anchor, DevicePlacementOptions{})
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

// A scheduled task's Runs on field names its device and opens the panel.
func TestRunElsewhereField(t *testing.T) {
	tx := locales.In("en")
	cards := runElsewhereCards()
	state := DevicePlacementState{}
	state.SelectHost("host:studio")
	tester := ui.NewTesterWith(func(c *ui.Context) {
		ui.Column(c).Fill().Padding(16).Children(func() {
			RenderDevicePlacementField(c, "sched", Colors(false), tx, &state, DevicePlacementOptions{
				HostLabel: "Mac Studio", Cards: func() []kongproto.NodeCard { return cards },
			})
		})
	}, 520, 720, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
	clickRole(t, tester, ui.RolePopUpButton, tx.RunElsewhereRunsOn()+": Mac Studio")
	if !state.Open || !tester.HasText(tx.RunElsewhereTitle()) {
		t.Fatalf("the field did not open the panel; texts=%v", tester.Texts())
	}
	clickRole(t, tester, ui.RoleButton, "Mac mini")
	if err := tester.Click(tx.DevicePlacementDone()); err != nil || state.Open {
		t.Fatalf("Done did not close the panel: %v", err)
	}
	if _, ok := tester.AccessByRole(ui.RolePopUpButton, tx.RunElsewhereRunsOn()+": Mac mini"); !ok {
		t.Fatalf("the field does not name the picked device; texts=%v", tester.Texts())
	}
	state.Requirements = &kongproto.DeviceRequirements{}
	tester.Frame()
	if _, ok := tester.AccessByRole(ui.RolePopUpButton, tx.RunElsewhereRunsOn()+": "+tx.RunElsewhereKongPicks()); !ok {
		t.Fatalf("the field does not say Kong picks; texts=%v", tester.Texts())
	}
}
