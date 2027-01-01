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
	"kong/internal/citation"
	"kong/internal/ui/chat"
	"kong/internal/ui/kit"
)

// Pictures that were pasted into the words of a message show above them, not
// as the names of their files, and a click opens them.
func TestPicturesInAMessageShowAboveItsWords(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	inText := func(name string, w, hgt int, tint color.RGBA) string {
		t.Helper()
		img := image.NewRGBA(image.Rect(0, 0, w, hgt))
		for y := range hgt {
			for x := range w {
				img.SetRGBA(x, y, tint)
			}
		}
		path := filepath.Join(h.repoDir, name)
		f, err := os.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
		return citation.Serialize(citation.Citation{
			Version: citation.Version, Path: path, MediaKind: agentproto.MediaKindLocalImage, Name: name,
		})
	}
	wide := inText("wide.png", 1000, 250, color.RGBA{R: 90, G: 140, B: 200, A: 255})
	before := inText("before.png", 400, 300, color.RGBA{R: 200, G: 120, B: 90, A: 255})
	after := inText("after.png", 300, 400, color.RGBA{R: 90, G: 170, B: 120, A: 255})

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
	show := func(id, text string) {
		sv := a.chatCtrl().State.EnsureSessionView(sess.ID)
		sv.Items = []*chat.AgentRenderItem{{ID: id, TurnID: "t-" + id, Kind: "user", Completed: true, Status: "completed", Text: text}}
		sv.ContentSeq++
	}
	// tile waits for a picture to have the shape it was drawn with.
	tile := func(name string, role ui.AccessRole, w, h float32) ui.Rect {
		t.Helper()
		var seen []ui.Rect
		for range 200 {
			tt.Frame()
			seen = seen[:0]
			for _, info := range tt.AccessAll() {
				if info.Name == name && info.Role == role {
					if seen = append(seen, info.Bounds); w == 0 || info.Bounds.W == w && info.Bounds.H == h {
						return info.Bounds
					}
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("no %q of %.0f x %.0f, but %v", name, w, h, seen)
		return ui.Rect{}
	}
	saysNoFileName := func() {
		t.Helper()
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleText && strings.Contains(info.Name, ".png") {
				t.Fatalf("the message still says %q", info.Name)
			}
		}
	}
	preview := &a.media().ImagePreview
	opens := func(at ui.Rect, label, position string) {
		t.Helper()
		tt.ClickAt(ui.Point{X: at.X + at.W/2, Y: at.Y + at.H/2})
		tt.Frame()
		if !preview.Open || preview.Label != label {
			t.Fatalf("preview open %v shows %q, want %q", preview.Open, preview.Label, label)
		}
		if _, ok := tt.Find(position); position != "" && !ok {
			t.Fatalf("the preview is not at %s", position)
		}
		a.media().CloseImagePreview()
		tt.Frame()
	}

	show("one", wide+" there is no preview here")
	picture := tile("wide.png", ui.RoleButton, 320, 80)
	words, ok := tt.Find("there is no preview here")
	if !ok || words.Y < picture.Y+picture.H {
		t.Fatalf("the words at %v are not below the picture at %v", words, picture)
	}
	saysNoFileName()
	saveSnapshot(t, tt, "message-picture-one")
	opens(picture, "wide.png", "")

	show("two", "Compare "+before+" with "+after+" please")
	left, right := tile("before.png 1", ui.RoleButton, 156, 117), tile("after.png 2", ui.RoleButton, 156, 117)
	if left.Y != right.Y || left.X >= right.X {
		t.Fatalf("the pictures at %v and %v are not side by side", left, right)
	}
	mark := tile("after.png 2", ui.RoleLink, 0, 0)
	if mark.Y < right.Y+right.H {
		t.Fatalf("the mark at %v is not among the words below %v", mark, right)
	}
	saysNoFileName()
	saveSnapshot(t, tt, "message-picture-two")
	opens(mark, "after.png 2", "2 / 2")
	opens(left, "before.png 1", "1 / 2")
}
