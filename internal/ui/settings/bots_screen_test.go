package settings

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// fakeScreenHost is a Mac that can remember its screen.
type fakeScreenHost struct {
	fakeInboxHost
	watch   agentproto.BotActivity
	asked   []bool
	forgets int
}

func (h *fakeScreenHost) CallServerNode(ctx context.Context, sid, method string, params, out any) error {
	switch method {
	case "agent.bots.activity.get":
	case "agent.bots.activity.set":
		if h.refuse != nil {
			return h.refuse
		}
		in := params.(agentproto.ActivitySetInput)
		if in.On != nil {
			if h.watch.On = *in.On; h.watch.On {
				h.watch.Status = agentproto.ActivityNeedsAccess
			}
		}
		if in.HiddenApps != nil {
			h.watch.HiddenApps = *in.HiddenApps
		}
		if in.HideWords != nil {
			h.watch.HideWords = *in.HideWords
		}
		if in.MaxGB != nil {
			h.watch.MaxGB = *in.MaxGB
		}
	case "agent.bots.activity.check":
		h.asked = append(h.asked, params.(agentproto.ActivityCheckInput).OpenSettings)
	case "agent.bots.activity.forget":
		h.forgets++
		h.watch.Pictures, h.watch.PictureBytes = 0, 0
	default:
		return h.fakeInboxHost.CallServerNode(ctx, sid, method, params, out)
	}
	*out.(*agentproto.BotActivity) = h.watch
	return nil
}

func newScreenHost(lang string) (*fakeHost, *fakeScreenHost, *Controller) {
	host := newFakeHost()
	host.SetLanguage(lang)
	sh := &fakeScreenHost{watch: agentproto.BotActivity{Status: agentproto.ActivityOff, ActivitySettings: agentproto.ActivitySettings{MaxGB: 10, HiddenApps: []string{"com.apple.Passwords"}}}}
	sh.info.Status = agentproto.NoticesOff
	sh.fakeBotsHost = fakeBotsHost{connected: true, list: agentproto.BotListResult{Bots: []agentproto.BotView{testBotView("b1", "Assistant", true)}}}
	host.bots = agentchat.NewBotsController(sh)
	s := New(host)
	s.Window.InWindowOpen = true
	s.Navigate(CategoryIndex("bots"))
	return host, sh, s
}

func TestBotScreenMemory(t *testing.T) {
	for _, lang := range []string{"en", "zh-Hans"} {
		t.Run(lang, func(t *testing.T) {
			tx := locales.In(lang)
			host, sh, s := newScreenHost(lang)
			tt := newBotsSettingsTester(host, s)
			tt.Frame()
			clickLabel(t, tt, tx.BotsWatch())
			if tt.HasText(tx.BotsInboxApps()) || tt.HasText(tx.BotsWatchHide()) {
				t.Fatalf("off, and shows %v", tt.Texts())
			}
			clickLabel(t, tt, tx.BotsWatchSwitch())
			if !sh.watch.On || !tt.HasText(tx.BotsWatchAccess()) {
				t.Fatalf("turned on: %+v, %v", sh.watch, tt.Texts())
			}
			clickLabel(t, tt, tx.BotsNotificationsOpenSettings())
			sh.watch.Status, sh.watch.Pictures, sh.watch.PictureBytes = agentproto.ActivityOK, 812, 340<<20
			sh.watch.Apps = []agentproto.ActivityApp{{ID: "com.apple.Safari", Name: "Safari"}, {ID: "com.apple.Passwords", Name: "Passwords"}, {ID: "com.apple.dt.Xcode", Name: "Xcode"}}
			clickLabel(t, tt, tx.BotsInboxCheck())
			if !slices.Equal(sh.asked, []bool{true, false}) || tt.HasText(tx.BotsWatchAccess()) || !tt.HasText("Xcode") {
				t.Fatalf("asked %v, %v", sh.asked, tt.Texts())
			}
			clickLabel(t, tt, "Safari")
			clickLabel(t, tt, "Passwords")
			if !slices.Equal(sh.watch.HiddenApps, []string{"com.apple.Safari"}) {
				t.Errorf("hidden %v", sh.watch.HiddenApps)
			}
			typeInto(t, tt, tx.BotsWatchHide(), "acme, 项目")
			s.BotComputerChanged(s.Bots.Screen.target)
			tt.Frame()
			clickLabel(t, tt, tx.BotsKeySave())
			if !slices.Equal(sh.watch.HideWords, []string{"acme", "项目"}) {
				t.Errorf("hides %v", sh.watch.HideWords)
			}
			shootBoth(tt, "settings-screen-"+lang)

			sh.refuse = errors.New("no")
			clickLabel(t, tt, tx.BotsWatchSwitch())
			if !s.Bots.Screen.info.On || s.Bots.Screen.busy != 0 {
				t.Errorf("after a refusal: %+v", s.Bots.Screen.info)
			}
			clickLabel(t, tt, tx.BotsWatchForgetYes())
			if sh.forgets != 0 || host.confirmTitle != tx.BotsWatchForgetTitle() {
				t.Fatalf("forgot %d times, asked %q", sh.forgets, host.confirmTitle)
			}
			host.confirmYes()
			tt.Frame()
			if sh.forgets != 1 || s.Bots.Screen.info.Pictures != 0 {
				t.Errorf("forgot %d times, shows %+v", sh.forgets, s.Bots.Screen.info)
			}

			sh.watch.Status = agentproto.ActivityUnsupported
			s.BotComputerChanged(s.Bots.Screen.target)
			tt.Frame()
			if !tt.HasText(tx.BotsWatchMacOnly()) || tt.HasText(tx.BotsWatchSwitch()) {
				t.Errorf("on another computer: %v", tt.Texts())
			}
		})
	}
}

// Both pages of a Mac fit a phone.
func TestBotMacPagesOnPhone(t *testing.T) {
	host, sh, s := newScreenHost("en")
	host.viewport = kit.ViewportProfile{WindowW: 390, WindowH: 844, UsableW: 390, UsableH: 844, SinglePane: true, PhoneLayout: true}
	sh.watch.On, sh.watch.Status = true, agentproto.ActivityNeedsAccess
	sh.watch.Apps = []agentproto.ActivityApp{{ID: "com.apple.Safari", Name: "Safari"}}
	sh.info.Notices, sh.info.Status = true, agentproto.NoticesNeedAccess
	tx := locales.In("en")
	tt := ui.NewTester(func() { c := ui.Current(); s.RenderInWindow(kit.Colors(c.Theme().Dark)) }, 390, 844)
	for _, page := range []struct {
		open func()
		name string
	}{{s.openBotScreen, "screen"}, {s.openBotInbox, "inbox"}} {
		page.open()
		tt.Frame()
		tt.Advance(time.Second) // the page has slid in
		tt.Frame()
		b, ok := tt.Find(tx.BotsNotificationsOpenSettings())
		if !ok || b.X < 0 || b.X+b.W > 390 {
			t.Errorf("%s: the button is at %+v, %v", page.name, b, tt.Texts())
		}
		shootBoth(tt, "settings-phone-"+page.name)
	}
}
