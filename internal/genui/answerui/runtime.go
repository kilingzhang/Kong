package answerui

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/MoeForge/moejs"
)

// Budgets bound what a block's program may spend.
type Budgets struct {
	// First bounds loading the program and its first render.
	First time.Duration
	// Event bounds one event, timer or later render.
	Event time.Duration
	// Memory bounds what the program's JavaScript keeps and allocates.
	Memory int64
}

// DefaultBudgets are the budgets of docs/specs/answer-ui.md.
var DefaultBudgets = Budgets{First: 100 * time.Millisecond, Event: 20 * time.Millisecond, Memory: 16 << 20}

const (
	// maxTrips is how many budget overruns stop a block for good.
	maxTrips = 2
	// maxTimers bounds the timers one block keeps pending.
	maxTimers = 16
	// minTimerDelay and minIntervalDelay keep timers from spinning.
	minTimerDelay    = 16 * time.Millisecond
	minIntervalDelay = 100 * time.Millisecond
	// maxEffectRenders bounds renders an effect that sets state chains.
	maxEffectRenders = 3
)

// ActionKind names what a block asks Kong to do through its kong API.
type ActionKind string

const (
	ActionFollowUp ActionKind = "followUp"
	ActionCopy     ActionKind = "copy"
	ActionOpen     ActionKind = "open"
)

// Action is one request of a block: a follow-up prompt for the composer, a
// text to copy, or a link to open. Kong honors one only while it handles a
// tap or a change the person made.
type Action struct {
	Kind ActionKind
	Text string
}

// Host is what a session needs from the app: carrying out actions,
// running timers, and keeping the block's console output.
type Host interface {
	Act(Action)
	// Schedule asks for Fire(id) after delay, again every delay when
	// repeat, until Cancel(id).
	Schedule(id int, delay time.Duration, repeat bool)
	Cancel(id int)
	Log(level, text string)
}

// ErrStopped reports a block stopped for overrunning its budgets.
var ErrStopped = errors.New("answerui: the block used too much time or memory and stopped")

// Session runs one block: it compiles the block's source as it streams in,
// keeps its state across those compiles, and handles its events. Its
// methods may be called from any goroutine, one at a time; they block while
// the program runs, within its budgets, so the app calls them off its UI
// thread.
type Session struct {
	mu      sync.Mutex
	host    Host
	budgets Budgets

	src  string
	open bool
	// tried tells src and open were compiled, well or not.
	tried bool
	mod   *moejs.Module
	rt    *moejs.Runtime

	// state is the hooks' values as JSON, saved after every render, so a
	// new compile or a runtime stopped by its memory limit starts from it.
	state   string
	render  *Render
	err     error
	trips   int
	stopped bool
	inEvent bool
	// timers holds the pending timers, each with whether it repeats.
	timers  map[int]bool
	version uint64
}

// NewSession starts a session for one block.
func NewSession(host Host, budgets Budgets) *Session {
	if budgets.First <= 0 {
		budgets.First = DefaultBudgets.First
	}
	if budgets.Event <= 0 {
		budgets.Event = DefaultBudgets.Event
	}
	if budgets.Memory <= 0 {
		budgets.Memory = DefaultBudgets.Memory
	}
	return &Session{host: host, budgets: budgets, timers: map[int]bool{}}
}

// Snapshot is what a session shows now: its last good render, the error to
// show instead of or beside it, and a version that changes whenever either
// does.
type Snapshot struct {
	Render  *Render
	Err     error
	Stopped bool
	Version uint64
	// Open tells the source is still streaming in.
	Open bool
}

// Snapshot returns what the session shows now.
func (s *Session) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Snapshot{Render: s.render, Err: s.err, Stopped: s.stopped, Version: s.version, Open: s.open}
}

// Update compiles and renders the block's source if it changed. While open,
// an error leaves the last good render in place; once the block is closed
// it shows.
func (s *Session) Update(src string, open bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tried && src == s.src && open == s.open {
		return
	}
	s.tried = true
	s.src, s.open = src, open
	prog, err := Compile(src, open)
	if err != nil {
		s.fail(err, open)
		return
	}
	mod, err := moejs.Compile("block.js", prog.Source)
	if err != nil {
		s.fail(err, open)
		return
	}
	if s.rt != nil && !s.stopped {
		if st, err := s.saveState(); err == nil {
			s.state = st
		}
	}
	s.mod = mod
	s.start()
}

// fail records a compile error: a streaming block keeps what it showed.
func (s *Session) fail(err error, open bool) {
	if open && s.render != nil {
		return
	}
	if open {
		// Nothing shows yet: wait for more source rather than flash an
		// error that the next tokens may fix.
		return
	}
	s.err = err
	s.version++
}

// start loads the current module in a new runtime, restores the saved
// state and renders.
func (s *Session) start() {
	s.cancelTimers()
	s.rt = nil
	if s.stopped {
		return
	}
	rt := moejs.NewRuntime(moejs.Options{MemoryLimit: s.budgets.Memory, DisableDynamicCode: true})
	s.installHost(rt)
	err := s.run(rt, s.budgets.First, func() error {
		if err := rt.Load(s.mod); err != nil {
			return err
		}
		if s.state != "" {
			if restore, err := s.mod.Hook("__restore"); err == nil {
				if _, err := rt.Call(restore, moejs.String(s.state)); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		s.runtimeFailed(err)
		return
	}
	s.rt = rt
	s.renderNow(s.budgets.First)
}

// renderNow runs the program's render, again while effects change state.
func (s *Session) renderNow(budget time.Duration) {
	hook, err := s.mod.Hook("__render")
	if err != nil {
		s.runtimeFailed(err)
		return
	}
	for i := 0; i < maxEffectRenders; i++ {
		var out moejs.Value
		err := s.run(s.rt, budget, func() error {
			v, err := s.rt.Call(hook)
			out = v
			return err
		})
		if err != nil {
			s.runtimeFailed(err)
			return
		}
		r, err := decodeRender(out.String())
		if err != nil {
			s.runtimeFailed(err)
			return
		}
		s.render = r
		s.err = nil
		s.version++
		if st, err := s.saveState(); err == nil {
			s.state = st
		}
		if !r.Dirty {
			return
		}
	}
}

func (s *Session) saveState() (string, error) {
	hook, err := s.mod.Hook("__state")
	if err != nil {
		return "", err
	}
	var out moejs.Value
	err = s.run(s.rt, s.budgets.Event, func() error {
		v, err := s.rt.Call(hook)
		out = v
		return err
	})
	if err != nil {
		return "", err
	}
	return out.String(), nil
}

// run calls fn under a time budget: past it, the runtime is interrupted.
func (s *Session) run(rt *moejs.Runtime, budget time.Duration, fn func() error) error {
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { rt.Interrupt(context.Cause(ctx)) })
	err := fn()
	stop()
	rt.ClearInterrupt()
	return err
}

// runtimeFailed handles an error the program raised or a budget it passed.
// A thrown error shows; a budget overrun counts toward stopping the block,
// and a runtime stopped by its memory limit is replaced.
func (s *Session) runtimeFailed(err error) {
	var interrupted *moejs.InterruptedError
	if errors.As(err, &interrupted) {
		s.trips++
		if s.trips >= maxTrips {
			s.stopped = true
			s.cancelTimers()
			s.rt = nil
			s.err = ErrStopped
			s.version++
			return
		}
		if errors.Is(err, moejs.ErrMemoryLimit) {
			// A runtime past its memory limit stays stopped: start again
			// from the last saved state.
			s.err = fmt.Errorf("answerui: the block ran out of memory and started again")
			s.version++
			s.start()
			return
		}
	}
	if s.open && s.render != nil {
		return
	}
	s.err = scriptError(err)
	s.version++
}

// scriptError shortens an engine error to what a person reads.
func scriptError(err error) error {
	var exc *moejs.Exception
	if errors.As(err, &exc) {
		return errors.New(strings.TrimSpace(firstLine(exc.Error())))
	}
	var interrupted *moejs.InterruptedError
	if errors.As(err, &interrupted) {
		return errors.New("the block took too long")
	}
	return errors.New(firstLine(err.Error()))
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// Dispatch runs the event handler id with arg, the value a control changed
// to (nil for a press), and renders again if it changed state. Actions the
// handler asks for go to the host.
func (s *Session) Dispatch(id int, arg any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.call("__event", id, arg, true)
}

// Fire runs timer id, which the host scheduled.
func (s *Session) Fire(id int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	repeat, ok := s.timers[id]
	if !ok {
		return
	}
	if !repeat {
		delete(s.timers, id)
	}
	s.call("__fire", id, nil, false)
}

func (s *Session) call(export string, id int, arg any, userAction bool) {
	if s.rt == nil || s.stopped {
		return
	}
	hook, err := s.mod.Hook(export)
	if err != nil {
		return
	}
	jsArg := moejs.Undefined()
	if arg != nil {
		if v, err := s.rt.FromGo(arg); err == nil {
			jsArg = v
		}
	}
	var dirty bool
	s.inEvent = userAction
	err = s.run(s.rt, s.budgets.Event, func() error {
		v, err := s.rt.Call(hook, moejs.Int(int64(id)), jsArg)
		dirty = v.IsTrue()
		return err
	})
	s.inEvent = false
	if err != nil {
		// A handler that names something a streaming block has not
		// declared yet fails quietly until it is; an overrun still counts.
		var interrupted *moejs.InterruptedError
		if s.open && !errors.As(err, &interrupted) {
			return
		}
		s.runtimeFailed(err)
		return
	}
	if dirty {
		s.renderNow(s.budgets.Event)
	}
}

// Close stops the block's timers and lets its runtime go.
func (s *Session) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cancelTimers()
	s.rt = nil
}

func (s *Session) cancelTimers() {
	for id := range s.timers {
		s.host.Cancel(id)
	}
	clear(s.timers)
}

// installHost gives the program its host functions: timers, actions and
// console output. Each takes only plain values.
func (s *Session) installHost(rt *moejs.Runtime) {
	set := func(name string, length int, fn moejs.NativeFunc) {
		_ = rt.SetGlobal(name, rt.Function(name, length, fn))
	}
	set("__schedule", 3, func(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
		id, _ := rt.ToGo(moejs.Arg(args, 0))
		ms, _ := rt.ToGo(moejs.Arg(args, 1))
		repeat := moejs.Arg(args, 2).IsTrue()
		n, ok := toNumber(id)
		if !ok || len(s.timers) >= maxTimers {
			return moejs.Undefined(), errors.New("too many timers")
		}
		msf, _ := toNumber(ms)
		delay := time.Duration(msf * float64(time.Millisecond))
		floor := minTimerDelay
		if repeat {
			floor = minIntervalDelay
		}
		delay = max(delay, floor)
		s.timers[int(n)] = repeat
		s.host.Schedule(int(n), delay, repeat)
		return moejs.Undefined(), nil
	})
	set("__cancel", 1, func(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
		id, _ := rt.ToGo(moejs.Arg(args, 0))
		if n, ok := toNumber(id); ok {
			if _, pending := s.timers[int(n)]; !pending {
				return moejs.Undefined(), nil
			}
			delete(s.timers, int(n))
			s.host.Cancel(int(n))
		}
		return moejs.Undefined(), nil
	})
	set("__act", 2, func(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
		if !s.inEvent {
			// Only a tap or a change the person made may act.
			return moejs.Undefined(), nil
		}
		kind := ActionKind(moejs.Arg(args, 0).String())
		text := moejs.Arg(args, 1).String()
		switch kind {
		case ActionFollowUp, ActionCopy, ActionOpen:
			s.host.Act(Action{Kind: kind, Text: text})
		}
		return moejs.Undefined(), nil
	})
	set("__log", 2, func(_ *moejs.Realm, _ moejs.Value, args []moejs.Value) (moejs.Value, error) {
		s.host.Log(moejs.Arg(args, 0).String(), moejs.Arg(args, 1).String())
		return moejs.Undefined(), nil
	})
}

// toNumber reads a number the engine handed over: whole numbers come as
// int64, others as float64.
func toNumber(v any) (float64, bool) {
	switch n := v.(type) {
	case int64:
		return float64(n), true
	case float64:
		if !math.IsNaN(n) && !math.IsInf(n, 0) {
			return n, true
		}
	}
	return 0, false
}
