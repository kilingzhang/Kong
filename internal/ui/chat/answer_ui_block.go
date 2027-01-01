package chat

import (
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	s "github.com/egoist/mygo/style"
	"kong/internal/genui/answerui"
	"kong/internal/ui/chat/answerview"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

const (
	// answerUIKeep is how many kong-ui blocks keep running, those drawn
	// last: a block scrolled away and back finds its state.
	answerUIKeep = 48
	// answerUIIdle is how long after a block left the screen it may go, once
	// more than answerUIKeep run.
	answerUIIdle = 2 * time.Second
	// answerUIFirstWait is how long a frame waits, in all, for the finished
	// blocks it shows for the first time, so that a chat opens with them in
	// place rather than with a gap that fills, moving what is below.
	answerUIFirstWait = 24 * time.Millisecond
	// answerUILogLines is how much console output a block keeps.
	answerUILogLines = 20
)

// answerUIPlace is where a kong-ui block stands: the line of a message that a
// block of the layout shows.
type answerUIPlace struct {
	block, item string
	line        int
}

// answerUIStore keeps the kong-ui blocks of the answers on screen and of those
// recently seen, so a block scrolled out of view and back keeps its state.
type answerUIStore struct {
	mu     sync.Mutex
	blocks map[answerUIPlace]*answerUIBlock
	// frame is the frame that waited last for finished blocks to come up,
	// and waited how long it did.
	frame  time.Time
	waited time.Duration
}

// answerUIBlock is one kong-ui block of an answer: its session, run on a
// goroutine of its own so the window never waits on it, and the state its
// components keep.
type answerUIBlock struct {
	a       *Controller
	blockID string

	sess *answerui.Session
	view answerview.State

	// jobs runs the block's work in order: compiles, events and timers.
	jobs chan func()
	// ready closes once the block compiled the first time.
	ready chan struct{}

	mu        sync.Mutex
	src       string
	open      bool
	queued    bool // a compile of src waits in jobs
	submitted bool
	shown     int // how many views show it
	left      time.Time
	window    *ui.Context
	onLink    func(string) bool
	timers    map[int]*time.Timer
	logs      []string
	closed    bool
}

// show returns the block at a place for a view that shows it, starting it the
// first time.
func (st *answerUIStore) show(a *Controller, at answerUIPlace) *answerUIBlock {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.blocks == nil {
		st.blocks = make(map[answerUIPlace]*answerUIBlock)
	}
	b := st.blocks[at]
	if b == nil {
		if len(st.blocks) >= answerUIKeep {
			st.evictLocked(time.Now())
		}
		b = &answerUIBlock{a: a, blockID: at.block, jobs: make(chan func(), 64), ready: make(chan struct{}), timers: map[int]*time.Timer{}}
		b.sess = answerui.NewSession(b, answerui.DefaultBudgets)
		go b.run()
		st.blocks[at] = b
	}
	b.mu.Lock()
	b.shown++
	b.mu.Unlock()
	return b
}

// leave is called as a view that showed the block goes.
func (b *answerUIBlock) leave() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.shown--
	b.left = time.Now()
}

// evictLocked lets go of the blocks that left the screen first, past those that
// stay running.
func (st *answerUIStore) evictLocked(now time.Time) {
	for len(st.blocks) >= answerUIKeep {
		var oldAt answerUIPlace
		var old *answerUIBlock
		var oldLeft time.Time
		for at, b := range st.blocks {
			b.mu.Lock()
			shown, left := b.shown > 0, b.left
			b.mu.Unlock()
			if shown || now.Sub(left) < answerUIIdle {
				continue
			}
			if old == nil || left.Before(oldLeft) {
				oldAt, old, oldLeft = at, b, left
			}
		}
		if old == nil {
			return
		}
		delete(st.blocks, oldAt)
		old.close()
	}
}

func (b *answerUIBlock) run() {
	for job := range b.jobs {
		job()
	}
	b.sess.Close()
}

// do queues fn on the block's goroutine, then draws the windows again. It
// reports false when the block is closed or far behind: the work is
// dropped rather than the window kept waiting.
func (b *answerUIBlock) do(fn func()) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.queueLocked(fn)
}

func (b *answerUIBlock) queueLocked(fn func()) bool {
	if b.closed {
		return false
	}
	select {
	case b.jobs <- func() { fn(); b.a.Host.AgentRunOnMain(b.a.Host.InvalidateAllWindows) }:
		return true
	default:
		return false
	}
}

// submit compiles src when it changed. While a compile waits, later
// source replaces what it compiles: a block streaming in compiles its
// newest text, never a backlog.
func (b *answerUIBlock) submit(src string, open bool) {
	b.mu.Lock()
	if b.submitted && src == b.src && open == b.open {
		b.mu.Unlock()
		return
	}
	b.submitted = true
	b.src, b.open = src, open
	if b.queued {
		b.mu.Unlock()
		return
	}
	b.queued = b.queueLocked(func() {
		b.mu.Lock()
		src, open := b.src, b.open
		b.queued = false
		b.mu.Unlock()
		b.sess.Update(src, open)
		select {
		case <-b.ready:
		default:
			close(b.ready)
		}
	})
	// A compile that could not queue tries again on the next frame.
	b.submitted = b.queued
	b.mu.Unlock()
}

// awaitFirst waits for the first compile of b, for what is left of the frame's
// answerUIFirstWait.
func (s *answerUIStore) awaitFirst(b *answerUIBlock, frame time.Time) {
	select {
	case <-b.ready:
		return
	default:
	}
	if !s.frame.Equal(frame) {
		s.frame, s.waited = frame, 0
	}
	left := answerUIFirstWait - s.waited
	if left <= 0 {
		return
	}
	start := time.Now()
	timer := time.NewTimer(left)
	defer timer.Stop()
	select {
	case <-b.ready:
	case <-timer.C:
	}
	s.waited += time.Since(start)
}

func (b *answerUIBlock) dispatch(id int, arg any) {
	b.do(func() { b.sess.Dispatch(id, arg) })
}

func (b *answerUIBlock) close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	for id, t := range b.timers {
		t.Stop()
		delete(b.timers, id)
	}
	// The goroutine closes the session after the work queued before.
	close(b.jobs)
	b.mu.Unlock()
}

// Act carries out what the block asked for while it handled a tap or a
// change: a follow-up in the composer, a copy, a link.
func (b *answerUIBlock) Act(act answerui.Action) {
	b.mu.Lock()
	window, onLink := b.window, b.onLink
	b.mu.Unlock()
	b.a.Host.AgentRunOnMain(func() {
		if act.Kind == answerui.ActionFollowUp {
			b.a.fillAgentVisualFollowup(b.blockID, act.Text)
			b.a.closeCardFullscreen()
			return
		}
		if window == nil {
			return
		}
		window.Do(func() {
			switch act.Kind {
			case answerui.ActionCopy:
				window.WriteClipboard(act.Text)
			case answerui.ActionOpen:
				if onLink == nil || !onLink(act.Text) {
					window.OpenURL(act.Text)
				}
			}
		})
	})
}

// Schedule runs timer id on the block's goroutine after delay.
func (b *answerUIBlock) Schedule(id int, delay time.Duration, repeat bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	if t := b.timers[id]; t != nil {
		t.Stop()
	}
	var fire func()
	fire = func() {
		b.mu.Lock()
		if b.closed || b.timers[id] == nil {
			b.mu.Unlock()
			return
		}
		if repeat {
			b.timers[id] = time.AfterFunc(delay, fire)
		} else {
			delete(b.timers, id)
		}
		b.mu.Unlock()
		b.do(func() { b.sess.Fire(id) })
	}
	b.timers[id] = time.AfterFunc(delay, fire)
}

func (b *answerUIBlock) Cancel(id int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if t := b.timers[id]; t != nil {
		t.Stop()
		delete(b.timers, id)
	}
}

func (b *answerUIBlock) Log(level, text string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.logs = append(b.logs, level+": "+text)
	if len(b.logs) > answerUILogLines {
		b.logs = b.logs[len(b.logs)-answerUILogLines:]
	}
}

// nativeSnapshot, viewState and dispatcher let the full screen viewer show
// a Card of the block.
func (b *answerUIBlock) nativeSnapshot() ([]answerui.Node, bool, bool) {
	snap := b.sess.Snapshot()
	if snap.Render == nil {
		return nil, snap.Err == nil, snap.Err != nil
	}
	return snap.Render.Nodes, false, false
}

func (b *answerUIBlock) viewState() *answerview.State      { return &b.view }
func (b *answerUIBlock) dispatcher() func(id int, arg any) { return b.dispatch }
func (b *answerUIBlock) retry()                            {}

// answerUINow is what a kong-ui block shows: what its program rendered, and
// what is wrong with a finished one that fails.
type answerUINow struct {
	Drawn bool
	Wrong string
}

func (b *answerUIBlock) now(tx locales.Messages) answerUINow {
	snap := b.sess.Snapshot()
	now := answerUINow{Drawn: snap.Render != nil}
	if snap.Err != nil && !snap.Open {
		now.Wrong = answerUIErrorText(tx, snap)
	}
	return now
}

// answerProgram draws a kong-ui block of an answer as it streams in: what its
// program rendered, the error of a finished block that fails, or its source
// while there is nothing to show of a finished one.
func (l look) answerProgram(at textPlace, opts *markdown.Options, code *markdown.CodeBlockView) {
	b := l.answerUI.show(l.Controller, answerUIPlace{at.Block, at.Item, code.SourceLine()})
	ui.OnCleanup(b.leave)
	b.mu.Lock()
	b.window, b.onLink = ui.Current(), opts.OnLink
	b.mu.Unlock()
	type source struct {
		text string
		open bool
	}
	ui.Watch(func() source { return source{code.Code(), code.Open()} }, func(now, _ source) { b.submit(now.text, now.open) })
	// A compile that could not queue tries again once there is room.
	live.Sync(func() { b.submit(code.Code(), code.Open()) })
	if !ui.Untrack(code.Open) {
		l.answerUI.awaitFirst(b, ui.Current().Now())
	}
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(8)).Children(func() {
		room := kit.Space()
		live.Show(func() bool { return b.now(l.Tx).Drawn }, func() {
			view := l.answerView(at.Block, &b.view)
			view.MdOpts, view.KeyPfx, view.Dispatch = opts, "kui", b.dispatch
			view.Width = func() float32 { return room().Width }
			view.Streaming = live.Of(func() bool { return b.sess.Snapshot().Open })
			view.OnFullscreen = func(path string) {
				title := ""
				if r := b.sess.Snapshot().Render; r != nil {
					if n := answerview.CardAt(r.Nodes, path); n != nil {
						title = n.String("title")
					}
				}
				l.openCardFullscreen(&agentCardFullscreen{blockID: at.Block, projectRoot: at.Root, title: title, native: b, nativePath: path})
			}
			answerview.Draw(view, func() []answerui.Node {
				nodes, _, _ := b.nativeSnapshot()
				return nodes
			})
		})
		live.From(func() answerUINow { return b.now(l.Tx) }, func(now answerUINow) {
			if now.Wrong == "" {
				return
			}
			if !now.Drawn { // nothing to show: the block reads as the code it is
				markdown.DefaultCodeBlock(code)
			}
			ui.Text(now.Wrong).Style(s.FontSize(kit.FontLabel), s.TextColor(l.Tones.Secondary), s.MaxLines(3))
		})
	})
}

func answerUIErrorText(tx locales.Messages, snap answerui.Snapshot) string {
	if snap.Stopped {
		return tx.AgentAnswerUIStopped()
	}
	return tx.AgentAnswerUIFailedFmt(strings.TrimSpace(snap.Err.Error()))
}
