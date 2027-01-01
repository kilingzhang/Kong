package workflows

import (
	"fmt"
	"slices"
	"strings"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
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
func (ctl *Controller) RenderPage(c *ui.Context, a PageArgs) {
	d := ctl.pen(c, a.Theme, a.Palette, a.Tx)
	if !ctl.warmed {
		ctl.warmed = true
		go layout.Warm()
	}
	d.phone, ctl.phone = a.Phone, a.Phone
	b := ctl.settle(a.Tx, a.Phone)
	ctl.takeTalkAlong()
	if b != nil {
		b.aim = ""
		if a.Phone {
			b.letAskedGo()
		} else {
			b.pickAsked()
		}
	}
	ctl.frame++
	defer ctl.leaveFields()
	ui.Row(c.Key("flows-page")).Fill().MinWidth(0).MinHeight(0).AlignItems(ui.Stretch).Label(a.Tx.FlowTitle()).Children(func() {
		wide := !a.Phone && a.W >= listW+420
		ctl.alone = !wide
		if wide {
			ui.Column(c.Key("list")).Width(listW).FillHeight().Shrink(0).Background(a.Surface).Children(func() {
				d.list(c, a)
				ui.Box(c.Key("edge")).Absolute().Top(0).Bottom(0).Right(0).Width(.5).Background(d.p.Text.Alpha(.11)).IgnoreInput(true)
			})
		}
		ui.Column(c.Key("page")).Grow(1).Basis(0).MinWidth(0).FillHeight().Children(func() {
			d.top(c, a, b, !wide)
			stage := ui.Box(c.Key("stage")).FillWidth().Grow(1).MinHeight(0).Clip().Background(d.ground())
			// On a phone the nodes are a list on the page's own colour, until
			// the user opens the canvas.
			list := a.Phone && b != nil && !b.full
			if list && a.Back.A > 0 {
				stage.Background(a.Back)
			}
			stage.Children(func() {
				switch {
				case b == nil && ctl.at.fresh:
					d.makeSketch(c)
				case b == nil:
					d.nothing(c)
				case list:
					d.phoneBody(c, b)
				default:
					d.stage(c, b)
				}
			})
		})
	})
	if a.Phone && b != nil {
		d.nodeSheet(c, b)
		d.kindSheet(c, b)
	}
	if b != nil {
		d.pastSheet(c, b)
		d.fitsSheet(c, b)
		d.costSheet(c, b)
	}
	if b != nil && b.moving && !d.still {
		c.Invalidate()
	}
}

// nothing stands in place of the canvas while nothing can be drawn.
func (d *pen) nothing(c *ui.Context) {
	word := d.tx.FlowNothing()
	if d.ctl.flows().Loading() || d.ctl.at != (shown{}) {
		word = d.tx.FlowLoading()
	}
	if e, ok := d.ctl.flows().Get(d.ctl.at.run); ok {
		if _, err := e.Whole(); err != nil {
			word = d.ctl.host.FormatError(err)
		} else if !d.ctl.flows().Reachable(e) {
			word = d.tx.FlowHomeAway(d.ctl.host.ServerLabel(e.ServerID))
		}
	}
	ui.Column(c.Key("nothing")).Fill().Center().Gap(10).Children(func() {
		kit.RenderEmptyMark(c, d.p)
		d.text(c, word, kit.FontBody, kit.WeightRegular, d.tones.Tertiary).MaxWidth(360).TextAlign(ui.Center)
	})
}

// top is the strip over the canvas: what it shows, where a run stands, and
// what can be done to the whole of it.
func (d *pen) top(c *ui.Context, a PageArgs, b *board, alone bool) {
	left := float32(20)
	if alone {
		left = a.Left + 14
	}
	// Under a bar that has the title, the strip still says what shows and
	// holds its buttons.
	h := a.HeaderH
	if h <= 0 {
		h = stripH
	}
	row := ui.Row(c.Key("top")).FillWidth().Height(h).Padding(0, a.Right+12, 0, left).Gap(8).AlignItems(ui.Center).Shrink(0)
	if a.Drag {
		row.DragWindow()
	}
	row.Children(func() {
		if alone && a.Lead != nil {
			a.Lead()
		}
		if alone && !a.Phone { // a phone has the list as a page of its Tasks tab
			d.switcher(c, a)
		}
		room := a.W - listW
		if alone {
			room = a.W - a.Left // the window's own buttons stand there
		}
		switch {
		case b == nil:
			if d.ctl.at.fresh {
				d.line(c, d.tx.FlowNew(), kit.FontReading, kit.WeightStrong, d.p.Text)
			}
			if ui.Spacer(c); d.ctl.at.fresh {
				d.talkButton(c, room < tightW)
			}
		case b.run != nil:
			d.runTop(c, b, room)
		default:
			d.templateTop(c, b, room)
		}
	})
	d.rule(c, "top-line")
}

// switchMenu is the list as it opens where the window has no room for it.
const switchMenu = "flows-switch"

// switcher opens the list under a button where the window has no room for it.
func (d *pen) switcher(c *ui.Context, a PageArgs) {
	ctl := d.ctl
	btn := d.iconButton(c, "switch", kit.WorkflowIcon, 26, 14, d.tx.FlowTitle(), d.tones.Secondary)
	btn.KeepFocus().OnClick(func() {
		if ctl.openMenu == switchMenu {
			ctl.openMenu = ""
			return
		}
		ctl.openMenu, ctl.menuOf = switchMenu, ctl.at
	})
	if ctl.openMenu == switchMenu && ctl.at != ctl.menuOf {
		ctl.openMenu = "" // something in it was picked
	}
	open := ctl.openMenu == switchMenu
	ui.PopoverBase(c, btn, &open, func(panel ui.Element) {
		kit.ApplyAttachedPopoverMotion(c, panel)
		panel.Column().Margin(5, 0, 0, 0).Width(listW+24).Height(max(260, min(560, a.H-70))).Radius(12).Clip().Background(d.surf.PopoverBg).Border(.5, d.p.Text.Alpha(.14)).
			Shadow(0, 8, 28, 0, ui.RGBA(15, 18, 30, .18)).Label(d.tx.FlowTitle())
		a.HeaderH, a.Lead = 0, nil
		panel.Children(func() {
			in := *d
			in.nested = true
			in.list(c, a)
		})
	})
	if !open {
		ctl.innerMenu = ""
	}
	if !open && ctl.openMenu == switchMenu {
		ctl.openMenu = ""
	}
}

// templateTop is the strip of a Workflow: its name, where it counts and what it
// is for, what keeps it from being started, and what can be done with it. On a
// phone it leaves out where it counts and what it is for.
func (d *pen) templateTop(c *ui.Context, b *board, room float32) {
	t, ok := d.ctl.flows().Template(b.key.server, b.key.template)
	if !ok {
		ui.Spacer(c)
		return
	}
	// The words of one of Kong's are in the user's language while they are
	// as Kong wrote them.
	now := b.changed(t)
	mends := len(b.marks) > 0 && !b.looksBack() && room < mendsW
	if b.ed.can {
		name := d.nameField(c, b, now)
		if mends && room >= tightW {
			name.Shrink(0) // the note on what is to be put right gives way
		}
	} else {
		d.line(c, say(d.tx, now.Name), kit.FontReading, kit.WeightStrong, d.p.Text).Shrink(1).MinWidth(40)
	}
	if !d.phone {
		d.scope(c, t)
	}
	switch {
	case d.phone, mends:
		ui.Spacer(c)
	case b.ed.can:
		d.aboutField(c, b, now)
	default:
		d.line(c, say(d.tx, now.About), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Grow(1).Basis(0).MinWidth(0)
	}
	if b.looksBack() {
		return // an earlier version is looked at: nothing is done to it
	}
	// A Workflow that does not add up cannot be started: the strip says what
	// is to be put right, and a press goes there.
	if len(b.marks) > 0 {
		d.marksChip(c, b)
		d.mendButton(c, b, d.p.Text)
	}
	if d.ctl.flows().Connected(t.ServerID) {
		d.talkButton(c, mends || room < tightW)
	}
	kit.PageSolidButton(c, "start", d.p, d.tx.FlowStart(), 26, kit.FontLabel, false).Disabled(len(b.marks) > 0).OnClick(func() { d.ctl.startOf(b.key) })
	d.templateMenu(c, b, t)
}

// plainField is a text of the strip that a press writes into where it stands.
func (d *pen) plainField(in ui.Element) ui.Element {
	in.Height(26).Padding(0, 7).Radius(7)
	switch {
	case in.Focused():
		in.Background(d.p.Text.Alpha(.065))
	case in.Hovered():
		in.Background(d.p.Text.Alpha(.04))
	}
	return in
}

// nameField is the name of a Workflow as a field, as wide as what stands in
// it.
func (d *pen) nameField(c *ui.Context, b *board, t agentchat.FlowTemplateEntry) ui.Element {
	ctl := d.ctl
	name := d.plainField(d.entry("flow-name:"+b.key.template, say(d.tx, t.Name), func(text string) { ctl.rename(b, d.tx, text, t.About) }, func(text *string) ui.Element {
		w, _ := c.MeasureText(0, ui.Span{Text: *text, Size: kit.FontReading, Weight: kit.WeightStrong})
		return ui.TextInputBase(c.Key("name"), text).Bind(&ctl.name).Margin(0, -5, 0, -7).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).TextColor(d.p.Text).Label(d.tx.FlowNameField()).
			Width(max(48, min(w+16, 300))).Shrink(1).MinWidth(48)
	}))
	if ctl.naming {
		ctl.naming = false
		ctl.name.SelectAll(c)
	}
	return name
}

// aboutField are the words about a Workflow, as a field.
func (d *pen) aboutField(c *ui.Context, b *board, t agentchat.FlowTemplateEntry) {
	d.plainField(d.entry("flow-about:"+b.key.template, say(d.tx, t.About), func(text string) { d.ctl.rename(b, d.tx, t.Name, text) }, func(text *string) ui.Element {
		return ui.TextInputBase(c.Key("about"), text).Grow(1).Basis(0).MinWidth(0).Margin(0, 0, 0, -3).FontSize(kit.FontLabel).TextColor(d.tones.Tertiary).
			Placeholder(d.tx.FlowAboutField()).PlaceholderColor(d.tones.Tertiary).Label(d.tx.FlowAboutField())
	}))
}

// templateMenu is what else can be done with a Workflow. On a phone, whose list
// of nodes has no corner for them, it also takes a change back and makes it
// again.
func (d *pen) templateMenu(c *ui.Context, b *board, t agentchat.FlowTemplateEntry) {
	ctl := d.ctl
	if !ctl.flows().Connected(t.ServerID) {
		return
	}
	more := d.iconButton(c, "more", moreIcon, 26, 14, d.tx.FlowMore(), d.tones.Secondary)
	d.menu(c, more, "flow-more", d.tx.FlowMore(), func() []menuItem {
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
func (d *pen) marksChip(c *ui.Context, b *board) {
	words := d.tx.FlowMarksCount(len(b.marks))
	if len(b.marks) == 1 {
		words = markWords(d.tx, b.marks[0])
	}
	tone := d.p.Danger
	chip := ui.ButtonBase(c.Key("marks")).Height(22).Padding(0, 9).Radius(11).Gap(5).AlignItems(ui.Center).Shrink(1).MinWidth(0).KeepFocus().FocusRing(false).Label(words).Background(tone.Alpha(.12))
	if kit.TouchHover(c, chip) {
		chip.Background(tone.Alpha(.20))
	}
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
		d.line(c, words, kit.FontCaption, kit.WeightMedium, tone.Mix(d.p.Text, .25))
	})
}

// runTop is the strip of a run: its name, where it stands, and what can be
// done with all of it. A tight strip leaves out the Workflow's name and shows
// the buttons as their icons.
func (d *pen) runTop(c *ui.Context, b *board, room float32) {
	e, f := b.entry, b.run
	// What is not needed to steer the run shows only in the room the rest
	// leaves: first what changed, then what it used, then its Workflow.
	tight, spare := room < tightW, room-tightW-nameW
	endAway := room < 300 // the menu has it
	fits := func(w float32) bool {
		if spare < w {
			return false
		}
		spare -= w
		return true
	}
	changed := len(f.Fits) > 0 && fits(chipW)
	used := (f.Use.Tokens > 0 || f.Limit > 0) && fits(chipW)
	d.line(c, d.runName(e), kit.FontReading, kit.WeightStrong, d.p.Text).Shrink(1).MinWidth(40)
	if t := d.templateName(e); t != "" && t != d.runName(e) && fits(chipW) {
		d.line(c, t, kit.FontLabel, kit.WeightRegular, d.tones.Secondary).Shrink(0)
	}
	if !tight {
		d.linkTags(c, e)
	}
	words, tone := d.runWords(e)
	if tone == d.side.Meta {
		tone = d.tones.Secondary
	}
	// Where the run stands; a press brings that node into view.
	state := ui.ButtonBase(c.Key("state")).Height(22).Padding(0, 9).Radius(11).Gap(5).AlignItems(ui.Center).Shrink(0).KeepFocus().FocusRing(false).Label(words).Background(tone.Alpha(.12))
	if tight {
		state.Shrink(1).MinWidth(40) // the buttons beside it stay whole
	}
	at := b.focus()
	if state.Disabled(at == nil); at != nil {
		if kit.TouchHover(c, state) {
			state.Background(tone.Alpha(.20))
		}
		state.OnClick(func() { d.goTo(b, at) })
	}
	state.Children(func() {
		d.line(c, words, kit.FontCaption, kit.WeightMedium, tone.Mix(d.p.Text, .25)).MinWidth(0)
	})
	// What the run changed against its Workflow. Without the room it is in
	// the menu, as what the run used always is.
	if changed {
		d.fitsChip(c, b)
	}
	if used {
		d.costChip(c, b)
	}
	ui.Spacer(c)
	if !d.ctl.flows().Reachable(e) {
		d.line(c, d.tx.FlowHomeAway(d.ctl.host.ServerLabel(e.ServerID)), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Shrink(1).MinWidth(0)
		return
	}
	button := func(key string, ic kit.IconRef, label string, tone ui.Color, run func()) {
		if tight {
			d.iconButton(c, key, ic, 28, 12, label, tone).OnClick(run)
			return
		}
		d.ghost(c, key, ic, label, tone).OnClick(run)
	}
	do := func(what string) func() {
		return func() { d.act(b, agentproto.FlowAct{Do: what}) }
	}
	if f.State != agentproto.FlowOver {
		d.talkButton(c, tight)
	}
	// A run that went well is kept as a Workflow of the user's own, with the
	// nodes and wires it came to have.
	more := d.iconButton(c, "more", moreIcon, 26, 14, d.tx.FlowMore(), d.tones.Secondary)
	d.menu(c, more, "flow-run-more", d.tx.FlowMore(), func() []menuItem {
		name := d.templateName(e)
		if name == "" {
			name = d.runName(e)
		}
		items := []menuItem{{icon: &kit.WorkflowIcon, label: d.tx.FlowKeepRun(), run: func() { d.ctl.keepRun(d.tx, e, f, name) }}}
		// What it used, and the number of tokens at which it asks.
		items = append(items, menuItem{icon: &kit.MobileUsageIcon, label: d.tx.FlowCostTitle(), end: d.costShort(f), run: func() { d.ctl.openCost(b) }})
		if len(f.Fits) > 0 && !changed {
			items = append([]menuItem{{icon: &penIcon, label: d.tx.FlowFitsTitle(), end: d.tx.FlowFitsCount(len(f.Fits)), run: func() { d.ctl.openFits(b) }}}, items...)
		}
		if tight {
			items = append(items, d.linkItems(e)...)
		}
		if endAway && f.State != agentproto.FlowOver {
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
	if f.State != agentproto.FlowOver && !endAway {
		button("end", stopIcon, d.tx.FlowEnd(), d.tones.Secondary, do(agentproto.FlowDoEnd))
	}
}

// stage is the canvas with what floats over it. What floats lies beside the
// canvas, not inside it: the canvas takes every press that reaches it.
func (d *pen) stage(c *ui.Context, b *board) {
	canvas := ui.Box(c.Key("canvas")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Label(d.tx.FlowCanvas())
	x, y, over := canvas.PointerPosition()
	if b.drag.mode == "" {
		b.ptr.x, b.ptr.y, b.ptr.over = x, y, over
	}
	canvas.HandleInput(func(ev ui.InputEvent) bool { return d.input(b, ev) })
	switch {
	case b.drag.mode == "wire" || b.ptr.port != "":
		canvas.Cursor(ui.CursorCrosshair)
	case b.drag.mode != "" && b.drag.moved:
		canvas.Cursor(ui.CursorGrabbing)
	case b.ptr.btn != "" || b.ptr.tool >= 0 || b.ptr.act != "":
		canvas.Cursor(ui.CursorPointer)
	}
	canvas.Draw(func(p *ui.Painter, r ui.Rect) { d.draw(p, r, b) })
	d.controls(c, b)
	if b.run != nil {
		d.minimap(c, b)
	}
	d.placeBar(c, b)
	d.newsBar(c, b)
	d.backCard(c, b)
	d.pauseNote(c, b)
	if d.phone {
		// The panel of a node and the menu of kinds are sheets there.
		d.toNodes(c, b)
		return
	}
	d.inspector(c, b)
	d.pastPanel(c, b)
	d.fitsPanel(c, b)
	d.costPanel(c, b)
	d.kindMenu(c, b)
}

// goTo brings a node before the user: into the middle of the canvas, and as
// its sheet where a phone shows the nodes as a list.
func (d *pen) goTo(b *board, n *node) {
	if d.phone && !b.full {
		b.sel = n.ID
		return
	}
	b.goTo(n)
}

// kindMenu asks what the new node is. A sentence is enough: a model draws what
// it takes, and without one it is a session that is told it.
func (d *pen) kindMenu(c *ui.Context, b *board) {
	m := b.menu
	if m == nil {
		return
	}
	if !b.ed.can {
		b.menu = nil
		return
	}
	const w, rowH = float32(280), float32(34)
	// The sentence, the user's own kinds, those of Kong, and making a new
	// one, with a line between each.
	own := len(d.ctl.flows().Kinds(b.key.server))
	h := 10 + 32 + 7 + rowH*float32(len(offeredKinds(m))+own+1) + 7
	if own > 0 {
		h += 7
	}
	q := kit.EaseOutCubic(m.born)
	if d.still {
		q = 1
	}
	x, y := max(8, min(m.x, b.rect.W-w-8)), m.y
	if m.low {
		y -= h
	}
	y = max(8, min(y, b.rect.H-h-8))
	menu := d.float(ui.Column(c.Key("kinds")).Absolute().Left(x).Top(y + (1-q)*6).Width(w).MaxHeight(max(120, b.rect.H-16)).Radius(12).Clip().Opacity(q)).Label(d.tx.FlowAddNode())
	menu.OnShortcut(0, ui.KeyEscape, func() { b.menu = nil })
	menu.Children(func() {
		// The sentence stays; a user with many kinds of their own scrolls
		// through the kinds under it.
		ui.Column(c.Key("top")).FillWidth().Padding(5, 5, 0, 5).Shrink(0).Children(func() {
			d.kindSay(c, b, m, rowH, true)
			d.kindRule(c, "rule")
		})
		ui.Scroll(c.Key("scroll")).FillWidth().Shrink(1).MinHeight(0).Children(func() {
			ui.Column(c.Key("col")).FillWidth().Padding(0, 5, 5, 5).Children(func() { d.kindList(c, b, m, rowH) })
		})
	})
}

// offeredKinds are the kinds a new node can be of.
func offeredKinds(m *kindMenu) []string {
	if m.wire != "" {
		// Nothing leads on from an End, so none goes between two nodes.
		return slices.DeleteFunc(slices.Clone(kinds), func(k string) bool { return k == agentproto.FlowNodeEnd })
	}
	return kinds
}

// kindSay is the sentence of the menu of kinds. A menu has the caret in it at
// once. A sheet has it without the caret, so that no keyboard comes up over the
// kinds as it opens.
func (d *pen) kindSay(c *ui.Context, b *board, m *kindMenu, rowH float32, caret bool) {
	send := func() {
		switch {
		case strings.TrimSpace(m.text) == "":
		case d.ctl.canSay(b):
			d.ctl.sayStep(b, d.tx, m)
		default:
			d.ctl.addNode(b, d.tx, agentproto.FlowNodeAgent, m.text)
		}
	}
	ui.Row(c.Key("say")).FillWidth().Height(rowH-2).Padding(0, 2, 0, 9).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
		kit.NewTabIcon.DrawView(c, 12, d.tones.Tertiary, sfsymbols.Medium, true).Shrink(0)
		words := ui.TextInputBase(c.Key("words"), &m.text).Grow(1).MinWidth(0).FontSize(kit.FontBody).TextColor(d.p.Text).
			Placeholder(d.tx.FlowMenuSay()).PlaceholderColor(d.tones.Tertiary).Label(d.tx.FlowMenuSay())
		if caret {
			words.AutoFocus()
		}
		words.OnSubmit(send)
		if strings.TrimSpace(m.text) != "" {
			d.sendButton(c, false, send) // nothing else says that Return sends it
		}
	})
}

// kindRule is the line between two parts of the menu of kinds. It keeps the
// same room on both sides: a box as wide as the menu with room in it, not a
// line with room around it that would run out on the right.
func (d *pen) kindRule(c *ui.Context, key string) {
	ui.Box(c.Key(key)).FillWidth().Padding(2, 4, 4, 4).Shrink(0).Children(func() {
		ui.Box(c.Key("line")).FillWidth().Height(.5).Background(d.p.Text.Alpha(.10))
	})
}

// kindList are the kinds a new node can be of: the user's own, the kinds
// that come with Kong, and making a kind of one's own.
func (d *pen) kindList(c *ui.Context, b *board, m *kindMenu, rowH float32) {
	row := func(key string, ic kit.IconRef, name, note string, run func()) {
		row := ui.ButtonBase(c.Key(key)).FillWidth().Height(rowH).Padding(0, 9).Radius(8).Gap(10).Justify(ui.Start).AlignItems(ui.Center).Shrink(0).KeepFocus().FocusRing(false).Label(name)
		if kit.TouchHover(c, row) {
			row.Background(d.p.Hover)
		}
		row.OnClick(run)
		row.Children(func() {
			ui.Box(c.Key("mark")).Size(18, 18).Center().Shrink(0).Children(func() {
				ic.DrawView(c, 14, d.tones.Secondary, sfsymbols.Medium, true)
			})
			// A name the user gave may be long: it is cut before it pushes
			// the line out of the menu.
			d.line(c, name, kit.FontBody, kit.WeightMedium, d.p.Text).Shrink(1).MinWidth(0)
			d.line(c, note, kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Grow(1).Basis(0).MinWidth(0)
		})
	}
	// The user's own come first: they made them for work like this.
	own := d.ctl.flows().Kinds(b.key.server)
	for _, k := range own {
		row("own:"+k.ID, markIcon(k.Mark), k.Name, k.About, func() { d.ctl.putNode(b, d.tx, newOwnNode(k)) })
	}
	if len(own) > 0 {
		d.kindRule(c, "rule-own")
	}
	for _, kind := range offeredKinds(m) {
		row(kind, kindIcon(kind), kindName(d.tx, kind), kindNote(d.tx, kind), func() { d.ctl.addNode(b, d.tx, kind, m.text) })
	}
	d.kindRule(c, "rule-make")
	row("make-own", kit.NewTabIcon, d.tx.FlowOwnMake(), d.tx.FlowOwnMakeNote(), func() { d.ctl.makeOwn(b, d.tx, m.text) })
}

// controls is the corner with the zoom and fitting.
func (d *pen) controls(c *ui.Context, b *board) {
	box := ui.Row(c.Key("controls"))
	d.float(box.Absolute().Left(dockGap).Bottom(dockGap).Height(36).Padding(0, 4).Radius(11).Gap(1).AlignItems(ui.Center)).Children(func() {
		d.iconButton(c, "minus", minusIcon, 28, 13, d.tx.FlowZoomOut(), d.tones.Secondary).OnClick(func() { b.view.ZoomStep(1/1.25, b.rect.W, b.rect.H) })
		ui.Box(c.Key("zoom")).Width(40).Center().Children(func() {
			d.line(c, fmt.Sprintf("%.0f%%", b.view.Z*100), kit.FontLabel, kit.WeightMedium, d.tones.Secondary).FontFeatures("tnum")
		})
		d.iconButton(c, "plus", kit.NewTabIcon, 28, 12, d.tx.FlowZoomIn(), d.tones.Secondary).OnClick(func() { b.view.ZoomStep(1.25, b.rect.W, b.rect.H) })
		ui.Box(c.Key("rule")).Width(.5).Height(16).Margin(0, 4).Background(d.p.Text.Alpha(.14)).Shrink(0)
		d.iconButton(c, "fit", fitIcon, 28, 13, d.tx.FlowFit(), d.tones.Secondary).OnClick(func() { b.fit(.45) })
		if !b.ed.can {
			return
		}
		// A Workflow that can be changed: one more node, back, forward, and
		// the layout's own places again once the user gave nodes theirs. The
		// canvas of a phone has back and forward alone.
		ui.Box(c.Key("rule-2")).Width(.5).Height(16).Margin(0, 4).Background(d.p.Text.Alpha(.14)).Shrink(0)
		step := func(key string, ic kit.IconRef, label string, can bool, run func()) {
			tone := d.tones.Secondary
			if !can {
				tone = d.tones.Tertiary.Alpha(.6)
			}
			d.iconButton(c, key, ic, 28, 13, label, tone).Disabled(!can).OnClick(run)
		}
		if b.hands() {
			d.iconButton(c, "add", kit.NewTabIcon, 28, 12, d.tx.FlowAddNode(), d.tones.Secondary).OnClick(func() { d.askAlone(b) })
		}
		step("undo", backIcon, d.tx.FlowUndo(), len(b.ed.undo) > 0, func() { d.ctl.undo(b, d.tx) })
		step("redo", redoIcon, d.tx.FlowRedo(), len(b.ed.redo) > 0, func() { d.ctl.redo(b, d.tx) })
		if b.hands() && b.drawing.HasPlaces() {
			d.iconButton(c, "tidy", tidyIcon, 28, 13, d.tx.FlowTidy(), d.tones.Secondary).OnClick(func() { d.ctl.tidyUp(b, d.tx) })
		}
	})
}

// minimap is the small map: everything, and the part in view. Dragging in it
// moves the view.
func (d *pen) minimap(c *ui.Context, b *board) {
	const mw, mh = float32(172), float32(98)
	if b.rect.W < 560 || b.sel != "" {
		return // no room beside the controls, or the node's panel stands there
	}
	box := d.float(ui.Box(c.Key("map")).Absolute().Right(14).Bottom(14).Size(mw, mh).Radius(11).Clip()).Label(d.tx.FlowMap())
	var scale, ox, oy float32
	place := func() {
		all := b.bounds(false)
		vx0, vy0 := b.view.World(0, 0)
		vx1, vy1 := b.view.World(b.rect.W, b.rect.H)
		x0, y0, x1, y1 := min(all.X0, vx0), min(all.Y0, vy0), max(all.X1, vx1), max(all.Y1, vy1)
		scale = min((mw-12)/(x1-x0), (mh-12)/(y1-y0))
		ox, oy = (mw-(x1-x0)*scale)/2-x0*scale, (mh-(y1-y0)*scale)/2-y0*scale
	}
	box.HandleInput(func(ev ui.InputEvent) bool {
		m := &b.mini
		switch ev.Kind {
		case ui.InputPointerDown:
			place()
			m.scale, m.ox, m.oy, m.held = scale, ox, oy, true
			m.to = &kit.CanvasPoint{X: (ev.X - ox) / scale, Y: (ev.Y - oy) / scale}
			return true
		case ui.InputPointerMove:
			// While it is dragged the map stands still, so that the hand leads.
			if m.to != nil && m.held {
				*m.to = kit.CanvasPoint{X: (ev.X - m.ox) / m.scale, Y: (ev.Y - m.oy) / m.scale}
			}
			return true
		case ui.InputPointerUp:
			m.held = false
			return true
		}
		return false
	})
	box.Draw(func(p *ui.Painter, r ui.Rect) {
		place()
		if b.mini.to != nil {
			scale, ox, oy = b.mini.scale, b.mini.ox, b.mini.oy
		}
		for _, n := range b.nodes {
			p.Fill(ui.Rect{X: r.X + ox + n.x*scale, Y: r.Y + oy + n.y*scale, W: max(n.w*scale, 3), H: max(n.h*scale, 3)}, d.mapTone(b, n), 1.5)
		}
		vx0, vy0 := b.view.World(0, 0)
		vx1, vy1 := b.view.World(b.rect.W, b.rect.H)
		view := ui.Rect{X: r.X + ox + vx0*scale, Y: r.Y + oy + vy0*scale, W: (vx1 - vx0) * scale, H: (vy1 - vy0) * scale}
		p.Fill(view, d.p.Text.Alpha(.05), 4)
		p.Stroke(view, d.p.Text.Alpha(.36), 4, 1)
	})
}

// mapTone is the colour of a node on the small map: what it does in the run.
func (d *pen) mapTone(b *board, n *node) ui.Color {
	if b.run == nil {
		if b.sel == n.ID {
			return d.p.Text.Alpha(.8)
		}
		return d.p.Text.Alpha(.28)
	}
	switch n.state {
	case agentproto.FlowNodeRunning:
		if b.run.State == agentproto.FlowPaused {
			return d.p.Text.Alpha(.5)
		}
		return d.st.Running
	case agentproto.FlowNodeAsking:
		return d.st.Pending
	case agentproto.FlowNodeDone, agentproto.FlowNodeKept:
		return d.p.Success.Alpha(.8)
	case agentproto.FlowNodeFailed:
		return d.st.Pending.Alpha(.7)
	case agentproto.FlowNodeTodo, agentproto.FlowNodeOff, agentproto.FlowNodePassed:
		return d.p.Text.Alpha(.16)
	}
	return d.p.Text.Alpha(.28)
}
