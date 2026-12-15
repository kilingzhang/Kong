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
	"time"

	"kong/internal/agentproto"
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
