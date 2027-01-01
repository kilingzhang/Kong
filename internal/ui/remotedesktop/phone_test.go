package remotedesktop

import (
	"bytes"
	"encoding/json"
	"image"
	"image/jpeg"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/testrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

// pumpHost hands what comes from the computer to the test's own goroutine, as
// the app hands it to its UI thread.
type pumpHost struct {
	*fakeHost
	news chan func()
}

func (h *pumpHost) PostHubUIUpdate(fn func()) { h.news <- fn }

// phoneScene is a phone that controls a computer with three apps open.
type phoneScene struct {
	t  *testing.T
	r  *Controller
	h  *pumpHost
	st *remoteDesktopState
	tt *ui.Tester

	mu      sync.Mutex
	calls   []testrpc.Request
	answers map[string]any
	sent    <-chan map[string]any
	events  []kongproto.RemoteHostInputEvent // sent, and not looked at yet
}

func newPhoneScene(t *testing.T, w, h float32, inApp bool) *phoneScene {
	t.Helper()
	_, base := newTestController(t)
	base.desktop, base.phone, base.chatBehind = false, true, true
	s := &phoneScene{t: t, h: &pumpHost{fakeHost: base, news: make(chan func(), 256)}, answers: map[string]any{}}
	s.r = New(s.h)
	client, stream, sent := dialMockStreamSessionWithRPC(t, func(req testrpc.Request) (any, *kongproto.APIError) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.calls = append(s.calls, req)
		if out, ok := s.answers[req.Method]; ok {
			if e, bad := out.(*kongproto.APIError); bad {
				return nil, e
			}
			return out, nil
		}
		return nil, kongproto.NewAPIError(kongproto.ErrCodeMethodNotFound, 404, "unknown")
	})
	s.sent = sent
	st := s.r.remoteDesktopState()
	s.st = st
	st.open, st.gen, st.label = true, 1, "Mac Studio"
	st.client, st.stream = client, stream
	st.phase, st.sessionID, st.leaseID = remoteDesktopStreaming, "s", "l"
	st.status.RemoteDesktopControl, st.status.AccessibilityReady, st.status.Platform = true, true, "darwin"
	st.softKB.modifiers, st.softKB.modLocked = map[string]bool{}, map[string]bool{}
	st.displays = []kongproto.RemoteHostDisplay{{ID: 1, Name: "Studio", Width: 1440, Height: 810, IsMain: true}}
	win := func(id uint32, pid int, app, title string) kongproto.RemoteHostWindow {
		return kongproto.RemoteHostWindow{ID: id, PID: pid, AppName: app, BundleID: "app." + strings.ToLower(app), Title: title, X: 60, Y: 200, Width: 700, Height: 450, IsOnScreen: true}
	}
	st.windows = []kongproto.RemoteHostWindow{
		win(11, 1, "Terminal", "website"), win(12, 1, "Terminal", "api logs"), win(13, 1, "Terminal", "server"),
		win(21, 2, "Kong", "Kong"), win(31, 3, "Safari", "Docs"),
	}
	st.appLib.appsLoaded = true
	st.phone.appsFrom = client
	if inApp {
		st.appLib.viewMode = rdViewModeApp
		st.appLib.activeAppWindow = &st.windows[0]
		st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 9}
		st.decoder.jpeg = makeMockRemoteMacScreen(270, 476)
		st.decoder.frameW, st.decoder.frameH = 1080, 1902
	} else {
		st.appLib.viewMode = rdViewModeDesktop
		st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: 1}
		st.decoder.jpeg = makeMockRemoteMacScreen(720, 405)
		st.decoder.frameW, st.decoder.frameH = 2880, 1620
	}
	s.tt = ui.NewTesterWith(func() {
		s.h.follow()
		overlay(s.r)
	}, w, h, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}, Dark: true})
	if w < h {
		s.tt.SetInsets(59, 0, 34, 0)
	} else {
		s.tt.SetInsets(0, 59, 21, 59)
	}
	s.draw()
	t.Cleanup(func() { s.r.Close(false) })
	return s
}

// draw takes in the computer's news and draws twice, once for the places the
// first drawing finds.
func (s *phoneScene) draw() {
	s.t.Helper()
	for {
		select {
		case fn := <-s.h.news:
			fn()
			continue
		default:
		}
		break
	}
	s.tt.Frame()
	s.tt.Frame()
}

func (s *phoneScene) until(what string, ok func() bool) {
	s.t.Helper()
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if s.draw(); ok() {
			return
		}
	}
	s.t.Fatalf("never happened: %s; on the screen: %v", what, s.tt.Texts())
}

func (s *phoneScene) click(label string) {
	s.t.Helper()
	if err := s.tt.Click(label); err != nil {
		s.t.Fatalf("click %q: %v; on the screen: %v", label, err, s.tt.Texts())
	}
	s.draw()
}

func (s *phoneScene) at(label string) ui.Rect {
	s.t.Helper()
	n, ok := s.tt.AccessNamed(label)
	if !ok {
		s.t.Fatalf("no %q; on the screen: %v", label, s.tt.Texts())
	}
	return n.Bounds
}

func (s *phoneScene) answer(method string, out any) {
	s.mu.Lock()
	s.answers[method] = out
	s.mu.Unlock()
}

func (s *phoneScene) asked(method string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, req := range s.calls {
		if req.Method == method {
			n++
		}
	}
	return n
}

// told is what the computer was last asked with.
func (s *phoneScene) told(method string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, req := range slices.Backward(s.calls) {
		if req.Method == method {
			return string(req.Params)
		}
	}
	return ""
}

// typed is the next key or text the computer gets.
func (s *phoneScene) typed() string {
	s.t.Helper()
	for {
		for len(s.events) == 0 {
			raw, _ := json.Marshal(waitStreamLimitMsg(s.t, s.sent, "input")["events"])
			if err := json.Unmarshal(raw, &s.events); err != nil {
				s.t.Fatal(err)
			}
		}
		ev := s.events[0]
		s.events = s.events[1:]
		switch ev.Kind {
		case "text":
			return ev.Text
		case "key_down":
			return "<" + strings.Join(append(ev.Modifiers, ev.Key), "+") + ">"
		}
	}
}

func middle(b ui.Rect) (float32, float32) { return b.X + b.W/2, b.Y + b.H/2 }

func TestPhoneBarKeepsItsPlaces(t *testing.T) {
	open := func(keys ...string) []rdRunningAppGroup {
		var out []rdRunningAppGroup
		for _, k := range keys {
			out = append(out, rdRunningAppGroup{key: k, appName: k, windows: []kongproto.RemoteHostWindow{{ID: 1}}})
		}
		return out
	}
	var p rdPhoneState
	want := func(when string, keys ...string) {
		t.Helper()
		var got []string
		for _, a := range p.dock {
			got = append(got, a.key)
		}
		if !slices.Equal(got, keys) {
			t.Fatalf("%s: %v, want %v", when, got, keys)
		}
	}
	now := time.Unix(1_800_000_000, 0)
	p.syncDock(open("a", "b", "c", "d"))
	want("at first", "a", "b", "c")
	p.syncDock(open("c", "d", "b", "a"))
	want("another window came to the front", "a", "b", "c")
	p.useDockApp("a", "a", 1, now)
	p.useDockApp("c", "c", 1, now.Add(time.Second))
	p.useDockApp("b", "b", 1, now.Add(2*time.Second))
	want("all three were used", "a", "b", "c")
	p.useDockApp("d", "d", 1, now.Add(3*time.Second))
	want("a new app takes the place used longest ago", "d", "b", "c")
	p.syncDock(nil)
	want("the computer did not answer", "d", "b", "c")
	p.syncDock(open("a", "b", "c"))
	want("an app was closed", "a", "b", "c")
	p.room = 2
	p.syncDock(open("a", "b", "c"))
	want("a narrow phone", "a", "b")
}

// Every everyday action is on the screen itself, and the picture has most of it.
func TestPhoneScreenHasOneBar(t *testing.T) {
	s := newPhoneScene(t, 390, 844, true)
	m := s.h.Tx()
	for _, label := range []string{
		m.RemoteDesktopPhoneChat(), m.RemoteDesktopDisconnect(), m.RemoteDesktopPhoneComputer(), "Terminal", "Kong", "Safari",
		m.RemoteDesktopAppTabAll(), m.RemoteDesktopPhoneType(), m.RemoteDesktopPhoneVoice(), m.RemoteDesktopPhoneMore(),
	} {
		if b := s.at(label); b.W < 28 || b.H < 34 || b.X < 0 || b.X+b.W > 390 {
			t.Errorf("%q is at %+v", label, b)
		}
	}
	if b := s.at(m.RemoteDesktopSurfaceLabel()); b.W != 390 || b.H < 844*0.76 {
		t.Errorf("the picture has %vx%v of the screen", b.W, b.H)
	}
	if !s.h.clockHidden {
		t.Error("the clock stands under the buttons beside the camera")
	}

	side := newPhoneScene(t, 844, 390, false)
	if b := side.at(m.RemoteDesktopSurfaceLabel()); b.H != 390 || b.W < 600 {
		t.Errorf("sideways the picture has %vx%v", b.W, b.H)
	}
	for _, label := range []string{m.RemoteDesktopPhoneChat(), m.RemoteDesktopDisconnect(), "Safari", m.RemoteDesktopPhoneMore()} {
		if b := side.at(label); b.Y < 0 || b.Y+b.H > 390 {
			t.Errorf("sideways %q is at %+v", label, b)
		}
	}
}

// A finger holds an icon, slides to one of its windows and lets go. The finger
// leaves the icon on the way, which once ended the hold.
func TestHoldingAnIconOpensOneOfItsWindows(t *testing.T) {
	s := newPhoneScene(t, 390, 844, true)
	s.answer("remotehost.display.virtual.ensure", map[string]any{"display": kongproto.RemoteHostDisplay{ID: 9, Width: 540, Height: 951}})
	hold := &s.st.phone.hold
	press := func() {
		x, y := middle(s.at("Terminal"))
		s.tt.FingerDown(ui.Point{X: x, Y: y})
		s.tt.Advance(rdPhoneHoldAfter + 50*time.Millisecond)
		s.draw()
	}
	press()
	for _, title := range []string{"website", "api logs", "server"} {
		s.at(title)
	}
	x, y := middle(s.at("server"))
	s.tt.FingerMove(ui.Point{X: x, Y: y})
	s.draw()
	if hold.picked != 2 {
		t.Fatalf("the finger is on the third window, marked is %d", hold.picked)
	}
	x, y = middle(s.at("api logs"))
	s.tt.FingerMove(ui.Point{X: x, Y: y})
	s.draw()
	s.tt.FingerUp(ui.Point{X: x, Y: y})
	s.draw()
	if s.st.phone.panel != rdPhoneNoPanel {
		t.Fatal("letting go on a window left the windows open")
	}
	s.until("the window opens", func() bool { return strings.Contains(s.told("remotehost.window.focus"), `"window_id":12`) })
	if i := slices.IndexFunc(s.st.phone.dock, func(a rdDockApp) bool { return a.key == "app.terminal" }); i < 0 || s.st.phone.dock[i].window != 12 {
		t.Fatalf("the bar does not remember the window: %+v", s.st.phone.dock)
	}

	// Letting go beside the windows leaves them open for a tap.
	s = newPhoneScene(t, 390, 844, true)
	hold = &s.st.phone.hold
	press()
	s.tt.FingerMove(ui.Point{X: 200, Y: 300})
	s.tt.FingerUp(ui.Point{X: 200, Y: 300})
	s.draw()
	if s.st.phone.panel != rdPhoneWindows {
		t.Fatal("the windows went away as the finger let go beside them")
	}

	// A short tap opens the app and not its windows.
	s = newPhoneScene(t, 390, 844, true)
	x, y = middle(s.at("Terminal"))
	s.tt.FingerDown(ui.Point{X: x, Y: y})
	s.tt.Advance(rdPhoneHoldAfter / 3)
	if s.st.phone.panel != rdPhoneNoPanel {
		t.Fatal("a tap opened the windows")
	}
	s.tt.FingerUp(ui.Point{X: x, Y: y})

	// A finger that slides off the icon at once meant something else.
	s = newPhoneScene(t, 390, 844, true)
	x, y = middle(s.at("Terminal"))
	s.tt.FingerDown(ui.Point{X: x, Y: y})
	s.tt.FingerMove(ui.Point{X: x, Y: y - 80})
	s.tt.Advance(time.Second)
	s.draw()
	if s.st.phone.panel != rdPhoneNoPanel {
		t.Fatal("a quick slide off the icon opened its windows")
	}
}

func TestWindowPicturesComeFromTheComputer(t *testing.T) {
	s := newPhoneScene(t, 390, 844, true)
	s.answer("remotehost.window.preview", kongproto.RemoteHostPreview{JPEG: jpegBytes(t, 36, 24)})
	keys := []rdPictureKey{{window: 11}, {window: 12}}
	s.r.askPhonePictures(s.st, keys)
	s.until("both pictures", func() bool {
		return s.st.phone.hold.pictures[keys[0]].bmp != nil && s.st.phone.hold.pictures[keys[1]].bmp != nil
	})
	s.r.askPhonePictures(s.st, keys)
	if n := s.asked("remotehost.window.preview"); n != 2 {
		t.Fatalf("asked %d times for two fresh pictures", n)
	}

	old := newPhoneScene(t, 390, 844, true)
	old.r.askPhonePictures(old.st, keys)
	old.until("the older computer said no", func() bool { return old.st.phone.hold.noPicturesFrom == old.st.client })
	if n := old.asked("remotehost.window.preview"); n != 1 {
		t.Fatalf("asked an older computer %d times", n)
	}
}

func TestWholeComputerShowsTwice(t *testing.T) {
	lay, ok := rdLookLayoutFor(390, 687, 2880, 1620, false)
	if !ok || lay.whole.W != 390 || lay.part.Y <= lay.whole.H || lay.part.Y+lay.part.H != 687 {
		t.Fatalf("layout %+v, %v", lay, ok)
	}
	if _, ok := rdLookLayoutFor(390, 687, 1080, 1902, false); ok {
		t.Fatal("a screen as tall as the phone shows twice")
	}
	// A point of the computer comes to the middle of the part, and the frame
	// around it says so on the whole picture.
	zoom := rdLookZoom(1440, 390)
	px, py := rdLookPan(0.5, 0.5, zoom, lay.part, 2880, 1620)
	f := rdLookFrame(lay, zoom, px, py, 2880, 1620)
	if x, y := middle(f); kit.AbsF(x-195) > 0.5 || kit.AbsF(y-lay.whole.H/2) > 0.5 {
		t.Fatalf("the frame's middle is %v,%v", x, y)
	}
	px, py = rdLookPan(0, 1, zoom, lay.part, 2880, 1620)
	if f = rdLookFrame(lay, zoom, px, py, 2880, 1620); f.X < -0.5 || f.Y+f.H > lay.whole.H+0.5 {
		t.Fatalf("the frame leaves the picture: %+v of %+v", f, lay.whole)
	}

	s := newPhoneScene(t, 390, 844, false)
	before := s.st.softKB.panX
	b := s.at(s.h.Tx().RemoteDesktopSurfaceLabel())
	s.tt.FingerDown(ui.Point{X: b.X + 340, Y: b.Y + 60})
	s.tt.FingerUp(ui.Point{X: b.X + 340, Y: b.Y + 60})
	s.draw()
	if s.st.softKB.panX >= before {
		t.Fatalf("a tap on the small picture did not look there: pan %v, was %v", s.st.softKB.panX, before)
	}
	select {
	case m := <-s.sent:
		if m["type"] == "input" {
			t.Fatalf("the tap went to the computer: %v", m)
		}
	case <-time.After(60 * time.Millisecond):
	}
}

func TestQuestionOnTheComputerShowsOnTheBar(t *testing.T) {
	s := newPhoneScene(t, 390, 844, true)
	m := s.h.Tx()
	asking := m.RemoteDesktopPhoneComputer() + ", " + m.RemoteDesktopPhoneAsking()
	if _, ok := s.tt.AccessNamed(asking); ok {
		t.Fatal("the bar tells of a question that nobody asks")
	}
	s.st.windows = append(s.st.windows, kongproto.RemoteHostWindow{ID: 90, PID: 9, AppName: "UserNotificationCenter", X: 560, Y: 214, Width: 230, Height: 165, IsOnScreen: true, Asking: true})
	s.draw()
	s.at(asking)

	whole := newPhoneScene(t, 390, 844, false)
	whole.st.windows = append(whole.st.windows, kongproto.RemoteHostWindow{ID: 90, PID: 9, AppName: "UserNotificationCenter", X: 1200, Y: 600, Width: 200, Height: 160, IsOnScreen: true, Asking: true})
	whole.draw()
	whole.click(asking)
	if whole.st.phone.askingSeen != 90 || whole.st.softKB.panX >= 0 {
		t.Fatalf("the part did not go to the question: seen %d, pan %v", whole.st.phone.askingSeen, whole.st.softKB.panX)
	}
	if _, ok := whole.tt.AccessNamed(asking); ok {
		t.Fatal("the dot stays although the question shows")
	}
}

func TestKeyboardOpensInATextField(t *testing.T) {
	tap := func(s *phoneScene) {
		b := s.at(s.h.Tx().RemoteDesktopSurfaceLabel())
		s.tt.FingerDown(ui.Point{X: b.X + 100, Y: b.Y + 400})
		s.tt.FingerUp(ui.Point{X: b.X + 100, Y: b.Y + 400})
		s.draw()
	}
	s := newPhoneScene(t, 390, 844, true)
	s.answer("remotehost.text_field", kongproto.RemoteHostTextField{Editable: true, HasSpot: true, X: 0.4, Y: 0.9})
	tap(s)
	s.until("the keyboard", func() bool { return s.st.softKB.keyboardOpen })
	whole := s.at(s.h.Tx().RemoteDesktopSurfaceLabel())
	safe := ui.Insets{Top: 59, Bottom: 336}
	s.tt.SetInsets(safe.Top, safe.Right, safe.Bottom, safe.Left)
	s.draw()
	// The picture goes up under the strip and keeps its size.
	if hud := s.st.viewportHUD; hud.lastCanvasW != whole.W || hud.lastCanvasH != whole.H {
		t.Fatalf("the picture changed its size for the keyboard: %v by %v, was %+v", hud.lastCanvasW, hud.lastCanvasH, whole)
	}
	lift, _ := s.r.phoneLift(s.st, s.r.phoneRoom(s.st, false, ui.Size{Width: 390, Height: 844}, safe))
	keys := s.at(s.h.Tx().TerminalKeyPaste())
	if spot := whole.Y - lift + whole.H*0.9; spot > keys.Y || spot < 59 {
		t.Fatalf("the next letter is at %v, the keys begin at %v", spot, keys.Y)
	}

	still := newPhoneScene(t, 390, 844, true)
	still.answer("remotehost.text_field", kongproto.RemoteHostTextField{})
	tap(still)
	still.until("the question", func() bool { return still.asked("remotehost.text_field") > 0 && !still.st.phone.field.asking })
	if still.st.softKB.keyboardOpen {
		t.Fatal("the keyboard opened without a text field")
	}
}

func TestKeysOverTheKeyboard(t *testing.T) {
	s := newPhoneScene(t, 390, 844, true)
	m := s.h.Tx()
	s.click(m.RemoteDesktopPhoneType())
	s.tt.SetInsets(59, 0, 336, 0)
	s.draw()
	// All of them fit without swiping.
	for _, label := range []string{m.TerminalKeyPaste(), "esc", "tab", m.RemoteDesktopPhoneArrows(), m.RemoteDesktopHideKeyboard()} {
		if b := s.at(label); b.X < 0 || b.X+b.W > 390 {
			t.Errorf("%q is at %+v", label, b)
		}
	}
	s.click("esc")
	if got := s.typed(); got != "<escape>" {
		t.Fatalf("esc sent %q", got)
	}
	s.click(m.RemoteDesktopPhoneArrows())
	if s.st.phone.keys.height() != rdPhoneKeysH+rdPhoneArrowsH {
		t.Fatal("the arrows did not open")
	}
	// A held arrow goes on after a while, not at once.
	x, y := middle(s.at("◀"))
	s.tt.FingerDown(ui.Point{X: x, Y: y})
	s.tt.Advance(rdPhoneRepeatAfter / 2)
	keys := &s.st.phone.keys
	if first := keys.next; keys.held != "arrowleft" || !first.After(s.tt.Now()) {
		t.Fatalf("a short press repeats: held %q, next %v, now %v", keys.held, first, s.tt.Now())
	} else if s.tt.Advance(rdPhoneRepeatAfter); !keys.next.After(first) {
		t.Fatal("a held arrow does not go on")
	}
	s.tt.FingerUp(ui.Point{X: x, Y: y})
	s.draw()
	s.click(m.RemoteDesktopHideKeyboard())
	if s.st.softKB.keyboardOpen || s.st.phone.keys.row != rdPhoneNoKeyRow {
		t.Fatal("the keyboard stayed")
	}
}

func TestSpokenWordsGoToTheComputer(t *testing.T) {
	type words struct {
		name  string
		click func(s *phoneScene) string
		want  []string
	}
	for _, c := range []words{
		{"only typed", func(s *phoneScene) string { return s.h.Tx().RemoteDesktopPhoneTypeOnly() }, []string{"run the tests"}},
		{"with return", func(s *phoneScene) string { return s.h.Tx().RemoteDesktopPhoneTypeAndReturn() }, []string{"run the tests", "<return>"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newPhoneScene(t, 390, 844, true)
			s.click(s.h.Tx().RemoteDesktopPhoneVoice())
			ears := s.h.dictation
			if n, _ := s.tt.AccessNamed(c.click(s)); !n.Disabled {
				t.Fatal("nothing was said, and it can be sent")
			}
			ears.on(DictationUpdate{Words: "run the", Level: 0.6})
			s.draw()
			if !s.tt.HasText("run the") {
				t.Fatalf("the words do not show while they are said: %v", s.tt.Texts())
			}
			s.click(c.click(s))
			if !ears.finished {
				t.Fatal("listening goes on")
			}
			ears.on(DictationUpdate{Words: "run the tests ", Done: true})
			s.draw()
			for _, want := range c.want {
				if got := s.typed(); got != want {
					t.Fatalf("the computer got %q, want %q", got, want)
				}
			}
			if s.st.phone.panel != rdPhoneNoPanel {
				t.Fatal("the panel stayed")
			}
		})
	}
}

func TestListeningCanEndWithoutWords(t *testing.T) {
	s := newPhoneScene(t, 390, 844, true)
	m := s.h.Tx()
	s.click(m.RemoteDesktopPhoneVoice())
	first := s.h.dictation
	s.click(m.RemoteDesktopAppConfirmCancel())
	if !first.cancelled || s.st.phone.panel != rdPhoneNoPanel {
		t.Fatal("the microphone stayed on")
	}
	first.on(DictationUpdate{Words: "too late", Done: true})
	s.draw()
	if s.st.phone.talk.words != "" {
		t.Fatal("words of an ended time came in")
	}

	for name, c := range map[string]struct {
		news DictationUpdate
		says string
	}{
		"nothing was heard":   {DictationUpdate{Done: true}, m.RemoteDesktopPhoneTalkFailed()},
		"no microphone":       {DictationUpdate{Problem: DictationNoMicrophone}, m.RemoteDesktopPhoneNoMicrophone()},
		"no writing down":     {DictationUpdate{Problem: DictationNoSpeech}, m.RemoteDesktopPhoneNoSpeech()},
		"it broke in between": {DictationUpdate{Problem: DictationFailed}, m.RemoteDesktopPhoneTalkFailed()},
	} {
		t.Run(name, func(t *testing.T) {
			s := newPhoneScene(t, 390, 844, true)
			s.click(m.RemoteDesktopPhoneVoice())
			before := s.h.dictation
			before.on(c.news)
			s.draw()
			if !s.tt.HasText(c.says) {
				t.Fatalf("want %q; on the screen: %v", c.says, s.tt.Texts())
			}
			s.click(m.RemoteDesktopRetry())
			if s.h.dictation == before || s.st.phone.talk.problem != "" {
				t.Fatal("trying again does not listen again")
			}
		})
	}
}

func TestScreenIsCoveredByItselfAndByHand(t *testing.T) {
	const curtain, off = kongproto.RemoteHostPrivacyCurtain, kongproto.RemoteHostPrivacyOff
	modes := []kongproto.RemoteHostPrivacyMode{off, curtain}
	state := func(mode kongproto.RemoteHostPrivacyMode) kongproto.RemoteHostPrivacyState {
		return kongproto.RemoteHostPrivacyState{Mode: mode, SupportedModes: modes}
	}
	const auto, set = "remotehost.privacy.cover_if_unused", "remotehost.privacy.set"
	scene := func(t *testing.T, change func(*phoneScene)) *phoneScene {
		s := newPhoneScene(t, 390, 844, true)
		s.until("the first question", func() bool { return s.st.phone.cover.unknownTo != nil })
		s.answer("remotehost.privacy.status", state(off))
		s.answer(auto, state(curtain))
		s.answer(set, state(off))
		if change != nil {
			change(s)
		}
		s.st.phone.cover = rdCoverState{byHand: s.st.phone.cover.byHand}
		return s
	}

	s := scene(t, nil)
	s.until("the cover", func() bool { return phoneCovered(s.st) })
	s.at(s.h.Tx().RemoteDesktopPhoneCovered())
	// The user takes it away, and it stays away.
	s.click(s.h.Tx().RemoteDesktopPhoneMore())
	s.click(s.h.Tx().RemoteDesktopPhoneCover())
	s.until("the screen shows again", func() bool { return !phoneCovered(s.st) })
	before := s.asked(auto)
	s.st.phone.cover.asked = time.Time{}
	s.draw()
	time.Sleep(30 * time.Millisecond)
	if s.asked(auto) != before {
		t.Fatal("it covers the screen again right after the user uncovered it")
	}

	never := scene(t, func(s *phoneScene) { s.h.noAutoCover = true })
	n := never.asked(auto)
	never.until("the state", func() bool { return never.asked("remotehost.privacy.status") > 1 })
	if never.asked(auto) != n || phoneCovered(never.st) {
		t.Fatal("the screen is covered although the user turned that off")
	}
}

// A covered computer locks after its viewer left. When the picture is back, it
// opens with the password it keeps, and covered from the start.
func TestAComputerThatLockedMeanwhileOpensCovered(t *testing.T) {
	const unlock = "remotehost.unlock"
	locked := func(s *phoneScene) kongproto.RemoteHostStatus {
		st := s.st.status
		st.ScreenLocked, st.AutoUnlockEnabled, st.AutoUnlockPasswordSet = true, true, true
		st.ScreenRecording = kongproto.RemoteHostPermissionGranted
		return st
	}
	back := func(t *testing.T, change func(*phoneScene)) *phoneScene {
		s := newPhoneScene(t, 390, 844, true)
		if change != nil {
			change(s)
		}
		s.answer("remotehost.status", locked(s))
		s.answer("remotehost.displays", map[string]any{"displays": s.st.displays})
		s.answer(unlock, kongproto.RemoteHostUnlockResult{Unlocked: true})
		s.answer("remotehost.privacy.status", kongproto.RemoteHostPrivacyState{
			Mode: kongproto.RemoteHostPrivacyCurtain, Ends: kongproto.RemoteHostCoverLocks,
			SupportedModes: []kongproto.RemoteHostPrivacyMode{kongproto.RemoteHostPrivacyCurtain},
		})
		s.st.stream, s.st.sessionID = nil, ""
		go s.r.reopenStream(s.st.gen, s.st.residency.reconnectSeq, s.st.client, nil)
		s.until("the picture is asked for", func() bool { return s.st.status.ScreenLocked || s.asked(unlock) > 0 })
		return s
	}

	s := back(t, nil)
	s.until("it opens", func() bool { return !s.st.status.ScreenLocked && !s.st.unlockUI.autoUnlocking })
	if got := s.told(unlock); !strings.Contains(got, `"cover":true`) {
		t.Fatalf("the desktop shows while it opens: %s", got)
	}
	s.until("the cover shows", func() bool { return phoneCovered(s.st) })
	s.st.phase = remoteDesktopStreaming
	s.click(s.h.Tx().RemoteDesktopPhoneMore())
	if words := s.h.Tx().RemoteDesktopCoverLocks(); !s.tt.HasText(words) {
		t.Fatalf("no %q; on the screen: %v", words, s.tt.Texts())
	}

	s = back(t, func(s *phoneScene) { s.st.phone.cover.byHand = kongproto.RemoteHostPrivacyOff })
	s.until("it opens", func() bool { return s.asked(unlock) > 0 })
	if got := s.told(unlock); strings.Contains(got, `"cover"`) {
		t.Fatalf("it covers the screen although the user uncovered it: %s", got)
	}

	// Somebody locked it on purpose. Only the user opens it again.
	for name, lock := range map[string]func(*phoneScene){
		"from here": func(s *phoneScene) {
			s.answer("remotehost.lock", map[string]any{})
			s.r.remoteDesktopLockScreen()
			s.until("the lock", func() bool { return s.st.status.ScreenLocked })
		},
		"with Escape on the computer": func(s *phoneScene) { s.r.remoteDesktopControlEndedAtHost(s.st) },
	} {
		s = back(t, lock)
		time.Sleep(50 * time.Millisecond)
		s.draw()
		if s.asked(unlock) != 0 || !s.st.status.ScreenLocked {
			t.Fatalf("locked %s, it opened by itself", name)
		}
	}
}

// The list of apps stands in the place of the picture. A locked computer still
// opens from there.
func TestALockedComputerOpensFromTheListOfApps(t *testing.T) {
	s := newPhoneScene(t, 390, 844, true)
	s.st.appLib.appModeHome = true
	s.st.status.ScreenLocked, s.st.status.RemoteDesktopControl = true, true
	s.draw()
	unlock := locales.Catalog.Format("en", "remoteHostUnlockNow", nil)
	if tabs, button := s.at(s.h.Tx().RemoteDesktopAppTabAll()), s.at(unlock); button.Y < tabs.Y+tabs.H {
		t.Errorf("the button at %+v lies over the list's head at %+v", button, tabs)
	}
	s.click(unlock)
	if !s.st.unlockUI.unlockModalOpen {
		t.Fatal("nothing asks for the password")
	}
}

func TestMoreHasFourLines(t *testing.T) {
	s := newPhoneScene(t, 390, 844, true)
	ps := s.st.ensurePrivacyUIState()
	ps.mu.Lock()
	ps.supportedModes = []kongproto.RemoteHostPrivacyMode{kongproto.RemoteHostPrivacyCurtain}
	ps.mu.Unlock()
	m := s.h.Tx()
	s.click(m.RemoteDesktopPhoneMore())
	last := float32(0)
	for _, label := range []string{m.RemoteDesktopPhoneCover(), m.RemoteDesktopPhoneSound(), m.RemoteDesktopPhoneLock(), m.RemoteDesktopPhoneAllSettings()} {
		b := s.at(label)
		if b.Y <= last || b.Y+b.H > 844-rdPhoneBarH-34 {
			t.Errorf("%q is at %+v, after %v", label, b, last)
		}
		last = b.Y
	}
	s.click(m.RemoteDesktopPhoneAllSettings())
	if !s.st.menusA.mobileSheetOpen || s.st.phone.panel != rdPhoneNoPanel {
		t.Fatal("all settings did not open in place of the panel")
	}
}

func TestClockComesBack(t *testing.T) {
	s := newPhoneScene(t, 390, 844, true)
	if !s.h.clockHidden {
		t.Fatal("the clock shows under the buttons")
	}
	s.click(s.h.Tx().RemoteDesktopPhoneChat())
	if s.h.clockHidden {
		t.Fatal("the clock is gone in the chat")
	}
}

func jpegBytes(t *testing.T, w, h int) []byte {
	t.Helper()
	var out bytes.Buffer
	if err := jpeg.Encode(&out, image.NewRGBA(image.Rect(0, 0, w, h)), nil); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// Answers of the computer may overtake each other: an older one that says "no
// cover" must not hide the cover that a later question brought.
func TestOldCoverAnswerIsDropped(t *testing.T) {
	var ps rdPrivacyUIState
	applyPrivacyResultToState(&ps, 2, kongproto.RemoteHostPrivacyState{Mode: kongproto.RemoteHostPrivacyCurtain})
	applyPrivacyResultToState(&ps, 1, kongproto.RemoteHostPrivacyState{Mode: kongproto.RemoteHostPrivacyOff})
	if ps.mode != kongproto.RemoteHostPrivacyCurtain {
		t.Fatal("an older answer took the cover away")
	}
	applyPrivacyResultToState(&ps, 3, kongproto.RemoteHostPrivacyState{Mode: kongproto.RemoteHostPrivacyOff})
	if ps.mode != kongproto.RemoteHostPrivacyOff {
		t.Fatal("the newest answer does not show")
	}
}

// The road breaks now and then. What the phone showed comes back with it.
func TestTheAppIsBackAfterTheRoadBroke(t *testing.T) {
	for _, home := range []bool{false, true} {
		s := newPhoneScene(t, 390, 844, true)
		app := kongproto.RemoteHostDisplay{ID: 9, Name: "Kong", Width: 540, Height: 952}
		s.answer("remotehost.display.virtual.ensure", map[string]any{"display": app})
		s.answer("remotehost.window.focus", map[string]any{"placement": kongproto.RemoteHostWindowPlacement{Fitted: true, WindowID: 11, ActualWidth: 540, ActualHeight: 952}})
		s.st.appLib.appModeHome = home
		s.r.remoteDesktopApplyConnectedHostState(1, s.st.client, s.st.status, s.st.displays, s.st.windows, s.st.target, nil)
		if home {
			s.draw()
			if !s.r.remoteDesktopShouldShowAppLibrary(s.st) || s.asked("remotehost.window.focus") != 0 {
				t.Error("the list of all apps did not stay")
			}
			continue
		}
		s.until("the app's window is asked for again", func() bool { return s.asked("remotehost.window.focus") > 0 })
		if s.r.remoteDesktopShouldShowAppLibrary(s.st) {
			t.Error("the list of all apps took the place of the open app")
		}
	}
}

// Only the picture broke, and the computer removed the screen that the app was
// on. The app comes back on a new one, and is not looked for on the old one.
func TestTheAppIsBackOnANewScreen(t *testing.T) {
	s := newPhoneScene(t, 390, 844, true)
	st := s.st
	st.avDisplay.virtualDisplayOn, st.avDisplay.virtualDisplayID = true, 9
	st.avDisplay.virtualDisplayW, st.avDisplay.virtualDisplayH = 540, 952
	st.avDisplay.virtualBaseW, st.avDisplay.virtualBaseH = 540, 952
	st.stream, st.sessionID = nil, ""
	st.status.ScreenRecording = kongproto.RemoteHostPermissionGranted
	s.answer("remotehost.status", st.status)
	s.answer("remotehost.displays", map[string]any{"displays": st.displays})
	s.answer("remotehost.display.virtual.ensure", map[string]any{"display": kongproto.RemoteHostDisplay{ID: 10, Name: "Kong", Width: 540, Height: 952}})
	s.answer("remotehost.window.focus", map[string]any{"placement": kongproto.RemoteHostWindowPlacement{Fitted: true, WindowID: 11, ActualWidth: 540, ActualHeight: 952}})
	go s.r.reopenStream(st.gen, st.residency.reconnectSeq, st.client, nil)
	s.until("the app's window is asked for again", func() bool { return s.asked("remotehost.window.focus") > 0 })
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, call := range s.calls {
		if call.Method == "remotehost.window.focus" && !strings.Contains(string(call.Params), `"display_id":10`) {
			t.Errorf("the app is looked for on a screen that is gone: %s", call.Params)
		}
	}
	if st.target.DisplayID != 10 {
		t.Errorf("the picture shows display %d, the app is on 10", st.target.DisplayID)
	}
}

// Control goes away for a moment while the picture changes. Nothing asks for it then.
func TestNothingAsksForControlWhileThePictureChanges(t *testing.T) {
	s := newPhoneScene(t, 390, 844, false)
	take := s.h.Tx().RemoteDesktopAcquire()
	s.st.leaseID, s.st.detail = "", "refused"
	s.draw()
	s.at(take)
	s.st.busy = true
	s.draw()
	if _, ok := s.tt.AccessNamed(take); ok {
		t.Error("it asks for control although the picture is just changing")
	}
}

// The person at the computer pressed Esc three times. What the phone says about
// it and the button it speaks of are both to be seen.
func TestTheWordsStandAboveTakeControl(t *testing.T) {
	s := newPhoneScene(t, 390, 844, false)
	s.st.localLeaseClear()
	s.r.remoteDesktopControlEndedAtHost(s.st)
	s.draw()
	words, take := s.at(s.h.Tx().RemoteDesktopControlEndedThere()), s.at(s.h.Tx().RemoteDesktopAcquire())
	if words.Y+words.H > take.Y {
		t.Errorf("the words at %+v lie under the button at %+v", words, take)
	}
}

// The camera of a newer iPhone sits lower, and the pills with it.
func TestThePillsStandLevelWithTheCamera(t *testing.T) {
	s := newPhoneScene(t, 390, 844, true)
	for inset, middle := range map[float32]float32{59: 29, 62: 32} {
		s.tt.SetInsets(inset, 0, 34, 0)
		s.draw()
		if b := s.at(s.h.Tx().RemoteDesktopDisconnect()); b.Y+b.H/2 != middle {
			t.Errorf("with a strip of %v the pill's middle is at %v, the camera's at %v", inset, b.Y+b.H/2, middle)
		}
	}
}
