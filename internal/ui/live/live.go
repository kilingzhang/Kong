// Package live has the interface follow Kong's state, which is plain fields
// of the controllers. They announce a change with Changed; what a view reads
// through this package is then read again, and drawn again only if it differs.
// See docs/specs/interface-engine.md.
package live

import (
	"io"
	"os"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var changes ui.Signal[uint64]

// Every handler of the interface may have changed state, so each announces it,
// but for one that says it did not (Quiet).
func init() { ui.AfterHandlers(Changed) }

// Quiet has the handler that runs announce nothing, as one that runs with every
// move of the pointer: what it changed is in a signal, or shows only in what the
// handler draws again itself.
//
//	view.OnPinch(func(ev ui.Pinch) {
//		zoom.Set(zoom.Peek() * ev.Scale)
//		live.Quiet()
//	})
func Quiet() { ui.SkipAfterHandlers() }

// Changed announces that state changed, for what is no handler of the interface
// (work posted from elsewhere). Call it on the interface thread.
func Changed() {
	drop()
	round++
	settle()
	changes.Update(func(n uint64) uint64 { return n + 1 })
}

// settling says that the Syncs run, before a change is announced, and step
// counts them, as each may change state for the next.
var (
	settling bool
	step     uint64
)

func settle() {
	was := settling
	settling = true
	defer func() { settling = was }()
	step++
	for _, s := range syncs {
		if s.in.stands() {
			s.run()
			step++
		}
	}
}

// Of returns a function telling what fn tells, which whatever shows it follows
// as state changes:
//
//	title := live.Of(func() string { return s.title(id) })
//	ui.Text(title)
//
// A handler calls it for the value at that moment.
func Of[T any](fn func() T) func() T {
	return func() T {
		changes.Get()
		return outside(fn)
	}
}

// Memo is Of for what takes work to tell and is asked for in many places: fn
// runs once as state changes, and all of them get what it told. A Sync gets
// that too, and a handler from before what it changed itself.
func Memo[T any](fn func() T) func() T {
	// Never the same, as what it told may point to state that changed in place.
	shown := ui.NewMemoFunc(func() T {
		changes.Get()
		return outside(fn)
	}, func(_, _ T) bool { return false })
	// For the Syncs, which run before the views hear of a change.
	var now T
	var at uint64
	return func() T {
		if !settling {
			return shown.Get()
		}
		if at != step {
			now, at = outside(fn), step
		}
		return now
	}
}

// Style is a style that follows state. Use the states of style (Hover, Pressed,
// Checked, Focused) for what the pointer and the keyboard do.
func Style(fn func() style.Attr) style.Attr { return style.Dynamic(Of(fn)) }

// Show makes one part of a view while cond holds and the other, if given, while
// it does not. Each is a View.
func Show(cond func() bool, then func(), otherwise ...func()) {
	in := making
	parts := make([]func(), len(otherwise))
	for i, fn := range otherwise {
		parts[i] = func() { newPart(in, func() bool { return !cond() }, fn) }
	}
	ui.Show(Of(cond), func() { newPart(in, cond, then) }, parts...)
}

// View makes a part of a view, and makes it anew when something changed that it
// read with Read while it was made. The rest of the view stays as it is, and to
// who looks at it the part does too: it scrolls where it did, a press on it
// goes on, its colors move from what they were, and a menu opened in it stays
// open (ui.InPlaceOn). A text selected in it does not stay selected.
func View(view func()) { newPart(making, nil, view) }

// part is a View, or what Show shows.
type part struct {
	c *ui.Context
	// in is the part it is in, nil for none that is known.
	in *part
	// holds is the condition it shows under, nil for none.
	holds func() bool
	// reads tell of each thing it read whether that is still the same.
	reads []func() bool
	// checks tell of the reads where they are and whether what they tell
	// settles, for unsteady.
	checks []check
	// over says it was made anew since: what it left goes in a moment.
	over bool
	// looked is the round stood was found in.
	looked uint64
	stood  bool
}

func newPart(in *part, holds func() bool, view func()) {
	p, made := new(part), 0
	ui.InPlaceOn(Of(func() int {
		if !p.same() {
			made++
		}
		return made
	}), func(int) {
		p.over = true
		p = &part{c: ui.Current(), in: in, holds: holds}
		ui.Untrack(func() struct{} {
			was := making
			making = p
			defer func() { making = was }()
			view()
			if at := p.unsteady(); at != "" {
				panic("live: what this view reads is never the same, so it would be made anew with every change: " + at)
			}
			return struct{}{}
		})
	})
}

// tested has a test find a Read of something made anew each time it is asked
// for, such as a pointer to a copy.
var tested = strings.HasSuffix(os.Args[0], ".test")

// check is what a test looks at of a read.
type check struct {
	where string
	// settles reports whether it tells the same twice in a row.
	settles func() bool
}

// unsteady tells where the first read is that tells something else each time. One
// that only changed while the view was made, as by what goes on beside the
// window, is none.
func (p *part) unsteady() string {
	for i, c := range p.checks {
		if !p.reads[i]() && !c.settles() {
			return c.where
		}
	}
	return ""
}

func (p *part) same() bool {
	for _, same := range p.reads {
		if !same() {
			return false
		}
	}
	return true
}

// round counts the times state changed.
var round uint64

// stands reports whether p stays as it is now that state changed: it neither
// goes nor is made anew, and nor does what it is in.
func (p *part) stands() bool {
	if p == nil {
		return true
	}
	for q := p; q != nil; q = q.in {
		if q.over {
			return false
		}
	}
	if p.looked != round {
		p.looked, p.stood = round, p.in.stands()
		if p.stood {
			// It looks at the window it is in, whichever the change came from.
			p.c.Do(func() { p.stood = (p.holds == nil || p.holds()) && p.same() })
		}
	}
	return p.stood
}

// making is the View being made, nil for none.
var making *part

// Read tells what fn tells now. The View around it is made anew once that
// changes, which spares a view the functions of Of where it goes by a value in
// more ways than showing it:
//
//	live.View(func() {
//		s := live.Read(func() Session { return ctl.session(id) })
//		if s.Archived { … }
//	})
//
// In a handler it only tells. A View with a text input or a scroll view is
// better off with Of, as those start over with it, though for the focus, the
// caret and the place they were at.
func Read[T any](fn func() T) T {
	v := outside(fn)
	if making != nil {
		told := asItIs(v)
		note(func() bool { return unchanged(told, fn()) }, func() bool { return unchanged(asItIs(fn()), fn()) })
	}
	return v
}

// caller is the place in the code that asked this package.
func caller() string {
	at := make([]uintptr, 8)
	frames := runtime.CallersFrames(at[:runtime.Callers(3, at)])
	for {
		f, more := frames.Next()
		if !strings.HasSuffix(f.File, "live/live.go") || !more {
			return f.File + ":" + strconv.Itoa(f.Line)
		}
	}
}

// asItIs is v as it is now, for comparing later: a list may be changed in place,
// and so may a record behind a pointer.
func asItIs[T any](v T) T {
	copied(reflect.ValueOf(&v).Elem())
	return v
}

// copied puts copies in place of the list and the records v leads to.
func copied(v reflect.Value) {
	switch v.Kind() {
	case reflect.Slice:
		if v.Len() == 0 {
			return
		}
		c := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		reflect.Copy(c, v)
		if of := v.Type().Elem(); of.Kind() == reflect.Pointer && record(of.Elem()) {
			for i := range c.Len() {
				copied(c.Index(i))
			}
		}
		v.Set(c)
	case reflect.Pointer:
		if !v.IsNil() && record(v.Type().Elem()) {
			c := reflect.New(v.Type().Elem())
			c.Elem().Set(v.Elem())
			v.Set(c)
		}
	case reflect.Struct:
		for i := range v.NumField() {
			if f := v.Field(i); f.Kind() == reflect.Pointer && record(f.Type().Elem()) {
				copied(reflect.NewAt(f.Type(), f.Addr().UnsafePointer()).Elem())
			}
		}
	}
}

// Which is Read for a pointer to something that is changed in place: the View is
// made anew once it is another one, and not as what it says changes, which the
// functions of Of in the View then read by themselves:
//
//	e := live.Which(func() *Entry { return store.Get(id) })
//	ui.Text(live.Of(func() string { return e.Title }))
func Which[T any](fn func() *T) *T {
	v := outside(fn)
	if making != nil {
		note(func() bool { return fn() == v }, func() bool { return fn() == fn() })
	}
	return v
}

// note has the View being made look at a read again. settles is for a check.
func note(same, settles func() bool) {
	p := making
	if tested {
		p.checks = append(p.checks, check{caller(), settles})
	}
	p.reads = append(p.reads, same)
}

// Pair is Read for a function telling two values.
func Pair[A, B any](fn func() (A, B)) (A, B) {
	type both struct {
		a A
		b B
	}
	v := Read(func() both { a, b := fn(); return both{a, b} })
	return v.a, v.b
}

// Triple is Read for a function telling three values.
func Triple[A, B, C any](fn func() (A, B, C)) (A, B, C) {
	type all struct {
		a A
		b B
		c C
	}
	v := Read(func() all { a, b, c := fn(); return all{a, b, c} })
	return v.a, v.b, v.c
}

// outside runs fn as no part of the View being made: what it reads itself is
// looked at again with it.
func outside[T any](fn func() T) T {
	if making == nil {
		return fn()
	}
	was := making
	making = nil
	defer func() { making = was }()
	return fn()
}

// Part makes a part of a view anew when one of its inputs changed, for a part
// given values.
func Part(inputs func() []any, view func()) {
	View(func() {
		Read(inputs)
		view()
	})
}

// From makes a part of a view of a plain value of the state, and anew as the
// value changes, for a small part that shows several things of it:
//
//	live.From(func() round { return ctl.round(id) }, func(r round) { … })
func From[T any](of func() T, view func(T)) { View(func() { view(Read(of)) }) }

// Keep is state that a view has for itself, such as whether something in it is
// folded out. It begins as first tells, or else as the zero value, and stays for
// as long as a view that asked for it shows, also when that is made anew:
//
//	open := live.Keep[bool]("details-" + id)
//
// Views of a window that ask with the same key have the same state, so a view
// that there may be several of names itself in it. State with a Close is closed
// once its last view went.
func Keep[T any](key any, first ...func() T) *T {
	at := place{ui.Current(), key, reflect.TypeFor[T]()}
	k := kept[at]
	if k == nil || k.gone(at) {
		v := new(T)
		for _, fn := range first {
			*v = outside(fn)
		}
		k = &keep{state: v}
		kept[at] = k
	}
	k.views++
	ui.OnCleanup(func() {
		k.views--
		k.left = at.c.Frames()
		if c, ok := k.state.(io.Closer); ok && k.views == 0 {
			at.c.After(closesIn, func() {
				if k.views == 0 && kept[at] == k {
					delete(kept, at)
					c.Close()
				}
			})
		}
	})
	return k.state.(*T)
}

// drop forgets the state no view has any more.
func drop() {
	for at, k := range kept {
		if !k.gone(at) {
			continue
		}
		delete(kept, at)
		if c, ok := k.state.(io.Closer); ok {
			c.Close()
		}
	}
}

// kept is what Keep keeps.
//
//archlint:allow ARCH-GLOBAL-MAP state of the views there are, dropped in the frame after the last one goes
var kept = map[place]*keep{}

type place struct {
	c   *ui.Context
	key any
	of  reflect.Type
}

type keep struct {
	state any
	// views counts those that have it, and left the frames the window had shown
	// when the last one went: one made anew asks for it again before the next.
	views int
	left  uint64
}

// closesIn is how long state with a Close stays without a view.
const closesIn = 100 * time.Millisecond

// gone reports whether no view has it and none will ask for it again.
func (k *keep) gone(at place) bool { return k.views == 0 && k.left != at.c.Frames() }

// List is ui.List for items of the state: a row for each, made while it is in
// view, and each a View of its item. A row stays with its key, which is unique,
// and goes on where it was when its item changed (see View).
//
//	live.List(ctl.branches, func(b Branch) string { return b.Name }, func(b Branch, r ui.ListRow) { … })
func List[T any, K comparable](items func() []T, key func(T) K, row func(item T, r ui.ListRow)) *ui.ListElement[K, K] {
	return Rows(items, key, func(_ K, item func() T, r ui.ListRow) { row(Read(item), r) })
}

// Rows is Each for the many items that are not all in view, in a ui.List: a part
// is made while it is in view.
func Rows[T any, K comparable](items func() []T, key func(T) K, part func(key K, item func() T, r ui.ListRow)) *ui.ListElement[K, K] {
	in := making
	keys, of := keyed(items, key)
	return ui.List(keys, func(k K) K { return k }, func(k K, r ui.ListRow) {
		newPart(in, nil, func() { part(k, of(k), r) })
	})
}

// Each makes a part for each item of the state, for the few that are all in
// view. A part stays with its key, which is unique, and moves with it; item
// tells the item as it is now.
func Each[T any, K comparable](items func() []T, key func(T) K, part func(key K, item func() T)) {
	in := making
	keys, of := keyed(items, key)
	ui.For(keys, func(k K) K { return k }, func(k K) {
		newPart(in, nil, func() { part(k, of(k)) })
	})
}

// keyed are the keys of items, and what tells the item of a key.
func keyed[T any, K comparable](items func() []T, key func(T) K) (keys *ui.Memo[[]K], of func(K) func() T) {
	type all struct {
		keys []K
		of   map[K]T
	}
	read := func() all {
		list := outside(items)
		a := all{make([]K, len(list)), make(map[K]T, len(list))}
		for i, it := range list {
			a.keys[i] = key(it)
			a.of[a.keys[i]] = it
		}
		return a
	}
	// Never the same, as an item may differ under the same key.
	now := ui.NewMemoFunc(func() all {
		changes.Get()
		return read()
	}, func(_, _ all) bool { return false })
	// For the Syncs, which run before the rows hear of a change.
	var next all
	var at uint64
	item := func(k K) (T, bool) {
		if !settling {
			it, ok := now.Get().of[k]
			return it, ok
		}
		if at != round {
			next, at = read(), round
		}
		it, ok := next.of[k]
		return it, ok
	}
	keys = ui.NewMemoFunc(func() []K { return now.Get().keys }, slices.Equal)
	return keys, func(k K) func() T {
		var last T
		return func() T {
			if it, ok := item(k); ok {
				last = it // One on its way out goes on showing what it did.
			}
			return last
		}
	}
}

// unchanged reports whether b is what a was. Functions count as the same, as a
// handler made again does what the one before did, and a pointer is the same
// while it points to the same, as what it points to is read by itself. One to a
// record is so while the record says the same: asItIs keeps those as copies.
func unchanged[T any](a, b T) bool {
	switch v := any(&a).(type) {
	case *bool:
		return *v == *any(&b).(*bool)
	case *string:
		return *v == *any(&b).(*string)
	case *int:
		return *v == *any(&b).(*int)
	case *float32:
		return *v == *any(&b).(*float32)
	}
	return equal(reflect.ValueOf(&a).Elem(), reflect.ValueOf(&b).Elem())
}

// record reports whether t is a struct of Kong's data, not of the interface's own
// state.
func record(t reflect.Type) bool {
	pkg := t.PkgPath()
	return t.Kind() == reflect.Struct && strings.HasPrefix(pkg, "kong/internal/") && !strings.HasPrefix(pkg, "kong/internal/ui/")
}

func equal(a, b reflect.Value) bool {
	if a.IsValid() != b.IsValid() {
		return false
	}
	if !a.IsValid() {
		return true
	}
	if a.Type() != b.Type() {
		return false
	}
	switch a.Kind() {
	case reflect.Func:
		return a.IsNil() == b.IsNil()
	case reflect.Pointer:
		return a.Pointer() == b.Pointer() || record(a.Type().Elem()) && !a.IsNil() && !b.IsNil() && equal(a.Elem(), b.Elem())
	case reflect.Chan, reflect.UnsafePointer:
		return a.Pointer() == b.Pointer()
	case reflect.Interface:
		return equal(a.Elem(), b.Elem())
	case reflect.Struct:
		for i := range a.NumField() {
			if !equal(a.Field(i), b.Field(i)) {
				return false
			}
		}
		return true
	case reflect.Slice:
		if a.IsNil() != b.IsNil() || a.Len() != b.Len() {
			return false
		}
		if a.Pointer() == b.Pointer() {
			return true
		}
		fallthrough
	case reflect.Array:
		for i := range a.Len() {
			if !equal(a.Index(i), b.Index(i)) {
				return false
			}
		}
		return true
	case reflect.Map:
		if a.IsNil() != b.IsNil() || a.Len() != b.Len() {
			return false
		}
		if a.Pointer() == b.Pointer() {
			return true
		}
		for it := a.MapRange(); it.Next(); {
			v := b.MapIndex(it.Key())
			if !v.IsValid() || !equal(it.Value(), v) {
				return false
			}
		}
		return true
	}
	return a.Equal(b)
}

// Two is Of for a function telling two values.
//
//	bot, known := live.Two(func() (Bot, bool) { return bots.Find(id) })
func Two[A, B any](fn func() (A, B)) (func() A, func() B) {
	return Of(func() A { a, _ := fn(); return a }), Of(func() B { _, b := fn(); return b })
}

// Three is Of for a function telling three values.
func Three[A, B, C any](fn func() (A, B, C)) (func() A, func() B, func() C) {
	return Of(func() A { a, _, _ := fn(); return a }), Of(func() B { _, b, _ := fn(); return b }), Of(func() C { _, _, c := fn(); return c })
}

// Just is a function telling v, which stays, for what takes a function.
func Just[T any](v T) func() T { return func() T { return v } }

// Else has fn tell v where a caller left it out.
func Else[T any](fn *func() T, v T) {
	if *fn == nil {
		*fn = Just(v)
	}
}

// Every tells the time, anew every d while on holds (nil: always). Only what
// shows it follows it, so a clock that ticks draws again nothing but itself:
//
//	now := live.Every(time.Second, recording)
//	ui.Text(func() string { return clock(now().Sub(started)) })
func Every(d time.Duration, on func() bool) func() time.Time {
	c := ui.Current()
	now := ui.NewSignal(ui.Untrack(c.Now))
	stop := func() {}
	var tick func()
	tick = func() {
		Quiet()
		now.Set(c.Now())
		stop = c.After(d, tick)
	}
	if on == nil {
		on = Just(true)
	}
	ui.Watch(Of(on), func(run, _ bool) {
		stop()
		if run {
			now.Set(c.Now())
			stop = c.After(d, tick)
		}
	})
	ui.OnCleanup(func() { stop() })
	return now.Get
}

// syncs keep state in step with other state, in the order they were made.
var syncs []*sync

type sync struct {
	c  *ui.Context
	in *part
	fn func()
	// at is when it asked to run again (Again), zero for not at all, and due
	// when the timer stop stops is.
	at, due time.Time
	stop    func()
}

// Sync runs fn as the view is made and again whenever state changed, before the
// views read it: for state that goes by other state only while a view shows.
//
//	live.Sync(func() { st.highlight = min(st.highlight, len(rows())-1) })
//
// fn reads and sets plain state, and does nothing when all is as it should be. It
// does not run for a view that the change has taken away or makes anew.
func Sync(fn func()) {
	s := &sync{c: ui.Current(), in: making, fn: fn}
	syncs = append(syncs, s)
	ui.OnCleanup(func() {
		syncs = slices.DeleteFunc(slices.Clone(syncs), func(o *sync) bool { return o == s })
		s.wake(time.Time{})
	})
	ui.Untrack(func() struct{} { s.run(); return struct{}{} })
}

// askAgain is how long Ask waits before it asks for the same once more.
const askAgain = 5 * time.Second

// Ask has ask get what the view shows from a computer: at once for what of
// names, and as that changes. ask does nothing when it is there or on its way.
//
//	live.Ask(func() string { return device().ID }, func(id string) { c.Load(id) })
//
// An answer is a change too, so a computer that answers with an error would be
// asked again at once, without an end: for the same it is asked again with the
// first change after a while. For the zero value of names nothing is asked.
func Ask[K comparable](of func() K, ask func(K)) {
	c := ui.Current()
	var last K
	var at time.Time
	Sync(func() {
		key, now := of(), c.Now()
		var none K
		if key == none || key == last && now.Sub(at) < askAgain {
			last = key
			return
		}
		last, at = key, now
		ask(key)
	})
}

// syncing is the Sync that runs, nil for none.
var syncing *sync

func (s *sync) run() {
	was := syncing
	syncing, s.at = s, time.Time{}
	defer func() { syncing = was }()
	s.c.Do(func() {
		s.fn()
		s.wake(s.at)
	})
}

// wake has state looked at again at at, or no more where that is zero.
func (s *sync) wake(at time.Time) {
	if s.stop != nil {
		if !at.IsZero() && !s.due.After(at) {
			return // It comes soon enough, and asks again then.
		}
		s.stop()
		s.stop = nil
	}
	if !at.IsZero() {
		s.due = at
		s.stop = s.c.After(at.Sub(s.c.Now()), func() { s.stop = nil })
	}
}

// Again has the Sync around it run once more in d, and what shows look at the
// state again, for state that goes by the time:
//
//	live.Sync(func() {
//		if left := st.copiedUntil.Sub(c.Now()); left > 0 {
//			live.Again(left)
//		}
//	})
//
// A clock is better off with Every, which draws again nothing but itself.
func Again(d time.Duration) {
	if s := syncing; s != nil {
		if at := s.c.Now().Add(d); s.at.IsZero() || at.Before(s.at) {
			s.at = at
		}
		return
	}
	ui.Current().After(d, func() {})
}
