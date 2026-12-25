package agentchat

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"image"
	"image/draw"
	"image/jpeg"
	"maps"
	"slices"
	"strings"
	"sync/atomic"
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

	// maxScreenAhead is how many pictures are asked for at once at most.
	maxScreenAhead = 4
	// screenTries is how many answers show whether that many are good, and
	// screenDoubts how many show that they are not.
	screenTries, screenDoubts = 8, 3
	// screenRest is how long no more are tried after it was too many.
	screenRest = 30 * time.Second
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
	name    string // its computer tells this view from others by it
	job     *kongrpc.Scheduled
	helpers int // jobs beside it
	ahead   screenAhead
	here    atomic.Uint64 // the picture that arrived
	turn    uint64        // the newest answer, 0 from a computer that takes one request at a time
	picture ScreenPicture
	failed  bool // the last call for a picture
	looked  time.Time
	closely time.Time // the last look that wants every picture
}

func (w *screenWatch) wantsAll() bool { return time.Since(w.closely) < screenLease }

// screenAhead finds how many pictures to ask for at once. Over a long way
// several are on the road together, which makes a page move smoothly. On a thin
// line they would only wait for each other and come late.
type screenAhead struct {
	n     int
	count int           // answers since n changed
	now   time.Duration // how long one takes lately
	alone time.Duration // and with no other on its way
	rest  time.Time     // no more are tried before this
}

func (a *screenAhead) took(trip time.Duration, at time.Time) {
	a.count++
	a.now += (trip - a.now) / time.Duration(min(a.count, screenTries))
	if a.n > 1 && a.count >= screenDoubts && a.now > a.alone*13/10+20*time.Millisecond {
		a.n, a.count, a.rest = a.n-1, 0, at.Add(screenRest)
	}
	if a.count < screenTries {
		return
	}
	if a.n == 1 || a.now < a.alone {
		a.alone = a.now
	}
	// One more must not make them come quicker than a page needs.
	if a.n < maxScreenAhead && at.After(a.rest) && a.now >= time.Duration(a.n)*screenFrameGap {
		a.n, a.count = a.n+1, 0
	}
}

// screenQueue sends what the user does on a screen in order.
type screenQueue struct {
	events []agentproto.BotScreenEvent
	copied func(string) // wants the text that is selected after them
	under  int          // calls on their way
	series string       // names these calls for their computer
	turn   uint64
	failed bool // one of them did not work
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
		w = &screenWatch{name: rand.Text(), ahead: screenAhead{n: 1}}
		c.screens.watches[key] = w
		w.job = c.followScreen(key, w, closely)
	}
	w.looked = time.Now()
	if closely {
		w.closely = w.looked
	}
	return w.picture
}

// followScreen asks for one picture after the other until nobody looks or
// the screen is closed.
func (c *BotsController) followScreen(key screenKey, w *screenWatch, closely bool) *kongrpc.Scheduled {
	every := previewEvery
	if closely {
		every = screenFrameGap
	}
	return c.askForPictures(key, w, every, func(err error) error {
		if err != nil {
			return err
		}
		if now := w.wantsAll(); now != closely {
			w.job = c.followScreen(key, w, now) // at its own pace
			return kongrpc.ErrJobDone
		}
		for closely && w.helpers < w.ahead.n-1 {
			c.helpFollow(key, w)
		}
		return nil
	})
}

// helpFollow asks for further pictures while the others are on their way.
func (c *BotsController) helpFollow(key screenKey, w *screenWatch) {
	w.helpers++
	c.askForPictures(key, w, screenFrameGap, func(err error) error {
		if err == nil && w.wantsAll() && w.helpers < w.ahead.n {
			return nil
		}
		w.helpers--
		return kongrpc.ErrJobDone
	})
}

// askForPictures asks for a picture again and again. After each answer then
// says, on the main thread, whether to go on.
func (c *BotsController) askForPictures(key screenKey, w *screenWatch, every time.Duration, then func(error) error) *kongrpc.Scheduled {
	return kongrpc.Schedule(kongrpc.Job{Feature: "bot_screen", Every: every, Now: true, Run: func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, screenCallTimeout)
		defer cancel()
		in := agentproto.BotScreenFrameInput{SessionID: key.sessionID, Viewer: w.name, After: w.here.Load(), WaitMs: int(screenWait.Milliseconds())}
		var frame agentproto.BotScreenFrame
		asked := time.Now()
		err := c.host.CallServerNode(ctx, key.serverID, "agent.bots.screens.frame", in, &frame)
		trip := time.Since(asked) - time.Duration(frame.HeldMs)*time.Millisecond
		var picture *image.RGBA
		if err == nil && len(frame.JPEG) > 0 {
			picture = decodeScreen(frame.JPEG)
		}
		next := make(chan error, 1)
		c.host.PostUIUpdate(func() {
			if c.screens.watches[key] != w {
				next <- kongrpc.ErrJobDone
				return
			}
			if picture != nil && frame.Turn != 0 {
				w.ahead.took(trip, time.Now())
			}
			if err = c.showScreen(key, w, in.After, frame, picture, err); !errors.Is(err, kongrpc.ErrJobDone) {
				err = then(err)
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

// showScreen takes the answer to a request for a picture newer than after. It
// returns ErrJobDone when no more are wanted.
func (c *BotsController) showScreen(key screenKey, w *screenWatch, after uint64, frame agentproto.BotScreenFrame, picture *image.RGBA, err error) error {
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
	if frame.Seq != 0 && frame.Seq < after {
		// The browser started again and counts anew.
		w.turn = 0
		w.here.Store(0)
	}
	if frame.Turn == 0 || frame.Turn >= w.turn { // no newer one overtook it
		w.turn = max(w.turn, frame.Turn)
		c.putScreen(key, frame.Screen)
		if !frame.Screen.Open {
			delete(c.screens.watches, key)
			return kongrpc.ErrJobDone
		}
		w.picture.Width, w.picture.Height, w.picture.Pointer = float32(frame.Width), float32(frame.Height), frame.Pointer
	}
	if picture != nil && frame.Seq > w.here.Load() {
		w.here.Store(frame.Seq)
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

const (
	// maxScreenEvents is how many events one call takes.
	maxScreenEvents = 100
	// maxScreenCalls is how many calls are on their way at once.
	maxScreenCalls = 8
)

// UseScreen sends what the user does on a screen they took over. Movements
// that pile up while calls are on their way become one.
func (c *BotsController) UseScreen(serverID, sessionID string, e agentproto.BotScreenEvent) {
	key := c.screenKey(serverID, sessionID)
	q := c.inputTo(key)
	q.add(e)
	c.sendScreenEvents(key, q)
}

func (c *BotsController) inputTo(key screenKey) *screenQueue {
	q := c.screens.inputs[key]
	if q == nil {
		q = &screenQueue{}
		c.screens.inputs[key] = q
	}
	return q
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

// screenCalls is how many calls may be on their way when the next one goes.
func (c *BotsController) screenCalls(key screenKey, q *screenQueue) int {
	w := c.screens.watches[key]
	switch {
	case q.failed, w == nil, w.turn == 0:
		return 1 // their computer does not keep them in order
	case q.copied == nil && !slices.ContainsFunc(q.events, func(e agentproto.BotScreenEvent) bool { return e.Do != "move" && e.Do != "wheel" }):
		return 2 // movements can wait and become one
	}
	return maxScreenCalls
}

func (c *BotsController) sendScreenEvents(key screenKey, q *screenQueue) {
	for (len(q.events) > 0 || q.copied != nil) && q.under < c.screenCalls(key, q) {
		if q.under == 0 {
			q.series, q.turn, q.failed = rand.Text(), 0, false
		}
		q.under++
		q.turn++
		n := min(len(q.events), maxScreenEvents)
		in := agentproto.BotScreenInput{SessionID: key.sessionID, Events: slices.Clone(q.events[:n]), Series: q.series, Turn: q.turn}
		q.events = slices.Delete(q.events, 0, n)
		var copied func(string)
		if len(q.events) == 0 {
			copied, q.copied = q.copied, nil
			in.Copy = copied != nil
		}
		c.host.RunAgentRPC(func() {
			ctx, cancel := context.WithTimeout(context.Background(), screenCallTimeout)
			defer cancel()
			var out agentproto.BotScreenInputResult
			err := c.host.CallServerNode(ctx, key.serverID, "agent.bots.screens.input", in, &out)
			c.host.PostUIUpdate(func() {
				q.under--
				if err != nil {
					// What comes after a lost step would land somewhere else.
					q.failed, q.events, q.copied = true, nil, nil
				}
				if slices.ContainsFunc(in.Events, func(e agentproto.BotScreenEvent) bool { return e.Do == "up" }) {
					q.typing = out.Typing
					c.host.InvalidateAllWindows()
				}
				if copied != nil && out.Copied != "" {
					copied(out.Copied)
				}
				c.sendScreenEvents(key, q)
			})
		})
	}
}

// ScreenTyping reports whether the user's last click went into a field. done
// is false while that is on its way.
func (c *BotsController) ScreenTyping(serverID, sessionID string) (typing, done bool) {
	q := c.screens.inputs[c.screenKey(serverID, sessionID)]
	if q == nil {
		return false, true
	}
	return q.typing, q.under == 0 && len(q.events) == 0
}

// CopyFromScreenAsync returns the text the user selected on a screen, after
// all they did before.
func (c *BotsController) CopyFromScreenAsync(serverID, sessionID string, onDone func(string)) {
	key := c.screenKey(serverID, sessionID)
	q := c.inputTo(key)
	q.copied = onDone
	c.sendScreenEvents(key, q)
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

// InboxAsync says what of a computer goes to the user's bot.
func (c *BotsController) InboxAsync(serverID string, onDone func(agentproto.BotInbox, error)) {
	var out agentproto.BotInbox
	c.call(serverID, "agent.bots.inbox.get", screenCallTimeout, nil, &out, func(err error) { onDone(out, err) })
}

// SetInboxAsync changes what of a computer goes to the user's bot.
func (c *BotsController) SetInboxAsync(serverID string, in agentproto.InboxSetInput, onDone func(agentproto.BotInbox, error)) {
	var out agentproto.BotInbox
	c.call(serverID, "agent.bots.inbox.set", screenCallTimeout, in, &out, func(err error) { onDone(out, err) })
}

// CheckInboxAsync looks for notifications now, or opens the page of that
// Mac's settings where the user lets Kong read them.
func (c *BotsController) CheckInboxAsync(serverID string, openSettings bool, onDone func(agentproto.BotInbox, error)) {
	var out agentproto.BotInbox
	c.call(serverID, "agent.bots.inbox.check", screenCallTimeout, agentproto.InboxCheckInput{OpenSettings: openSettings}, &out, func(err error) { onDone(out, err) })
}

// SaveMailboxAsync adds or changes a mailbox. The computer signs in to it
// first, which takes a while.
func (c *BotsController) SaveMailboxAsync(serverID string, in agentproto.MailAccountInput, onDone func(agentproto.BotInbox, error)) {
	var out agentproto.BotInbox
	c.call(serverID, "agent.bots.mail.save", 65*time.Second, in, &out, func(err error) { onDone(out, err) })
}

// RemoveMailboxAsync makes a computer forget a mailbox.
func (c *BotsController) RemoveMailboxAsync(serverID, id string, onDone func(agentproto.BotInbox, error)) {
	var out agentproto.BotInbox
	c.call(serverID, "agent.bots.mail.remove", screenCallTimeout, agentproto.MailRemoveInput{ID: id}, &out, func(err error) { onDone(out, err) })
}

// ActivityAsync says what a Mac remembers of its screen.
func (c *BotsController) ActivityAsync(serverID string, onDone func(agentproto.BotActivity, error)) {
	var out agentproto.BotActivity
	c.call(serverID, "agent.bots.activity.get", screenCallTimeout, nil, &out, func(err error) { onDone(out, err) })
}

// SetActivityAsync changes what a Mac remembers of its screen.
func (c *BotsController) SetActivityAsync(serverID string, in agentproto.ActivitySetInput, onDone func(agentproto.BotActivity, error)) {
	var out agentproto.BotActivity
	c.call(serverID, "agent.bots.activity.set", screenCallTimeout, in, &out, func(err error) { onDone(out, err) })
}

// CheckActivityAsync looks again whether Kong may see the screen, or has that
// Mac ask the user for it.
func (c *BotsController) CheckActivityAsync(serverID string, openSettings bool, onDone func(agentproto.BotActivity, error)) {
	var out agentproto.BotActivity
	c.call(serverID, "agent.bots.activity.check", screenCallTimeout, agentproto.ActivityCheckInput{OpenSettings: openSettings}, &out, func(err error) { onDone(out, err) })
}

// ForgetActivityAsync makes a Mac forget all of its screen.
func (c *BotsController) ForgetActivityAsync(serverID string, onDone func(agentproto.BotActivity, error)) {
	var out agentproto.BotActivity
	c.call(serverID, "agent.bots.activity.forget", screenCallTimeout, struct{}{}, &out, func(err error) { onDone(out, err) })
}
