package issues

import (
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// get lists the tasks with these IDs that are still there.
func (ctl *Controller) get(ids []string) []*agentchat.IssueEntry {
	var out []*agentchat.IssueEntry
	for _, id := range ids {
		if e, ok := ctl.issues().Get(id); ok {
			out = append(out, e)
		}
	}
	return out
}

// change adds records to a task and says so when its home refuses them.
func (ctl *Controller) change(tx locales.Messages, id string, records ...agentproto.IssueRecord) {
	ctl.issues().Change(id, func(_ *agentchat.IssueEntry, err error) { ctl.fail(tx, err) }, records...)
}

// fail says that something did not happen, and why.
func (ctl *Controller) fail(tx locales.Messages, err error) {
	if err != nil {
		ctl.host.QueueToast("error", tx.IssueChangeFailed(), ctl.host.FormatError(err))
	}
}

func (ctl *Controller) edit(tx locales.Messages, ids []string, ed agentproto.IssueEdit) {
	for _, id := range ids {
		ctl.change(tx, id, agentproto.IssueRecord{Kind: agentproto.IssueRecordEdit, Edit: &ed})
	}
}

// setLabel puts a label on tasks, or takes it off.
func (ctl *Controller) setLabel(tx locales.Messages, ids []string, label string, on bool) {
	for _, e := range ctl.get(ids) {
		labels := slices.DeleteFunc(slices.Clone(e.Labels), func(l string) bool { return strings.EqualFold(l, label) })
		if on {
			labels = append(labels, label)
		}
		ctl.edit(tx, []string{e.ID}, agentproto.IssueEdit{Labels: &labels})
	}
}

// close closes tasks that are open.
func (ctl *Controller) close(tx locales.Messages, ids []string, as string) {
	var done []string
	for _, e := range ctl.get(ids) {
		if e.Open() {
			ctl.change(tx, e.ID, agentproto.IssueRecord{Kind: agentproto.IssueRecordClose, Close: &agentproto.IssueClose{As: as}})
			done = append(done, e.ID)
		}
	}
	ctl.offerUndo(done, func(tx locales.Messages) string {
		return tx.IssuesClosedNotice(len(done), ctl.firstName(done), endingLabel(tx, as))
	}, func(tx locales.Messages) { ctl.reopen(tx, done) })
	ctl.askToEnd(done, false)
}

func (ctl *Controller) reopen(tx locales.Messages, ids []string) {
	for _, id := range ids {
		ctl.change(tx, id, agentproto.IssueRecord{Kind: agentproto.IssueRecordReopen, Reopen: &agentproto.IssueReopen{}})
	}
}

// closeAsDuplicate closes a task as the same as another one, and links the two.
func (ctl *Controller) closeAsDuplicate(tx locales.Messages, id string, other *agentchat.IssueEntry) {
	link := agentproto.ResourceLink{Resource: issueResource(other), Relation: agentproto.RelationDuplicateOf, From: agentproto.LinkFromRequest}
	link.ResourceSeen = other.Seen(ctl.now().UnixMilli())
	ctl.change(tx, id,
		agentproto.IssueRecord{Kind: agentproto.IssueRecordLink, Link: &link},
		agentproto.IssueRecord{Kind: agentproto.IssueRecordClose, Close: &agentproto.IssueClose{As: agentproto.IssueDuplicate}})
}

func issueResource(e *agentchat.IssueEntry) agentproto.Resource {
	return agentproto.Resource{Kind: agentproto.ResourceIssue, Device: e.Home, ID: e.ID}
}

// remove deletes tasks. Nothing is asked first: the notice takes it back, and
// so does the Closed tab for 30 days.
func (ctl *Controller) remove(tx locales.Messages, ids []string) {
	var done []string
	for _, e := range ctl.get(ids) {
		if e.DeletedAtMs == 0 {
			ctl.change(tx, e.ID, agentproto.IssueRecord{Kind: agentproto.IssueRecordDelete, Delete: &agentproto.IssueDelete{}})
			done = append(done, e.ID)
		}
	}
	if slices.Contains(done, ctl.open) {
		ctl.show("")
	}
	ctl.offerUndo(done, func(tx locales.Messages) string {
		return tx.IssuesDeletedNotice(len(done), ctl.firstName(done), agentproto.IssueRestoreDays)
	}, func(tx locales.Messages) { ctl.restore(tx, done) })
	ctl.askToEnd(done, true)
}

func (ctl *Controller) restore(tx locales.Messages, ids []string) {
	for _, id := range ids {
		ctl.change(tx, id, agentproto.IssueRecord{Kind: agentproto.IssueRecordRestore, Restore: &agentproto.IssueRestore{}})
	}
}

func (ctl *Controller) firstName(ids []string) string {
	if e, ok := ctl.issues().Get(ids[0]); ok {
		return ctl.name(e)
	}
	return ""
}

// link links something to a task.
func (ctl *Controller) link(tx locales.Messages, id string, l agentproto.ResourceLink) {
	l.From = agentproto.LinkFromRequest
	ctl.change(tx, id, agentproto.IssueRecord{Kind: agentproto.IssueRecordLink, Link: &l})
}

func (ctl *Controller) unlink(tx locales.Messages, id string, l agentproto.ResourceLink) {
	ctl.change(tx, id, agentproto.IssueRecord{Kind: agentproto.IssueRecordUnlink, Unlink: &agentproto.IssueUnlink{LinkID: l.LinkID}})
}

// copyName puts what a person calls the tasks on the clipboard, with their
// titles.
func (ctl *Controller) copyName(tx locales.Messages, ids []string) {
	var lines []string
	for _, e := range ctl.get(ids) {
		lines = append(lines, ctl.name(e)+" "+e.Title)
	}
	if len(lines) == 0 {
		return
	}
	ctl.host.CopyText(strings.Join(lines, "\n"))
	ctl.host.QueueToast("success", tx.IssueNameCopied(), "")
}

// undoState is what the notice at the bottom says and the step it offers.
type undoState struct {
	text, word func(locales.Messages) string
	back       func(locales.Messages)
	till       time.Time
}

const undoFor = 10 * time.Second

func (ctl *Controller) offerUndo(ids []string, text func(locales.Messages) string, back func(locales.Messages)) {
	if len(ids) == 0 {
		return
	}
	ctl.undo = undoState{text: text, word: locales.Messages.IssuesUndo, back: back, till: ctl.now().Add(undoFor)}
}

// madeNotice says what a new task is called and offers to open it, for one made
// from a list that does not show it at once.
func (ctl *Controller) madeNotice(e *entry) {
	ctl.undo = undoState{
		text: func(tx locales.Messages) string { return tx.IssueMade(ctl.name(e)) }, word: locales.Messages.IssuesOpenOne,
		back: func(locales.Messages) { ctl.openTask(e.ID) }, till: ctl.now().Add(undoFor),
	}
}

// undoNotice says at the bottom of its parent what was just done, with the step
// that goes with it.
func (d *pen) undoNotice(inset func() float32) {
	u := &d.ctl.undo
	live.Sync(func() {
		if left := u.till.Sub(d.ctl.now()); u.text != nil && left > 0 {
			live.Again(left)
		} else {
			*u = undoState{}
		}
	})
	type notice struct {
		text, word string
		inset      float32
	}
	live.From(func() notice {
		if u.text == nil {
			return notice{}
		}
		return notice{u.text(d.tx), u.word(d.tx), inset()}
	}, func(n notice) {
		if n.text == "" {
			return
		}
		kit.UndoOver{Key: "issues-undo", Message: n.text, Action: n.word, Inset: n.inset, OnAction: func() {
			back := u.back
			*u = undoState{}
			back(d.tx)
		}}.Render()
	})
}

// shared is the value that all of some tasks have, and whether they do.
func shared(all []*agentchat.IssueEntry, of func(*agentchat.IssueEntry) string) (string, bool) {
	for i, e := range all {
		if i > 0 && of(e) != of(all[0]) {
			return "", false
		}
	}
	if len(all) == 0 {
		return "", false
	}
	return of(all[0]), true
}

// stageItems are the stages some tasks can be moved to. pick gets the chosen one.
func (d *pen) stageItems(stages []string, now string, known bool, pick func(string)) []item {
	tone := d.p.Text.Alpha(.55)
	var out []item
	for i, s := range append([]string{""}, stages...) {
		out = append(out, item{
			mark: func() { d.stageMark(s, stages, tone) }, label: stageLabel(d.tx, s), check: known && now == s,
			key: digit(i), do: func() { pick(s) },
		})
	}
	if known && now != "" && !slices.Contains(stages, now) {
		// A stage the task kept from a list that has changed since.
		out = append(out, item{mark: func() { d.stageMark(now, stages, tone) }, label: stageLabel(d.tx, now), check: true, do: func() {}})
	}
	return out
}

func (d *pen) stageItemsOf(ids []string) []item {
	ctl := d.ctl
	all := ctl.get(ids)
	stages := agentproto.DefaultIssueStages
	var project *agentproto.IssueProject
	if _, same := shared(all, func(e *agentchat.IssueEntry) string { return projectKey(e.Project) }); same {
		project = all[0].Project
		stages = ctl.stagesOf(project)
	}
	now, known := shared(all, func(e *agentchat.IssueEntry) string { return e.Stage })
	return append(d.stageItems(stages, now, known, func(s string) { ctl.setStage(d.tx, ids, s) }), d.editStagesItem(project)...)
}

func (d *pen) priorityItems(now string, known bool, pick func(string)) []item {
	var out []item
	add := func(p string) {
		out = append(out, item{
			mark: func() { d.bars(p) }, label: priorityLabel(d.tx, p), check: known && now == p,
			key: digit(len(out)), do: func() { pick(p) },
		})
	}
	add(agentproto.IssuePriorityNone)
	for _, p := range agentproto.IssuePriorities {
		if p != agentproto.IssuePriorityNone {
			add(p)
		}
	}
	return out
}

func (d *pen) priorityItemsOf(ids []string) []item {
	now, known := shared(d.ctl.get(ids), func(e *agentchat.IssueEntry) string { return e.Priority })
	return d.priorityItems(now, known, func(p string) { d.ctl.edit(d.tx, ids, agentproto.IssueEdit{Priority: &p}) })
}

// labelsInUse lists the labels of all tasks with how many carry each, the most
// used first.
func (ctl *Controller) labelsInUse(tx locales.Messages) (names []string, count map[string]int) {
	count = map[string]int{}
	for _, t := range ctl.tasks(tx) {
		if t.act == actGone {
			continue
		}
		for _, l := range t.Labels {
			if count[strings.ToLower(l)]++; count[strings.ToLower(l)] == 1 {
				names = append(names, l)
			}
		}
	}
	slices.SortStableFunc(names, func(a, b string) int { return count[strings.ToLower(b)] - count[strings.ToLower(a)] })
	return names, count
}

// labelItems are the labels in use that hold what was typed, each with a box,
// and a new one for a name nobody has used yet.
func (d *pen) labelItems(find string, has func(string) bool, set func(label string, on bool)) []item {
	names, count := d.ctl.labelsInUse(d.tx)
	var out []item
	exact := find == ""
	for _, l := range names {
		exact = exact || strings.EqualFold(l, find)
		if find != "" && !strings.Contains(strings.ToLower(l), strings.ToLower(find)) {
			continue
		}
		on := has(l)
		out = append(out, item{box: ticked(on), label: l, hint: itoa(int64(count[strings.ToLower(l)])), keep: true, do: func() { set(l, !on) }})
	}
	if !exact {
		out = append(out, item{
			mark: func() { kit.NewTabIcon.StandardView(d.tones.Secondary) }, label: d.tx.IssueNewLabel(find), keep: true,
			do: func() { set(find, true) },
		})
	}
	if len(out) == 0 {
		out = append(out, item{head: d.tx.IssueNoLabels()})
	}
	return out
}

func (d *pen) labelItemsOf(ids []string, find string) []item {
	all := d.ctl.get(ids)
	return d.labelItems(find, func(l string) bool {
		return len(all) > 0 && !slices.ContainsFunc(all, func(e *agentchat.IssueEntry) bool {
			return !slices.ContainsFunc(e.Labels, func(o string) bool { return strings.EqualFold(o, l) })
		})
	}, func(l string, on bool) { d.ctl.setLabel(d.tx, ids, l, on) })
}

func (d *pen) projectItems(find string, now *agentproto.IssueProject, pick func(*agentproto.IssueProject)) []item {
	out := []item{}
	if find == "" {
		out = append(out, item{label: d.tx.IssuesNoProject(), check: now == nil, mark: func() {
			kit.AgentFolderIcon.StandardView(d.tones.Tertiary)
		}, do: func() { pick(nil) }})
	}
	for _, pr := range d.ctl.host.Projects() {
		if find != "" && !strings.Contains(strings.ToLower(pr.Name), strings.ToLower(find)) {
			continue
		}
		p := pr.IssueProject
		out = append(out, item{
			mark: func() { d.monogram(p.Name, 14) }, label: p.Name, hint: d.ctl.host.DeviceLabel(p.Device),
			check: now != nil && now.Device == p.Device && now.ID == p.ID, do: func() { pick(&p) },
		})
	}
	if len(out) == 0 {
		out = append(out, item{head: d.tx.IssuesNothingFound()})
	}
	return out
}

// closeItems are the ways to close some tasks, or to open them again. dup names
// the menu that asks which task one of them repeats.
func (d *pen) closeItems(ids []string, dup string) []item {
	ctl := d.ctl
	all := ctl.get(ids)
	if len(all) > 0 && !slices.ContainsFunc(all, (*agentchat.IssueEntry).Open) {
		return []item{{mark: func() { d.actMark(agentproto.IssueNotStarted) }, label: d.tx.IssueReopen(), key: "1", do: func() { ctl.reopen(d.tx, ids) }}}
	}
	out := []item{{head: d.tx.IssueCloseAs()}}
	for i, as := range []string{agentproto.IssueCompleted, agentproto.IssueNotPlanned} {
		out = append(out, item{mark: func() { d.actMark(as) }, label: endingLabel(d.tx, as), key: digit(i + 1), do: func() { ctl.close(d.tx, ids, as) }})
	}
	if len(ids) == 1 && dup != "" {
		out = append(out, item{
			mark: func() { d.actMark(agentproto.IssueDuplicate) }, label: d.tx.IssueDuplicateOf(), key: "3",
			do: func() { ctl.openMenu(dup) },
		})
	}
	return out
}

// taskItems are the tasks whose number or title holds what was typed, and the
// last changed ones before anything is.
func (d *pen) taskItems(find string, limit int, but func(*task) bool, pick func(*task)) []item {
	words := strings.Fields(strings.ToLower(find))
	var out []item
	for _, t := range d.ctl.tasks(d.tx) {
		if len(out) == limit {
			break
		}
		if t.act == actGone || but != nil && but(t) || len(words) == 0 && t.over() {
			continue
		}
		name := d.ctl.name(t.IssueEntry)
		text := strings.ToLower(name + " " + t.Title)
		if slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(text, w) }) {
			continue
		}
		out = append(out, item{mark: func() { d.ring(d.ctl.ringOf(t), 16) }, label: t.Title, hint: name, do: func() { pick(t) }})
	}
	return out
}

// duplicatePicker asks which task another one repeats.
func (d *pen) duplicatePicker(key, id string) picker {
	return picker{
		key: key, title: d.tx.IssueDuplicateOf(), width: 350, field: d.tx.IssueDuplicateHint(),
		items: func(find string) []item {
			found := d.taskItems(find, 6, func(t *task) bool { return t.ID == id || t.act == agentproto.IssueDuplicate }, func(t *task) {
				d.ctl.closeAsDuplicate(d.tx, id, t.IssueEntry)
			})
			var out []item
			switch {
			case len(found) == 0:
				out = append(out, item{head: d.tx.IssuesNothingFound()})
			case find == "":
				out = append(out, item{head: d.tx.IssuesRecent()})
			}
			out = append(out, found...)
			return append(out, item{line: true}, item{head: d.tx.IssueDuplicateNote()})
		},
	}
}
