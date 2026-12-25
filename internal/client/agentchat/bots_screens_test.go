package agentchat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongrpc"
)

// screenHost answers calls away from the "main thread", which ui is.
type screenHost struct {
	botsTestHost
	ui     sync.Mutex
	calls  chan struct{} // holds back input calls, when set
	frames int
	closed bool
	sent   []agentproto.BotScreenInput
}

func (h *screenHost) RunAgentRPC(fn func())  { go fn() }
func (h *screenHost) PostUIUpdate(fn func()) { h.ui.Lock(); defer h.ui.Unlock(); fn() }

func (h *screenHost) CallServerNode(ctx context.Context, sid, method string, params, out any) error {
	switch in := params.(type) {
	case agentproto.BotScreenFrameInput:
		h.mu.Lock()
		h.frames++
		n, closed := h.frames, h.closed
		h.mu.Unlock()
		if n == 2 {
			return errors.New("the connection broke")
		}
		frame := agentproto.BotScreenFrame{Seq: uint64(n), Width: 1280, Height: 800, Screen: agentproto.BotScreen{SessionID: in.SessionID, BotID: "b1", Open: !closed, Title: "Shop"}}
		if in.After != frame.Seq && !closed {
			var buf bytes.Buffer
			_ = jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 64, 40)), nil)
			frame.JPEG = buf.Bytes()
			frame.Pointer = &agentproto.BotPointer{X: 5, Y: 6}
		}
		*out.(*agentproto.BotScreenFrame) = frame
		return nil
	case agentproto.BotScreenInput:
		if h.calls != nil {
			<-h.calls
		}
		h.mu.Lock()
		h.sent = append(h.sent, in)
		h.mu.Unlock()
		if in.Copy {
			*out.(*agentproto.BotScreenInputResult) = agentproto.BotScreenInputResult{Copied: "text"}
		}
		return nil
	case agentproto.BotIDInput:
		if method == "agent.bots.screens.list" {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.botsTestHost.calls = append(h.botsTestHost.calls, "list "+in.ID)
			*out.(*agentproto.BotScreensResult) = agentproto.BotScreensResult{Screens: []agentproto.BotScreen{{SessionID: "work", BotID: in.ID, Open: true, LastUsedMs: 5}, {SessionID: "chat", BotID: in.ID, Open: true, LastUsedMs: 9}}}
			return nil
		}
	}
	return h.botsTestHost.CallServerNode(ctx, sid, method, params, out)
}

// on runs fn on the main thread.
func (h *screenHost) on(fn func()) { h.PostUIUpdate(fn) }

func (h *screenHost) until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(8 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		done := false
		h.on(func() { done = ok() })
		if done {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("waited in vain for %s", what)
		}
	}
}

func TestBotScreens(t *testing.T) {
	h := &screenHost{botsTestHost: botsTestHost{t: t, hosts: []string{localServerID}}}
	c := NewBotsController(h)
	var computer string
	c.OnBotComputer = func(sid string) { computer = sid }
	h.until(t, "the list", func() bool { return len(c.Screens("", "b1")) == 2 })
	event := func(scr agentproto.BotScreen) {
		raw, _ := json.Marshal(scr)
		c.HandleServerEvent("", "agent_bot_screen", raw)
	}
	h.on(func() {
		if list := c.Screens("", "b1"); list[0].SessionID != "chat" || list[1].SessionID != "work" {
			t.Errorf("the last used should come first: %+v", list)
		}
		event(agentproto.BotScreen{SessionID: "work", BotID: "b1", Open: true, LastUsedMs: 20, Title: "Cart"})
		if list := c.Screens("", "b1"); list[0].Title != "Cart" {
			t.Errorf("after the event: %+v", list)
		}
		event(agentproto.BotScreen{SessionID: "work", BotID: "b1"})
		if _, ok := c.Screen("", "work"); ok || len(c.Screens("", "b1")) != 1 {
			t.Error("the closed screen is still there")
		}
		if event(agentproto.BotScreen{}); computer != localServerID {
			t.Error("nobody heard of the computer's change")
		}
		c.TakeScreenAsync("", "chat", true, nil)
	})
	h.until(t, "the user to have it", func() bool { scr, _ := c.Screen("", "chat"); return scr.User && !c.TakingScreen("", "chat") })
}

func TestBotScreenPictures(t *testing.T) {
	h := &screenHost{botsTestHost: botsTestHost{t: t, hosts: []string{localServerID}}}
	c := NewBotsController(h)
	var first ScreenPicture
	h.until(t, "a picture", func() bool { first = c.LookAtScreen("", "chat", true); return first.Image != nil })
	if first.Image.Bounds().Dx() != 64 || first.Width != 1280 || first.Pointer == nil || first.Pointer.Y != 6 {
		t.Fatalf("picture: %+v", first)
	}
	// A broken connection does not end the pictures.
	h.until(t, "the next picture", func() bool { return c.LookAtScreen("", "chat", true).Rev > first.Rev })
	h.mu.Lock()
	h.closed = true
	h.mu.Unlock()
	h.until(t, "the end", func() bool { return len(c.screens.watches) == 0 })
}

func TestBotScreenInputKeepsItsOrder(t *testing.T) {
	h := &screenHost{botsTestHost: botsTestHost{t: t, hosts: []string{localServerID}}, calls: make(chan struct{})}
	c := NewBotsController(h)
	h.on(func() {
		for _, e := range []agentproto.BotScreenEvent{
			{Do: "move", X: 1}, {Do: "move", X: 2}, {Do: "move", X: 3}, {Do: "down", X: 3}, {Do: "move", X: 4, Button: "left"}, {Do: "up", X: 4},
			{Do: "wheel", DY: 10, X: 4}, {Do: "wheel", DY: 5, X: 5}, {Do: "text", Text: "he"}, {Do: "text", Text: "llo"}, {Do: "key", Text: "Enter"},
		} {
			c.UseScreen("", "chat", e)
		}
	})
	h.calls <- struct{}{}
	h.calls <- struct{}{}
	var got []string
	h.until(t, "the events", func() bool { h.mu.Lock(); defer h.mu.Unlock(); return len(h.sent) == 2 })
	for _, in := range h.sent {
		for _, e := range in.Events {
			got = append(got, strings.TrimSpace(e.Do+" "+e.Text))
		}
	}
	if want := []string{"move", "move", "down", "move", "up", "wheel", "text hello", "key Enter"}; !slices.Equal(got, want) {
		t.Fatalf("events = %q, want %q", got, want)
	}
	if e := h.sent[1].Events[4]; e.DY != 15 || e.X != 5 {
		t.Fatalf("wheel = %+v", e)
	}
	copied := ""
	h.on(func() { c.CopyFromScreenAsync("", "chat", func(text string) { copied = text }) })
	h.calls <- struct{}{}
	h.until(t, "the text", func() bool { return copied == "text" })
}

// farScreen is a bot's page that changes 30 times a second, on a computer whose
// answers take trip. It gives a viewer each picture once.
type farScreen struct {
	botsTestHost
	ui      sync.Mutex
	trip    time.Duration
	old     bool // it takes one request at a time
	picture []byte
	given   uint64
	turn    uint64
	asking  int
	most    int
}

func (h *farScreen) RunAgentRPC(fn func())  { go fn() }
func (h *farScreen) PostUIUpdate(fn func()) { h.ui.Lock(); defer h.ui.Unlock(); fn() }

func (h *farScreen) CallServerNode(_ context.Context, _, _ string, params, out any) error {
	in := params.(agentproto.BotScreenFrameInput)
	h.mu.Lock()
	h.asking++
	h.most = max(h.most, h.asking)
	h.mu.Unlock()
	time.Sleep(h.trip / 2)
	arrived := time.Now()
	frame := agentproto.BotScreenFrame{JPEG: h.picture, Width: 1280, Height: 800, Screen: agentproto.BotScreen{SessionID: in.SessionID, BotID: "b1", Open: true}}
	for h.mu.Lock(); ; h.mu.Lock() {
		if now := uint64(time.Now().UnixMilli() * 30 / 1000); now > max(h.given, in.After) {
			h.given = now
			h.turn++
			frame.Seq, frame.Turn = now, h.turn
			break
		}
		h.mu.Unlock()
		time.Sleep(time.Millisecond)
	}
	if h.old {
		frame.Turn = 0
	} else {
		frame.HeldMs = int(time.Since(arrived).Milliseconds())
	}
	h.mu.Unlock()
	time.Sleep(h.trip / 2)
	h.mu.Lock()
	h.asking--
	h.mu.Unlock()
	*out.(*agentproto.BotScreenFrame) = frame
	return nil
}

func TestPicturesOverlapOverALongWay(t *testing.T) {
	var picture bytes.Buffer
	_ = jpeg.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 64, 40)), nil)
	for _, tc := range []struct {
		name      string
		trip      time.Duration
		old       bool
		most      int // requests at once
		atLeast   int // pictures in ten seconds
		noMoreFor int
	}{
		{"next door", 4 * time.Millisecond, false, 1, 120, 180},
		{"far", 200 * time.Millisecond, false, 4, 120, 180},
		{"far, one at a time", 200 * time.Millisecond, true, 1, 30, 45},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := &farScreen{botsTestHost: botsTestHost{t: t, hosts: []string{localServerID}}, trip: tc.trip, old: tc.old, picture: picture.Bytes()}
				c := NewBotsController(h)
				look := func(closely bool, d time.Duration) (pictures int) {
					var first, last uint64
					for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
						h.PostUIUpdate(func() { last = c.LookAtScreen("", "chat", closely).Rev })
						if first == 0 {
							first = last
						}
					}
					return int(last - first)
				}
				look(true, 10*time.Second) // while it finds out how many are good
				if n := look(true, 10*time.Second); n < tc.atLeast || n > tc.noMoreFor {
					t.Errorf("%d pictures in 10 seconds, want %d to %d", n, tc.atLeast, tc.noMoreFor)
				}
				h.mu.Lock()
				if h.most != tc.most {
					t.Errorf("%d requests at once, want %d", h.most, tc.most)
				}
				h.mu.Unlock()
				// A small preview needs one picture a second.
				look(false, screenLease+time.Second)
				h.mu.Lock()
				h.most = 0
				h.mu.Unlock()
				if n := look(false, 10*time.Second); n < 7 || n > 12 {
					t.Errorf("the preview had %d pictures in 10 seconds", n)
				}
				h.mu.Lock()
				if h.most != 1 {
					t.Errorf("the preview made %d requests at once", h.most)
				}
				h.mu.Unlock()
				time.Sleep(screenLease + screenWait)
				h.PostUIUpdate(func() {
					if len(c.screens.watches) != 0 {
						t.Error("pictures go on although nobody looks")
					}
				})
			})
		})
	}
}

// On a thin line more pictures at once would only wait for each other.
func TestPicturesDoNotQueueOnAThinLine(t *testing.T) {
	a := screenAhead{n: 1}
	now := time.Now()
	queued := 0
	for range 200 {
		// Each picture keeps the line for 500 ms, and the way is 100 ms.
		trip := max(600*time.Millisecond, time.Duration(a.n)*500*time.Millisecond)
		now = now.Add(500 * time.Millisecond)
		a.took(trip, now)
		if a.n > 1 {
			queued++
		}
	}
	if queued > 20 {
		t.Fatalf("%d of 200 pictures were asked for behind others", queued)
	}
}

func TestAnOvertakenPictureIsNotShown(t *testing.T) {
	h := &screenHost{botsTestHost: botsTestHost{t: t, hosts: []string{localServerID}}}
	c := NewBotsController(h)
	key := c.screenKey("", "chat")
	w := &screenWatch{looked: time.Now()}
	c.screens.watches[key] = w
	take := func(after, turn, seq uint64, title string) {
		t.Helper()
		frame := agentproto.BotScreenFrame{Seq: seq, Turn: turn, Screen: agentproto.BotScreen{SessionID: "chat", BotID: "b1", Open: true, Title: title}}
		if err := c.showScreen(key, w, after, frame, image.NewRGBA(image.Rect(0, 0, int(seq), 1)), nil); err != nil {
			t.Fatal(err)
		}
	}
	check := func(width int, title string) {
		t.Helper()
		if scr, _ := c.Screen("", "chat"); w.picture.Image.Rect.Dx() != width || scr.Title != title {
			t.Fatalf("shows picture %d of %q, want %d of %q", w.picture.Image.Rect.Dx(), scr.Title, width, title)
		}
	}
	take(0, 2, 12, "second")
	take(0, 1, 11, "first")
	check(12, "second")
	// The browser started again.
	take(12, 1, 3, "again")
	check(3, "again")
	c.screens.watches[key] = nil
	if err := c.showScreen(key, w, 3, agentproto.BotScreenFrame{Screen: agentproto.BotScreen{SessionID: "chat"}}, nil, nil); !errors.Is(err, kongrpc.ErrJobDone) {
		t.Fatalf("a closed screen: %v", err)
	}
}

func TestBotScreenInputDoesNotWaitForTheAnswerBefore(t *testing.T) {
	h := &screenHost{botsTestHost: botsTestHost{t: t, hosts: []string{localServerID}}, calls: make(chan struct{})}
	c := NewBotsController(h)
	w := &screenWatch{looked: time.Now(), turn: 1} // its computer keeps the order
	h.on(func() { c.screens.watches[c.screenKey("", "chat")] = w })
	use := func(events ...agentproto.BotScreenEvent) (under, waiting int) {
		h.on(func() {
			for _, e := range events {
				c.UseScreen("", "chat", e)
			}
			q := c.inputTo(c.screenKey("", "chat"))
			under, waiting = q.under, len(q.events)
		})
		return under, waiting
	}
	if under, waiting := use(agentproto.BotScreenEvent{Do: "move", X: 1}, agentproto.BotScreenEvent{Do: "move", X: 2}, agentproto.BotScreenEvent{Do: "move", X: 3}, agentproto.BotScreenEvent{Do: "move", X: 4}); under != 2 || waiting != 1 {
		t.Fatalf("movements: %d under way and %d waiting", under, waiting)
	}
	if under, waiting := use(agentproto.BotScreenEvent{Do: "down", X: 4}, agentproto.BotScreenEvent{Do: "up", X: 4}, agentproto.BotScreenEvent{Do: "key", Text: "a"}); under != 5 || waiting != 0 {
		t.Fatalf("a click and a key: %d under way and %d waiting", under, waiting)
	}
	copied := ""
	h.on(func() { c.CopyFromScreenAsync("", "chat", func(text string) { copied = text }) })
	for range 6 {
		h.calls <- struct{}{}
	}
	h.until(t, "the text and all answers", func() bool { _, done := c.ScreenTyping("", "chat"); return done && copied == "text" })
	h.mu.Lock()
	slices.SortFunc(h.sent, func(a, b agentproto.BotScreenInput) int { return int(a.Turn) - int(b.Turn) })
	var got []string
	for i, in := range h.sent {
		if in.Series != h.sent[0].Series || in.Turn != uint64(i+1) {
			t.Errorf("input %d is turn %d of %q", i, in.Turn, in.Series)
		}
		for _, e := range in.Events {
			got = append(got, e.Do)
		}
		if in.Copy {
			got = append(got, "copy")
		}
	}
	series := h.sent[0].Series
	h.mu.Unlock()
	if want := []string{"move", "move", "move", "down", "up", "key", "copy"}; !slices.Equal(got, want) {
		t.Fatalf("events = %q, want %q", got, want)
	}
	use(agentproto.BotScreenEvent{Do: "key", Text: "b"})
	h.calls <- struct{}{}
	h.until(t, "the last answer", func() bool { _, done := c.ScreenTyping("", "chat"); return done })
	if last := h.sent[len(h.sent)-1]; last.Series == series || last.Turn != 1 {
		t.Fatalf("after a pause: turn %d of %q", last.Turn, last.Series)
	}
}
