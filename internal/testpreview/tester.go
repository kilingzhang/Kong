package testpreview

import (
	"fmt"
	"image"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// Tester retains MyGo's assertions and input validation, publishing a checkpoint
// after each wrapped operation. Image and other read-only queries are promoted.
// For additional MyGo mutators, call Show after the promoted operation.
type Tester struct {
	*ui.Tester
	t     testing.TB
	frame frame
	sink  func(*image.RGBA, frame, time.Duration) error
	live  bool
}

// NewTester displays the initial frame by default on macOS desktop runs. CI and
// other platforms keep the ordinary in-memory test path.
func NewTester(t testing.TB, view func(*ui.Context), width, height int) *Tester {
	t.Helper()
	ci := strings.ToLower(os.Getenv("CI"))
	tt := &Tester{Tester: ui.NewTester(view, width, height), t: t, frame: frame{Name: t.Name()}, sink: publish,
		live: runtime.GOOS == "darwin" && (ci == "" || ci == "0" || ci == "false")}
	tt.Show("Start test")
	t.Cleanup(func() {
		if t.Failed() {
			tt.Show("Test failed")
		} else {
			tt.Show("Test passed")
		}
	})
	return tt
}

// Show publishes the actual current image, without rebuilding or advancing time.
func (t *Tester) Show(action string) { t.show(action, 100*time.Millisecond) }

func (t *Tester) show(action string, hold time.Duration) {
	t.t.Helper()
	t.frame.Action = action
	if !t.live {
		return
	}
	if err := t.sink(t.Image(), t.frame, hold); err != nil {
		t.t.Fatalf("%v", err)
	}
}

// Advance samples the same virtual-time interval at 60 Hz. Wall-clock pacing is
// only for viewing; it never supplies time to MyGo or changes the target time.
func (t *Tester) Advance(d time.Duration) {
	if !t.live || d <= 0 {
		t.Tester.Advance(d)
		return
	}
	for remaining := d; remaining > 0; {
		step := min(remaining, time.Second/60)
		t.Tester.Advance(step)
		t.show("Animation", step)
		remaining -= step
	}
}

func (t *Tester) Frame()                   { t.Tester.Frame(); t.Show("Update frame") }
func (t *Tester) Click(label string) error { return t.ClickWith(0, label) }
func (t *Tester) ClickWith(mods ui.Modifiers, label string) error {
	// Retain MyGo's target visibility and occlusion checks. The preview marker
	// identifies a requested target; it does not inject another input event.
	if r, ok := t.Find(label); ok {
		t.frame.X, t.frame.Y, t.frame.Pointer = r.X+r.W/2, r.Y+r.H/2, true
	}
	err := t.Tester.ClickWith(mods, label)
	if err == nil {
		t.Show("Click: " + label)
	}
	return err
}
func (t *Tester) ClickAt(x, y float32) {
	t.frame.X, t.frame.Y, t.frame.Pointer = x, y, true
	t.Tester.ClickAt(x, y)
	t.Show("Click")
}
func (t *Tester) Press(x, y float32) {
	t.frame.X, t.frame.Y, t.frame.Pointer, t.frame.Pressed = x, y, true, true
	t.Tester.Press(x, y)
	t.Show("Press")
}
func (t *Tester) Move(x, y float32) {
	t.frame.X, t.frame.Y, t.frame.Pointer = x, y, true
	t.Tester.Move(x, y)
	t.show("Move", time.Second/60)
}
func (t *Tester) Release(x, y float32) {
	t.frame.X, t.frame.Y, t.frame.Pointer, t.frame.Pressed = x, y, true, false
	t.Tester.Release(x, y)
	t.Show("Release")
}
func (t *Tester) Key(mods ui.Modifiers, key ui.Key) {
	t.Tester.Key(mods, key)
	t.Show(fmt.Sprintf("Key: %v", key))
}
func (t *Tester) Type(text string)            { t.Tester.Type(text); t.Show("Type text") }
func (t *Tester) Scroll(x, y, dx, dy float32) { t.Tester.Scroll(x, y, dx, dy); t.Show("Scroll") }
func (t *Tester) SetSize(w, h int) {
	t.Tester.SetSize(w, h)
	t.Show(fmt.Sprintf("Size: %d × %d", w, h))
}
func (t *Tester) SetScale(scale float32) { t.Tester.SetScale(scale); t.Show("Display scale") }
func (t *Tester) SetDark(dark bool)      { t.Tester.SetDark(dark); t.Show("Switch theme") }
func (t *Tester) SetWindowActive(active bool) {
	t.Tester.SetWindowActive(active)
	t.Show("Window active state")
}
func (t *Tester) SetTitleBar(bar ui.TitleBar) { t.Tester.SetTitleBar(bar); t.Show("Title bar") }
func (t *Tester) SetPreferences(p ui.Preferences) {
	t.Tester.SetPreferences(p)
	t.Show("System preferences")
}
func (t *Tester) SetVibrancy(v bool) { t.Tester.SetVibrancy(v); t.Show("Material state") }
func (t *Tester) SetFocused(v bool)  { t.Tester.SetFocused(v); t.Show("Focus state") }
