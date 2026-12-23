package chat

import (
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"kong/internal/genui/answerui"
	"kong/internal/ui/chat/answerview"
	"kong/internal/ui/kit"
	"kong/locales"
)

const (
	// answerUIKeep is how many kong-ui blocks keep running, those drawn
	// last: a block scrolled away and back finds its state.
	answerUIKeep = 48
	// answerUIIdle is how long a block left undrawn may be let go of once
	// more than answerUIKeep run.
	answerUIIdle = 2 * time.Second
	// answerUIFirstWait is how long a frame waits, in all, for the finished
	// blocks it shows for the first time, so that a chat opens with them in
	// place rather than with a gap that fills, moving what is below.
	answerUIFirstWait = 24 * time.Millisecond
	// answerUILogLines is how much console output a block keeps.
	answerUILogLines = 20
)

// answerUIStore keeps the kong-ui blocks of the answers on screen and of
// those recently seen, by the identity of their place in the timeline, so
// a block scrolled out of view and back keeps its state.
type answerUIStore struct {
	mu     sync.Mutex
	blocks map[uint64]*answerUIBlock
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
	drawn     time.Time
	services  *ui.Services
	onLink    func(string)
	timers    map[int]*time.Timer
	logs      []string
	closed    bool
}

// block returns the block whose place in the timeline is id, starting it
// the first time.
func (s *answerUIStore) block(a *Controller, id uint64, blockID string) *answerUIBlock {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.blocks == nil {
		s.blocks = make(map[uint64]*answerUIBlock)
	}
	now := time.Now()
	if b := s.blocks[id]; b != nil {
		b.mu.Lock()
		b.drawn = now
		b.mu.Unlock()
		return b
	}
	if len(s.blocks) >= answerUIKeep {
		s.evictLocked(now)
	}
	b := &answerUIBlock{a: a, blockID: blockID, jobs: make(chan func(), 64), ready: make(chan struct{}), timers: map[int]*time.Timer{}, drawn: now}
	b.sess = answerui.NewSession(b, answerui.DefaultBudgets)
	go b.run()
	s.blocks[id] = b
	return b
}

// evictLocked lets go of the blocks drawn least recently, past those that
// stay running.
func (s *answerUIStore) evictLocked(now time.Time) {
	for len(s.blocks) >= answerUIKeep {
		var oldID uint64
		var old *answerUIBlock
		for id, b := range s.blocks {
			b.mu.Lock()
			drawn := b.drawn
			b.mu.Unlock()
			if now.Sub(drawn) < answerUIIdle {
				continue
			}
			if old == nil || drawn.Before(old.drawn) {
				oldID, old = id, b
			}
		}
		if old == nil {
			return
		}
		delete(s.blocks, oldID)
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
	services, onLink := b.services, b.onLink
	b.mu.Unlock()
	b.a.Host.AgentRunOnMain(func() {
		switch act.Kind {
		case answerui.ActionFollowUp:
			b.a.fillAgentVisualFollowup(b.blockID, act.Text)
			b.a.closeCardFullscreen()
		case answerui.ActionCopy:
			if services != nil {
				services.WriteClipboard(act.Text)
			}
		case answerui.ActionOpen:
			switch {
			case onLink != nil:
				onLink(act.Text)
			case services != nil:
				services.OpenURL(act.Text)
			}
		}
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

// answerUIArgs is what an answer's kong-ui blocks draw with.
type answerUIArgs struct {
	BlockID     string
	ProjectRoot string
	Pv          *PaneView
	Tx          locales.Messages
	MdOpts      *markdown.Options
}

// renderAnswerUIBlock draws a kong-ui block of an answer as it streams in:
// what its program rendered, the error of a finished block that fails, or
// its source while there is nothing to show of a finished one.
func (a *Controller) renderAnswerUIBlock(c *ui.Context, args answerUIArgs, cb *markdown.CodeBlockView) {
	t := c.Theme()
	p := a.Host.ThemePalette(t.Dark, kit.Colors(t.Dark))
	tones := a.Host.AgentChatTones(t, p)
	box := ui.Column(c.Key("kong-ui")).FillWidth().MinWidth(0).Gap(8)
	b := a.answerUI.block(a, box.ID(), args.BlockID)
	b.mu.Lock()
	svc := c.Services()
	b.services = &svc
	b.onLink = args.MdOpts.OnLink
	b.mu.Unlock()
	b.submit(cb.Code(), cb.Open)
	if !cb.Open {
		a.answerUI.awaitFirst(b, c.Now())
	}
	snap := b.sess.Snapshot()
	box.Children(func() {
		if snap.Render != nil {
			answerview.Draw(c, answerview.View{
				Host:  answerViewHost{a: a, blockID: args.BlockID, t: t, p: p, tones: tones, tx: args.Tx},
				State: &b.view, T: t, P: p, Tones: tones, Tx: args.Tx, MdOpts: args.MdOpts,
				Width: a.nativeInlineContentWidth(box.Bounds().W), Touch: a.Host.UseTouchUI(c), Streaming: snap.Open,
				Surface: p.Pane, Scale: a.agentCardTextScale(), KeyPfx: "kui",
				OnFullscreen: func(path string) {
					title := ""
					if r := b.sess.Snapshot().Render; r != nil {
						if n := answerview.CardAt(r.Nodes, path); n != nil {
							title = n.String("title")
						}
					}
					a.openCardFullscreen(&agentCardFullscreen{
						blockID: args.BlockID, projectRoot: args.ProjectRoot, title: title,
						native: b, nativePath: path,
					})
				},
				Dispatch: b.dispatch,
			}, snap.Render.Nodes)
		}
		if snap.Err == nil || snap.Open {
			return
		}
		if snap.Render == nil {
			// Nothing to show: the block reads as the code it is.
			markdown.DefaultCodeBlock(c, cb)
		}
		ui.Text(c, answerUIErrorText(args.Tx, snap)).FontSize(kit.FontLabel).TextColor(tones.Secondary).MaxLines(3)
	})
}

func answerUIErrorText(tx locales.Messages, snap answerui.Snapshot) string {
	if snap.Stopped {
		return tx.AgentAnswerUIStopped()
	}
	return tx.AgentAnswerUIFailedFmt(strings.TrimSpace(snap.Err.Error()))
}
