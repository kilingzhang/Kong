package devices

import (
	"context"
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/skip2/go-qrcode"

	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/transport/p2p"
	"kong/internal/ui/kit"
)

type stubRemoteHostStore struct {
	discoverFn func(context.Context) (kongproto.HostsDiscoverOutput, error)
	hosts      []kongproto.HostRecord
}

func (s *stubRemoteHostStore) ListHosts(context.Context) (kongproto.HostsListOutput, error) {
	return kongproto.HostsListOutput{Hosts: slices.Clone(s.hosts), Hash: "h1"}, nil
}

func (s *stubRemoteHostStore) PutHost(_ context.Context, host kongproto.HostRecord) (kongproto.HostsPutOutput, error) {
	s.hosts = append(s.hosts, host)
	return kongproto.HostsPutOutput{Host: host, Hosts: slices.Clone(s.hosts), Hash: "h2", Changed: true}, nil
}

func (s *stubRemoteHostStore) RemoveHost(context.Context, string, string) (kongproto.HostsRemoveOutput, error) {
	return kongproto.HostsRemoveOutput{}, nil
}

func (s *stubRemoteHostStore) DiscoverHosts(ctx context.Context) (kongproto.HostsDiscoverOutput, error) {
	if s.discoverFn != nil {
		return s.discoverFn(ctx)
	}
	return kongproto.HostsDiscoverOutput{}, nil
}

func TestDiscoverRemoteHostsSlowCloudKitDoesNotSurfaceDeadlineExceeded(t *testing.T) {
	prevGrace := discoverCloudGraceTimeout
	discoverCloudGraceTimeout = 40 * time.Millisecond
	t.Cleanup(func() { discoverCloudGraceTimeout = prevGrace })

	gate := make(chan struct{})
	h := newFakeHost()
	h.fetchICloudFn = func(ctx context.Context) {
		select {
		case <-gate:
			h.mu.Lock()
			h.cloudDiscovered = []kongproto.DiscoveredHost{{
				HostID:    "hostid:cloud-peer",
				Label:     "Cloud Mac",
				Endpoints: []string{"p2p://" + strings.Repeat("55", 32)},
				Source:    "icloud",
			}}
			h.mu.Unlock()
		case <-ctx.Done():
		}
	}
	d := New(h)
	store := &stubRemoteHostStore{
		discoverFn: func(context.Context) (kongproto.HostsDiscoverOutput, error) {
			return kongproto.HostsDiscoverOutput{Hosts: []kongproto.DiscoveredHost{}}, nil
		},
	}

	d.DiscoverRemoteHostsWithStore(store)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !d.RemoteHosts.Disc.DiscoverLoading && d.RemoteHosts.Disc.DiscoverDone {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if d.RemoteHosts.Disc.DiscoverLoading || !d.RemoteHosts.Disc.DiscoverDone {
		t.Fatalf("expected scan spinner to settle after grace window; loading=%v done=%v",
			d.RemoteHosts.Disc.DiscoverLoading, d.RemoteHosts.Disc.DiscoverDone)
	}
	if d.RemoteHosts.Disc.DiscoverErr != "" || d.RemoteHosts.Disc.DiscoverTimedOut {
		t.Fatalf("slow CloudKit polluted local discovery error: err=%q timedOut=%v",
			d.RemoteHosts.Disc.DiscoverErr, d.RemoteHosts.Disc.DiscoverTimedOut)
	}

	close(gate)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(d.RemoteHosts.Disc.Discovered) == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(d.RemoteHosts.Disc.Discovered) != 1 || d.RemoteHosts.Disc.Discovered[0].HostID != "hostid:cloud-peer" {
		t.Fatalf("expected background CloudKit peer to merge after grace window, got %+v", d.RemoteHosts.Disc.Discovered)
	}
}

func TestDiscoverRemoteHostsLocalTimeoutRendersLocalizedMessage(t *testing.T) {
	prevLocal := localDiscoveryTimeout
	prevGrace := discoverCloudGraceTimeout
	localDiscoveryTimeout = 30 * time.Millisecond
	discoverCloudGraceTimeout = 30 * time.Millisecond
	t.Cleanup(func() {
		localDiscoveryTimeout = prevLocal
		discoverCloudGraceTimeout = prevGrace
	})

	h := newFakeHost()
	d := New(h)
	store := &stubRemoteHostStore{
		discoverFn: func(ctx context.Context) (kongproto.HostsDiscoverOutput, error) {
			<-ctx.Done()
			return kongproto.HostsDiscoverOutput{}, ctx.Err()
		},
	}

	d.DiscoverRemoteHostsWithStore(store)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !d.RemoteHosts.Disc.DiscoverLoading && d.RemoteHosts.Disc.DiscoverDone {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !d.RemoteHosts.Disc.DiscoverTimedOut || d.RemoteHosts.Disc.DiscoverErr != "" {
		t.Fatalf("expected DiscoverTimedOut=true with empty raw DiscoverErr, got timedOut=%v err=%q",
			d.RemoteHosts.Disc.DiscoverTimedOut, d.RemoteHosts.Disc.DiscoverErr)
	}

	tt := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(false)
		ui.Column(c).Fill().Children(func() {
			d.RenderDevicesSettings(c, p, ui.Hex("#ffffff"))
		})
	}, 893, 900)
	tt.Frame()
	if tt.HasText("context deadline exceeded") {
		t.Fatalf("raw context deadline exceeded leaked to UI: %v", tt.Texts())
	}
	if !tt.HasText("Device scan timed out. Try scanning again.") {
		t.Fatalf("missing localized discovery timeout text in %v", tt.Texts())
	}
}

func TestControllerConfirmationAndAddDeviceSheet(t *testing.T) {
	h := newFakeHost()
	d := New(h)

	called := false
	d.ConfirmServerAction("Stop Kong Server?", "All clients disconnect.", "Stop Server", func() {
		called = true
	})
	tt := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(false)
		ui.Column(c).Fill()
		d.RenderConfirmation(c, p)
	}, 640, 480)
	if !tt.HasText("Stop Kong Server?") {
		t.Fatalf("expected confirmation modal title, got %v", tt.Texts())
	}
	if err := tt.Click("Stop Server"); err != nil {
		t.Fatal(err)
	}
	if !called || d.ConfirmModal.ConfirmOpen {
		t.Fatalf("expected confirmation action to run and modal close: called=%v open=%v", called, d.ConfirmModal.ConfirmOpen)
	}

	code, err := qrcode.New("kong://join?b=unit", qrcode.Medium)
	if err != nil {
		t.Fatal(err)
	}
	h.devices = kongproto.DevicesListOutput{Self: "self", Devices: []kongproto.DeviceEntry{
		{Key: "self", Name: "This Mac", StateAtMs: 1}, {Key: "other", Name: "game", StateAtMs: 1},
	}}
	d.AddDevice = AddDeviceState{
		Open:   true,
		Link:   kongproto.DevicesLink{Link: "kong://join?b=unit", ExpiresAt: time.Now().Add(3 * time.Minute)},
		QR:     ui.NewBitmap(code.Image(256)),
		ShowQR: true,
	}
	ttAdd := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(false)
		ui.Column(c).Fill()
		d.RenderAddDeviceSheet(c, p)
	}, 640, 720)
	tx := h.Msg()
	for _, want := range []string{tx.DevicesAddDeviceTitle(), accountLine(tx), tx.DevicesOnThisNetwork(), tx.DevicesNearbyHint(),
		tx.DevicesSomewhereElse(), tx.DevicesAddDeviceCopyLink(), tx.DevicesHideQRCode(), tx.DevicesAddDeviceQRHint()} {
		if !ttAdd.HasText(want) {
			t.Fatalf("the Add Device sheet lacks %q: %v", want, ttAdd.Texts())
		}
	}
	d.NoteDeviceJoined(localServerID, kongproto.DeviceEntry{Name: "iPad Pro", AddedVia: kongproto.DeviceAddedLink})
	ttAdd.Frame()
	if d.AddDevice.Link.Link != "" || ttAdd.HasText(tx.DevicesHideQRCode()) {
		t.Fatalf("a used link still shows: %+v %v", d.AddDevice.Link, ttAdd.Texts())
	}
	if err := ttAdd.Click(tx.DevicesDone()); err != nil {
		t.Fatal(err)
	}
	if d.AddDevice.Open {
		t.Fatal("expected Done to close the Add device sheet")
	}
}

// A phone that opens a join link before it has a gateway store keeps the
// link and joins once the store is ready.
func TestPhoneJoinLinkWaitsForGatewayStore(t *testing.T) {
	h := newFakeHost()
	h.desktop = false
	h.bootstrapStore = nil
	d := New(h)
	link, err := kongproto.EncodeJoinLink(kongproto.JoinLink{
		Card: &kongproto.NodeCard{Label: "Mac Studio", Channels: kongproto.NodeChannelManifest{
			P2P: kongproto.P2PChannelInfo{EndpointID: strings.Repeat("5a", 32)},
		}},
		Secret: strings.Repeat("ab", 32),
	})
	if err != nil {
		t.Fatal(err)
	}
	d.JoinWithLink(link)
	if !d.Ask.Link.Open || d.Ask.Link.Name != "Mac Studio" {
		t.Fatalf("a link opened without asking to join: %+v", d.Ask.Link)
	}
	d.confirmLinkJoin()
	if h.pendingOpenURL != link {
		t.Fatalf("pendingOpenURL = %q, want the join link", h.pendingOpenURL)
	}

	d.JoinWithLink("not a link")
	if h.lastToastBody != h.Msg().DevicesJoinNoLink() {
		t.Fatalf("expected the no-link message for text that is not a link, got %q", h.lastToastBody)
	}
}

// A computer that refuses this device says so in its row, with Add device.
func TestRefusingComputerRowSaysItIsNotYoursYet(t *testing.T) {
	h := newFakeHost()
	h.remoteHosts = []kongproto.HostRecord{{ID: "game", HostID: "host:game", Label: "game"}}
	h.remoteConns["game"] = RemoteConnInfo{Refused: true}
	d := New(h)
	tt := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(false)
		ui.Column(c).Fill().Children(func() {
			d.RenderRemoteHostsSettings(c, p, ui.Hex("#ffffff"))
		})
	}, 820, 480)
	tx := h.Msg()
	if !tt.HasText(tx.DevicesStatusNotYours()) {
		t.Fatalf("expected the not-yours status, got %v", tt.Texts())
	}
	if err := tt.Click(tx.DevicesAddDevice()); err != nil {
		t.Fatal(err)
	}
	if !d.AddDevice.Open {
		t.Fatalf("expected Add device to open, got %+v", d.AddDevice)
	}
}

func TestControllerTailscaleValidationAndP2PDiagnosticsReport(t *testing.T) {
	h := newFakeHost()
	d := New(h)

	d.OpenTailnetSignInSheet()
	d.Tailscale.SignInHostname = "-bad-host-"
	d.SubmitTailnetSignIn()
	if d.Tailscale.SignInErrKind != "hostname" {
		t.Fatalf("expected hostname error kind, got %q", d.Tailscale.SignInErrKind)
	}
	d.Tailscale.SignInOpen = false

	h.localSnap.Status = kongproto.ServerStatus{
		HostID:    "hostid:local",
		HostLabel: "Studio Mac",
		Network: kongproto.NetworkStatus{
			IrohEndpointID: strings.Repeat("ab", 32),
			IrohRelays:     []kongproto.IrohRelayStatus{{URL: "https://relay.example.com/", Connected: true}},
		},
	}
	d.P2PDiag.P2PProbe = p2p.ProbeResult{
		IrohEndpointID:    strings.Repeat("ab", 32),
		Relays:            []kongproto.IrohRelayStatus{{URL: "https://relay.example.com/", Connected: true}},
		FakeIPTUNDetected: true,
		RelayProbes: []p2p.RelayProbeResult{{
			URL:       "https://relay.example.com/",
			Reachable: true,
			RTTMs:     32,
			FakeIP:    true,
		}},
	}
	d.P2PDiag.P2PDiagOpen = true
	report := d.formatP2PDiagnosticsReport(d.effectiveP2PProbeSnapshot())
	if !strings.Contains(report, "[FAKE-IP]") {
		t.Fatalf("expected [FAKE-IP] in P2P diagnostics report, got:\n%s", report)
	}

	tt := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(false)
		ui.Column(c).Fill()
		d.RenderP2PDiagnosticsDialog(c, p)
	}, 720, 680)
	if !tt.HasText("Copy Report") {
		t.Fatalf("expected Copy Report button in P2P diagnostics dialog, got %v", tt.Texts())
	}
	if err := tt.Click("Copy Report"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(tt.Clipboard(), "[FAKE-IP]") {
		t.Fatalf("expected clipboard report to contain [FAKE-IP], got %q", tt.Clipboard())
	}
}

func TestP2PDiagnosticsTracksOpeningWindow(t *testing.T) {
	fh := newFakeHost()
	d := New(fh)

	d.OpenP2PDiagnostics()
	if !d.P2PDiag.P2PDiagOpen || d.P2PDiag.OpenedInSettings != 0 {
		t.Fatalf("expected main-window origin, open=%v origin=%d", d.P2PDiag.P2PDiagOpen, d.P2PDiag.OpenedInSettings)
	}

	d.P2PDiag.P2PDiagOpen = false
	d.OpenP2PDiagnosticsInSettings()
	if !d.P2PDiag.P2PDiagOpen || d.P2PDiag.OpenedInSettings != 1 {
		t.Fatalf("expected settings-window origin, open=%v origin=%d", d.P2PDiag.P2PDiagOpen, d.P2PDiag.OpenedInSettings)
	}
}

func TestControllerRemoteFolderPickerLoadsAndCreatesSubfolder(t *testing.T) {
	h := newFakeHost()
	var mu sync.Mutex
	var createdPath string
	h.callServerNodeFn = func(_ context.Context, _ string, method string, params, out any) error {
		switch method {
		case "fs.list":
			raw, _ := json.Marshal(map[string]any{
				"path":     "/srv/work",
				"parent":   "/srv",
				"home_dir": "/srv",
				"entries":  []map[string]any{{"name": "repo-a", "path": "/srv/work/repo-a", "is_dir": true}},
			})
			return json.Unmarshal(raw, out)
		case "fs.mkdir":
			if m, ok := params.(map[string]any); ok {
				if p, _ := m["path"].(string); p != "" {
					mu.Lock()
					createdPath = p
					mu.Unlock()
				}
			}
			raw, _ := json.Marshal(map[string]any{"path": "/srv/work/new-dir"})
			return json.Unmarshal(raw, out)
		}
		return nil
	}

	d := New(h)
	d.OpenRemoteFolderPicker("host:gpu", nil)
	d.LoadRemoteFolderPickerDir("/srv/work")

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !d.FolderPicker.Loading && d.FolderPicker.CurrentPath == "/srv/work" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(d.FolderPicker.Entries) != 1 || d.FolderPicker.Entries[0].Name != "repo-a" {
		t.Fatalf("expected repo-a entry, got %+v", d.FolderPicker.Entries)
	}

	d.FolderPicker.NewFolderOpen = true
	d.FolderPicker.NewFolderName = "new-dir"
	d.CreateRemotePickerSubfolder()
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		got := createdPath
		mu.Unlock()
		if !d.FolderPicker.CreatingDir && got != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	gotCreated := createdPath
	mu.Unlock()
	if !strings.HasSuffix(gotCreated, "new-dir") {
		t.Fatalf("expected mkdir for new-dir, got %q", gotCreated)
	}
}

type noopBootstrapSecrets struct{}

func (noopBootstrapSecrets) Get(string) ([]byte, error) { return nil, nil }
func (noopBootstrapSecrets) Set(string, []byte) error   { return nil }
func (noopBootstrapSecrets) Delete(string) error        { return nil }

func TestDisconnectedMobileDevicesSettingsUsesSelectedGatewayAndBootstrapList(t *testing.T) {
	store := gateway.NewBootstrapGatewayStore(filepath.Join(t.TempDir(), gateway.BootstrapGatewaysFileName), noopBootstrapSecrets{})
	if err := store.Put(gateway.BootstrapGateway{
		ID:        "icloud:studio",
		HostID:    "studio",
		Label:     "Mac Studio",
		Endpoints: []string{"https://192.168.1.50:8421"},
		Source:    "icloud",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.Put(gateway.BootstrapGateway{
		ID:        "code:mini",
		HostID:    "mini",
		Label:     "Mac Mini",
		Endpoints: []string{"https://192.168.1.51:8421"},
		Source:    "code",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetSelectedGatewayID("icloud:studio"); err != nil {
		t.Fatal(err)
	}

	h := newFakeHost()
	h.desktop = false
	h.hasControl = false
	h.hasIngress = true
	h.localSnap = LocalServerSnapshot{Ops: LocalServerOpsFlags{Connected: false, Connecting: false}, DraftReady: true}
	h.gatewayID = "icloud:studio"
	h.gatewayLabel = "Mac Studio"
	h.ingressPresence = PresenceView{State: kongproto.NodePresenceStopped}
	h.bootstrapStore = store
	d := New(h)

	tt := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(false)
		ui.Column(c).Fill().Children(func() {
			d.RenderDevicesSettings(c, p, ui.Hex("#ffffff"))
		})
	}, 420, 960)
	tt.Frame()

	tx := h.Msg()
	if tt.HasText("Local") {
		t.Fatalf("disconnected mobile devices settings unexpectedly displayed Local: %v", tt.Texts())
	}
	if !tt.HasText("Mac Studio") || !tt.HasText("Mac Mini") {
		t.Fatalf("expected saved bootstrap gateways in UI, got %v", tt.Texts())
	}
	if tt.HasText(tx.DevicesNearbyHint()) {
		t.Fatalf("expected saved bootstrap gateways instead of the Connect panel, got %v", tt.Texts())
	}
	if !tt.HasText(tx.RemoteRetry()) {
		t.Fatalf("expected Retry button when dormant/offline, got %v", tt.Texts())
	}

	// Verify Switch and Retry buttons inside the My Devices bootstrap list card trigger the expected actions.
	ttList := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(false)
		ui.Column(c).Fill().Children(func() {
			d.RenderRemoteHostsSettings(c, p, ui.Hex("#ffffff"))
		})
	}, 420, 640)
	ttList.Frame()
	if err := ttList.Click(tx.GatewayIngressSwitch()); err != nil {
		t.Fatalf("click Switch on Mac Mini row: %v", err)
	}
	if len(h.switchGatewayIDs) != 1 || h.switchGatewayIDs[0] != "code:mini" {
		t.Fatalf("switchGatewayIDs = %v, want [code:mini]", h.switchGatewayIDs)
	}
	if err := ttList.Click(tx.RemoteRetry()); err != nil {
		t.Fatalf("click Retry on Mac Studio row: %v", err)
	}
	if h.mobileRetryCount != 1 {
		t.Fatalf("mobileRetryCount = %d, want 1", h.mobileRetryCount)
	}

	// Empty BootstrapStore falls back to the empty-state prompt and does not display Local.
	emptyStore := gateway.NewBootstrapGatewayStore(filepath.Join(t.TempDir(), gateway.BootstrapGatewaysFileName), noopBootstrapSecrets{})
	hEmpty := newFakeHost()
	hEmpty.desktop = false
	hEmpty.hasControl = false
	hEmpty.hasIngress = false
	hEmpty.localSnap = LocalServerSnapshot{Ops: LocalServerOpsFlags{Connected: false, Connecting: false}, DraftReady: true}
	hEmpty.bootstrapStore = emptyStore
	dEmpty := New(hEmpty)
	ttEmpty := ui.NewTester(func(c *ui.Context) {
		p := kit.Colors(false)
		ui.Column(c).Fill().Children(func() {
			dEmpty.RenderDevicesSettings(c, p, ui.Hex("#ffffff"))
		})
	}, 420, 960)
	ttEmpty.Frame()
	if ttEmpty.HasText("Local") {
		t.Fatalf("empty mobile devices settings unexpectedly displayed Local: %v", ttEmpty.Texts())
	}
	if !ttEmpty.HasText(tx.DevicesNearbyHint()) || !ttEmpty.HasText(tx.RemoteScanQR()) {
		t.Fatalf("expected the Connect panel when BootstrapStore is empty, got %v", ttEmpty.Texts())
	}
}

func TestMobileDevicesSettingsCompactLayoutAndActionSheets(t *testing.T) {
	h := newFakeHost()
	h.desktop = false
	h.locale = "zh-Hans"
	h.hasControl = true
	h.hasIngress = true
	h.gatewayID = "host:dev"
	h.gatewayLabel = "dev"
	h.gatewayRoute = "relay"
	h.localSnap = LocalServerSnapshot{
		Ops:        LocalServerOpsFlags{Connected: true},
		DraftReady: true,
		Status: kongproto.ServerStatus{
			Running:   true,
			StartedAt: time.Now().Add(-113 * time.Minute),
			Version:   "0.2.62",
			Network: kongproto.NetworkStatus{
				SignedIn:  true,
				LoginName: "kong-dev.ts.example.net",
			},
			Proxy: &kongproto.ProxyStatus{
				Mode:     kongproto.ProxyModeSystem,
				Active:   true,
				Source:   "system",
				ProxyURL: "http://127.0.0.1:7890",
			},
			NodeCard: &kongproto.NodeCard{
				HostID:   "host:dev",
				Platform: "darwin",
				Capabilities: kongproto.NodeCapabilities{
					OS:   "darwin",
					Arch: "arm64",
				},
				Hardware: &kongproto.DeviceHardware{
					Chip:        "Apple M4",
					MemoryBytes: 16 << 30,
				},
			},
		},
		Draft: kongproto.ServerSettings{
			TailscaleEnabled: true,
			TailscaleMode:    "auto",
		},
	}
	h.remoteHosts = []kongproto.HostRecord{
		{ID: "dev-remote", HostID: "host:dev-remote", Label: "dev-remote", Source: "icloud", RegistryManaged: true, Endpoints: []string{"https://dev-remote.local:8421"}},
		{ID: "build-pc", HostID: "host:build-pc", Label: "build-pc", Endpoints: []string{"https://build-pc.local:8421"}},
		{ID: "game", HostID: "host:game", Label: "game", Source: "icloud", RegistryManaged: true, Endpoints: []string{"https://game.local:8421"}},
	}
	h.remoteConns["dev-remote"] = RemoteConnInfo{Connected: true, LinkPath: "direct", RTTMs: 85}
	h.remoteConns["build-pc"] = RemoteConnInfo{Connected: true, LinkPath: "lan", RTTMs: 8}
	h.remoteConns["game"] = RemoteConnInfo{Connected: true, LinkPath: "direct", RTTMs: 66}

	d := New(h)
	tx := h.Msg()
	renderTheme := ui.LightTheme()
	tt := ui.NewTester(func(c *ui.Context) {
		*c.Theme() = *renderTheme
		p := kit.Colors(c.Theme().Dark)
		bg, card, _, _, _, _, _, _ := kit.SettingsSurfacesFor(c.Theme())
		ui.Scroll(c.Key("mobile-devices-settings-scroll")).Fill().Background(bg).Children(func() {
			ui.Column(c).FillWidth().Padding(14, 16, 20, 16).Children(func() {
				d.RenderDevicesSettings(c, p, card)
			})
		})
	}, 390, 1140)
	tt.Frame()

	for _, want := range []string{"dev", "dev-remote", "build-pc", "game", tx.DevicesListFootnote()} {
		if !tt.HasText(want) {
			t.Fatalf("missing mobile devices text %q; texts=%v", want, tt.Texts())
		}
	}
	// A row is the device and its status; everything else is on its page.
	for _, gone := range []string{tx.RemoteRemove(), tx.DevicesRemove(), "Edit", "编辑", "Apple M4 · 16 GiB · macOS"} {
		if slices.Contains(tt.Texts(), gone) {
			t.Fatalf("the Devices page shows %q on a row; texts=%v", gone, tt.Texts())
		}
	}

	saveSnapshot := func(name string) {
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
	saveSnapshot("mobile-devices-settings-light")

	// Tapping a device opens its page: what it is, what to do with it, its
	// settings, and Remove.
	if err := tt.Click("build-pc"); err != nil {
		t.Fatalf("click build-pc row: %v", err)
	}
	if h.subpage != DevicePageSubpage("build-pc") {
		t.Fatalf("subpage = %q, want build-pc's page", h.subpage)
	}
	tt.Frame()
	for _, want := range []string{tx.DevicesNewChatHere(), tx.DevicesBrowseFiles(), tx.DevicesSettingsOf("build-pc"), tx.DevicesConnectionDetails(), tx.DevicesRemoveNamed("build-pc")} {
		if !tt.HasText(want) {
			t.Fatalf("build-pc's page misses %q; texts=%v", want, tt.Texts())
		}
	}
	saveSnapshot("mobile-device-page-light")
	if err := tt.Click(tx.CatAgents()); err != nil {
		t.Fatalf("click Agents on build-pc's page: %v", err)
	}
	if len(h.openedSettingsHosts) != 1 || h.openedSettingsHosts[0] != "build-pc" {
		t.Fatalf("Agents opened the settings of %v, want build-pc", h.openedSettingsHosts)
	}

	// The computer the phone goes through shows its hardware, and is not
	// removed from the phone.
	h.subpage = DevicePageSubpage(localServerID)
	tt.Frame()
	if !tt.HasText("Apple M4 · 16 GiB · macOS") || tt.HasText(tx.DevicesRemoveNamed("dev")) {
		t.Fatalf("the phone's computer page is wrong; texts=%v", tt.Texts())
	}
	renderTheme = ui.DarkTheme()
	tt.Frame()
	saveSnapshot("mobile-device-page-dark")

	// The proxy is under Network.
	h.subpage = "network_advanced"
	tt.Frame()
	if !tt.HasText(tx.ProxyStatusUsingFmt("http://127.0.0.1:7890")) {
		t.Fatalf("missing proxy status under Network; texts=%v", tt.Texts())
	}
}

// A device that was removed has no devices until it is added again: the
// devices in its list show under Nearby so it can ask one of them.
func TestRemovedDeviceSeesItsOldDevicesNearby(t *testing.T) {
	h := newFakeHost()
	d := New(h)
	self, other := strings.Repeat("1a", 32), strings.Repeat("2b", 32)
	d.RemoteHosts.Disc.Discovered = []kongproto.DiscoveredHost{{Label: "Mac mini", IrohEndpointID: other}}
	h.devices = kongproto.DevicesListOutput{Self: self, Devices: []kongproto.DeviceEntry{
		{Key: self, Name: "This Mac", StateAtMs: 2}, {Key: other, Name: "Mac mini", StateAtMs: 1},
	}}
	if got := d.nearbyDevices(); len(got) != 0 {
		t.Fatalf("one of the user's devices shows as nearby: %+v", got)
	}
	h.devices.Devices[0].Removed = true
	if got := d.nearbyDevices(); len(got) != 1 || got[0].Label != "Mac mini" {
		t.Fatalf("a removed device sees nearby %+v, want Mac mini", got)
	}
	if d.connected() {
		t.Fatal("a removed device counts as connected")
	}
}
