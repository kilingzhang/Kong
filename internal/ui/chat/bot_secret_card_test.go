package chat

import (
	"context"
	"errors"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// secretServer keeps the secrets a card saves.
type secretServer struct {
	offerServer
	saved []agentproto.BotSecretSaveInput
	fail  error
}

func (s *secretServer) CallServerNode(ctx context.Context, sid, method string, params, out any) error {
	if method != "agent.bots.secrets.save" {
		return s.offerServer.CallServerNode(ctx, sid, method, params, out)
	}
	if s.fail != nil {
		return s.fail
	}
	in := params.(agentproto.BotSecretSaveInput)
	value := *in.Value
	in.Value = &value
	s.saved = append(s.saved, in)
	*out.(*agentproto.BotSecret) = agentproto.BotSecret{Name: in.Name}
	return nil
}

func TestSecretCard(t *testing.T) {
	tx := locales.In("en")
	server := &secretServer{}
	server.list = agentproto.BotListResult{Bots: []agentproto.BotView{{Bot: agentproto.Bot{ID: "b1", Name: "Assistant", Primary: true, ChatSessionID: "chat-b1"}}}}
	h := &appCardHost{botChatHost: &botChatHost{fakeChatHost: newFakeChatHost(), bots: agentchat.NewBotsController(server)}}
	ctrl, _ := newTestChatController(h.fakeChatHost)
	ctrl.Host = h
	ask := agentproto.BotSecretAsk{ID: "s1", Name: "LINEAR_API_KEY", Description: "Reads your issues for the weekly summary.", URL: "https://linear.app/settings/api"}
	old := agentproto.BotSecretAsk{ID: "s0", Name: "WEATHER_KEY", URL: "javascript:alert(1)"}
	event := func(turn, id string, a agentproto.BotSecretAsk) *AgentRenderItem {
		return botAppEvent(turn, id, agentproto.BotEventSecret, agentproto.BotEventDetail{BotID: "b1", Secret: &a})
	}
	done := old
	done.Saved = true
	events := []*AgentRenderItem{event("t1", "e0", old), event("t1", "e1", ask), userSays("t2", "Saved"), event("t2", "e2", done)}
	items := projectBotTurns(events, "")
	if got, want := rowsOf(items), "bot-secret-s0 bot-secret-s1 t2-user"; got != want {
		t.Fatalf("rows = %s, want %s", got, want)
	}
	tt := ui.NewTester(func(c *ui.Context) {
		th := c.Theme()
		p := kit.Colors(th.Dark)
		ui.Column(c).Fill().Padding(20).Gap(14).Background(th.Background).Children(func() {
			for _, it := range items[:2] {
				if !ctrl.renderBotTimelineRow(c, botTimelineRowArgs{T: th, P: p, Tones: h.AgentChatTones(th, p), Tx: tx, Session: agentproto.Session{ID: "chat-b1"}, Item: it}) {
					t.Errorf("%s was not drawn", it.ID)
				}
			}
		})
	}, 560, 420)
	frames := func() { tt.Frame(); tt.Frame() }
	shot := func(name string) {
		if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
			tt.Advance(time.Second)
			if f, err := os.Create(filepath.Join(dir, name)); err == nil {
				_ = png.Encode(f, tt.Image())
				_ = f.Close()
			}
		}
	}
	frames()
	for _, want := range []string{"WEATHER_KEY", tx.BotsSecretSaved(), "LINEAR_API_KEY", "Reads your issues for the weekly summary.", "Where to get it · linear.app", tx.BotsSecretFooter(), tx.BotsSecretAsk("Assistant")} {
		if !tt.HasText(want) {
			t.Errorf("%q is missing, texts=%v", want, tt.Texts())
		}
	}
	box, ok := tt.AccessByRole(ui.RoleTextField, "LINEAR_API_KEY")
	if !ok {
		t.Fatal("no field")
	}
	tt.ClickAt(box.Bounds.X+20, box.Bounds.Y+box.Bounds.H/2)
	tt.Type("lin_123")
	frames()
	if slices.Contains(tt.Texts(), "lin_123") {
		t.Fatal("the value shows")
	}
	shot("bot-secret-light.png")
	server.fail = errors.New("offline")
	if err := tt.Click(tx.BotsSecretSave()); err != nil {
		t.Fatal(err)
	}
	frames()
	if !tt.HasText(tx.BotsSecretFailed()) || ctrl.botSecrets["s1"].value != "lin_123" {
		t.Fatalf("after a failure: %v", tt.Texts())
	}
	tt.SetDark(true)
	frames()
	shot("bot-secret-dark.png")
	server.fail = nil
	if err := tt.Click(tx.BotsSecretSave()); err != nil {
		t.Fatal(err)
	}
	frames()
	if len(server.saved) != 1 || server.saved[0].Name != "LINEAR_API_KEY" || *server.saved[0].Value != "lin_123" || ctrl.botSecrets["s1"].value != "" {
		t.Fatalf("saved %+v, edit %+v", server.saved, ctrl.botSecrets["s1"])
	}
}
