package bots

import (
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/agentsvc/botlife"
)

func TestLifePage(t *testing.T) {
	app := newFakeApp(bot("b1", "Assistant", func(v *agentproto.BotView) { v.Primary, v.Mood, v.Awake = true, "proud", agentproto.BotAsleep }))
	app.life = agentproto.BotLife{
		Companion: true, Feeling: &agentproto.BotFeeling{Mood: "proud", Why: "it shipped"}, Awake: agentproto.BotAsleep,
		Diary:  []agentproto.BotDiaryDay{{Day: "2026-12-24", File: "diary/2026-12-24.md", Line: "What a day."}},
		Traits: []agentproto.BotTrait{{Day: "2026-12-20", Text: "Calls the build the beast."}},
	}
	ctl := New(app)
	ctl.SetProfileOpen(true)
	tt := show(t, app, ctl, "chat-b1")
	if gist := tx.BotsMoodProud() + " · " + tx.BotsAsleep(); !tt.HasText(gist) {
		t.Fatalf("no %q: %v", gist, tt.Texts())
	}
	click(t, tt, ui.RoleButton, tx.BotsLife())
	for _, want := range []string{tx.BotsMoodProud(), tx.BotsAsleep(), "it shipped", "What a day.", "Calls the build the beast."} {
		if !tt.HasText(want) {
			t.Errorf("the page misses %q: %v", want, tt.Texts())
		}
	}
	click(t, tt, ui.RoleButton, tx.BotsLifeWake())
	if calls := app.takeCalls(); !slices.Equal(calls, []string{`rest {"id":"b1","do":"wake"}`}) {
		t.Fatalf("calls = %q", calls)
	}
	click(t, tt, ui.RoleSwitch, tx.BotsLifeSwitch())
	if calls := app.takeCalls(); !slices.Equal(calls, []string{`upsert {"id":"b1","companion":false}`}) {
		t.Fatalf("calls = %q", calls)
	}
}

func TestTripsAndAlbum(t *testing.T) {
	app := newFakeApp(bot("b1", "Assistant", func(v *agentproto.BotView) { v.Primary, v.Mood, v.Folder = true, "excited", "/state/bots/b1" }))
	day := int64(86_400_000)
	app.life = agentproto.BotLife{
		Companion: true, Feeling: &agentproto.BotFeeling{Mood: "excited"}, Awake: agentproto.BotAwake,
		Trip:  &agentproto.BotTrip{Destination: "Lisbon, Portugal", DepartedAtMs: 30 * day, Days: 2, MoneyLeft: 640, Line: "Rode tram 28.", File: "travels/a.md"},
		Trips: []agentproto.BotTrip{{Destination: "Ghent, Belgium", DepartedAtMs: 10 * day, ReturnedAtMs: 12 * day, Days: 3, File: "travels/b.md"}, {Destination: "Oslo, Norway", DepartedAtMs: 2 * day, Days: 1}},
		Album: []agentproto.BotPhoto{{File: "selfies/selfie-2.jpg", AtMs: 31 * day}, {File: "selfies/selfie-1.jpg", AtMs: 30 * day}},
	}
	ctl := New(app)
	ctl.SetProfileOpen(true)
	tt := show(t, app, ctl, "chat-b1")
	click(t, tt, ui.RoleButton, tx.BotsLife())
	for _, want := range []string{"Lisbon, Portugal", tx.BotsTripDay(2, 640, 1000), "Rode tram 28.", "Ghent, Belgium", tx.BotsAlbum()} {
		if !tt.HasText(want) {
			t.Errorf("the page misses %q: %v", want, tt.Texts())
		}
	}
	click(t, tt, ui.RoleButton, tx.BotsTripHome())
	if calls := app.takeCalls(); !slices.Equal(calls, []string{`rest {"id":"b1","do":"home"}`}) {
		t.Fatalf("calls = %q", calls)
	}
	click(t, tt, ui.RoleButton, "Ghent, Belgium")
	if !slices.ContainsFunc(app.files, func(f string) bool { return strings.Contains(f, "travels/b.md") }) {
		t.Fatalf("the journal does not open: %q", app.files)
	}
	menu := app.menus["bot-album-menu-selfies/selfie-1.jpg"]
	if menu == nil {
		t.Fatal("an album photo has no menu")
	}
	menu()[0].Run()
	if calls := app.takeCalls(); !slices.Equal(calls, []string{`album {"id":"b1","file":"selfies/selfie-1.jpg","out":true}`}) {
		t.Fatalf("calls = %q", calls)
	}
}

// Every word a Bot can feel has a name in the app.
func TestEveryMoodHasAName(t *testing.T) {
	seen := map[string]bool{}
	for _, mood := range botlife.Moods {
		if moodNames[mood] == nil || seen[moodName(tx, mood)] {
			t.Errorf("%s has no name of its own", mood)
		}
		seen[moodName(tx, mood)] = true
	}
	if len(moodNames) != len(botlife.Moods) {
		t.Errorf("%d names for %d moods", len(moodNames), len(botlife.Moods))
	}
}
