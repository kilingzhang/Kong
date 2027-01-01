package workflows

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/sfsymbols"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// OwnerArgs describe the part that something a Workflow was started for shows
// of its runs: a task, for one (docs/specs/workflows.md 7).
type OwnerArgs struct {
	Args
	// Place tells the surfaces that show the same owner apart.
	Place string
	Owner agentproto.FlowOwner
	// Fixed says that nothing can be started here, and Compact that the room
	// is narrow: a line leaves out what it can do without.
	Fixed, Compact func() bool
	// Fold says that the part is a line over a message box for each run that
	// is under way. A line opens to the small map and the nodes, and keeps a
	// node that asks in sight while it is shut. A run that is over leaves it.
	Fold bool
}

const (
	// ownerRowH is the height of a line of the part, ownerIn where what hangs
	// under a line begins, and ownerMapH the height of the small map.
	ownerRowH = float32(34)
	ownerIn   = float32(35)
	ownerMapH = float32(112)
	// ownerAgeW is the room of the time at the end of a line.
	ownerAgeW = float32(46)
	// ownerOver is how many runs that are over the part lists.
	ownerOver = 3
	// ownerBoards is how many runs keep what the part worked out of them.
	ownerBoards = 8
	// ownerFolds is how many lines there are at most over a message box: a Bot
	// can have many runs at a time.
	ownerFolds = 3
	// ownerFoldH is the most room an opened line takes over a message box.
	ownerFoldH = float32(380)
)

var (
	todoMark = markSVG(`<circle cx="8" cy="8" r="6" fill="none" stroke="currentColor" stroke-width="1.5"/>`)
	skipMark = markSVG(`<circle cx="8" cy="8" r="6" fill="none" stroke="currentColor" stroke-width="1.4" stroke-dasharray="2.2 2.1"/><path d="M5.6 8H10.4" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round"/>`)
	backMark = markSVG(`<circle cx="8" cy="8" r="6.75" fill="currentColor" fill-opacity=".2"/><path d="M9.6 5.2L6.800 8l2.800 2.800" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"/>`)
	goIcon   = icon("chevron.right", `<path d="M6 3.5L10.5 8 6 12.500"/>`)
	downIcon = icon("chevron.down", `<path d="M3.5 6L8 10.5 12.500 6"/>`)
)

// ownerLink is what a run belongs to, as its strip names it and leads to it.
type ownerLink struct {
	key  string
	icon kit.IconRef
	// name is what the tag says, open what a menu calls the way there, and tip
	// what the tag says in full.
	name, open, tip string
	show            func()
	// gone says that it is not there any more.
	gone bool
}

// taskOf is the task that a run counts for, whoever started it.
func (d *pen) taskOf(e *agentchat.FlowEntry) (ownerLink, bool) {
	ref, ok := e.Owner.ForTask()
	if !ok {
		return ownerLink{}, false
	}
	host, sid := d.ctl.host, e.ServerID
	task := agentproto.FlowOwner{Kind: agentproto.FlowOwnerTask, Device: ref.Device, ID: ref.ID}
	name, title := host.TaskNamed(ref)
	o := ownerLink{
		key: "task", icon: kit.TaskIcon, name: name, open: d.tx.FlowOwnerOpenNamed(name), tip: title,
		show: func() { host.OpenOwner(sid, task) }, gone: !host.HasOwner(sid, task),
	}
	if name == "" {
		o.name, o.open = d.tx.FlowOwnerTask(), d.tx.FlowOwnerOpenTask()
	}
	o.tip = cmp.Or(o.tip, o.open)
	return o, true
}

// links are what a run belongs to: the task it counts for, and what it was
// started from.
func (d *pen) links(e *agentchat.FlowEntry) []ownerLink {
	var out []ownerLink
	if task, ok := d.taskOf(e); ok {
		out = append(out, task)
	}
	if owner, ok := d.owner(e); ok {
		out = append(out, owner)
	}
	return out
}

// linkItems are the ways to what a run belongs to, as lines of a menu.
func (d *pen) linkItems(e *agentchat.FlowEntry) []menuItem {
	var items []menuItem
	for _, l := range d.links(e) {
		if !l.gone {
			items = append(items, menuItem{icon: &l.icon, label: l.open, run: l.show})
		}
	}
	return items
}

// linkTags are the same as tags in a row.
func (d *pen) linkTags(e *agentchat.FlowEntry) {
	for _, l := range d.links(e) {
		kit.LinkTag(l.key, d.p, l.icon, l.name, l.tip).Disabled(l.gone).OnClick(l.show)
	}
}

// owner tells what a run was started from, other than a task. One that tries
// a Workflow out belongs to nothing, and one that does a node shows with the
// run it is part of.
func (d *pen) owner(e *agentchat.FlowEntry) (ownerLink, bool) {
	tx, host := d.tx, d.ctl.host
	var o ownerLink
	switch e.Owner.Kind {
	case agentproto.FlowOwnerChat:
		o = ownerLink{icon: kit.MessageIcon, name: tx.FlowOwnerChat(), open: tx.FlowOwnerOpenChat()}
	case agentproto.FlowOwnerSchedule:
		o = ownerLink{icon: kit.TdAutomateIcon, name: tx.FlowOwnerSchedule(), open: tx.FlowOwnerOpenSchedule()}
	case agentproto.FlowOwnerBot:
		// Its runs are called after what they are for, so the Bot is named here.
		o = ownerLink{icon: kit.BotIcon, name: e.Owner.Title, open: tx.FlowOwnerOpenBot()}
	default:
		return o, false
	}
	o.key, o.tip = "owner", o.open
	o.show, o.gone = func() { host.OpenOwner(e.ServerID, e.Owner) }, !host.HasOwner(e.ServerID, e.Owner)
	return o, true
}

// Say shows a name of a Workflow, of a run, or of one of its ends as the user
// reads it: those that come with Kong are kept in English.
func Say(tx locales.Messages, s string) string { return say(tx, s) }

// part is the canvas of a run that an owner shows as a small map and a list.
// It is kept from frame to frame, and made again when the run is another.
func (ctl *Controller) part(tx locales.Messages, e *agentchat.FlowEntry) *board {
	ctl.flows().Watch(e.ID)
	f, _ := e.Whole()
	if f == nil {
		return nil
	}
	b := ctl.parts[e.ID]
	if b == nil {
		if ctl.parts == nil {
			ctl.parts = map[string]*board{}
		}
		for id := range ctl.parts {
			// Those of runs that are over or gone make room first.
			if o, ok := ctl.flows().Get(id); len(ctl.parts) >= ownerBoards && (!ok || o.Over()) {
				delete(ctl.parts, id)
			}
		}
		b = newBoard(shown{run: e.ID})
		ctl.parts[e.ID] = b
	}
	if b.run == nil || b.seq != f.LastSeq || b.run != f {
		b.load(f.Drawing, tx)
		b.follow(e, f)
	}
	return b
}

// showRun turns the app to the Workflow side with a run on its canvas, and
// one of its nodes picked where node names one.
func (ctl *Controller) showRun(id, node string) { ctl.lead(shown{run: id}, node) }

// lead turns the app to the Workflow side with at on its canvas.
func (ctl *Controller) lead(at shown, node string) {
	ctl.screen, ctl.list.flows = true, at.run == ""
	if b := ctl.board; b != nil && b.key == at && !b.ed.open {
		ctl.board = nil // its view begins anew, at that node
	}
	ctl.turn(at).sel = node
	ctl.host.ShowSide()
}

// partOf makes a part that shows the canvas of a run, nil while its home has not
// sent it, and makes it anew once that is another.
func (d *pen) partOf(id string, view func(b *board)) {
	live.Sync(func() {
		if e, ok := d.ctl.flows().Get(id); ok {
			d.ctl.part(d.tx, e)
		}
	})
	live.From(func() *board { return d.ctl.parts[id] }, func(b *board) {
		if b == nil {
			view(nil)
			return
		}
		d.board(b, func() { view(b) })
	})
}

// ofRun makes a part that shows where a run stands, and makes it anew once that
// is another.
func (d *pen) ofRun(id string, view func(e *agentchat.FlowEntry)) {
	live.From(func() *agentchat.FlowEntry {
		e, _ := d.ctl.flows().Get(id)
		return e
	}, func(e *agentchat.FlowEntry) {
		if e != nil {
			view(e)
		}
	})
}

// ownerRuns are the runs of an owner by their IDs: those under way, and those
// that are over.
func (ctl *Controller) ownerRuns(o agentproto.FlowOwner) (runs, over []*agentchat.FlowEntry) {
	for _, e := range ctl.flows().Of(o.Kind, o.ID) {
		if e.Over() {
			over = append(over, e)
		} else {
			runs = append(runs, e)
		}
	}
	return runs, over
}

// RenderOwner draws what its owner shows of a Workflow: the run that is
// under way as a small map and its nodes, the runs that are over as a line
// each, and what hands the owner to a Workflow while none runs.
func (ctl *Controller) RenderOwner(a OwnerArgs) {
	d := ctl.pen(a.Theme, a.Palette, a.Tx)
	d.clock = live.Every(20*time.Second, nil)
	if a.Fold {
		d.ownerFolds(a)
		return
	}
	// going is the run under way, "" for none, and over the last that are over.
	type runs struct {
		going string
		over  []string
		fixed bool
	}
	live.From(func() (now runs) {
		going, over := ctl.ownerRuns(a.Owner)
		if now.fixed = a.Fixed(); len(going) > 0 {
			now.going = going[0].ID
		}
		for _, e := range over[:min(ownerOver, len(over))] {
			now.over = append(now.over, e.ID)
		}
		return now
	}, func(now runs) {
		if now.going == "" && len(now.over) == 0 && now.fixed {
			return
		}
		ui.Column().Style(wide, s.Padding(20, 0, 0, 0), stays).Children(func() {
			d.ownerHead(a, now.going)
			switch {
			case now.going != "":
				d.ownerRun(a, now.going)
			case !now.fixed:
				d.ownerOffer(a)
			}
			for i, id := range now.over {
				d.ofRun(id, d.ownerOver)
				if i == 0 && now.going == "" {
					d.ownerMade(a, id)
				}
			}
		})
	})
}

// ownerHead heads the part: the Workflow that runs, how long it has, and
// what can be done with all of it.
func (d *pen) ownerHead(a OwnerArgs, id string) {
	tx := d.tx
	ui.Row().Style(wide, s.Height(28), s.Padding(0, 4, 0, 10), s.Gap(6), middle, stays).Children(func() {
		d.line(tx.FlowTitle(), kit.FontLabel, kit.WeightStrong, d.tones.Secondary).Style(stays)
		d.ofRun(id, func(e *agentchat.FlowEntry) {
			d.line(cmp.Or(d.templateName(e), say(tx, e.Name)), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Style(gives)
			ui.Spacer()
			if d.ownerAway(e) {
				return
			}
			var words []string
			if e.Round > 1 {
				words = append(words, tx.FlowChipRound(e.Round))
			}
			lasts := live.Just("")
			switch {
			case e.State == agentproto.FlowPaused:
				words = append(words, tx.FlowRunPaused())
			case e.StartedAtMs > 0:
				lasts = d.lasts(e.StartedAtMs)
			}
			d.line(func() string {
				if last := lasts(); last != "" && !a.Compact() {
					return strings.Join(append(slices.Clone(words), last), " · ")
				}
				return strings.Join(words, " · ")
			}, kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Style(digits, s.Margin(0, 4, 0, 0), stays)
			d.ownerActs(a, e)
		})
	})
}

// ownerAway says that the home of a run cannot be reached, where that is so.
func (d *pen) ownerAway(e *agentchat.FlowEntry) bool {
	if live.Read(func() bool { return d.ctl.flows().Reachable(e) }) {
		return false
	}
	d.line(d.tx.FlowHomeAway(d.ctl.host.ServerLabel(e.ServerID)), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Style(gives)
	return true
}

// doRun does something to all of a run.
func (ctl *Controller) doRun(tx locales.Messages, id, what string) {
	ctl.flows().Act(agentproto.FlowAct{Flow: id, Do: what}, func(_ *agentchat.FlowEntry, err error) {
		if err != nil {
			ctl.host.QueueToast("error", tx.FlowActFailed(), ctl.host.FormatError(err))
		}
	})
}

// ownerActs are what can be done with all of a run from its owner: pause or
// go on, and a menu with its canvas and its end.
func (d *pen) ownerActs(a OwnerArgs, e *agentchat.FlowEntry) {
	tx, ctl, id := d.tx, d.ctl, e.ID
	do := func(what string) func() { return func() { ctl.doRun(tx, id, what) } }
	if e.State == agentproto.FlowPaused {
		d.iconButton("resume", playIcon, 24, 11, tx.FlowResume(), d.tones.Secondary).OnClick(do(agentproto.FlowDoResume))
	} else {
		d.iconButton("pause", pauseIcon, 24, 11, tx.FlowPause(), d.tones.Tertiary).OnClick(do(agentproto.FlowDoPause))
	}
	more := d.iconButton("more", moreIcon, 24, 0, tx.FlowMore(), d.tones.Tertiary)
	d.menu(more, "flow-part:"+a.Place+":"+a.Owner.ID, tx.FlowTitle(), func() []menuItem {
		return []menuItem{
			{icon: &kit.WorkflowIcon, label: tx.FlowPhoneCanvas(), run: func() { ctl.showRun(id, "") }},
			{line: true},
			{icon: &stopIcon, label: tx.FlowEnd(), danger: true, run: do(agentproto.FlowDoEnd)},
		}
	})
}

// sortFolds puts the runs of a chat in the order of their lines: those that ask
// the user first, then as they began.
func sortFolds(runs []*agentchat.FlowEntry) {
	slices.SortStableFunc(runs, func(x, y *agentchat.FlowEntry) int {
		asks := func(e *agentchat.FlowEntry) int {
			if e.State == agentproto.FlowWaiting {
				return 0
			}
			return 1
		}
		return cmp.Or(cmp.Compare(asks(x), asks(y)), cmp.Compare(x.StartedAtMs, y.StartedAtMs), cmp.Compare(x.ID, y.ID))
	})
}

// ownerFolds are the runs under way over a message box, a line each. What finds
// no room is one more line that leads to the Workflow side.
func (d *pen) ownerFolds(a OwnerArgs) {
	shown := live.Memo(func() []string {
		runs, _ := d.ctl.ownerRuns(a.Owner)
		sortFolds(runs)
		ids := make([]string, len(runs))
		for i, e := range runs {
			ids[i] = e.ID
		}
		return ids
	})
	live.Show(func() bool { return len(shown()) > 0 }, func() {
		ui.Column().Style(wide, s.Gap(4), stays).Children(func() {
			live.Each(func() []string { return shown()[:min(ownerFolds, len(shown()))] }, func(id string) string { return id }, func(id string, _ func() string) { d.ownerFold(a, id) })
			live.From(func() int { return len(shown()) - ownerFolds }, func(rest int) {
				if rest <= 0 {
					return
				}
				word := d.tx.FlowOwnerMore(rest)
				ui.ButtonBase().Key("flow-more").Style(s.Height(kit.TouchReach(24)), s.Padding(0, 10), s.Radius(8), s.AlignSelf(s.Start), lit(s.Background(d.p.Text.Alpha(.04)))).
					KeepFocus().FocusRing(false).Label(word).OnClick(d.ctl.host.ShowSide).Children(func() {
					d.line(word, kit.FontLabel, kit.WeightRegular, d.tones.Tertiary)
				})
			})
		})
	})
}

// lineName is what a run is called where its owner shows it: the Workflow it
// runs, and for one of many what it is for.
func (d *pen) lineName(e *agentchat.FlowEntry) string {
	if name := d.templateName(e); name != "" && e.Owner.Kind != agentproto.FlowOwnerBot {
		return name
	}
	return say(d.tx, e.Name)
}

// foldLine is what that line of a run says.
type foldLine struct {
	name string
	told
	// asks says that the user can answer it here.
	asks bool
}

func (d *pen) foldLine(id string) foldLine {
	e, ok := d.ctl.flows().Get(id)
	if !ok {
		return foldLine{}
	}
	now := foldLine{name: d.lineName(e)}
	now.words, now.tone = d.runWords(e)
	if b := d.ctl.parts[id]; b != nil && b.run != nil {
		if now.asks = b.asks && d.ctl.flows().Reachable(e); now.asks {
			now.words = d.asksWords(b)
		} else {
			now.words = b.lineWords(d, now.words)
		}
	}
	return now
}

// ownerFold is a run that is under way as one line over a message box:
// which Workflow, where it stands, and what can be done with all of it. A
// press opens it to the small map and the nodes. While it is shut, what the
// run asks shows under it.
func (d *pen) ownerFold(a OwnerArgs, id string) {
	tx, ctl := d.tx, d.ctl
	key := a.Place + ":" + id
	open := live.Of(func() bool { return ctl.unfolded[key] })
	line := live.Memo(func() foldLine { return d.foldLine(id) })
	ui.Column().Style(wide, s.Padding(2, 4), s.Radius(12), stays, s.Background(d.p.Text.Alpha(.028)), s.BorderWidth(.5), s.BorderColor(d.p.Text.Alpha(.09))).Children(func() {
		ui.Row().Style(wide, s.Gap(2), middle, stays).Children(func() {
			ui.ButtonBase().Key("fold").Style(takesRest, s.Height(kit.TouchReach(30)), s.Padding(0, 6), s.Radius(8), s.Gap(7), s.Justify(s.Start), middle, lit(s.Background(d.p.Text.Alpha(.04)))).
				KeepFocus().FocusRing(false).Label(func() string { return tx.FlowTitle() + " " + line().name }).Expanded(open).OnClick(func() {
				if ctl.unfolded[key] {
					delete(ctl.unfolded, key)
					return
				}
				if ctl.unfolded == nil {
					ctl.unfolded = map[string]bool{}
				}
				ctl.unfolded[key] = true
			}).Children(func() {
				d.ofRun(id, d.runMark)
				d.line(tx.FlowTitle(), kit.FontLabel, kit.WeightStrong, d.tones.Secondary).Style(stays)
				d.line(func() string { return line().name }, kit.FontLabel, kit.WeightMedium, d.p.Text).Style(gives)
				d.line(func() string { return line().words }, kit.FontLabel, kit.WeightRegular, func() s.Color { return line().tone }).Style(takesRest, digits)
				ui.Show(open, func() {
					downIcon.DrawView(9, d.tones.Tertiary, sfsymbols.Medium, true).Style(stays)
				}, func() {
					goIcon.DrawView(9, d.tones.Tertiary, sfsymbols.Medium, true).Style(stays)
				})
			})
			d.ofRun(id, func(e *agentchat.FlowEntry) {
				if !d.ownerAway(e) {
					d.ownerActs(a, e)
				}
			})
		})
		live.Show(open, func() {
			// Over a message box the whole of a long Workflow scrolls in a
			// room of its own, so that the chat keeps most of the pane.
			ui.ScrollView().Style(wide, s.MaxHeight(ownerFoldH), stays).Children(func() {
				ui.Column().Style(wide, s.Padding(2, 2, 4, 2)).Children(func() { d.ownerRun(a, id) })
			})
		})
		d.partOf(id, func(b *board) {
			if !live.Read(func() bool { return line().asks }) || b == nil || !b.asks {
				return
			}
			o := askPlace{place: a.Place, w: live.Read(a.W) - 33, chat: true, foot: true}
			live.Show(func() bool { return !open() }, func() {
				ui.ScrollView().Style(wide, s.MaxHeight(ownerFoldH), stays).Children(func() {
					ui.Box().Style(wide, s.Padding(2, 12, 2, 12)).Children(func() { d.question(b, o) })
				})
			})
			// The answers stay in sight below a long plan.
			q := ctl.questionOf(b)
			ui.Column().Style(wide, s.Padding(8, 12, 10, 12), s.Gap(10), stays).Children(func() {
				d.questionAnswers(b, o, q, q.reply(a.Place))
			})
		})
	})
}

// ownerLine is the button that a line of the part is.
func (d *pen) ownerLine(key, label string) ui.Element {
	row := ui.ButtonBase().Key(key).Style(wide, s.Height(kit.TouchReach(ownerRowH)), s.Padding(0, 10), s.Radius(8), s.Gap(9), s.Justify(s.Start), middle, stays).
		KeepFocus().FocusRing(false).Label(label)
	row.Style(lit(s.Background(d.p.Text.Alpha(.04))))
	return row
}

// ownerOffer is the line that hands a task to a Workflow.
func (d *pen) ownerOffer(a OwnerArgs) {
	word := d.tx.FlowHandOver()
	d.ownerLine("hand-over", word).OnClick(func() { d.ctl.host.StartTask(a.Owner.ID) }).Children(func() {
		d.mark(16, 16, playIcon, 11, d.p.Accent)
		d.line(word, kit.FontBody, kit.WeightMedium, d.p.Text).Style(stays)
		live.Show(func() bool { return !a.Compact() }, func() {
			d.line(d.tx.FlowHandOverHint(), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Style(takesRest)
		})
	})
}

// ownerOver is a run that is over, as a line: the Workflow it ran, how it
// ended, and when. A press shows it on the Workflow side.
func (d *pen) ownerOver(e *agentchat.FlowEntry) {
	name := d.templateName(e)
	if name == "" {
		name = say(d.tx, e.Name)
	}
	words := d.tx.FlowRunStopped()
	if e.EndedHow != agentproto.FlowStopped {
		if words = d.tx.FlowRunEnded(); e.EndName != "" {
			words = say(d.tx, e.EndName)
		}
	}
	id := e.ID
	d.ownerLine("over:"+id, name).OnClick(func() { d.ctl.showRun(id, "") }).Children(func() {
		d.runMark(e)
		d.line(name, kit.FontBody, kit.WeightMedium, d.tones.Secondary).Style(s.Shrink(1), s.MinWidth(40))
		d.line(words, kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Style(takesRest)
		ui.Row().Style(s.Width(ownerAgeW), stays, s.Justify(s.End)).Children(func() {
			d.line(d.age(max(e.EndedAtMs, e.UpdatedAtMs)), kit.FontCaption, kit.WeightRegular, d.side.Meta).Style(digits)
		})
	})
}

// ownerRun is the run that is under way: its small map, then its nodes in
// the order the work takes.
func (d *pen) ownerRun(a OwnerArgs, id string) {
	d.partOf(id, func(b *board) {
		if b == nil {
			// Its home has not sent it yet: where it stands is known already.
			d.ofRun(id, func(e *agentchat.FlowEntry) {
				words, tone := d.runWords(e)
				d.ownerLine("run:"+id, words).OnClick(func() { d.ctl.showRun(id, "") }).Children(func() {
					d.runMark(e)
					d.line(words, kit.FontBody, kit.WeightMedium, tone).Style(takesRest)
				})
			})
			return
		}
		d.mapped(b)
		if b.pausedWhy() {
			d.whyPaused(b).Style(s.Background(d.p.Text.Alpha(.035)))
		}
		d.ownerMap(a, b)
		order := slices.DeleteFunc(b.inOrder(), (*node).small)
		for i, n := range order {
			d.ownerNode(a, b, n, i == len(order)-1)
		}
	})
}

// ownerMap is all of the run's drawing, small. A press opens its canvas.
func (d *pen) ownerMap(a OwnerArgs, b *board) {
	id := b.key.run
	ui.ButtonBase().Key("map").Style(wide, s.Height(ownerMapH), s.When(a.Compact, s.Height(84)), s.Margin(2, 0, 6, 0), s.Radius(12), stays, s.Overflow(s.Clip), s.Background(d.p.Text.Alpha(.028)), s.BorderWidth(.5), s.BorderColor(d.p.Text.Alpha(.09)), lit(s.Background(d.p.Text.Alpha(.05)))).
		FocusRing(false).Label(d.tx.FlowPhoneCanvas()).OnClick(func() { d.ctl.showRun(id, "") }).Children(func() {
		ui.Box().Style(s.Position(s.Absolute), wide, s.Height(s.Fill)).IgnoreInput(true).Draw(func(p *ui.Painter, r ui.Rect) { d.drawMap(p, r, b, true) })
		ui.Row().Style(s.Position(s.Absolute), s.Right(10), s.Top(8), s.Gap(2), middle).IgnoreInput(true).Children(func() {
			d.line(d.tx.FlowOwnerCanvas(), kit.FontCaption, kit.WeightRegular, d.tones.Tertiary)
			goIcon.DrawView(9, d.tones.Tertiary, sfsymbols.Medium, true).Style(stays)
		})
	})
}

// ownerMark is the mark of where a node stands in the run.
func (d *pen) ownerMark(b *board, n *node) {
	ui.Box().Style(square(16, 16)).Children(func() {
		mark := func(svg *ui.SVG, size float32, tone s.Color) {
			ui.Image(svg).Style(s.Width(size), s.Height(size), s.TextColor(tone))
		}
		switch b.state(n) {
		case agentproto.FlowNodeRunning:
			kit.RenderPixelOrbitSpinner(12, d.th.Dark, kit.SidebarStatusSpritePalette(d.st.Running), d.still)
		case agentproto.FlowNodeAsking:
			mark(askMark, 16, d.st.Pending)
		case agentproto.FlowNodeIdle, stateHeld:
			mark(pauseMark, 15, d.p.Text.Alpha(.42))
		case agentproto.FlowNodeDone, agentproto.FlowNodeKept:
			mark(doneMark, 15, d.p.Success)
		case agentproto.FlowNodeFailed:
			mark(backMark, 15, d.st.Pending)
		case agentproto.FlowNodePassed, agentproto.FlowNodeOff:
			mark(skipMark, 15, d.p.Text.Alpha(.30))
		default:
			mark(todoMark, 15, d.p.Text.Alpha(.26))
		}
	})
}

// ownerWords is the line beside a node's name: what it asks, what it waits
// for, or what came of it. A node the run has not reached says nothing. asks
// says that its question stands under it.
func (d *pen) ownerWords(b *board, n *node, asks bool) told {
	if asks {
		return told{d.asksWords(b), d.st.Pending.Mix(d.p.Text, .35)}
	}
	switch b.state(n) {
	case agentproto.FlowNodeRunning:
		return told{b.doing(d, n), d.tones.Secondary}
	case stateHeld:
		return told{d.tx.FlowRunPaused(), d.tones.Secondary}
	case agentproto.FlowNodeAsking:
		words := b.waitWords(n, d)
		if n.Kind == agentproto.FlowNodeAsk && n.Work != "" {
			words = plainLine(say(d.tx, n.Work))
		} else if w := b.asked(n); w != nil {
			words = plainLine(kit.FlowWhy(d.tx, w.Text))
		}
		return told{words, d.st.Pending.Mix(d.p.Text, .35)}
	case agentproto.FlowNodeIdle:
		return told{b.waitWords(n, d), d.tones.Secondary}
	case agentproto.FlowNodeFailed:
		return told{b.result(n, d), d.st.Pending.Mix(d.p.Text, .45)}
	case agentproto.FlowNodeDone, agentproto.FlowNodeKept, agentproto.FlowNodeStale:
		return told{b.result(n, d), d.tones.Tertiary}
	case agentproto.FlowNodePassed:
		return told{d.tx.FlowSkippedHere(), d.tones.Tertiary}
	case agentproto.FlowNodeOff:
		return told{d.tx.FlowLeftOut(), d.tones.Tertiary}
	}
	return told{}
}

// ownerNode is a node of the run as a line: where it stands, its name, a few
// words, who does it, and how long it took. A node that asks has its question
// under it. A press shows the node on the canvas of the run.
func (d *pen) ownerNode(a OwnerArgs, b *board, n *node, last bool) {
	name, id, run := say(d.tx, n.Name), n.ID, b.key.run
	h := kit.TouchReach(ownerRowH)
	asks := b.asks && b.ask.Node == n.ID && d.ctl.flows().Reachable(b.entry)
	ui.Column().Key("node:"+id).Style(wide, stays).Children(func() {
		if !last {
			// The line that joins the marks of the nodes.
			ui.Box().Style(s.Position(s.Absolute), s.Left(17.5), s.Top(h/2+10), s.Bottom(-(h/2 - 10)), s.Width(1), s.Background(d.p.Text.Alpha(.12))).IgnoreInput(true)
		}
		d.ownerLine("open", name).OnClick(func() { d.ctl.showRun(run, id) }).Children(func() {
			d.ownerMark(b, n)
			tone := d.p.Text
			switch n.state {
			case agentproto.FlowNodeTodo, agentproto.FlowNodeStale:
				tone = d.tones.Secondary
			case agentproto.FlowNodePassed, agentproto.FlowNodeOff:
				tone = d.tones.Tertiary
			}
			d.line(name, kit.FontBody, kit.WeightMedium, tone).Style(s.Shrink(1), s.MinWidth(48))
			ui.Box().Style(s.Grow(1), s.Shrink(1000), s.MinWidth(0)).Children(func() {
				live.From(func() told { return d.ownerWords(b, n, asks) }, func(now told) {
					if now.words != "" {
						d.line(now.words, kit.FontLabel, kit.WeightRegular, now.tone)
					}
				})
			})
			if n.round > 1 && !live.Read(a.Compact) {
				d.line(d.tx.FlowChipRound(n.round), kit.FontCaption, kit.WeightRegular, d.side.Meta).Style(digits, stays)
			}
			d.nodeFace(b, n, 16)
			ui.Row().Style(s.Width(ownerAgeW), stays, s.Justify(s.End)).Children(func() {
				v := n.visit
				if v == nil || v.EnteredMs <= 0 {
					return
				}
				tone, weight, took := d.side.Meta, kit.WeightRegular, live.Just(d.took(v.LeftMs-v.EnteredMs))
				if v.LeftMs <= 0 {
					took = d.lasts(v.EnteredMs)
				}
				if n.state == agentproto.FlowNodeRunning {
					tone, weight = d.st.Running, kit.WeightMedium
				}
				d.line(took, kit.FontCaption, s.Weight(weight), tone).Style(digits)
			})
		})
		if asks {
			in, room := ownerIn, live.Read(a.W)
			if a.Fold {
				room -= 13 // the frame of the line it is opened under
			}
			ui.Box().Style(wide, s.Padding(2, 10, 10, in), stays).Children(func() {
				d.question(b, askPlace{place: a.Place, w: room - in - 10, chat: a.Fold, foot: a.Fold})
			})
		}
	})
}
