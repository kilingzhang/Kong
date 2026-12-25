//go:build !ios && !android

package botbrowser

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"strings"
	"sync"
	"time"
)

// stepWait is how long a step waits for the one before it to arrive.
const stepWait = 5 * time.Second

// userSteps puts what the user does into its order: what they do quickly after
// each other is on its way at the same time.
type userSteps struct {
	mu     sync.Mutex
	series map[string]*series
}

type series struct {
	done   uint64        // the last turn that is over
	busy   bool          // the next one goes on now
	failed bool          // one did not work, so the rest would land somewhere else
	moved  chan struct{} // closed when one of these changes
	used   time.Time
}

func (r *series) move() {
	close(r.moved)
	r.moved = make(chan struct{})
}

// InTurn runs do once the turns of a series before this one are over. They
// count from 1. Without a name it runs do at once.
func (s *Screen) InTurn(ctx context.Context, name string, turn uint64, do func() error) error {
	if name == "" {
		return do()
	}
	u := &s.steps
	u.mu.Lock()
	defer u.mu.Unlock()
	now := time.Now()
	r := u.series[name]
	if r == nil {
		maps.DeleteFunc(u.series, func(_ string, r *series) bool { return !r.busy && now.Sub(r.used) > time.Minute })
		if u.series == nil {
			u.series = map[string]*series{}
		}
		r = &series{moved: make(chan struct{})}
		u.series[name] = r
	}
	r.used = now
	for r.busy || r.done+1 < turn {
		if r.failed {
			break
		}
		moved, late := r.moved, (<-chan time.Time)(nil)
		if !r.busy {
			late = time.After(stepWait)
		}
		u.mu.Unlock()
		var err error
		select {
		case <-moved:
		case <-late:
			err = errors.New("the step before did not arrive")
		case <-ctx.Done():
			err = ctx.Err()
		}
		u.mu.Lock()
		if err != nil {
			return err
		}
	}
	if r.failed || r.done >= turn {
		return errors.New("a step before did not work")
	}
	r.busy = true
	r.move() // those behind it wait for as long as it takes
	u.mu.Unlock()
	err := do()
	u.mu.Lock()
	r.busy, r.done, r.failed, r.used = false, turn, err != nil, time.Now()
	r.move()
	return err
}

// focusTakesText looks at what has the keyboard, also inside a shadow tree or a
// frame of the same website.
const focusTakesText = `(() => {
  let e = document.activeElement;
  for (;;) {
    const inner = e && (e.shadowRoot ? e.shadowRoot.activeElement : e.matches('iframe') && e.contentDocument ? e.contentDocument.activeElement : null);
    if (!inner) break;
    e = inner;
  }
  return !!e && (e.isContentEditable || e.matches('textarea, input:not([type=checkbox]):not([type=radio]):not([type=submit]):not([type=button]):not([type=image]):not([type=reset]):not([type=file])'));
})()`

// Typing reports whether what has the keyboard in the page in front takes text.
func (s *Screen) Typing(ctx context.Context) (bool, error) {
	s.mu.Lock()
	t := s.active
	s.mu.Unlock()
	if t == nil {
		return false, errNoPage
	}
	if d := t.asks(); d != nil {
		return false, dialogWaits(d)
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	var typing bool
	err := t.eval(ctx, focusTakesText, &typing)
	return typing, err
}

// Page returns the website and the address of the page in front.
func (s *Screen) Page() (site, address string) {
	s.mu.Lock()
	t, address := s.active, s.last
	s.mu.Unlock()
	if t != nil {
		t.mu.Lock()
		address = t.url
		t.mu.Unlock()
	}
	return SiteOf(address), address
}

// SiteOf returns the website of an address, such as "https://example.com".
func SiteOf(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme + "://" + u.Host)
}

// Input is something the user does in the picture.
type Input struct {
	Do     string // move, down, up, wheel, key, text, open, back, forward, reload, tab, close, dialog
	X, Y   float64
	DX, DY float64
	Button string // left, middle, right
	Clicks int
	Text   string // typed text, a key such as "Enter", or an address
	Mods   int    // from Mods
	Tab    int
	Yes    bool
}

// Selected returns the text the user selected in the page in front, to copy.
func (s *Screen) Selected(ctx context.Context) (string, error) {
	s.mu.Lock()
	t := s.active
	s.mu.Unlock()
	if t == nil || t.asks() != nil {
		return "", nil
	}
	var text string
	err := t.eval(ctx, `(() => { let d = document, e = d.activeElement; while (e && e.matches('iframe') && e.contentDocument) { d = e.contentDocument; e = d.activeElement } if (e && e.matches('input:not([type=password]), textarea')) try { const t = e.value.slice(e.selectionStart, e.selectionEnd); if (t) return t } catch {} return d.getSelection().toString() })()`, &text)
	return text, err
}

// User does what the user did in the picture, once they have taken over.
func (s *Screen) User(ctx context.Context, in Input) error {
	if !s.userHasIt() {
		return errors.New("take over first")
	}
	if in.Do == "open" {
		address, err := CleanAddress(in.Text)
		if err != nil {
			return err
		}
		return s.open(ctx, address, false)
	}
	t, err := s.front(ctx)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if t.asks() != nil && in.Do != "dialog" && in.Do != "tab" && in.Do != "close" {
		return nil
	}
	x, y := min(max(in.X, 0), ScreenWidth-1), min(max(in.Y, 0), ScreenHeight-1)
	button := in.Button
	if button != "middle" && button != "right" {
		button = "left"
	}
	held := map[string]int{"left": 1, "right": 2, "middle": 4}[button]
	mouse := func(kind string, more map[string]any) error {
		p := map[string]any{"type": kind, "x": x, "y": y, "modifiers": in.Mods}
		for k, v := range more {
			p[k] = v
		}
		return t.step(ctx, "Input.dispatchMouseEvent", p)
	}
	switch in.Do {
	case "move":
		if in.Button != "" {
			return mouse("mouseMoved", map[string]any{"button": button, "buttons": held})
		}
		return mouse("mouseMoved", nil)
	case "down":
		return mouse("mousePressed", map[string]any{"button": button, "buttons": held, "clickCount": max(1, in.Clicks)})
	case "up":
		return mouse("mouseReleased", map[string]any{"button": button, "clickCount": max(1, in.Clicks)})
	case "wheel":
		return mouse("mouseWheel", map[string]any{"deltaX": in.DX, "deltaY": in.DY})
	case "key":
		k, err := parseKey(in.Text)
		if err != nil {
			return err
		}
		mods, _ := k["modifiers"].(int)
		return t.sendKey(ctx, pressed(k["key"].(string), mods|in.Mods))
	case "text":
		return t.step(ctx, "Input.insertText", map[string]any{"text": in.Text})
	case "back":
		return t.history(ctx, -1)
	case "forward":
		return t.history(ctx, 1)
	case "reload":
		return t.call(ctx, "Page.reload", nil, nil)
	case "tab":
		return s.toTab(in.Tab)
	case "close":
		return s.closeTab(ctx, t, Step{Tab: in.Tab})
	case "dialog":
		return s.answer(ctx, t, Step{Yes: in.Yes, Text: in.Text})
	}
	return fmt.Errorf("there is no %s", quote(in.Do))
}
