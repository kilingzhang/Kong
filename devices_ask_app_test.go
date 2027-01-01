package main

import (
	"context"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
)

// A nearby device asks to join: the question reaches the app from this
// device's server, shows over the main window with the number the asking
// device shows, and the person's click adds the devices to each other. Two
// real servers and the app, end to end (docs/specs/devices.md 2.3).
func TestAskQuestionShowsInTheAppAndJoinAddsTheDevices(t *testing.T) {
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	events := make(chan kongrpc.SequencedEvent, 256)
	_, cliA, bootA, _ := startIsolatedTestKongdWithShell(t, func(ev kongrpc.SequencedEvent) {
		select {
		case events <- ev:
		default:
		}
	})
	_, cliB, _, _ := startIsolatedTestKongdWithShell(t, nil)
	a.server.Client, a.server.Connected, a.server.Status = cliA, true, bootA.ServerStatus
	a.gwMgr().SetActiveGateway(gateway.WrapKongdClient(cliA), localServerID, "Local", "local", 0)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	stA, stB := linkedTestStatus(t, ctx, cliA), linkedTestStatus(t, ctx, cliB)
	cardA, keyB := *stA.NodeCard, stB.NodeCard.DeviceKey()

	type started struct {
		ask kongproto.DevicesAskOutgoing
		err error
	}
	asked := make(chan started, 1)
	go func() {
		ask, err := cliB.DevicesAskStart(ctx, cardA)
		asked <- started{ask, err}
	}()

	tt := testpreview.NewTester(t, a.inWindow(), 1280, 800)
	tx := a.tx()
	dev := a.subsystems.devices
	pump := func() {
		for {
			select {
			case ev := <-events:
				a.gwMgr().HandleGatewayClientEvent(cliA, ev)
			default:
				tt.Frame()
				return
			}
		}
	}
	waitUntil(t, 30*time.Second, func() bool {
		pump()
		return len(dev.Ask.Asks.Questions) == 1
	})
	var ask kongproto.DevicesAskOutgoing
	select {
	case s := <-asked:
		if s.err != nil {
			t.Fatalf("B asks A: %v", s.err)
		}
		ask = s.ask
	case <-ctx.Done():
		t.Fatal("B's ask never got its number")
	}
	q := dev.Ask.Asks.Questions[0]
	if q.Device != keyB || !q.Joining || q.Number != ask.Number || !ask.Joining {
		t.Fatalf("question %+v, ask %+v", q, ask)
	}
	tt.Advance(400 * time.Millisecond)
	pump()
	number := kongproto.FormatAskNumber(q.Number)
	title := tx.DevicesQuestionJoinTitle(q.Name)
	if !tt.HasText(title) || !tt.HasText(number) {
		t.Fatalf("the main window does not show the question %q with %s: %v", title, number, tt.Texts())
	}
	click(t, tt, tx.DevicesQuestionJoin())

	for !ask.Done() {
		next, err := cliB.DevicesAskWait(ctx, ask.ID)
		if err != nil {
			t.Fatal(err)
		}
		ask = next
	}
	if ask.State != kongproto.AskAdded {
		t.Fatalf("B's ask ended %+v", ask)
	}
	var list kongproto.DevicesListOutput
	if err := cliA.Call(ctx, kongproto.DevicesListMethod, struct{}{}, &list); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range list.Devices {
		if e.Key == keyB && !e.Removed && e.AddedVia == kongproto.DeviceAddedNearby {
			found = true
		}
	}
	if !found {
		t.Fatalf("A's list after Join: %+v", list.Devices)
	}
	waitUntil(t, 10*time.Second, func() bool {
		pump()
		return len(dev.Ask.Asks.Questions) == 0 && !tt.HasText(number)
	})
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.DevicesQuestionJoin()); ok {
		t.Fatal("the question stays open after Join")
	}
	// Both test servers run on this Mac and carry its name; give B its own
	// name from A, which every device and the saved computer pick up.
	if _, err := cliA.DevicesRename(ctx, keyB, "studio-mac"); err != nil {
		t.Fatal(err)
	}
	continueToDevicesPage(t, a, tt, pump, "studio-mac")
}

// After the join, Settings › Devices lists the other device with its
// status, and its page shows what to do with it; Remove takes it out of
// the list and goes back to Your devices (docs/specs/devices.md 3.2, 3.3).
func continueToDevicesPage(t *testing.T, a *app, tt *testpreview.Tester, pump func(), name string) {
	// name is the other device's.
	t.Helper()
	tx := a.tx()
	a.settings.Window.InWindowOpen = true
	a.showDevicesSettings()
	online := func() int {
		n := 0
		for _, text := range tt.Texts() {
			if text == tx.DevicesStatusOnline() {
				n++
			}
		}
		return n
	}
	// This Mac and the other device, both online.
	waitUntil(t, 30*time.Second, func() bool {
		pump()
		return tt.HasText(name) && tt.HasText(tx.DevicesListFootnote()) && online() >= 2
	})
	saveAppRender(t, tt, "app-devices-page")
	click(t, tt, name)
	waitUntil(t, 10*time.Second, func() bool {
		pump()
		return tt.HasText(tx.DevicesNewChatHere()) && tt.HasText(tx.DevicesChatsOn(name))
	})
	if a.settings.Nav.Subpage == "" || !tt.HasText(tx.DevicesRemoveNamed(name)) {
		t.Fatalf("%s's page: subpage %q, texts %v", name, a.settings.Nav.Subpage, tt.Texts())
	}
	saveAppRender(t, tt, "app-device-page")

	// The device's own settings open under the path Devices › {device} ›
	// {category}; Settings opened again are this device's, back on the
	// device's page (docs/specs/devices.md 3.9).
	devicePage := a.settings.Nav.Subpage
	link, ok := tt.AccessByRole(ui.RoleButton, tx.CatAgents())
	if !ok || link.Bounds.W == 0 {
		t.Fatalf("%s's page has no Agents link: %+v", name, link)
	}
	tt.ClickAt(ui.Point{X: link.Bounds.X + link.Bounds.W/2, Y: link.Bounds.Y + link.Bounds.H/2})
	waitUntil(t, 10*time.Second, func() bool {
		pump()
		return a.settings.Nav.Selected == settingsui.CategoryIndex("agents") && tt.HasText(name)
	})
	if target := a.settingsCtrl().EffectiveSettingsTarget(); "device:"+target != devicePage {
		t.Fatalf("Agents opened the settings of %q from %q", target, devicePage)
	}
	if !slices.Contains(tt.Texts(), tx.CatDevices()) {
		t.Fatalf("the header lacks the path: %v", tt.Texts())
	}
	waitUntil(t, 10*time.Second, func() bool {
		pump()
		return tt.HasText(tx.AgentRowInstall())
	})
	saveAppRender(t, tt, "app-device-agents")
	a.settings.Window.InWindowOpen = false
	a.settingsCtrl().OpenInWindow()
	if a.settings.Nav.Subpage != devicePage || a.settings.Scope.TargetServerID != "" {
		t.Fatalf("reopened Settings on %q for %q", a.settings.Nav.Subpage, a.settings.Scope.TargetServerID)
	}

	// Network says how they connect.
	a.showDevicesSettings()
	waitUntil(t, 10*time.Second, func() bool {
		pump()
		return tt.HasText(tx.DevicesNetworkTitle())
	})
	click(t, tt, tx.DevicesNetworkTitle())
	waitUntil(t, 10*time.Second, func() bool {
		pump()
		return tt.HasText(tx.DevicesCheckNetwork()) && tt.HasText(tx.NetworkRelays())
	})
	if !slices.ContainsFunc(tt.Texts(), func(s string) bool { return strings.HasPrefix(s, tx.NetworkStatusAll()) }) {
		t.Fatalf("the Network page does not say both devices are connected: %v", tt.Texts())
	}
	saveAppRender(t, tt, "app-network-page")
}

func saveAppRender(t *testing.T, tt *testpreview.Tester, name string) {
	t.Helper()
	dir := os.Getenv("KONG_RENDER_DIR")
	if dir == "" {
		return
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
