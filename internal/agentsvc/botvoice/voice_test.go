package botvoice

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
)

func TestWhenABotSpeaks(t *testing.T) {
	for _, tc := range []struct {
		when       string
		voice      bool
		speak, ask bool
	}{
		{agentproto.BotVoiceOff, false, false, false}, {agentproto.BotVoiceOff, true, false, false},
		{agentproto.BotVoiceInbound, false, false, false}, {agentproto.BotVoiceInbound, true, true, false},
		{agentproto.BotVoiceAlways, false, true, false}, {agentproto.BotVoiceAlways, true, true, false},
		{agentproto.BotVoiceSmart, false, false, true}, {agentproto.BotVoiceSmart, true, true, false},
	} {
		if speak, ask := Wants(tc.when, tc.voice); speak != tc.speak || ask != tc.ask {
			t.Errorf("%q, answering voice %v: speak %v, ask %v", tc.when, tc.voice, speak, ask)
		}
	}
}

func TestWhatIsReadAloud(t *testing.T) {
	for in, want := range map[string]string{
		"Done, all green 🎉":                           "Done, all green",
		"It is in `mail.txt`, have a **look**.":       "It is in mail.txt, have a look.",
		"See [the plan](https://x.dev/plan).":         "See the plan.",
		"部署好了，全绿 ✨\n\n去吃饭吧。":                          "部署好了，全绿\n去吃饭吧。",
		"![](photos/a.jpg) Look at this":              "Look at this",
		"It took 3.5 seconds - not bad":               "It took 3.5 seconds - not bad",
		"Tea and/or coffee?":                          "Tea and/or coffee?",
		"Ha! 2. no way":                               "Ha! 2. no way",
		"> you said so\nI know":                       "you said so\nI know",
		"The function is `retry`, it never gives up.": "The function is retry, it never gives up.",
	} {
		if got, ok := Words(in); !ok || got != want {
			t.Errorf("%q: %q %v, want %q", in, got, ok, want)
		}
	}
	for name, in := range map[string]string{
		"code":            "Try this:\n```go\nx := 1\n```",
		"tilde code":      "Try this:\n~~~\nx\n~~~",
		"a list":          "Two things:\n- milk\n- bread",
		"a numbered list": "Do this:\n1. open it\n2. close it",
		"a list in zh":    "两件事：\n1) 牛奶\n2) 面包",
		"bullets":         "Two:\n• a\n• b",
		"a table":         "| a | b |\n|---|---|\n| 1 | 2 |",
		"a heading":       "## Result\nIt works",
		"a command":       "Run `git push --force` now",
		"a call":          "Use `foo(x)` here",
		"an address":      "Look at https://example.com/a",
		"a path":          "It is in /Users/me/a/b.txt",
		"a Windows path":  `It is in C:\work\b.txt`,
		"only a face":     "😂",
		"nothing":         "  ",
		"a long one":      strings.Repeat("And then some. ", 100),
	} {
		if got, ok := Words(in); ok {
			t.Errorf("%s was read aloud: %q", name, got)
		}
	}
}

func TestWhetherItFits(t *testing.T) {
	if p := FitPrompt("Mia", "Good night!", "User: night"); !strings.Contains(p, `Mia says: "Good night!"`) || !strings.Contains(p, "User: night") {
		t.Fatal(p)
	}
	if FitPrompt("Mia", strings.Repeat("a", maxFits+1), "") != "" {
		t.Fatal("asked about a long one")
	}
	for in, want := range map[string]bool{"VOICE": true, " **voice**": true, "TEXT": false, "": false, "It is VOICE": false} {
		if Fits(in) != want {
			t.Errorf("%q: %v", in, !want)
		}
	}
	for _, when := range []string{agentproto.BotVoiceOff, agentproto.BotVoiceInbound, agentproto.BotVoiceAlways, agentproto.BotVoiceSmart} {
		if !strings.HasPrefix(HowTo(when), "Your voice:\nYou have one. ") || strings.Contains(HowTo(when), "one.  So") {
			t.Errorf("%q: %s", when, HowTo(when))
		}
	}
}

func TestLanguage(t *testing.T) {
	for in, want := range map[string]string{
		"Hey, the build is done.":        "en",
		"部署好了，Kong 也 update 了":           "zh",
		"もう寝る時間だよ":                       "ja",
		"잘 자요":                           "ko",
		"Спокойной ночи":                 "ru",
		"Gute Nacht, ich bin auch müde.": "de",
		"Bonne nuit, je suis fatigué.":   "fr",
		"Buenas noches, ya está todo.":   "es",
		"42":                             "",
		"Kong":                           "",
	} {
		if got := Language(in); got != want {
			t.Errorf("%q is %q, want %q", in, got, want)
		}
	}
}

func TestMacVoice(t *testing.T) {
	list := "Bahh                en_US    # Hello!\n" +
		"Eddy (Chinese (China mainland)) zh_CN    # hi\n" +
		"Meijia              zh_TW    # hi\n" +
		"Tingting (Chinese (China mainland)) zh_CN    # hi\n" +
		"Samantha (English (US)) en_US    # Hello!\n" +
		"Daniel              en_GB    # Hello!\n" +
		"Ava (Premium)       en_US    # Hello!\n" +
		"Majed               ar_001   # hi\n"
	for lang, want := range map[string]string{"zh": "Tingting (Chinese (China mainland))", "en": "Ava (Premium)", "ar": "Majed", "ko": ""} {
		if got := macVoice(list, lang); got != want {
			t.Errorf("%s: %q, want %q", lang, got, want)
		}
	}
}

func TestMeasure(t *testing.T) {
	for _, in := range [][]byte{nil, []byte("RIFF"), []byte("RIFF0000WAVEfmt "), append([]byte("RIFF0000WAVEfmt \x10\x00\x00\x00\x01\x00\x01\x00\x22\x56\x00\x00\x44\xac\x00\x00\x02\x00\x10\x00data\x08\x00\x00\x00"), make([]byte, 8)...)} {
		if _, err := measure(in); err == nil {
			t.Errorf("%d bytes were a recording", len(in))
		}
	}
}

// The voice of this Mac reads both languages, without a sound.
func TestRecordOnAMac(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("needs a Mac")
	}
	for _, words := range []string{"Done. All green.", "部署好了，全绿。"} {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		rec, err := Record(ctx, words)
		cancel()
		if err != nil {
			t.Fatal(words, err)
		}
		if rec.Ext != ".m4a" || rec.DurationMs < 700 || rec.DurationMs > 8000 || len(rec.Levels) != Bars || len(rec.Data) > 80_000 || string(rec.Data[4:8]) != "ftyp" {
			t.Fatalf("%q: %s, %d ms, %d levels, %d bytes", words, rec.Ext, rec.DurationMs, len(rec.Levels), len(rec.Data))
		}
	}
}
