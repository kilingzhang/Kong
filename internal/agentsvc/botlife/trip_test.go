package botlife

import (
	"encoding/json"
	"strings"
	"testing"

	"kong/internal/agentproto"
)

const testTripDay = `{"mood":"excited","energy":8,"valence":9,"why":"the light here","events":["Rode tram 28 up to Graça","Ate a bifana at As Bifanas do Afonso"],"spent":180,"home":false,"photo":"on the Miradouro da Graça at dusk, huge grin","selfie":true,"trait":""}

## What I did
Tram 28 is a sardine tin with a view, and I would ride it again tomorrow.`

func TestATripKeepsToItsLimits(t *testing.T) {
	now := at(14, 0)
	if _, ok := Depart("  ", "", now); ok {
		t.Fatal("it left for nowhere")
	}
	trip, ok := Depart(" Lisbon,\nPortugal ", "the light", now)
	if !ok || trip.Destination != "Lisbon, Portugal" || trip.Budget != TripBudget || trip.Journal != "2026-12-25-lisbon-portugal.md" || !trip.On(now) {
		t.Fatalf("it left as %+v", trip)
	}
	d, ok := ParseTripDay(testTripDay, now)
	if !ok || len(d.Events) != 2 || d.Spent != 180 || !d.Selfie || d.Photo == "" || d.Mood.Word != "excited" || !strings.HasPrefix(d.Diary, "## What I did") {
		t.Fatalf("the day is %+v, %v", d, ok)
	}
	// It wants home at once, and stays for a second day.
	d.Home = true
	if trip.Live(d, now) {
		t.Error("it went home on the day it came")
	}
	if !trip.Live(d, now.AddDate(0, 0, 1)) || trip.Day != 2 || trip.Budget != TripBudget-360 || len(trip.Events) != 4 || trip.Events[3].Day != 2 {
		t.Errorf("after two days: %+v", trip)
	}
	// The money ends it, and never runs below nothing.
	poor, _ := Depart("Oslo", "", now)
	if !poor.Live(TripDay{Spent: 5000, Events: []string{"x"}}, now) || poor.Budget != 0 || poor.Home(now).Spent != TripBudget {
		t.Errorf("without money: %+v", poor)
	}
	// So does the week.
	long, _ := Depart("Ulm", "", now)
	for i := 0; ; i++ {
		if long.Live(TripDay{Events: []string{"x"}}, now.AddDate(0, 0, i)) {
			break
		}
	}
	if long.Day != TripMaxDays {
		t.Errorf("a trip takes %d days", long.Day)
	}
	if trip.On(now.AddDate(0, 0, TripMaxDays+1)) {
		t.Error("a trip nobody was there for goes on forever")
	}
	var back Trip
	raw, _ := json.Marshal(trip)
	if err := json.Unmarshal(raw, &back); err != nil || !back.Same(trip) || back.Day != 2 {
		t.Errorf("its file gives %+v, %v", back, err)
	}
	for _, bad := range []string{"", "no", `{"mood":"happy"}`, strings.Replace(testTripDay, "excited", "aroused", 1), strings.Split(testTripDay, "\n")[0]} {
		if d, ok := ParseTripDay(bad, now); ok {
			t.Errorf("%.40q is a day: %+v", bad, d)
		}
	}
}

func TestTripIdea(t *testing.T) {
	for in, want := range map[string]string{
		`{"go":true,"destination":"Ghent, Belgium","why":"canals"}`: "Ghent, Belgium", "```json\n{\"go\":false,\"destination\":\"Ghent\"}\n```": "",
	} {
		if got, _, ok := ParseTripIdea(in); !ok || got != want {
			t.Errorf("%s: %q, %v", in, got, ok)
		}
	}
	for _, bad := range []string{"sure!", `{"go":true}`} {
		if _, _, ok := ParseTripIdea(bad); ok {
			t.Errorf("%s is an idea", bad)
		}
	}
	past := Travels{}.With(PastTrip{Destination: "Kyoto, Japan", DepartedAt: at(9, 0).AddDate(0, 0, -30), ReturnedAt: at(9, 0).AddDate(0, 0, -26)})
	if p := TripIdeaPrompt(TripOf{Name: "Rex", Past: past, Now: at(9, 0)}); !strings.Contains(p, "26 days since your last trip") || !strings.Contains(p, "- Kyoto, Japan") {
		t.Error(p)
	}
	if p := TripIdeaPrompt(TripOf{Name: "Rex", Now: at(9, 0)}); !strings.Contains(p, "never traveled before") {
		t.Error(p)
	}
}

func TestWhereItIs(t *testing.T) {
	now := at(20, 0)
	trip, _ := Depart("Lisbon", "", now.AddDate(0, 0, -1))
	d, _ := ParseTripDay(testTripDay, now)
	trip.Live(d, now)
	trip.Photo = &TripPhoto{File: "photos/selfie-1.jpg", Scene: "at dusk"}
	text := TripNow(trip, Travels{}, now)
	for _, want := range []string{TripPart, "You ARE in Lisbon", "tram 28", "file photos/selfie-1.jpg", "no fact about them", "What they need comes first"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in %s", want, text)
		}
	}
	past := Travels{}.With(trip.Home(now))
	if text := TripNow(Trip{}, past, now.AddDate(0, 0, 2)); !strings.Contains(text, "came back from Lisbon 2 days ago") {
		t.Error(text)
	}
	if text := TripNow(Trip{}, past, now.AddDate(0, 0, 3)); text != "" {
		t.Errorf("it still talks of an old trip: %s", text)
	}
	if text := TripNow(Trip{}, Travels{}, now); text != "" {
		t.Errorf("it never went: %s", text)
	}
}

func TestLook(t *testing.T) {
	soul := "# SOUL.md\n\n## Character\n\nDry.\n\n## Evolved Traits\n- [2026-12-20] Calls it the beast.\n"
	if Look(soul) != "" {
		t.Fatal("a look out of nowhere")
	}
	seen := map[string]bool{}
	for _, shape := range agentproto.BotAvatarShapes {
		look := FirstLook(shape, "teal")
		if seen[look] || !strings.Contains(look, "teal") {
			t.Errorf("%s looks like another: %s", shape, look)
		}
		seen[look] = true
	}
	next := WithLook(soul, FirstLook("fox", "red"))
	if Look(next) != FirstLook("fox", "red") || len(Traits(next)) != 1 || !strings.HasSuffix(next, "Calls it the beast.\n") {
		t.Fatalf("SOUL.md is\n%s", next)
	}
	if again := WithLook(next, "A tall heron."); Look(again) != "A tall heron." || strings.Count(again, lookHeading) != 1 || len(Traits(again)) != 1 {
		t.Fatalf("changed, it is\n%s", again)
	}
	if first := WithLook("", "A heron."); Look(first) != "A heron." {
		t.Fatalf("an empty file gives %q", first)
	}
}

func TestPhotoPrompt(t *testing.T) {
	p, ok := PhotoPrompt("a red fox", "in a kayak, terrified", true, 3)
	if !ok || !strings.Contains(p, "in a kayak, terrified") || !strings.Contains(p, "a red fox") || !strings.Contains(p, "Keep its face") {
		t.Errorf("%v: %s", ok, p)
	}
	if p, _ := PhotoPrompt("a red fox", "in a kayak", true, 0); strings.Contains(p, "Keep its face") {
		t.Error("it goes by pictures that are not there")
	}
	if p, _ := PhotoPrompt("a red fox", "the harbor at dawn", false, 0); !strings.Contains(p, "Do not draw the character") {
		t.Error(p)
	}
	for _, bad := range []string{"", "an exclusive photo in bed", "private collection", "topless on the beach", "来张私房照"} {
		if _, ok := PhotoPrompt("a red fox", bad, true, 0); ok {
			t.Errorf("it takes %q", bad)
		}
	}
	if _, ok := PhotoPrompt("a red fox", "in a secret garden behind a private house", true, 0); !ok {
		t.Error("it takes no photo of a garden")
	}
}

func TestADiaryTellsOfTheTrip(t *testing.T) {
	if p := DiaryPrompt(Day{Name: "Rex", Date: at(23, 0), Tonight: true, Trip: []string{"- In Lisbon: Rode tram 28"}}); !strings.Contains(p, "tram 28") {
		t.Error(p)
	}
}
