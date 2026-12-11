package kit

import (
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/locales"
)

func TestDevicePlacementSelectsRemoteAttachedWorkspaceAndShowsFSKitHint(t *testing.T) {
	tx := locales.In("en")
	cards := []kongproto.NodeCard{
		{
			HostID: "host:local",
			Label:  "MacBook",
			Capabilities: kongproto.NodeCapabilities{
				OS:       "darwin",
				Hostname: "MacBook",
			},
		},
		{
			HostID: "host:mac-studio",
			Label:  "Mac Studio",
			Capabilities: kongproto.NodeCapabilities{
				OS:                        "darwin",
				Hostname:                  "Mac Studio",
				SupportsAttachedWorkspace: false,
				AttachedWorkspaceStatus:   kongproto.AttachedWorkspaceStatusFSKitDisabled,
			},
		},
	}

	state := DevicePlacementState{}
	state.SelectHost(LocalServerID)

	openedFor := ""
	refreshed := false
	tester := ui.NewTesterWith(func(c *ui.Context) {
		ui.Column(c).Fill().Padding(12).Children(func() {
			RenderDevicePlacement(c, "placement-remote", Colors(false), tx, &state, DevicePlacementOptions{
				HostLabel:           "MacBook",
				LocalHostID:         "host:local",
				Cards:               func() []kongproto.NodeCard { return cards },
				OnOpenFSKitSettings: func(serverID string) { openedFor = serverID },
				OnRefreshDevices:    func() { refreshed = true },
			})
		})
	}, 480, 720, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})

	if err := tester.Click("MacBook"); err != nil {
		t.Fatalf("open placement menu: %v", err)
	}
	if !tester.HasText(tx.DevicePlacementChooseDevice()) {
		t.Fatal("expected the inline device list")
	}
	if !tester.HasText("Mac Studio") {
		t.Fatal("expected the remote device row")
	}

	row, ok := tester.AccessByRole(ui.RoleButton, "Mac Studio")
	if !ok {
		t.Fatalf("missing remote device row: %v", tester.Texts())
	}
	tester.ClickAt(row.Bounds.X+row.Bounds.W/2, row.Bounds.Y+row.Bounds.H/2)
	if state.TargetServerID != "host:mac-studio" || state.WorkspaceAttachMode != kongproto.WorkspaceAttachModeAttach {
		t.Fatalf("remote selection not recorded: %+v", state)
	}

	if !tester.HasText(tx.DevicePlacementFSKitDisabled()) {
		t.Fatal("expected FSKit disabled guidance when AttachedWorkspaceStatus == fskit_disabled")
	}
	if err := tester.Click(tx.DevicePlacementOpenRemoteFSKitFmt("Mac Studio")); err != nil {
		t.Fatalf("click remote FSKit settings action: %v", err)
	}
	if openedFor != "host:mac-studio" {
		t.Fatalf("openedFor = %q, want host:mac-studio", openedFor)
	}
	if err := tester.Click(tx.DevicePlacementRefreshStatus()); err != nil {
		t.Fatalf("click refresh status action: %v", err)
	}
	if !refreshed {
		t.Fatal("expected refresh callback invoked")
	}

	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		zhTx := locales.In("zh-Hans")
		zhCards := []kongproto.NodeCard{
			{
				HostID: "host:local",
				Label:  "MacBook Pro",
				Capabilities: kongproto.NodeCapabilities{
					OS:       "darwin",
					Hostname: "MacBook Pro",
				},
			},
			{
				HostID: "host:mac-studio",
				Label:  "Mac Studio",
				Capabilities: kongproto.NodeCapabilities{
					OS:                        "darwin",
					Hostname:                  "Mac Studio",
					SupportsAttachedWorkspace: true,
					AttachedWorkspaceStatus:   kongproto.AttachedWorkspaceStatusReady,
				},
			},
			{
				HostID: "host:mac-studio-2",
				Label:  "Mac mini",
				Capabilities: kongproto.NodeCapabilities{
					OS:                        "darwin",
					Hostname:                  "Mac mini",
					SupportsAttachedWorkspace: false,
					AttachedWorkspaceStatus:   kongproto.AttachedWorkspaceStatusFSKitDisabled,
				},
			},
		}
		renderPreview := func(filename, targetID string) {
			st := DevicePlacementState{
				TargetServerID:      targetID,
				WorkspaceAttachMode: kongproto.WorkspaceAttachModeAttach,
				Open:                true,
			}
			st.SelectHost(LocalServerID)
			tt := ui.NewTesterWith(func(c *ui.Context) {
				ui.Column(c).Fill().Padding(24).AlignItems(ui.Center).Children(func() {
					ui.Text(c, zhTx.AgentNewSession()).FontSize(20).FontWeight(600).TextColor(Colors(false).Text).Margin(0, 0, 12, 0)
					RenderDevicePlacement(c, "preview-"+filename, Colors(false), zhTx, &st, DevicePlacementOptions{
						HostLabel:           "MacBook Pro",
						LocalHostID:         "host:local",
						Cards:               func() []kongproto.NodeCard { return zhCards },
						OnOpenFSKitSettings: func(string) {},
						OnRefreshDevices:    func() {},
					})
				})
			}, 760, 540, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
			f, fErr := os.Create(filepath.Join(dir, filename))
			if fErr != nil {
				t.Fatal(fErr)
			}
			defer f.Close()
			if encErr := png.Encode(f, tt.Image()); encErr != nil {
				t.Fatal(encErr)
			}
		}
		renderPreview("pc-placement-remote-ready.png", "host:mac-studio")
		renderPreview("pc-placement-remote-fskit-disabled.png", "host:mac-studio-2")
	}
}

func TestDevicePlacementOffersWinFspInstallOnRemoteWindows(t *testing.T) {
	tx := locales.In("en")
	cards := []kongproto.NodeCard{
		{HostID: "host:local", Label: "MacBook", Capabilities: kongproto.NodeCapabilities{OS: "darwin", Hostname: "MacBook"}},
		{HostID: "host:win", Label: "Gaming PC", Capabilities: kongproto.NodeCapabilities{
			OS: "windows", Hostname: "Gaming PC", AttachedWorkspaceStatus: kongproto.AttachedWorkspaceStatusWinFspMissing,
		}},
		{HostID: "host:linux", Label: "Build Box", Capabilities: kongproto.NodeCapabilities{
			OS: "linux", Hostname: "Build Box", AttachedWorkspaceStatus: kongproto.AttachedWorkspaceStatusWinFspMissing,
		}},
	}
	render := func(target string) (*ui.Tester, *string) {
		opened := ""
		state := DevicePlacementState{TargetServerID: target, WorkspaceAttachMode: kongproto.WorkspaceAttachModeAttach, Open: true}
		state.SelectHost(LocalServerID)
		tester := ui.NewTesterWith(func(c *ui.Context) {
			ui.Column(c).Fill().Padding(12).Children(func() {
				RenderDevicePlacement(c, "placement-win", Colors(false), tx, &state, DevicePlacementOptions{
					HostLabel:           "MacBook",
					Cards:               func() []kongproto.NodeCard { return cards },
					OnOpenFSKitSettings: func(serverID string) { opened = serverID },
					OnRefreshDevices:    func() {},
				})
			})
		}, 480, 720, ui.TesterOptions{Preferences: ui.Preferences{ReduceMotion: true}})
		return tester, &opened
	}

	tester, opened := render("host:win")
	if !tester.HasText(tx.DevicePlacementWinFspMissingDetail()) {
		t.Fatalf("missing WinFsp explanation; texts=%v", tester.Texts())
	}
	if err := tester.Click(tx.DevicePlacementInstallRemoteWinFspFmt("Gaming PC")); err != nil {
		t.Fatalf("install button missing: %v; texts=%v", err, tester.Texts())
	}
	if *opened != "host:win" {
		t.Fatalf("install requested for %q, want host:win", *opened)
	}

	// The same status code from a non-Windows device cannot be fixed by an installer.
	tester, _ = render("host:linux")
	if slices.Contains(tester.Texts(), tx.DevicePlacementInstallRemoteWinFspFmt("Build Box")) {
		t.Fatalf("only Windows devices can install WinFsp; texts=%v", tester.Texts())
	}
}
