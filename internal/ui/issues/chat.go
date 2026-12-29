package issues

import (
	"cmp"
	"slices"
	"strings"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// ChatArgs describe a chat whose tasks are drawn beside it: W is the room of its
// pane, and H the height of the chip.
type ChatArgs struct {
	Args
	// Place tells the surfaces that show the same chat apart.
	Place string
	// Session is the chat. A new one has no ID yet; Block is its pane then, and
	// Draft the task it will work on.
	Session agentproto.Session
	Block   string
	Draft   *agentproto.IssueRef
	// Project is where the chat works, nil for nowhere.
	Project *agentproto.IssueProject
	// Head is over the tasks in the details of a hive, which has tasks of its
	// own, "" for the usual word.
	Head string
}

func (a *ChatArgs) begun() bool { return a.Session.ID != "" }

// chatTask is a task that a chat has to do with.
type chatTask struct {
	ref agentproto.IssueRef
	// t is nil while nobody here knows the task, and link is how it links the
	// chat.
	t    *task
	link *agentproto.ResourceLink
	// now says that the chat works on it.
	now bool
}

func (ct chatTask) worksOn() bool {
	return ct.now || ct.link != nil && ct.link.Relation == agentproto.RelationWorksOn
}

func (ct chatTask) rank() int {
	switch {
	case ct.now:
		return 0
	case ct.worksOn():
		return 1
	}
	return 2
}

// chatTasks lists the tasks of a chat: the one it works on, then those it worked
// on before, the last first, and then the ones that only mention it.
func (d *pen) chatTasks(a *ChatArgs) []chatTask {
	ctl := d.ctl
	ctl.tasks(d.tx)
	now := a.Draft
	if a.begun() {
		if now = nil; a.Session.Issue != nil {
			now = &a.Session.Issue.IssueRef
		}
	}
	var out []chatTask
	if now != nil {
		out = append(out, chatTask{ref: *now, t: ctl.look.byID[now.ID], now: true})
	}
	if !a.begun() {
		return out
	}
	chat := ctl.host.ChatLink(a.Session)
	for _, e := range ctl.issues().Linking(chat.Resource) {
		t := ctl.look.byID[e.ID]
		if t == nil || t.act == actGone {
			continue
		}
		i := slices.IndexFunc(e.Links, func(l agentproto.ResourceLink) bool { return l.Key() == chat.Key() })
		if i < 0 {
			continue
		}
		if now != nil && now.Is(e.Ref()) {
			out[0].link = &e.Links[i]
			continue
		}
		out = append(out, chatTask{ref: e.Ref(), t: t, link: &e.Links[i]})
	}
	slices.SortStableFunc(out, func(x, y chatTask) int {
		return cmp.Or(x.rank()-y.rank(), cmp.Compare(leftMs(y.link), leftMs(x.link)))
	})
	return out
}

// loose says that a chat changed files and has no task to show for it.
func (ctl *Controller) loose(sess agentproto.Session) bool {
	if !sess.ChangedFiles || sess.Issue != nil || !sess.MayWorkOnIssue() {
		return false
	}
	chat := ctl.host.ChatLink(sess)
	return !slices.ContainsFunc(ctl.issues().Linking(chat.Resource), func(e *entry) bool {
		return slices.ContainsFunc(e.Links, func(l agentproto.ResourceLink) bool {
			return l.Key() == chat.Key() && l.Relation == agentproto.RelationWorksOn
		})
	})
}

// leftMs is when a chat stopped working on a task.
func leftMs(l *agentproto.ResourceLink) int64 {
	if l == nil || len(l.Spans) == 0 {
		return 0
	}
	return l.Spans[len(l.Spans)-1].ToMs
}

// refName names a task by what a chat knows of it.
func (d *pen) refName(ct chatTask) string {
	switch {
	case ct.t != nil:
		return d.ctl.name(ct.t.IssueEntry)
	case ct.ref.Number > 0:
		return d.ctl.nameOf(ct.ref.Number, ct.ref.Device)
	}
	return d.tx.IssueKindTask()
}

func (d *pen) refTitle(ct chatTask) string {
	switch {
	case ct.t != nil:
		return ct.t.Title
	case ct.ref.Title != "":
		return ct.ref.Title
	}
	return d.refName(ct)
}

// Widths of a pane below which the chip next to a chat's title leaves out the
// number of its other tasks, or is not there at all. The chat's details have it
// then.
const (
	chipMore = float32(420)
	chipHas  = float32(360)
	chipNone = float32(440)
)

// RenderChip draws the chip next to a chat's title: the task it works on, or
// that it has none.
func (ctl *Controller) RenderChip(c *ui.Context, a ChatArgs) {
	d := ctl.pen(c, a.Theme, a.Palette, a.Tx)
	all := d.chatTasks(&a)
	has := len(all) > 0 && all[0].now
	if a.W > 0 && (a.W < chipHas || !has && a.W < chipNone) {
		return
	}
	loose := !has && a.begun() && ctl.loose(a.Session)
	pick, menu := "chip:"+a.Place, "chip-menu:"+a.Place
	label := d.tx.IssueNone()
	if has {
		label = d.refName(all[0])
	}
	chip := ui.ButtonBase(c.Key("issue-chip-"+a.Place)).Height(a.H).MaxWidth(220).Padding(0, 7).Radius(6).Gap(5).AlignItems(ui.Center).Shrink(0).
		Label(label).FocusRing(false)
	hot := chip.Pressed() || kit.TouchHover(c, chip) || ctl.menu(pick).open || ctl.menu(menu).open
	tone := d.tones.Secondary
	switch {
	case has:
		chip.Background(d.p.Text.Alpha(.055)).Tooltip(d.refTitle(all[0]))
		if hot {
			chip.Background(d.p.Text.Alpha(.09))
		}
	default:
		tone = d.tones.Tertiary
		hint := d.tx.IssueNoneHint()
		if loose {
			hint = d.tx.IssueLooseHint()
		}
		chip.Border(1, d.p.Text.Alpha(.11)).Tooltip(hint)
		if hot {
			chip.Background(d.p.Text.Alpha(.05))
			tone = d.tones.Secondary
		}
	}
	kit.ApplyTouchPressScale(c, chip, .97, d.still)
	others := 0
	for _, ct := range all {
		if !ct.now && ct.worksOn() {
			others++
		}
	}
	chip.Children(func() {
		kit.TaskIcon.DrawView(c, 12, tone, sfsymbols.Medium, true).Shrink(0)
		d.line(c, label, kit.FontLabel, kit.WeightMedium, tone).FontFeatures("tnum").Shrink(1).MinWidth(0)
		if loose {
			ui.Box(c.Key("loose")).Size(5, 5).Radius(2.5).Shrink(0).Background(d.p.Warning)
		}
		if has && others > 0 && (a.W <= 0 || a.W >= chipMore) {
			ui.Box(c.Key("more")).Height(15).MinWidth(15).Padding(0, 5).Radius(7.5).Center().Shrink(0).Background(d.p.Text.Alpha(.08)).Children(func() {
				d.line(c, "+"+itoa(int64(others)), kit.FontMicro, kit.WeightMedium, tone).FontFeatures("tnum")
			})
		}
	})
	if has && a.begun() {
		chip.OnClick(func() { ctl.host.OpenBeside(a.Session.ID, all[0].ref.ID) })
		d.hangMenu(c, chip, menu, label, 236, func() []item { return d.chatTaskMenu(&a, all[0], pick) })
	} else {
		chip.Role(ui.RolePopUpButton).OnClick(func() { ctl.openMenu(pick) })
	}
	d.picker(c, chip, d.chatTaskPicker(c, pick, a))
}

// chatTaskMenu is what can be done about a task of a chat. pick names the picker
// of the chat's task.
func (d *pen) chatTaskMenu(a *ChatArgs, ct chatTask, pick string) []item {
	ctl, tx := d.ctl, d.tx
	out := []item{{label: tx.IssueOpen(), do: func() { ctl.host.OpenBeside(a.Session.ID, ct.ref.ID) }}}
	if ct.now {
		out = append(out,
			item{label: tx.IssueTakeOther(), do: func() { ctl.openMenu(pick) }},
			item{label: tx.IssueLinkAutomatically(), do: func() { ctl.linkAutomatically(a.Session.ID) }},
			item{line: true},
			item{label: tx.IssueTakeOff(), do: func() {
				ctl.issues().Unbind(a.Session.ID, false, func(err error) { ctl.fail(tx, err) })
			}},
		)
	} else {
		out = append(out, item{line: true})
	}
	return append(out, item{label: tx.IssueUnlink(), danger: true, do: func() {
		if ct.now {
			ctl.issues().Unbind(a.Session.ID, true, func(err error) { ctl.fail(tx, err) })
		} else {
			ctl.unlink(tx, ct.ref.ID, *ct.link)
		}
	}})
}

// sameProject reports whether a task belongs to a project of the app. A project
// here does not say its repository, but the tasks of it do.
func (ctl *Controller) sameProject(tx locales.Messages, p *agentproto.IssueProject) func(*task) bool {
	if p == nil {
		return func(*task) bool { return false }
	}
	own := *p
	for _, t := range ctl.tasks(tx) {
		if own.Repo == "" && t.Project != nil && t.Project.SameAs(&own) {
			own.Repo = t.Project.Repo
		}
	}
	return func(t *task) bool { return t.Project != nil && t.Project.SameAs(&own) }
}

// chatTaskPicker chooses the task of a chat: one there is, a new one, or what
// Kong finds.
func (d *pen) chatTaskPicker(c *ui.Context, key string, a ChatArgs) picker {
	ctl, tx := d.ctl, d.tx
	now := a.Draft
	if a.Session.Issue != nil {
		now = &a.Session.Issue.IssueRef
	}
	write := func(title string) { ctl.newForChat(&a, title) }
	return picker{
		key: key, title: tx.IssueTakeUp(), width: 372, field: tx.IssueTakeUpHint(), enter: write,
		items: func(find string) []item {
			mine := func(t *task) bool { return now != nil && now.ID == t.ID }
			take := func(t *task) { ctl.takeUp(tx, &a, t.Ref()) }
			var out, found []item
			if find == "" {
				in := ctl.sameProject(tx, a.Project)
				if found = d.taskItems(c, "", 7, func(t *task) bool { return mine(t) || !in(t) }, take); len(found) > 0 {
					out = append(out, item{head: tx.IssuesOfProject(a.Project.Name)})
				} else if found = d.taskItems(c, "", 7, mine, take); len(found) > 0 {
					out = append(out, item{head: tx.IssuesRecent()})
				}
			} else {
				found = d.taskItems(c, find, 7, mine, take)
			}
			if out = append(out, found...); len(out) > 0 {
				out = append(out, item{line: true})
			}
			label := tx.IssuesNew()
			if find != "" {
				label = tx.IssueNewNamed(find)
			}
			out = append(out, item{mark: func() { kit.NewTabIcon.StandardView(c, d.tones.Secondary) }, label: label, do: func() { write(find) }})
			if a.begun() && a.Session.MessageCount > 0 {
				out = append(out, item{
					mark:  func() { kit.AgentSparkIcon.DrawView(c, 13, d.p.Accent, sfsymbols.Medium, true) },
					label: tx.IssueLinkAutomatically(), hint: tx.IssueAutomaticHint(), do: func() { ctl.linkAutomatically(a.Session.ID) },
				})
			}
			if !a.begun() && now != nil {
				out = append(out, item{mark: func() { crossIcon.StandardView(c, d.tones.Secondary) }, label: tx.IssueNone(), do: func() {
					ctl.host.SetDraftTask(a.Block, nil)
				}})
			}
			return out
		},
	}
}

// Offer is a task that a word can mean.
type Offer struct {
	ID, Name, Title string
	// Standing is its stage, or how it ended, "" when there is nothing to say.
	Standing string
	// ByNumber says that the word is its number, and not a part of its title.
	ByNumber bool
}

// Called lists the tasks that a word can mean: those with that number, or else
// the open ones whose title holds it, which without a word is every one. Those
// of project come first, and then the last changed.
func (ctl *Controller) Called(tx locales.Messages, word string, project *agentproto.IssueProject, limit int) []Offer {
	word = strings.ToLower(strings.TrimSpace(word))
	number := strings.TrimPrefix(word, "t-")
	if number == "" {
		word = "" // the name of a task begun
	}
	numbered := number != "" && strings.Trim(number, "0123456789") == ""
	var found []*task
	for _, t := range ctl.tasks(tx) {
		switch {
		case t.act == actGone:
		case numbered && strings.HasPrefix(itoa(t.Number), number),
			!numbered && !t.over() && strings.Contains(strings.ToLower(t.Title), word):
			found = append(found, t)
		}
	}
	if own := ctl.sameProject(tx, project); project != nil {
		here := slices.DeleteFunc(slices.Clone(found), func(t *task) bool { return !own(t) })
		found = append(here, slices.DeleteFunc(found, own)...)
	}
	if numbered {
		slices.SortStableFunc(found, func(a, b *task) int { return cmp.Compare(a.Number, b.Number) })
	}
	var out []Offer
	for _, t := range found[:min(len(found), limit)] {
		out = append(out, ctl.offer(tx, t, numbered))
	}
	return out
}

// Found lists the tasks that a search finds, with their words, notes and
// comments searched on every computer, the open ones first.
func (ctl *Controller) Found(tx locales.Messages, search string, limit int) []Offer {
	found, _ := ctl.issues().Search(search)
	var all []*task
	for _, t := range ctl.tasks(tx) {
		if _, hit := found[t.ID]; hit && t.act != actGone {
			all = append(all, t)
		}
	}
	slices.SortStableFunc(all, func(a, b *task) int {
		if a.over() != b.over() {
			if a.over() {
				return 1
			}
			return -1
		}
		return cmp.Compare(b.movedMs, a.movedMs)
	})
	var out []Offer
	for _, t := range all[:min(len(all), limit)] {
		out = append(out, ctl.offer(tx, t, false))
	}
	return out
}

// Rev changes with the tasks and with what a search found.
func (ctl *Controller) Rev() uint64 { return ctl.issues().Rev() }

func (ctl *Controller) offer(tx locales.Messages, t *task, byNumber bool) Offer {
	o := Offer{ID: t.ID, Name: ctl.name(t.IssueEntry), Title: t.Title, ByNumber: byNumber}
	switch {
	case t.over():
		o.Standing = endingLabel(tx, t.act)
	case t.Stage != "":
		o.Standing = stageLabel(tx, t.Stage)
	}
	return o
}

// Named finds the task that a text is the full name of: T-128 · dev-remote. A
// name that two tasks have is nobody's.
func (ctl *Controller) Named(text string) (agentproto.IssueRef, bool) {
	number, device, ok := agentproto.ParseTaskName(text)
	if !ok {
		return agentproto.IssueRef{}, false
	}
	var found []agentproto.IssueRef
	for _, e := range ctl.issues().All() {
		if e.Number == number && e.DeletedAtMs == 0 && strings.EqualFold(ctl.host.DeviceLabel(e.Home), device) {
			found = append(found, e.Ref())
		}
	}
	if len(found) != 1 {
		return agentproto.IssueRef{}, false
	}
	return found[0], true
}

// Known is a task as a link to it shows it. One that was deleted is none.
func (ctl *Controller) Known(tx locales.Messages, issueID string) (Offer, bool) {
	e, ok := ctl.issues().Get(issueID)
	if !ok || e.DeletedAtMs != 0 {
		return Offer{}, false
	}
	ctl.tasks(tx)
	if t := ctl.look.byID[issueID]; t != nil {
		return ctl.offer(tx, t, false), true
	}
	return ctl.offer(tx, ctl.task(e), false), true
}

// takeUp has a chat work on a task from now on.
func (ctl *Controller) takeUp(tx locales.Messages, a *ChatArgs, ref agentproto.IssueRef) {
	if a.begun() {
		ctl.workOn(tx, a.Session.ID, ref)
		return
	}
	ctl.host.SetDraftTask(a.Block, &ref)
}

// newForChat writes down a task that a chat will work on. The computer of the
// chat keeps it at first.
func (ctl *Controller) newForChat(a *ChatArgs, title string) {
	open := agentproto.IssueOpen{Title: title, Project: a.Project}
	switch {
	case a.begun():
		ctl.writeDown(open, ctl.host.ChatLink(a.Session).Device, a.Session.ID, "")
	case a.Project != nil:
		ctl.writeDown(open, a.Project.Device, "", a.Block)
	default:
		ctl.writeDown(open, "", "", a.Block)
	}
}

// RenderDialogs draws the dialogs about tasks over the app: they open from the
// Tasks page and from a chat.
func (ctl *Controller) RenderDialogs(c *ui.Context, a Args) {
	d := ctl.pen(c, a.Theme, a.Palette, a.Tx)
	d.makeDialog(c)
	d.moveDialog(c)
	d.alongDialog(c)
	d.stagesDialog(c)
}

// RenderChatTasks draws the part of a chat's details about its tasks.
func (ctl *Controller) RenderChatTasks(c *ui.Context, a ChatArgs) {
	d := ctl.pen(c, a.Theme, a.Palette, a.Tx)
	tx, all := d.tx, d.chatTasks(&a)
	pick := "details:" + a.Place
	ui.Row(c.Key("issue-details-head")).FillWidth().Padding(2, 6, 2, 8).AlignItems(ui.Center).Children(func() {
		if a.Head != "" {
			d.line(c, a.Head, kit.FontLabel, kit.WeightStrong, d.p.Muted).Grow(1)
		} else {
			d.line(c, tx.IssuesTitle(), kit.FontCaption, kit.WeightStrong, d.tones.Tertiary).Grow(1)
		}
		add := d.iconButton(c, "add", kit.NewTabIcon, 22, 0, tx.IssueTakeUp(), d.tones.Secondary)
		add.OnClick(func() { ctl.openMenu(pick) })
		o := d.chatTaskPicker(c, pick, a)
		o.end = true
		d.picker(c, add, o)
	})
	for _, ct := range all {
		d.chatTaskRow(c, &a, ct, len(all) == 1, pick)
	}
}

func (d *pen) chatTaskRow(c *ui.Context, a *ChatArgs, ct chatTask, alone bool, pick string) {
	p, tx := d.p, d.tx
	title := d.refTitle(ct)
	menu := "details-menu:" + a.Place + ":" + ct.ref.ID
	row := ui.ButtonBase(c.Key("issue-details-"+ct.ref.ID)).FillWidth().MinHeight(d.reach(42)).Padding(4, 8).Radius(8).Gap(9).
		Justify(ui.Start).AlignItems(ui.Center).Label(title).FocusRing(false)
	if row.Pressed() || kit.TouchHover(c, row) || d.ctl.menu(menu).open {
		row.Background(d.surf.RowHover)
	}
	row.Children(func() {
		if ct.t != nil {
			d.ring(c, "ring", ct.t, 16)
		} else {
			kit.TaskIcon.StandardView(c, d.tones.Secondary).Shrink(0)
		}
		ui.Column(c.Key("words")).Grow(1).Shrink(1).MinWidth(0).Gap(1).Children(func() {
			d.line(c, title, kit.FontBody, kit.WeightMedium, p.Text)
			if name := d.refName(ct); name != title {
				d.line(c, name, kit.FontCaption, kit.WeightRegular, d.tones.Tertiary).FontFeatures("tnum")
			}
		})
		switch {
		case alone && ct.now && ct.t != nil && ct.t.Stage != "":
			d.tag(c, "stage", stageLabel(tx, ct.t.Stage))
		case alone && ct.now:
		case ct.now:
			d.line(c, tx.IssueWorksNow(), kit.FontCaption, kit.WeightMedium, p.Accent).Shrink(0)
		case ct.worksOn() && leftMs(ct.link) > 0:
			at := kit.ChatListTime(tx, leftMs(ct.link), d.now)
			d.line(c, closeUp(tx.IssueUntil(at), at), kit.FontCaption, kit.WeightRegular, d.tones.Tertiary).Shrink(0)
		case !ct.worksOn():
			d.line(c, relationLabel(tx, ct.link.Relation), kit.FontCaption, kit.WeightRegular, d.tones.Tertiary).Shrink(0)
		}
	})
	row.OnClick(func() { d.ctl.host.OpenBeside(a.Session.ID, ct.ref.ID) })
	d.hangMenu(c, row, menu, title, 236, func() []item { return d.chatTaskMenu(a, ct, pick) })
}

// hangMenu hangs a menu on an element: at a right click, or a long press on a
// touch screen.
func (d *pen) hangMenu(c *ui.Context, el ui.Element, key, title string, width float32, items func() []item) {
	if d.touch {
		if el.LongPressed() {
			d.ctl.openMenu(key)
		}
		d.picker(c, el, picker{key: key, title: title, width: width, items: func(string) []item { return items() }})
		return
	}
	m := ui.ContextMenuBase(c, el, &d.ctl.menu(key).open)
	m.Popup(func(panel ui.Element) {
		d.menuPanel(panel, width)
		d.menuItems(c, m, items())
	})
}
