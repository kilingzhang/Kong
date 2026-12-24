package chat

import (
	"context"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/deviceapps"
	"kong/internal/ui/kit"
	"kong/locales"
)

// cardDevice is a device whose user answers the system's question with answer.
type cardDevice struct {
	access map[string]string
	answer string
	opened string
}

func (d *cardDevice) Access() map[string]string { return d.access }
func (d *cardDevice) Ask(_ context.Context, app string) (string, error) {
	d.access = map[string]string{app: d.answer}
	return d.answer, nil
}
func (d *cardDevice) OpenSettings(app string) error { d.opened = app; return nil }
func (d *cardDevice) Run(context.Context, string, string, string) (deviceapps.Answer, error) {
	return deviceapps.Answer{}, nil
}
func (d *cardDevice) WatchHealth(func()) io.Closer { return io.NopCloser(nil) }

func (d *cardDevice) ReportsData() bool { return true }

func TestDeviceCard(t *testing.T) {
	tx := locales.In("en")
	server := &offerServer{list: agentproto.BotListResult{Bots: []agentproto.BotView{{Bot: agentproto.Bot{ID: "b1", Name: "Assistant", Primary: true, ChatSessionID: "chat-b1"}}}}}
	bots := agentchat.NewBotsController(server)
	device := &cardDevice{access: map[string]string{"calendar": "ask"}, answer: agentproto.DeviceDenied}
	bots.UseDevice(func() string { return "Ann's Mac" }, device)
	bots.ReadDeviceApps()
	h := &appCardHost{botChatHost: &botChatHost{fakeChatHost: newFakeChatHost(), bots: bots}}
	ctrl, _ := newTestChatController(h.fakeChatHost)
	ctrl.Host = h
	event := func(turn, id string, a agentproto.BotDeviceAsk) *AgentRenderItem {
		return botAppEvent(turn, id, agentproto.BotEventDevice, agentproto.BotEventDetail{BotID: "b1", Device: &a})
	}
	here := agentproto.BotDeviceAsk{ID: "d1", App: "calendar", ClientID: "before", Device: "Ann's Mac", Platform: runtime.GOOS}
	there := agentproto.BotDeviceAsk{ID: "d2", App: "location", ClientID: "phone", Device: "Ann's iPhone", Platform: "ios"}
	done := agentproto.BotDeviceAsk{ID: "d0", App: "contacts", ClientID: "phone", Device: "Ann's iPhone", Platform: "ios", Allowed: true}
	first := done
	first.Allowed = false
	events := []*AgentRenderItem{event("t1", "e0", first), event("t1", "e1", here), event("t1", "e2", there), userSays("t2", "Allowed"), event("t2", "e3", done)}
	items := projectBotTurns(events, "")
	if got, want := rowsOf(items), "bot-device-d0 bot-device-d1 bot-device-d2 t2-user"; got != want {
		t.Fatalf("rows = %s, want %s", got, want)
	}
	tt := ui.NewTester(func(c *ui.Context) {
		th := c.Theme()
		p := kit.Colors(th.Dark)
		ui.Column(c).Fill().Padding(20).Gap(14).Background(th.Background).Children(func() {
			for _, it := range items[:3] {
				if !ctrl.renderBotTimelineRow(c, botTimelineRowArgs{T: th, P: p, Tones: h.AgentChatTones(th, p), Tx: tx, Session: agentproto.Session{ID: "chat-b1"}, Item: it}) {
					t.Errorf("%s was not drawn", it.ID)
				}
			}
		})
	}, 560, 360)
	shot := func(name string) {
		if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
			tt.Advance(time.Second)
			if f, err := os.Create(filepath.Join(dir, name)); err == nil {
				_ = png.Encode(f, tt.Image())
				_ = f.Close()
			}
		}
	}
	want := func(texts ...string) {
		t.Helper()
		tt.Frame()
		tt.Frame()
		for _, text := range texts {
			if !tt.HasText(text) {
				t.Errorf("%q is missing, texts=%v", text, tt.Texts())
			}
		}
	}
	want("Contacts on Ann's iPhone", tx.DeviceAllowed(), "Calendar on Ann's Mac", tx.DeviceAppCalendarWhy(), tx.DeviceAllow(), "Location on Ann's iPhone", "Answer on Ann's iPhone.")
	shot("bot-device-light.png")

	// Saying no leaves the way to the settings; allowing it there settles the card.
	if err := tt.Click(tx.DeviceAllow()); err != nil {
		t.Fatal(err)
	}
	want(tx.BotsDeviceWasDenied(), tx.DeviceOpenSettings())
	tt.SetDark(true)
	want()
	shot("bot-device-dark.png")
	if err := tt.Click(tx.DeviceOpenSettings()); err != nil || device.opened != "calendar" {
		t.Fatalf("opened %q, %v", device.opened, err)
	}
	device.access = map[string]string{"calendar": agentproto.DeviceAllowed}
	bots.ReadDeviceApps()
	want("Calendar on Ann's Mac")
	if tt.HasText(tx.DeviceOpenSettings()) || tt.HasText(tx.BotsDeviceWasDenied()) {
		t.Errorf("the card still asks: %v", tt.Texts())
	}
}
