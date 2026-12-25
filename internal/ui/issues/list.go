package issues

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
)

// listState is where the user is on the Tasks page.
type listState struct {
	tab tab
	// searching shows the field, and find is what stands in it.
	searching bool
	find      string
	// at is the task the keys act on: the one under the pointer, or where the
	// keys moved since, which byKeys says.
	at, hover string
	byKeys    bool
	// picked are the tasks picked to change together.
	picked map[string]bool
	// limit is how many tasks a closed group shows, once the user asked for more.
	limit map[string]int
	rows  ui.ListState
	// field is the field of the phone's search.
	field ui.Handle
	// ids are the tasks as they show, for the keys to move through.
	ids  []string
	line map[string]int
	cols ui.ScrollState
}

// PageArgs describe the Tasks page in the window.
type PageArgs struct {
	Args
	// HeaderH is the height of the strip at the top. The window's own buttons
	// take Left and Right of it. Lead draws the button that opens the sidebar,
	// and Tail the one that brings back what the user opened beside the page,
	// where there is one.
	HeaderH, Left, Right float32
	Lead, Tail           func()
	// Drag lets the strip move the window.
	Drag bool
	// Back is the colour under the page.
	Back ui.Color
}

// RenderPage draws the Tasks page: the list or the board, or the task that is
// open in its place. A phone has the list in its home instead (RenderPhoneTab).
func (ctl *Controller) RenderPage(c *ui.Context, a PageArgs) {
	d := ctl.pen(c, a.Theme, a.Palette, a.Tx)
	if _, ok := ctl.issues().Get(ctl.open); !ok && !ctl.issues().Loading() {
		ctl.open = ""
	}
	page := ui.Column(c.Key("issues-page")).Fill().MinWidth(0).MinHeight(0).Label(a.Tx.IssuesTitle())
	page.Children(func() {
		if d.phone {
			d.phonePage(c, a)
			return
		}
		if ctl.open != "" {
			d.taskPage(c, a)
		} else {
			d.listPage(c, a)
		}
		d.undoNotice(c, 0)
	})
}

// header is the strip at the top of the page.
func (d *pen) header(c *ui.Context, a PageArgs, start, end func()) {
	row := ui.Row(c.Key("issues-header")).FillWidth().Height(a.HeaderH).Padding(0, a.Right+10, 0, a.Left+14).Gap(7).AlignItems(ui.Center).Shrink(0)
	if a.Drag {
		row.DragWindow()
	}
	row.Children(func() {
		if a.Lead != nil {
			a.Lead()
		}
		start()
		ui.Spacer(c)
		if end != nil {
			end()
		}
		if a.Tail != nil {
			a.Tail()
		}
	})
	d.rule(c, "issues-header-line")
}

func (d *pen) listPage(c *ui.Context, a PageArgs) {
	ctl, st := d.ctl, &d.ctl.list
	find := ""
	if st.searching {
		find = st.find
	}
	d.header(c, a, func() {
		kit.TaskIcon.StandardView(c, d.tones.Secondary).Shrink(0)
		d.line(c, d.tx.IssuesTitle(), kit.FontReading, kit.WeightMedium, d.p.Text).Shrink(0)
		d.tabs(c)
	}, nil)
	if d.nothingYet() {
		d.toolbar(c, a, shown{})
		d.empty(c)
		d.listKeys(c, nil)
		return
	}
	s := ctl.shown(d.tx, st.tab, find)
	d.toolbar(c, a, s)
	d.filterChips(c, s)
	body := ui.Column(c.Key("issues-body")).FillWidth().Grow(1).MinHeight(0)
	body.Children(func() {
		switch {
		case ctl.prefs().Board:
			d.board(c, a, s)
		case s.count() == 0 && len(s.groups) == 0:
			d.nothingHere(c, find, s.asking)
		default:
			d.list(c, a, s)
		}
		d.selectionBar(c)
	})
	d.listKeys(c, &s)
}

// nothingYet reports whether there is no task at all. While computers still
// have to say, nobody knows.
func (d *pen) nothingYet() bool { return len(d.ctl.tasks(d.tx)) == 0 }

// tabWord is one of the tabs, with how many tasks it has.
type tabWord struct {
	label string
	count int
}

func (d *pen) tabWords() []tabWord {
	open, over := 0, 0
	for _, t := range d.ctl.tasks(d.tx) {
		switch {
		case !t.over():
			open++
		case t.act != actGone:
			over++
		}
	}
	return []tabWord{{d.tx.IssuesOpen(), open}, {d.tx.IssuesAll(), 0}, {d.tx.IssuesClosed(), over}}
}

// tabs switches between the open tasks, all of them, and those that are over.
func (d *pen) tabs(c *ui.Context) {
	st := &d.ctl.list
	ui.Row(c.Key("issues-tabs")).Margin(0, 0, 0, 10).Gap(3).AlignItems(ui.Center).Shrink(0).Children(func() {
		for i, one := range d.tabWords() {
			on := st.tab == tab(i)
			b := ui.ButtonBase(c.Key(i)).Height(d.reach(22)).Padding(0, 8).Radius(6).Gap(4).AlignItems(ui.Center).Shrink(0).
				KeepFocus().FocusRing(false).Label(one.label).AccessSelected(on)
			col := d.tones.Secondary
			switch {
			case on:
				b.Background(d.p.Text.Alpha(.065))
				col = d.p.Text
			case kit.TouchHover(c, b):
				b.Background(d.p.Hover)
			}
			b.Children(func() {
				d.line(c, one.label, kit.FontLabel, kit.WeightMedium, col)
				if one.count > 0 {
					d.line(c, itoa(int64(one.count)), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).FontFeatures("tnum")
				}
			})
			b.OnClick(func() { d.ctl.showTab(tab(i)) })
		}
	})
}

func (ctl *Controller) showTab(at tab) {
	st := &ctl.list
	if st.tab != at {
		st.tab, st.at, st.picked = at, "", nil
		st.rows = ui.ListState{}
	}
}

// ghost is a quiet button with an icon and a word; narrow drops the word.
func (d *pen) ghost(c *ui.Context, key string, ic kit.IconRef, label string, narrow bool) ui.Element {
	b := ui.ButtonBase(c.Key(key)).Height(d.reach(26)).Padding(0, 8, 0, 7).Radius(7).Gap(5).AlignItems(ui.Center).Shrink(0).
		KeepFocus().FocusRing(false).Label(label)
	if b.Pressed() {
		b.Background(d.p.Pressed)
	} else if kit.TouchHover(c, b) {
		b.Background(d.p.Hover)
	}
	return b.Children(func() {
		ic.StandardView(c, d.tones.Secondary).Shrink(0)
		if !narrow {
			d.line(c, label, kit.FontLabel, kit.WeightMedium, d.tones.Secondary)
		}
	})
}

// solid is the button of the main action of a place.
func (d *pen) solid(c *ui.Context, key any, label string, h, font float32, plus bool) ui.Element {
	p := d.p
	left := float32(12)
	if plus {
		left = 7
	}
	b := ui.ButtonBase(c.Key(key)).Height(d.reach(h)).Padding(0, 12, 0, left).Radius(8).Gap(3).Center().Shrink(0).KeepFocus().Label(label).
		Background(p.Text)
	if b.Pressed() {
		b.Opacity(.75)
	} else if kit.TouchHover(c, b) {
		b.Opacity(.88)
	}
	kit.ApplyTouchPressScale(c, b, .97, d.still)
	return b.Children(func() {
		if plus {
			kit.NewTabIcon.StandardView(c, p.Canvas).Shrink(0)
		}
		d.line(c, label, font, kit.WeightStrong, p.Canvas)
	})
}

// toolbar is the row under the header: what shows on the left, how it shows on
// the right.
func (d *pen) toolbar(c *ui.Context, a PageArgs, s shown) {
	p, ctl, st := d.p, d.ctl, &d.ctl.list
	narrow := a.W < 620
	ui.Row(c.Key("issues-toolbar")).FillWidth().Height(max(42, d.reach(26)+12)).Padding(0, 20, 0, 16).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
		filter := d.ghost(c, "filter", kit.AgentListFilterIcon, d.tx.IssuesFilter(), narrow)
		filter.OnClick(func() { ctl.openMenu("filter") })
		d.filterMenu(c, filter, "filter")
		if st.searching {
			d.searchField(c, s, narrow)
		} else {
			d.ghost(c, "search", kit.AgentSearchIcon, d.tx.IssuesSearch(), narrow).OnClick(func() { ctl.StartSearch() })
		}
		ui.Spacer(c)
		ui.Row(c.Key("layout")).Height(d.reach(26)).Padding(2).Radius(8).Gap(2).AlignItems(ui.Center).Shrink(0).Background(p.Text.Alpha(.055)).Children(func() {
			for i, one := range []struct {
				icon  kit.IconRef
				label string
			}{{listIcon, d.tx.IssuesAsList()}, {boardIcon, d.tx.IssuesAsBoard()}} {
				on := (i == 1) == ctl.prefs().Board
				b := ui.ButtonBase(c.Key(i)).Size(d.reach(28), d.reach(26)-4).Radius(6).Center().KeepFocus().FocusRing(false).
					Label(one.label).Tooltip(one.label).AccessSelected(on)
				tone := d.tones.Tertiary
				switch {
				case on && d.th.Dark:
					b.Background(p.Text.Alpha(.14))
					tone = p.Text
				case on:
					b.Background(p.SurfaceRaised).Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, .10))
					tone = p.Text
				case kit.TouchHover(c, b):
					tone = p.Text
				}
				b.Children(func() { one.icon.StandardView(c, tone) })
				b.OnClick(func() { ctl.choose(func(pr *prefs.TaskPreferences) { pr.Board = i == 1 }) })
			}
		})
		display := d.ghost(c, "display", displayIcon, d.tx.IssuesDisplay(), narrow)
		display.OnClick(func() { ctl.openMenu("display") })
		d.displayPanel(c, display)
		d.solid(c, "new", d.tx.IssuesNew(), 26, kit.FontLabel, true).Margin(0, 0, 0, 4).OnClick(func() { ctl.newTask(agentproto.IssueOpen{}) })
	})
	d.rule(c, "issues-toolbar-line")
}

// StartSearch turns Search into a field.
func (ctl *Controller) StartSearch() {
	if ctl.open != "" {
		ctl.show("")
	}
	ctl.list.searching = true
}

func (ctl *Controller) endSearch() {
	ctl.list.searching, ctl.list.find = false, ""
	ctl.issues().Search("")
}

func (d *pen) searchField(c *ui.Context, s shown, narrow bool) {
	p, st := d.p, &d.ctl.list
	w := float32(252)
	if narrow {
		w = 180
	}
	field := ui.Row(c.Key("searching")).Width(w).Height(d.reach(26)).Padding(0, 4, 0, 8).Radius(7).Gap(6).AlignItems(ui.Center).Shrink(1).
		Background(p.Text.Alpha(.04)).Border(1, p.Accent.Alpha(.6))
	field.Children(func() {
		kit.AgentSearchIcon.DrawView(c, 12, d.tones.Secondary, sfsymbols.Medium, true).Shrink(0)
		ui.TextInputBase(c.Key("find"), &st.find).Grow(1).MinWidth(0).FontSize(kit.FontLabel).TextColor(p.Text).
			Placeholder(d.tx.IssuesSearchHint()).PlaceholderColor(d.tones.Tertiary).Label(d.tx.IssuesSearch()).AutoFocus()
		if s.found != nil {
			d.line(c, d.tx.IssuesFound(s.count()), kit.FontCaption, kit.WeightRegular, d.tones.Tertiary).FontFeatures("tnum").Shrink(0)
		}
		d.iconButton(c, "end", crossIcon, 18, 8, d.tx.IssuesEndSearch(), d.tones.Tertiary).OnClick(d.ctl.endSearch)
	})
	field.OnShortcut(0, ui.KeyEscape, d.ctl.endSearch)
	// Down goes on from the field into what it found.
	field.OnShortcut(0, ui.KeyDown, func() { d.moveTo(c, 1) })
	field.OnShortcut(0, ui.KeyUp, func() { d.moveTo(c, -1) })
	field.OnShortcut(0, ui.KeyEnter, func() {
		if st.at == "" {
			d.moveTo(c, 1)
		}
		d.ctl.openTask(st.at)
	})
}

// listLine is one line of the list: a band, a task, or what shows more.
type listLine struct {
	g    *group
	t    *task
	more bool
	// pad is the room below the last line, which the bar at the bottom covers.
	pad bool
}

func (l listLine) key() string {
	switch {
	case l.pad:
		return "pad"
	case l.t != nil:
		return l.t.ID
	case l.more:
		return "more:" + l.g.id
	}
	return "band:" + l.g.id
}

// list draws one line a task, in groups.
func (d *pen) list(c *ui.Context, a PageArgs, s shown) {
	ctl, st := d.ctl, &d.ctl.list
	folded := ctl.prefs().Folded
	var lines []listLine
	st.ids, st.line = st.ids[:0], map[string]int{}
	nameW := 0
	for _, g := range s.groups {
		if g.id != groupByNothing {
			lines = append(lines, listLine{g: g})
			// A search shows what it found, folded or not.
			if s.found == nil && slices.Contains(folded, g.id) {
				continue
			}
		}
		for _, t := range g.tasks {
			nameW = max(nameW, utf8.RuneCountInString(ctl.name(t.IssueEntry)))
			st.line[t.ID] = len(lines)
			st.ids = append(st.ids, t.ID)
			lines = append(lines, listLine{g: g, t: t})
		}
		if g.more > 0 {
			lines = append(lines, listLine{g: g, more: true})
		}
	}
	lines = append(lines, listLine{pad: true})
	r := rowSpec{w: a.W, nameW: min(190, max(96, float32(nameW)*6.4+8)), found: s.found, find: strings.TrimSpace(st.find)}
	st.rows.Key = func(i int) any { return lines[i].key() }
	st.rows.Header = func(i int) bool { return lines[i].g != nil && lines[i].t == nil && !lines[i].more }
	st.rows.MoveAnimation = nil
	if !d.still {
		glide := ui.Smooth
		st.rows.MoveAnimation = &glide
	}
	list := ui.List(c.Key("issues-list"), &st.rows, len(lines), func(i int) {
		switch l := lines[i]; {
		case l.pad:
			ui.Box(c.Key("pad")).Height(84)
		case l.t != nil:
			d.row(c, l.t, r)
		case l.more:
			d.moreRow(c, l.g)
		default:
			d.band(c, l.g, a.Back, slices.Contains(folded, l.g.id) && s.found == nil)
		}
	}).FillWidth().Grow(1).MinHeight(0).FocusRing(false).Label(d.tx.IssuesTitle())
	if !list.Hovered() && st.hover != "" {
		st.hover = ""
	}
}

// band heads a group. Pressing it folds the group.
func (d *pen) band(c *ui.Context, g *group, back ui.Color, folded bool) {
	p := d.p
	bg := back.Mix(p.Text, .035)
	b := ui.ButtonBase(c.Key("band")).FillWidth().Height(32).Padding(0, 20, 0, 12).Gap(10).Justify(ui.Start).AlignItems(ui.Center).
		KeepFocus().TabStop(false).FocusRing(false).Label(g.label).Expanded(!folded)
	if kit.TouchHover(c, b) {
		bg = back.Mix(p.Text, .055)
	}
	b.Background(bg).Children(func() {
		ui.Box(c.Key("fold")).Size(16, 16).Center().Shrink(0).Children(func() {
			ic := downIcon
			if folded {
				ic = forwardIcon
			}
			ic.DrawView(c, 9, d.tones.Tertiary, sfsymbols.Bold, true)
		})
		d.groupMark(c, g)
		d.line(c, g.label, kit.FontLabel, kit.WeightStrong, p.Text)
		d.line(c, itoa(int64(g.count())), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).FontFeatures("tnum").Grow(1)
		if g.add != nil {
			d.iconButton(c, "add", kit.NewTabIcon, 24, 0, d.tx.IssuesNewIn(g.label), d.tones.Tertiary).OnClick(func() { d.ctl.newTask(*g.add) })
		}
	})
	b.OnClick(func() {
		d.ctl.choose(func(pr *prefs.TaskPreferences) {
			if i := slices.Index(pr.Folded, g.id); i >= 0 {
				pr.Folded = slices.Delete(slices.Clone(pr.Folded), i, i+1)
			} else {
				pr.Folded = append(slices.Clone(pr.Folded), g.id)
			}
		})
	})
}

// groupMark is the mark of a band: the activity, the stage, the project, or the
// device its tasks share.
func (d *pen) groupMark(c *ui.Context, g *group) {
	kind, _, _ := strings.Cut(g.id, ":")
	switch kind {
	case groupByStage:
		d.stageMark(c, g.stage, agentproto.DefaultIssueStages, d.p.Text.Alpha(.5))
	case groupByProject:
		ui.Box(c.Key("mark")).Size(16, 16).Center().Shrink(0).Children(func() {
			if g.id == "project:" {
				kit.AgentFolderIcon.StandardView(c, d.tones.Tertiary)
				return
			}
			d.monogram(c, g.label, 14)
		})
	case groupByDevice:
		ui.Box(c.Key("mark")).Size(16, 16).Center().Shrink(0).Children(func() { computerIcon.StandardView(c, d.tones.Secondary) })
	default:
		d.actMark(c, "mark", g.act)
	}
}

func (d *pen) moreRow(c *ui.Context, g *group) {
	b := ui.ButtonBase(c.Key("more")).FillWidth().Height(34).Padding(0, 24, 0, 74).Justify(ui.Start).AlignItems(ui.Center).
		KeepFocus().FocusRing(false).Label(d.tx.IssuesShowMore(g.more))
	if kit.TouchHover(c, b) {
		b.Background(d.p.Text.Alpha(.03))
	}
	b.Children(func() {
		d.line(c, d.tx.IssuesShowMore(min(closedStep, g.more)), kit.FontLabel, kit.WeightMedium, d.tones.Secondary)
	})
	b.OnClick(func() { d.ctl.showMore(g) })
}

// showMore has a closed group show more of its tasks.
func (ctl *Controller) showMore(g *group) {
	st := &ctl.list
	if st.limit == nil {
		st.limit = map[string]int{}
	}
	st.limit[g.id] = len(g.tasks) + closedStep
}

// rowSpec is what the rows of a list share.
type rowSpec struct {
	w, nameW float32
	found    map[string]string
	find     string
}

// row draws a task as one line.
func (d *pen) row(c *ui.Context, t *task, r rowSpec) {
	p, ctl, st := d.p, d.ctl, &d.ctl.list
	name := ctl.name(t.IssueEntry)
	picked := st.picked[t.ID]
	h := float32(40)
	if d.touch {
		h = 46
	}
	row := ui.ButtonBase(c.Key("row")).FillWidth().Height(h).Padding(0, 24, 0, 12).Gap(10).Justify(ui.Start).AlignItems(ui.Center).
		KeepFocus().TabStop(false).FocusRing(false).Label(name + " " + t.Title).AccessSelected(picked)
	over := kit.TouchHover(c, row)
	if over && st.hover != t.ID {
		st.hover, st.at, st.byKeys = t.ID, t.ID, false
	}
	hot := over || st.byKeys && st.at == t.ID || d.rowMenuOpen(t.ID)
	switch {
	case picked:
		row.Background(p.Accent.Alpha(.09))
	case hot || row.Pressed():
		row.Background(p.Text.Alpha(.045))
	}
	row.Children(func() {
		d.pickBox(c, t, picked, hot || len(st.picked) > 0)
		d.ring(c, "ring", t, 16)
		if ctl.shows(partNumber) {
			ui.Box(c.Key("name")).Width(r.nameW).Shrink(0).Children(func() {
				d.line(c, name, kit.FontLabel, kit.WeightRegular, d.side.Meta).FontFeatures("tnum")
			})
		}
		tone := p.Text
		if t.over() {
			tone = d.tones.Secondary
		}
		d.marked(c, "title", t.Title, r.find, kit.FontBody, kit.WeightMedium, tone).Shrink(1).MinWidth(48)
		ui.Box(c.Key("standing")).Grow(1).Shrink(1000).MinWidth(0).Children(func() {
			if line := d.quietLine(t, r.found); line != "" {
				d.marked(c, "line", line, r.find, kit.FontLabel, kit.WeightRegular, d.tones.Tertiary)
			}
		})
		d.rowTags(c, t, r.w < 760, true)
		if t.act == actGone {
			d.line(c, d.tx.IssuesDaysLeft(daysLeft(t, d.now)), kit.FontCaption, kit.WeightRegular, d.side.Meta).FontFeatures("tnum").Shrink(0)
			d.small(c, "restore", d.tx.IssuesRestore(), true).OnClick(func() { ctl.restore(d.tx, []string{t.ID}) })
			return
		}
		if ctl.shows(partAgent) && !t.over() {
			d.agents(c, "agents", t.agents, 47)
		}
		if ctl.shows(partTime) {
			d.timeCell(c, t)
		}
	})
	row.OnClick(func() { ctl.openTask(t.ID) })
	d.rowMenus(c, row, t)
}

// pickBox is the box that picks a task. It shows under the pointer, and on all
// tasks once one is picked.
func (d *pen) pickBox(c *ui.Context, t *task, picked, show bool) {
	st := &d.ctl.list
	b := ui.ButtonBase(c.Key("pick")).Size(24, 28).Margin(0, -4).Center().Shrink(0).KeepFocus().TabStop(false).FocusRing(false).
		Label(d.tx.IssuesPick()).AccessSelected(picked)
	if d.touch && len(st.picked) == 0 {
		return
	}
	b.Children(func() {
		if show {
			d.checkbox(c, "box", picked)
		}
	})
	b.OnClick(func() { d.ctl.pick(t.ID, !picked) })
}

func (ctl *Controller) pick(id string, on bool) {
	st := &ctl.list
	if st.picked == nil {
		st.picked = map[string]bool{}
	}
	if on {
		st.picked[id] = true
	} else {
		delete(st.picked, id)
	}
}

// quietLine is the line after the title: the sentence a search found, where an
// open task stands, or what there is to say of one that is over.
func (d *pen) quietLine(t *task, found map[string]string) string {
	if line := found[t.ID]; line != "" {
		return line
	}
	if t.over() {
		return d.ctl.overNote(d.tx, t)
	}
	if !d.ctl.shows(partStanding) {
		return ""
	}
	return d.ctl.standing(d.tx, t)
}

// marked is a line of text with the words searched for marked in it.
func (d *pen) marked(c *ui.Context, key any, s, find string, size float32, weight int, col ui.Color) ui.Element {
	word := ""
	at := -1
	if d.ctl.list.searching {
		low := strings.ToLower(s)
		for _, w := range strings.Fields(strings.ToLower(find)) {
			// A letter can change its length with its case; those are left unmarked.
			if i := strings.Index(low, w); i >= 0 && len(low) == len(s) && (at < 0 || i < at) {
				at, word = i, w
			}
		}
	}
	if at < 0 {
		return d.line(c, s, size, weight, col)
	}
	return ui.Row(c.Key(key)).AlignItems(ui.Center).MinWidth(0).Children(func() {
		if at > 0 {
			d.line(c, s[:at], size, weight, col).Shrink(0)
		}
		ui.Box(c.Key("hit")).Radius(3).Background(d.p.Accent.Alpha(.24)).Shrink(0).Children(func() {
			d.line(c, s[at:at+len(word)], size, weight, d.p.Text)
		})
		if rest := s[at+len(word):]; rest != "" {
			d.line(c, rest, size, weight, col).MinWidth(0)
		}
	})
}

// rowTags are the small tags at the end of a task: its request, stage, and
// project, and what the user turned on besides.
func (d *pen) rowTags(c *ui.Context, t *task, tight, stage bool) {
	ctl := d.ctl
	word := func(s string) { d.line(c, s, kit.FontCaption, kit.WeightMedium, d.tones.Secondary).MaxWidth(120) }
	if ctl.shows(partPriority) && t.Priority != "" {
		d.bars(c, "priority", t.Priority)
	}
	if ctl.shows(partLabels) && !tight {
		for i, l := range t.Labels[:min(3, len(t.Labels))] {
			d.pill(c, "label"+itoa(int64(i)), func() { word(l) })
		}
	}
	if ctl.shows(partRequest) && t.request != nil {
		d.requestPill(c, t)
	}
	if stage && ctl.shows(partStage) && t.Stage != "" && !t.over() {
		d.pill(c, "stage", func() { word(stageLabel(d.tx, t.Stage)) })
	}
	if ctl.shows(partProject) && t.Project != nil {
		d.pill(c, "project", func() {
			d.monogram(c, t.Project.Name, 13)
			if !tight {
				word(t.Project.Name)
			}
		}).Tooltip(t.Project.Name)
	}
}

// requestPill is the pull or merge request of a task with the state of its
// checks, or that it was merged.
func (d *pen) requestPill(c *ui.Context, t *task) {
	l := *t.request
	d.pill(c, "request", func() {
		kit.WSPullRequestIcon.DrawView(c, 11, d.tones.Secondary, 0, true).Shrink(0)
		d.line(c, requestNumber(l), kit.FontCaption, kit.WeightMedium, d.tones.Secondary).FontFeatures("tnum")
		if l.State == agentproto.SeenMerged {
			d.line(c, d.tx.IssueRequestMerged(), kit.FontCaption, kit.WeightRegular, d.tones.Tertiary)
			return
		}
		if col, ok := d.checksTone(l.Checks); ok {
			ui.Box(c.Key("checks")).Size(6, 6).Radius(3).Background(col).Shrink(0)
		}
	}).Tooltip(l.Title)
}

func (d *pen) checksTone(checks string) (ui.Color, bool) {
	switch checks {
	case agentproto.SeenPassed:
		return d.p.Success, true
	case agentproto.SeenBroken:
		return d.p.Danger, true
	case agentproto.SeenPending:
		return d.st.Pending, true
	}
	return ui.Color{}, false
}

// timeCell is the time since something last happened, or the day a task ended.
func (d *pen) timeCell(c *ui.Context, t *task) {
	w := float32(34)
	text, tone, weight := kit.FormatRelativeAge(d.tx, d.now, t.movedMs), d.side.Meta, kit.WeightRegular
	switch {
	case t.over():
		w, text = 64, kit.ChatListTime(d.tx, endedMs(t), d.now)
	case t.act == agentproto.IssueWorking:
		tone, weight = d.st.Running, kit.WeightMedium
	}
	ui.Row(c.Key("time")).Width(w).Shrink(0).Justify(ui.End).Children(func() {
		d.line(c, text, kit.FontCaption, weight, tone).FontFeatures("tnum")
	})
}

// small is a small button with a word in it.
func (d *pen) small(c *ui.Context, key any, label string, filled bool) ui.Element {
	p := d.p
	b := ui.ButtonBase(c.Key(key)).Height(d.reach(24)).Padding(0, 9).Radius(7).Center().Shrink(0).KeepFocus().Label(label)
	switch {
	case b.Pressed():
		b.Background(p.Pressed)
	case kit.TouchHover(c, b):
		b.Background(p.Text.Alpha(.10))
	case filled:
		b.Background(p.Text.Alpha(.065))
	}
	return b.Children(func() { d.line(c, label, kit.FontCaption, kit.WeightMedium, p.Text) })
}

// nothingHere stands in place of a list without tasks. While a search is still
// asking, nobody knows.
func (d *pen) nothingHere(c *ui.Context, find string, asking bool) {
	ctl, st := d.ctl, &d.ctl.list
	ui.Column(c.Key("issues-none")).FillWidth().Grow(1).Padding(0, 24, 80, 24).Center().Gap(10).Children(func() {
		text := d.tx.IssuesNoneOpen()
		switch {
		case asking:
			text = d.tx.IssuesSearching()
		case find != "":
			text = d.tx.IssuesNothingFound()
		case len(ctl.prefs().Filters) > 0:
			text = d.tx.IssuesNoneFit()
		case st.tab == tabClosed:
			text = d.tx.IssuesNoneClosed()
		}
		d.line(c, text, kit.FontBody, kit.WeightRegular, d.tones.Secondary)
		if len(ctl.prefs().Filters) > 0 {
			d.small(c, "clear", d.tx.IssuesClearFilters(), true).OnClick(ctl.clearFilters)
		}
	})
}

// empty is the page before the first task.
func (d *pen) empty(c *ui.Context) {
	p := d.p
	ui.Column(c.Key("issues-empty")).FillWidth().Grow(1).Padding(0, 24, 80, 24).Center().Gap(12).Children(func() {
		if d.ctl.issues().Loading() {
			kit.RenderPixelOrbitSpinner(c, 20, d.th.Dark, p, d.still)
			return
		}
		ui.Box(c.Key("icon")).Size(44, 44).Radius(12).Center().Background(p.SurfaceRaised).Border(0.5, p.Border).Children(func() {
			kit.TaskIcon.DrawView(c, 22, p.Muted, sfsymbols.Medium, true)
		})
		d.line(c, d.tx.IssuesEmptyTitle(), kit.FontTitle, kit.WeightStrong, p.Text).Margin(2, 0, 0, 0)
		ui.Box(c.Key("text")).MaxWidth(380).Children(func() {
			d.text(c, d.tx.IssuesEmptyText(), kit.FontBody, kit.WeightRegular, d.tones.Secondary).LineHeight(1.6).TextAlign(ui.Center)
		})
		d.solid(c, "new", d.tx.IssuesNew(), 30, kit.FontBody, true).Margin(4, 0, 0, 0).OnClick(func() { d.ctl.newTask(agentproto.IssueOpen{}) })
		d.text(c, d.tx.IssuesEmptyHint(), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).TextAlign(ui.Center)
	})
}
