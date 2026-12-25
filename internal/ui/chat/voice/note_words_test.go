package voice

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	clientvoice "kong/internal/client/voice"
	"kong/internal/mobilevoice"
)

type fakeEars struct {
	mobilevoice.Service
	words       string
	err         error
	unavailable bool
	refuses     string // a locale that is not supported
	asked       []string
	during      func(ctx context.Context)
}

func (f *fakeEars) SpeechAvailable() (mobilevoice.SpeechCapability, error) {
	return mobilevoice.SpeechCapability{Available: !f.unavailable}, nil
}
func (f *fakeEars) SpeechAuthorized() (bool, error) { return true, nil }
func (f *fakeEars) PrepareTranscription(_ context.Context, locale string) (string, error) {
	f.asked = append(f.asked, locale)
	if locale != "" && locale == f.refuses {
		return "", errors.New("unsupported")
	}
	if locale == "" {
		return "en-US", nil
	}
	return locale, nil
}
func (f *fakeEars) TranscribeFile(ctx context.Context, _, _ string, _ []string) (string, error) {
	if f.during != nil {
		f.during(ctx)
	}
	return f.words, f.err
}
func (f *fakeEars) Close() error { return nil }

type fakeRecorder struct{ clientvoice.Recorder }

func (fakeRecorder) Stop() (int64, error) { return 1500, nil }
func (fakeRecorder) Recording() bool      { return true }

// recorded is a chat whose audio note is about to be finished.
func recorded(t *testing.T, ears *fakeEars, locale *string, draft string) (*Controller, *fakeHost, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "note.wav")
	if err := os.WriteFile(path, []byte("RIFF"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := &fakeHost{writesDown: locale, drafts: map[string]DraftSnapshot{
		"b1": {BlockID: "b1", OwnerKey: "b1:s1", Text: draft, SelStart: len([]rune(draft)), SelEnd: len([]rune(draft))},
	}}
	c := New(h)
	c.DictationServiceFactory = func() (mobilevoice.Service, error) { return ears, nil }
	c.Dictation = DictationState{BlockID: "b1", outPath: path, Recorder: fakeRecorder{}}
	return c, h, path
}

func TestAnAudioNoteToABotIsAlsoWrittenDown(t *testing.T) {
	zh, system := "zh-CN", ""
	cases := []struct {
		name   string
		ears   fakeEars
		locale *string
		draft  string
		want   string // "" when only the recording goes out
	}{
		{"words", fakeEars{words: "I just got home."}, &system, "", "I just got home."},
		{"after what was typed", fakeEars{words: "到家了"}, &zh, "嗨，", "嗨，到家了"},
		{"locale the system lacks", fakeEars{words: "hello", refuses: zh}, &zh, "", "hello"},
		{"any other chat", fakeEars{words: "hello"}, nil, "", ""},
		{"no transcription here", fakeEars{words: "hello", unavailable: true}, &system, "", ""},
		{"it fails", fakeEars{err: errors.New("broken")}, &system, "", ""},
		{"nothing said", fakeEars{words: "  "}, &system, "", ""},
		{"the wrong language", fakeEars{words: ", , , ,"}, &system, "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, h, path := recorded(t, &tc.ears, tc.locale, tc.draft)
			c.FinishVoiceRecord("b1")
			if len(h.attached) != 1 || h.attached[0] != path {
				t.Fatalf("attached = %v", h.attached)
			}
			if _, err := os.Stat(path); err != nil {
				t.Fatal("the recording is gone:", err)
			}
			if c.BlocksSubmission("b1") || c.HasError("b1") {
				t.Fatalf("left in phase %q", c.DictationPhase("b1"))
			}
			got := ""
			if len(h.commits) == 1 {
				got = h.commits[0].Result.Text
			}
			if got != tc.want || len(h.commits) > 1 {
				t.Fatalf("draft = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestWritingDownANoteCanBeCancelled(t *testing.T) {
	system := ""
	ears := &fakeEars{words: "too late"}
	c, h, path := recorded(t, ears, &system, "")
	ears.during = func(ctx context.Context) {
		if c.DictationPhase("b1") != PhaseTranscribing || !c.BlocksSubmission("b1") {
			t.Errorf("phase = %q", c.DictationPhase("b1"))
		}
		c.CancelVoiceDictation("b1")
		if ctx.Err() == nil {
			t.Error("the transcription goes on")
		}
	}
	c.FinishVoiceRecord("b1")
	if len(h.commits) != 0 || c.IsDictating("b1") {
		t.Fatalf("commits = %v, phase %q", h.commits, c.DictationPhase("b1"))
	}
	if _, err := os.Stat(path); err != nil || len(h.attached) != 1 {
		t.Fatal("cancelling took the recording too:", err, h.attached)
	}
}
