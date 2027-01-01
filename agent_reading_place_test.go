package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
)

// What is read stays at the top of the chat as the chat gets narrower or wider,
// also in the middle of a long answer, whose lines break elsewhere then.
func TestAgentChatKeepsWhatIsReadAsItsWidthChanges(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(kit.MotionOff)
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("Reading-Place", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Reading Place", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	tt.Resize(1400, 780)
	tt.SetPreferences(ui.Preferences{ReduceMotion: true, TextScale: 1})
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	sv, pv := seedLongScrollSession(t, a, sess.ID, h.repoDir, 6)
	for i, it := range sv.Items {
		if it.Kind != "assistant" {
			continue
		}
		var parts []string
		for n := range 12 {
			parts = append(parts, fmt.Sprintf("Turn %02d part %02d. ", i/4, n)+strings.Repeat("Many words that break into other lines as the chat gets narrower. ", 7))
		}
		it.Text = strings.Join(parts, "\n\n")
	}
	sv.ContentSeq++
	tt.Frame()
	// top is the paragraph at the top of the chat, and where it starts.
	top := func() (string, float32) {
		t.Helper()
		best, name := float32(780), ""
		for _, info := range tt.AccessAll() {
			if b := info.Bounds; b.X > 200 && b.Y+b.H > 100 && b.Y < best && strings.HasPrefix(info.Name, "Turn ") {
				best, name = b.Y, info.Name[:len("Turn 00 part 00")]
			}
		}
		return name, best
	}
	for _, at := range []float32{.3, .5, .8} {
		tt.Resize(1400, 780)
		tt.Frame()
		pv.Scroll.ScrollTo(0, pv.Scroll.MaxY()*at)
		for range 3 {
			tt.Frame()
		}
		read, y := top()
		if read == "" {
			t.Fatalf("no answer shows at %v of the chat", at)
		}
		for _, width := range []float32{1200, 1000, 800, 1000, 1200, 1400} {
			tt.Resize(width, 780)
			tt.Frame()
			tt.Frame()
			if got, _ := top(); got != read {
				t.Errorf("at %v of the chat, %v wide: %q is at the top, want %q", at, width, got, read)
			}
		}
		if _, back := top(); kit.AbsF(back-y) > 2 {
			t.Errorf("at %v of the chat: back at its width, %q is at %v, want %v", at, read, back, y)
		}
	}
}
