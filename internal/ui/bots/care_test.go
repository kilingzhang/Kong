package bots

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
)

func interests() []agentproto.Interest {
	at := func(days int) int64 { return time.Now().AddDate(0, 0, -days).UnixMilli() }
	return []agentproto.Interest{
		{ID: "i1", Subject: "A garden that looks after itself", About: "Water, light and soil in one place, with a word when something is wrong.", Kind: agentproto.InterestProject, State: agentproto.InterestActive,
			Quotes: []agentproto.InterestQuote{{Text: "the basil died again while I was away", AtMs: at(6), SessionID: "s1"}, {Text: "can the pump tell me when the tank is empty?", AtMs: at(1), SessionID: "s2"}},
			Days:   []string{"2026-12-24", "2026-12-27", "2026-12-29"}, MadeMs: at(6)},
		{ID: "i2", Subject: "Which piano to buy for a small flat, and whether a silent one is any good", Kind: agentproto.InterestQuestion, State: agentproto.InterestActive,
			Quotes: []agentproto.InterestQuote{{Text: "still not sure about the piano", AtMs: at(2), BotID: "b1", SessionID: "chat-b1"}}, Days: []string{"2026-12-20", "2026-12-28"}, MadeMs: at(9)},
		{ID: "i3", Subject: "Sleeping badly", Kind: agentproto.InterestWorry, State: agentproto.InterestActive, BotID: "b1", ByUser: true, MadeMs: at(3), UserMs: at(3)},
		{ID: "i4", Subject: "Walking across the Alps", Kind: agentproto.InterestPlan, State: agentproto.InterestResting,
			Quotes: []agentproto.InterestQuote{{Text: "the Alps have to wait until summer", AtMs: at(20), SessionID: "s4"}}, Days: []string{"2026-12-08", "2026-12-10"}, MadeMs: at(25)},
	}
}

func openCare(t *testing.T, app *fakeApp) (*Controller, *ui.Tester) {
	t.Helper()
	ctl := New(app)
	ctl.SetProfileOpen(true)
	tt := show(t, app, ctl, "chat-b1")
	click(t, tt, ui.RoleButton, tx.BotsCare())
	return ctl, tt
}

func TestCarePage(t *testing.T) {
	app := newFakeApp(bot("b1", "Assistant", primary))
	app.care = agentproto.BotInterestsView{Interests: interests(), Reader: "b1", ReadMs: time.Now().Add(-time.Hour).UnixMilli()}
	app.gone = map[string]bool{"s1": true}
	ctl := New(app)
	ctl.SetProfileOpen(true)
	tt := show(t, app, ctl, "chat-b1")
	if !tt.HasText(tx.BotsMemoryCount(3)) { // what rests is not on the user's mind
		t.Fatalf("no gist: %v", tt.Texts())
	}
	shot(tt, "bots-care-profile.png")
	click(t, tt, ui.RoleButton, tx.BotsCare())
	for _, want := range []string{tx.BotsCareActive(), "A garden that looks after itself", "Sleeping badly", tx.BotsCareResting(), "Walking across the Alps"} {
		if !tt.HasText(want) {
			t.Errorf("the page misses %q: %v", want, tt.Texts())
		}
	}
	quote := tx.BotsCareQuote("can the pump tell me when the tank is empty?")
	if tt.HasText(quote) {
		t.Error("the words show before the row is unfolded")
	}

	click(t, tt, ui.RoleButton, "A garden that looks after itself")
	if !tt.HasText(quote) || !tt.HasText("Water, light and soil in one place, with a word when something is wrong.") {
		t.Fatalf("the row unfolds to %v", tt.Texts())
	}
	shot(tt, "bots-care.png")
	tt.SetDark(true)
	shot(tt, "bots-care-dark.png")
	tt.SetDark(false)
	frames(tt)

	// The newest words come first. A press opens their chat.
	click(t, tt, ui.RoleButton, tx.BotsCareOpenChat())
	if !slices.Equal(app.workOpens, []string{"s2"}) {
		t.Fatalf("opened %q", app.workOpens)
	}
	app.gone["s2"] = true
	click(t, tt, ui.RoleButton, tx.BotsCareOpenChat())
	if len(app.workOpens) != 1 || !slices.Equal(app.toasts, []string{tx.BotsChatGone() + ": "}) {
		t.Fatalf("a chat that is gone: opened %q, said %q", app.workOpens, app.toasts)
	}

	// It goes to the resting ones, folded.
	click(t, tt, ui.RoleButton, tx.BotsCareRest())
	if calls := app.takeCalls(); !slices.Equal(calls, []string{`interests.save {"id":"i1","state":"resting"}`}) || tt.HasText(quote) {
		t.Fatalf("calls = %q, texts = %v", calls, tt.Texts())
	}
	run(t, app.menus["bot-care-menu-i1"](), tx.BotsCareWake())
	frames(tt)
	if calls := app.takeCalls(); !slices.Equal(calls, []string{`interests.save {"id":"i1","state":"active"}`}) {
		t.Fatalf("calls = %q", calls)
	}

	// Taking one off asks first.
	run(t, app.menus["bot-care-menu-i4"](), tx.BotsCareRemove())
	frames(tt)
	shot(tt, "bots-care-remove.png")
	if len(app.takeCalls()) != 0 {
		t.Fatal("removed without a question")
	}
	app.care.Interests = slices.DeleteFunc(slices.Clone(app.care.Interests), func(it agentproto.Interest) bool { return it.ID == "i4" })
	click(t, tt, ui.RoleButton, tx.BotsCareRemove())
	if calls := app.takeCalls(); !slices.Equal(calls, []string{`interests.remove {"id":"i4"}`}) || tt.HasText("Walking across the Alps") {
		t.Fatalf("calls = %q, texts = %v", calls, tt.Texts())
	}
}

func TestCareDialog(t *testing.T) {
	app := newFakeApp(bot("b1", "Assistant", primary))
	app.care = agentproto.BotInterestsView{Interests: interests()}
	_, tt := openCare(t, app)

	// Only what the user changed is sent, so that Kong may keep the rest up
	// to date.
	run(t, app.menus["bot-care-menu-i1"](), tx.BotsRoutineEdit())
	frames(tt)
	retype(t, tt, tx.BotsCareSubject(), "A garden that never dries out")
	click(t, tt, ui.RoleButton, tx.BotsSave())
	if calls := app.takeCalls(); !slices.Equal(calls, []string{`interests.save {"id":"i1","subject":"A garden that never dries out"}`}) || !tt.HasText("A garden that never dries out") {
		t.Fatalf("calls = %q, texts = %v", calls, tt.Texts())
	}
	run(t, app.menus["bot-care-menu-i1"](), tx.BotsRoutineEdit())
	frames(tt)
	click(t, tt, ui.RoleButton, tx.BotsSave())
	if calls := app.takeCalls(); len(calls) != 0 || tt.HasText(tx.BotsCareEditTitle()) {
		t.Fatalf("nothing changed, and yet calls = %q, texts = %v", calls, tt.Texts())
	}

	click(t, tt, ui.RoleButton, tx.BotsCareAdd())
	shot(tt, "bots-care-add.png")
	retype(t, tt, tx.BotsCareSubject(), "  My knee  ")
	click(t, tt, ui.RoleSwitch, tx.BotsCareOnly("Assistant"))
	app.fail["interests.save"] = errors.New("the disk is full")
	click(t, tt, ui.RoleButton, tx.BotsSave())
	if !tt.HasText("the disk is full") {
		t.Fatalf("a refusal is not told: %v", tt.Texts())
	}
	delete(app.fail, "interests.save")
	click(t, tt, ui.RoleButton, tx.BotsSave())
	if calls := app.takeCalls(); !slices.Equal(calls, []string{`interests.save {"subject":"My knee","kind":"topic","bot_id":"b1"}`}) || !tt.HasText("My knee") || tt.HasText(tx.BotsCareAddNote()) {
		t.Fatalf("calls = %q, texts = %v", calls, tt.Texts())
	}
}

func TestCareReading(t *testing.T) {
	app := newFakeApp(bot("b1", "Assistant", primary))
	app.care = agentproto.BotInterestsView{Reader: "b1"}
	ctl, tt := openCare(t, app)
	if !tt.HasText(tx.BotsCareEmpty()) {
		t.Fatalf("an empty list shows %v", tt.Texts())
	}
	app.care.Reading = true
	click(t, tt, ui.RoleButton, tx.BotsCareReadNow())
	if calls := app.takeCalls(); !slices.Equal(calls, []string{"interests.read null"}) || !tt.HasText(tx.BotsCareReading()) {
		t.Fatalf("calls = %q, texts = %v", calls, tt.Texts())
	}
	click(t, tt, ui.RoleButton, tx.BotsCareReadNow())
	if calls := app.takeCalls(); len(calls) != 0 {
		t.Fatalf("it reads twice at once: %q", calls)
	}
	// The page follows by itself until it is done.
	app.care = agentproto.BotInterestsView{Reader: "b1", ReadMs: time.Now().UnixMilli(), Interests: interests()}
	tt.Advance(careLookReading + time.Second)
	frames(tt)
	if tt.HasText(tx.BotsCareReading()) || !tt.HasText("Sleeping badly") {
		t.Fatalf("after the reading: %v", tt.Texts())
	}

	for _, x := range []struct {
		name string
		view agentproto.BotInterestsView
		says string
		read bool
	}{
		{"failed", agentproto.BotInterestsView{Reader: "b1", Error: "no answer"}, tx.BotsCareReadFailed("no answer"), true},
		{"off", agentproto.BotInterestsView{Reader: "b1", Off: true, Error: "no answer"}, tx.BotsCareOff(), false},
		{"another computer reads", agentproto.BotInterestsView{}, tx.BotsCareNote(), false},
	} {
		app.care = x.view
		ctl.careTurn++
		frames(tt)
		_, read := tt.AccessByRole(ui.RoleButton, tx.BotsCareReadNow())
		if !tt.HasText(x.says) || read != x.read {
			t.Errorf("%s: read now = %v, texts = %v", x.name, read, tt.Texts())
		}
	}
}

// TestCareChangeStays has the list asked for right before the user changes it.
func TestCareChangeStays(t *testing.T) {
	app := newFakeApp(bot("b1", "Assistant", primary))
	app.care = agentproto.BotInterestsView{Interests: interests()}
	ctl, tt := openCare(t, app)
	ctl.pages["local/b1"].care.have = ""
	app.slow = true
	frames(tt)
	if len(app.waiting) == 0 {
		t.Fatal("the page did not ask")
	}
	asked := app.waiting
	app.waiting, app.slow = nil, false
	old := app.care
	run(t, app.menus["bot-care-menu-i1"](), tx.BotsCareRest())
	now := app.care
	app.care = old
	for _, answer := range asked {
		answer()
	}
	for _, it := range ctl.pages["local/b1"].care.view.Interests {
		if it.ID == "i1" && it.State != agentproto.InterestResting {
			t.Fatal("an old answer undid the change")
		}
	}
	app.care = now
	frames(tt)
	if got := ctl.pages["local/b1"].care.view.Interests; got[len(got)-1].State != agentproto.InterestResting || len(got) != 4 {
		t.Fatalf("the list is %v", got)
	}
}

func TestCareOnThePhone(t *testing.T) {
	app := newFakeApp(bot("b1", "Assistant", primary))
	app.care = agentproto.BotInterestsView{Interests: interests(), Reader: "b1", ReadMs: time.Now().UnixMilli()}
	ctl := New(app)
	app.shown = "chat-b1"
	ctl.SetProfileOpen(true)
	tt := showPhone(app, ctl)
	click(t, tt, ui.RoleButton, tx.BotsCare())
	click(t, tt, ui.RoleButton, "A garden that looks after itself")
	shot(tt, "bots-care-phone.png")
	click(t, tt, ui.RoleButton, tx.BotsCareAdd())
	shot(tt, "bots-care-phone-add.png")
	click(t, tt, ui.RoleButton, tx.BotsCancel())
	click(t, tt, ui.RoleButton, tx.BotsCareOpenChat())
	if ctl.profileOpen || !slices.Equal(app.workOpens, []string{"s2"}) {
		t.Fatalf("the profile covers the chat: %v, opened %q", ctl.profileOpen, app.workOpens)
	}
	if strings.Contains(strings.Join(tt.Texts(), " "), tx.BotsCareAdd()) {
		t.Fatalf("the page still shows: %v", tt.Texts())
	}
}
