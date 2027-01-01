package issues

import (
	"cmp"
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"

	"github.com/egoist/mygo/plugins/sfsymbols"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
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
	rest ui.Element
	// comment is the one being written, in a box boxH high, and change the one
	// being edited.
	comment  string
	box      kit.MarkdownField
	boxH     ui.Signal[float32]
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
	// to the task. Either may be nil.
	Here, Beside func() string
	Back         func() s.Color
}

// view is a task drawn in one place.
type view struct {
	*pen
	a  TaskArgs
	st *pageState
	// last is the task as it was seen last.
	last *task
	// narrow has the properties under the title, and compact shortens the lines.
	narrow, compact bool
}

func (d *pen) view(a TaskArgs) *view {
	ctl := d.ctl
	live.Else(&a.Here, "")
	live.Else(&a.Beside, "")
	live.Else(&a.Back, d.p.Canvas)
	v := &view{pen: d, a: a, st: ctl.page(a.Place, a.IssueID), last: &task{IssueEntry: &entry{}}}
	live.Sync(func() {
		if v.there() && !v.away() {
			ctl.issues().Watch(a.IssueID)
		}
	})
	return v
}

// t is the task as it stands now.
func (v *view) t() *task {
	if t := v.ctl.find(v.tx, v.a.IssueID); t != nil {
		v.last = t
	}
	return v.last
}

// there reports whether there is such a task.
func (v *view) there() bool {
	_, ok := v.ctl.issues().Get(v.a.IssueID)
	return ok
}

// whole is the task with its texts and what happened, nil until it was read.
func (v *view) whole() *agentproto.Issue {
	whole, _ := v.t().Whole()
	return whole
}

// away says that its home is out of reach, so nothing can be changed.
func (v *view) away() bool { return !v.ctl.issues().Reachable(v.t().IssueEntry) }

func (v *view) fixed() bool { return v.away() || v.t().DeletedAtMs != 0 }

func (v *view) do(records ...agentproto.IssueRecord) {
	v.ctl.change(v.tx, v.a.IssueID, records...)
}

// Widths of the task page. Below pageWide the properties stand under the title.
const (
	pageCol, pageCard, pageGap = float32(700), float32(256), float32(56)
	pageWide                   = pageCol + pageCard + pageGap + 80
	pageNarrowCol              = float32(640)
)

// lane is where the column of a task stands.
type lane struct{ left, w func() float32 }

// inMiddle is a lane in the middle of a place w wide, with side left on both of
// its sides.
func inMiddle(w func() float32, side float32) lane {
	col := func() float32 { return min(pageNarrowCol, w()-2*side) }
	return lane{func() float32 { return (w() - col()) / 2 }, col}
}

// taskPage is one task as the whole page: the task in the middle, with its
// chats, its links, and what happened; its properties on the right.
func (d *pen) taskPage(a PageArgs, id string) {
	ctl := d.ctl
	v := d.view(TaskArgs{Args: a.Args, IssueID: id, Place: "page", Beside: ctl.host.ChatBeside, Back: a.Back})
	back := func() {
		d.iconButton("back", backIcon, 26, 12, d.tx.IssuesBack(), d.tones.Secondary).OnClick(ctl.closeTask)
	}
	live.Show(v.there, func() {
		d.header(a, func() {
			back()
			ui.ButtonBase().Key("all").Style(s.Height(kit.TouchReach(24)), s.Padding(0, 4), s.Radius(6), centre, stays, kit.Hovered(s.Background(d.p.Hover))).KeepFocus().FocusRing(false).Label(d.tx.IssuesTitle()).
				Children(func() { d.line(d.tx.IssuesTitle(), kit.FontReading, kit.WeightRegular, d.tones.Secondary) }).OnClick(ctl.closeTask)
			d.line("/", kit.FontReading, kit.WeightRegular, d.tones.Tertiary).Style(stays)
			d.line(live.Of(func() string { return ctl.name(v.t().IssueEntry) }), kit.FontReading, kit.WeightMedium, d.p.Text).Style(digits, s.MinWidth(0))
		}, func() {
			d.walkButtons(id)
			name := ctl.name(v.t().IssueEntry)
			d.opener(d.iconButton("more", moreIcon, 26, 0, d.tx.IssuesMore(), d.tones.Secondary),
				picker{key: "page:more", title: name, width: 224, end: true, items: func(string) []item { return d.pageMenu(v.t()) }})
		})
		live.From(func() bool { return a.W() < pageWide }, func(narrow bool) {
			v.narrow = narrow
			ui.Box().Style(wide, s.Grow(1), s.MinHeight(0)).Children(func() {
				if narrow {
					v.body(inMiddle(a.W, 16), 28)
					return
				}
				left := func() float32 { return (a.W() - pageCol - pageGap - pageCard) / 2 }
				v.body(lane{left, live.Just(pageCol)}, 28)
				v.card(func() float32 { return left() + pageCol + pageGap }, 28)
			})
		})
		live.Show(func() bool { return !ctl.anyMenu() && !ctl.asking() }, d.pageKeys)
	}, func() {
		d.header(a, back, nil) // its computer is asked again
	})
}

// walkButtons lead to the next and the previous task of the list this one was
// opened from.
func (d *pen) walkButtons(id string) {
	ctl := d.ctl
	at := func() int { return slices.Index(ctl.walk, id) }
	live.Show(func() bool { return at() >= 0 && len(ctl.walk) > 1 }, func() {
		d.line(live.Of(func() string { return itoa(int64(at()+1)) + " / " + itoa(int64(len(ctl.walk))) }), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Style(digits, s.Margin(0, 4, 0, 0), stays)
		d.iconButton("prev", upIcon, 26, 12, d.tx.IssuesPrevious(), d.tones.Secondary).Disabled(live.Of(func() bool { return at() <= 0 })).OnClick(func() { ctl.walkBy(-1) })
		d.iconButton("next", downIcon, 26, 12, d.tx.IssuesNext(), d.tones.Secondary).Disabled(live.Of(func() bool { return at() == len(ctl.walk)-1 })).OnClick(func() { ctl.walkBy(1) })
	})
}

// RenderTask draws a task in a narrow place. gone runs once there is no such
// task any more.
func (ctl *Controller) RenderTask(a TaskArgs, gone func()) {
	d := ctl.pen(a.Args)
	v := d.view(a)
	v.narrow, v.compact = true, true
	live.Sync(func() {
		if !v.there() {
			gone()
		}
	})
	live.Show(v.there, func() {
		ui.Box().Key("issue-pane").Style(wide, s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0)).Label(live.Of(func() string { return ctl.name(v.t().IssueEntry) })).Children(func() {
			v.body(inMiddle(a.W, 12), 18)
			d.undoNotice(live.Just(float32(76)))
		})
	})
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

// pageKeys are the keys of a task's page, while no text field has the focus.
func (d *pen) pageKeys() {
	c := ui.Current()
	for key, do := range map[ui.Key]func(){
		ui.KeyJ: func() { d.ctl.walkBy(1) }, ui.KeyK: func() { d.ctl.walkBy(-1) }, ui.KeyEscape: d.ctl.closeTask,
	} {
		ui.Shortcut(0, key, func() {
			if !c.FocusTakesText() {
				do()
			}
		})
	}
}

// pageMenu is what the dots at the top of a task offer.
func (d *pen) pageMenu(t *task) []item {
	if t == nil {
		return nil
	}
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
func (v *view) body(at lane, top float32) {
	st := v.st
	room := ui.ScrollView()
	st.rest = room
	room.Style(s.Position(s.Absolute), wide, s.Height(s.Fill)).TrackScroll(&st.scroll).Focusable().TabStop(false).FocusRing(false)
	room.Children(func() {
		ui.Column().Style(s.Width(at.w), s.MarginLeft(at.left), s.PaddingTop(top), s.PaddingBottom(func() float32 { return v.dockHeight() + 36 }), stays).Children(func() {
			v.notices()
			v.title()
			if v.narrow {
				v.chips()
			}
			v.description()
			v.proposals()
			args := v.a.Args
			args.W = at.w
			v.ctl.host.RenderWorkflow(WorkflowOpts{
				Args: args, Task: func() *entry { return v.t().IssueEntry }, Place: v.a.Place,
				Fixed: live.Of(func() bool { return v.fixed() || !v.t().Open() }), Compact: live.Just(v.compact),
			})
			v.chatPart()
			v.linkPart()
			v.timelinePart()
		})
	})
	v.dock(at)
}

func space(h float32) { ui.Box().Style(s.Height(h), stays) }

// notices stand at the top of a task: what the user should know before they
// read on.
func (v *view) notices() {
	tx, ctl, st, id := v.tx, v.ctl, v.st, v.a.IssueID
	live.Show(v.away, func() {
		v.banner("away", v.p.Text, func() { awayIcon.DrawView(14, v.tones.Secondary, sfsymbols.Medium, true) }, func() string {
			home := v.t().Home
			label := ctl.host.DeviceLabel(home)
			if dev, ok := ctl.device(home); ok && dev.SeenMs > 0 {
				return tx.IssueAwaySince(label, ctl.ago(tx, dev.SeenMs))
			}
			return tx.IssueAway(label)
		}, nil)
	})
	live.Show(func() bool { return v.t().act == actGone }, func() {
		v.banner("deleted", v.p.Text, func() { trashIcon.DrawView(13, v.tones.Secondary, sfsymbols.Medium, true) },
			func() string { return tx.IssueIsDeleted(daysLeft(v.t(), ctl.now())) }, func() {
				live.Show(func() bool { return !v.away() }, func() {
					v.solid("restore", tx.IssuesRestore(), 26, kit.FontLabel, false).OnClick(func() { ctl.restore(tx, []string{id}) })
				})
			})
	})
	live.Show(func() bool { return !v.fixed() }, func() {
		v.finishedNotice()
		live.Show(func() bool {
			return v.t().State == agentproto.IssueClosedState && v.workedOnSince() && !st.quiet["reopen"]
		}, func() {
			tone := v.pen.st.Pending
			v.banner("reopen", tone, func() { mark{kind: pixelart.RingOpen}.draw(markSide, tone) }, tx.IssueWorkedOnSince, func() {
				v.word("later", tx.IssueStaysClosed()).OnClick(func() {
					if st.quiet == nil {
						st.quiet = map[string]bool{}
					}
					st.quiet["reopen"] = true
				})
				v.solid("open", tx.IssueReopen(), 26, kit.FontLabel, false).OnClick(func() { ctl.reopen(tx, []string{id}) })
			})
		})
	})
}

// workedOnSince reports whether code was changed for a task after it was closed.
func (v *view) workedOnSince() bool {
	t := v.t()
	return slices.ContainsFunc(t.Links, func(l agentproto.ResourceLink) bool {
		return (l.Kind == agentproto.ResourceCommit || l.Kind == agentproto.ResourceWorktree) && l.From == agentproto.LinkFromFact && l.AtMs > t.ClosedAtMs
	})
}

// banner is a notice with what can be done about it.
func (v *view) banner(key string, tint s.Color, mark func(), text func() string, buttons func()) {
	row := ui.Row().Key("notice-"+key).Style(wide, s.Margin(0, 0, 18, 0), s.Padding(8, 8, 8, 12), s.MinHeight(42), s.Radius(10), s.Gap(9), middle, stays,
		s.Background(tint.Alpha(.08)), s.BorderWidth(.5), s.BorderColor(tint.Alpha(.22)))
	if v.compact {
		row.Style(s.Wrap(true), s.Justify(s.End))
	}
	row.Children(func() {
		ui.Row().Style(s.Gap(9), s.Grow(1), s.MinWidth(func() float32 { return min(220, v.a.W()-90) }), middle).Children(func() {
			ui.Box().Style(square(16)).Children(mark)
			v.text(live.Of(text), kit.FontBody, kit.WeightMedium, v.p.Text).Style(s.LineHeight(1.45), takesRest)
		})
		if buttons != nil {
			ui.Row().Style(s.Gap(6), middle, stays).Children(buttons)
		}
	})
}

// word is a quiet button that is a word alone.
func (d *pen) word(key any, label string) ui.Element {
	return ui.ButtonBase().Key(key).Style(s.Height(kit.TouchReach(26)), s.Padding(0, 10), s.Radius(8), centre, stays, lit(s.Background(d.p.Text.Alpha(.06)))).KeepFocus().Label(label).
		Children(func() { d.line(label, kit.FontLabel, kit.WeightMedium, d.tones.Secondary) })
}

// title is edited where it stands. Return keeps it, and so does leaving it;
// Escape goes back.
func (v *view) title() {
	st := v.st
	size := float32(kit.FontDisplay)
	if v.compact {
		size = kit.FontTitle
	}
	live.Sync(func() {
		if !st.titling {
			st.title = v.t().Title
		}
	})
	keep := func() {
		next, was := strings.Join(strings.Fields(st.title), " "), v.t().Title
		if st.titling = false; next != "" && next != was {
			v.ctl.edit(v.tx, []string{v.a.IssueID}, agentproto.IssueEdit{Title: &next})
		}
	}
	live.From(v.fixed, func(fixed bool) {
		if fixed {
			ui.Box().Key("title-text").Style(wide, s.Padding(0, 10), stays).Children(func() {
				v.text(live.Of(func() string { return v.t().Title }), size, kit.WeightStrong, v.p.Text).Style(s.LineHeight(1.3)).Selectable()
			})
			return
		}
		field := ui.TextAreaBase(live.Field(func() *string { return &st.title })).Lines(1, 6)
		field.OnTextKey(func(k ui.TextKey) bool {
			switch {
			case k.Key == ui.KeyEnter:
				keep()
			case k.Key == ui.KeyEscape && k.Mods == 0:
				st.titling, st.title = false, v.t().Title
			default:
				return false
			}
			st.rest.Focus()
			return true
		})
		field.Key("title").Style(wide, s.Padding(0, 10), s.FontSize(size), s.FontWeight(s.Weight(kit.WeightStrong)), s.LineHeight(1.3), s.TextColor(v.p.Text), stays).
			Label(v.tx.IssueTitle()).FocusRing(false).OnFocus(func(in bool) {
			if in {
				st.titling = true
			} else if st.titling {
				keep()
			}
		})
	})
}

// proposals are the changes to the title or the description that agents
// suggest. Only the user makes them.
func (v *view) proposals() {
	st := v.st
	live.Each(func() []agentproto.IssueProposal {
		whole := v.whole()
		if whole == nil {
			return nil
		}
		return slices.DeleteFunc(slices.Clone(whole.Proposals), func(pr agentproto.IssueProposal) bool { return st.editing && st.proposal == pr.ID })
	}, func(pr agentproto.IssueProposal) string { return pr.ID }, func(id string, now func() agentproto.IssueProposal) { v.proposal(live.Read(now)) })
}

func (v *view) proposal(pr agentproto.IssueProposal) {
	p, tx := v.p, v.tx
	answer := func(a agentproto.IssueProposal) {
		a.ID = pr.ID
		v.do(agentproto.IssueRecord{Kind: agentproto.IssueRecordProposal, Proposal: &a})
	}
	ui.Column().Key("proposal").Style(wide, s.Margin(14, 0, 0, 0), s.Padding(10, 12, 10, 12), s.Radius(10), s.Gap(8), stays,
		s.Background(p.Accent.Alpha(.05)), s.BorderWidth(.5), s.BorderColor(p.Accent.Alpha(.3))).Children(func() {
		ui.Row().Style(wide, s.Gap(7), middle).Children(func() {
			v.author(pr.By)
			v.line(live.Of(func() string { return tx.IssueProposes(v.authorName(pr.By)) }), kit.FontLabel, kit.WeightMedium, v.tones.Secondary).Style(s.MinWidth(0))
		})
		if pr.Title != nil {
			v.text(*pr.Title, kit.FontReading, kit.WeightStrong, p.Text).Style(s.LineHeight(1.4))
		}
		if pr.Description != nil {
			v.ctl.host.RenderMarkdown(MarkdownOpts{Key: v.a.Place + "/" + v.a.IssueID + "/" + pr.ID, Source: live.Just(kit.KeepLines(*pr.Description, nil)), FontSize: kit.FontBody, Tone: p.Text})
		}
		if pr.Why != "" {
			v.text(pr.Why, kit.FontLabel, kit.WeightRegular, v.tones.Tertiary).Style(s.LineHeight(1.5))
		}
		if pr.Outdated {
			v.text(tx.IssueProposalOld(), kit.FontLabel, kit.WeightRegular, p.Warning).Style(s.LineHeight(1.5))
		}
		live.Show(func() bool { return !v.fixed() }, func() {
			ui.Row().Style(wide, s.Gap(6), s.Justify(s.End), middle).Children(func() {
				v.word("no", tx.IssueReject()).OnClick(func() { answer(agentproto.IssueProposal{Action: agentproto.ProposalReject}) })
				if pr.Description != nil {
					v.word("edit", tx.IssueEditFirst()).OnClick(func() { v.st.edit(*pr.Description, v.whole().Description, pr.ID) })
				}
				v.solid("yes", tx.IssueAccept(), 26, kit.FontLabel, false).OnClick(func() {
					yes := agentproto.IssueProposal{Action: agentproto.ProposalAccept}
					if pr.Outdated {
						// The user saw that the text changed since and wants this one.
						yes.Title, yes.Description = pr.Title, pr.Description
					}
					answer(yes)
				})
			})
		})
	})
}

// ---- properties ----

// prop is a line of the properties: a click on it opens what it can be.
func (v *view) prop(key, label string, open func(), body func()) ui.Element {
	row := ui.ButtonBase().Key(key).Style(wide, s.MinHeight(32), s.Padding(0, 10), s.Radius(8), s.Gap(8), s.Justify(s.Start), middle, stays).KeepFocus().FocusRing(false).Label(label)
	if open == nil {
		row.TabStop(false).Style(s.Cursor(s.CursorDefault))
	} else {
		over := s.Background(v.p.Text.Alpha(.05))
		row.Style(lit(over), kit.Holds(func() bool { return v.ctl.menuOpen(v.menuKey(key)) }, over)).OnClick(open)
	}
	return row.Children(func() {
		ui.Box().Style(s.Width(v.propW()), stays).Children(func() { v.line(label, kit.FontLabel, kit.WeightRegular, v.tones.Tertiary) })
		body()
	})
}

// propW is the room for the names of the properties, by the longest of them.
func (v *view) propW() float32 {
	n := 0
	for _, name := range []string{v.tx.IssueState(), v.tx.IssueNow(), v.tx.IssueStage(), v.tx.IssuePriority(), v.tx.IssueLabels(), v.tx.IssueProject(), v.tx.IssueDevice(), v.tx.IssueCreated(), v.tx.IssueUpdated()} {
		w := 0
		for _, r := range name {
			if w += 7; r > 0x2e80 {
				w += 6
			}
		}
		n = max(n, w)
	}
	return float32(n) + 4
}

func (v *view) menuKey(prop string) string { return v.a.Place + ":" + prop + ":" + v.a.IssueID }

// opens is what a press on a property does, nil where nothing can be changed.
func (v *view) opens(prop string, fixed bool) func() {
	if fixed {
		return nil
	}
	return func() { v.ctl.openMenu(v.menuKey(prop)) }
}

// moves opens the dialog that gives the task another home.
func (v *view) moves(fixed bool) func() {
	if fixed {
		return nil
	}
	return func() { v.ctl.askMove(v.a.IssueID) }
}

// stateLook is whether a task is open, and what it does or how it ended.
type stateLook struct {
	act, word string
	over      bool
}

func (v *view) stateLook() stateLook {
	t := v.t()
	out := stateLook{act: t.act, word: v.tx.IssueIsOpen(), over: t.over()}
	switch {
	case t.act == actGone:
		out.word = v.tx.IssuesRecentlyDeleted()
	case t.State == agentproto.IssueClosedState:
		out.word = endingLabel(v.tx, t.ClosedAs)
	}
	return out
}

// propLook is a property with a mark of its own.
type propLook struct {
	ring  ring
	value string
}

func (v *view) stageLook() propLook {
	t := v.t()
	return propLook{ring{stageMarkOf(t.Stage, v.ctl.stagesOf(t.Project)), t.act}, stageLabel(v.tx, t.Stage)}
}

func (v *view) projectName() string {
	if pr := v.t().Project; pr != nil {
		return cmp.Or(pr.Name, pr.ID)
	}
	return ""
}

func (v *view) priority() string { return v.t().Priority }

func (v *view) homeName() string { return v.ctl.host.DeviceLabel(v.t().Home) }

// The pickers hang the menus of the properties on what shows them.
func (v *view) statePicker(el ui.Element) {
	key := v.menuKey("state")
	v.picker(el, picker{key: key, title: v.tx.IssueState(), width: 200, items: func(string) []item {
		return v.closeItems([]string{v.a.IssueID}, v.menuKey("dup"))
	}})
	v.picker(el, v.duplicatePicker(v.menuKey("dup"), v.a.IssueID))
}

func (v *view) ids() []string { return []string{v.a.IssueID} }

func (v *view) stagePick(el ui.Element) {
	v.picker(el, v.stagePicker(v.menuKey("stage"), v.ids))
}

func (v *view) priorityPick(el ui.Element) {
	v.picker(el, v.priorityPicker(v.menuKey("priority"), v.ids))
}

func (v *view) labelPick(el ui.Element) {
	v.picker(el, v.labelPicker(v.menuKey("labels"), v.ids))
}

func (v *view) projectPick(el ui.Element) {
	v.picker(el, picker{key: v.menuKey("project"), title: v.tx.IssueProject(), width: 260, field: v.tx.IssueProjectHint(), items: func(find string) []item {
		return v.projectItems(find, v.t().Project, func(pr *agentproto.IssueProject) {
			if pr == nil {
				pr = &agentproto.IssueProject{}
			}
			v.ctl.edit(v.tx, v.ids(), agentproto.IssueEdit{Project: pr})
		})
	}})
}

func (v *view) whyNow() string {
	if t := v.t(); !t.over() {
		return v.ctl.standing(v.tx, t)
	}
	return ""
}

// card shows the properties beside the task.
func (v *view) card(x func() float32, y float32) {
	tx := v.tx
	val := func(value string) {
		v.line(value, kit.FontLabel, kit.WeightMedium, v.p.Text).Style(s.MinWidth(0))
	}
	none := func(word string) { v.line(word, kit.FontLabel, kit.WeightRegular, v.tones.Tertiary) }
	box := func(mark func()) { ui.Box().Style(square(16)).Children(mark) }
	ui.Column().Key("issue-card").Style(s.Position(s.Absolute), s.Left(x), s.Top(y), s.Width(pageCard), s.Radius(16), s.Overflow(s.Clip),
		s.Background(v.surf.PopoverBg), s.BorderWidth(1), s.BorderColor(v.surf.PopoverBorder), s.Shadow(s.BoxShadow{Y: 6, Blur: 18, Color: s.RGBA(0, 0, 0, .08)})).Children(func() {
		live.From(v.fixed, func(fixed bool) {
			ui.Column().Style(wide, s.Padding(8, 8, 10, 8), s.Gap(1), stays).Children(func() {
				ui.Row().Style(wide, s.Height(28), s.Padding(0, 10), middle, stays).Children(func() {
					v.line(tx.IssueProperties(), kit.FontCaption, kit.WeightMedium, v.tones.Secondary)
				})
				v.statePicker(v.prop("state", tx.IssueState(), v.opens("state", fixed), func() {
					live.From(v.stateLook, func(now stateLook) {
						if now.over {
							v.actMark(now.act)
						} else {
							box(func() { kit.RenderStatusDot(7, v.p.Success) })
						}
						val(now.word)
					})
				}))
				live.Show(func() bool { return !v.t().over() }, func() {
					v.prop("now", tx.IssueNow(), nil, func() {
						live.From(func() string { return v.t().act }, func(act string) {
							v.actMark(act)
							val(activityLabel(tx, act))
						})
					}).Tooltip(live.Of(v.whyNow))
				})
				v.stagePick(v.prop("stage", tx.IssueStage(), v.opens("stage", fixed), func() {
					live.From(v.stageLook, func(now propLook) {
						now.ring.draw(16, v.tone(now.ring.act))
						val(now.value)
					})
				}))
				v.priorityPick(v.prop("priority", tx.IssuePriority(), v.opens("priority", fixed), func() {
					live.From(v.priority, func(now string) {
						box(func() { v.bars(now) })
						val(priorityLabel(tx, now))
					})
				}))
				labels := v.prop("labels", tx.IssueLabels(), v.opens("labels", fixed), func() {
					live.From(func() []string { return v.t().Labels }, func(all []string) {
						if len(all) == 0 {
							none(tx.IssueNoLabel())
							return
						}
						ui.Row().Style(takesRest, s.Gap(5), s.Wrap(true)).Children(func() {
							for _, l := range all {
								v.tag(l)
							}
						})
					})
				})
				labels.Style(s.When(live.Of(func() bool { return len(v.t().Labels) > 1 }), s.Padding(6, 10)))
				v.labelPick(labels)
				v.projectPick(v.prop("project", tx.IssueProject(), v.opens("project", fixed), func() {
					live.From(v.projectName, func(name string) {
						if name == "" {
							none(tx.IssuesNoProject())
							return
						}
						box(func() { v.monogram(name, 14) })
						val(name)
					})
				}))
				v.prop("device", tx.IssueDevice(), v.moves(fixed), func() {
					box(func() { computerIcon.StandardView(v.tones.Secondary) })
					live.From(v.homeName, val)
				})
			})
		})
		ui.Box().Style(wide, s.Height(.5), s.Background(v.surf.PopoverBorder.Alpha(.6)), stays)
		ui.Column().Style(wide, s.Padding(6, 8, 8, 8), s.Gap(1), stays).Children(func() {
			when := func(at func() int64) {
				v.line(live.Of(func() string { return v.ctl.ago(tx, at()) }), kit.FontLabel, kit.WeightRegular, v.tones.Secondary)
			}
			v.prop("created", tx.IssueCreated(), nil, func() { when(func() int64 { return v.t().CreatedAtMs }) })
			v.prop("updated", tx.IssueUpdated(), nil, func() { when(func() int64 { return v.t().UpdatedAtMs }) })
		})
	})
}

// tag is a label.
func (d *pen) tag(label string) ui.Element {
	return ui.Box().Style(s.Height(20), s.Padding(0, 7), s.Radius(6), centre, stays, s.Background(d.p.Text.Alpha(.065))).Children(func() {
		d.line(label, kit.FontCaption, kit.WeightMedium, d.p.Text).Style(s.MaxWidth(150))
	})
}

// chips are the properties under the title, where there is no room beside it.
func (v *view) chips() {
	tx := v.tx
	h, font := float32(22), kit.FontCaption
	if v.phone {
		h, font = 28, kit.FontLabel
	}
	word := func(value string) {
		v.line(value, font, kit.WeightMedium, v.tones.Secondary).Style(s.MaxWidth(200))
	}
	live.From(v.fixed, func(fixed bool) {
		put := func(key, label string, open func(), body func()) ui.Element {
			b := v.chip(key, h, label, body)
			if open != nil {
				b.OnClick(open)
			}
			return b
		}
		ui.Row().Style(wide, s.Margin(10, 0, 4, 0), s.Padding(0, 10), s.Gap(6), s.Wrap(true), middle, stays).Children(func() {
			v.statePicker(put("state", tx.IssueState(), v.opens("state", fixed), func() {
				live.From(v.stateLook, func(now stateLook) {
					if now.over {
						v.actMark(now.act)
						word(now.word)
						return
					}
					kit.RenderStatusDot(6, v.tone(now.act))
					word(activityLabel(tx, now.act))
				})
			}).Tooltip(live.Of(v.whyNow)))
			v.stagePick(put("stage", tx.IssueStage(), v.opens("stage", fixed), func() {
				live.From(v.stageLook, func(now propLook) {
					now.ring.draw(markSide, v.tone(now.ring.act))
					word(now.value)
				})
			}))
			v.priorityPick(put("priority", tx.IssuePriority(), v.opens("priority", fixed), func() {
				live.From(v.priority, func(now string) {
					v.bars(now)
					if now == "" {
						word(tx.IssuePriority())
						return
					}
					word(priorityLabel(tx, now))
				})
			}))
			v.projectPick(put("project", tx.IssueProject(), v.opens("project", fixed), func() {
				live.From(v.projectName, func(name string) {
					if name == "" {
						word(tx.IssuesNoProject())
						return
					}
					v.monogram(name, 13)
					word(name)
				})
			}))
			v.labelPick(put("labels", tx.IssueLabels(), v.opens("labels", fixed), func() {
				labelIcon.DrawView(11, v.tones.Secondary, sfsymbols.Medium, true).Style(stays)
				live.From(func() string { return cmp.Or(strings.Join(v.t().Labels, tx.IssueListComma()), tx.IssueLabels()) }, word)
			}))
			put("device", tx.IssueDevice(), v.moves(fixed), func() {
				computerIcon.DrawView(12, v.tones.Secondary, sfsymbols.Medium, true).Style(stays)
				live.From(v.homeName, word)
			})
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
func (v *view) author(by agentproto.IssueAuthor) {
	ui.Box().Style(square(16)).Children(func() {
		switch {
		case by.Kind == agentproto.IssueByPerson:
			v.user(16)
		case by.Kind == agentproto.IssueByBot && by.Agent == "":
			kit.MobileBotsIcon.DrawView(13, v.tones.Secondary, sfsymbols.Medium, true)
		case by.IsAgent():
			v.engine(by.Agent, 12)
		case by.Kind == agentproto.IssueByKong && by.ID != "":
			kit.WorkflowIcon.DrawView(13, v.tones.Secondary, sfsymbols.Medium, true)
		default:
			kit.TaskIcon.DrawView(12, v.tones.Tertiary, sfsymbols.Medium, true)
		}
	})
}

// user is the user's own picture.
func (d *pen) user(side float32) {
	live.From(d.ctl.host.UserPicture, func(u kit.UserPicture) { kit.RenderUserPicture(u, side) })
}

// session finds the chat a link names.
func (ctl *Controller) session(l agentproto.ResourceLink) (agentproto.Session, bool) {
	return ctl.host.Chat(l.Device, l.ID)
}

// links lists what the task links as it is now, those that fit.
func (v *view) links(fits func(agentproto.ResourceLink) bool) []agentproto.ResourceLink {
	all := v.t().Links
	if whole := v.whole(); whole != nil {
		// These say why as well.
		all = whole.Links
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
		return v.ctl.ownRun(v.a.IssueID, l.ID)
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
