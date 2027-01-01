package issues

import (
	"cmp"
	"slices"
	"strings"

	"github.com/egoist/mygo/plugins/sfsymbols"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// ChatArgs describe a chat whose tasks are drawn beside it: W is the room of its
// pane, and H the height of the chip.
type ChatArgs struct {
	Args
	// Place tells the surfaces that show the same chat apart.
	Place string
	// Block is the pane of a chat that has not begun.
	Block string
	// Head is over the tasks in the details of a hive, which has tasks of its
	// own, "" for the usual word.
	Head string
	// Now tells the chat.
	Now func() Chat
}

// Chat is a chat as its tasks need it.
type Chat struct {
	// Session is empty while the chat has not begun, and Draft the task it will
	// work on then.
	Session agentproto.Session
	Draft   *agentproto.IssueRef
	// Project is where the chat works, nil for nowhere.
	Project *agentproto.IssueProject
}

func (a *Chat) begun() bool { return a.Session.ID != "" }

// task is the one the chat works on, or will, nil for none.
func (a *Chat) task() *agentproto.IssueRef {
	switch {
	case !a.begun():
		return a.Draft
	case a.Session.Issue != nil:
		return &a.Session.Issue.IssueRef
	}
	return nil
}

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
func (d *pen) chatTasks(a Chat) []chatTask {
	ctl := d.ctl
	ctl.tasks(d.tx)
	now := a.task()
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

// chip is what stands next to a chat's title.
type chip struct {
	// task is the one the chat works on, chat its session once it has begun, and
	// loose says that it changed files for no task.
	task, chat string
	loose      bool
	label, tip string
	// others are the tasks it worked on before.
	others int
}

// taskChip tells it, and whether a pane has the room.
func (d *pen) taskChip(a ChatArgs) (chip, bool) {
	chat, w := a.Now(), a.W()
	all := d.chatTasks(chat)
	has := len(all) > 0 && all[0].now
	if w > 0 && (w < chipHas || !has && w < chipNone) {
		return chip{}, false
	}
	at := chip{chat: chat.Session.ID, label: d.tx.IssueNone(), tip: d.tx.IssueNoneHint()}
	if !has {
		if at.loose = chat.begun() && d.ctl.loose(chat.Session); at.loose {
			at.tip = d.tx.IssueLooseHint()
		}
		return at, true
	}
	at.task, at.label, at.tip = all[0].ref.ID, d.refName(all[0]), d.refTitle(all[0])
	if w <= 0 || w >= chipMore {
		for _, ct := range all {
			if !ct.now && ct.worksOn() {
				at.others++
			}
		}
	}
	return at, true
}

// RenderChip draws the chip next to a chat's title: the task it works on, or
// that it has none.
func (ctl *Controller) RenderChip(a ChatArgs) {
	d := ctl.pen(a.Args)
	live.Else(&a.W, 0)
	type shown struct {
		chip
		on bool
	}
	live.From(func() shown { at, on := d.taskChip(a); return shown{at, on} }, func(at shown) {
		if at.on {
			d.chatChip(a, at.chip)
		}
	})
}

func (d *pen) chatChip(a ChatArgs, at chip) {
	ctl, p := d.ctl, d.p
	pick, menu := "chip:"+a.Place, "chip-menu:"+a.Place
	hot := func() bool { return ctl.menuOpen(pick) || ctl.menuOpen(menu) }
	b := ui.ButtonBase().Key("issue-chip-"+a.Place).Style(s.Height(a.H), s.MaxWidth(220), s.Padding(0, 7), s.Radius(6), s.Gap(5), middle, stays).Label(at.label).Tooltip(at.tip).FocusRing(false)
	if at.task != "" {
		b.Style(s.TextColor(d.tones.Secondary), s.Background(p.Text.Alpha(.055)), lit(s.Background(p.Text.Alpha(.09))), kit.Holds(hot, s.Background(p.Text.Alpha(.09))))
	} else {
		b.Style(s.TextColor(d.tones.Tertiary), s.BorderWidth(1), s.BorderColor(p.Text.Alpha(.11)), lit(s.Background(p.Text.Alpha(.05)), s.TextColor(d.tones.Secondary)),
			kit.Holds(hot, s.Background(p.Text.Alpha(.05)), s.TextColor(d.tones.Secondary)))
	}
	kit.ApplyTouchPressScale(b, .97, d.still)
	b.Children(func() {
		kit.TaskIcon.DrawView(12, s.Color{}, sfsymbols.Medium, true).Style(stays)
		d.line(at.label, kit.FontLabel, kit.WeightMedium, s.Color{}).Style(digits, gives)
		if at.loose {
			kit.RenderStatusDot(6, p.Warning).Key("loose")
		}
		if at.others > 0 {
			ui.Box().Style(s.Height(15), s.MinWidth(15), s.Padding(0, 5), s.Radius(7.5), centre, stays, s.Background(p.Text.Alpha(.08))).Children(func() {
				d.line("+"+itoa(int64(at.others)), kit.FontMicro, kit.WeightMedium, s.Color{}).Style(digits)
			})
		}
	})
	if at.task != "" && at.chat != "" {
		b.OnClick(func() { ctl.host.OpenBeside(at.chat, at.task) })
		d.hangMenu(b, menu, at.label, 236, func() []item { return d.chatTaskMenu(a, at.task, pick) })
	} else {
		b.Role(ui.RolePopUpButton).OnClick(func() { ctl.openMenu(pick) })
	}
	d.picker(b, d.chatTaskPicker(pick, a))
}

// chatTaskMenu is what can be done about a task of a chat. pick names the picker
// of the chat's task.
func (d *pen) chatTaskMenu(a ChatArgs, id, pick string) []item {
	ctl, tx, chat := d.ctl, d.tx, a.Now()
	all, session := d.chatTasks(chat), chat.Session.ID
	i := slices.IndexFunc(all, func(ct chatTask) bool { return ct.ref.ID == id })
	if i < 0 {
		return nil
	}
	ct := all[i]
	out := []item{{label: tx.IssueOpen(), do: func() { ctl.host.OpenBeside(session, id) }}}
	if ct.now {
		out = append(out,
			item{label: tx.IssueTakeOther(), do: func() { ctl.openMenu(pick) }},
			item{label: tx.IssueLinkAutomatically(), do: func() { ctl.linkAutomatically(session) }},
			item{line: true},
			item{label: tx.IssueTakeOff(), do: func() {
				ctl.issues().Unbind(session, false, func(err error) { ctl.fail(tx, err) })
			}},
		)
	} else {
		out = append(out, item{line: true})
	}
	return append(out, item{label: tx.IssueUnlink(), danger: true, do: func() {
		if ct.now {
			ctl.issues().Unbind(session, true, func(err error) { ctl.fail(tx, err) })
		} else {
			ctl.unlink(tx, id, *ct.link)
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
func (d *pen) chatTaskPicker(key string, a ChatArgs) picker {
	ctl, tx := d.ctl, d.tx
	write := func(title string) { ctl.newForChat(a, title) }
	return picker{
		key: key, title: tx.IssueTakeUp(), width: 372, field: tx.IssueTakeUpHint(), enter: write,
		items: func(find string) []item {
			chat := a.Now()
			now := chat.task()
			mine := func(t *task) bool { return now != nil && now.ID == t.ID }
			take := func(t *task) { ctl.takeUp(tx, a, t.Ref()) }
			var out, found []item
			if find == "" {
				in := ctl.sameProject(tx, chat.Project)
				if found = d.taskItems("", 7, func(t *task) bool { return mine(t) || !in(t) }, take); len(found) > 0 {
					out = append(out, item{head: tx.IssuesOfProject(chat.Project.Name)})
				} else if found = d.taskItems("", 7, mine, take); len(found) > 0 {
					out = append(out, item{head: tx.IssuesRecent()})
				}
			} else {
				found = d.taskItems(find, 7, mine, take)
			}
			if out = append(out, found...); len(out) > 0 {
				out = append(out, item{line: true})
			}
			label := tx.IssuesNew()
			if find != "" {
				label = tx.IssueNewNamed(find)
			}
			out = append(out, item{mark: func() { kit.NewTabIcon.StandardView(d.tones.Secondary) }, label: label, do: func() { write(find) }})
			if chat.begun() && chat.Session.MessageCount > 0 {
				out = append(out, item{
					mark:  func() { kit.AgentSparkIcon.DrawView(13, d.p.Accent, sfsymbols.Medium, true) },
					label: tx.IssueLinkAutomatically(), hint: tx.IssueAutomaticHint(), do: func() { ctl.linkAutomatically(chat.Session.ID) },
				})
			}
			if !chat.begun() && now != nil {
				out = append(out, item{mark: func() { crossIcon.StandardView(d.tones.Secondary) }, label: tx.IssueNone(), do: func() {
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
func (ctl *Controller) takeUp(tx locales.Messages, a ChatArgs, ref agentproto.IssueRef) {
	if chat := a.Now(); chat.begun() {
		ctl.workOn(tx, chat.Session.ID, ref)
		return
	}
	ctl.host.SetDraftTask(a.Block, &ref)
}

// newForChat writes down a task that a chat will work on. The computer of the
// chat keeps it at first.
func (ctl *Controller) newForChat(a ChatArgs, title string) {
	chat := a.Now()
	open := agentproto.IssueOpen{Title: title, Project: chat.Project}
	switch {
	case chat.begun():
		ctl.writeDown(open, ctl.host.ChatLink(chat.Session).Device, chat.Session.ID, "")
	case chat.Project != nil:
		ctl.writeDown(open, chat.Project.Device, "", a.Block)
	default:
		ctl.writeDown(open, "", "", a.Block)
	}
}

// RenderDialogs draws the dialogs about tasks over the app: they open from the
// Tasks page and from a chat.
func (ctl *Controller) RenderDialogs(a Args) {
	d := ctl.pen(a)
	d.makeDialog()
	d.moveDialog()
	d.alongDialog()
	d.stagesDialog()
}

// RenderChatTasks draws the part of a chat's details about its tasks.
func (ctl *Controller) RenderChatTasks(a ChatArgs) {
	d := ctl.pen(a.Args)
	pick := "details:" + a.Place
	ui.Row().Key("issue-details-head").Style(wide, s.Padding(2, 6, 2, 8), middle).Children(func() {
		if a.Head != "" {
			d.line(a.Head, kit.FontLabel, kit.WeightStrong, d.p.Muted).Style(s.Grow(1))
		} else {
			d.line(d.tx.IssuesTitle(), kit.FontCaption, kit.WeightStrong, d.tones.Tertiary).Style(s.Grow(1))
		}
		o := d.chatTaskPicker(pick, a)
		o.end = true
		d.opener(d.iconButton("add", kit.NewTabIcon, 22, 0, d.tx.IssueTakeUp(), d.tones.Secondary), o)
	})
	live.Each(func() []chatRow { return d.chatRows(a.Now()) }, func(r chatRow) string { return r.id }, func(id string, now func() chatRow) {
		d.chatTaskRow(a, id, live.Read(now), pick)
	})
}

// chatRow is a task in the details of a chat.
type chatRow struct {
	id, title, name string
	// known says that ring is how it stands.
	known bool
	ring  ring
	// stage is told of the only one, and now that the chat works on it among
	// others. leftMs is when it stopped working on it, and relation how it is
	// linked when it never did.
	stage    string
	now      bool
	leftMs   int64
	relation string
}

func (d *pen) chatRows(chat Chat) []chatRow {
	all := d.chatTasks(chat)
	out := make([]chatRow, len(all))
	for i, ct := range all {
		r := chatRow{id: ct.ref.ID, title: d.refTitle(ct), name: d.refName(ct), known: ct.t != nil}
		if r.known {
			r.ring = d.ctl.ringOf(ct.t)
		}
		switch alone := len(all) == 1; {
		case alone && ct.now:
			if r.known {
				r.stage = ct.t.Stage
			}
		case ct.now:
			r.now = true
		case ct.worksOn():
			r.leftMs = leftMs(ct.link)
		default:
			r.relation = ct.link.Relation
		}
		out[i] = r
	}
	return out
}

func (d *pen) chatTaskRow(a ChatArgs, id string, r chatRow, pick string) {
	tx, menu := d.tx, "details-menu:"+a.Place+":"+id
	row := ui.ButtonBase().Key("issue-details-"+id).Style(wide, s.MinHeight(kit.TouchReach(42)), s.Padding(4, 8), s.Radius(8), s.Gap(9), s.Justify(s.Start), middle,
		lit(s.Background(d.surf.RowHover)), kit.Holds(func() bool { return d.ctl.menuOpen(menu) }, s.Background(d.surf.RowHover))).Label(r.title).FocusRing(false)
	row.Children(func() {
		if r.known {
			d.ring(r.ring, 16)
		} else {
			kit.TaskIcon.StandardView(d.tones.Secondary).Style(stays)
		}
		ui.Column().Style(s.Grow(1), gives, s.Gap(1)).Children(func() {
			d.line(r.title, kit.FontBody, kit.WeightMedium, d.p.Text)
			if r.name != r.title {
				d.line(r.name, kit.FontCaption, kit.WeightRegular, d.tones.Tertiary).Style(digits)
			}
		})
		switch {
		case r.stage != "":
			d.tag(stageLabel(tx, r.stage))
		case r.now:
			d.line(tx.IssueWorksNow(), kit.FontCaption, kit.WeightMedium, d.p.Accent).Style(stays)
		case r.leftMs > 0:
			d.line(live.Of(func() string {
				at := kit.ChatListTime(tx, r.leftMs, d.ctl.now())
				return closeUp(tx.IssueUntil(at), at)
			}), kit.FontCaption, kit.WeightRegular, d.tones.Tertiary).Style(stays)
		case r.relation != "":
			d.line(relationLabel(tx, r.relation), kit.FontCaption, kit.WeightRegular, d.tones.Tertiary).Style(stays)
		}
	})
	row.OnClick(func() { d.ctl.host.OpenBeside(a.Now().Session.ID, id) })
	d.hangMenu(row, menu, r.title, 236, func() []item { return d.chatTaskMenu(a, id, pick) })
}
