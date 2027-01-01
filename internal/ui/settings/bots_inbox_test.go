package settings

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// fakeInboxHost is a Mac that shows notifications and follows mail.
type fakeInboxHost struct {
	fakeBotsHost
	info   agentproto.BotInbox
	sets   []agentproto.InboxSetInput
	checks []bool
	mail   []agentproto.MailAccountInput
	refuse error
}

func (h *fakeInboxHost) CallServerNode(ctx context.Context, sid, method string, params, out any) error {
	switch method {
	case "agent.bots.inbox.get":
	case "agent.bots.inbox.set":
		if h.refuse != nil {
			return h.refuse
		}
		in := params.(agentproto.InboxSetInput)
		h.sets = append(h.sets, in)
		x := &h.info.InboxSettings
		for _, f := range []struct{ to, from *bool }{{&x.Notices, in.Notices}, {&x.MailOff, in.MailOff}, {&x.JustTell, in.JustTell}} {
			if f.from != nil {
				*f.to = *f.from
			}
		}
		for _, f := range []struct{ to, from *[]string }{{&x.MutedApps, in.MutedApps}, {&x.MutedChats, in.MutedChats}, {&x.IgnoreFrom, in.IgnoreFrom}, {&x.OnlyFrom, in.OnlyFrom}} {
			if f.from != nil {
				*f.to = *f.from
			}
		}
		if in.Notices != nil && *in.Notices {
			h.info.Status = agentproto.NoticesNeedAccess
		}
	case "agent.bots.inbox.check":
		h.checks = append(h.checks, params.(agentproto.InboxCheckInput).OpenSettings)
	case "agent.bots.mail.save":
		if h.refuse != nil {
			return h.refuse
		}
		in := params.(agentproto.MailAccountInput)
		h.mail = append(h.mail, in)
		if in.ID == "" {
			in.ID, in.State, in.IMAPHost, in.IMAPPort = "mail_1", agentproto.MailConnected, "imap.example.com", 993
			h.info.Mail = append(h.info.Mail, in.MailAccount)
		}
	case "agent.bots.mail.remove":
		id := params.(agentproto.MailRemoveInput).ID
		h.info.Mail = slices.DeleteFunc(slices.Clone(h.info.Mail), func(a agentproto.MailAccount) bool { return a.ID == id })
	default:
		return h.fakeBotsHost.CallServerNode(ctx, sid, method, params, out)
	}
	*out.(*agentproto.BotInbox) = h.info
	return nil
}

func newInboxTest(t *testing.T, lang string) (*fakeHost, *fakeInboxHost, *Controller, *ui.Tester) {
	t.Helper()
	host := newFakeHost()
	host.SetLanguage(lang)
	ih := &fakeInboxHost{info: agentproto.BotInbox{Status: agentproto.NoticesOff}}
	ih.fakeBotsHost = fakeBotsHost{connected: true, list: agentproto.BotListResult{Bots: []agentproto.BotView{testBotView("b1", "Assistant", true)}}}
	host.bots = agentchat.NewBotsController(ih)
	s := New(host)
	s.Window.InWindowOpen = true
	s.Navigate(CategoryIndex("bots"))
	tt := newBotsSettingsTester(host, s)
	tt.Frame()
	clickLabel(t, tt, locales.In(lang).BotsInbox())
	if s.Nav.Subpage != botsInboxPage || !s.isNodeScopedPage("bots", s.Nav.Subpage) {
		t.Fatalf("the page did not open: %q", s.Nav.Subpage)
	}
	return host, ih, s, tt
}

func shootBoth(tt *ui.Tester, name string) {
	saveSettingsShot(tt, name+"-light.png")
	tt.SetDark(true)
	tt.Frame()
	saveSettingsShot(tt, name+"-dark.png")
	tt.SetDark(false)
	tt.Frame()
}

func TestBotInboxNotices(t *testing.T) {
	for _, lang := range []string{"en", "zh-Hans"} {
		t.Run(lang, func(t *testing.T) {
			tx := locales.In(lang)
			_, ih, s, tt := newInboxTest(t, lang)
			clickLabel(t, tt, tx.BotsInboxNoticesSwitch())
			if len(ih.sets) != 1 || !ih.info.Notices || !tt.HasText(tx.BotsInboxAccess()) {
				t.Fatalf("turned on: %+v, %v", ih.sets, tt.Texts())
			}
			shootBoth(tt, "settings-inbox-access-"+lang)
			clickLabel(t, tt, tx.BotsNotificationsOpenSettings())
			ih.info.Status = agentproto.NoticesOK
			ih.info.Apps = []agentproto.NoticeApp{
				{ID: "com.tinyspeck.slackmacgap", Name: "Slack", Count: 42, Chats: []agentproto.NoticeChat{{Name: "#design", Count: 30}, {Name: "Mina", Count: 12}}},
				{ID: "com.apple.ical", Name: "Calendar", Count: 1},
			}
			clickLabel(t, tt, tx.BotsInboxCheck())
			if !slices.Equal(ih.checks, []bool{true, false}) || !tt.HasText("Slack") || tt.HasText(tx.BotsInboxAccess()) {
				t.Fatalf("checks %v, %v", ih.checks, tt.Texts())
			}
			clickLabel(t, tt, tx.BotsInboxChats(2))
			clickLabel(t, tt, "#design")
			clickLabel(t, tt, "Calendar")
			if !slices.Equal(ih.info.MutedChats, []string{"com.tinyspeck.slackmacgap:#design"}) || !slices.Equal(ih.info.MutedApps, []string{"com.apple.ical"}) {
				t.Fatalf("muted %v and %v", ih.info.MutedApps, ih.info.MutedChats)
			}
			clickLabel(t, tt, "Calendar")
			if len(ih.info.MutedApps) != 0 {
				t.Errorf("still muted: %v", ih.info.MutedApps)
			}
			typeInto(t, tt, tx.BotsInboxIgnore(), "Lottery, Boss，")
			// A change from the computer does not wipe what is being typed.
			s.BotComputerChanged(s.Bots.Inbox.target)
			tt.Frame()
			clickLabel(t, tt, tx.BotsKeySave())
			if !slices.Equal(ih.info.IgnoreFrom, []string{"Lottery", "Boss"}) || s.Bots.Inbox.names[0] != "Lottery, Boss" {
				t.Errorf("ignored %v, shown %q", ih.info.IgnoreFrom, s.Bots.Inbox.names[0])
			}
			shootBoth(tt, "settings-inbox-"+lang)

			// A refused change goes back.
			ih.refuse = errors.New("no")
			clickLabel(t, tt, tx.BotsInboxWork())
			if s.Bots.Inbox.info.JustTell || s.Bots.Inbox.busy != 0 {
				t.Errorf("after a refusal: %+v", s.Bots.Inbox.info)
			}
			ih.refuse = nil
			clickLabel(t, tt, tx.BotsInboxWork())
			if !ih.info.JustTell {
				t.Error("work is still on")
			}
		})
	}
}

func TestBotMailboxes(t *testing.T) {
	host, ih, s, tt := newInboxTest(t, "en")
	tx := locales.In("en")
	// Another computer than a Mac shows mail alone.
	ih.info.Status = agentproto.NoticesUnsupported
	s.BotComputerChanged(s.Bots.Inbox.target)
	tt.Frame()
	if tt.HasText(tx.BotsInboxNoticesSwitch()) || !tt.HasText(tx.BotsMailNone()) {
		t.Fatalf("texts %v", tt.Texts())
	}
	clickLabel(t, tt, tx.BotsMailAdd())
	clickLabel(t, tt, tx.BotsMailOther())
	typeInto(t, tt, tx.BotsMailAddress(), "mina@example.com")
	typeInto(t, tt, tx.BotsMailPassword(), "app-pass")
	if slices.Contains(tt.Texts(), "app-pass") {
		t.Fatal("the password shows")
	}
	ih.refuse = errors.New("wrong password")
	clickLabel(t, tt, tx.BotsMailSave())
	if !tt.HasText("wrong password") || s.Bots.Inbox.form == nil {
		t.Fatalf("the refusal is not shown: %v", tt.Texts())
	}
	clickLabel(t, tt, tx.BotsMailServers())
	typeInto(t, tt, tx.BotsMailIncoming()+" "+tx.BotsMailPort(), "x")
	clickLabel(t, tt, tx.BotsMailSave())
	if !tt.HasText(tx.BotsMailPortBad()) {
		t.Errorf("a bad port was taken: %v", tt.Texts())
	}
	shootBoth(tt, "settings-mail-form")
	s.Bots.Inbox.form.imapPort = "143"
	ih.refuse = nil
	clickLabel(t, tt, tx.BotsMailSave())
	if len(ih.mail) != 1 || ih.mail[0].Password != "app-pass" || ih.mail[0].IMAPPort != 143 || ih.mail[0].SMTPPort != 0 || !tt.HasText(tx.BotsMailConnected()) {
		t.Fatalf("saved %+v, %v", ih.mail, tt.Texts())
	}
	shootBoth(tt, "settings-mail")
	clickLabel(t, tt, tx.BotsMailEdit())
	clickLabel(t, tt, tx.BotsMailSave()) // without a new password
	if len(ih.mail) != 2 || ih.mail[1].ID != "mail_1" || ih.mail[1].Password != "" {
		t.Fatalf("changed %+v", ih.mail)
	}
	clickLabel(t, tt, tx.BotsMailRemove()+" mina@example.com")
	if host.confirmTitle != tx.BotsMailRemoveTitle("mina@example.com") {
		t.Fatalf("asked %q", host.confirmTitle)
	}
	host.confirmYes()
	tt.Frame()
	if len(ih.info.Mail) != 0 || !tt.HasText(tx.BotsMailNone()) {
		t.Errorf("still there: %v", tt.Texts())
	}
}

// For a service Kong knows, the page says how to get a password for Kong and
// asks for nothing about servers.
func TestBotMailServices(t *testing.T) {
	for _, lang := range []string{"en", "zh-Hans"} {
		t.Run(lang, func(t *testing.T) {
			_, ih, s, tt := newInboxTest(t, lang)
			tx := locales.In(lang)
			ih.info.Status = agentproto.NoticesUnsupported
			s.BotComputerChanged(s.Bots.Inbox.target)
			tt.Frame()
			clickLabel(t, tt, tx.BotsMailAdd())
			shootBoth(tt, "settings-mail-pick-"+lang)
			for _, o := range mailOffers() {
				clickLabel(t, tt, o.Name)
				password, how := mailSteps(tx, o.ID)
				if !tt.HasText(how) || !tt.HasText(tx.BotsMailOpenPage()) || tt.HasText(tx.BotsMailServers()) {
					t.Fatalf("%s: %v", o.Name, tt.Texts())
				}
				shootBoth(tt, "settings-mail-"+o.ID+"-"+lang)
				if o.ID == "gmail" {
					// An address of a firm whose mail is at Google.
					typeInto(t, tt, tx.BotsMailAddress(), "mina@firm.example")
					typeInto(t, tt, password, "abcd efgh")
					clickLabel(t, tt, tx.BotsMailSave())
					if len(ih.mail) != 1 || ih.mail[0].IMAPHost != "imap.gmail.com" || ih.mail[0].SMTPHost != "smtp.gmail.com" {
						t.Fatalf("saved %+v", ih.mail)
					}
				} else {
					clickLabel(t, tt, tx.BotsKeyCancel())
				}
				clickLabel(t, tt, tx.BotsMailAdd())
			}
		})
	}
}

// On a phone nothing of the mailbox form runs past the edge.
func TestBotMailFitsAPhone(t *testing.T) {
	host, ih, s, _ := newInboxTest(t, "en")
	tx := locales.In("en")
	host.desktop = false
	host.viewport = kit.ViewportProfile{WindowW: 390, WindowH: 844, UsableW: 390, UsableH: 844, SinglePane: true, PhoneLayout: true}
	ih.info.Status = agentproto.NoticesUnsupported
	s.BotComputerChanged(s.Bots.Inbox.target)
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		_, p, _ := host.WindowTheme()
		_, content, card, _, _, _, _, _ := kit.AppSettingsSurfaces(c.Theme().Dark, p)
		c.Root().Style(style.Background(content))
		ui.ScrollView().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Padding(16)).Children(func() { s.showPage(p, card) })
		})
	}, 390, 844, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}})
	tt.Frame()
	fits := func(labels ...string) {
		t.Helper()
		for _, l := range labels {
			r, ok := tt.Find(l)
			if !ok || r.X < 0 || r.X+r.W > 390 {
				t.Errorf("%q: found %v at %+v", l, ok, r)
			}
		}
	}
	clickLabel(t, tt, tx.BotsMailAdd())
	for _, o := range mailOffers() {
		fits(o.Name)
	}
	saveSettingsShot(tt, "settings-mail-phone-pick.png")
	clickLabel(t, tt, mailOffers()[0].Name)
	fits(tx.BotsMailOpenPage(), tx.BotsMailAddress(), tx.BotsMailSave())
	saveSettingsShot(tt, "settings-mail-phone-gmail.png")
}
