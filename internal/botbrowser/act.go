//go:build !ios && !android

package botbrowser

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// callTimeout bounds one step in a page, so a page that hangs does not hang
// the bot.
const callTimeout = 30 * time.Second

// Result is what a bot gets back: text, and a picture when it asked for one.
type Result struct {
	Text    string
	Picture []byte // a JPEG
}

// Look is how a bot looks at the page in front.
type Look struct {
	Ref     string // only this part
	Find    string // only lines with this text
	Links   bool   // with the addresses links lead to
	Picture bool   // what it looks like, rather than what it says
}

// Look returns the page in front as text or as a picture.
func (s *Screen) Look(ctx context.Context, how Look) (Result, error) {
	return s.bot(ctx, func(ctx context.Context, t *tab) (Result, error) {
		t.settle(ctx)
		if how.Picture {
			return s.picture(ctx, t, how.Ref)
		}
		lines, err := s.read(ctx, t)
		if err != nil {
			return Result{Text: s.head(ctx, t)}, err
		}
		s.remember(t, lines)
		switch {
		case how.Ref != "":
			if lines = within(lines, how.Ref); lines == nil {
				return Result{}, errStale
			}
		case strings.TrimSpace(how.Find) != "":
			if lines = matching(lines, how.Find); lines == nil {
				return Result{Text: s.head(ctx, t) + "Nothing on this page says " + quote(how.Find) + ".\n"}, nil
			}
		}
		if how.Links {
			lines = withLinks(lines)
		}
		return Result{Text: s.head(ctx, t) + limited(lines, maxPageRunes)}, nil
	})
}

// Read returns the page's text alone, for long reading, from an offset on.
func (s *Screen) Read(ctx context.Context, offset int) (Result, error) {
	return s.bot(ctx, func(ctx context.Context, t *tab) (Result, error) {
		t.settle(ctx)
		if d := t.asks(); d != nil {
			return Result{}, dialogWaits(d)
		}
		var text string
		if err := t.eval(ctx, `(() => { const m = document.querySelector('main, [role=main]'), all = document.body ? document.body.innerText : ''; const t = m ? m.innerText : ''; return t.length > 500 ? t : all })()`, &text); err != nil {
			return Result{}, err
		}
		r := []rune(strings.TrimSpace(text))
		offset = min(max(offset, 0), len(r))
		end := min(offset+maxPageRunes, len(r))
		out := s.head(ctx, t) + string(r[offset:end])
		if end < len(r) {
			out += fmt.Sprintf("\n(%d more characters. Read on with offset %d.)", len(r)-end, end)
		}
		return Result{Text: out}, nil
	})
}

// Open goes to an address, in a new tab when asked or when none is open.
func (s *Screen) Open(ctx context.Context, address string, newTab bool) (Result, error) {
	address, err := CleanAddress(address)
	if err != nil {
		return Result{}, err
	}
	s.acting.Lock()
	defer s.acting.Unlock()
	if s.userHasIt() {
		return Result{}, ErrUserHasIt
	}
	if err := s.open(ctx, address, newTab); err != nil {
		return Result{}, err
	}
	s.mu.Lock()
	t := s.active
	s.mu.Unlock()
	if t == nil {
		return Result{Text: s.noteText()}, nil
	}
	t.settle(ctx)
	return s.report(ctx, t, -1)
}

func (s *Screen) open(ctx context.Context, address string, newTab bool) error {
	s.b.touch()
	s.mu.Lock()
	t := s.active
	s.used = time.Now()
	s.mu.Unlock()
	if t == nil || newTab {
		var err error
		if t, err = s.newTab(ctx); err != nil {
			return err
		}
	}
	return t.navigate(ctx, address)
}

// Step is something to do in the page in front.
type Step struct {
	Do     string // see steps
	Ref    string
	X, Y   *float64 // a spot in the picture, instead of a ref
	Text   string   // to type, to wait for, or to answer a prompt with
	Add    bool     // keep what the field holds
	Submit bool     // press Enter afterwards
	Pick   []string // options to select
	Key    string
	Times  int
	Dir    string // up, down, left, right, top, bottom
	Tab    int    // from 1
	Files  []string
	Yes    bool
	Wait   time.Duration
}

var steps = map[string]func(*Screen, context.Context, *tab, Step) error{
	"click":   (*Screen).click,
	"hover":   (*Screen).hover,
	"type":    (*Screen).typeText,
	"select":  (*Screen).pick,
	"key":     (*Screen).key,
	"scroll":  (*Screen).scroll,
	"back":    func(_ *Screen, ctx context.Context, t *tab, _ Step) error { return t.history(ctx, -1) },
	"forward": func(_ *Screen, ctx context.Context, t *tab, _ Step) error { return t.history(ctx, 1) },
	"reload": func(_ *Screen, ctx context.Context, t *tab, _ Step) error {
		return t.call(ctx, "Page.reload", nil, nil)
	},
	"tab":    func(s *Screen, _ context.Context, _ *tab, st Step) error { return s.toTab(st.Tab) },
	"close":  (*Screen).closeTab,
	"wait":   (*Screen).waitFor,
	"upload": (*Screen).upload,
	"dialog": (*Screen).answer,
}

// Do does one step and tells what came of it.
func (s *Screen) Do(ctx context.Context, st Step) (Result, error) {
	do := steps[st.Do]
	if do == nil {
		return Result{}, fmt.Errorf("there is no action %s", quote(st.Do))
	}
	return s.bot(ctx, func(ctx context.Context, t *tab) (Result, error) {
		d := t.asks()
		if d != nil && st.Do != "dialog" && st.Do != "tab" {
			return Result{}, dialogWaits(d)
		}
		t.mu.Lock()
		visits := t.visits
		t.mu.Unlock()
		if err := do(s, ctx, t, st); err != nil {
			return Result{Text: s.noteText()}, err
		}
		t.settle(ctx)
		s.mu.Lock()
		now := s.active
		s.mu.Unlock()
		switch {
		case now == nil:
			return Result{Text: s.noteText() + "No page is open any more.\n"}, nil
		case now != t:
			select {
			case <-now.ready:
			case <-ctx.Done():
				return Result{}, ctx.Err()
			}
			now.settle(ctx)
			visits = -1
		}
		return s.report(ctx, now, visits)
	})
}

// bot runs one thing a bot does, when the user has not taken over.
func (s *Screen) bot(ctx context.Context, do func(context.Context, *tab) (Result, error)) (Result, error) {
	s.acting.Lock()
	defer s.acting.Unlock()
	if s.userHasIt() {
		return Result{}, ErrUserHasIt
	}
	t, err := s.front(ctx)
	if err != nil {
		return Result{}, err
	}
	select {
	case <-t.ready:
	case <-ctx.Done():
		return Result{}, ctx.Err()
	}
	return do(ctx, t)
}

func (s *Screen) userHasIt() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.user
}

// report tells what the page says now: all of it after a navigation, else
// what changed since the bot looked last.
func (s *Screen) report(ctx context.Context, t *tab, visits int) (Result, error) {
	if d := t.asks(); d != nil {
		return Result{Text: s.head(ctx, t) + s.noteText() + "The page asks " + quote(d.Text) + " and waits. Answer with action dialog.\n"}, nil
	}
	head := s.head(ctx, t)
	lines, err := s.read(ctx, t)
	if err != nil {
		return Result{Text: head + s.noteText()}, err
	}
	t.mu.Lock()
	same := t.visits == visits
	t.mu.Unlock()
	s.mu.Lock()
	before := s.before
	same = same && s.beforeT == t
	s.mu.Unlock()
	s.remember(t, lines)
	head += s.noteText()
	if same {
		if changed, all := news(before, lines); len(changed) == 0 {
			return Result{Text: head + "Nothing changed on the page.\n"}, nil
		} else if !all {
			return Result{Text: head + "Changed on the page:\n" + limited(changed, maxPageRunes)}, nil
		}
	}
	return Result{Text: head + limited(lines, maxPageRunes)}, nil
}

// remember keeps the page as the bot saw it, and forgets the refs of pages
// that are long gone.
func (s *Screen) remember(t *tab, lines []line) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.before, s.beforeT = make([]string, len(lines)), t
	seen := map[string]bool{}
	for i, l := range lines {
		s.before[i] = l.key()
		seen[l.ref] = true
	}
	if len(s.refs) < 5000 {
		return
	}
	for name, node := range s.refs {
		if !seen[name] {
			delete(s.refs, name)
			delete(s.names, node)
		}
	}
}

// head says which page is in front.
func (s *Screen) head(ctx context.Context, t *tab) string {
	t.refresh(ctx)
	st := s.State()
	var sb strings.Builder
	fmt.Fprintf(&sb, "Page: %s\nAddress: %s\n", quote(short(st.Title, 200)), short(st.URL, 1000))
	if len(st.Tabs) > 1 {
		sb.WriteString("Tabs:\n")
		for i, o := range st.Tabs {
			front := ""
			if o.Active {
				front = " (in front)"
			}
			fmt.Fprintf(&sb, "%d. %s %s%s\n", i+1, quote(short(o.Title, 80)), short(o.URL, 200), front)
		}
	}
	return sb.String()
}

func (s *Screen) noteText() string {
	notes := s.takeNotes()
	if len(notes) == 0 {
		return ""
	}
	return "Note: " + strings.Join(notes, "\nNote: ") + "\n"
}

func (s *Screen) node(ref string) (nodeRef, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	node, ok := s.refs[strings.TrimPrefix(strings.TrimSpace(ref), "ref=")]
	if !ok {
		return nodeRef{}, fmt.Errorf("there is no %s on the page. Look at the page for the refs", quote(ref))
	}
	return node, nil
}

func (t *tab) asks() *Dialog {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.dialog
}

// step is a call that a question of the page may hold up: it returns when the
// page asks one, as the call ends only after the answer.
func (t *tab) step(ctx context.Context, method string, params any) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	done := make(chan error, 1)
	go func() {
		defer cancel()
		done <- t.call(ctx, method, params, nil)
	}()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case err := <-done:
			if errors.Is(err, context.DeadlineExceeded) {
				return errors.New("the page did not answer")
			}
			return err
		case <-tick.C:
			if t.asks() != nil {
				return nil
			}
		}
	}
}

func (t *tab) eval(ctx context.Context, expression string, out any) error {
	_, err := t.evaluate(ctx, expression, out)
	return err
}

// evaluate is eval that also tells what the expression threw.
func (t *tab) evaluate(ctx context.Context, expression string, out any) (threw string, err error) {
	world, err := t.isolated(ctx, nodeRef{session: t.session})
	if err != nil {
		return "", err
	}
	var got struct {
		Result struct {
			Value any `json:"value"`
		} `json:"result"`
		Threw struct {
			Text      string `json:"text"`
			Exception struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	}
	if out != nil {
		got.Result.Value = out
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	err = t.call(ctx, "Runtime.evaluate", map[string]any{"expression": expression, "contextId": world, "returnByValue": true, "awaitPromise": true}, &got)
	threw, _, _ = strings.Cut(cmp.Or(got.Threw.Exception.Description, got.Threw.Text), "\n")
	return threw, err
}

func (s *Screen) click(ctx context.Context, t *tab, st Step) error {
	if st.Ref != "" {
		if node, err := s.node(st.Ref); err == nil {
			var tag string
			if _ = t.run(ctx, node, `function() { return this.matches('select') ? 'select' : this.matches('option') ? 'option' : this.matches('input[type=file]') ? 'file' : '' }`, &tag); tag == "select" || tag == "option" {
				return errors.New("choose in a list with action select and the list's ref")
			} else if tag == "file" {
				return errors.New("give a file to this field with action upload")
			}
		}
	}
	at, err := s.aim(ctx, t, st)
	if err != nil {
		return err
	}
	times := max(1, min(st.Times, 3))
	s.view.pointed(at, times)
	return t.press(ctx, at, times)
}

func (t *tab) press(ctx context.Context, at point, times int) error {
	move := map[string]any{"type": "mouseMoved", "x": at.x, "y": at.y}
	if err := t.step(ctx, "Input.dispatchMouseEvent", move); err != nil {
		return err
	}
	for i := 1; i <= times; i++ {
		for _, kind := range []string{"mousePressed", "mouseReleased"} {
			buttons := 0
			if kind == "mousePressed" {
				buttons = 1
			}
			if err := t.step(ctx, "Input.dispatchMouseEvent", map[string]any{"type": kind, "x": at.x, "y": at.y, "button": "left", "buttons": buttons, "clickCount": i}); err != nil {
				return err
			}
			if t.asks() != nil {
				return nil
			}
		}
	}
	return nil
}

func (s *Screen) hover(ctx context.Context, t *tab, st Step) error {
	at, err := s.aim(ctx, t, st)
	if err != nil {
		return err
	}
	s.view.pointed(at, 0)
	return t.step(ctx, "Input.dispatchMouseEvent", map[string]any{"type": "mouseMoved", "x": at.x, "y": at.y})
}

// prepareField focuses a field and selects what it holds, or puts the cursor
// at its end. Fields with a form of their own take their value at once.
const prepareField = `function(keep, text) {
  const own = {date:1, time:1, 'datetime-local':1, month:1, week:1, color:1, range:1};
  let e = this;
  if (!e.matches('input, textarea, select') && !e.isContentEditable) {
    const inner = e.querySelector('input, textarea, [contenteditable=""], [contenteditable=true]');
    if (!inner) return 'This is not a field one can type into.';
    e = inner;
  }
  if (e.matches('select')) return 'Choose in a list with action select.';
  if (e.disabled || e.readOnly) return 'This field cannot be changed now.';
  if (e.matches('input[type=file]')) return 'Give a file to this field with action upload.';
  e.focus();
  if (e.matches('input') && own[e.type]) {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set.call(e, text);
    if (!e.value && text) return 'This field takes ' + ({date:'a date like 2026-12-31', time:'a time like 14:30', 'datetime-local':'a date and time like 2026-12-31T14:30', month:'a month like 2026-12', week:'a week like 2026-W52', color:'a color like #ff8800'}[e.type] || 'a number') + '.';
    e.dispatchEvent(new Event('input', {bubbles: true}));
    e.dispatchEvent(new Event('change', {bubbles: true}));
    return 'done';
  }
  if (e.isContentEditable) {
    const range = document.createRange(), sel = getSelection();
    range.selectNodeContents(e);
    if (keep) range.collapse(false);
    sel.removeAllRanges();
    sel.addRange(range);
    return '';
  }
  if (!keep) e.select();
  else try { e.setSelectionRange(e.value.length, e.value.length) } catch {}
  return '';
}`

func (s *Screen) typeText(ctx context.Context, t *tab, st Step) error {
	if st.Ref != "" {
		node, err := s.node(st.Ref)
		if err != nil {
			return err
		}
		if err := t.on(ctx, node, "DOM.scrollIntoViewIfNeeded", nil, nil); err != nil {
			return errStale
		}
		var answer string
		if err := t.run(ctx, node, prepareField, &answer, st.Add, st.Text); err != nil {
			return err
		}
		if answer != "" && answer != "done" {
			return errors.New(answer)
		}
		if answer == "done" {
			return s.submit(ctx, t, st)
		}
	} else if st.X != nil {
		at, err := s.aim(ctx, t, st)
		if err != nil {
			return err
		}
		s.view.pointed(at, 1)
		if err := t.press(ctx, at, 1); err != nil {
			return err
		}
	}
	if st.Text == "" && !st.Add && st.Ref != "" {
		if err := t.keyPress(ctx, "Backspace"); err != nil {
			return err
		}
	}
	if err := t.write(ctx, st.Text); err != nil {
		return err
	}
	return s.submit(ctx, t, st)
}

func (s *Screen) submit(ctx context.Context, t *tab, st Step) error {
	if !st.Submit {
		return nil
	}
	time.Sleep(50 * time.Millisecond)
	return t.keyPress(ctx, "Enter")
}

// write types short text key by key, as pages that suggest while one types
// expect, and puts in long text at once.
func (t *tab) write(ctx context.Context, text string) error {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if len([]rune(text)) > 120 || strings.ContainsAny(text, "\n\t") {
		return t.step(ctx, "Input.insertText", map[string]any{"text": text})
	}
	for _, r := range text {
		k := string(r)
		if r > 126 {
			if err := t.step(ctx, "Input.insertText", map[string]any{"text": k}); err != nil {
				return err
			}
			continue
		}
		p := keyOf(k)
		p["text"], p["unmodifiedText"] = k, k
		p["type"] = "keyDown"
		if err := t.step(ctx, "Input.dispatchKeyEvent", p); err != nil {
			return err
		}
		delete(p, "text")
		delete(p, "unmodifiedText")
		p["type"] = "keyUp"
		if err := t.step(ctx, "Input.dispatchKeyEvent", p); err != nil {
			return err
		}
	}
	return nil
}

const pickOptions = `function(want) {
  if (!this.matches('select')) return 'This is not a list of the page\'s own. Click it and then the option.';
  if (this.disabled) return 'This list cannot be changed now.';
  const clean = s => s.replace(/\s+/g, ' ').trim().toLowerCase();
  const options = [...this.options], chosen = [];
  for (const w of want) {
    const o = options.find(o => clean(o.label) === clean(w)) || options.find(o => o.value === w) || options.find(o => clean(o.label).includes(clean(w)));
    if (!o) return 'There is no option "' + w + '". The options are: ' + options.slice(0, 60).map(o => o.label.trim()).join(', ');
    if (o.disabled) return '"' + o.label + '" cannot be chosen now.';
    chosen.push(o);
  }
  if (!this.multiple && chosen.length !== 1) return 'Only one option can be chosen here.';
  this.focus();
  for (const o of options) o.selected = chosen.includes(o);
  this.dispatchEvent(new Event('input', {bubbles: true}));
  this.dispatchEvent(new Event('change', {bubbles: true}));
  return '';
}`

func (s *Screen) pick(ctx context.Context, t *tab, st Step) error {
	node, err := s.node(st.Ref)
	if err != nil {
		return err
	}
	if len(st.Pick) == 0 {
		return errors.New("say which options to choose")
	}
	var answer string
	if err := t.run(ctx, node, pickOptions, &answer, st.Pick); err != nil {
		return err
	}
	if answer != "" {
		return errors.New(answer)
	}
	return nil
}

func (s *Screen) key(ctx context.Context, t *tab, st Step) error {
	if st.Ref != "" {
		node, err := s.node(st.Ref)
		if err != nil {
			return err
		}
		if err := t.on(ctx, node, "DOM.focus", nil, nil); err != nil {
			return errors.New("this cannot take keys")
		}
	}
	for range max(1, min(st.Times, 50)) {
		if err := t.keyPress(ctx, st.Key); err != nil {
			return err
		}
	}
	return nil
}

func (s *Screen) scroll(ctx context.Context, t *tab, st Step) error {
	at := point{ScreenWidth / 2, ScreenHeight / 2}
	if st.Ref != "" {
		node, err := s.node(st.Ref)
		if err != nil {
			return err
		}
		if at, err = t.spot(ctx, node); err != nil || st.Dir == "" {
			return err
		}
	}
	dx, dy := 0.0, 0.0
	switch st.Dir {
	case "up":
		dy = -0.85 * ScreenHeight
	case "down", "":
		dy = 0.85 * ScreenHeight
	case "left":
		dx = -0.85 * ScreenWidth
	case "right":
		dx = 0.85 * ScreenWidth
	case "top":
		dy = -1e6
	case "bottom":
		dy = 1e6
	default:
		return errors.New("scroll up, down, left, right, top or bottom")
	}
	for range max(1, min(st.Times, 20)) {
		if err := t.step(ctx, "Input.dispatchMouseEvent", map[string]any{"type": "mouseWheel", "x": at.x, "y": at.y, "deltaX": dx, "deltaY": dy}); err != nil {
			return err
		}
	}
	return nil
}

func (t *tab) history(ctx context.Context, by int) error {
	var got struct {
		Index   int `json:"currentIndex"`
		Entries []struct {
			ID  int64  `json:"id"`
			URL string `json:"url"`
		} `json:"entries"`
	}
	if err := t.call(ctx, "Page.getNavigationHistory", nil, &got); err != nil {
		return err
	}
	i := got.Index + by
	if i < 0 || i >= len(got.Entries) || !webAddress(got.Entries[i].URL) {
		return errors.New("there is no page to go to in that direction")
	}
	return t.call(ctx, "Page.navigateToHistoryEntry", map[string]any{"entryId": got.Entries[i].ID}, nil)
}

func (s *Screen) toTab(n int) error {
	s.mu.Lock()
	if n < 1 || n > len(s.tabs) {
		s.mu.Unlock()
		return fmt.Errorf("there is no tab %d", n)
	}
	s.active = s.tabs[n-1]
	t := s.active
	s.mu.Unlock()
	s.view.show(t)
	s.b.changed(s.id)
	return nil
}

func (s *Screen) closeTab(ctx context.Context, t *tab, st Step) error {
	if st.Tab > 0 {
		s.mu.Lock()
		if st.Tab > len(s.tabs) {
			s.mu.Unlock()
			return fmt.Errorf("there is no tab %d", st.Tab)
		}
		t = s.tabs[st.Tab-1]
		s.mu.Unlock()
	}
	s.mu.Lock()
	if len(s.tabs) == 1 {
		s.last = ""
	}
	s.mu.Unlock()
	if err := t.p.link.closeTab(ctx, t.target); err != nil {
		return err
	}
	for range 100 {
		s.mu.Lock()
		open := slices.Contains(s.tabs, t)
		s.mu.Unlock()
		if !open {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	return nil
}

// waitFor waits for a text to show up, or a while.
func (s *Screen) waitFor(ctx context.Context, t *tab, st Step) error {
	wait := min(st.Wait, 30*time.Second)
	if wait <= 0 {
		wait = 5 * time.Second
		if st.Text != "" {
			wait = 20 * time.Second
		}
	}
	end := time.Now().Add(wait)
	for {
		if st.Text != "" {
			if lines, err := s.read(ctx, t); err == nil && matching(lines, st.Text) != nil {
				return nil
			}
		}
		left := time.Until(end)
		if left <= 0 {
			if st.Text != "" {
				s.note(quote(st.Text) + " did not show up.")
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.p.link.closed():
			return errGone
		case <-time.After(min(left, 500*time.Millisecond)):
		}
		if t.asks() != nil || s.userHasIt() {
			return nil
		}
	}
}

// upload gives files to a file field, or to the one a button asks with.
func (s *Screen) upload(ctx context.Context, t *tab, st Step) error {
	if len(st.Files) == 0 {
		return errors.New("say which files")
	}
	chooser := func() nodeRef {
		t.mu.Lock()
		defer t.mu.Unlock()
		return t.chooser
	}
	var node nodeRef
	if st.Ref != "" {
		var err error
		if node, err = s.node(st.Ref); err != nil {
			return err
		}
		var field bool
		if err := t.run(ctx, node, `function() { return this.matches('input[type=file]') }`, &field); err != nil {
			return err
		}
		if !field {
			t.mu.Lock()
			t.chooser = nodeRef{}
			t.mu.Unlock()
			at, err := s.aim(ctx, t, st)
			if err != nil {
				return err
			}
			s.view.pointed(at, 1)
			if err := t.press(ctx, at, 1); err != nil {
				return err
			}
			for range 60 {
				if node = chooser(); node.id != 0 {
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
		}
	} else {
		node = chooser()
	}
	if node.id == 0 {
		return errors.New("the page did not ask for a file. Give the ref of its file field or its upload button")
	}
	err := t.on(ctx, node, "DOM.setFileInputFiles", map[string]any{"files": st.Files}, nil)
	if err != nil && strings.Contains(err.Error(), "multiple") {
		return errors.New("this field takes only one file")
	}
	t.mu.Lock()
	t.chooser = nodeRef{}
	t.mu.Unlock()
	return err
}

func (s *Screen) answer(ctx context.Context, t *tab, st Step) error {
	if t.asks() == nil {
		return errors.New("the page does not ask anything")
	}
	params := map[string]any{"accept": st.Yes}
	if st.Text != "" {
		params["promptText"] = st.Text
	}
	if err := t.call(ctx, "Page.handleJavaScriptDialog", params, nil); err != nil {
		return err
	}
	t.mu.Lock()
	t.dialog = nil
	t.mu.Unlock()
	return nil
}

func (s *Screen) picture(ctx context.Context, t *tab, ref string) (Result, error) {
	head := s.head(ctx, t)
	if d := t.asks(); d != nil {
		return Result{Text: head}, dialogWaits(d)
	}
	if ref != "" {
		node, err := s.node(ref)
		if err != nil {
			return Result{}, err
		}
		if _, err := t.spot(ctx, node); err != nil {
			return Result{}, err
		}
	}
	raw, err := t.photo(ctx)
	if err != nil {
		return Result{}, err
	}
	return Result{Text: head + s.noteText() + fmt.Sprintf("The picture is %d by %d.\n", ScreenWidth, ScreenHeight), Picture: raw}, nil
}
