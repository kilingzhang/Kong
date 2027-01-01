package main

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/chat"
	"kong/internal/ui/kit"
)

// The pictures of one message are previewed together: scrolling or the arrow
// keys move from the clicked one to the others.
func TestAgentMessageImagesPreviewTogether(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	for i, name := range []string{"first.png", "second.png", "third.png"} {
		img := image.NewRGBA(image.Rect(0, 0, 120, 80))
		for y := range 80 {
			for x := range 120 {
				img.SetRGBA(x, y, color.RGBA{R: uint8(60 * i), G: 120, B: 180, A: 255})
			}
		}
		f, err := os.Create(filepath.Join(h.repoDir, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	attached := []agentproto.MediaInput{
		{Kind: agentproto.MediaKindLocalImage, Path: filepath.Join(h.repoDir, "second.png")},
		{Kind: agentproto.MediaKindLocalImage, Path: filepath.Join(h.repoDir, "third.png")},
	}

	a := newApp()
	a.motion = int(kit.MotionOff)
	a.prefs.Interface.Language = "en"
	a.setTestAgentService(h.svc)
	proj, _, err := h.svc.AddProject("kong-repo", h.repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, snap, err := h.svc.CreateSession(proj.ID, "Pictures", "", "")
	if err != nil {
		t.Fatal(err)
	}
	a.chatCtrl().ApplyAgentIndex(snap)
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(sess.ID)
	tt.Frame()

	sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
	sv.Items = []*chat.AgentRenderItem{
		{ID: "u1", TurnID: "t1", Kind: "user", Completed: true, Status: "completed", Text: "Compare these.", Media: attached},
		{ID: "a1", TurnID: "t1", Kind: "assistant", Phase: "final_answer", Completed: true, Status: "completed",
			Text: "Light:\n\n![Light](first.png)\n\nDark:\n\n![Dark](second.png)\n\n- Phone\n\n  ![Phone](third.png)"},
	}
	sv.ContentSeq++

	click := func(name string) {
		t.Helper()
		var found ui.Rect
		for range 200 {
			tt.Frame()
			for _, info := range tt.AccessAll() {
				if info.Name == name && info.Bounds.W > 0 {
					found = info.Bounds
				}
			}
			if found.W > 0 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if found.W == 0 {
			t.Fatalf("no picture named %q: %v", name, tt.AccessAll())
		}
		tt.ClickAt(ui.Point{X: found.X + found.W/2, Y: found.Y + found.H/2})
		tt.Frame()
	}
	preview := &a.media().ImagePreview
	want := func(label, position string) {
		t.Helper()
		for range 200 {
			tt.Frame()
			if preview.Label == label {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if _, ok := tt.Find(position); !preview.Open || preview.Label != label || !ok {
			t.Fatalf("preview open %v shows %q, want %q at %s", preview.Open, preview.Label, label, position)
		}
	}
	scrollDown := func() {
		tt.Advance(time.Second)
		tt.Wheel(ui.Point{X: 20, Y: 300}, 0, 100, false, 0)
	}

	click("Dark")
	want("Dark", "2 / 3")
	saveSnapshot(t, tt, "agent-image-gallery")
	scrollDown()
	want("Phone", "3 / 3")
	tt.Key(0, ui.KeyUp)
	tt.Key(0, ui.KeyUp)
	want("Light", "1 / 3")
	a.media().CloseImagePreview()

	// A long document is drawn in parts; its pictures are still one set.
	doc := filepath.Join(h.repoDir, "long.md")
	body := "![Start](first.png)\n\n" + strings.Repeat("A paragraph of the report.\n\n", 3000) + "![End](third.png)\n"
	if err := os.WriteFile(doc, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	a.explorer().OpenFilePreviewFromBlock("u1", h.repoDir, kit.FilePreviewTarget{Path: doc})
	click("Start")
	want("Start", "1 / 2")
	tt.Key(0, ui.KeyDown)
	want("End", "2 / 2")
	a.media().CloseImagePreview()

	click("third.png")
	want("third.png", "2 / 2")
	tt.Key(0, ui.KeyUp)
	want("second.png", "1 / 2")
}
