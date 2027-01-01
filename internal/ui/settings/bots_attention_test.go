package settings

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// fakeAttentionHost is a computer whose bots know something of the user.
type fakeAttentionHost struct {
	fakeInboxHost
	view     agentproto.BotAttentionView
	guidance agentproto.BotGuidance
	sayings  []agentproto.BotSayingView
	cleared  int
	reacted  []agentproto.BotSayingReactInput
}

func (h *fakeAttentionHost) CallServerNode(ctx context.Context, sid, method string, params, out any) error {
	switch method {
	case "agent.bots.attention.get":
		*out.(*agentproto.BotAttentionView) = h.view
	case "agent.bots.attention.set":
		if h.refuse != nil {
			return h.refuse
		}
		h.view.Senses = params.(agentproto.BotAttentionSetInput).Senses
		*out.(*agentproto.BotAttentionView) = h.view
	case "agent.bots.attention.clear":
		h.cleared++
		h.view.Traces = nil
		h.view.Situation = "Where the user is: at Mac."
	case "agent.bots.guidance.get":
		*out.(*agentproto.BotGuidance) = h.guidance
	case "agent.bots.guidance.set":
		h.guidance = agentproto.BotGuidance{Text: params.(agentproto.BotGuidanceSetInput).Text, Edited: true}
		if h.guidance.Text == "" {
			h.guidance = agentproto.BotGuidance{Text: "Restraint: say what changes what they do next."}
		}
		*out.(*agentproto.BotGuidance) = h.guidance
	case "agent.bots.sayings.list":
		raw, _ := json.Marshal(map[string]any{"sayings": h.sayings})
		return json.Unmarshal(raw, out)
	case "agent.bots.sayings.react":
		h.reacted = append(h.reacted, params.(agentproto.BotSayingReactInput))
	default:
		return h.fakeInboxHost.CallServerNode(ctx, sid, method, params, out)
	}
	return nil
}

func newAttentionHost(lang string) (*fakeHost, *fakeAttentionHost, *Controller) {
	host := newFakeHost()
	host.SetLanguage(lang)
	now := time.Now().UnixMilli()
	ah := &fakeAttentionHost{
		view: agentproto.BotAttentionView{
			Situation: "Where the user is: at Mac, on Fix release script (session:sess-1) for 12 min. They type steadily: they are in the middle of something.\nWhat they did lately, newest last:\n- 9 min ago on Mac: answered what was asked in Fix release script (session:sess-1)",
		},
		guidance: agentproto.BotGuidance{Text: "Restraint: say what changes what they do next."},
		sayings: []agentproto.BotSayingView{
			{ID: "say-1", BotID: "b1", AtMs: now - 5*60_000, State: agentproto.BotSayingSaid, Decision: agentproto.BotSayNow, Text: "The staging deploy failed on the database step.", Reason: "They are waiting to ship and have not opened that session.", Taken: agentproto.BotTakenOpened},
			{ID: "say-2", BotID: "b1", AtMs: now - 40*60_000, State: agentproto.BotSayingHeld, Decision: agentproto.BotSayLater, Text: "The backup finished.", Reason: "It can wait until they pause.", Moment: "break"},
			{ID: "say-3", BotID: "b1", AtMs: now - 3*3600_000, State: agentproto.BotSayingUnsaid, Decision: agentproto.BotSayNothing, Reason: "They read that session to its end a minute ago."},
		},
	}
	ah.info.Status = agentproto.NoticesOff
	ah.fakeBotsHost = fakeBotsHost{connected: true, list: agentproto.BotListResult{Bots: []agentproto.BotView{testBotView("b1", "Assistant", true)}}}
	host.bots = agentchat.NewBotsController(ah)
	s := New(host)
	s.Window.InWindowOpen = true
	s.Navigate(CategoryIndex("bots"))
	return host, ah, s
}

// The page shows what a bot reads about the user, lets each sense be
// switched, the guidance be changed, and a message be judged.
func TestBotAttentionPage(t *testing.T) {
	for _, lang := range []string{"en", "zh-Hans"} {
		t.Run(lang, func(t *testing.T) {
			tx := locales.In(lang)
			host, ah, s := newAttentionHost(lang)
			tt := newBotsSettingsTester(host, s)
			tt.Frame()
			clickLabel(t, tt, tx.BotsKnow())
			for _, want := range []string{tx.BotsKnowNow(), tx.BotsKnowFront(), tx.BotsKnowGuidance(), tx.BotsKnowStateHeld(), tx.BotsKnowStateUnsaid(), tx.BotsKnowTakenOpened(), tx.BotsKnowWhy("It can wait until they pause.")} {
				if !tt.HasText(want) {
					t.Fatalf("the page lacks %q: %v", want, tt.Texts())
				}
			}
			shootBoth(tt, "settings-attention-"+lang)

			clickLabel(t, tt, tx.BotsKnowPace())
			if !ah.view.Senses.PaceOff || ah.view.Senses.FrontOff || ah.view.Senses.ActsOff {
				t.Fatalf("after switching pace off: %+v", ah.view.Senses)
			}
			clickLabel(t, tt, tx.BotsKnowWords())
			if !ah.view.Senses.WordsOff || ah.view.Senses.ActsOff {
				t.Fatalf("after switching the words off: %+v", ah.view.Senses)
			}
			clickLabel(t, tt, tx.BotsKnowUseful())
			if len(ah.reacted) != 1 || ah.reacted[0].ID != "say-1" || ah.reacted[0].Taken != agentproto.BotTakenUseful {
				t.Fatalf("judged %+v", ah.reacted)
			}
			if !tt.HasText(tx.BotsKnowTakenUseful()) || tt.HasText(tx.BotsKnowNotNeeded()) {
				t.Fatalf("after calling it useful: %v", tt.Texts())
			}

			typeInto(t, tt, tx.BotsKnowGuidance(), " **Never** tell me about green CI runs.")
			shootBoth(tt, "settings-attention-typed-"+lang)
			clickLabel(t, tt, tx.BotsKnowGuidanceSave())
			if !ah.guidance.Edited || !strings.Contains(ah.guidance.Text, "**Never** tell me") || !tt.HasText(tx.BotsKnowGuidanceReset()) {
				t.Fatalf("after saving: %+v, %v", ah.guidance, tt.Texts())
			}
			clickLabel(t, tt, tx.BotsKnowGuidanceReset())
			if ah.guidance.Edited || tt.HasText(tx.BotsKnowGuidanceReset()) {
				t.Fatalf("after going back to Kong's lines: %+v", ah.guidance)
			}

			clickLabel(t, tt, tx.BotsWatchForgetYes())
			if ah.cleared != 0 || host.confirmTitle != tx.BotsKnowForgetTitle() {
				t.Fatalf("forgot %d times, asked %q", ah.cleared, host.confirmTitle)
			}
			host.confirmYes()
			tt.Frame()
			tt.Frame()
			if ah.cleared != 1 || !tt.HasText("Where the user is: at Mac.") {
				t.Fatalf("forgot %d times, shows %v", ah.cleared, tt.Texts())
			}
		})
	}
}

// The page fits a phone.
func TestBotAttentionPageOnPhone(t *testing.T) {
	host, _, s := newAttentionHost("en")
	host.viewport = kit.ViewportProfile{WindowW: 390, WindowH: 844, UsableW: 390, UsableH: 844, SinglePane: true, PhoneLayout: true}
	tx := locales.In("en")
	tt := ui.NewTester(func() { c := ui.Current(); s.RenderInWindow(kit.Colors(c.Theme().Dark)) }, 390, 844)
	s.openBotAttention()
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	for _, label := range []string{tx.BotsKnowNow(), tx.BotsKnowFront()} {
		b, ok := tt.Find(label)
		if !ok || b.X < 0 || b.X+b.W > 390 {
			t.Errorf("%q is at %+v, %v", label, b, tt.Texts())
		}
	}
	shootBoth(tt, "settings-phone-attention")
}
