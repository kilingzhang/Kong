package issues

import (
	"slices"
	"strings"
	"unicode/utf8"

	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"

	"github.com/egoist/mygo/plugins/sfsymbols"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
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
	// scroll is where the list of the tab is, and reveal brings one of its lines
	// into view.
	scroll *ui.ScrollState
	reveal func(line int)
	// pager turns the tabs of the phone, and near is how many lines of each the
	// user came close to.
	pager kit.PhonePager
	near  [3]ui.Signal[int]
	// ids are the tasks as they show, for the keys to move through, and line has
	// the line of each in the list.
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
	HeaderH, Left, Right func() float32
	Lead, Tail           func()
	// Drag lets the strip move the window.
	Drag bool
	// Back is the colour under the page.
	Back func() s.Color
}

// RenderPage draws the Tasks page: the list or the board, or the task that is
// open in its place. A phone has the list in its home instead (RenderPhoneTab).
func (ctl *Controller) RenderPage(a PageArgs) {
	d := ctl.pen(a.Args)
	for _, size := range []*func() float32{&a.HeaderH, &a.Left, &a.Right} {
		live.Else(size, 0)
	}
	live.Sync(ctl.settle)
	ui.Column().Key("issues-page").Style(wide, s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0)).Label(a.Tx.IssuesTitle()).Children(func() {
		if d.phone {
			d.phonePage(a)
			return
		}
		ui.DynamicOn(live.Of(func() string { return ctl.open }), func(id string) {
			if id != "" {
				d.taskPage(a, id)
			} else {
				d.listPage(a)
			}
		})
		d.undoNotice(live.Just(float32(0)))
	})
}

// header is the strip at the top of the page.
func (d *pen) header(a PageArgs, start, end func()) {
	row := ui.Row().Key("issues-header").Style(wide, s.Height(a.HeaderH), live.Style(func() s.Attr { return s.Padding(0, a.Right()+10, 0, a.Left()+14) }), s.Gap(7), middle, stays)
	if a.Drag {
		row.DragWindow()
	}
	row.Children(func() {
		if a.Lead != nil {
			a.Lead()
		}
		start()
		ui.Spacer()
		if end != nil {
			end()
		}
		if a.Tail != nil {
			a.Tail()
		}
	})
	d.rule()
}

// listing is the page while it shows the list or the board.
type listing struct {
	*pen
	a PageArgs
	// shows is what the tab, the filters and the search leave.
	shows func() shown
}

func (d *pen) listPage(a PageArgs) {
	ctl, st := d.ctl, &d.ctl.list
	d.header(a, func() {
		kit.TaskIcon.StandardView(d.tones.Secondary).Style(stays)
		d.line(d.tx.IssuesTitle(), kit.FontReading, kit.WeightMedium, d.p.Text).Style(stays)
		d.tabs()
	}, nil)
	l := &listing{pen: d, a: a, shows: live.Memo(func() shown {
		find := ""
		if st.searching {
			find = st.find
		}
		return ctl.shown(d.tx, st.tab, find)
	})}
	some := live.Of(func() bool { return !d.nothingYet() })
	l.toolbar()
	ui.Show(some, d.filterChips)
	ui.Column().Key("issues-body").Style(wide, s.Grow(1), s.MinHeight(0)).Children(func() {
		type body struct {
			some, board, none bool
			tab               tab
		}
		ui.DynamicOn(live.Of(func() body {
			b := body{some: some(), board: ctl.prefs().Board, tab: st.tab}
			b.none = !b.board && len(l.shows().groups) == 0
			return b
		}), func(b body) {
			switch {
			case !b.some:
				d.empty()
			case b.board:
				l.board()
			case b.none:
				l.nothingHere()
			default:
				l.list()
			}
		})
		d.selectionBar()
	})
	d.listKeys(some)
}

// nothingYet reports whether there is no task at all. While computers still
// have to say, nobody knows.
func (d *pen) nothingYet() bool { return len(d.ctl.tasks(d.tx)) == 0 }

// tabWord is one of the tabs, with how many tasks it has.
type tabWord struct {
	label string
	count func() int
}

func (d *pen) tabWords() []tabWord {
	count := func(is func(*task) bool) func() int {
		return live.Of(func() int {
			n := 0
			for _, t := range d.ctl.tasks(d.tx) {
				if is(t) {
					n++
				}
			}
			return n
		})
	}
	return []tabWord{
		{d.tx.IssuesOpen(), count(func(t *task) bool { return !t.over() })},
		{d.tx.IssuesAll(), nil},
		{d.tx.IssuesClosed(), count(func(t *task) bool { return t.over() && t.act != actGone })},
	}
}

// tabs switches between the open tasks, all of them, and those that are over.
func (d *pen) tabs() {
	st := &d.ctl.list
	ui.Row().Key("issues-tabs").Style(s.Margin(0, 0, 0, 10), s.Gap(3), middle, stays).Children(func() {
		for i, one := range d.tabWords() {
			on := live.Of(func() bool { return st.tab == tab(i) })
			b := ui.ButtonBase().Key(i).Style(s.Height(kit.TouchReach(22)), s.Padding(0, 8), s.Radius(6), s.Gap(4), middle, stays, s.TextColor(d.tones.Secondary),
				kit.Hovered(s.Background(d.p.Hover)), kit.Holds(on, s.Background(d.p.Text.Alpha(.065)), s.TextColor(d.p.Text))).
				KeepFocus().FocusRing(false).Label(one.label).AccessSelected(on)
			b.Children(func() {
				d.line(one.label, kit.FontLabel, kit.WeightMedium, s.Color{})
				if one.count != nil {
					ui.Show(func() bool { return one.count() > 0 }, func() {
						d.line(func() string { return itoa(int64(one.count())) }, kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Style(digits)
					})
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
		st.scroll = ui.NewScrollState()
	}
}

// ghost is a quiet button with an icon and a word; narrow drops the word.
func (d *pen) ghost(key string, ic kit.IconRef, label string, narrow func() bool) ui.Element {
	return kit.PageGhostButton(key, d.p, label, func() {
		ic.StandardView(d.tones.Secondary).Style(stays)
		ui.Show(func() bool { return !narrow() }, func() { d.line(label, kit.FontLabel, kit.WeightMedium, d.tones.Secondary) })
	})
}

// solid is the button of the main action of a place.
func (d *pen) solid(key any, label string, h, font float32, plus bool) ui.Element {
	return kit.PageSolidButton(key, d.p, label, h, font, plus)
}

// toolbar is the row under the header: what shows on the left, how it shows on
// the right.
func (l *listing) toolbar() {
	d, ctl, st := l.pen, l.ctl, &l.ctl.list
	narrow := live.Of(func() bool { return l.a.W() < 620 })
	ui.Row().Key("issues-toolbar").Style(wide, s.Height(max(42, kit.TouchReach(26)+12)), s.Padding(0, 20, 0, 16), s.Gap(6), middle, stays).Children(func() {
		d.filterMenu(d.ghost("filter", kit.AgentListFilterIcon, d.tx.IssuesFilter(), narrow), "filter")
		live.Show(func() bool { return st.searching }, func() { l.searchField(narrow) }, func() {
			d.ghost("search", kit.AgentSearchIcon, d.tx.IssuesSearch(), narrow).OnClick(ctl.StartSearch)
		})
		ui.Spacer()
		ui.Row().Key("layout").Style(s.Height(kit.TouchReach(26)), s.Padding(2), s.Radius(8), s.Gap(2), middle, stays, s.Background(d.p.Text.Alpha(.055))).Children(func() {
			d.layout(listIcon, d.tx.IssuesAsList(), false)
			d.layout(boardIcon, d.tx.IssuesAsBoard(), true)
		})
		d.displayMenu(d.ghost("display", displayIcon, d.tx.IssuesDisplay(), narrow))
		d.solid("new", d.tx.IssuesNew(), 26, kit.FontLabel, true).Style(s.Margin(0, 0, 0, 4)).OnClick(func() { ctl.newTask(agentproto.IssueOpen{}) })
	})
	d.rule()
}

// layout is the button that shows the tasks as a list, or as a board.
func (d *pen) layout(ic kit.IconRef, label string, board bool) {
	p, ctl := d.p, d.ctl
	on := live.Of(func() bool { return ctl.prefs().Board == board })
	raised := s.Of(s.Background(p.SurfaceRaised), s.Shadow(s.BoxShadow{Y: 1, Blur: 2, Color: s.RGBA(0, 0, 0, .10)}))
	if d.th.Dark {
		raised = s.Background(p.Text.Alpha(.14))
	}
	ui.ButtonBase().Key(label).Style(s.Width(kit.TouchReach(28)), s.Height(kit.TouchReach(26)-4), s.Radius(6), centre, s.TextColor(d.tones.Tertiary),
		kit.Hovered(s.TextColor(p.Text)), s.When(on, raised, s.TextColor(p.Text))).KeepFocus().FocusRing(false).Label(label).Tooltip(label).AccessSelected(on).
		Children(func() { ic.StandardView(s.Color{}) }).
		OnClick(func() { ctl.choose(func(pr *prefs.TaskPreferences) { pr.Board = board }) })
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

func (l *listing) searchField(narrow func() bool) {
	d, p, st := l.pen, l.p, &l.ctl.list
	ui.Row().Key("searching").Style(s.Width(func() float32 {
		if narrow() {
			return 180
		}
		return 252
	}), s.Height(kit.TouchReach(26)), s.Padding(0, 4, 0, 8), s.Radius(7), s.Gap(6), middle, s.Shrink(1), s.Background(p.Text.Alpha(.04)), s.BorderWidth(1), s.BorderColor(p.Accent.Alpha(.6))).Children(func() {
		kit.AgentSearchIcon.DrawView(12, d.tones.Secondary, sfsymbols.Medium, true).Style(stays)
		ui.TextInputBase(live.Field(func() *string { return &st.find })).Placeholder(d.tx.IssuesSearchHint()).OnTextKey(func(k ui.TextKey) bool {
			if k.Mods != 0 {
				return false
			}
			switch k.Key {
			case ui.KeyEscape:
				d.ctl.endSearch()
			case ui.KeyDown: // goes on from the field into what it found
				d.moveTo(1)
			case ui.KeyUp:
				d.moveTo(-1)
			case ui.KeyEnter:
				if st.at == "" {
					d.moveTo(1)
				}
				d.ctl.openTask(st.at)
			default:
				return false
			}
			return true
		}).Key("find").Label(d.tx.IssuesSearch()).AutoFocus().
			Style(s.Grow(1), s.MinWidth(0), s.FontSize(kit.FontLabel), s.TextColor(p.Text), s.PlaceholderColor(d.tones.Tertiary))
		live.Show(func() bool { return l.shows().found != nil }, func() {
			d.line(live.Of(func() string { return d.tx.IssuesFound(l.shows().count()) }), kit.FontCaption, kit.WeightRegular, d.tones.Tertiary).Style(digits, stays)
		})
		d.iconButton("end", crossIcon, 18, 8, d.tx.IssuesEndSearch(), d.tones.Tertiary).OnClick(d.ctl.endSearch)
	})
}

// band heads a group in the list.
type band struct {
	id, act, stage, label string
	count                 int
	// folded says that the tasks of the group do not show, and adds that a new
	// one can be made in it.
	folded, adds bool
}

// listLine is one line of the list: a band, a task, or what shows more.
type listLine struct {
	key  string
	band band
	// task is the ID of a task, and more how many tasks a group has left.
	task string
	more int
	// pad is the room below the last line, which the bar at the bottom covers.
	pad bool
}

// lines puts groups into lines. Those in folded show their band alone.
func lines(groups []*group, folded []string) []listLine {
	var out []listLine
	for _, g := range groups {
		if g.id != groupByNothing {
			shut := slices.Contains(folded, g.id)
			out = append(out, listLine{key: "band:" + g.id, band: band{g.id, g.act, g.stage, g.label, g.count(), shut, g.add != nil}})
			if shut {
				continue
			}
		}
		for _, t := range g.tasks {
			out = append(out, listLine{key: t.ID, task: t.ID})
		}
		if g.more > 0 {
			out = append(out, listLine{key: "more:" + g.id, band: band{id: g.id}, more: g.more})
		}
	}
	return out
}

// list draws one line a task, in groups.
func (l *listing) list() {
	d, ctl, st := l.pen, l.ctl, &l.ctl.list
	all := live.Memo(func() []listLine {
		folded := ctl.prefs().Folded
		if l.shows().found != nil {
			folded = nil // A search shows what it found, folded or not.
		}
		return append(lines(l.shows().groups, folded), listLine{key: "pad", pad: true})
	})
	live.Sync(func() {
		st.ids, st.line = nil, map[string]int{}
		for i, one := range all() {
			if one.task != "" {
				st.line[one.task] = i
				st.ids = append(st.ids, one.task)
			}
		}
	})
	nameW := live.Of(func() float32 {
		n := 0
		for _, one := range all() {
			if t := ctl.known(d.tx, one.task); t != nil {
				n = max(n, utf8.RuneCountInString(ctl.name(t.IssueEntry)))
			}
		}
		return min(190, max(96, float32(n)*6.4+8))
	})
	list := live.List(all, func(one listLine) string { return one.key }, func(one listLine, _ ui.ListRow) {
		switch {
		case one.pad:
			ui.Box().Style(s.Height(84))
		case one.task != "":
			live.From(l.looks(one.task), func(t rowLook) { d.row(t, nameW) })
		case one.more > 0:
			l.moreRow(one)
		default:
			l.band(one.band)
		}
	}).EstimatedRowHeight(rowH()).Header(func(key string) bool { return strings.HasPrefix(key, "band:") }).
		Style(wide, s.Grow(1), s.MinHeight(0)).Label(d.tx.IssuesTitle())
	if !d.still {
		list.MoveAnimation(ui.Smooth)
	}
	st.reveal = func(line int) { list.Reveal(line, 0, rowH()) }
	list.TrackScroll(st.scroll).Key("issues-list").FocusRing(false).OnHover(func(in bool) {
		if !in {
			st.hover = ""
		}
	})
}

// rowH is how high the row of a task is.
func rowH() float32 {
	if kit.UsesTouchControls() {
		return 46
	}
	return 40
}

// looks tells how a task shows, with what the search found in it.
func (l *listing) looks(id string) func() rowLook {
	return func() rowLook {
		r := l.rowLook(l.ctl.known(l.tx, id), l.shows().found)
		r.tight = l.a.W() < 760
		return r
	}
}

// group finds a group of the page by its ID.
func (l *listing) group(id string) *group {
	for _, g := range l.shows().groups {
		if g.id == id {
			return g
		}
	}
	return &group{}
}

// band heads a group. Pressing it folds the group.
func (l *listing) band(g band) {
	d, p := l.pen, l.p
	row := ui.ButtonBase().Key("band")
	over := kit.Over(row)
	row.Style(wide, s.Height(32), s.Padding(0, 20, 0, 12), s.Gap(10), s.Justify(s.Start), middle,
		s.Background(func() s.Color {
			if over() {
				return l.a.Back().Mix(p.Text, .055)
			}
			return l.a.Back().Mix(p.Text, .035)
		})).
		KeepFocus().TabStop(false).FocusRing(false).Label(g.label).Expanded(!g.folded).Children(func() {
		ui.Box().Style(square(16)).Children(func() {
			ic := downIcon
			if g.folded {
				ic = forwardIcon
			}
			ic.DrawView(9, d.tones.Tertiary, sfsymbols.Bold, true)
		})
		d.groupMark(g)
		d.line(g.label, kit.FontLabel, kit.WeightStrong, p.Text)
		d.line(itoa(int64(g.count)), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Style(digits, s.Grow(1))
		if g.adds {
			d.iconButton("add", kit.NewTabIcon, 24, 0, d.tx.IssuesNewIn(g.label), d.tones.Tertiary).OnClick(func() {
				if add := l.group(g.id).add; add != nil {
					d.ctl.newTask(*add)
				}
			})
		}
	}).OnClick(func() { d.ctl.fold(g.id) })
}

// fold shows the band of a group alone, or its tasks again.
func (ctl *Controller) fold(id string) {
	ctl.choose(func(pr *prefs.TaskPreferences) {
		if i := slices.Index(pr.Folded, id); i >= 0 {
			pr.Folded = slices.Delete(slices.Clone(pr.Folded), i, i+1)
		} else {
			pr.Folded = append(slices.Clone(pr.Folded), id)
		}
	})
}

// groupMark is the mark of a band: the activity, the stage, the project, or the
// device its tasks share.
func (d *pen) groupMark(g band) {
	kind, _, _ := strings.Cut(g.id, ":")
	switch kind {
	case groupByStage:
		d.stageMark(g.stage, agentproto.DefaultIssueStages, d.p.Text.Alpha(.5))
	case groupByProject:
		ui.Box().Style(square(16)).Children(func() {
			if g.id == "project:" {
				kit.AgentFolderIcon.StandardView(d.tones.Tertiary)
				return
			}
			d.monogram(g.label, 14)
		})
	case groupByDevice:
		ui.Box().Style(square(16)).Children(func() { computerIcon.StandardView(d.tones.Secondary) })
	default:
		d.actMark(g.act)
	}
}

func (l *listing) moreRow(one listLine) {
	d := l.pen
	ui.ButtonBase().Key("more").Style(wide, s.Height(34), s.Padding(0, 24, 0, 74), s.Justify(s.Start), middle, kit.Hovered(s.Background(d.p.Text.Alpha(.03)))).
		KeepFocus().FocusRing(false).Label(d.tx.IssuesShowMore(one.more)).Children(func() {
		d.line(d.tx.IssuesShowMore(min(closedStep, one.more)), kit.FontLabel, kit.WeightMedium, d.tones.Secondary)
	}).OnClick(func() { d.ctl.showMore(l.group(one.band.id)) })
}

// showMore has a closed group show more of its tasks.
func (ctl *Controller) showMore(g *group) {
	st := &ctl.list
	if st.limit == nil {
		st.limit = map[string]int{}
	}
	st.limit[g.id] = len(g.tasks) + closedStep
}

// rowLook is how a task shows where there are many.
type rowLook struct {
	id, name, title string
	ring            ring
	// over is one that has ended, gone one that was deleted, and working one an
	// agent is at.
	over, gone, working bool
	// quiet is the line after the title, and find what is searched for.
	quiet, find string
	agents      []string
	rowShows
	// The tags at its end, each empty for none.
	priority string
	labels   []string
	run      runLook
	request  requestLook
	stage    string
	project  string
}

// rowShows says which parts of a row the user has on. tight leaves out words
// where there is little room.
type rowShows struct{ hasName, hasAgents, hasTime, tight bool }

// rowLook works out how a task shows. found is what a search found, by task.
func (d *pen) rowLook(t *task, found map[string]string) rowLook {
	if t == nil {
		return rowLook{}
	}
	ctl := d.ctl
	r := rowLook{
		id: t.ID, name: ctl.name(t.IssueEntry), title: t.Title, ring: ctl.ringOf(t),
		over: t.over(), gone: t.act == actGone, working: t.act == agentproto.IssueWorking, quiet: d.quietLine(t, found),
		rowShows: rowShows{hasName: ctl.shows(partNumber), hasAgents: ctl.shows(partAgent) && !t.over(), hasTime: ctl.shows(partTime)},
	}
	if ctl.list.searching {
		r.find = strings.TrimSpace(ctl.list.find)
	}
	if r.hasAgents {
		r.agents = t.agents
	}
	if ctl.shows(partPriority) {
		r.priority = t.Priority
	}
	if ctl.shows(partLabels) {
		r.labels = t.Labels[:min(3, len(t.Labels))]
	}
	if ctl.shows(partStanding) {
		r.run = d.runLook(t.run)
	}
	if l := t.request; l != nil && ctl.shows(partRequest) {
		r.request = requestLook{requestNumber(*l), l.Title, l.State == agentproto.SeenMerged, l.Checks}
	}
	if ctl.shows(partStage) && !r.over && t.Stage != "" {
		r.stage = stageLabel(d.tx, t.Stage)
	}
	if ctl.shows(partProject) && t.Project != nil {
		r.project = t.Project.Name
	}
	return r
}

// follow has the keys act on the task whose row the pointer comes to. picked
// says whether the user picked that task, and held whether its row shows that
// something acts on it.
func (d *pen) follow(row ui.Element, id string) (picked, held func() bool) {
	st := &d.ctl.list
	if !kit.HasTouchPointer() {
		row.OnPointerMove(func(_, _ float32) {
			if st.hover == id {
				live.Quiet()
				return
			}
			st.hover, st.at, st.byKeys = id, id, false
		})
	}
	return live.Of(func() bool { return st.picked[id] }), live.Of(func() bool { return st.byKeys && st.at == id || d.rowMenuOpen(id) })
}

// row draws a task as one line.
func (d *pen) row(t rowLook, nameW func() float32) {
	p, ctl, st := d.p, d.ctl, &d.ctl.list
	row := ui.ButtonBase().Key("row").Style(wide, s.Height(rowH()), s.Padding(0, 24, 0, 12), s.Gap(10), s.Justify(s.Start), middle).
		KeepFocus().TabStop(false).FocusRing(false).Label(t.name + " " + t.title)
	picked, held := d.follow(row, t.id)
	row.AccessSelected(picked).Style(lit(s.Background(p.Text.Alpha(.045))), kit.Holds(held, s.Background(p.Text.Alpha(.045))), kit.Holds(picked, s.Background(p.Accent.Alpha(.09))))
	over := kit.Over(row)
	row.Children(func() {
		d.pickBox(t.id, picked, live.Of(func() bool { return over() || held() || len(st.picked) > 0 }))
		d.ring(t.ring, 16)
		if t.hasName {
			ui.Box().Style(s.Width(nameW), stays).Children(func() {
				d.line(t.name, kit.FontLabel, kit.WeightRegular, d.side.Meta).Style(digits)
			})
		}
		tone := p.Text
		if t.over {
			tone = d.tones.Secondary
		}
		d.marked(t.title, t.find, kit.FontBody, kit.WeightMedium, tone).Style(s.Shrink(1), s.MinWidth(48))
		ui.Box().Style(s.Grow(1), s.Shrink(1000), s.MinWidth(0)).Children(func() {
			if t.quiet != "" {
				d.marked(t.quiet, t.find, kit.FontLabel, kit.WeightRegular, d.tones.Tertiary)
			}
		})
		d.rowTags(t)
		if t.gone {
			d.daysLeft(t.id, kit.FontCaption)
			d.restore(t.id)
			return
		}
		if t.hasAgents {
			d.agents(t.agents).Style(s.Width(47))
		}
		if t.hasTime {
			d.timeCell(t)
		}
	})
	row.OnClick(func() { ctl.openTask(t.id) })
	d.rowMenus(row, t.id)
}

// daysLeft says how long a deleted task can still be restored.
func (d *pen) daysLeft(id string, size float32) {
	d.line(live.Of(func() string {
		if t := d.ctl.known(d.tx, id); t != nil {
			return d.tx.IssuesDaysLeft(daysLeft(t, d.ctl.now()))
		}
		return ""
	}), size, kit.WeightRegular, d.side.Meta).Style(digits, stays)
}

func (d *pen) restore(id string) {
	d.small("restore", d.tx.IssuesRestore()).OnClick(func() { d.ctl.restore(d.tx, []string{id}) })
}

// pickBox is the box that picks a task. It shows under the pointer, and on all
// tasks once one is picked.
func (d *pen) pickBox(id string, picked, shows func() bool) {
	st := &d.ctl.list
	ui.ButtonBase().Key("pick").Style(s.Width(24), s.Height(28), s.Margin(0, -4), centre, stays).KeepFocus().TabStop(false).FocusRing(false).
		Label(d.tx.IssuesPick()).AccessSelected(picked).IgnoreInput(live.Of(func() bool { return d.touch && len(st.picked) == 0 })).Children(func() {
		ui.Show(shows, func() { ui.DynamicOn(picked, d.checkbox) })
	}).OnClick(func() { d.ctl.pick(id, !picked()) })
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

// marked is a line of text with the first of the words searched for marked.
func (d *pen) marked(text, find string, size float32, weight s.Weight, col s.Color) ui.Element {
	word, at := "", -1
	low := strings.ToLower(text)
	for _, w := range strings.Fields(strings.ToLower(find)) {
		// A letter can change its length with its case; those are left unmarked.
		if i := strings.Index(low, w); i >= 0 && len(low) == len(text) && (at < 0 || i < at) {
			at, word = i, w
		}
	}
	if at < 0 {
		return d.line(text, size, weight, col)
	}
	return ui.Row().Style(middle, s.MinWidth(0)).Children(func() {
		if at > 0 {
			d.line(text[:at], size, weight, col).Style(stays)
		}
		ui.Box().Style(s.Radius(3), s.Background(d.p.Accent.Alpha(.24)), stays).Children(func() {
			d.line(text[at:at+len(word)], size, weight, d.p.Text)
		})
		if rest := text[at+len(word):]; rest != "" {
			d.line(rest, size, weight, col).Style(s.MinWidth(0))
		}
	})
}

// rowTags are the small tags at the end of a task: its request, stage, and
// project, and what the user turned on besides.
func (d *pen) rowTags(t rowLook) {
	word := func(text string) {
		d.line(text, kit.FontCaption, kit.WeightMedium, d.tones.Secondary).Style(s.MaxWidth(120))
	}
	if t.priority != "" {
		d.bars(t.priority)
	}
	if !t.tight {
		for _, l := range t.labels {
			d.pill(func() { word(l) })
		}
	}
	d.runPill(t.run)
	d.requestPill(t.request)
	if t.stage != "" {
		d.pill(func() { word(t.stage) })
	}
	if t.project != "" {
		d.pill(func() {
			d.monogram(t.project, 13)
			if !t.tight {
				word(t.project)
			}
		}).Tooltip(t.project)
	}
}

// requestLook is how the pull or merge request of a task shows.
type requestLook struct {
	number, title string
	merged        bool
	checks        string
}

// requestPill is the request of a task with the state of its checks, or that it
// was merged.
func (d *pen) requestPill(r requestLook) {
	if r.number == "" {
		return
	}
	d.pill(func() {
		kit.WSPullRequestIcon.DrawView(11, d.tones.Secondary, 0, true).Style(stays)
		d.line(r.number, kit.FontCaption, kit.WeightMedium, d.tones.Secondary).Style(digits)
		if r.merged {
			d.line(d.tx.IssueRequestMerged(), kit.FontCaption, kit.WeightRegular, d.tones.Tertiary)
			return
		}
		if col, ok := d.checksTone(r.checks); ok {
			kit.RenderStatusDot(6, col)
		}
	}).Tooltip(r.title)
}

func (d *pen) checksTone(checks string) (s.Color, bool) {
	switch checks {
	case agentproto.SeenPassed:
		return d.p.Success, true
	case agentproto.SeenBroken:
		return d.p.Danger, true
	case agentproto.SeenPending:
		return d.st.Pending, true
	}
	return s.Color{}, false
}

// timeCell has the time of a task at the end of its row.
func (d *pen) timeCell(t rowLook) {
	w := float32(34)
	if t.over {
		w = 64
	}
	ui.Row().Style(s.Width(w), stays, s.Justify(s.End)).Children(func() { d.when(t, kit.FontCaption) })
}

// when is the time since something last happened to a task, or the day it ended.
func (d *pen) when(t rowLook, size float32) ui.Element {
	tone, weight := d.side.Meta, s.Weight(kit.WeightRegular)
	if t.working {
		tone, weight = d.st.Running, kit.WeightMedium
	}
	return d.line(live.Of(func() string {
		now := d.ctl.now()
		switch t := d.ctl.known(d.tx, t.id); {
		case t == nil:
			return ""
		case t.over():
			return kit.ChatListTime(d.tx, endedMs(t), now)
		default:
			return kit.FormatRelativeAge(d.tx, now, t.movedMs)
		}
	}), size, weight, tone).Style(digits)
}

// small is a small button with a word in it.
func (d *pen) small(key any, label string) ui.Element {
	p := d.p
	return ui.ButtonBase().Key(key).Style(s.Height(kit.TouchReach(24)), s.Padding(0, 9), s.Radius(7), centre, stays,
		s.Background(p.Text.Alpha(.065)), kit.Hovered(s.Background(p.Text.Alpha(.10))), s.Pressed(s.Background(p.Pressed))).KeepFocus().Label(label).
		Children(func() { d.line(label, kit.FontCaption, kit.WeightMedium, p.Text) })
}

// nothingHere stands in place of a list without tasks. While a search is still
// asking, nobody knows.
func (l *listing) nothingHere() {
	st := &l.ctl.list
	l.nothing(func() string {
		switch {
		case l.shows().asking:
			return l.tx.IssuesSearching()
		case st.searching && st.find != "":
			return l.tx.IssuesNothingFound()
		}
		return l.noneWord(st.tab)
	})
}

// noneWord says that a tab has no tasks.
func (d *pen) noneWord(at tab) string {
	switch {
	case len(d.ctl.prefs().Filters) > 0:
		return d.tx.IssuesNoneFit()
	case at == tabClosed:
		return d.tx.IssuesNoneClosed()
	}
	return d.tx.IssuesNoneOpen()
}

func (d *pen) nothing(word func() string) {
	ctl := d.ctl
	ui.Column().Key("issues-none").Style(wide, s.Grow(1), s.Padding(0, 24, 80, 24), centre, s.Gap(10)).Children(func() {
		d.line(live.Of(word), kit.FontBody, kit.WeightRegular, d.tones.Secondary)
		live.Show(func() bool { return len(ctl.prefs().Filters) > 0 }, func() {
			d.small("clear", d.tx.IssuesClearFilters()).OnClick(ctl.clearFilters)
		})
	})
}

// empty is the page before the first task.
func (d *pen) empty() {
	p := d.p
	ui.Column().Key("issues-empty").Style(wide, s.Grow(1), s.Padding(0, 24, 80, 24), centre, s.Gap(12)).Children(func() {
		live.Show(d.ctl.issues().Loading, func() { kit.RenderPixelOrbitSpinner(20, d.th.Dark, p, d.still) }, func() {
			kit.RenderEmptyMark(p)
			d.line(d.tx.IssuesEmptyTitle(), kit.FontTitle, kit.WeightStrong, p.Text).Style(s.Margin(2, 0, 0, 0))
			ui.Box().Style(s.MaxWidth(380)).Children(func() {
				d.text(d.tx.IssuesEmptyText(), kit.FontBody, kit.WeightRegular, d.tones.Secondary).Style(s.LineHeight(1.6), s.TextAlign(s.Center))
			})
			d.solid("new", d.tx.IssuesNew(), 30, kit.FontBody, true).Style(s.Margin(4, 0, 0, 0)).OnClick(func() { d.ctl.newTask(agentproto.IssueOpen{}) })
			d.text(d.tx.IssuesEmptyHint(), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Style(s.TextAlign(s.Center))
		})
	})
}
