//go:build !ios && !android

package botbrowser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"sync"
	"time"
)

// watchKeep is how long pictures go on after the last watcher asked for one.
const watchKeep = 8 * time.Second

// view is the live picture of a screen, taken only while someone looks.
type view struct {
	mu    sync.Mutex
	tab   *tab // whose pictures come in
	until time.Time
	on    bool
	seq   uint64
	jpeg  []byte
	point Pointer
	wake  chan struct{} // closed when there is something new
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

// Frame returns the newest picture of the screen, a JPEG, once there is one
// newer than after. It returns the old one when nothing changed for wait, or
// when only the bot's pointer moved.
func (s *Screen) Frame(ctx context.Context, after uint64, wait time.Duration) (jpeg []byte, seq uint64, err error) {
	s.mu.Lock()
	t := s.active
	s.mu.Unlock()
	if t == nil {
		return nil, 0, errNoPage
	}
	s.b.touch()
	v := &s.view
	v.mu.Lock()
	v.until = time.Now().Add(watchKeep + wait)
	if !v.on || v.tab != t {
		v.on, v.tab = true, t
		go v.start(t)
	}
	if v.seq > after && v.jpeg != nil {
		defer v.mu.Unlock()
		return v.jpeg, v.seq, nil
	}
	if v.wake == nil {
		v.wake = make(chan struct{})
	}
	wake := v.wake
	v.mu.Unlock()
	select {
	case <-wake:
	case <-time.After(wait):
	case <-t.p.link.closed():
		return nil, 0, errGone
	case <-ctx.Done():
		return nil, 0, ctx.Err()
	}
	v.mu.Lock()
	defer v.mu.Unlock()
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
			v.seq++
			v.jpeg = picture
		}
	}
	if v.jpeg == nil {
		return nil, 0, errors.New("the page has no picture yet")
	}
	return v.jpeg, v.seq, nil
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
		v.seq++
		v.jpeg = picture
		v.news()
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
