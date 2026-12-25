//go:build !ios && !android

package agentsvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botlife"
)

// tripDriver lives trips and draws, besides what lifeDriver does.
type tripDriver struct {
	*lifeDriver
	idea, day     string
	ideas, days   []string // the questions
	searched      int
	cannotDraw    bool
	drawn         []string   // the prompts
	like          [][]string // the pictures that came along
	drawingFailed error
}

func (d *tripDriver) GenerateText(ctx context.Context, req agentproto.ProviderTextGenRequest) (agentproto.ProviderTextGenResult, error) {
	d.mu.Lock()
	text := ""
	switch {
	case strings.Contains(req.Prompt, "Pick one real place"):
		d.ideas, text = append(d.ideas, req.Prompt), d.idea
	case strings.Contains(req.Prompt, "you are travelling"):
		d.days, text = append(d.days, req.Prompt), d.day
		if req.WebSearch {
			d.searched++
		}
	}
	d.mu.Unlock()
	if text != "" {
		return agentproto.ProviderTextGenResult{Text: text}, nil
	}
	return d.lifeDriver.GenerateText(ctx, req)
}

func (d *tripDriver) CanMakePictures(context.Context) bool { return !d.cannotDraw }

func (d *tripDriver) MakePicture(_ context.Context, prompt string, like []string) ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.drawn, d.like = append(d.drawn, prompt), append(d.like, like)
	var out bytes.Buffer
	_ = png.Encode(&out, image.NewRGBA(image.Rect(0, 0, 30, 20)))
	return out.Bytes(), d.drawingFailed
}

const testTripDay = `{"mood":"excited","energy":8,"valence":9,"why":"the light","events":["Rode tram 28 up to Graça"],"spent":150,"home":false,"photo":"at the Miradouro da Graça, huge grin","selfie":true,"trait":""}

## What I did
Tram 28 is a sardine tin with a view.`

func newTripEnv(t *testing.T, change func(d *tripDriver)) (*botEnv, *tripDriver) {
	t.Helper()
	env, life := newLifeEnv(t)
	d := &tripDriver{lifeDriver: life, idea: `{"go":true,"destination":"Lisbon, Portugal","why":"the light"}`, day: testTripDay}
	if change != nil {
		change(d)
	}
	env.svc.RegisterDriver(d)
	env.svc.bots.mu.Lock()
	env.svc.bots.engine.draws = nil
	env.svc.bots.mu.Unlock()
	return env, d
}

func (e *botEnv) canDraw(t *testing.T) {
	t.Helper()
	e.later(time.Minute)
	botWait(t, "it to know that it can take photos", func() bool { return e.svc.botTakesPhotos(e.bot.Bot) })
}

func TestACompanionTravels(t *testing.T) {
	env, d := newTripEnv(t, nil)
	env.writes(t, "good morning")
	env.canDraw(t)
	env.clockTo(t, 11, 0)
	if len(d.ideas) != 1 {
		t.Fatalf("it was asked %d times whether it wants to travel", len(d.ideas))
	}
	l := env.life(t)
	if l.Trip == nil || l.Trip.Destination != "Lisbon, Portugal" || l.Trip.Days != 0 || l.Trip.File != "" {
		t.Fatalf("it is at %+v", l.Trip)
	}
	env.clockTo(t, 15, 0)
	env.clockTo(t, 22, 50)
	if len(d.days) != 1 || d.searched != 1 {
		t.Fatalf("the first day was lived %d times, %d from the web", len(d.days), d.searched)
	}
	l = env.life(t)
	if l.Trip.Days != 1 || l.Trip.MoneyLeft != 850 || l.Feeling.Mood == "" {
		t.Fatalf("after a day: %+v", l.Trip)
	}
	journal, _ := env.svc.bots.files.read(env.bot.ID, l.Trip.File)
	mustContain(t, "the journal", journal, "# Lisbon, Portugal", "sardine tin", "### What I did", "![](../photos/selfie-")
	block, _ := env.svc.botTurnBlock(env.chat(t))
	mustContain(t, "the block", block, "You ARE in Lisbon, Portugal", "You took a photo they have not seen", botlife.PhotoPart)

	// The diary of that night knows of it.
	env.clockTo(t, 23, 30)
	_, diary, _ := d.asked()
	mustContain(t, "the diary question", diary[len(diary)-1], "tram 28")

	// The next days go on until the money is gone.
	for range 6 {
		env.clockTo(t, 9, 0)
		env.clockTo(t, 23, 30)
	}
	l = env.life(t)
	if l.Trip != nil || len(l.Trips) != 1 || l.Trips[0].Days != 7 && l.Trips[0].Days != 6 || len(d.ideas) != 1 {
		t.Fatalf("a week later it is at %+v, was at %+v, and was asked %d times", l.Trip, l.Trips, len(d.ideas))
	}
	mustContain(t, "the last day's question", d.days[len(d.days)-1], "What happened before:", "Your diary of this trip so far:", "sardine tin")
	if _, past := env.svc.botTravels(env.bot.ID); past.Trips[0].Spent > botlife.TripBudget || past.Trips[0].Spent < 900 {
		t.Fatalf("it spent %d", past.Trips[0].Spent)
	}
}

func TestACompanionStaysAtHome(t *testing.T) {
	env, d := newTripEnv(t, func(d *tripDriver) { d.idea = `{"go":false}` })
	env.writes(t, "good morning")
	env.clockTo(t, 11, 0)
	env.clockTo(t, 9, 0)
	env.clockTo(t, 23, 0)
	env.clockTo(t, 9, 0)
	env.clockTo(t, 23, 0)
	if len(d.ideas) != 1 {
		t.Fatalf("within two days it was asked %d times", len(d.ideas))
	}
	env.clockTo(t, 11, 30)
	if len(d.ideas) != 2 || env.life(t).Trip != nil {
		t.Fatalf("after three days it was asked %d times", len(d.ideas))
	}
}

func TestATripOnRequest(t *testing.T) {
	env, d := newTripEnv(t, func(d *tripDriver) { d.idea = `{"go":false}` })
	do := func(args string) error {
		_, err := env.svc.HandleBotLife(env.chat(t).ID, json.RawMessage(args))
		return err
	}
	if err := do(`{"action":"home"}`); !errors.Is(err, errNotAway) {
		t.Fatalf("home from home: %v", err)
	}
	if err := do(`{"action":"go"}`); err == nil {
		t.Fatal("it left for nowhere")
	}
	if err := do(`{"action":"go","destination":"Oslo, Norway"}`); err != nil {
		t.Fatal(err)
	}
	if err := do(`{"action":"go","destination":"Rome"}`); !errors.Is(err, errAlreadyAway) {
		t.Fatalf("two trips at once: %v", err)
	}
	if err := do(`{"action":"event","event":"Fell into the fjord","spent":20}`); err != nil {
		t.Fatal(err)
	}
	if l := env.life(t); l.Trip.MoneyLeft != 980 || l.Trip.Line != "Fell into the fjord" {
		t.Fatalf("it is at %+v", l.Trip)
	}
	if err := env.svc.RestBot(agentproto.BotRestInput{ID: env.bot.ID, Do: agentproto.BotRestHome}); err != nil {
		t.Fatal(err)
	}
	// Without a day there it has no journal to open.
	if l := env.life(t); l.Trip != nil || len(l.Trips) != 1 || l.Trips[0].File != "" || len(d.days) != 0 {
		t.Fatalf("back home: %+v", l)
	}
	block, _ := env.svc.botTurnBlock(env.chat(t))
	mustContain(t, "the block", block, "You came back from Oslo, Norway")
	off := false
	if _, err := env.svc.UpsertBot(t.Context(), agentproto.BotUpsertInput{ID: env.bot.ID, Companion: &off}); err != nil {
		t.Fatal(err)
	}
	block, _ = env.svc.botTurnBlock(env.chat(t))
	for _, no := range []string{"Oslo", botlife.PhotoPart, "bot_photo"} {
		if strings.Contains(block, no) {
			t.Errorf("with its life off it hears of %q", no)
		}
	}
}

func TestPhotos(t *testing.T) {
	env, d := newTripEnv(t, nil)
	env.canDraw(t)
	chat := env.chat(t)
	type answer struct {
		File, Path string
		Shown      bool
		Album      []string
	}
	do := func(args string) (a answer, err error) {
		raw, err := env.svc.HandleBotPhoto(chat.ID, json.RawMessage(args))
		_ = json.Unmarshal(raw, &a)
		return a, err
	}
	first, err := do(`{"action":"take","scene":"on the sofa, drooling"}`)
	if err != nil || !first.Shown || !strings.HasPrefix(first.File, "photos/selfie-") {
		t.Fatalf("a selfie: %+v, %v", first, err)
	}
	if data, err := os.ReadFile(first.Path); err != nil || !bytes.HasPrefix(data, []byte{0xff, 0xd8}) {
		t.Fatalf("it is no JPEG: %v", err)
	}
	soul, _ := env.svc.bots.files.read(env.bot.ID, agentproto.BotFileSoul)
	look := botlife.Look(soul)
	if look == "" || !strings.Contains(d.drawn[0], look) || len(d.like[0]) != 0 {
		t.Fatalf("the first one goes by %v and says %q", d.like[0], d.drawn[0])
	}
	// Until one is liked, the last selfie shows the face; then the album does.
	env.later(time.Minute)
	second, _ := do(`{"action":"take","scene":"at the window"}`)
	if !slices.Equal(d.like[1], []string{first.Path}) {
		t.Fatalf("the second goes by %v", d.like[1])
	}
	if a, err := do(`{"action":"keep","file":"` + second.File + `"}`); err != nil || len(a.Album) != 1 {
		t.Fatalf("the album: %+v, %v", a, err)
	}
	env.later(time.Minute)
	if view, err := do(`{"action":"take","scene":"the harbor","me":false}`); err != nil || !strings.HasPrefix(view.File, "photos/view-") || len(d.like[2]) != 0 {
		t.Fatalf("a view: %+v, %v", view, err)
	} else if _, err := do(`{"action":"keep","file":"` + view.File + `"}`); err == nil {
		t.Fatal("a view is in the album")
	}
	if _, err := do(`{"action":"take","scene":"waving"}`); err != nil || len(d.like[3]) != 1 || !strings.Contains(d.like[3][0], filepath.Join("selfies", filepath.Base(second.File))) {
		t.Fatalf("the next goes by %v, %v", d.like[3], err)
	}
	for _, bad := range []string{`{"action":"show","file":"SOUL.md"}`, `{"action":"show","file":"photos/../SOUL.md"}`, `{"action":"keep","file":"../x/selfie-20261225-140302.jpg"}`, `{"action":"take","scene":"topless"}`, `{"action":"dance"}`} {
		if _, err := do(bad); err == nil {
			t.Errorf("%s works", bad)
		}
	}
	if l := env.life(t); len(l.Album) != 1 || l.Album[0].AtMs == 0 {
		t.Fatalf("the page shows %+v", l.Album)
	}
	if a, err := do(`{"action":"drop","file":"` + strings.Replace(second.File, "photos/", "selfies/", 1) + `"}`); err != nil || len(a.Album) != 0 {
		t.Fatalf("after taking it out: %+v, %v", a, err)
	}
	d.drawingFailed = errors.New("offline")
	if _, err := do(`{"action":"take","scene":"at sea"}`); err == nil {
		t.Fatal("a photo without a picture")
	}
}

func TestWithoutAPictureToolNobodyHearsOfPhotos(t *testing.T) {
	env, _ := newTripEnv(t, func(d *tripDriver) { d.cannotDraw = true })
	env.later(time.Minute)
	botWait(t, "it to look", func() bool {
		env.svc.bots.mu.Lock()
		defer env.svc.bots.mu.Unlock()
		return len(env.svc.bots.engine.draws) > 0
	})
	chat := env.chat(t)
	block, _ := env.svc.botTurnBlock(chat)
	if strings.Contains(block, botlife.PhotoPart) || env.svc.BotTakesPhotos(&chat) {
		t.Fatal("it is told about photos")
	}
	if _, err := env.svc.HandleBotPhoto(chat.ID, json.RawMessage(`{"action":"take","scene":"x"}`)); !errors.Is(err, errNoPhotos) {
		t.Fatalf("taking one: %v", err)
	}
}

func TestANewCharacterIsANewLook(t *testing.T) {
	env, _ := newTripEnv(t, nil)
	look := func() string {
		soul, _ := env.svc.bots.files.read(env.bot.ID, agentproto.BotFileSoul)
		return botlife.Look(soul)
	}
	to := func(shape string) {
		if _, err := env.svc.UpsertBot(t.Context(), agentproto.BotUpsertInput{ID: env.bot.ID, Avatar: &agentproto.BotAvatar{Shape: shape, Color: "teal"}}); err != nil {
			t.Fatal(err)
		}
	}
	to("owl")
	if look() != botlife.FirstLook("owl", "teal") {
		t.Fatalf("as an owl it looks like %q", look())
	}
	soul, _ := env.svc.bots.files.read(env.bot.ID, agentproto.BotFileSoul)
	_ = env.svc.bots.files.write(env.bot.ID, agentproto.BotFileSoul, botlife.WithLook(soul, "A tall heron."))
	to("cat")
	if look() != "A tall heron." {
		t.Fatalf("its own look is gone: %q", look())
	}
}
