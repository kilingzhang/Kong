package workflows

import (
	"cmp"
	"slices"
	"strings"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// OwnerArgs describe the part that something a Workflow was started for shows
// of its runs: a task, for one (docs/specs/workflows.md 7).
type OwnerArgs struct {
	Args
	// Place tells the surfaces that show the same owner apart.
	Place string
	Owner agentproto.FlowOwner
	// Wanted is what a new run is asked for until the user writes it anew,
	// ServerID the computer it goes to first, and ProjectID the project it
	// works in there, "" where none is known.
	Wanted, ServerID, ProjectID string
	// From is the chat of a Bot that a new run starts from, "" for none. Who
	// is that chat's agent, and Mode its permission mode.
	From string
	Who  agentproto.FlowAgent
	Mode string
	// Fixed says that nothing can be started here, and Compact that the room
	// is narrow: a line leaves out what it can do without.
	Fixed, Compact bool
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
	icon       kit.IconRef
	name, open string
	show       func()
	// gone says that it is not there any more.
	gone bool
}

// owner tells what a run belongs to. One that tries a Workflow out belongs to
// nothing, and one that does a node shows with the run it is part of.
func (d *pen) owner(e *agentchat.FlowEntry) (ownerLink, bool) {
	tx, host := d.tx, d.ctl.host
	var o ownerLink
	switch e.Owner.Kind {
	case agentproto.FlowOwnerTask:
		o = ownerLink{icon: kit.TaskIcon, name: tx.FlowOwnerTask(), open: tx.FlowOwnerOpenTask()}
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

// RenderOwner draws what its owner shows of a Workflow: the run that is
// under way as a small map and its nodes, the runs that are over as a line
// each, and what hands the owner to a Workflow while none runs.
func (ctl *Controller) RenderOwner(c *ui.Context, a OwnerArgs) {
	var runs, over []*agentchat.FlowEntry
	for _, e := range ctl.flows().Of(a.Owner.Kind, a.Owner.ID) {
		if e.Over() {
			over = append(over, e)
		} else {
			runs = append(runs, e)
		}
	}
	if a.Fold {
		if len(runs) > 0 {
			ctl.pen(c, a.Theme, a.Palette, a.Tx).ownerFolds(c, a, runs)
		}
		return
	}
	var live *agentchat.FlowEntry
	if len(runs) > 0 {
		live = runs[0]
	}
	if live == nil && len(over) == 0 && a.Fixed {
		return
	}
	d := ctl.pen(c, a.Theme, a.Palette, a.Tx)
	ui.Column(c.Key("flow-part")).FillWidth().Padding(20, 0, 0, 0).Shrink(0).Children(func() {
		d.ownerHead(c, a, live)
		switch {
		case live != nil:
			d.ownerRun(c, a, live)
		case !a.Fixed:
			d.ownerOffer(c, a)
		}
		for _, e := range over[:min(ownerOver, len(over))] {
			d.ownerOver(c, e)
		}
	})
}

// ownerHead heads the part: the Workflow that runs, how long it has, and
// what can be done with all of it.
func (d *pen) ownerHead(c *ui.Context, a OwnerArgs, e *agentchat.FlowEntry) {
	tx, ctl := d.tx, d.ctl
	ui.Row(c.Key("head")).FillWidth().Height(28).Padding(0, 4, 0, 10).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
		d.line(c, tx.FlowTitle(), kit.FontLabel, kit.WeightStrong, d.tones.Secondary).Shrink(0)
		if e == nil {
			return
		}
		name := d.templateName(e)
		if name == "" {
			name = say(tx, e.Name)
		}
		d.line(c, name, kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Shrink(1).MinWidth(0)
		ui.Spacer(c)
		if !ctl.flows().Reachable(e) {
			d.line(c, tx.FlowHomeAway(ctl.host.ServerLabel(e.ServerID)), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Shrink(1).MinWidth(0)
			return
		}
		var words []string
		if e.Round > 1 {
			words = append(words, tx.FlowChipRound(e.Round))
		}
		if e.State == agentproto.FlowPaused {
			words = append(words, tx.FlowRunPaused())
		} else if !a.Compact && e.StartedAtMs > 0 {
			words = append(words, d.took(d.now.UnixMilli()-e.StartedAtMs))
		}
		d.line(c, strings.Join(words, " · "), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).FontFeatures("tnum").Margin(0, 4, 0, 0).Shrink(0)
		d.ownerActs(c, a, e)
	})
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
func (d *pen) ownerActs(c *ui.Context, a OwnerArgs, e *agentchat.FlowEntry) {
	tx, ctl, id := d.tx, d.ctl, e.ID
	do := func(what string) func() { return func() { ctl.doRun(tx, id, what) } }
	if e.State == agentproto.FlowPaused {
		d.iconButton(c, "resume", playIcon, 24, 11, tx.FlowResume(), d.tones.Secondary).OnClick(do(agentproto.FlowDoResume))
	} else {
		d.iconButton(c, "pause", pauseIcon, 24, 11, tx.FlowPause(), d.tones.Tertiary).OnClick(do(agentproto.FlowDoPause))
	}
	more := d.iconButton(c, "more", moreIcon, 24, 0, tx.FlowMore(), d.tones.Tertiary)
	ctl.host.AttachMenu(c, d.p, more, "flow-part:"+a.Place+":"+a.Owner.ID, tx.FlowTitle(), func() []kit.ActionSheetItem {
		return []kit.ActionSheetItem{
			{Label: tx.FlowPhoneCanvas(), Run: func() { ctl.showRun(id, "") }},
			{Separator: true},
			{Label: tx.FlowEnd(), Destructive: true, Run: do(agentproto.FlowDoEnd)},
		}
	})
}

// ownerFolds are the runs under way over a message box, a line each: those that
// ask the user first, then in the order they began. What finds no room is one
// more line that leads to the Workflow side.
func (d *pen) ownerFolds(c *ui.Context, a OwnerArgs, runs []*agentchat.FlowEntry) {
	slices.SortStableFunc(runs, func(x, y *agentchat.FlowEntry) int {
		asks := func(e *agentchat.FlowEntry) int {
			if e.State == agentproto.FlowWaiting {
				return 0
			}
			return 1
		}
		return cmp.Or(cmp.Compare(asks(x), asks(y)), cmp.Compare(x.StartedAtMs, y.StartedAtMs), cmp.Compare(x.ID, y.ID))
	})
	shown := runs[:min(ownerFolds, len(runs))]
	ui.Column(c.Key("flow-lines")).FillWidth().Gap(4).Shrink(0).Children(func() {
		for _, e := range shown {
			d.ownerFold(c, a, e)
		}
		if rest := len(runs) - len(shown); rest > 0 {
			word := d.tx.FlowOwnerMore(rest)
			more := ui.ButtonBase(c.Key("flow-more")).Height(kit.TouchReach(c, 24)).Padding(0, 10).Radius(8).AlignSelf(ui.Start).KeepFocus().FocusRing(false).Label(word)
			if more.Pressed() || kit.TouchHover(c, more) {
				more.Background(d.p.Text.Alpha(.04))
			}
			more.OnClick(d.ctl.host.ShowSide).Children(func() {
				d.line(c, word, kit.FontLabel, kit.WeightRegular, d.tones.Tertiary)
			})
		}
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

// ownerFold is a run that is under way as one line over a message box:
// which Workflow, where it stands, and what can be done with all of it. A
// press opens it to the small map and the nodes. While it is shut, a node
// that asks shows under it with its answers.
func (d *pen) ownerFold(c *ui.Context, a OwnerArgs, e *agentchat.FlowEntry) {
	tx, ctl := d.tx, d.ctl
	key := a.Place + ":" + e.ID
	open := ctl.unfolded[key]
	name := d.lineName(e)
	words, tone := d.runWords(e)
	ui.Column(c.Key("flow-line:"+e.ID)).FillWidth().Padding(2, 4).Radius(12).Shrink(0).
		Background(d.p.Text.Alpha(.028)).Border(.5, d.p.Text.Alpha(.09)).Children(func() {
		ui.Row(c.Key("head")).FillWidth().Gap(2).AlignItems(ui.Center).Shrink(0).Children(func() {
			fold := ui.ButtonBase(c.Key("fold")).Grow(1).Basis(0).MinWidth(0).Height(kit.TouchReach(c, 30)).Padding(0, 6).Radius(8).Gap(7).
				Justify(ui.Start).AlignItems(ui.Center).KeepFocus().FocusRing(false).Label(tx.FlowTitle() + " " + name)
			if fold.Pressed() || kit.TouchHover(c, fold) {
				fold.Background(d.p.Text.Alpha(.04))
			}
			fold.OnClick(func() {
				if ctl.unfolded == nil {
					ctl.unfolded = map[string]bool{}
				}
				if ctl.unfolded[key] = !open; open {
					delete(ctl.unfolded, key)
				}
			})
			fold.Children(func() {
				d.runMark(c, e)
				d.line(c, tx.FlowTitle(), kit.FontLabel, kit.WeightStrong, d.tones.Secondary).Shrink(0)
				d.line(c, name, kit.FontLabel, kit.WeightMedium, d.p.Text).Shrink(1).MinWidth(0)
				d.line(c, words, kit.FontLabel, kit.WeightRegular, tone).Grow(1).Basis(0).MinWidth(0).FontFeatures("tnum")
				mark := goIcon
				if open {
					mark = downIcon
				}
				mark.DrawView(c, 9, d.tones.Tertiary, sfsymbols.Medium, true).Shrink(0)
			})
			if !ctl.flows().Reachable(e) {
				d.line(c, tx.FlowHomeAway(ctl.host.ServerLabel(e.ServerID)), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Shrink(1).MinWidth(0).Margin(0, 6, 0, 0)
				return
			}
			d.ownerActs(c, a, e)
		})
		if open {
			// Over a message box the whole of a long Workflow scrolls in a
			// room of its own, so that the chat keeps most of the pane.
			ui.Scroll(c.Key("all")).FillWidth().MaxHeight(ownerFoldH).Shrink(0).Children(func() {
				ui.Column(c.Key("col")).FillWidth().Padding(2, 2, 4, 2).Children(func() { d.ownerRun(c, a, e) })
			})
			return
		}
		b := ctl.part(tx, e)
		if b == nil || !ctl.flows().Reachable(e) {
			return
		}
		for _, n := range b.inOrder() {
			if len(b.answers(n)) > 0 {
				ui.Column(c.Key("asks")).FillWidth().Padding(0, 2, 2, 2).Shrink(0).Children(func() { d.ownerNode(c, a, b, n, true) })
				return
			}
		}
	})
}

// ownerLine is the button that a line of the part is.
func (d *pen) ownerLine(c *ui.Context, key, label string) ui.Element {
	row := ui.ButtonBase(c.Key(key)).FillWidth().Height(kit.TouchReach(c, ownerRowH)).Padding(0, 10).Radius(8).Gap(9).Justify(ui.Start).AlignItems(ui.Center).Shrink(0).
		KeepFocus().FocusRing(false).Label(label)
	if row.Pressed() || kit.TouchHover(c, row) {
		row.Background(d.p.Text.Alpha(.04))
	}
	return row
}

// ownerOffer is the line that hands the owner to a Workflow.
func (d *pen) ownerOffer(c *ui.Context, a OwnerArgs) {
	word := d.tx.FlowHandOver()
	d.ownerLine(c, "hand-over", word).OnClick(func() { d.ctl.HandOver(a) }).Children(func() {
		ui.Box(c.Key("mark")).Size(16, 16).Center().Shrink(0).Children(func() { playIcon.DrawView(c, 11, d.p.Accent, sfsymbols.Medium, true) })
		d.line(c, word, kit.FontBody, kit.WeightMedium, d.p.Text).Shrink(0)
		if !a.Compact {
			d.line(c, d.tx.FlowHandOverHint(), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Grow(1).Basis(0).MinWidth(0)
		}
	})
}

// ownerOver is a run that is over, as a line: the Workflow it ran, how it
// ended, and when. A press shows it on the Workflow side.
func (d *pen) ownerOver(c *ui.Context, e *agentchat.FlowEntry) {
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
	d.ownerLine(c, "over:"+id, name).OnClick(func() { d.ctl.showRun(id, "") }).Children(func() {
		d.runMark(c, e)
		d.line(c, name, kit.FontBody, kit.WeightMedium, d.tones.Secondary).Shrink(1).MinWidth(40)
		d.line(c, words, kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Grow(1).Basis(0).MinWidth(0)
		ui.Row(c.Key("age")).Width(ownerAgeW).Shrink(0).Justify(ui.End).Children(func() {
			d.line(c, d.ago(max(e.EndedAtMs, e.UpdatedAtMs)), kit.FontCaption, kit.WeightRegular, d.side.Meta).FontFeatures("tnum")
		})
	})
}

// ownerRun is the run that is under way: its small map, then its nodes in
// the order the work takes.
func (d *pen) ownerRun(c *ui.Context, a OwnerArgs, e *agentchat.FlowEntry) {
	b := d.ctl.part(d.tx, e)
	if b == nil {
		// Its home has not sent it yet: where it stands is known already.
		words, tone := d.runWords(e)
		id := e.ID
		d.ownerLine(c, "run:"+id, words).OnClick(func() { d.ctl.showRun(id, "") }).Children(func() {
			d.runMark(c, e)
			d.line(c, words, kit.FontBody, kit.WeightMedium, tone).Grow(1).Basis(0).MinWidth(0)
		})
		return
	}
	if !b.sized || !b.placed {
		c.Invalidate() // the map measures and places the nodes; the order follows
	}
	if b.pausedWhy() {
		d.whyPaused(c, b).Background(d.p.Text.Alpha(.035))
	}
	d.ownerMap(c, a, b)
	var order []*node
	for _, n := range b.inOrder() {
		if !n.small() {
			order = append(order, n)
		}
	}
	for i, n := range order {
		d.ownerNode(c, a, b, n, i == len(order)-1)
	}
}

// ownerMap is all of the run's drawing, small. A press opens its canvas.
func (d *pen) ownerMap(c *ui.Context, a OwnerArgs, b *board) {
	id, h := b.key.run, ownerMapH
	if a.Compact {
		h = 84
	}
	card := ui.ButtonBase(c.Key("map")).FillWidth().Height(h).Margin(2, 0, 6, 0).Radius(12).Shrink(0).Clip().FocusRing(false).Label(d.tx.FlowPhoneCanvas()).
		Background(d.p.Text.Alpha(.028)).Border(.5, d.p.Text.Alpha(.09))
	if card.Pressed() || kit.TouchHover(c, card) {
		card.Background(d.p.Text.Alpha(.05))
	}
	card.OnClick(func() { d.ctl.showRun(id, "") })
	card.Children(func() {
		ui.Box(c.Key("ink")).Absolute().Fill().IgnoreInput(true).Draw(func(p *ui.Painter, r ui.Rect) { d.drawMap(p, r, b, true) })
		ui.Row(c.Key("open")).Absolute().Right(10).Top(8).Gap(2).AlignItems(ui.Center).IgnoreInput(true).Children(func() {
			d.line(c, d.tx.FlowOwnerCanvas(), kit.FontCaption, kit.WeightRegular, d.tones.Tertiary)
			goIcon.DrawView(c, 9, d.tones.Tertiary, sfsymbols.Medium, true).Shrink(0)
		})
	})
}

// ownerMark is the mark of where a node stands in the run.
func (d *pen) ownerMark(c *ui.Context, b *board, n *node) {
	ui.Box(c.Key("mark")).Size(16, 16).Center().Shrink(0).Children(func() {
		mark := func(svg *ui.SVG, size float32, tone ui.Color) { ui.Image(c, svg).Size(size, size).TextColor(tone) }
		switch b.state(n) {
		case agentproto.FlowNodeRunning:
			kit.RenderPixelOrbitSpinner(c, 12, d.th.Dark, kit.SidebarStatusSpritePalette(d.st.Running), d.still)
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
// for, or what came of it. A node the run has not reached says nothing.
func (d *pen) ownerWords(b *board, n *node) (string, ui.Color) {
	switch b.state(n) {
	case agentproto.FlowNodeRunning:
		return "", d.tones.Secondary
	case stateHeld:
		return d.tx.FlowRunPaused(), d.tones.Secondary
	case agentproto.FlowNodeAsking:
		if n.Kind == agentproto.FlowNodeAsk && n.Work != "" {
			return firstLine(say(d.tx, n.Work)), d.st.Pending.Mix(d.p.Text, .35)
		}
		if w := b.asked(n); w != nil {
			return firstLine(kit.FlowWhy(d.tx, w.Text)), d.st.Pending.Mix(d.p.Text, .35)
		}
		return b.waitWords(n, d), d.st.Pending.Mix(d.p.Text, .35)
	case agentproto.FlowNodeIdle:
		return b.waitWords(n, d), d.tones.Secondary
	case agentproto.FlowNodeFailed:
		return b.result(n, d), d.st.Pending.Mix(d.p.Text, .45)
	case agentproto.FlowNodeDone, agentproto.FlowNodeKept, agentproto.FlowNodeStale:
		return b.result(n, d), d.tones.Tertiary
	case agentproto.FlowNodePassed:
		return d.tx.FlowSkippedHere(), d.tones.Tertiary
	case agentproto.FlowNodeOff:
		return d.tx.FlowLeftOut(), d.tones.Tertiary
	}
	return "", d.tones.Tertiary
}

// ownerNode is a node of the run as a line: where it stands, its name, a few
// words, who does it, and how long it took. A node that asks has its answers
// under it. A press shows the node on the canvas of the run.
func (d *pen) ownerNode(c *ui.Context, a OwnerArgs, b *board, n *node, last bool) {
	name, id, run := say(d.tx, n.Name), n.ID, b.key.run
	h := kit.TouchReach(c, ownerRowH)
	asks := len(b.answers(n)) > 0 && d.ctl.flows().Reachable(b.entry)
	ui.Column(c.Key("node:" + id)).FillWidth().Shrink(0).Children(func() {
		if !last {
			// The line that joins the marks of the nodes.
			ui.Box(c.Key("rail")).Absolute().Left(17.5).Top(h/2 + 10).Bottom(-(h/2 - 10)).Width(1).Background(d.p.Text.Alpha(.12)).IgnoreInput(true)
		}
		d.ownerLine(c, "open", name).OnClick(func() { d.ctl.showRun(run, id) }).Children(func() {
			d.ownerMark(c, b, n)
			tone := d.p.Text
			switch n.state {
			case agentproto.FlowNodeTodo, agentproto.FlowNodeStale:
				tone = d.tones.Secondary
			case agentproto.FlowNodePassed, agentproto.FlowNodeOff:
				tone = d.tones.Tertiary
			}
			d.line(c, name, kit.FontBody, kit.WeightMedium, tone).Shrink(1).MinWidth(48)
			ui.Box(c.Key("note")).Grow(1).Shrink(1000).MinWidth(0).Children(func() {
				if words, tone := d.ownerWords(b, n); words != "" {
					d.line(c, words, kit.FontLabel, kit.WeightRegular, tone)
				}
			})
			if n.round > 1 && !a.Compact {
				d.line(c, d.tx.FlowChipRound(n.round), kit.FontCaption, kit.WeightRegular, d.side.Meta).FontFeatures("tnum").Shrink(0)
			}
			d.nodeFace(c, b, n, 16)
			ui.Row(c.Key("age")).Width(ownerAgeW).Shrink(0).Justify(ui.End).Children(func() {
				v := n.visit
				if v == nil || v.EnteredMs <= 0 {
					return
				}
				tone, weight, till := d.side.Meta, kit.WeightRegular, v.LeftMs
				if n.state == agentproto.FlowNodeRunning {
					tone, weight = d.st.Running, kit.WeightMedium
				}
				if till <= 0 {
					till = d.now.UnixMilli()
				}
				d.line(c, d.took(till-v.EnteredMs), kit.FontCaption, weight, tone).FontFeatures("tnum")
			})
		})
		if asks {
			// A yes here is a yes to what the run changed too.
			ui.Column(c.Key("say")).FillWidth().Padding(2, 10, 8, ownerIn).Gap(4).Shrink(0).Children(func() {
				d.ownerFits(c, b)
				d.ownerAnswers(c, b, n)
			})
		}
	})
}

// ownerAnswers are what the user can say to a node that asks, as buttons: the
// yes first. Sending the work back asks where to, which the canvas shows.
func (d *pen) ownerAnswers(c *ui.Context, b *board, n *node) {
	run, id := b.key.run, n.ID
	ui.Row(c.Key("answers")).FillWidth().Gap(8).Wrap().AlignItems(ui.Center).Children(func() {
		for i, a := range b.answers(n) {
			word := (&ink{d: d, b: b}).answerWord(n, a)
			say := func() {
				if b.asksWhere(n, a.exit) {
					// Where the work goes back to is asked on the canvas,
					// which shows the ways it can take.
					d.ctl.showRun(run, id)
					d.ctl.board.full, d.ctl.back = true, id
					return
				}
				d.answer(b, n, a.exit)
			}
			h := kit.TouchReach(c, 28)
			if i == 0 {
				kit.PageSolidButton(c, "answer:"+a.exit, d.p, word, h, kit.FontLabel, false).OnClick(say)
				continue
			}
			kit.PageGhostButton(c, "answer:"+a.exit, d.p, word, func() {
				d.line(c, word, kit.FontLabel, kit.WeightMedium, d.p.Text)
			}).Height(h).Border(.5, d.p.Text.Alpha(.16)).OnClick(say)
		}
	})
}
