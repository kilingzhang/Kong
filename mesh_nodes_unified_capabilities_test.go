package main

import (
	"kong/internal/agentproto"
	settingsui "kong/internal/ui/settings"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
	"kong/internal/ui/kit"
)

func TestUnifiedSettingsNodeCapabilitiesAndMeshProfileParity(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("KONG_STATE_DIR", t.TempDir())

	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)

	// Simulate an iPad / mobile client connected to a macOS Kong Server ingress node.
	mobileFlag := false
	a.wsCtrl().NavB.PlatformDesktopOverride = &mobileFlag
	defer func() { a.wsCtrl().NavB.PlatformDesktopOverride = nil }()

	macCaps := kongproto.NodeCapabilities{
		OS:                         "darwin",
		Arch:                       "arm64",
		Hostname:                   "mac-studio",
		SupportsSSHOutbound:        true,
		SupportsTailscale:          true,
		SupportsRemoteDesktop:      true,
		SupportsResourceProtection: true,
		SupportsKongCLI:            true,
		SupportsCreationMode:       true,
	}
	linuxCaps := kongproto.NodeCapabilities{
		OS:                         "linux",
		Arch:                       "amd64",
		Hostname:                   "linux-gpu",
		SupportsSSHOutbound:        true,
		SupportsTailscale:          true,
		SupportsRemoteDesktop:      false,
		SupportsResourceProtection: false,
		SupportsKongCLI:            true,
		SupportsCreationMode:       false,
	}

	fg := newFakeGateway("hostid:mac-studio")
	a.gw.Mu.Lock()
	a.gw.Client = fg
	a.gw.ActiveGatewayID = "icloud:hostid:mac-studio"
	a.gw.ActiveGatewayLabel = "Mac Studio"
	a.gw.ActiveGatewayRoute = "lan"
	a.gw.Nodes["self"] = &meshNodeState{
		Summary: kongrpc.MeshNodeSummary{
			ID:           "self",
			HostID:       "hostid:mac-studio",
			Label:        "Mac Studio",
			IsIngress:    true,
			Online:       true,
			Capabilities: &macCaps,
		},
	}
	a.gw.Nodes["host:linux-gpu"] = &meshNodeState{
		Summary: kongrpc.MeshNodeSummary{
			ID:           "host:linux-gpu",
			HostID:       "hostid:linux-gpu",
			Label:        "Linux GPU",
			Direct:       true,
			Online:       true,
			Capabilities: &linuxCaps,
		},
	}
	a.gw.Mu.Unlock()
	a.server.Connected = true
	a.server.Status = kongproto.ServerStatus{
		Running:      true,
		HostID:       "hostid:mac-studio",
		HostLabel:    "Mac Studio",
		Capabilities: &macCaps,
	}
	a.chatCtrl().State.KongCLILoaded = true
	a.chatCtrl().State.KongCLI = agentproto.KongCLICommandState{Supported: true, InstalledPath: "/usr/local/bin/kong", OnPath: true}

	tx := a.msg()
	prefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(a.settingsView, 1024, 1400, ui.TesterOptions{Preferences: prefs, Dark: true})

	// 1. General: Shortcuts row is exposed on mobile/iPad identically to desktop.
	a.settings.Navigate(settingsui.CategoryIndex("general"))
	tt.Frame()
	if !tt.HasText(tx.GeneralShortcutsRowTitle()) {
		t.Fatalf("expected Shortcuts row (%q) visible on mobile MeshProfile General settings; got %v", tx.GeneralShortcutsRowTitle(), tt.Texts())
	}

	// 2. Appearance (Advanced subpage): Density and Max Content Width controls are exposed on mobile identically to desktop.
	a.settings.Navigate(settingsui.CategoryIndex("appearance"))
	a.settings.NavigateSubpage("appearance_advanced")
	tt.Frame()
	if !tt.HasText(tx.AppearanceDensityLabel()) {
		t.Fatalf("expected Appearance Density (%q) visible on mobile", tx.AppearanceDensityLabel())
	}
	if !tt.HasText(tx.InterfaceContentWidth()) {
		t.Fatalf("expected Max Content Width (%q) visible on mobile", tx.InterfaceContentWidth())
	}

	// 3. Sessions: Built-in Mic preference AND Resource Protection (from macOS NodeCapabilities) are visible!
	a.settings.Navigate(settingsui.CategoryIndex("sessions"))
	tt.Frame()
	if !tt.HasText(tx.InterfaceVoicePreferBuiltInMic()) {
		t.Fatalf("expected VoicePreferBuiltInMic visible in Sessions settings")
	}
	if !tt.HasText(tx.ResourceProtectionSettingsTitle()) {
		t.Fatalf("expected Resource Protection visible on mobile when target node SupportsResourceProtection=true")
	}

	// 4. Tools: Kong CLI section is visible when target node SupportsKongCLI=true!
	a.settings.Navigate(settingsui.CategoryIndex("tools"))
	tt.Frame()
	if !tt.HasText(tx.KongCliTitle()) {
		t.Fatalf("expected Kong CLI section visible on mobile when target node SupportsKongCLI=true")
	}

	// 5. Advanced: Creation Mode is visible when target node SupportsCreationMode=true!
	a.settings.Navigate(settingsui.CategoryIndex("advanced"))
	tt.Frame()
	if !tt.HasText(tx.CreationDevCardTitle()) {
		t.Fatalf("expected Creation Mode (%q) visible on mobile when target node SupportsCreationMode=true", tx.CreationDevCardTitle())
	}

	// 6. Unified Devices & Network page on mobile connected to Mac Studio:
	//    shows Current Ingress Host switcher, SSH config import, Shared Desktop, and hides Stop Server!
	a.settings.Navigate(settingsui.CategoryIndex("devices"))
	tt.Frame()
	saveDevicesTestPNG(t, tt.Image(), "unified_devices_mobile_mac_target.png")
	if !tt.HasText(tx.GatewayIngressTitle()) {
		t.Fatalf("expected mobile Current Ingress Host switcher (%q) at top of unified Devices page", tx.GatewayIngressTitle())
	}
	if !tt.HasText(tx.RemoteImportConfig()) {
		t.Fatalf("expected SSH Import Config button (%q) visible on mobile when target node SupportsSSHOutbound=true", tx.RemoteImportConfig())
	}
	if !tt.HasText(tx.RemoteDesktopTitle()) {
		t.Fatalf("expected Shared Desktop row (%q) visible on mobile when target node SupportsRemoteDesktop=true", tx.RemoteDesktopTitle())
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "Stop"); ok {
		t.Fatalf("Stop Server button must NOT be shown over external non-unix connection")
	}

	// 7. Switch target node to Linux GPU (SupportsRemoteDesktop=false, SupportsCreationMode=false):
	//    Shared Desktop and Creation Mode hide automatically!
	a.gw.Mu.Lock()
	a.gw.Hosts = []kongproto.HostRecord{{ID: "host:linux-gpu", HostID: "hostid:linux-gpu", Label: "Linux GPU", Endpoints: []string{"ssh://dev@10.0.0.9"}}}
	a.gw.Nodes["host:linux-gpu"] = &meshNodeState{ServerConnState: serverConnState{Connected: true, Status: kongproto.ServerStatus{Capabilities: &linuxCaps}}}
	a.gw.Mu.Unlock()
	a.settings.Scope.TargetServerID = "host:linux-gpu"
	a.settings.Nav.Subpage = ""
	tt.Frame()
	if tt.HasText(tx.RemoteDesktopTitle()) {
		t.Fatalf("expected Shared Desktop hidden when viewing Linux target node (SupportsRemoteDesktop=false)")
	}
	a.settings.Navigate(settingsui.CategoryIndex("advanced"))
	tt.Frame()
	if tt.HasText(tx.CreationDevCardTitle()) {
		t.Fatalf("expected Creation Mode hidden when viewing Linux target node (SupportsCreationMode=false)")
	}
}

func TestUnifiedDevicesChannelHealthAndTailscaleGating(t *testing.T) {
	a := newApp()
	desktop := true
	a.wsCtrl().NavB.PlatformDesktopOverride = &desktop
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Motion = int(kit.MotionOff)
	a.motion = int(kit.MotionOff)

	noTSCaps := kongproto.NodeCapabilities{
		OS:                  "linux",
		Arch:                "amd64",
		SupportsSSHOutbound: true,
		SupportsTailscale:   false,
	}
	withTSCaps := kongproto.NodeCapabilities{
		OS:                  "darwin",
		Arch:                "arm64",
		SupportsSSHOutbound: true,
		SupportsTailscale:   true,
	}

	fg := newFakeGateway("host:mac-ingress")
	fg.SetBootstrap(kongrpc.BootstrapOutput{
		ServerStatus: kongproto.ServerStatus{
			Running:      true,
			HostID:       "host:mac-ingress",
			HostLabel:    "Mac Ingress",
			Version:      kongproto.Version,
			Capabilities: &withTSCaps,
		},
		MeshNodes: []kongrpc.MeshNodeSummary{
			{
				ID:             "host:mac-ingress",
				HostID:         "host:mac-ingress",
				Label:          "Mac Ingress",
				IsIngress:      true,
				IsLocalMachine: true,
				Online:         true,
				Capabilities:   &withTSCaps,
			},
			{
				ID:           "peer:office-mac",
				HostID:       "host:office-mac",
				Label:        "Office Mac",
				Online:       true,
				ActiveRoute:  "p2p",
				RTTMs:        24,
				Endpoints:    []string{"https://192.168.1.99:8421", "p2p://office-node"},
				Capabilities: &withTSCaps,
				ChannelStatuses: []meshconn.ChannelStatus{
					{Channel: meshconn.ChannelLAN, Enabled: true, Eligible: false, SkippedReason: meshconn.SkipLANPathCooldown},
					{Channel: meshconn.ChannelP2P, Enabled: true, Eligible: true, Active: true, RTTMs: 24},
					{Channel: meshconn.ChannelTailscale, Enabled: false, Eligible: false, SkippedReason: meshconn.SkipDisabledOnPeer},
				},
			},
			{
				ID:           "peer:linux-no-ts",
				HostID:       "host:linux-no-ts",
				Label:        "Linux Box",
				Online:       false,
				AuthFailed:   true,
				Endpoints:    []string{"https://10.0.0.5:8421"},
				Capabilities: &noTSCaps,
			},
		},
	})
	a.setTestGateway(fg)
	a.gwMgr().ApplyHostsListOutput(kongproto.HostsListOutput{
		Hosts: []kongproto.HostRecord{
			{ID: "peer:office-mac", HostID: "host:office-mac", Label: "Office Mac", Endpoints: []string{"https://192.168.1.99:8421", "p2p://office-node"}},
			{ID: "peer:linux-no-ts", HostID: "host:linux-no-ts", Label: "Linux Box", Endpoints: []string{"https://10.0.0.5:8421"}},
		},
	})

	tx := a.msg()
	a.subsystems.devices.RemoteHosts.Disc.RoutesExpanded = map[string]bool{"peer:office-mac": true}
	a.settings.Navigate(settingsui.CategoryIndex("devices"))
	tt := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(false)
		ui.Column(c).Fill().Background(p.Canvas).Padding(16).Children(func() {
			a.subsystems.devices.RenderDevicesSettings(c, p, ui.Hex("#ffffff"))
		})
	}, 760, 1200)
	tt.Frame()

	// 1. Peer route panel renders HostConnector ChannelStatuses (cooldown + disabled on peer) and AuthFailed.
	if !tt.HasText(tx.RemoteChannelSkipLANPathCooldown()) {
		t.Fatalf("expected LAN cooldown skip reason %q in routes panel, got %v", tx.RemoteChannelSkipLANPathCooldown(), tt.Texts())
	}
	if !tt.HasText(tx.RemoteChannelSkipDisabledOnPeer()) {
		t.Fatalf("expected disabled-on-peer skip reason %q in routes panel, got %v", tx.RemoteChannelSkipDisabledOnPeer(), tt.Texts())
	}
	if !tt.HasText(tx.RemoteStatusAuthFailed()) {
		t.Fatalf("expected auth failed status %q on peer:linux-no-ts, got %v", tx.RemoteStatusAuthFailed(), tt.Texts())
	}

	// 2. Remote node with SupportsTailscale=true uses unified 2-option Auto/Off (no legacy Built-in segment).
	a.settings.Scope.TargetServerID = "peer:office-mac"
	a.settings.Nav.Subpage = ""
	tt.Frame()
	if !tt.HasText("Tailscale") {
		t.Fatalf("expected Tailscale section for remote node with SupportsTailscale=true, got %v", tt.Texts())
	}
	if tt.HasText(tx.ServerTailscaleModeBuiltIn()) {
		t.Fatalf("expected unified 2-option Tailscale mode without legacy Built-in segment, got %v", tt.Texts())
	}

	// 3. Remote node with SupportsTailscale=false hides Tailscale on both main and network_advanced views.
	a.settings.Scope.TargetServerID = "peer:linux-no-ts"
	a.settings.Nav.Subpage = ""
	tt.Frame()
	if tt.HasText("Tailscale") {
		t.Fatalf("expected Tailscale hidden when target node SupportsTailscale=false, got %v", tt.Texts())
	}
	a.settings.NavigateSubpage("network_advanced")
	tt.Frame()
	if tt.HasText(tx.DevicesTailscaleAdvancedHeading()) {
		t.Fatalf("expected Tailscale Advanced hidden when target node SupportsTailscale=false, got %v", tt.Texts())
	}
}
