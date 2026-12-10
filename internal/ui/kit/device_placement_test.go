package kit

import (
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/locales"
)

func TestDevicePlacementOptInAndMultipleLabels(t *testing.T) {
	for _, locale := range []string{"en", "zh-Hans"} {
		for _, width := range []int{360, 840} {
			t.Run(locale+"-"+strconv.Itoa(width), func(t *testing.T) {
				tx := locales.In(locale)
				state := DevicePlacementState{}
				cards := []kongproto.NodeCard{{Labels: []string{"build", "quiet"}}}
				tester := ui.NewTesterWith(func(c *ui.Context) {
					ui.Column(c).Fill().Padding(12).Children(func() {
						RenderDevicePlacement(c, "placement", Colors(false), tx, &state, DevicePlacementOptions{Cards: func() []kongproto.NodeCard { return cards }})
					})
				}, width, 556, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
				if state.Requirements != nil || !tester.HasText(tx.DevicePlacementThisDevice()) {
					t.Fatal("placement must default to this device with nil requirements")
				}
				if err := tester.Click(tx.DevicePlacementThisDevice()); err != nil {
					t.Fatal(err)
				}
				clickDevicePlacementSwitch(t, tester, tx.DevicePlacementAutomatic())
				if state.Requirements == nil {
					t.Fatal("enabling automatic placement must create non-nil empty requirements")
				}
				clickDevicePlacementSwitch(t, tester, "build")
				clickDevicePlacementSwitch(t, tester, "quiet")
				if !slices.Equal(state.Requirements.Labels, []string{"build", "quiet"}) {
					t.Fatalf("multiple labels not selected: %+v", state.Requirements)
				}
				tester.Scroll(float32(width)/2, 310, 0, 220)
				minimum, ok := tester.AccessByRole(ui.RolePopUpButton, tx.DevicePlacementMinAvailableMemory())
				if !ok {
					t.Fatal("available memory condition is not accessible")
				}
				tester.ClickAt(minimum.Bounds.X+minimum.Bounds.W/2, minimum.Bounds.Y+minimum.Bounds.H/2)
				if err := tester.Click("8 GiB"); err != nil {
					t.Fatal(err)
				}
				if state.Requirements.MinAvailableMemoryBytes != 8<<30 {
					t.Fatal("available memory condition did not update")
				}
				tester.Scroll(float32(width)/2, 310, 0, -220)
				if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
					if err := os.MkdirAll(dir, 0755); err != nil {
						t.Fatal(err)
					}
					file, err := os.Create(filepath.Join(dir, "placement-"+locale+"-"+strconv.Itoa(width)+".png"))
					if err != nil {
						t.Fatal(err)
					}
					defer file.Close()
					if err := png.Encode(file, tester.Image()); err != nil {
						t.Fatal(err)
					}
				}
				clickDevicePlacementSwitch(t, tester, tx.DevicePlacementAutomatic())
				if state.Requirements != nil {
					t.Fatal("disabling automatic placement must restore nil requirements")
				}
			})
		}
	}
}

func clickDevicePlacementSwitch(t *testing.T, tester *ui.Tester, label string) {
	t.Helper()
	control, ok := tester.AccessByRole(ui.RoleSwitch, label)
	if !ok {
		t.Fatalf("missing switch %q: %v", label, tester.Texts())
	}
	tester.ClickAt(control.Bounds.X+control.Bounds.W/2, control.Bounds.Y+control.Bounds.H/2)
}

func TestDevicePlacementKeepsExplicitHost(t *testing.T) {
	state := DevicePlacementState{}
	tx := locales.In("en")
	tester := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			RenderDevicePlacement(c, "placement", Colors(false), tx, &state, DevicePlacementOptions{HostLabel: "Build Mac"})
		})
	}, 360, 556)
	if !tester.HasText("Build Mac") || state.Requirements != nil {
		t.Fatal("explicit host must not become automatic")
	}
	state.SelectHost(LocalServerID)
	state.Requirements = &kongproto.DeviceRequirements{Labels: []string{"build"}}
	state.SelectHost("explicit-peer")
	if state.Requirements != nil {
		t.Fatal("explicit device selection must turn off earlier automatic placement")
	}
}

func TestDevicePlacementOmitsThisMachineFromRemoteTargets(t *testing.T) {
	tx := locales.In("en")
	cards := []kongproto.NodeCard{
		{
			HostID: "hostid:local-machine",
			Label:  "Local Duplicate",
			Capabilities: kongproto.NodeCapabilities{
				AttachedWorkspaceStatus: kongproto.AttachedWorkspaceStatusFSKitMissing,
			},
		},
		{
			HostID: "hostid:studio",
			Label:  "Mac Studio",
			Capabilities: kongproto.NodeCapabilities{
				SupportsAttachedWorkspace: true,
			},
		},
	}
	state := DevicePlacementState{TargetServerID: "hostid:local-machine"}
	state.SelectHost("self")
	tester := ui.NewTesterWith(func(c *ui.Context) {
		ui.Column(c).Fill().Padding(12).Children(func() {
			RenderDevicePlacement(c, "placement-local-filter", Colors(false), tx, &state, DevicePlacementOptions{
				HostLabel:   "dev",
				LocalHostID: "hostid:local-machine",
				Cards:       func() []kongproto.NodeCard { return cards },
			})
		})
	}, 480, 720, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})

	if state.TargetServerID != "" {
		t.Fatalf("stale local target must be cleared, got %q", state.TargetServerID)
	}
	if err := tester.Click(tx.DevicePlacementTitle() + ": dev"); err != nil {
		t.Fatalf("open placement menu: %v", err)
	}
	if err := tester.Click(tx.DevicePlacementThisDevice()); err != nil {
		t.Fatalf("open remote device picker: %v", err)
	}
	if tester.HasText("Local Duplicate") {
		t.Fatalf("local machine must not be offered as a remote target; texts=%v", tester.Texts())
	}
	if !tester.HasText("Mac Studio") {
		t.Fatalf("expected the remote target to stay selectable; texts=%v", tester.Texts())
	}
}

func TestDevicePlacementHidesRawHostID(t *testing.T) {
	state := DevicePlacementState{}
	tx := locales.In("en")
	cards := []kongproto.NodeCard{{HostID: "hostid:abc", Label: "kong-Build Mac"}}
	tester := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			RenderDevicePlacement(c, "placement", Colors(false), tx, &state, DevicePlacementOptions{
				HostLabel:       "hostid:abc",
				Cards:           func() []kongproto.NodeCard { return cards },
				HideLocalDevice: true,
			})
		})
	}, 360, 556)
	if tester.HasText("hostid:abc") {
		t.Fatalf("raw host id must not be rendered as a device name; texts=%v", tester.Texts())
	}
	if !tester.HasText("Build Mac") {
		t.Fatalf("expected resolved device name; texts=%v", tester.Texts())
	}
}

func TestDevicePlacementIgnoresLocalizedPlaceholderLabels(t *testing.T) {
	state := DevicePlacementState{}
	tx := locales.In("zh-Hans")
	tester := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Children(func() {
			RenderDevicePlacement(c, "placement", Colors(false), tx, &state, DevicePlacementOptions{
				HostLabel:       tx.DevicesPairedUnnamed(),
				HideLocalDevice: true,
			})
		})
	}, 360, 556)
	if tester.HasText(tx.DevicesPairedUnnamed()) {
		t.Fatalf("placeholder label must not render as a device name; texts=%v", tester.Texts())
	}
	if !tester.HasText(tx.DevicePlacementAutomatic()) {
		t.Fatalf("expected automatic device label; texts=%v", tester.Texts())
	}
}

func TestDevicePlacementNoMatchStaysWithDraft(t *testing.T) {
	tx := locales.In("zh-Hans")
	state := DevicePlacementState{Requirements: &kongproto.DeviceRequirements{}, NoMatch: true}
	tester := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Padding(12).Children(func() {
			RenderDevicePlacement(c, "placement", Colors(false), tx, &state, DevicePlacementOptions{})
		})
	}, 360, 556)
	if !tester.HasText(tx.DevicePlacementNoMatch()) {
		t.Fatal("the complete placement failure must be visible alongside the draft")
	}
	if err := tester.Click(tx.DevicePlacementAutomatic()); err != nil || state.NoMatch {
		t.Fatalf("editing the requirements did not dismiss the previous failure: %v", err)
	}
}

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

func TestDevicePlacementHideLocalDeviceShowsRemoteHost(t *testing.T) {
	tx := locales.In("en")
	var state DevicePlacementState
	state.SelectHost("node-studio")
	cards := []kongproto.NodeCard{
		{HostID: LocalServerID, Label: "Local Mac", Platform: "darwin"},
		{HostID: "node-studio", Label: "Studio Mac", Platform: "darwin"},
	}
	tester := ui.NewTesterWith(func(c *ui.Context) {
		ui.Box(c).Fill().Padding(16).AlignItems(ui.Start).Children(func() {
			RenderDevicePlacement(c, "mobile-placement", Colors(false), tx, &state, DevicePlacementOptions{
				HostLabel:       "Studio Mac",
				HideLocalDevice: true,
				Cards:           func() []kongproto.NodeCard { return cards },
			})
		})
	}, 402, 420, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}})
	tester.Frame()
	if !tester.HasText("Studio Mac") {
		t.Fatalf("expected remote host pill label Studio Mac, texts=%v", tester.Texts())
	}
	if tester.HasText(tx.DevicePlacementThisDevice()) {
		t.Fatalf("did not expect local 'This device' fallback when remote host selected and HideLocalDevice is set; texts=%v", tester.Texts())
	}
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		if f, err := os.Create(filepath.Join(dir, "placement-mobile-402.png")); err == nil {
			_ = png.Encode(f, tester.Image())
			_ = f.Close()
		}
	}
}
