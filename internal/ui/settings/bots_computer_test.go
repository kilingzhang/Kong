package settings

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/locales"
)

// fakeComputerHost is a computer that keeps a browser and a folder for bots.
type fakeComputerHost struct {
	fakeBotsHost
	info   agentproto.BotComputer
	resets []agentproto.BotComputerResetInput
	refuse error
	keys   []agentproto.BotSecretSaveInput
	fail   error // of saving a key
}

func (h *fakeComputerHost) CallServerNode(ctx context.Context, sid, method string, params, out any) error {
	switch method {
	case "agent.bots.computer.get":
		*out.(*agentproto.BotComputer) = h.info
	case "agent.bots.computer.access":
		if h.refuse != nil {
			return h.refuse
		}
		h.info.Access = params.(agentproto.BotComputerAccessInput).Access
		*out.(*agentproto.BotComputerAccess) = h.info.BotComputerAccess
	case "agent.bots.computer.reset":
		in := params.(agentproto.BotComputerResetInput)
		h.resets = append(h.resets, in)
		if in.Browser {
			h.info.BrowserBytes = 0
		}
		if in.Folder {
			h.info.FolderBytes = 0
		}
		*out.(*agentproto.BotComputer) = h.info
	case "agent.bots.secrets.save":
		if h.fail != nil {
			return h.fail
		}
		in := params.(agentproto.BotSecretSaveInput)
		h.keys = append(h.keys, in)
		*out.(*agentproto.BotSecret) = agentproto.BotSecret{Name: in.Name, Description: *in.Description}
	case "agent.bots.secrets.remove":
	default:
		return h.fakeBotsHost.CallServerNode(ctx, sid, method, params, out)
	}
	return nil
}

func newComputerTest(t *testing.T, lang string) (*fakeHost, *fakeComputerHost, *Controller, *ui.Tester) {
	t.Helper()
	host := newFakeHost()
	host.SetLanguage(lang)
	ch := &fakeComputerHost{info: agentproto.BotComputer{
		BotComputerAccess: agentproto.BotComputerAccess{Access: agentproto.BotsFree, Home: true},
		Browser:           "Google Chrome", BrowserBytes: 84 << 20, Folder: "/Users/sam/Library/Application Support/Kong/bots/workspace", FolderBytes: 12 << 20,
	}}
	ch.fakeBotsHost = fakeBotsHost{connected: true, list: agentproto.BotListResult{Bots: []agentproto.BotView{testBotView("b1", "Assistant", true)}}}
	host.bots = agentchat.NewBotsController(ch)
	s := New(host)
	s.Window.InWindowOpen = true
	s.Navigate(CategoryIndex("bots"))
	tt := newBotsSettingsTester(host, s)
	tt.Frame()
	clickLabel(t, tt, locales.In(lang).BotsComputer())
	if s.Nav.Subpage != botsComputerPage || !s.isNodeScopedPage("bots", s.Nav.Subpage) {
		t.Fatalf("the page did not open: %q", s.Nav.Subpage)
	}
	return host, ch, s, tt
}

func typeInto(t *testing.T, tt *ui.Tester, label, text string) {
	t.Helper()
	box, ok := tt.AccessByRole(ui.RoleTextField, label)
	if !ok {
		t.Fatalf("no field %q", label)
	}
	tt.ClickAt(ui.Point{X: box.Bounds.X + box.Bounds.W/2, Y: box.Bounds.Y + min(box.Bounds.H/2, 14)})
	tt.Type(text)
	tt.Frame()
}

func clickLabel(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if err := tt.Click(label); err != nil {
		t.Fatalf("click %q: %v", label, err)
	}
	tt.Frame()
	tt.Frame()
}

func TestBotComputerPage(t *testing.T) {
	for _, lang := range []string{"en", "zh-Hans"} {
		t.Run(lang, func(t *testing.T) {
			tx := locales.In(lang)
			host, ch, s, tt := newComputerTest(t, lang)
			for _, want := range []string{tx.BotsAccess(), tx.BotsAccessFreeNote(), tx.BotsBrowserInfo("Google Chrome", "84 MB"), tx.BotsFolder()} {
				if !tt.HasText(want) {
					t.Errorf("missing %q in %v", want, tt.Texts())
				}
			}
			saveSettingsShot(tt, "settings-computer-"+lang+"-light.png")
			tt.SetDark(true)
			tt.Frame()
			saveSettingsShot(tt, "settings-computer-"+lang+"-dark.png")

			// Picking a setting saves it, and says what it means for a home of bots.
			clickLabel(t, tt, tx.BotsAccess())
			clickLabel(t, tt, tx.BotsAccessNever())
			if ch.info.Access != agentproto.BotsNever || !tt.HasText(tx.BotsAccessNeverHomeNote()) {
				t.Errorf("access %q, texts %v", ch.info.Access, tt.Texts())
			}
			// A refused change goes back.
			ch.refuse = errors.New("not yours to change")
			clickLabel(t, tt, tx.BotsAccess())
			clickLabel(t, tt, tx.BotsAccessAsk())
			if s.Bots.Computer.info.Access != agentproto.BotsNever || s.Bots.Computer.isBusy() {
				t.Errorf("after a refusal: %+v", s.Bots.Computer)
			}

			// Both ask before they delete, and go away when nothing is left.
			clickLabel(t, tt, tx.BotsBrowserReset())
			if len(ch.resets) != 0 || host.confirmTitle != tx.BotsBrowserResetTitle() {
				t.Fatalf("asked %q after %v", host.confirmTitle, ch.resets)
			}
			host.confirmYes()
			tt.Frame()
			clickLabel(t, tt, tx.BotsFolderClear())
			host.confirmYes()
			tt.Frame()
			if len(ch.resets) != 2 || !ch.resets[0].Browser || ch.resets[0].Folder || !ch.resets[1].Folder || ch.resets[1].Browser {
				t.Fatalf("resets %+v", ch.resets)
			}
			for _, label := range []string{tx.BotsBrowserReset(), tx.BotsFolderClear()} {
				if _, ok := tt.AccessByRole(ui.RoleButton, label); ok {
					t.Errorf("%q is still there", label)
				}
			}

			// The page follows the download while it shows this computer.
			ch.info.Browser, ch.info.InstallDone, ch.info.InstallTotal = "", 40<<20, 160<<20
			s.BotComputerChanged("some-other-computer")
			tt.Frame()
			if tt.HasText(tx.BotsBrowserInstalling("40 MB", "160 MB")) {
				t.Error("another computer's change was read here")
			}
			s.BotComputerChanged(s.Bots.Computer.target)
			tt.Frame()
			if !tt.HasText(tx.BotsBrowserInstalling("40 MB", "160 MB")) {
				t.Errorf("no download in %v", tt.Texts())
			}

			// The user's own browser is not Kong's to reset.
			ch.info.InstallDone, ch.info.InstallTotal, ch.info.Browser, ch.info.BrowserShared = 0, 0, "Keel", true
			s.BotComputerChanged(s.Bots.Computer.target)
			tt.Frame()
			if _, ok := tt.AccessByRole(ui.RoleButton, tx.BotsBrowserReset()); ok || !tt.HasText(tx.BotsBrowserShared("Keel")) {
				t.Errorf("Keel is not shown as the user's own: %v", tt.Texts())
			}
		})
	}
}

func TestBotKeys(t *testing.T) {
	_, ch, s, tt := newComputerTest(t, "en")
	tx := locales.In("en")
	if !tt.HasText(tx.BotsKeysEmpty()) {
		t.Fatalf("no empty text: %v", tt.Texts())
	}
	clickLabel(t, tt, tx.BotsKeyAdd())
	typeInto(t, tt, tx.BotsKeyName(), "linear key")
	typeInto(t, tt, tx.BotsKeyValue(), "lin_123")
	if slices.Contains(tt.Texts(), "lin_123") {
		t.Fatal("the key shows")
	}
	clickLabel(t, tt, tx.BotsKeySave())
	if !tt.HasText(tx.BotsKeyNameBad()) || len(ch.keys) != 0 {
		t.Fatalf("a bad name was accepted: %v", tt.Texts())
	}
	s.Bots.Keys.form.name = ""
	typeInto(t, tt, tx.BotsKeyName(), "LINEAR_API_KEY")
	typeInto(t, tt, tx.BotsKeyDescription(), "Reads my issues")
	saveSettingsShot(tt, "settings-keys-form.png")
	clickLabel(t, tt, tx.BotsKeySave())
	if len(ch.keys) != 1 || *ch.keys[0].Value != "lin_123" || !tt.HasText("LINEAR_API_KEY") || !tt.HasText("Reads my issues") {
		t.Fatalf("saved %+v, texts %v", ch.keys, tt.Texts())
	}
	saveSettingsShot(tt, "settings-keys-list.png")
	clickLabel(t, tt, tx.BotsKeyReplace())
	typeInto(t, tt, tx.BotsKeyValue(), "lin_456")
	ch.fail = errors.New("offline")
	clickLabel(t, tt, tx.BotsKeyReplaceValue())
	if !tt.HasText("offline") {
		t.Fatal("a failure is not shown")
	}
	ch.fail = nil
	clickLabel(t, tt, tx.BotsKeyReplaceValue())
	if len(ch.keys) != 2 || *ch.keys[1].Value != "lin_456" || s.Bots.Keys.form != nil {
		t.Fatalf("replaced %+v", ch.keys)
	}
	// Leaving the page forgets what was typed.
	s.Bots.Keys.form = &botKeyForm{value: "lin_789"}
	s.Navigate(CategoryIndex("bots"))
	tt.Frame()
	if s.Bots.Keys.form != nil {
		t.Error("the form stayed after leaving")
	}
}
