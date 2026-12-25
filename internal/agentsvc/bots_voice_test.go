//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botvoice"
)

// voices stands in for the voice of the computer.
type voices struct {
	mu    sync.Mutex
	words []string
	err   error
}

func (v *voices) record(_ context.Context, words string) (botvoice.Recording, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.words = append(v.words, words)
	return botvoice.Recording{Data: []byte("sound"), Ext: ".m4a", DurationMs: 1200, Levels: []int{10, 100}}, v.err
}

func (v *voices) said() []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return slices.Clone(v.words)
}

func newVoiceEnv(t *testing.T, when, answer string) (*botEnv, *voices, *talkingDriver) {
	t.Helper()
	env, d := newTalkEnv(t, answer, "NO")
	v := &voices{}
	env.svc.bots.record = v.record
	if when != "" {
		if _, err := env.svc.UpsertBot(t.Context(), agentproto.BotUpsertInput{ID: env.bot.ID, Voice: &when}); err != nil {
			t.Fatal(err)
		}
	}
	return env, v, d
}

// talks sends a message, by voice or in writing, and waits until the bot has
// answered with reply and is done with everything beside it.
func (e *botEnv) talks(t *testing.T, text string, voice bool, reply string) {
	t.Helper()
	opts := agentproto.TurnOptions{ClientMessageID: "m-" + text}
	if voice {
		opts.Media = []agentproto.MediaInput{{Kind: agentproto.MediaKindLocalAudio, Path: "/tmp/voice-1-1.wav", Name: "voice-1-1.wav"}}
	}
	e.driver.push(botTurnStep{reply: reply})
	done := e.untilDone(t)
	if _, err := e.svc.StartTurnWithClientMessageID(t.Context(), e.bot.ChatSessionID, text, opts); err != nil {
		t.Fatal(err)
	}
	done(reply)
}

// untilDone returns what waits for one more turn and everything beside it.
func (e *botEnv) untilDone(t *testing.T) func(reply string) {
	t.Helper()
	working := func() int {
		e.svc.bots.wg.mu.Lock()
		defer e.svc.bots.wg.mu.Unlock()
		return e.svc.bots.wg.n
	}
	e.lifeRests(t)
	n, usual := len(e.driver.allPrompts()), working()
	return func(reply string) {
		t.Helper()
		e.waitPrompts(t, n+1)
		botWait(t, "the reply to be noted", func() bool { return e.view(t, e.bot.ID).LatestText == firstLine(reply) })
		e.lifeRests(t)
		botWait(t, "the work beside the turn", func() bool { return working() <= usual })
	}
}

func TestTheFourVoiceSettings(t *testing.T) {
	const casual, code, list = "Night! Sleep well 🌙", "Try this:\n```\ngo test\n```", "Two things:\n- milk\n- bread"
	for _, tc := range []struct {
		when, fits string
		voice      bool
		reply      string
		want       string
	}{
		{"", "VOICE", false, casual, ""},
		{"", "VOICE", true, casual, "Night! Sleep well"},
		{"inbound", "VOICE", true, code, ""},
		{"off", "VOICE", true, casual, ""},
		{"always", "TEXT", false, casual, "Night! Sleep well"},
		{"always", "VOICE", false, code, ""},
		{"always", "VOICE", true, list, ""},
		{"smart", "VOICE", false, casual, "Night! Sleep well"},
		{"smart", "TEXT", false, casual, ""},
		{"smart", "TEXT", true, casual, "Night! Sleep well"},
		{"smart", "VOICE", false, list, ""},
	} {
		env, v, _ := newVoiceEnv(t, tc.when, tc.fits)
		env.talks(t, "hello", tc.voice, tc.reply)
		if got := strings.Join(v.said(), "|"); got != tc.want {
			t.Errorf("%q, by voice %v, %q: it said %q", tc.when, tc.voice, tc.reply, got)
		}
		events := env.events(agentproto.BotEventVoice)
		if tc.want == "" {
			if len(events) != 0 {
				t.Errorf("%q: %d recordings in the chat", tc.when, len(events))
			}
			continue
		}
		if len(events) != 1 || events[0].TargetTurnID == "" || events[0].Bot.Text != tc.reply {
			t.Errorf("%q: %+v", tc.when, events)
			continue
		}
		got := events[0].Bot.Voice
		if data, ok := env.svc.bots.files.read(env.bot.ID, got.File); !ok || data != "sound" || got.DurationMs != 1200 || !strings.HasSuffix(got.Path, ".m4a") || got.Words != "" {
			t.Errorf("%q: the recording is %+v", tc.when, got)
		}
	}
}

func TestAVoiceMessageCountsOnce(t *testing.T) {
	env, v, _ := newVoiceEnv(t, "", "TEXT")
	env.talks(t, "by voice", true, "I hear you.")
	env.talks(t, "in writing", false, "And I read you.")
	if got := v.said(); !slices.Equal(got, []string{"I hear you."}) {
		t.Fatalf("it said %q", got)
	}
	song := []agentproto.MediaInput{{Kind: agentproto.MediaKindLocalAudio, Path: "/music/song.mp3"}}
	if agentproto.HasVoiceNote(song) || !agentproto.HasVoiceNote([]agentproto.MediaInput{{Kind: agentproto.MediaKindLocalAudio, Path: `C:\a\voice-2-1.wav`}}) {
		t.Fatal("told a voice message from a song wrongly")
	}
}

// A voice that fails leaves the text as it is.
func TestAVoiceThatFails(t *testing.T) {
	env, v, _ := newVoiceEnv(t, "always", "TEXT")
	v.err = errors.New("no voice for that")
	env.talks(t, "hi", false, "Hello there.")
	if n := len(env.events(agentproto.BotEventVoice)); n != 0 || len(v.said()) != 1 {
		t.Fatalf("%d recordings after %d tries", n, len(v.said()))
	}
}

func TestBotVoiceTool(t *testing.T) {
	env, v, _ := newVoiceEnv(t, "always", "TEXT")
	chat := env.chat(t)
	call := func(args string) (map[string]any, error) {
		raw, err := env.svc.HandleBotVoice(t.Context(), chat.ID, json.RawMessage(args))
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return out, err
	}
	// What it says with the tool is not read out again after the turn.
	env.driver.push(botTurnStep{reply: "There you go.", during: func(string) {
		out, err := call(`{"action":"say","text":"Good night, sleep **tight** 🌙"}`)
		if err != nil || out["words"] != "Good night, sleep **tight** 🌙" || out["duration_ms"] != 1200.0 || !strings.HasPrefix(out["file"].(string), "voice/voice-") {
			t.Errorf("say: %v %v", out, err)
		}
	}})
	done := env.untilDone(t)
	if _, err := env.svc.StartTurnWithClientMessageID(t.Context(), chat.ID, "say good night", agentproto.TurnOptions{ClientMessageID: "a"}); err != nil {
		t.Fatal(err)
	}
	done("There you go.")
	if got := v.said(); !slices.Equal(got, []string{"Good night, sleep tight"}) {
		t.Fatalf("it said %q", got)
	}
	env.talks(t, "and now", false, "Still here.")
	if got := v.said(); len(got) != 2 {
		t.Fatalf("the next reply was not read out: %q", got)
	}
	for _, args := range []string{"{\"action\":\"say\",\"text\":\"```\\nx\\n```\"}", `{"action":"say"}`, `{"action":"when","when":"loud"}`, `{"action":"sing"}`} {
		if _, err := call(args); err == nil {
			t.Errorf("%s went through", args)
		}
	}
	if _, err := call(`{"action":"when","when":"off"}`); err != nil {
		t.Fatal(err)
	}
	if b, _ := env.svc.Bot(env.bot.ID); b.Speaks() != agentproto.BotVoiceOff {
		t.Fatalf("it speaks %s", b.Speaks())
	}
	block, _ := env.svc.botTurnBlock(chat)
	mustContain(t, "the block", block, "Your voice:", "switched your spoken replies off")
	if !env.svc.BotSpeaks(&chat) || env.svc.BotSpeaks(&env.work) {
		t.Fatal("the tool is in the wrong chats")
	}

	// Without a voice there is no word of it.
	env.svc.bots.record = nil
	block, _ = env.svc.botTurnBlock(chat)
	if strings.Contains(block, "Your voice:") || env.svc.BotSpeaks(&chat) {
		t.Fatal("a computer without a voice speaks")
	}
	if _, err := call(`{"action":"say","text":"hi"}`); !errors.Is(err, botvoice.ErrNoVoice) {
		t.Fatal(err)
	}
}

func TestOldRecordingsGo(t *testing.T) {
	env, _, _ := newVoiceEnv(t, "", "")
	for i := range maxBotVoicesKept + 3 {
		name := "voice/voice-20250101-" + strings.Repeat("0", 6-len(itoa(i))) + itoa(i) + ".m4a"
		if err := env.svc.bots.files.write(env.bot.ID, name, "x"); err != nil {
			t.Fatal(err)
		}
	}
	if err := env.svc.bots.files.write(env.bot.ID, "voice/mine.txt", "x"); err != nil {
		t.Fatal(err)
	}
	got, err := env.svc.recordBot(env.bot.ID, "hi")
	if err != nil {
		t.Fatal(err)
	}
	f := env.svc.bots.files
	if f.has(env.bot.ID, "voice/voice-20250101-000003.m4a") || !f.has(env.bot.ID, "voice/voice-20250101-000004.m4a") || !f.has(env.bot.ID, "voice/mine.txt") || !f.has(env.bot.ID, got.File) {
		t.Fatal("the wrong ones went")
	}
	again, _ := env.svc.recordBot(env.bot.ID, "hi")
	if again.File == got.File {
		t.Fatal("two in one second are one file")
	}
}

func itoa(i int) string { b, _ := json.Marshal(i); return string(b) }
