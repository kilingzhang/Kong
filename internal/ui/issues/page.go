package issues

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"kong/internal/agentproto"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
)

// pageState is what one place that shows a task keeps of it: the texts being
// written there and how far it is scrolled.
type pageState struct {
	scroll ui.ScrollState
	// title is what stands in the title's field while titling.
	title   string
	titling bool
	// text is the description being edited, and was the one it began from.
	editing   bool
	text, was string
	write     kit.MarkdownField
	press     kit.MarkdownPress
	// proposal is the one whose text is being edited.
	proposal string
	// rest takes the keys once a field is done.
	rest ui.Ref
	// comment is the one being written, and change the one being edited.
	comment  string
	box      kit.MarkdownField
	boxH     float32
	changing string
	changed  string
	change   kit.MarkdownField
	// folds are the comments by their ID, and checks the first of each run of
	// checks that is open.
	folds  map[string]*kit.Fold
	checks map[int64]bool
	// quiet are the notices the user put away.
	quiet map[string]bool
	used  int64
}

// page is the state of a task in one place.
func (ctl *Controller) page(place, id string) *pageState {
	key := place + "/" + id
	st := ctl.pages[key]
	if st == nil {
		st = &pageState{}
		ctl.pages[key] = st
		ctl.dropPages()
	}
	st.used = ctl.now().UnixNano()
	return st
}

const maxPages = 60

// dropPages forgets the places not used for longest that hold nothing the user
// wrote.
func (ctl *Controller) dropPages() {
	for len(ctl.pages) > maxPages {
		oldest := ""
		for k, st := range ctl.pages {
			if st.comment == "" && !st.editing && !st.titling && st.changing == "" && st.used != 0 && (oldest == "" || st.used < ctl.pages[oldest].used) {
				oldest = k
			}
		}
		if oldest == "" {
			return
		}
		delete(ctl.pages, oldest)
	}
}

// TaskArgs describe a task as a tab beside a chat, or as a screen of a phone.
type TaskArgs struct {
	Args
	IssueID string
	// Place tells the surfaces that show the same task apart.
	Place string
	// Here is the chat it is shown beside, and Beside the one that is open next
	// to the task.
	Here, Beside string
	Back         ui.Color
}

// view is a task drawn in one place.
type view struct {
	*pen
	a     TaskArgs
	st    *pageState
	t     *task
	whole *agentproto.Issue
	err   error
	// away says that its home is out of reach, so nothing can be changed.
	away bool
	// narrow has the properties under the title, and compact shortens the lines.
	narrow, compact bool
	// roomTop is where the room begins that the task scrolls in.
	roomTop func() float32
}

func (d *pen) view(a TaskArgs) (*view, bool) {
	ctl := d.ctl
	ctl.tasks(d.tx)
	t := ctl.look.byID[a.IssueID]
	if t == nil {
		e, ok := ctl.issues().Get(a.IssueID)
		if !ok {
			return nil, false
		}
		t = ctl.task(e)
	}
	v := &view{pen: d, a: a, st: ctl.page(a.Place, a.IssueID), t: t}
	v.away = !ctl.issues().Reachable(t.IssueEntry)
	if !v.away {
		ctl.issues().Watch(a.IssueID)
	}
	v.whole, v.err = t.Whole()
	return v, true
}

func (v *view) fixed() bool { return v.away || v.t.DeletedAtMs != 0 }

func (v *view) do(records ...agentproto.IssueRecord) { v.ctl.change(v.tx, v.t.ID, records...) }

// Widths of the task page. Below pageWide the properties stand under the title.
const (
	pageCol, pageCard, pageGap = float32(700), float32(256), float32(56)
	pageWide                   = pageCol + pageCard + pageGap + 80
	pageNarrowCol              = float32(640)
)

// taskPage is one task as the whole page: the task in the middle, with its
// chats, its links, and what happened; its properties on the right.
func (d *pen) taskPage(c *ui.Context, a PageArgs) {
	ctl := d.ctl
	v, ok := d.view(TaskArgs{Args: a.Args, IssueID: ctl.open, Place: "page", Beside: ctl.host.ChatBeside(), Back: a.Back})
	back := func() {
		d.iconButton(c, "back", backIcon, 26, 12, d.tx.IssuesBack(), d.tones.Secondary).OnClick(ctl.closeTask)
	}
	if !ok {
		d.header(c, a, back, nil) // its computer is asked again
		return
	}
	name := ctl.name(v.t.IssueEntry)
	d.header(c, a, func() {
		back()
		all := ui.ButtonBase(c.Key("all")).Height(d.reach(24)).Padding(0, 4).Radius(6).Center().Shrink(0).KeepFocus().FocusRing(false).Label(d.tx.IssuesTitle())
		if kit.TouchHover(c, all) {
			all.Background(d.p.Hover)
		}
		all.Children(func() { d.line(c, d.tx.IssuesTitle(), kit.FontReading, kit.WeightRegular, d.tones.Secondary) }).OnClick(ctl.closeTask)
		d.line(c, "/", kit.FontReading, kit.WeightRegular, d.tones.Tertiary).Shrink(0)
		d.line(c, name, kit.FontReading, kit.WeightMedium, d.p.Text).FontFeatures("tnum").MinWidth(0)
	}, func() {
		if at := slices.Index(ctl.walk, ctl.open); at >= 0 && len(ctl.walk) > 1 {
			d.line(c, itoa(int64(at+1))+" / "+itoa(int64(len(ctl.walk))), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).FontFeatures("tnum").Margin(0, 4, 0, 0).Shrink(0)
			d.iconButton(c, "prev", upIcon, 26, 12, d.tx.IssuesPrevious(), d.tones.Secondary).Disabled(at == 0).OnClick(func() { ctl.walkBy(-1) })
			d.iconButton(c, "next", downIcon, 26, 12, d.tx.IssuesNext(), d.tones.Secondary).Disabled(at == len(ctl.walk)-1).OnClick(func() { ctl.walkBy(1) })
		}
		more := d.iconButton(c, "more", moreIcon, 26, 0, d.tx.IssuesMore(), d.tones.Secondary)
		more.OnClick(func() { ctl.openMenu("page:more") })
		d.picker(c, more, picker{key: "page:more", title: name, width: 224, end: true, items: func(string) []item { return d.pageMenu(v.t) }})
	})
	colW := pageCol
	left := (a.W - pageCol - pageGap - pageCard) / 2
	if a.W < pageWide {
		v.narrow = true
		colW = min(pageNarrowCol, a.W-32)
		left = (a.W - colW) / 2
	}
	ui.Box(c.Key("issue-page")).FillWidth().Grow(1).MinHeight(0).Children(func() {
		v.body(c, left, colW, 28)
		if !v.narrow {
			v.card(c, left+pageCol+pageGap, 28)
		}
	})
	d.pageKeys(c, v)
}

// RenderTask draws a task in a narrow place. It reports false when there is no
// such task any more.
func (ctl *Controller) RenderTask(c *ui.Context, a TaskArgs) bool {
	d := ctl.pen(c, a.Theme, a.Palette, a.Tx)
	v, ok := d.view(a)
	if !ok {
		return false
	}
	v.narrow, v.compact = true, true
	side := float32(12)
	colW := min(pageNarrowCol, a.W-2*side)
	pane := ui.Box(c.Key("issue-pane")).Fill().MinWidth(0).MinHeight(0).Label(ctl.name(v.t.IssueEntry))
	pane.Children(func() {
		v.body(c, (a.W-colW)/2, colW, 18)
		d.undoNotice(c, 76)
	})
	return true
}

// closeTask goes back to the list.
func (ctl *Controller) closeTask() {
	ctl.list.byKeys = true
	ctl.show("")
}

// walkBy shows the next or the previous task of the list the open one came from.
func (ctl *Controller) walkBy(by int) {
	at := slices.Index(ctl.walk, ctl.open)
	for next := at + by; at >= 0 && next >= 0 && next < len(ctl.walk); next += by {
		if _, ok := ctl.issues().Get(ctl.walk[next]); ok {
			ctl.show(ctl.walk[next])
			return
		}
	}
}

func (d *pen) pageKeys(c *ui.Context, v *view) {
	ctl := d.ctl
	if c.FocusTakesText() || ctl.anyMenu() || ctl.make.open || ctl.move.open {
		return
	}
	c.OnWindowShortcut(0, ui.KeyJ, func() { ctl.walkBy(1) })
	c.OnWindowShortcut(0, ui.KeyK, func() { ctl.walkBy(-1) })
	c.OnWindowShortcut(0, ui.KeyEscape, ctl.closeTask)
}

// pageMenu is what the dots at the top of a task offer.
func (d *pen) pageMenu(t *task) []item {
	ctl, tx, ids := d.ctl, d.tx, []string{t.ID}
	name := item{label: tx.IssueCopyName(), hint: ctl.host.ShortcutDisplayFor(ShortcutCopyName), do: func() { ctl.copyName(tx, ids) }}
	if t.act == actGone {
		return []item{name, {label: tx.IssuesRestore(), do: func() { ctl.restore(tx, ids) }}}
	}
	var out []item
	reach := ctl.issues().Reachable(t.IssueEntry)
	if reach {
		// The "+" of the chats does the same, further down the page.
		out = append(out, item{label: tx.IssueStartChat(), do: func() { ctl.host.StartChat(t.IssueEntry, "") }}, item{line: true})
	}
	out = append(out, name)
	if whole, _ := t.Whole(); d.touch && whole != nil && reach {
		// A press on the text does the same; nothing under a finger says so.
		out = append(out, item{label: tx.IssueTextEdit(), do: func() { ctl.page("page", t.ID).edit(whole.Description, whole.Description, "") }})
	}
	return append(out,
		item{label: tx.IssueMoveTo(), do: func() { ctl.askMove(t.ID) }}, item{line: true},
		item{label: tx.IssueDelete(), danger: true, hint: ctl.host.ShortcutDisplayFor(ShortcutDelete), do: func() { ctl.remove(tx, ids) }})
}

// body is the task from its title down, with the comment box at the bottom: the
// task scrolls under it and fades out above it.
func (v *view) body(c *ui.Context, left, w, top float32) {
	st := v.st
	dockH := v.dockHeight()
	room := ui.Scroll(c.Key("scroll")).Bind(&st.rest).Focusable().TabStop(false).FocusRing(false).Absolute().Fill().TrackScroll(&st.scroll)
	v.roomTop = func() float32 { return room.LayoutBounds().Y }
	room.Children(func() {
		ui.Column(c.Key("col")).Width(w).Margin(0, 0, 0, left).Padding(top, 0, dockH+36, 0).Shrink(0).Children(func() {
			v.notices(c)
			v.title(c)
			if v.narrow {
				v.chips(c)
			}
			v.description(c)
			v.proposals(c)
			args := v.a.Args
			args.W = w
			v.ctl.host.RenderWorkflow(c, WorkflowOpts{Args: args, Task: v.t.IssueEntry, Place: v.a.Place, Fixed: v.fixed() || !v.t.Open(), Compact: v.compact})
			v.chatPart(c)
			v.linkPart(c)
			v.timelinePart(c)
		})
	})
	v.dock(c, left, w)
}

func (v *view) space(c *ui.Context, key string, h float32) { ui.Box(c.Key(key)).Height(h).Shrink(0) }

// notices stand at the top of a task: what the user should know before they
// read on.
func (v *view) notices(c *ui.Context) {
	tx, ctl, t := v.tx, v.ctl, v.t
	id := t.ID
	put := func(key string) func() {
		return func() {
			if v.st.quiet == nil {
				v.st.quiet = map[string]bool{}
			}
			v.st.quiet[key] = true
		}
	}
	if v.away {
		home := ctl.host.DeviceLabel(t.Home)
		text := tx.IssueAway(home)
		if dev, ok := ctl.device(t.Home); ok && dev.SeenMs > 0 {
			text = tx.IssueAwaySince(home, ctl.ago(tx, dev.SeenMs))
		}
		v.banner(c, "away", v.p.Text, func() { awayIcon.DrawView(c, 14, v.tones.Secondary, sfsymbols.Medium, true) }, text, nil)
	}
	if t.act == actGone {
		v.banner(c, "deleted", v.p.Text, func() { trashIcon.DrawView(c, 13, v.tones.Secondary, sfsymbols.Medium, true) }, tx.IssueIsDeleted(daysLeft(t, v.now)), func() {
			if !v.away {
				v.solid(c, "restore", tx.IssuesRestore(), 26, kit.FontLabel, false).OnClick(func() { ctl.restore(tx, []string{id}) })
			}
		})
		return
	}
	if v.fixed() {
		return
	}
	v.finishedNotice(c)
	if t.State == agentproto.IssueClosedState && v.workedOnSince() && !v.st.quiet["reopen"] {
		v.banner(c, "reopen", v.st0().Pending, func() { mark{kind: pixelart.RingOpen}.draw(c, markSide, v.st0().Pending) }, tx.IssueWorkedOnSince(), func() {
			v.word(c, "later", tx.IssueStaysClosed()).OnClick(put("reopen"))
			v.solid(c, "open", tx.IssueReopen(), 26, kit.FontLabel, false).OnClick(func() { ctl.reopen(tx, []string{id}) })
		})
	}
}

// st0 are the status colours; view.st is the state of the place.
func (v *view) st0() kit.SidebarSessionColors { return v.pen.st }

// workedOnSince reports whether code was changed for a task after it was closed.
func (v *view) workedOnSince() bool {
	return slices.ContainsFunc(v.t.Links, func(l agentproto.ResourceLink) bool {
		return (l.Kind == agentproto.ResourceCommit || l.Kind == agentproto.ResourceWorktree) && l.From == agentproto.LinkFromFact && l.AtMs > v.t.ClosedAtMs
	})
}

// banner is a notice with what can be done about it.
func (v *view) banner(c *ui.Context, key string, tint ui.Color, mark func(), text string, buttons func()) {
	row := ui.Row(c.Key("notice-"+key)).FillWidth().Margin(0, 0, 18, 0).Padding(8, 8, 8, 12).MinHeight(42).Radius(10).Gap(9).AlignItems(ui.Center).Shrink(0).
		Background(tint.Alpha(.08)).Border(.5, tint.Alpha(.22))
	if v.compact {
		row.Wrap().Justify(ui.End)
	}
	row.Children(func() {
		ui.Row(c.Key("say")).Gap(9).Grow(1).MinWidth(min(220, v.a.W-90)).AlignItems(ui.Center).Children(func() {
			ui.Box(c.Key("mark")).Size(16, 16).Center().Shrink(0).Children(mark)
			v.text(c, text, kit.FontBody, kit.WeightMedium, v.p.Text).LineHeight(1.45).Grow(1).Basis(0).MinWidth(0)
		})
		if buttons != nil {
			ui.Row(c.Key("buttons")).Gap(6).AlignItems(ui.Center).Shrink(0).Children(buttons)
		}
	})
}

// word is a quiet button that is a word alone.
func (d *pen) word(c *ui.Context, key any, label string) ui.Element {
	b := ui.ButtonBase(c.Key(key)).Height(d.reach(26)).Padding(0, 10).Radius(8).Center().Shrink(0).KeepFocus().Label(label)
	if b.Pressed() || kit.TouchHover(c, b) {
		b.Background(d.p.Text.Alpha(.06))
	}
	return b.Children(func() { d.line(c, label, kit.FontLabel, kit.WeightMedium, d.tones.Secondary) })
}

// title is edited where it stands. Return keeps it, and so does leaving it;
// Escape goes back.
func (v *view) title(c *ui.Context) {
	st := v.st
	size := float32(kit.FontDisplay)
	if v.compact {
		size = kit.FontTitle
	}
	if v.fixed() {
		ui.Box(c.Key("title-text")).FillWidth().Padding(0, 10).Shrink(0).Children(func() {
			v.text(c, v.t.Title, size, kit.WeightStrong, v.p.Text).LineHeight(1.3).Selectable()
		})
		return
	}
	if !st.titling {
		st.title = v.t.Title
	}
	keep := func() {
		next := strings.Join(strings.Fields(st.title), " ")
		if st.titling = false; next != "" && next != v.t.Title {
			v.ctl.edit(v.tx, []string{v.t.ID}, agentproto.IssueEdit{Title: &next})
		}
	}
	field := ui.TextAreaBase(c.Key("title"), &st.title).FillWidth().Lines(1, 6).Padding(0, 10).FontSize(size).FontWeight(kit.WeightStrong).LineHeight(1.3).
		TextColor(v.p.Text).Label(v.tx.IssueTitle()).Shrink(0).FocusRing(false)
	field.OnTextKey(func(k ui.TextKey) bool {
		switch {
		case k.Key == ui.KeyEnter:
			keep()
		case k.Key == ui.KeyEscape && k.Mods == 0:
			st.titling, st.title = false, v.t.Title
		default:
			return false
		}
		st.rest.Focus(c)
		return true
	})
	switch {
	case field.Focused():
		st.titling = true
	case st.titling:
		keep()
	}
}

// description shows the text with its check boxes. A press on it, or on Edit,
// turns it into a field.
func (v *view) description(c *ui.Context) {
	p, tx, st := v.p, v.tx, v.st
	v.space(c, "gap-text", 10)
	if v.whole == nil {
		ui.Column(c.Key("text-wait")).FillWidth().Padding(0, 10).Gap(8).MinHeight(48).Justify(ui.Center).Shrink(0).Children(func() {
			switch {
			case v.err != nil:
				v.text(c, v.ctl.host.FormatError(v.err), kit.FontBody, kit.WeightRegular, v.tones.Secondary).LineHeight(1.5)
				ui.Row(c.Key("again")).Children(func() {
					v.small(c, "retry", tx.IssueReadAgain(), true).OnClick(func() { v.ctl.issues().Reread(v.t.ID) })
				})
			case v.away:
				v.text(c, tx.IssueNotRead(v.ctl.host.DeviceLabel(v.t.Home)), kit.FontBody, kit.WeightRegular, v.tones.Tertiary).LineHeight(1.5)
			default:
				spin := ui.Row(c.Key("spin")).Height(20).AlignItems(ui.Center)
				kit.ShowLoadingLate(c, spin).Children(func() { kit.RenderPixelOrbitSpinner(c, 16, v.th.Dark, p, v.still) })
			}
		})
		return
	}
	text := strings.TrimSpace(v.whole.Description)
	if st.editing && !v.fixed() {
		v.descriptionField(c)
		return
	}
	edit := func() { st.edit(v.whole.Description, v.whole.Description, "") }
	if text == "" {
		if v.fixed() {
			return
		}
		b := ui.ButtonBase(c.Key("text-none")).FillWidth().MinHeight(30).Padding(4, 10).Radius(8).Justify(ui.Start).AlignItems(ui.Center).Shrink(0).KeepFocus().Label(tx.IssueTextAdd())
		if kit.TouchHover(c, b) {
			b.Background(p.Text.Alpha(.03))
		}
		b.Children(func() { v.text(c, tx.IssueTextAdd(), kit.FontReading, kit.WeightRegular, v.tones.Tertiary) }).OnClick(edit)
		return
	}
	box := ui.Column(c.Key("text")).FillWidth().Padding(0, 10).Shrink(0)
	box.Children(func() {
		var tick func(line int, on bool)
		if !v.fixed() {
			tick = v.tick(text)
		}
		o := MarkdownOpts{Key: v.a.Place + "/" + v.t.ID + "/text", Source: kit.KeepLines(text, nil), FontSize: kit.FontReading, Tone: p.Text, OnTask: tick}
		if !v.fixed() {
			o.Press = &st.press
			if !st.scroll.Active() { // a tap that stops the page is no click
				st.press.Watch(box)
			}
		}
		if text := v.ctl.host.RenderMarkdown(c, o); o.Press != nil && st.press.Clicked(text) {
			edit()
			st.write.FocusPress(st.text, &st.press)
			c.Invalidate()
		}
		if !v.fixed() && kit.TouchHover(c, box) {
			ui.Row(c.Key("edit")).Absolute().Top(-4).Right(4).Children(func() {
				b := v.iconButton(c, "b", editIcon, 26, 12, tx.IssueTextEdit(), v.tones.Secondary)
				b.Background(v.a.Back)
				b.OnClick(edit)
			})
		}
	})
}

// tick marks the box on a line of the description.
func (v *view) tick(text string) func(int, bool) {
	return func(line int, on bool) {
		for i, b := range agentproto.TextBoxes(text) {
			if b.Line == line-1 && b.On != on {
				v.do(agentproto.IssueRecord{Kind: agentproto.IssueRecordBox, Box: &agentproto.IssueBox{Index: i, Text: b.Text, On: on}})
				return
			}
		}
	}
}

// edit opens the description's field with a text, the one of a proposal or the
// task's own, which was is.
func (st *pageState) edit(text, was, proposal string) {
	st.editing, st.text, st.was, st.proposal = true, text, was, proposal
	st.write.Reset()
	st.write.FocusEnd(text)
}

func (v *view) descriptionField(c *ui.Context) {
	p, tx, st := v.p, v.tx, v.st
	keep := func() {
		st.editing = false
		st.rest.Focus(c)
		next := st.text
		if i := slices.IndexFunc(v.whole.Proposals, func(pr agentproto.IssueProposal) bool { return pr.ID == st.proposal }); i >= 0 {
			v.do(agentproto.IssueRecord{Kind: agentproto.IssueRecordProposal, Proposal: &agentproto.IssueProposal{
				ID: st.proposal, Action: agentproto.ProposalAccept, Title: v.whole.Proposals[i].Title, Description: &next,
			}})
			return
		}
		if next != v.whole.Description {
			v.ctl.edit(tx, []string{v.t.ID}, agentproto.IssueEdit{Description: &next})
		}
	}
	ui.Column(c.Key("text-edit")).FillWidth().Radius(10).Border(1, p.Text.Alpha(.14)).Background(p.SurfaceRaised).Shrink(0).Children(func() {
		ui.Column(c.Key("field")).FillWidth().Padding(9, 9, 6, 9).Children(func() {
			st.write.Render(c, &st.text, kit.MarkdownFieldOpts{Theme: v.markdown(c), Label: tx.IssueText(), Hint: tx.IssueTextHint(), HintColor: v.tones.Tertiary, MinLines: 4, Key: func(k ui.InputEvent) bool {
				switch {
				case k.Key == ui.KeyEnter && k.Mods == ui.Cmd:
					keep()
					return true
				case k.Key == ui.KeyEscape && k.Mods == 0:
					// Nothing typed is thrown away by a key.
					if st.text == st.was {
						st.editing = false
						st.rest.Focus(c)
					}
					return true
				}
				return false
			}})
		})
		if d := st.write.Shift(); d != 0 {
			st.scroll.Y += d
		}
		ui.Row(c.Key("foot")).FillWidth().Padding(0, 8, 8, 10).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Box(c.Key("note")).Grow(1).MinWidth(0).Children(func() {
				if v.whole.Description != st.was {
					v.line(c, tx.IssueTextChanged(), kit.FontCaption, kit.WeightRegular, p.Warning)
				}
			})
			v.word(c, "cancel", tx.IssueCancel()).OnClick(func() { st.editing = false })
			v.solid(c, "save", tx.IssueSave(), 26, kit.FontLabel, false).OnClick(keep)
		})
	})
}

// markdown is how the text of a task looks, where it is read and written.
func (d *pen) markdown(c *ui.Context) *markdown.Theme {
	return kit.MarkdownThemeOf(d.ctl.host, c, kit.MarkdownAnswer, 0)
}

// proposals are the changes to the title or the description that agents
// suggest. Only the user makes them.
func (v *view) proposals(c *ui.Context) {
	if v.whole == nil {
		return
	}
	p, tx, st := v.p, v.tx, v.st
	for _, pr := range v.whole.Proposals {
		id := pr.ID
		if v.st.editing && v.st.proposal == id {
			continue
		}
		answer := func(p agentproto.IssueProposal) {
			p.ID = id
			v.do(agentproto.IssueRecord{Kind: agentproto.IssueRecordProposal, Proposal: &p})
		}
		ui.Column(c.Key("proposal-"+id)).FillWidth().Margin(14, 0, 0, 0).Padding(10, 12, 10, 12).Radius(10).Gap(8).Shrink(0).
			Background(p.Accent.Alpha(.05)).Border(.5, p.Accent.Alpha(.3)).Children(func() {
			ui.Row(c.Key("who")).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
				v.author(c, "mark", pr.By)
				v.line(c, tx.IssueProposes(v.authorName(pr.By)), kit.FontLabel, kit.WeightMedium, v.tones.Secondary).MinWidth(0)
			})
			if pr.Title != nil {
				v.text(c, *pr.Title, kit.FontReading, kit.WeightStrong, p.Text).LineHeight(1.4)
			}
			if pr.Description != nil {
				v.ctl.host.RenderMarkdown(c, MarkdownOpts{Key: v.a.Place + "/" + v.t.ID + "/" + id, Source: kit.KeepLines(*pr.Description, nil), FontSize: kit.FontBody, Tone: p.Text})
			}
			if pr.Why != "" {
				v.text(c, pr.Why, kit.FontLabel, kit.WeightRegular, v.tones.Tertiary).LineHeight(1.5)
			}
			if pr.Outdated {
				v.text(c, tx.IssueProposalOld(), kit.FontLabel, kit.WeightRegular, p.Warning).LineHeight(1.5)
			}
			if v.fixed() {
				return
			}
			ui.Row(c.Key("answer")).FillWidth().Gap(6).Justify(ui.End).AlignItems(ui.Center).Children(func() {
				v.word(c, "no", tx.IssueReject()).OnClick(func() { answer(agentproto.IssueProposal{Action: agentproto.ProposalReject}) })
				if pr.Description != nil {
					v.word(c, "edit", tx.IssueEditFirst()).OnClick(func() { st.edit(*pr.Description, v.whole.Description, id) })
				}
				v.solid(c, "yes", tx.IssueAccept(), 26, kit.FontLabel, false).OnClick(func() {
					yes := agentproto.IssueProposal{Action: agentproto.ProposalAccept}
					if pr.Outdated {
						// The user saw that the text changed since and wants this one.
						yes.Title, yes.Description = pr.Title, pr.Description
					}
					answer(yes)
				})
			})
		})
	}
}

// ---- properties ----

// prop is a line of the properties: a click on it opens what it can be.
func (v *view) prop(c *ui.Context, key, label string, open func(), body func()) ui.Element {
	row := ui.ButtonBase(c.Key(key)).FillWidth().MinHeight(32).Padding(0, 10).Radius(8).Gap(8).Justify(ui.Start).AlignItems(ui.Center).Shrink(0).
		KeepFocus().FocusRing(false).Label(label)
	if open == nil {
		row.TabStop(false).Cursor(ui.CursorDefault)
	} else {
		if m := v.ctl.menus[v.menuKey(key)]; row.Pressed() || kit.TouchHover(c, row) || m != nil && m.open {
			row.Background(v.p.Text.Alpha(.05))
		}
		row.OnClick(open)
	}
	return row.Children(func() {
		ui.Box(c.Key("label")).Width(v.propW()).Shrink(0).Children(func() { v.line(c, label, kit.FontLabel, kit.WeightRegular, v.tones.Tertiary) })
		body()
	})
}

// propW is the room for the names of the properties, by the longest of them.
func (v *view) propW() float32 {
	n := 0
	for _, s := range []string{v.tx.IssueState(), v.tx.IssueNow(), v.tx.IssueStage(), v.tx.IssuePriority(), v.tx.IssueLabels(), v.tx.IssueProject(), v.tx.IssueDevice(), v.tx.IssueCreated(), v.tx.IssueUpdated()} {
		w := 0
		for _, r := range s {
			if w += 7; r > 0x2e80 {
				w += 6
			}
		}
		n = max(n, w)
	}
	return float32(n) + 4
}

func (v *view) menuKey(prop string) string { return v.a.Place + ":" + prop + ":" + v.t.ID }

func (v *view) opens(prop string) func() {
	if v.fixed() {
		return nil
	}
	return func() { v.ctl.openMenu(v.menuKey(prop)) }
}

func (v *view) stateWord() string {
	switch {
	case v.t.act == actGone:
		return v.tx.IssuesRecentlyDeleted()
	case v.t.State == agentproto.IssueClosedState:
		return endingLabel(v.tx, v.t.ClosedAs)
	}
	return v.tx.IssueIsOpen()
}

func (v *view) stateMark(c *ui.Context) {
	if v.t.over() {
		v.actMark(c, "mark", v.t.act)
		return
	}
	ui.Box(c.Key("mark")).Size(16, 16).Center().Shrink(0).Children(func() {
		kit.RenderStatusDot(c.Key("dot"), 7, v.p.Success)
	})
}

// pickers hang the menus of the properties on what shows them.
func (v *view) statePicker(c *ui.Context, el ui.Element) {
	key := v.menuKey("state")
	v.picker(c, el, picker{key: key, title: v.tx.IssueState(), width: 200, items: func(string) []item {
		return v.closeItems(c, []string{v.t.ID}, v.menuKey("dup"))
	}})
	v.picker(c, el, v.duplicatePicker(c, v.menuKey("dup"), v.t.ID))
}

func (v *view) projectPicker(c *ui.Context, el ui.Element) {
	v.picker(c, el, picker{key: v.menuKey("project"), title: v.tx.IssueProject(), width: 260, field: v.tx.IssueProjectHint(), items: func(find string) []item {
		return v.projectItems(c, find, v.t.Project, func(pr *agentproto.IssueProject) {
			if pr == nil {
				pr = &agentproto.IssueProject{}
			}
			v.ctl.edit(v.tx, []string{v.t.ID}, agentproto.IssueEdit{Project: pr})
		})
	}})
}

// moves opens the dialog that gives the task another home.
func (v *view) moves() func() {
	if v.fixed() {
		return nil
	}
	return func() { v.ctl.askMove(v.t.ID) }
}

func (v *view) whyNow() string {
	if v.t.over() {
		return ""
	}
	return v.ctl.standing(v.tx, v.t)
}

// card shows the properties beside the task.
func (v *view) card(c *ui.Context, x, y float32) {
	p, tx, t := v.p, v.tx, v.t
	ids := []string{t.ID}
	val := func(s string) { v.line(c, s, kit.FontLabel, kit.WeightMedium, p.Text).MinWidth(0) }
	ui.Column(c.Key("issue-card")).Absolute().Left(x).Top(y).Width(pageCard).Radius(16).Clip().
		Background(v.surf.PopoverBg).Border(1, v.surf.PopoverBorder).Shadow(0, 6, 18, 0, ui.RGBA(0, 0, 0, .08)).Children(func() {
		ui.Column(c.Key("props")).FillWidth().Padding(8, 8, 10, 8).Gap(1).Shrink(0).Children(func() {
			ui.Row(c.Key("head")).FillWidth().Height(28).Padding(0, 10).AlignItems(ui.Center).Shrink(0).Children(func() {
				v.line(c, tx.IssueProperties(), kit.FontCaption, kit.WeightMedium, v.tones.Secondary)
			})
			v.statePicker(c, v.prop(c, "state", tx.IssueState(), v.opens("state"), func() {
				v.stateMark(c)
				val(v.stateWord())
			}))
			if !t.over() {
				v.prop(c, "now", tx.IssueNow(), nil, func() {
					v.actMark(c, "mark", t.act)
					val(activityLabel(tx, t.act))
				}).Tooltip(v.whyNow())
			}
			v.picker(c, v.prop(c, "stage", tx.IssueStage(), v.opens("stage"), func() {
				v.stageMark(c, t.Stage, v.ctl.stagesOf(t.Project), v.tone(t.act))
				val(stageLabel(tx, t.Stage))
			}), v.stagePicker(c, v.menuKey("stage"), ids))
			v.picker(c, v.prop(c, "priority", tx.IssuePriority(), v.opens("priority"), func() {
				ui.Box(c.Key("mark")).Size(16, 16).Center().Shrink(0).Children(func() { v.bars(c, "bars", t.Priority) })
				val(priorityLabel(tx, t.Priority))
			}), v.priorityPicker(c, v.menuKey("priority"), ids))
			labels := v.prop(c, "labels", tx.IssueLabels(), v.opens("labels"), func() {
				if len(t.Labels) == 0 {
					v.line(c, tx.IssueNoLabel(), kit.FontLabel, kit.WeightRegular, v.tones.Tertiary)
					return
				}
				ui.Row(c.Key("tags")).Gap(5).Wrap().Grow(1).Basis(0).MinWidth(0).Children(func() {
					for i, l := range t.Labels {
						v.tag(c, i, l)
					}
				})
			})
			if len(t.Labels) > 1 {
				labels.Padding(6, 10)
			}
			v.picker(c, labels, v.labelPicker(c, v.menuKey("labels"), ids))
			v.projectPicker(c, v.prop(c, "project", tx.IssueProject(), v.opens("project"), func() {
				if t.Project == nil {
					v.line(c, tx.IssuesNoProject(), kit.FontLabel, kit.WeightRegular, v.tones.Tertiary)
					return
				}
				ui.Box(c.Key("mark")).Size(16, 16).Center().Shrink(0).Children(func() { v.monogram(c, t.Project.Name, 14) })
				val(t.Project.Name)
			}))
			v.prop(c, "device", tx.IssueDevice(), v.moves(), func() {
				ui.Box(c.Key("mark")).Size(16, 16).Center().Shrink(0).Children(func() { computerIcon.StandardView(c, v.tones.Secondary) })
				val(v.ctl.host.DeviceLabel(t.Home))
			})
		})
		ui.Box(c.Key("line")).FillWidth().Height(0.5).Background(v.surf.PopoverBorder.Alpha(0.6)).Shrink(0)
		ui.Column(c.Key("times")).FillWidth().Padding(6, 8, 8, 8).Gap(1).Shrink(0).Children(func() {
			when := func(ms int64) { v.line(c, v.ctl.ago(tx, ms), kit.FontLabel, kit.WeightRegular, v.tones.Secondary) }
			v.prop(c, "created", tx.IssueCreated(), nil, func() { when(t.CreatedAtMs) })
			v.prop(c, "updated", tx.IssueUpdated(), nil, func() { when(t.UpdatedAtMs) })
		})
	})
}

// tag is a label.
func (d *pen) tag(c *ui.Context, key any, label string) ui.Element {
	return ui.Box(c.Key(key)).Height(20).Padding(0, 7).Radius(6).Center().Shrink(0).Background(d.p.Text.Alpha(.065)).Children(func() {
		d.line(c, label, kit.FontCaption, kit.WeightMedium, d.p.Text).MaxWidth(150)
	})
}

// chips are the properties under the title, where there is no room beside it.
func (v *view) chips(c *ui.Context) {
	tx, t, ids := v.tx, v.t, []string{v.t.ID}
	h, font := float32(22), kit.FontCaption
	if v.phone {
		h, font = 28, kit.FontLabel
	}
	word := func(s string) { v.line(c, s, font, kit.WeightMedium, v.tones.Secondary).MaxWidth(200) }
	ui.Row(c.Key("chips")).FillWidth().Margin(10, 0, 4, 0).Padding(0, 10).Gap(6).Wrap().AlignItems(ui.Center).Shrink(0).Children(func() {
		put := func(key, label string, open func(), body func()) ui.Element {
			b := v.chip(c, key, h, label, body)
			if open != nil {
				b.OnClick(open)
			}
			return b
		}
		state := put("state", tx.IssueState(), v.opens("state"), func() {
			if t.over() {
				v.actMark(c, "mark", t.act)
				word(v.stateWord())
				return
			}
			kit.RenderStatusDot(c.Key("dot"), 6, v.tone(t.act))
			word(activityLabel(tx, t.act))
		})
		if why := v.whyNow(); why != "" {
			state.Tooltip(why)
		}
		v.statePicker(c, state)
		v.picker(c, put("stage", tx.IssueStage(), v.opens("stage"), func() {
			stageMarkOf(t.Stage, v.ctl.stagesOf(t.Project)).draw(c, markSide, v.tone(t.act))
			word(stageLabel(tx, t.Stage))
		}), v.stagePicker(c, v.menuKey("stage"), ids))
		v.picker(c, put("priority", tx.IssuePriority(), v.opens("priority"), func() {
			v.bars(c, "bars", t.Priority)
			if t.Priority == "" {
				word(tx.IssuePriority())
				return
			}
			word(priorityLabel(tx, t.Priority))
		}), v.priorityPicker(c, v.menuKey("priority"), ids))
		v.projectPicker(c, put("project", tx.IssueProject(), v.opens("project"), func() {
			if t.Project == nil {
				word(tx.IssuesNoProject())
				return
			}
			v.monogram(c, t.Project.Name, 13)
			word(t.Project.Name)
		}))
		v.picker(c, put("labels", tx.IssueLabels(), v.opens("labels"), func() {
			labelIcon.DrawView(c, 11, v.tones.Secondary, sfsymbols.Medium, true).Shrink(0)
			if len(t.Labels) == 0 {
				word(tx.IssueLabels())
				return
			}
			word(strings.Join(t.Labels, tx.IssueListComma()))
		}), v.labelPicker(c, v.menuKey("labels"), ids))
		put("device", tx.IssueDevice(), v.moves(), func() {
			computerIcon.DrawView(c, 12, v.tones.Secondary, sfsymbols.Medium, true).Shrink(0)
			word(v.ctl.host.DeviceLabel(t.Home))
		})
	})
}

// authorName is who did something, as a sentence names them.
func (v *view) authorName(by agentproto.IssueAuthor) string {
	switch {
	case by.Kind == agentproto.IssueByPerson:
		return v.tx.IssueYou()
	case by.Kind == agentproto.IssueByKong && by.ID != "":
		// A run of a Workflow moved the task along, or says what came of it.
		return v.tx.IssueNameOther(v.tx.IssueKindFlow(), v.ctl.host.FlowWord(v.tx, by.Name))
	case by.Kind == agentproto.IssueByKong:
		return "Kong"
	}
	if by.Kind == agentproto.IssueBySession {
		if sess, ok := v.ctl.host.Chat(by.Device, by.ID); ok && sess.Title != "" {
			return sess.Title
		}
	}
	if by.Name != "" {
		return by.Name
	}
	return v.tx.IssuesUntitledChat()
}

// author draws the mark of who did something.
func (v *view) author(c *ui.Context, key any, by agentproto.IssueAuthor) {
	ui.Box(c.Key(key)).Size(16, 16).Center().Shrink(0).Children(func() {
		switch {
		case by.Kind == agentproto.IssueByPerson:
			kit.RenderUserPicture(c, v.ctl.host.UserPicture(), 16)
		case by.Kind == agentproto.IssueByBot && by.Agent == "":
			kit.MobileBotsIcon.DrawView(c, 13, v.tones.Secondary, sfsymbols.Medium, true)
		case by.IsAgent():
			v.engine(c, "engine", by.Agent, 12)
		case by.Kind == agentproto.IssueByKong && by.ID != "":
			kit.WorkflowIcon.DrawView(c, 13, v.tones.Secondary, sfsymbols.Medium, true)
		default:
			kit.TaskIcon.DrawView(c, 12, v.tones.Tertiary, sfsymbols.Medium, true)
		}
	})
}

// session finds the chat a link names.
func (ctl *Controller) session(l agentproto.ResourceLink) (agentproto.Session, bool) {
	return ctl.host.Chat(l.Device, l.ID)
}

// links lists what the task links as it is now, those that fit.
func (v *view) links(fits func(agentproto.ResourceLink) bool) []agentproto.ResourceLink {
	all := v.t.Links
	if v.whole != nil {
		// These say why as well.
		all = v.whole.Links
	}
	var out []agentproto.ResourceLink
	for _, l := range all {
		if !fits(l) {
			continue
		}
		if seen, ok := v.ctl.issues().Live(l.Resource); ok {
			l.ResourceSeen = seen
		}
		out = append(out, l)
	}
	return out
}

func isChat(l agentproto.ResourceLink) bool {
	return l.Kind == agentproto.ResourceSession || l.Kind == agentproto.ResourceHive
}

// inWorkflow reports whether the Workflow part of the task shows what a link
// names: a run the task was handed to, and a chat that does a node of a run.
func (v *view) inWorkflow(l agentproto.ResourceLink) bool {
	switch l.Kind {
	case agentproto.ResourceFlow:
		return v.ctl.ownRun(v.t.ID, l.ID)
	case agentproto.ResourceSession:
		sess, ok := v.ctl.session(l)
		return ok && sess.Schedulers.Flow != nil
	}
	return false
}

// flowName is what a sentence calls a run of a Workflow.
func (v *view) flowName(l *agentproto.ResourceLink) string {
	return v.ctl.workTitle(v.tx, l)
}
