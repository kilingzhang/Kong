package bots

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// screenApp is an app whose bot has pages open. Calls run beside the test, as
// in the app, and their answers wait for pump.
type screenApp struct {
	*fakeApp
	queue chan func()

	mu      sync.Mutex
	screens []agentproto.BotScreen
	pointer *agentproto.BotPointer
	seq     uint64
	typing  bool
	copied  string
	fail    error
	did     []string
}

func newScreenApp(screens ...agentproto.BotScreen) *screenApp {
	a := &screenApp{fakeApp: newFakeApp(bot("b1", "Assistant", primary)), queue: make(chan func(), 1000), screens: screens, seq: 1}
	a.bots = agentchat.NewBotsController(a)
	for a.bots.All(); len(a.bots.All()) == 0; {
		(<-a.queue)()
	}
	return a
}

func (a *screenApp) Bots() *agentchat.BotsController { return a.bots }
func (a *screenApp) RunAgentRPC(fn func())           { go fn() }
func (a *screenApp) PostUIUpdate(fn func())          { a.queue <- fn }

func (a *screenApp) CallServerNode(_ context.Context, _, method string, params, out any) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if life, ok := out.(*agentproto.BotLife); ok {
		*life = a.life
		return nil
	}
	switch in := params.(type) {
	case agentproto.BotIDInput:
		*out.(*agentproto.BotScreensResult) = agentproto.BotScreensResult{Screens: slices.Clone(a.screens)}
	case agentproto.BotScreenFrameInput:
		i := slices.IndexFunc(a.screens, func(s agentproto.BotScreen) bool { return s.SessionID == in.SessionID })
		frame := agentproto.BotScreenFrame{Seq: a.seq, Width: 1280, Height: 800, Screen: a.screens[i], Pointer: a.pointer}
		if in.After != a.seq {
			frame.JPEG = testPage()
		}
		*out.(*agentproto.BotScreenFrame) = frame
	case agentproto.BotScreenTakeInput:
		if a.fail != nil {
			return a.fail
		}
		for i := range a.screens {
			if a.screens[i].SessionID == in.SessionID {
				a.screens[i].User = in.User
			}
		}
		a.did = append(a.did, fmt.Sprint("take ", in.User))
	case agentproto.BotScreenInput:
		for _, e := range in.Events {
			line := e.Do
			if e.Button != "" {
				line += " " + e.Button
			}
			if e.Text != "" {
				line += " " + e.Text
			}
			if e.X != 0 || e.Y != 0 {
				line += fmt.Sprintf(" %.0f,%.0f", e.X, e.Y)
			}
			if e.DY != 0 {
				line += fmt.Sprintf(" by %.0f", e.DY)
			}
			if e.Tab != 0 {
				line += fmt.Sprint(" ", e.Tab)
			}
			a.did = append(a.did, line)
		}
		res := agentproto.BotScreenInputResult{Typing: a.typing}
		if in.Copy {
			res.Copied = a.copied
		}
		*out.(*agentproto.BotScreenInputResult) = res
	case nil:
		if l, ok := out.(*agentproto.BotListResult); ok {
			*l = a.list
		}
	default:
		return errors.New(method)
	}
	return nil
}

var testPage = sync.OnceValue(func() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 1280, 800))
	fill := func(x, y, w, h int, c color.Color) {
		draw.Draw(img, image.Rect(x, y, x+w, y+h), image.NewUniform(c), image.Point{}, draw.Src)
	}
	fill(0, 0, 1280, 800, color.White)
	fill(0, 0, 1280, 64, color.RGBA{28, 63, 170, 255})
	fill(24, 20, 130, 24, color.White)
	for i := range 3 {
		x := 60 + i*400
		fill(x, 130, 360, 240, color.RGBA{225, 230, 240, 255})
		fill(x, 390, 250, 20, color.RGBA{60, 64, 72, 255})
		fill(x, 424, 320, 14, color.RGBA{170, 175, 184, 255})
		fill(x, 450, 120, 40, color.RGBA{28, 63, 170, 255})
	}
	var out bytes.Buffer
	_ = jpeg.Encode(&out, img, nil)
	return out.Bytes()
})

// pump hands over answers and draws until ok.
func (a *screenApp) pump(t *testing.T, tt *ui.Tester, what string, ok func() bool) {
	t.Helper()
	end := time.After(8 * time.Second)
	for {
		select {
		case fn := <-a.queue:
			fn()
			frames(tt)
		case <-time.After(2 * time.Millisecond):
			frames(tt)
		case <-end:
			t.Fatalf("waited in vain for %s, texts=%v, did=%q", what, tt.Texts(), a.done())
		}
		if ok() {
			return
		}
	}
}

func (a *screenApp) done() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.did)
}

// changed changes a screen and tells the app, as the bot's computer does.
func (a *screenApp) changed(change func(*agentproto.BotScreen)) {
	a.mu.Lock()
	change(&a.screens[0])
	a.seq++
	scr := a.screens[0]
	a.mu.Unlock()
	raw, _ := json.Marshal(scr)
	a.bots.HandleServerEvent("", "agent_bot_screen", raw)
}

// showScreen opens the full view on the screen of the Bot's chat.
func showScreen(t *testing.T, a *screenApp, ctl *Controller, w, h float32) *ui.Tester {
	t.Helper()
	a.shown = "chat-b1"
	tt := window(w, h, func(p kit.Palette) {
		ui.Row().Style(s.Width(s.Fill), s.Height(HeaderHeight)).Children(func() { ctl.renderScreenButton(p, a.chat) })
		ctl.RenderOverlays(p)
	})
	a.pump(t, tt, "the screens", func() bool { return len(a.bots.Screens("", "b1")) > 0 })
	ctl.OpenScreen("chat-b1", "chat-b1", false)
	frames(tt)
	return tt
}

func shopScreen() agentproto.BotScreen {
	return agentproto.BotScreen{SessionID: "chat-b1", BotID: "b1", Open: true, URL: "https://www.example.com/shop", Title: "Example Shop", LastUsedMs: 9}
}

func TestComputerViewWatchAndTakeOver(t *testing.T) {
	a := newScreenApp(shopScreen(), agentproto.BotScreen{SessionID: "work", BotID: "b1", Open: true, URL: "https://news.example.org", LastUsedMs: 5})
	a.pointer = &agentproto.BotPointer{X: 180, Y: 470}
	ctl := New(a)
	tt := showScreen(t, a, ctl, 720, 560)
	stage := func() ui.Rect {
		node, ok := tt.AccessNamed(tx.BotsComputerStage())
		if !ok {
			t.Fatalf("no stage, texts=%v", tt.Texts())
		}
		return node.Bounds
	}
	a.pump(t, tt, "the picture", func() bool { return len(ctl.bitmaps) == 1 })
	if node, ok := tt.AccessByRole(ui.RoleButton, tx.BotsComputerTake()); !ok || !hasLabel(tt, "Assistant. example.com") {
		t.Fatalf("button = %v, texts = %v", node, tt.Texts())
	}
	shot(tt, "bot-computer-watch.png")

	// While the bot has it, a click goes nowhere.
	box := stage()
	tt.ClickAt(ui.Point{X: box.X + 100, Y: box.Y + 200})
	a.changed(func(s *agentproto.BotScreen) { s.Ask = "Confirm the sign-in on your phone." })
	frames(tt)
	if !hasLabel(tt, "Assistant. Confirm the sign-in on your phone.") || len(a.done()) != 0 {
		t.Fatalf("texts=%v did=%q", tt.Texts(), a.done())
	}
	shot(tt, "bot-computer-ask.png")
	a.fail = errors.New("nothing is open there")
	click(t, tt, ui.RoleButton, tx.BotsComputerTake())
	a.pump(t, tt, "the refusal", func() bool { return len(a.toasts) == 1 })
	a.fail = nil
	click(t, tt, ui.RoleButton, tx.BotsComputerTake())
	a.pump(t, tt, "control", func() bool { _, ok := tt.AccessByRole(ui.RoleButton, tx.BotsComputerHandBack()); return ok })

	// The stage has the keyboard at once, and clicks land where the page has them.
	box = stage()
	scale := min(box.W/1280, box.H/800)
	x, y := box.X+(box.W-1280*scale)/2+640*scale, box.Y+(box.H-800*scale)/2+400*scale
	for _, r := range []string{"h", "i", "你好", "@"} {
		tt.Type(r)
	}
	tt.Key(0, ui.KeySpace)
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Key(ui.Shift, ui.KeyTab)
	tt.ClickAt(ui.Point{X: x, Y: y})
	tt.Wheel(ui.Point{X: x, Y: y}, 0, 30, false, 0)
	tt.SetClipboard("from here")
	tt.Key(ui.Cmd, ui.KeyV)
	a.copied = "from there"
	tt.Key(ui.Cmd, ui.KeyC)
	last := fmt.Sprintf("wheel 640,400 by %.0f", 30/scale)
	a.pump(t, tt, "the events", func() bool { return slices.Contains(a.done(), "text from here") && tt.Clipboard() == "from there" })
	did := strings.Join(a.done(), " | ")
	want := "key h | key i | text 你好 | key @ | key Space | key Mod+A | key Tab"
	if !strings.Contains(did, want) || !strings.Contains(did, "down left 640,400") || !strings.Contains(did, "up left 640,400") || !strings.Contains(did, last) {
		t.Fatalf("did = %s\nwant %s, and %s", did, want, last)
	}
	shot(tt, "bot-computer-yours.png")

	// A page's question waits for an answer.
	a.changed(func(s *agentproto.BotScreen) { s.Question, s.Prompts = "What is your name?", true })
	a.pump(t, tt, "the question", func() bool { return tt.HasText("What is your name?") })
	shot(tt, "bot-computer-question.png")
	node, _ := tt.AccessByRole(ui.RoleTextField, tx.BotsComputerAnswer())
	tt.ClickAt(ui.Point{X: node.Bounds.X + 20, Y: node.Bounds.Y + node.Bounds.H/2})
	tt.Type("Ann")
	click(t, tt, ui.RoleButton, tx.DialogOK())
	a.pump(t, tt, "the answer", func() bool { return slices.Contains(a.done(), "answer Ann") })

	click(t, tt, ui.RoleButton, tx.BotsComputerHandBack())
	a.pump(t, tt, "the way back to the chat", func() bool { return slices.Contains(a.done(), "take false") && !ctl.screen.open })
}

// Control the user took in their own browser leaves Kong nothing to click but
// the way back.
func TestComputerViewElsewhere(t *testing.T) {
	scr := shopScreen()
	scr.User, scr.Elsewhere, scr.Browser, scr.Ask = true, true, "Keel", "Sign in to your account."
	a := newScreenApp(scr)
	ctl := New(a)
	tt := showScreen(t, a, ctl, 720, 560)
	a.pump(t, tt, "the picture", func() bool { return len(ctl.bitmaps) == 1 })
	if !hasLabel(tt, tx.BotsComputerElsewhere(tx.BotsScreenPlace("Keel", "Studio"))+". "+tx.BotsComputerElsewhereNote()) {
		t.Fatalf("texts = %v", tt.Texts())
	}
	shot(tt, "bot-computer-elsewhere.png")
	node, ok := tt.AccessNamed(tx.BotsComputerStage())
	if !ok {
		t.Fatal("no stage")
	}
	tt.ClickAt(ui.Point{X: node.Bounds.X + node.Bounds.W/2, Y: node.Bounds.Y + node.Bounds.H/2})
	tt.Type("x")
	frames(tt)
	if did := a.done(); len(did) != 0 {
		t.Fatalf("did = %q", did)
	}
	click(t, tt, ui.RoleButton, tx.BotsComputerHandBack())
	a.pump(t, tt, "the way back", func() bool { return slices.Contains(a.done(), "take false") })
}

func TestComputerViewTabsAndScreens(t *testing.T) {
	scr := shopScreen()
	scr.User = true
	scr.Tabs = []agentproto.BotScreenTab{{Title: "Example Shop", URL: scr.URL, Active: true}, {URL: "https://pay.example.com/x"}}
	a := newScreenApp(scr, agentproto.BotScreen{SessionID: "work", BotID: "b1", Open: true, URL: "https://news.example.org", LastUsedMs: 5})
	ctl := New(a)
	tt := showScreen(t, a, ctl, 720, 560)
	a.pump(t, tt, "the tabs", func() bool { _, ok := tt.AccessByRole(ui.RoleButton, "pay.example.com"); return ok })
	shot(tt, "bot-computer-tabs.png")
	click(t, tt, ui.RoleButton, "pay.example.com")
	click(t, tt, ui.RoleButton, tx.RpTabClose())
	node, _ := tt.AccessByRole(ui.RoleTextField, tx.BotsComputerAddress())
	tt.ClickAt(ui.Point{X: node.Bounds.X + 20, Y: node.Bounds.Y + node.Bounds.H/2})
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("example.net")
	tt.Key(0, ui.KeyEnter)
	a.pump(t, tt, "the events", func() bool { return slices.Contains(a.done(), "open example.net") })
	if got := strings.Join(a.done(), " | "); got != "tab 2 | close | open example.net" {
		t.Fatalf("did = %s", got)
	}
	items := a.menus["bot-screen-which-menu"]()
	if got := labels(items); got != "Chat · Example Shop | Other work · news.example.org" || !items[0].Checked {
		t.Fatalf("screens = %s", got)
	}
	items[1].Run()
	a.pump(t, tt, "the other screen", func() bool { return hasLabel(tt, "Assistant. news.example.org") })
}

func TestComputerViewOnThePhone(t *testing.T) {
	scr := shopScreen()
	scr.User = true
	a := newScreenApp(scr)
	a.typing = true
	ctl := New(a)
	tt := showScreen(t, a, ctl, 375, 700)
	tt.SetPreferences(ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true})
	a.pump(t, tt, "the picture", func() bool { return len(ctl.bitmaps) == 1 })
	shot(tt, "bot-computer-phone.png")
	node, _ := tt.AccessNamed(tx.BotsComputerStage())
	box := node.Bounds
	x, y := box.X+box.W/2, box.Y+box.H/2
	tt.FingerDown(ui.Point{X: x, Y: y})
	tt.FingerUp(ui.Point{X: x, Y: y})
	sg := ctl.screen.stages["chat-b1"]
	a.pump(t, tt, "the keyboard", func() bool { return sg.keys.open })
	tt.Type("7")
	tt.Key(0, ui.KeyBackspace)
	a.pump(t, tt, "the keys", func() bool { return slices.Contains(a.done(), "key Backspace") })
	if got := strings.Join(a.done(), " | "); !strings.HasPrefix(got, "move 640,400 | down left 640,400 | up left 640,400 | key 7 | key Backspace") {
		t.Fatalf("did = %s", got)
	}
	tt.FingerDown(ui.Point{X: x, Y: y})
	tt.FingerMove(ui.Point{X: x, Y: y - 30})
	tt.FingerMove(ui.Point{X: x, Y: y - 60})
	tt.FingerUp(ui.Point{X: x, Y: y - 60})
	a.pump(t, tt, "the scrolling", func() bool { return strings.Contains(strings.Join(a.done(), " "), "wheel") })
}

func TestStageZoomsAndPans(t *testing.T) {
	sg := &stageState{}
	if scale := sg.layout(400, 600, 1280, 800); scale != 400.0/1280 || sg.x != 0 || sg.y != (600-250)/2 {
		t.Fatalf("scale %v at %v,%v", scale, sg.x, sg.y)
	}
	// What was under the fingers stays there.
	sg.zoomAt(4, 100, 300)
	scale := sg.layout(400, 600, 1280, 800)
	if px := (100 - sg.x) / scale; math.Abs(float64(px-320)) > 1 {
		t.Fatalf("the page moved to %v", px)
	}
	// The picture moves first; what is left goes to the page.
	x, y := sg.x, sg.y
	restX, restY := sg.pan(20, -10, 400, 600, 1280, 800)
	if sg.x != x+20 || sg.y != y-10 || restX != 0 || restY != 0 {
		t.Fatalf("pan to %v,%v with %v,%v left", sg.x, sg.y, restX, restY)
	}
	if _, restY = sg.pan(0, 5000, 400, 600, 1280, 800); sg.y != 0 || restY < 4000 {
		t.Fatalf("at the top %v, left %v", sg.y, restY)
	}
	sg.zoomAt(.01, 0, 0)
	if sg.layout(400, 600, 1280, 800); sg.zoom != 1 || sg.x != 0 {
		t.Fatalf("zoom %v at %v", sg.zoom, sg.x)
	}
}

// The profile shows the screen small. A press opens it large, and Escape goes
// back.
func TestProfilePreviewsTheScreen(t *testing.T) {
	scr := shopScreen()
	scr.Browser = "Keel"
	a := newScreenApp(scr)
	ctl := New(a)
	ctl.SetProfileOpen(true)
	a.shown = "chat-b1"
	tt := window(800, 620, func(p kit.Palette) {
		ui.Row().Style(s.Width(s.Fill), s.Height(s.Fill), s.Background(p.Canvas)).Children(func() {
			ctl.RenderPane(p, PaneArgs{Chat: a.chat, Width: live.Just(float32(800)), Body: func(func() float32) { a.renderChat() }})
		})
		ctl.RenderOverlays(p)
	})
	frames(tt)
	if !tt.HasText(tx.BotsScreenNone()) {
		t.Fatalf("texts = %v", tt.Texts())
	}
	a.pump(t, tt, "the picture", func() bool { return len(ctl.bitmaps) == 1 })
	if !tt.HasText(tx.BotsScreenPlace("Keel", "Studio")) {
		t.Fatalf("texts = %v", tt.Texts())
	}
	shot(tt, "bots-profile-screen.png")
	click(t, tt, ui.RoleButton, tx.BotsComputerOpen())
	if !ctl.screen.open {
		t.Fatal("the full view stays closed")
	}
	tt.Key(0, ui.KeyEscape)
	frames(tt)
	if ctl.screen.open {
		t.Fatal("the full view stays open")
	}

	// A view of a page that is gone goes too.
	click(t, tt, ui.RoleButton, tx.BotsComputerOpen())
	a.changed(func(s *agentproto.BotScreen) { s.Open = false })
	a.pump(t, tt, "the end", func() bool { return !ctl.screen.open && tt.HasText(tx.BotsScreenNone()) })
}

// The card that asks for the user opens the view with control right away.
func TestOpenScreenTakesControl(t *testing.T) {
	scr := shopScreen()
	scr.Ask = "Sign in to your account."
	a := newScreenApp(scr)
	ctl := New(a)
	tt := showScreen(t, a, ctl, 720, 560)
	ctl.OpenScreen("chat-b1", "chat-b1", true)
	a.pump(t, tt, "control", func() bool { return hasLabel(tt, tx.BotsComputerYours()+". Sign in to your account.") })
	if did := a.done(); !slices.Equal(did, []string{"take true"}) {
		t.Fatalf("did = %q", did)
	}
}

func hasLabel(tt *ui.Tester, label string) bool {
	_, ok := tt.AccessNamed(label)
	return ok
}

// The full view grows out of the small one and shrinks back into it. Escape
// leaves it at any time.
func TestTheScreenGrowsOutOfItsPreview(t *testing.T) {
	a := newScreenApp(shopScreen())
	ctl := New(a)
	ctl.SetProfileOpen(true)
	a.shown = "chat-b1"
	tt := ui.NewTesterWith(func() {
		kit.InLook(nil, func() {
			p := kit.Colors(kit.IsDark())
			ctl.RenderPane(p, PaneArgs{Chat: a.chat, Width: live.Just(float32(800)), Body: func(func() float32) { a.renderChat() }})
			ctl.RenderOverlays(p)
		})
	}, 800, 620, ui.TesterOptions{Now: time.Now()})
	a.pump(t, tt, "the picture", func() bool { return len(ctl.bitmaps) == 1 })
	tt.Advance(time.Second)
	small, _ := tt.AccessByRole(ui.RoleButton, tx.BotsComputerOpen())
	bar := func() (ui.Rect, bool) {
		node, ok := tt.AccessByRole(ui.RoleButton, tx.BotsScreenClose())
		return node.Bounds, ok
	}
	click(t, tt, ui.RoleButton, tx.BotsComputerOpen())
	tt.Advance(48 * time.Millisecond)
	if at, ok := bar(); !ok || at.X < 60 || at.Y < 20 || at.X > small.Bounds.X+small.Bounds.W {
		t.Fatalf("it begins at %v, %v, and the small one is at %v", at, ok, small.Bounds)
	}
	tt.Advance(2 * time.Second)
	if at, _ := bar(); at.X != 12 {
		t.Fatalf("it ends at %v", at)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Advance(48 * time.Millisecond)
	if at, ok := bar(); !ok || at.X <= 12 {
		t.Fatalf("it does not shrink: %v, %v", at, ok)
	}
	tt.Advance(2 * time.Second)
	if _, ok := bar(); ok || ctl.screen.open {
		t.Fatalf("it stays: %v", tt.Texts())
	}
}

// On a phone a swipe leaves the full view: from anywhere while the user only
// looks, and from the edge once the finger belongs to the page.
func TestAPhoneSwipesTheScreenAway(t *testing.T) {
	a := newScreenApp(shopScreen())
	ctl := New(a)
	tt := showScreen(t, a, ctl, 375, 700)
	tt.SetPreferences(ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true})
	a.pump(t, tt, "the picture", func() bool { return len(ctl.bitmaps) == 1 })
	swipe := func(from float32) {
		tt.FingerDown(ui.Point{X: from, Y: 400})
		for i := range 10 {
			tt.Advance(16 * time.Millisecond)
			tt.FingerMove(ui.Point{X: from + 25*float32(i+1), Y: 402})
		}
		tt.FingerUp(ui.Point{X: from + 250, Y: 402})
		tt.Advance(time.Second)
	}
	swipe(110)
	if ctl.screen.open {
		t.Fatal("a swipe over the picture leaves nothing")
	}
	ctl.OpenScreen("chat-b1", "chat-b1", true)
	a.pump(t, tt, "control", func() bool { _, ok := tt.AccessByRole(ui.RoleButton, tx.BotsComputerHandBack()); return ok })
	swipe(110)
	if !ctl.screen.open {
		t.Fatal("a drag on the user's own page leaves it")
	}
	swipe(4)
	if ctl.screen.open {
		t.Fatal("a swipe from the edge leaves nothing")
	}
}
