package workflows

import (
	"maps"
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
	"kong/internal/ui/workflows/layout"
	"kong/locales"
)

// listW is the width of the list beside the canvas.
const listW = float32(256)

// stripH is the height of the page's strip where the window gives it none,
// and under tightW a strip has no room for words on its buttons. Under mendsW
// it has none for what a Workflow is for beside what is to be put right in it.
// chipW is about what one of the chips of a run's strip takes, and nameW what
// the run's name gets before any of them shows.
const (
	stripH = float32(44)
	tightW = float32(560)
	mendsW = float32(960)
	chipW  = float32(100)
	nameW  = float32(80)
)

// settle decides what the page shows and brings its canvas up to date. It
// returns nil while there is nothing to draw yet.
func (ctl *Controller) settle(tx locales.Messages, phone bool) *board {
	flows := ctl.flows()
	gone := false
	if t, ok := flows.Template(ctl.at.server, ctl.at.template); ok && t.BuiltIn && ctl.changedBoard(ctl.at) == nil {
		// What the user made of it for every project stands in for it.
		if own, changed := ctl.forAll(t.ID); changed {
			ctl.at = shown{server: own.ServerID, template: own.ID}
			ctl.host.Settled()
		}
	}
	if ctl.at.fresh {
		at, ok := ctl.drawn()
		if !ok {
			return nil // the page says what to do
		}
		ctl.at = at
		ctl.host.Settled()
	}
	switch at := ctl.at; {
	case at.run != "":
		_, ok := flows.Get(at.run)
		gone = !ok && !flows.Loading()
	case at.template != "":
		_, ok := flows.Template(at.server, at.template)
		gone = !ok && !flows.Loading()
	default:
		gone = true
	}
	if next := ctl.next; gone && next != (shown{}) {
		ctl.next = shown{}
		if _, ok := flows.Template(next.server, next.template); ok {
			ctl.at, gone = next, false
			ctl.host.Settled()
		}
	}
	if gone {
		ctl.at, ctl.board = shown{}, nil
		if phone {
			// The screen of a phone shows what was opened, and that is gone:
			// the app goes back to the list.
			ctl.screen = false
			return nil
		}
		if ctl.at = ctl.first(tx); ctl.at == (shown{}) {
			return nil
		}
		ctl.list.flows = ctl.at.run == ""
		ctl.host.Settled()
	}
	b := ctl.turn(ctl.at)
	if id := ctl.at.run; id != "" {
		flows.Watch(id)
		e, ok := flows.Get(id)
		if !ok {
			return nil
		}
		f, _ := e.Whole()
		if f == nil {
			return nil
		}
		if b.run == nil || b.seq != f.LastSeq || b.run != f {
			b.load(f.Drawing, tx)
			b.follow(e, f)
		}
		ctl.hear(tx, b)
		return b
	}
	t, ok := flows.Template(ctl.at.server, ctl.at.template)
	if !ok {
		return nil
	}
	// What the user changed here and its computer does not have yet stands
	// before what the computer says, and so does an earlier version while it
	// is looked at.
	if b.graph == nil || b.version != t.Version && !b.ed.sending && !b.ed.stale && !b.looksBack() {
		if b.graph != nil && t.By != nil && b.version == t.Version-1 {
			b.ed.remember(b.drawing) // an agent's change is taken back like the user's own
		}
		b.version = t.Version
		b.load(t.Drawing, tx)
	}
	b.ed.can = ctl.canEdit(b)
	ctl.hear(tx, b)
	return b
}

// first is what the page shows when it opens: a run that is under way, one that
// waits for the user before the others, or the Workflow to start next.
func (ctl *Controller) first(tx locales.Messages) shown {
	at := shown{}
	for _, e := range ctl.flows().Runs() {
		if e.Owner.Kind == agentproto.FlowOwnerNode || e.Over() {
			continue
		}
		if e.State == agentproto.FlowWaiting {
			return shown{run: e.ID}
		}
		if at.run == "" {
			at.run = e.ID
		}
	}
	if at.run == "" {
		return ctl.last(tx)
	}
	return at
}

// RenderPage draws the Workflow side: the list, and the canvas of the run or
// the Workflow that is picked.
func (ctl *Controller) RenderPage(a PageArgs) {
	d := ctl.pen(a.Theme, a.Palette, a.Tx)
	d.phone, d.clock = a.Phone, live.Every(20*time.Second, nil)
	if !ctl.warmed {
		ctl.warmed = true
		go layout.Warm()
	}
	// The list stands beside the canvas where there is room for both.
	alone := live.Of(func() bool { return a.Phone || a.W() < listW+420 })
	live.Sync(func() { d.follow(alone()) })
	ui.Row().Style(wide, s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0), s.Align(s.Stretch)).Label(a.Tx.FlowTitle()).Children(func() {
		ui.Show(func() bool { return !alone() }, func() {
			ui.Column().Style(s.Width(listW), s.Height(s.Fill), stays, s.Background(a.Surface)).Children(func() {
				d.list(a)
				ui.Box().Style(s.Position(s.Absolute), s.Top(0), s.Bottom(0), s.Right(0), s.Width(.5), s.Background(d.p.Text.Alpha(.11))).IgnoreInput(true)
			})
		})
		ui.Column().Style(takesRest, s.Height(s.Fill)).Children(func() {
			d.top(a, alone)
			d.body(a)
		})
	})
	ui.DynamicOn(live.Of(func() *board { return ctl.shows }), func(b *board) {
		if b == nil {
			return
		}
		if a.Phone {
			d.nodeSheet(b)
			d.kindSheet(b)
		}
		d.asideSheet(b, d.pastAside(b))
		d.asideSheet(b, d.fitsAside(b))
		d.asideSheet(b, d.costAside(b))
	})
}

// follow has the page go by the runs and the Workflows as they are now.
func (d *pen) follow(alone bool) {
	ctl := d.ctl
	ctl.phone, ctl.alone = d.phone, alone
	if !alone && ctl.openMenu == switchMenu {
		ctl.openMenu = "" // the list stands beside the canvas now
	}
	b := ctl.settle(d.tx, d.phone)
	ctl.takeTalkAlong()
	if ctl.shows = b; b == nil {
		return
	}
	if d.phone {
		b.letAskedGo()
	} else {
		b.pickAsked()
	}
	if !b.ed.can {
		b.menu = nil
	}
	if d.phone && b.card != nil {
		// The card that sends the run back has the screen, and no sheet comes up
		// when it goes.
		b.sel = ""
	}
	b.aim = d.aims(b)
	if b.news != nil {
		if left := newsLast - ctl.now().Sub(time.UnixMilli(b.news.at)); left >= 0 {
			live.Again(left + time.Millisecond) // it is no news for ever
		}
	}
}

// aims is the node that what the user writes under the question of a run sends
// the work back to, "" for none.
func (d *pen) aims(b *board) string {
	a := d.ctl.asks[b.key.run]
	if a == nil || !b.asks || a.visit != b.ask.Visit || !b.takesWords() {
		return ""
	}
	for _, place := range slices.Sorted(maps.Keys(a.at)) {
		r := a.at[place]
		if r.text == "" || r.busy {
			continue
		}
		if m, known := d.means(b, r, d.meanings(b, strings.HasPrefix(place, chatPlace("")))); known && m.to != "" {
			return m.to
		}
	}
	return ""
}

// body is what stands under the strip: the canvas, or what is there without
// one.
func (d *pen) body(a PageArgs) {
	ctl := d.ctl
	type body struct {
		board *board
		// fresh is the empty canvas of a Workflow that is about to be said. On a
		// phone the nodes are a list on the page's own colour, until the user
		// opens the canvas.
		fresh, list bool
	}
	now := live.Of(func() body {
		b := ctl.shows
		return body{board: b, fresh: b == nil && ctl.at.fresh, list: a.Phone && b != nil && !b.full}
	})
	stage := ui.Box().Style(wide, s.Grow(1), s.MinHeight(0), s.Overflow(s.Clip), s.Background(d.ground()))
	if a.Back != nil {
		stage.Style(live.Style(func() s.Attr {
			if now().list {
				return s.Background(a.Back())
			}
			return s.Attr{}
		}))
	}
	stage.Children(func() {
		ui.DynamicOn(now, func(now body) {
			switch {
			case now.fresh:
				d.makeSketch()
			case now.board == nil:
				d.nothing()
			case now.list:
				d.phoneBody(now.board)
			default:
				d.stage(now.board)
			}
		})
	})
}

// nothing stands in place of the canvas while nothing can be drawn.
func (d *pen) nothing() {
	word := live.Of(func() string {
		flows := d.ctl.flows()
		if e, ok := flows.Get(d.ctl.at.run); ok {
			if _, err := e.Whole(); err != nil {
				return d.ctl.host.FormatError(err)
			} else if !flows.Reachable(e) {
				return d.tx.FlowHomeAway(d.ctl.host.ServerLabel(e.ServerID))
			}
		}
		if flows.Loading() || d.ctl.at != (shown{}) {
			return d.tx.FlowLoading()
		}
		return d.tx.FlowNothing()
	})
	ui.Column().Style(wide, s.Height(s.Fill), centre, s.Gap(10)).Children(func() {
		kit.RenderEmptyMark(d.p)
		d.text(word, kit.FontBody, kit.WeightRegular, d.tones.Tertiary).Style(s.MaxWidth(360), s.TextAlign(s.Center))
	})
}

// top is the strip over the canvas: what it shows, where a run stands, and
// what can be done to the whole of it.
func (d *pen) top(a PageArgs, alone func() bool) {
	ctl := d.ctl
	type top struct {
		board        *board
		alone, fresh bool
	}
	// Under a bar that has the title, the strip still says what shows and
	// holds its buttons.
	height := func() float32 {
		if h := a.HeaderH(); h > 0 {
			return h
		}
		return stripH
	}
	room := live.Of(func() float32 {
		if alone() {
			return a.W() - a.Left() // the window's own buttons stand there
		}
		return a.W() - listW
	})
	row := ui.Row().Style(wide, s.Height(live.Of(height)), s.Gap(8), middle, stays, live.Style(func() s.Attr {
		left := float32(20)
		if alone() {
			left = a.Left() + 14
		}
		return s.Padding(0, a.Right()+12, 0, left)
	}))
	if a.Drag {
		row.DragWindow()
	}
	row.Children(func() {
		live.From(func() top { return top{ctl.shows, alone(), ctl.at.fresh} }, func(now top) {
			if now.alone && a.Lead != nil {
				a.Lead()
			}
			if now.alone && !a.Phone { // a phone has the list as a page of its Tasks tab
				d.switcher(a)
			}
			b := now.board
			if b == nil {
				if now.fresh {
					d.line(d.tx.FlowNew(), kit.FontReading, kit.WeightStrong, d.p.Text)
				}
				if ui.Spacer(); now.fresh {
					live.From(func() bool { return room() < tightW }, d.talkButton)
				}
				return
			}
			d.board(b, func() {
				if b.run != nil {
					d.runTop(b, room)
				} else {
					d.templateTop(b, room)
				}
			})
		})
	})
	d.rule()
}

// switchMenu is the list as it opens where the window has no room for it.
const switchMenu = "flows-switch"

// switcher opens the list under a button where the window has no room for it.
func (d *pen) switcher(a PageArgs) {
	ctl := d.ctl
	open := live.Via(func() bool { return ctl.openMenu == switchMenu }, func(on bool) {
		if ctl.innerMenu = ""; on {
			ctl.openMenu, ctl.menuOf = switchMenu, ctl.at
		} else if ctl.openMenu == switchMenu {
			ctl.openMenu = ""
		}
	})
	live.Sync(func() {
		if ctl.openMenu == switchMenu && ctl.at != ctl.menuOf {
			ctl.openMenu, ctl.innerMenu = "", "" // something in it was picked
		}
	})
	btn := d.iconButton("switch", kit.WorkflowIcon, 26, 14, d.tx.FlowTitle(), d.tones.Secondary)
	btn.KeepFocus().OnClick(func() { open.Set(!open.Peek()) })
	ui.PopoverBase(btn, open, func(panel ui.Element) {
		kit.ApplyAttachedPopoverMotion(panel)
		panel.Style(s.Direction(s.Vertical), s.Width(listW+24), s.Height(live.Of(func() float32 { return max(260, min(560, a.H()-70)) })), s.Radius(12), s.Overflow(s.Clip),
			s.Background(d.surf.PopoverBg), s.BorderWidth(.5), s.BorderColor(d.p.Text.Alpha(.14)), s.Shadow(s.BoxShadow{Y: 8, Blur: 28, Color: s.RGBA(15, 18, 30, .18)})).Label(d.tx.FlowTitle())
		panel.Children(func() {
			in, bare := *d, a
			in.nested = true
			bare.HeaderH, bare.Lead = live.Just(float32(0)), nil
			in.list(bare)
		})
	}, ui.Placement{Offset: 5})
}

// templateTop is the strip of a Workflow: its name, where it counts and what it
// is for, what keeps it from being started, and what can be done with it. On a
// phone it leaves out where it counts and what it is for.
func (d *pen) templateTop(b *board, room func() float32) {
	t, ok := d.ctl.flows().Template(b.key.server, b.key.template)
	if !ok {
		ui.Spacer()
		return
	}
	// The words of one of Kong's are in the user's language while they are
	// as Kong wrote them.
	now := b.changed(t)
	tight := live.Read(func() bool { return room() < tightW })
	mends := len(b.marks) > 0 && !b.looksBack() && live.Read(func() bool { return room() < mendsW })
	if b.ed.can {
		name := d.nameField(b, now)
		if mends && !tight {
			name.Style(stays) // the note on what is to be put right gives way
		}
	} else {
		d.line(say(d.tx, now.Name), kit.FontReading, kit.WeightStrong, d.p.Text).Style(s.Shrink(1), s.MinWidth(40))
	}
	if !d.phone {
		d.scope(t)
	}
	switch {
	case d.phone, mends:
		ui.Spacer()
	case b.ed.can:
		d.aboutField(b, now)
	default:
		d.line(say(d.tx, now.About), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Style(takesRest)
	}
	if b.looksBack() {
		return // an earlier version is looked at: nothing is done to it
	}
	// A Workflow that does not add up cannot be started: the strip says what
	// is to be put right, and a press goes there.
	if len(b.marks) > 0 {
		d.marksChip(b)
		d.mendButton(b, d.p.Text)
	}
	if d.ctl.flows().Connected(t.ServerID) {
		d.talkButton(mends || tight)
	}
	kit.PageSolidButton("start", d.p, d.tx.FlowStart(), 26, kit.FontLabel, false).Disabled(len(b.marks) > 0).OnClick(func() { d.ctl.startOf(b.key) })
	d.templateMenu(b, t)
}

// plainField is a text of the strip that a press writes into where it stands.
func (d *pen) plainField(in *ui.TextInputElement) ui.Element {
	return in.Style(s.Height(26), s.Padding(0, 7), s.Radius(7), d.writes())
}

// nameField is the name of a Workflow as a field, as wide as what stands in
// it.
func (d *pen) nameField(b *board, t agentchat.FlowTemplateEntry) ui.Element {
	ctl, written := d.ctl, s.Of(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightStrong))
	return d.plainField(d.entry("flow-name:"+b.key.template, say(d.tx, t.Name), func(text string) { ctl.rename(b, d.tx, text, t.About) }, func(text *ui.Signal[string]) *ui.TextInputElement {
		in := ui.TextInputBase(text)
		in.Key("name").Label(d.tx.FlowNameField()).Style(s.Margin(0, -5, 0, -7), written, s.TextColor(d.p.Text), s.Shrink(1), s.MinWidth(48),
			s.Width(func() float32 { return max(48, min(ui.ShapeText(text.Get(), written, 0).Width+16, 300)) }))
		kit.FocusWanted(in, &ctl.naming, text.Get)
		return in
	}))
}

// aboutField are the words about a Workflow, as a field.
func (d *pen) aboutField(b *board, t agentchat.FlowTemplateEntry) {
	d.plainField(d.entry("flow-about:"+b.key.template, say(d.tx, t.About), func(text string) { d.ctl.rename(b, d.tx, t.Name, text) }, func(text *ui.Signal[string]) *ui.TextInputElement {
		in := ui.TextInputBase(text).Placeholder(d.tx.FlowAboutField())
		in.Key("about").Label(d.tx.FlowAboutField()).Style(takesRest, s.Margin(0, 0, 0, -3), s.FontSize(kit.FontLabel), s.TextColor(d.tones.Tertiary), s.PlaceholderColor(d.tones.Tertiary))
		return in
	}))
}

// templateMenu is what else can be done with a Workflow. On a phone, whose list
// of nodes has no corner for them, it also takes a change back and makes it
// again.
func (d *pen) templateMenu(b *board, t agentchat.FlowTemplateEntry) {
	ctl := d.ctl
	if !ctl.flows().Connected(t.ServerID) {
		return
	}
	more := d.iconButton("more", moreIcon, 26, 14, d.tx.FlowMore(), d.tones.Secondary)
	d.menu(more, "flow-more", d.tx.FlowMore(), func() []menuItem {
		items := d.flowItems(t)
		if d.phone && b.ed.can {
			items = append([]menuItem{
				{icon: &backIcon, label: d.tx.FlowUndo(), off: len(b.ed.undo) == 0, run: func() { ctl.undo(b, d.tx) }},
				{icon: &redoIcon, label: d.tx.FlowRedo(), off: len(b.ed.redo) == 0, run: func() { ctl.redo(b, d.tx) }},
				{line: true}}, items...)
		}
		return items
	})
}

// marksChip says what keeps the Workflow on the canvas from being started.
func (d *pen) marksChip(b *board) {
	words := d.tx.FlowMarksCount(len(b.marks))
	if len(b.marks) == 1 {
		words = markWords(d.tx, b.marks[0])
	}
	tone := d.p.Danger
	chip := ui.ButtonBase().Key("marks").Style(s.Height(22), s.Padding(0, 9), s.Radius(11), s.Gap(5), middle, gives, s.Background(tone.Alpha(.12))).KeepFocus().FocusRing(false).Label(words)
	chip.Style(kit.Hovered(s.Background(tone.Alpha(.20))))
	chip.OnClick(func() {
		for _, m := range b.marks {
			if n := b.node(m.Node); n != nil {
				b.sel = n.ID
				d.goTo(b, n)
				return
			}
		}
	})
	chip.Children(func() {
		d.line(words, kit.FontCaption, kit.WeightMedium, tone.Mix(d.p.Text, .25))
	})
}

// runFits is what the strip of a run has room for: a tight one shows its buttons
// as their icons, and without endAway the button that ends the run. What is not
// needed to steer the run shows only in the room the rest leaves: first what
// changed, then what it used, then its Workflow.
type runFits struct{ tight, endAway, changed, used, of bool }

func (d *pen) runFits(b *board, room float32) runFits {
	e, f := b.entry, b.run
	out := runFits{tight: room < tightW, endAway: room < 300}
	spare := room - tightW - nameW
	fits := func(w float32) bool {
		if spare < w {
			return false
		}
		spare -= w
		return true
	}
	out.changed = len(f.Fits) > 0 && fits(chipW)
	out.used = (f.Use.Tokens > 0 || f.Limit > 0) && fits(chipW)
	t := d.templateName(e)
	out.of = t != "" && t != d.runName(e) && fits(chipW)
	return out
}

// runTop is the strip of a run: its name, where it stands, and what can be
// done with all of it.
func (d *pen) runTop(b *board, room func() float32) {
	e, f := b.entry, b.run
	fits := live.Read(func() runFits { return d.runFits(b, room()) })
	tight := fits.tight
	d.line(d.runName(e), kit.FontReading, kit.WeightStrong, d.p.Text).Style(s.Shrink(1), s.MinWidth(40))
	if fits.of {
		d.line(d.templateName(e), kit.FontLabel, kit.WeightRegular, d.tones.Secondary).Style(stays)
	}
	if !tight {
		d.linkTags(e)
	}
	words, tone := d.runWords(e)
	if tone == d.side.Meta {
		tone = d.tones.Secondary
	}
	// Where the run stands; a press brings that node into view.
	state := ui.ButtonBase().Key("state").Style(s.Height(22), s.Padding(0, 9), s.Radius(11), s.Gap(5), middle, s.Background(tone.Alpha(.12))).KeepFocus().FocusRing(false).Label(words)
	if tight {
		state.Style(s.Shrink(1), s.MinWidth(40)) // the buttons beside it stay whole
	} else {
		state.Style(stays)
	}
	at := b.focus()
	if state.Disabled(at == nil); at != nil {
		state.Style(kit.Hovered(s.Background(tone.Alpha(.20))))
		state.OnClick(func() { d.goTo(b, at) })
	}
	state.Children(func() {
		d.line(words, kit.FontCaption, kit.WeightMedium, tone.Mix(d.p.Text, .25)).Style(s.MinWidth(0))
	})
	// What the run changed against its Workflow. Without the room it is in
	// the menu, as what the run used always is.
	if fits.changed {
		d.fitsChip(b)
	}
	if fits.used {
		d.costChip(b)
	}
	ui.Spacer()
	if !d.ctl.flows().Reachable(e) {
		d.line(d.tx.FlowHomeAway(d.ctl.host.ServerLabel(e.ServerID)), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Style(gives)
		return
	}
	button := func(key string, ic kit.IconRef, label string, tone s.Color, run func()) {
		if tight {
			d.iconButton(key, ic, 28, 12, label, tone).OnClick(run)
			return
		}
		d.ghost(key, ic, label, tone).OnClick(run)
	}
	do := func(what string) func() {
		return func() { d.act(b, agentproto.FlowAct{Do: what}) }
	}
	if f.State != agentproto.FlowOver {
		d.talkButton(tight)
	}
	// A run that went well is kept as a Workflow of the user's own, with the
	// nodes and wires it came to have.
	more := d.iconButton("more", moreIcon, 26, 14, d.tx.FlowMore(), d.tones.Secondary)
	d.menu(more, "flow-run-more", d.tx.FlowMore(), func() []menuItem {
		name := d.templateName(e)
		if name == "" {
			name = d.runName(e)
		}
		items := []menuItem{{icon: &kit.WorkflowIcon, label: d.tx.FlowKeepRun(), run: func() { d.ctl.keepRun(d.tx, e, f, name) }}}
		// What it used, and the number of tokens at which it asks.
		items = append(items, menuItem{icon: &kit.MobileUsageIcon, label: d.tx.FlowCostTitle(), end: d.costShort(f), run: func() { d.ctl.openCost(b) }})
		if len(f.Fits) > 0 && !fits.changed {
			items = append([]menuItem{{icon: &penIcon, label: d.tx.FlowFitsTitle(), end: d.tx.FlowFitsCount(len(f.Fits)), run: func() { d.ctl.openFits(b) }}}, items...)
		}
		if tight {
			items = append(items, d.linkItems(e)...)
		}
		if fits.endAway && f.State != agentproto.FlowOver {
			items = append(items, menuItem{line: true}, menuItem{icon: &stopIcon, label: d.tx.FlowEnd(), danger: true, run: do(agentproto.FlowDoEnd)})
		}
		if id := e.ID; f.State == agentproto.FlowOver {
			items = append(items, menuItem{line: true}, menuItem{icon: &trashIcon, label: d.tx.FlowRemove(), danger: true, run: func() { d.ctl.asked = id }})
		}
		return items
	})
	switch f.State {
	case agentproto.FlowOver:
	case agentproto.FlowPaused:
		button("resume", playIcon, d.tx.FlowResume(), d.p.Text, do(agentproto.FlowDoResume))
	default:
		button("pause", pauseIcon, d.tx.FlowPause(), d.tones.Secondary, do(agentproto.FlowDoPause))
	}
	if f.State != agentproto.FlowOver && !fits.endAway {
		button("end", stopIcon, d.tx.FlowEnd(), d.tones.Secondary, do(agentproto.FlowDoEnd))
	}
}

// kindSay is the sentence of the menu of kinds. A menu has the caret in it at
// once. A sheet has it without the caret, so that no keyboard comes up over the
// kinds as it opens.
func (d *pen) kindSay(b *board, m *kindMenu, rowH float32, caret bool) {
	send := func() {
		switch {
		case strings.TrimSpace(m.text) == "":
		case d.ctl.canSay(b):
			d.ctl.sayStep(b, d.tx, m)
		default:
			d.ctl.addNode(b, d.tx, agentproto.FlowNodeAgent, m.text)
		}
	}
	ui.Row().Style(wide, s.Height(rowH-2), s.Padding(0, 2, 0, 9), s.Gap(8), middle, stays).Children(func() {
		kit.NewTabIcon.DrawView(12, d.tones.Tertiary, sfsymbols.Medium, true).Style(stays)
		text := live.Field(func() *string { return &m.text })
		words := ui.TextInputBase(text).Placeholder(d.tx.FlowMenuSay()).OnSubmit(send)
		words.Style(s.Grow(1), s.MinWidth(0), s.FontSize(kit.FontBody), s.TextColor(d.p.Text), s.PlaceholderColor(d.tones.Tertiary)).Label(d.tx.FlowMenuSay())
		if caret {
			words.AutoFocus()
		}
		// Nothing else says that Return sends it.
		ui.Show(func() bool { return strings.TrimSpace(text.Get()) != "" }, func() { d.sendButton(live.Just(false), send) })
	})
}

// kindRule is the line between two parts of the menu of kinds. It keeps the
// same room on both sides: a box as wide as the menu with room in it, not a
// line with room around it that would run out on the right.
func (d *pen) kindRule() {
	ui.Box().Style(wide, s.Padding(2, 4, 4, 4), stays).Children(func() {
		ui.Box().Style(wide, s.Height(.5), s.Background(d.p.Text.Alpha(.10)))
	})
}

// kindList are the kinds a new node can be of: the user's own, the kinds
// that come with Kong, and making a kind of one's own.
func (d *pen) kindList(b *board, m *kindMenu, rowH float32) {
	row := func(key string, ic kit.IconRef, name, note string, run func()) {
		row := ui.ButtonBase().Key(key).Style(wide, s.Height(rowH), s.Padding(0, 9), s.Radius(8), s.Gap(10), s.Justify(s.Start), middle, stays).KeepFocus().FocusRing(false).Label(name)
		row.Style(kit.Hovered(s.Background(d.p.Hover)))
		row.OnClick(run)
		row.Children(func() {
			ui.Box().Style(square(18, 18)).Children(func() {
				ic.DrawView(14, d.tones.Secondary, sfsymbols.Medium, true)
			})
			// A name the user gave may be long: it is cut before it pushes
			// the line out of the menu.
			d.line(name, kit.FontBody, kit.WeightMedium, d.p.Text).Style(gives)
			d.line(note, kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Style(takesRest)
		})
	}
	// The user's own come first: they made them for work like this.
	own := live.Read(func() []agentproto.FlowKind { return d.ctl.flows().Kinds(b.key.server) })
	for _, k := range own {
		row("own:"+k.ID, markIcon(k.Mark), k.Name, k.About, func() { d.ctl.putNode(b, d.tx, newOwnNode(k)) })
	}
	if len(own) > 0 {
		d.kindRule()
	}
	for _, kind := range offeredKinds(m) {
		row(kind, kindIcon(kind), kindName(d.tx, kind), kindNote(d.tx, kind), func() { d.ctl.addNode(b, d.tx, kind, m.text) })
	}
	d.kindRule()
	row("make-own", kit.NewTabIcon, d.tx.FlowOwnMake(), d.tx.FlowOwnMakeNote(), func() { d.ctl.makeOwn(b, d.tx, m.text) })
}
