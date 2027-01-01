package bots

import (
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"

	"github.com/egoist/mygo/ui"
)

func TestFeelingInWords(t *testing.T) {
	for text, want := range map[string]pixelart.BotMood{
		"Thank you so much, you're amazing": pixelart.BotShy, "哈哈 搞定": pixelart.BotHappy, "我爱你": pixelart.BotLoving,
		"This is stupid, shut up": pixelart.BotAngry, "Sorry, my mistake": pixelart.BotEmbarrassed, "😭": pixelart.BotCrying,
		"The deadline is today, hurry": pixelart.BotNervous, "Move it to Tuesday": pixelart.BotAtRest, "": pixelart.BotAtRest,
	} {
		if got, _ := feelingIn(text); got != want {
			t.Errorf("%q feels like %d, not %d", text, got, want)
		}
	}
}

func TestLifeFace(t *testing.T) {
	for _, x := range []struct {
		mood, awake string
		want        pixelart.BotMood
	}{
		{"loving", agentproto.BotAsleep, pixelart.BotSleeping},
		{"loving", agentproto.BotSleepy, pixelart.BotTired},
		{"loving", agentproto.BotTired, pixelart.BotLoving}, // a strong feeling shows over a little tiredness
		{"happy", agentproto.BotTired, pixelart.BotTired},
		{"cheerful", agentproto.BotTired, pixelart.BotTired},
		{"sad", agentproto.BotAwake, pixelart.BotWronged},
		{"cheerful", agentproto.BotAwake, pixelart.BotAtRest},
		{"", "", pixelart.BotAtRest},
	} {
		if got, _ := lifeFace(x.mood, x.awake); got != x.want {
			t.Errorf("%s and %s shows %d, not %d", x.mood, x.awake, got, x.want)
		}
	}
}

// A whole talk, as the face goes through it.
func TestFaceFollowsTheTalk(t *testing.T) {
	now := time.Date(2026, 12, 25, 15, 0, 0, 0, time.UTC)
	e := agentchat.BotEntry{BotView: bot("b1", "Assistant", primary)}
	st := &moodState{state: e.State, changedAt: now}
	n := kit.BotNow{Heard: kit.BotWords{ID: "u0", Text: "I love you"}}
	look := func(what string, after time.Duration, want pixelart.BotMood) {
		t.Helper()
		now = now.Add(after)
		st.follow(e, n, now)
		if got, _ := st.acts(e, n, now); got != want {
			t.Errorf("%s: it shows %d, not %d", what, got, want)
		}
	}
	look("an old message loads", 0, pixelart.BotAtRest)
	n.Typing = true
	look("the user writes", time.Second, pixelart.BotListening)
	n.Typing, n.Heard = false, kit.BotWords{ID: "u1", Text: "Thank you so much!"}
	e.State, n.Does = agentproto.BotStateWorking, kit.BotThinks
	look("praise", time.Second, pixelart.BotShy)
	look("then it thinks", heardFor, pixelart.BotThinking)
	n.Does = kit.BotWorks
	look("and works", time.Second, pixelart.BotWorking)
	n.Does, n.Said = kit.BotWrites, kit.BotWords{ID: "a1", Text: "Oops, my bad"}
	look("it says sorry", time.Second, pixelart.BotEmbarrassed)
	n.Said.Text = "Moved it to Tuesday, and told them"
	look("and goes on", saidFor, pixelart.BotSpeaking)
	e.State, n.Does = agentproto.BotStateQuiet, kit.BotIdle
	look("a good end", time.Second, pixelart.BotDone)
	look("then it rests", pixelart.BotDoneFor, pixelart.BotAtRest)
	look("and settles in", settlesAfter, pixelart.BotRelaxed)

	e.State, n.Does = agentproto.BotStateWorking, kit.BotThinks
	look("again", time.Second, pixelart.BotThinking)
	e.State, n.Does, n.Said.Text = agentproto.BotStateQuiet, kit.BotIdle, "Good night, sleep well"
	look("an end that lingers", time.Second, pixelart.BotTired)
	look("for as long as nothing happens", time.Hour, pixelart.BotTired)
	e.Mood, e.Awake = "sad", agentproto.BotAwake
	look("how it is comes before the words", 0, pixelart.BotWronged)

	e.State, n.Does = agentproto.BotStateWorking, kit.BotThinks
	look("it works while low", time.Second, pixelart.BotThinking)
	e.State, n.Does, n.Said.Text = agentproto.BotStateQuiet, kit.BotIdle, "It is on Tuesday."
	look("no jump while low", time.Second, pixelart.BotWronged)
	e.State, n.Does = agentproto.BotStateWorking, kit.BotThinks
	look("once more", time.Second, pixelart.BotThinking)
	e.State, n.Does, n.Failed = agentproto.BotStateQuiet, kit.BotIdle, true
	look("a turn that broke off", time.Second, pixelart.BotEmbarrassed)
	e.AttentionCount, e.State = 1, agentproto.BotStateNeedsYou
	look("it needs the user", time.Second, pixelart.BotNeedsYou)
	e.Offline = true
	look("its computer is off", time.Second, pixelart.BotAsleep)
}

// Nothing moves any more a while after something happened, until the next
// time.
func TestFaceComesToRest(t *testing.T) {
	app := newFakeApp(bot("b1", "Assistant", primary))
	ctl := New(app)
	var face kit.BotFace
	start := time.Date(2026, 12, 25, 15, 0, 0, 0, time.UTC)
	tt := ui.NewTesterWith(func() {
		ctl.ShowFace(func() agentchat.BotEntry { return app.bots.All()[0] }, func(f kit.BotFace) { face = f })
	}, 60, 60, ui.TesterOptions{Now: start})
	tt.Frame()
	if want := start.Add(movesFor); !face.RestAt.Equal(want) {
		t.Fatalf("it rests at %v, not %v", face.RestAt, want)
	}
	tt.Advance(settlesAfter + time.Second)
	if face.Mood != pixelart.BotRelaxed || !face.RestAt.Equal(start.Add(movesFor)) {
		t.Errorf("settling in sets it moving: mood %d until %v", face.Mood, face.RestAt)
	}
	app.now.Typing = true
	tt.Frame()
	if face.Mood != pixelart.BotListening || face.RestAt.Before(tt.Now()) {
		t.Errorf("writing does not wake it: mood %d until %v", face.Mood, face.RestAt)
	}
}
