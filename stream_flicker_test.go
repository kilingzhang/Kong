package main

import (
	"image"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/genui"
	chat "kong/internal/ui/chat"
)

// goneAgain counts, for each frame, the pixels that already showed what they
// show in the last one and stopped: a reply coming in only ever adds to what
// is on screen.
func goneAgain(frames [][]byte) []int {
	last := frames[len(frames)-1]
	near := func(a, b byte) bool { d := int(a) - int(b); return d < 30 && d > -30 }
	there := make([]bool, len(last))
	gone := make([]int, len(frames))
	for f, frame := range frames {
		for i, v := range frame {
			if near(last[i], last[0]) {
				continue // the background
			}
			ok := near(v, last[i])
			if there[i] && !ok {
				gone[f]++
			}
			there[i] = ok
		}
	}
	return gone
}

// A reply comes in, stops for a while, goes on and ends without any of it
// going away, fading once more or moving in between.
func TestRepliesComeInWithoutFlickering(t *testing.T) {
	for name, doc := range map[string]string{
		"links": "I changed [the readme](README.md:3), then looked at `README.md` and at README.md itself, and kept `other_thing` as it was, which is **how the line** goes on.",
		"list":  "Steps to take:\n- first item here\n- second **bold** item\n\nThen in order:\n1. one thing\n2. another thing\n\nThe end.",
		"table": "A table:\n\n| Name | Value |\n|---|---|\n| alpha | 1 |\n| beta, which is longer | 22 |\n\nText after it.",
		"card":  "A block:\n\n```kong-ui\n<Card title=\"Sale\">\n  <Metric label=\"Sold\" value=\"10\" />\n</Card>\n```\n\nText after the block.",
		"visual": "Text before the card, on screen for some time already.\n\n" + genui.EntityStart + genui.EntityKindVisualize + genui.EntitySep +
			`{"path":"/nowhere/a.html","title":"A picture"}` + genui.EntityEnd + "\n\nText after the card.",
	} {
		t.Run(name, func(t *testing.T) {
			h := newAgentTestHarness(t, nil)
			if err := os.WriteFile(filepath.Join(h.repoDir, "README.md"), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			a := newApp()
			a.prefs.Interface.Language = "en"
			a.motion = 0
			a.prefs.Interface.StreamRevealEffect = "soft_edge"
			a.setTestAgentService(h.svc)
			proj, _, err := h.svc.AddProject("Flicker", h.repoDir)
			if err != nil {
				t.Fatal(err)
			}
			s, snap, err := h.svc.CreateSession(proj.ID, name, "", "")
			if err != nil {
				t.Fatal(err)
			}
			a.chatCtrl().ApplyAgentIndex(snap)
			area := image.Rect(300, 60, 1000, 640)
			var frames [][]byte
			on := false
			var tt *ui.Tester
			grab := func() {
				if !on {
					return
				}
				img := tt.Image()
				g := make([]byte, 0, area.Dx()*area.Dy())
				for y := area.Min.Y; y < area.Max.Y; y++ {
					for x := area.Min.X; x < area.Max.X; x++ {
						i := img.PixOffset(x, y)
						g = append(g, byte((int(img.Pix[i])*3+int(img.Pix[i+1])*6+int(img.Pix[i+2]))/10))
					}
				}
				if n := len(frames); n == 0 || string(frames[n-1]) != string(g) {
					frames = append(frames, g)
				}
			}
			// Each build sees the frame before it, those a settled test skips
			// too.
			tt = ui.NewTester(func(c *ui.Context) { grab(); a.view(c) }, 1000, 900)
			a.chatCtrl().BindActivePaneToSession(s.ID)
			sv := a.chatCtrl().State.EnsureSessionView(s.ID)
			sv.Hydration.Hydrated = true
			live := &chat.AgentRenderItem{ID: "a", TurnID: "t1", Kind: "assistant", Status: "running", Phase: "final_answer"}
			for _, it := range []*chat.AgentRenderItem{{ID: "u", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Go"}, live} {
				sv.Items = append(sv.Items, it)
				sv.IndexRenderItem(it)
			}
			sv.Status, sv.ActiveTurnID = "running", "t1"
			runes := []rune(doc)
			play := func(d time.Duration) {
				sv.ContentSeq++
				tt.Frame()
				for ; d > 0; d -= 16 * time.Millisecond {
					tt.Advance(16 * time.Millisecond)
				}
			}
			for i := 0; i < len(runes); i += 37 {
				live.Text = string(runes[:min(len(runes), i+37)])
				play(700 * time.Millisecond)
				on = true // the first words take the place of the working row
			}
			live.Status, live.Completed = "completed", true
			sv.Status, sv.ActiveTurnID = "idle", ""
			play(900 * time.Millisecond)
			grab()
			for f, n := range goneAgain(frames) {
				if n > 80 {
					t.Errorf("frame %d of %d: %d pixels of the reply went away again", f, len(frames), n)
				}
			}
		})
	}
}
