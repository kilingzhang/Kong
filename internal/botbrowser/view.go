//go:build !ios && !android

package botbrowser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"sync"
	"time"
)

const (
	// watchKeep is how long pictures go on after the last watcher asked for one.
	watchKeep = 8 * time.Second
	// pictureLost is when a picture that has not arrived is sent once more.
	pictureLost = 3 * time.Second
)

// view is the live picture of a screen, taken only while someone looks.
type view struct {
	mu       sync.Mutex
	tab      *tab // whose pictures come in
	until    time.Time
	on       bool
	seq      uint64
	jpeg     []byte
	point    Pointer
	told     uint64        // counts what is new: pictures, and where the bot points
	wake     chan struct{} // closed when there is something new
	watchers map[string]*watcher
}

// Watch asks for what is new on a screen, and waits for it.
type Watch struct {
	// Who names a watcher that asks several times at once. Each of its
	// answers brings something the others did not. Without a name, After
	// says all the watcher knows.
	Who   string
	After uint64 // the newest picture that arrived there
	Wait  time.Duration
}

// Frame answers a Watch.
type Frame struct {
	JPEG []byte // nil when the watcher has it, or it is on its way there
	Seq  uint64 // the newest picture
	// Turn numbers the answers to one watcher, which can overtake each other.
	Turn uint64
	Held time.Duration // how long there was nothing new
}

// watcher is what someone who looks at a screen was told.
type watcher struct {
	has  uint64    // the newest picture that arrived there
	sent uint64    // the newest one on its way
	at   time.Time // when that left
	told uint64    // how much of what is new they know
	turn uint64
	used time.Time
}

// watcher returns what the one who asks q knows. v is locked.
func (v *view) watcher(q Watch) *watcher {
	after := q.After
	if after > v.seq {
		after = 0 // a picture of a browser that ended
	}
	if q.Who == "" {
		return &watcher{has: after, sent: after, told: v.told}
	}
	now := time.Now()
	w := v.watchers[q.Who]
	if w == nil {
		maps.DeleteFunc(v.watchers, func(_ string, w *watcher) bool { return now.Sub(w.used) > time.Minute })
		if v.watchers == nil {
			v.watchers = map[string]*watcher{}
		}
		w = &watcher{sent: after}
		v.watchers[q.Who] = w
	}
	w.has, w.used = max(w.has, after), now
	return w
}

// upToDate reports whether w knows all there is. v is locked.
func (w *watcher) upToDate(v *view) bool { return w.told == v.told && w.sent >= v.seq }

// answer tells w what is new. v is locked.
func (w *watcher) answer(v *view) Frame {
	w.turn++
	w.told = v.told
	f := Frame{Seq: v.seq, Turn: w.turn}
	if lost := w.has < v.seq && time.Since(w.at) > pictureLost; lost || w.sent != v.seq {
		f.JPEG, w.sent, w.at = v.jpeg, v.seq, time.Now()
	}
	return f
}

// Pointer is where a bot pointed last, so that watchers can follow it.
type Pointer struct {
	X, Y float64
	// Clicks counts its clicks.
	Clicks int
	On     bool
}

// pointed tells the watchers where the bot points now.
func (v *view) pointed(at point, clicks int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.point = Pointer{X: at.x, Y: at.y, Clicks: v.point.Clicks + clicks, On: true}
	v.news()
}

// news wakes the watchers. v is locked.
func (v *view) news() {
	v.told++
	if v.wake != nil {
		close(v.wake)
		v.wake = nil
	}
}

// Pointer says where the bot points. It is off on a page it has not touched.
func (s *Screen) Pointer() Pointer {
	s.view.mu.Lock()
	defer s.view.mu.Unlock()
	return s.view.point
}

func (s *Screen) watched() bool {
	s.view.mu.Lock()
	defer s.view.mu.Unlock()
	return time.Now().Before(s.view.until)
}

// Frame answers q with the newest picture of the screen, a JPEG, or with where
// the bot points now. When nothing changes, it says so after q.Wait.
func (s *Screen) Frame(ctx context.Context, q Watch) (Frame, error) {
	begin := time.Now()
	s.mu.Lock()
	t := s.active
	s.mu.Unlock()
	if t == nil {
		return Frame{}, errNoPage
	}
	s.b.touch()
	v := &s.view
	v.mu.Lock()
	defer v.mu.Unlock()
	v.until = begin.Add(watchKeep + q.Wait)
	if !v.on || v.tab != t {
		v.on, v.tab = true, t
		go v.start(t)
	}
	w := v.watcher(q)
	for over := time.After(q.Wait); v.jpeg == nil || w.upToDate(v); {
		more, err := v.next(ctx, t, over)
		if err != nil {
			return Frame{}, err
		}
		if !more || v.jpeg == nil {
			break
		}
	}
	if v.jpeg == nil && v.tab == t {
		// Live pictures that begin while a page loads can fail to come.
		v.mu.Unlock()
		picture, err := t.photo(ctx)
		if err == nil {
			v.stop(t)
			v.start(t)
		}
		v.mu.Lock()
		if err == nil && v.jpeg == nil && v.tab == t {
			v.put(picture)
		}
	}
	if v.jpeg == nil {
		return Frame{}, errors.New("the page has no picture yet")
	}
	f := w.answer(v)
	f.Held = time.Since(begin)
	return f, nil
}

// next waits for something new and reports false when over came first. v is
// locked, only not while it waits.
func (v *view) next(ctx context.Context, t *tab, over <-chan time.Time) (bool, error) {
	if v.wake == nil {
		v.wake = make(chan struct{})
	}
	wake := v.wake
	v.mu.Unlock()
	defer v.mu.Lock()
	select {
	case <-wake:
		return true, nil
	case <-over:
		return false, nil
	case <-t.p.link.closed():
		return false, errGone
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

// put takes a new picture. v is locked.
func (v *view) put(picture []byte) {
	v.seq++
	v.jpeg = picture
	v.news()
}

// photo takes one picture of the screen.
func (t *tab) photo(ctx context.Context) ([]byte, error) {
	if d := t.asks(); d != nil {
		return nil, dialogWaits(d)
	}
	var got struct {
		Data string `json:"data"`
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	if err := t.call(ctx, "Page.captureScreenshot", map[string]any{"format": "jpeg", "quality": 75, "optimizeForSpeed": true}, &got); err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(got.Data)
}

func (v *view) start(t *tab) {
	ctx, cancel := context.WithTimeout(context.Background(), setupTimeout)
	defer cancel()
	select {
	case <-t.ready:
	case <-ctx.Done():
		return
	}
	_ = t.call(ctx, "Page.bringToFront", nil, nil)
	_ = t.call(ctx, "Page.startScreencast", map[string]any{"format": "jpeg", "quality": 70, "maxWidth": ScreenWidth, "maxHeight": ScreenHeight, "everyNthFrame": 1}, nil)
}

func (v *view) stop(t *tab) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = t.call(ctx, "Page.stopScreencast", nil, nil)
}

// show moves the picture to the tab that is in front now.
func (v *view) show(t *tab) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.point.On = false
	if !v.on || v.tab == t {
		return
	}
	if v.tab != nil {
		go v.stop(v.tab)
	}
	v.tab, v.on, v.jpeg = t, t != nil, nil
	if t != nil {
		go v.start(t)
	}
}

// restart begins the pictures anew, after the browser stopped them.
func (v *view) restart() {
	v.mu.Lock()
	v.on, v.tab = false, nil
	v.mu.Unlock()
}

func (v *view) frame(t *tab, params json.RawMessage) {
	var e struct {
		Data      string `json:"data"`
		SessionID int64  `json:"sessionId"`
	}
	if json.Unmarshal(params, &e) != nil {
		return
	}
	picture, err := base64.StdEncoding.DecodeString(e.Data)
	v.mu.Lock()
	mine := v.on && v.tab == t
	over := mine && time.Now().After(v.until)
	if over {
		v.on, v.tab = false, nil
	}
	if mine && err == nil {
		v.put(picture)
	}
	v.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		// The next picture comes after this answer.
		_ = t.call(ctx, "Page.screencastFrameAck", map[string]any{"sessionId": e.SessionID}, nil)
		if over {
			v.stop(t)
		}
	}()
}
