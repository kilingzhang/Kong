//go:build !ios && !android

package botbrowser

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Element is what is known about something a bot wants to use, for whoever
// decides whether it may.
type Element struct {
	Role, Name string
	Page       string // the address of the page
	Site       string // the website the element is from, such as "https://example.com"
	Link       string // where it leads
	Tag, Type  string
	Field      bool   // it takes text
	Opens      bool   // it only shows or hides a part of the page
	Submits    bool   // it sends a form
	Search     bool   // its form only searches
	Sends      string // where the form goes
	Form       string // the form's fields and what they hold
	Around     string // the text next to it
}

// Target names an element: by its ref, or by its place in the picture. An
// empty one is what has the keyboard.
type Target struct {
	Ref  string
	X, Y *float64
}

const describe = `function() {
  const clean = (s, n) => (s || '').replace(/\s+/g, ' ').trim().slice(0, n);
  const roles = {a: 'link', button: 'button', select: 'combobox', textarea: 'textbox', summary: 'expander', iframe: 'frame'};
  const tag = this.tagName.toLowerCase(), type = (this.getAttribute('type') || '').toLowerCase();
  const inputs = {checkbox: 'checkbox', radio: 'radio', submit: 'button', button: 'button', image: 'button', reset: 'button', range: 'slider', file: 'file field'};
  const out = {tag, type, page: location.href, site: location.origin};
  const control = this.closest('a[href], button, input, select, textarea, summary, label, [role], [onclick]') || this;
  const ctag = control.tagName.toLowerCase();
  out.role = control.getAttribute('role') || (ctag === 'input' ? inputs[control.type] || 'textbox' : roles[ctag]) || ctag;
  out.name = clean(control.getAttribute('aria-label') || control.innerText || control.title || control.alt || control.placeholder || (['submit', 'button', 'reset'].includes(control.type) ? control.value : ''), 300);
  out.field = this.isContentEditable || this.matches('textarea, input:not([type=checkbox]):not([type=radio]):not([type=submit]):not([type=button]):not([type=image]):not([type=reset]):not([type=file])');
  out.opens = control.matches('summary, [aria-expanded], [aria-haspopup]:not([aria-haspopup=false]), [role=tab]');
  const a = this.closest('a[href]');
  if (a) out.link = a.href;
  const button = this.closest('button, input[type=submit], input[type=image]');
  const form = (button && button.form) || this.form || this.closest('form');
  if (form) {
    out.submits = !!button && (button.type === 'submit' || button.type === 'image');
    out.sends = (button && button.getAttribute('formaction')) ? button.formAction : form.action;
    const fields = [], texts = [];
    for (const e of form.elements) {
      if (fields.length >= 40 || !e.matches('input, select, textarea') || ['hidden', 'submit', 'button', 'image', 'reset'].includes(e.type)) continue;
      if (e.matches('textarea, input:not([type=checkbox]):not([type=radio])')) texts.push(e);
      if ((e.type === 'radio' || e.type === 'checkbox') && !e.checked) continue;
      const label = clean((e.labels && e.labels[0] && e.labels[0].innerText) || e.getAttribute('aria-label') || e.placeholder || e.name, 80);
      let value = e.matches('select') ? [...e.selectedOptions].map(o => o.label).join(', ') : e.type === 'checkbox' || e.type === 'radio' ? 'chosen' : e.value;
      if (e.type === 'password') value = value ? '(hidden)' : '';
      fields.push(label + ': ' + clean(value, 200));
    }
    out.form = fields.join('\n');
    const get = ((button && button.getAttribute('formmethod')) || form.method) === 'get';
    out.search = texts.every(e => e.type !== 'password') && (form.matches('[role=search]') || !!form.closest('[role=search], search') || texts.some(e => e.type === 'search') || get && texts.length === 1);
  }
  let box = this;
  while (box.parentElement && (box.innerText || '').trim().length < 80 && box.parentElement !== document.body) box = box.parentElement;
  out.around = clean(box.innerText, 600);
  return out;
}`

// findTarget finds an element by its place or by the focus, also in frames of the
// same website.
const findTarget = `(x, y) => {
  let d = document, e = null;
  for (;;) {
    e = x === null ? d.activeElement : d.elementFromPoint(x, y);
    while (e && e.shadowRoot) {
      const inner = x === null ? e.shadowRoot.activeElement : e.shadowRoot.elementFromPoint(x, y);
      if (!inner || inner === e) break;
      e = inner;
    }
    if (!e || !e.matches('iframe') || !e.contentDocument) return e;
    if (x !== null) { const r = e.getBoundingClientRect(); x -= r.left + e.clientLeft; y -= r.top + e.clientTop }
    d = e.contentDocument;
  }
}`

// Element describes an element of the page in front.
func (s *Screen) Element(ctx context.Context, at Target) (Element, error) {
	s.mu.Lock()
	t := s.active
	s.mu.Unlock()
	if t == nil {
		return Element{}, errNoPage
	}
	if d := t.asks(); d != nil {
		return Element{}, dialogWaits(d)
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	var e Element
	if at.Ref == "" {
		x, y := "null", "null"
		if at.X != nil && at.Y != nil {
			x, y = strconv.FormatFloat(*at.X, 'f', 1, 64), strconv.FormatFloat(*at.Y, 'f', 1, 64)
		}
		err := t.eval(ctx, "(() => { const e = ("+findTarget+")("+x+", "+y+"); return e ? ("+describe+").call(e) : {} })()", &e)
		return e, err
	}
	node, err := s.node(at.Ref)
	if err != nil {
		return Element{}, err
	}
	if err := t.run(ctx, node, describe, &e); err != nil {
		return Element{}, err
	}
	var ax struct {
		Nodes []*axNode `json:"nodes"`
	}
	_ = t.on(ctx, node, "Accessibility.getPartialAXTree", map[string]any{"fetchRelatives": false}, &ax)
	if len(ax.Nodes) > 0 && !ax.Nodes[0].Ignored {
		e.Role = ax.Nodes[0].Role.text()
		if name := ax.Nodes[0].Name.text(); name != "" {
			e.Name = short(name, maxNameRunes)
		}
	}
	return e, nil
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
