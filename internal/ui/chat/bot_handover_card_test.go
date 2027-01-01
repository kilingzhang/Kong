package chat

import (
	"context"
	"encoding/json"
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
	"kong/internal/client/agentchat"
	"kong/locales"
)

func (h *appCardHost) OpenBotScreen(chatID, screenID string) {
	h.connected = append(h.connected, "computer "+chatID+"/"+screenID)
}

// browserServer is the computer whose browser the bot uses.
type browserServer struct {
	offerServer
	calls []string
	fail  error
}

func (s *browserServer) CallServerNode(ctx context.Context, sid, method string, params, out any) error {
	if method == "agent.bots.list" {
		return s.offerServer.CallServerNode(ctx, sid, method, params, out)
	}
	raw, _ := json.Marshal(params)
	s.calls = append(s.calls, strings.TrimPrefix(method, "agent.bots.")+" "+string(raw))
	return s.fail
}

// askHarness draws cards as a bot's chat does.
type askHarness struct {
	*ui.Tester
	server *browserServer
	host   *appCardHost
	ctrl   *Controller
	items  []*AgentRenderItem
}

func newAskHarness(t *testing.T, w, h float32) *askHarness {
	s := &browserServer{}
	s.list = agentproto.BotListResult{Bots: []agentproto.BotView{{Bot: agentproto.Bot{ID: "b1", Name: "Assistant", Primary: true, ChatSessionID: "chat-b1"}}}}
	host := &appCardHost{botChatHost: &botChatHost{fakeChatHost: newFakeChatHost(), bots: agentchat.NewBotsController(s)}}
	ctrl, _ := newTestChatController(host.fakeChatHost)
	ctrl.Host = host
	a := &askHarness{server: s, host: host, ctrl: ctrl}
	sv := &SessionView{}
	a.Tester = ui.NewTester(func() {
		drawBotRows(ctrl, locales.In(os.Getenv("KONG_TEST_LANG")), sv, func() []*AgentRenderItem { return a.items })
	}, w, h)
	t.Cleanup(a.Close)
	return a
}

// show puts the cards of these events on the screen.
func (a *askHarness) show(details ...agentproto.BotEventDetail) {
	var events []*AgentRenderItem
	for i, d := range details {
		events = append(events, botAppEvent("t1", "e"+string(rune('0'+i)), agentproto.BotEventHandover, d))
	}
	a.items = projectBotTurns(events, "")
	tells()
	a.frames()
}

func (a *askHarness) frames() { a.Frame(); a.Frame() }

func (a *askHarness) shot(name string) {
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		a.Advance(time.Second)
		if f, err := os.Create(filepath.Join(dir, name)); err == nil {
			_ = png.Encode(f, a.Image())
			_ = f.Close()
		}
	}
}

func (a *askHarness) press(t *testing.T, name string) {
	t.Helper()
	if err := a.Click(name); err != nil {
		t.Fatal(err)
	}
	a.frames()
}

func (a *askHarness) wants(t *testing.T, texts ...string) {
	t.Helper()
	for _, want := range texts {
		if !a.HasText(want) {
			t.Errorf("%q is missing, texts=%v", want, a.Texts())
		}
	}
}

func screenEvent(a *askHarness, scr agentproto.BotScreen) {
	raw, _ := json.Marshal(scr)
	a.host.bots.HandleServerEvent("", "agent_bot_screen", raw)
	a.frames()
}

func TestHandoverCard(t *testing.T) {
	a, tx := newAskHarness(t, 560, 240), locales.In("en")
	h := agentproto.BotHandover{ID: "h1", SessionID: "work-1", Reason: "Confirm the sign-in on your phone.", Site: "https://www.airtable.com", State: agentproto.BotAskOpen}
	a.show(agentproto.BotEventDetail{Handover: &h})
	screenEvent(a, agentproto.BotScreen{SessionID: "work-1", BotID: "b1", Open: true})
	a.wants(t, tx.BotsHandoverTitleOn("airtable.com"), h.Reason)
	a.shot("bot-handover-light.png")
	a.server.fail = errors.New("nothing is open there")
	a.press(t, tx.BotsHandoverTake())
	a.wants(t, tx.BotsHandoverGone())
	if len(a.host.connected) > 0 {
		t.Fatal("there is no page to show")
	}
	a.server.fail = nil
	a.press(t, tx.BotsHandoverTake())
	if !slices.Equal(a.host.connected, []string{"computer chat-b1/work-1"}) {
		t.Fatalf("opened %v", a.host.connected)
	}
	a.press(t, tx.BotsComputerDone())
	if got := a.server.calls[len(a.server.calls)-1]; got != `screens.take {"session_id":"work-1","user":false}` {
		t.Fatalf("call = %s", got)
	}
	screenEvent(a, agentproto.BotScreen{SessionID: "work-1", BotID: "b1", Open: true})
	a.press(t, tx.BotsHandoverNotNow())
	if got := a.server.calls[len(a.server.calls)-1]; got != `screens.take {"session_id":"work-1","user":false,"decline":true}` {
		t.Fatalf("call = %s", got)
	}
	done := h
	done.State = agentproto.BotAskDone
	a.show(agentproto.BotEventDetail{Handover: &h}, agentproto.BotEventDetail{Handover: &done})
	a.wants(t, tx.BotsHandoverDone())
	if _, ok := a.AccessByRole(ui.RoleButton, tx.BotsHandoverTake()); ok {
		t.Error("the step is done")
	}
}

func TestBrowserStepLabels(t *testing.T) {
	tx := locales.In("en")
	for _, tc := range []struct {
		name, args      string
		running, failed bool
		want            string
	}{
		{"browser", `{"action":"open","address":"https://www.example.com/a?b"}`, true, false, "Opening example.com…"},
		{"browser", `{"action":"open","address":"example.com"}`, false, false, "Opened example.com"},
		{"browser", `{"action":"click","ref":"e1"}`, false, false, tx.CtrlMcpBrowserClick()},
		{"browser", `{"action":"key"}`, false, true, tx.CtrlMcpBrowserFailed()},
		{"hand_over", `{}`, false, false, tx.CtrlMcpHandOver()},
	} {
		it := &AgentRenderItem{ToolServer: "kong-ctrlmcp", ToolName: tc.name, Query: tc.args}
		if tc.failed {
			it.Status = "failed"
		}
		if got, ok := ControlMCPToolStepLabel(tx, it, tc.running); !ok || got != tc.want {
			t.Errorf("%s %s = %q, want %q", tc.name, tc.args, got, tc.want)
		}
	}
}
