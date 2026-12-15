package agentchat

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/draw"
	"image/jpeg"
	"maps"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongrpc"
)

const (
	screenCallTimeout = 25 * time.Second
	// screenWait is how long a computer waits for a new picture before it
	// says that nothing changed.
	screenWait = 4 * time.Second
	// screenLease is how long pictures go on after the last look. A view
	// looks again at every redraw, which each answer causes.
	screenLease = 10 * time.Second
	// previewEvery is how often a small preview changes.
	previewEvery = time.Second
	// screenFrameGap keeps a busy page from filling the connection.
	screenFrameGap = 60 * time.Millisecond
)

// screenKey names a bot's screen: the computer and the session there.
type screenKey struct{ serverID, sessionID string }

// botScreens is what this app knows of the bots' browsers.
type botScreens struct {
	screens map[screenKey]agentproto.BotScreen
	asked   map[string]bool // computer and bot whose screens were listed
	watches map[screenKey]*screenWatch
	inputs  map[screenKey]*screenQueue
	taking  map[screenKey]bool
}

// ScreenPicture is the newest picture of a screen.
type ScreenPicture struct {
	Image *image.RGBA // nil until the first one is here
	// Rev changes with each picture.
	Rev uint64
	// Width and Height are the page's own size, which events are given in.
	Width, Height float32
	// Pointer is where the bot points, if it does.
	Pointer *agentproto.BotPointer
}

type screenWatch struct {
	job     *kongrpc.Scheduled
	picture ScreenPicture
	failed  bool // the last call for a picture
	looked  time.Time
	closely time.Time // the last look that wants every picture
}

// screenQueue sends what the user does on a screen in order.
type screenQueue struct {
	events []agentproto.BotScreenEvent
	busy   bool
	typing bool // the last click went into a field
}

func newBotScreens() botScreens {
	return botScreens{screens: map[screenKey]agentproto.BotScreen{}, asked: map[string]bool{}, watches: map[screenKey]*screenWatch{}, inputs: map[screenKey]*screenQueue{}, taking: map[screenKey]bool{}}
}

func (c *BotsController) screenKey(serverID, sessionID string) screenKey {
	return screenKey{c.host.NormalizeServerID(serverID), sessionID}
}

// Screens lists what a bot has open in its browser, the last used first. The
// first look asks its computer.
func (c *BotsController) Screens(serverID, botID string) []agentproto.BotScreen {
	sid := c.host.NormalizeServerID(serverID)
	if key := sid + "\n" + botID; !c.screens.asked[key] && c.host.HasControlBackendFor(sid) {
		c.screens.asked[key] = true
		var out agentproto.BotScreensResult
		c.call(sid, "agent.bots.screens.list", screenCallTimeout, agentproto.BotIDInput{ID: botID}, &out, func(err error) {
			if err != nil {
				return
			}
			maps.DeleteFunc(c.screens.screens, func(key screenKey, scr agentproto.BotScreen) bool { return key.serverID == sid && scr.BotID == botID })
			for _, scr := range out.Screens {
				c.screens.screens[screenKey{sid, scr.SessionID}] = scr
			}
		})
	}
	var out []agentproto.BotScreen
	for key, scr := range c.screens.screens {
		if key.serverID == sid && scr.BotID == botID && scr.Open {
			out = append(out, scr)
		}
	}
	slices.SortFunc(out, func(a, b agentproto.BotScreen) int {
		if a.LastUsedMs != b.LastUsedMs {
			return int(min(max(b.LastUsedMs-a.LastUsedMs, -1), 1))
		}
		return strings.Compare(a.SessionID, b.SessionID)
	})
	return out
}

// Screen returns one screen as it was last reported.
func (c *BotsController) Screen(serverID, sessionID string) (agentproto.BotScreen, bool) {
	scr, ok := c.screens.screens[c.screenKey(serverID, sessionID)]
	return scr, ok && scr.Open
}

// forgetScreens drops what a computer said before it was away.
func (c *BotsController) forgetScreens(serverID string) {
	maps.DeleteFunc(c.screens.screens, func(key screenKey, _ agentproto.BotScreen) bool { return key.serverID == serverID })
	maps.DeleteFunc(c.screens.asked, func(key string, _ bool) bool { return strings.HasPrefix(key, serverID+"\n") })
	maps.DeleteFunc(c.screens.watches, func(key screenKey, w *screenWatch) bool {
		if key.serverID != serverID {
			return false
		}
		w.job.Stop()
		return true
	})
}

func (c *BotsController) handleScreen(serverID string, raw json.RawMessage) {
	var scr agentproto.BotScreen
	if json.Unmarshal(raw, &scr) != nil {
		return
	}
	if scr.SessionID == "" {
		if c.OnBotComputer != nil {
			c.OnBotComputer(c.host.NormalizeServerID(serverID))
		}
		return
	}
	key := c.screenKey(serverID, scr.SessionID)
	c.putScreen(key, scr)
	if w := c.screens.watches[key]; w != nil && w.failed {
		w.job.Kick()
	}
}

func (c *BotsController) putScreen(key screenKey, scr agentproto.BotScreen) {
	if scr.Open {
		c.screens.screens[key] = scr
	} else {
		delete(c.screens.screens, key)
	}
}

// LookAtScreen returns the newest picture of a screen and keeps new ones
// coming while a view looks at it. closely asks for every picture.
func (c *BotsController) LookAtScreen(serverID, sessionID string, closely bool) ScreenPicture {
	key := c.screenKey(serverID, sessionID)
	w := c.screens.watches[key]
	if w == nil {
		w = &screenWatch{}
		c.screens.watches[key] = w
		w.job = c.followScreen(key, w, closely, 0)
	}
	w.looked = time.Now()
	if closely {
		w.closely = w.looked
	}
	return w.picture
}

// followScreen asks for one picture after the other until nobody looks or
// the screen is closed. after is the last one that is here.
func (c *BotsController) followScreen(key screenKey, w *screenWatch, closely bool, after uint64) *kongrpc.Scheduled {
	every := previewEvery
	if closely {
		every = screenFrameGap
	}
	return kongrpc.Schedule(kongrpc.Job{Feature: "bot_screen", Every: every, Now: true, Run: func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, screenCallTimeout)
		defer cancel()
		var frame agentproto.BotScreenFrame
		err := c.host.CallServerNode(ctx, key.serverID, "agent.bots.screens.frame", agentproto.BotScreenFrameInput{SessionID: key.sessionID, After: after, WaitMs: int(screenWait.Milliseconds())}, &frame)
		var picture *image.RGBA
		if err == nil && len(frame.JPEG) > 0 {
			picture = decodeScreen(frame.JPEG)
		}
		if err == nil && frame.Seq != 0 {
			// Not the highest: a browser that started again counts anew.
			after = frame.Seq
		}
		next := make(chan error, 1)
		c.host.PostUIUpdate(func() {
			if c.screens.watches[key] != w {
				next <- kongrpc.ErrJobDone
				return
			}
			err := c.showScreen(key, w, frame, picture, err)
			if now := time.Since(w.closely) < screenLease; err == nil && now != closely {
				w.job = c.followScreen(key, w, now, after) // at its own pace
				err = kongrpc.ErrJobDone
			}
			next <- err
		})
		select {
		case err := <-next:
			return err
		case <-time.After(screenCallTimeout): // the app is closing
			return kongrpc.ErrJobDone
		}
	}})
}

// decodeScreen makes a picture ready to draw, away from the main thread.
func decodeScreen(data []byte) *image.RGBA {
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	out := image.NewRGBA(image.Rectangle{Max: img.Bounds().Size()})
	draw.Draw(out, out.Bounds(), img, img.Bounds().Min, draw.Src)
	return out
}

// showScreen takes an answer. It returns ErrJobDone when no more are wanted.
func (c *BotsController) showScreen(key screenKey, w *screenWatch, frame agentproto.BotScreenFrame, picture *image.RGBA, err error) error {
	defer c.host.InvalidateAllWindows()
	if time.Since(w.looked) > screenLease {
		delete(c.screens.watches, key)
		return kongrpc.ErrJobDone
	}
	if w.failed = err != nil; w.failed {
		// Perhaps the screen is gone, so its computer is asked again.
		delete(c.screens.asked, key.serverID+"\n"+c.screens.screens[key].BotID)
		return err
	}
	c.putScreen(key, frame.Screen)
	if !frame.Screen.Open {
		delete(c.screens.watches, key)
		return kongrpc.ErrJobDone
	}
	w.picture.Width, w.picture.Height, w.picture.Pointer = float32(frame.Width), float32(frame.Height), frame.Pointer
	if picture != nil {
		w.picture.Image = picture
		w.picture.Rev++
	}
	return nil
}

// TakeScreenAsync takes over a bot's screen, or gives it back.
func (c *BotsController) TakeScreenAsync(serverID, sessionID string, user bool, onDone func(error)) {
	c.takeScreen(serverID, agentproto.BotScreenTakeInput{SessionID: sessionID, User: user}, onDone)
}

// DeclineScreenAsync tells a bot that the user will not do the step it asked
// for on its screen.
func (c *BotsController) DeclineScreenAsync(serverID, sessionID string, onDone func(error)) {
	c.takeScreen(serverID, agentproto.BotScreenTakeInput{SessionID: sessionID, Decline: true}, onDone)
}

func (c *BotsController) takeScreen(serverID string, in agentproto.BotScreenTakeInput, onDone func(error)) {
	key := c.screenKey(serverID, in.SessionID)
	if c.screens.taking[key] {
		return
	}
	c.screens.taking[key] = true
	c.call(key.serverID, "agent.bots.screens.take", screenCallTimeout, in, nil, func(err error) {
		delete(c.screens.taking, key)
		if scr, ok := c.screens.screens[key]; ok && err == nil && !in.Decline {
			scr.User = in.User
			c.screens.screens[key] = scr
		}
		if onDone != nil {
			onDone(err)
		}
	})
}

// TakingScreen reports whether a screen changes hands now.
func (c *BotsController) TakingScreen(serverID, sessionID string) bool {
	return c.screens.taking[c.screenKey(serverID, sessionID)]
}

// maxScreenEvents is how many events one call takes.
const maxScreenEvents = 100

// UseScreen sends what the user does on a screen they took over. Movements
// that pile up while a call is on its way become one.
func (c *BotsController) UseScreen(serverID, sessionID string, e agentproto.BotScreenEvent) {
	key := c.screenKey(serverID, sessionID)
	q := c.screens.inputs[key]
	if q == nil {
		q = &screenQueue{}
		c.screens.inputs[key] = q
	}
	q.add(e)
	c.sendScreenEvents(key, q)
}

func (q *screenQueue) add(e agentproto.BotScreenEvent) {
	if n := len(q.events) - 1; n >= 0 {
		last := &q.events[n]
		switch {
		case e.Do == "move" && last.Do == "move" && last.Button == e.Button:
			*last = e
			return
		case e.Do == "wheel" && last.Do == "wheel":
			last.DX, last.DY, last.X, last.Y = last.DX+e.DX, last.DY+e.DY, e.X, e.Y
			return
		case e.Do == "text" && last.Do == "text":
			last.Text += e.Text
			return
		}
	}
	q.events = append(q.events, e)
}

func (c *BotsController) sendScreenEvents(key screenKey, q *screenQueue) {
	if q.busy || len(q.events) == 0 {
		return
	}
	n := min(len(q.events), maxScreenEvents)
	in := agentproto.BotScreenInput{SessionID: key.sessionID, Events: slices.Clone(q.events[:n])}
	q.events = slices.Delete(q.events, 0, n)
	q.busy = true
	c.host.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), screenCallTimeout)
		defer cancel()
		var out agentproto.BotScreenInputResult
		err := c.host.CallServerNode(ctx, key.serverID, "agent.bots.screens.input", in, &out)
		c.host.PostUIUpdate(func() {
			q.busy = false
			if err != nil {
				// What comes after a lost step would land somewhere else.
				q.events = nil
			}
			if slices.ContainsFunc(in.Events, func(e agentproto.BotScreenEvent) bool { return e.Do == "up" }) {
				q.typing = out.Typing
				c.host.InvalidateAllWindows()
			}
			c.sendScreenEvents(key, q)
		})
	})
}

// ScreenTyping reports whether the user's last click went into a field. done
// is false while that is on its way.
func (c *BotsController) ScreenTyping(serverID, sessionID string) (typing, done bool) {
	q := c.screens.inputs[c.screenKey(serverID, sessionID)]
	if q == nil {
		return false, true
	}
	return q.typing, !q.busy && len(q.events) == 0
}

// CopyFromScreenAsync returns the text the user selected on a screen.
func (c *BotsController) CopyFromScreenAsync(serverID, sessionID string, onDone func(string)) {
	var out agentproto.BotScreenInputResult
	c.call(serverID, "agent.bots.screens.input", screenCallTimeout, agentproto.BotScreenInput{SessionID: sessionID, Copy: true}, &out, func(err error) {
		if err == nil && out.Copied != "" {
			onDone(out.Copied)
		}
	})
}

// ComputerAsync says what a computer keeps for bots.
func (c *BotsController) ComputerAsync(serverID string, onDone func(agentproto.BotComputer, error)) {
	var out agentproto.BotComputer
	c.call(serverID, "agent.bots.computer.get", screenCallTimeout, nil, &out, func(err error) { onDone(out, err) })
}

// ResetComputerAsync signs a computer's bot browser out everywhere, or
// empties the folder its bots share.
func (c *BotsController) ResetComputerAsync(serverID string, in agentproto.BotComputerResetInput, onDone func(agentproto.BotComputer, error)) {
	var out agentproto.BotComputer
	c.call(serverID, "agent.bots.computer.reset", 35*time.Second, in, &out, func(err error) {
		if err == nil && in.Browser {
			c.forgetScreens(c.host.NormalizeServerID(serverID))
		}
		onDone(out, err)
	})
}

// SetBotsAccessAsync changes how bots may use a computer.
func (c *BotsController) SetBotsAccessAsync(serverID, access string, onDone func(agentproto.BotComputerAccess, error)) {
	var out agentproto.BotComputerAccess
	c.call(serverID, "agent.bots.computer.access", screenCallTimeout, agentproto.BotComputerAccessInput{Access: access}, &out, func(err error) { onDone(out, err) })
}
