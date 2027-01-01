package issues

import (
	"cmp"
	"slices"
	"strings"

	"github.com/egoist/mygo/plugins/sfsymbols"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// What the Tasks side knows of the Workflows that tasks are handed to
// (docs/specs/workflows.md 7): how far a run has come, that it is over, and
// what becomes of it when the user moves, closes, or deletes the task.

// underWay are the runs of Workflows that work on a task now, by task, the
// last changed first.
func (ctl *Controller) underWay() map[string][]*agentchat.FlowEntry {
	out := map[string][]*agentchat.FlowEntry{}
	for _, e := range ctl.host.Flows().Runs() {
		if ref, ok := e.Owner.ForTask(); ok && !e.Over() {
			out[ref.ID] = append(out[ref.ID], e)
		}
	}
	return out
}

// runOf is the run of a Workflow that works on a task now, nil for none.
func (ctl *Controller) runOf(id string) *agentchat.FlowEntry {
	if all := ctl.underWay()[id]; len(all) > 0 {
		return all[0]
	}
	return nil
}

// ownRun reports whether a run is one that a task was handed to: the Workflow
// part of the task shows those.
func (ctl *Controller) ownRun(issueID, run string) bool {
	e, ok := ctl.host.Flows().Get(run)
	if !ok {
		return false
	}
	task, ok := e.Owner.ForTask()
	return ok && task.ID == issueID
}

func (ctl *Controller) openRun(e *agentchat.FlowEntry) {
	ctl.host.OpenLink(agentproto.ResourceLink{Resource: agentproto.Resource{Kind: agentproto.ResourceFlow, Device: e.ServerID, ID: e.ID}})
}

// runTitle is the Workflow a run goes through, as the user reads it.
func (ctl *Controller) runTitle(tx locales.Messages, e *agentchat.FlowEntry) string {
	return cmp.Or(ctl.host.FlowWord(tx, e.Name), tx.IssueKindFlow())
}

// flowItem hands a task to a Workflow, or leads to the run that is under way.
func (d *pen) flowItem(e *entry) item {
	if run := d.ctl.runOf(e.ID); run != nil {
		return item{label: d.tx.IssueOpenRun(), do: func() { d.ctl.openRun(run) }}
	}
	return item{label: d.tx.FlowHandOver(), do: func() { d.ctl.host.StartWorkflow(e) }}
}

// runLook is how far the run that works on a task has come, and tip which one it
// is and where.
type runLook struct{ steps, tip string }

func (d *pen) runLook(run *agentchat.FlowEntry) runLook {
	if run == nil || run.Steps == "" {
		return runLook{}
	}
	tip := d.ctl.runTitle(d.tx, run)
	if len(run.At) > 0 {
		tip += " · " + d.ctl.host.FlowWord(d.tx, run.At[0])
	}
	return runLook{run.Steps, tip}
}

func (d *pen) runPill(r runLook) {
	if r.steps == "" {
		return
	}
	d.pill(func() {
		kit.WorkflowIcon.DrawView(11, d.tones.Secondary, sfsymbols.Medium, true).Style(stays)
		kit.FlowSteps(d.p, d.st, r.steps)
	}).Tooltip(r.tip)
}

// ---- a task that seems done ----

// finishedNotice asks whether a task is done, once its requests are merged or
// the runs that worked on it came to their end. Kong never closes it by itself.
func (v *view) finishedNotice() {
	ctl, tx := v.ctl, v.tx
	all := func() []agentproto.ResourceLink { return v.t().Finished(ctl.issues().Live) }
	type finish struct {
		text string
		flow bool
	}
	live.From(func() finish {
		done := all()
		switch {
		case len(done) == 0:
			return finish{}
		case done[0].Kind == agentproto.ResourceFlow:
			return finish{tx.IssueFlowDoneNotice(ctl.workTitle(tx, &done[0])), true}
		}
		return finish{tx.IssueMergedNotice(hostName(done[0].ID), requestNumber(done[0])), false}
	}, func(now finish) {
		if now.text == "" {
			return
		}
		v.banner("finished", v.p.Success, func() {
			if now.flow {
				kit.WorkflowIcon.DrawView(14, v.p.Success, sfsymbols.Medium, true)
			} else {
				kit.WSPullRequestIcon.DrawView(14, v.p.Success, 0, true)
			}
		}, live.Just(now.text), func() {
			v.word("later", tx.IssueNotYet()).OnClick(func() {
				// One answer is for all that finished: they are not asked about one
				// after another.
				var keep []agentproto.IssueRecord
				for _, l := range all() {
					l.KeptOpen = true
					keep = append(keep, agentproto.IssueRecord{Kind: agentproto.IssueRecordLink, Link: &l})
				}
				v.do(keep...)
			})
			v.solid("close", tx.IssueCloseDone(), 26, kit.FontLabel, false).OnClick(func() { ctl.close(tx, v.ids(), agentproto.IssueCompleted) })
		})
	})
}

// finishedWords says in the list what finished on a task nobody works on now,
// "" for nothing.
func (ctl *Controller) finishedWords(tx locales.Messages, t *task) string {
	all := t.Finished(ctl.issues().Live)
	switch {
	case len(all) == 0:
		return ""
	case all[0].Kind == agentproto.ResourceFlow:
		return tx.IssueStandsFlowDone(ctl.workTitle(tx, &all[0]))
	}
	return tx.IssueStandsMerged(hostName(all[0].ID), requestNumber(all[0]))
}

// toldByComment reports whether what a run says at its end stands right after
// the line that it is over: the comment tells the same and more.
func toldByComment(e agentproto.IssueEvent, comments []agentproto.IssueCommentView) bool {
	return e.Kind == agentproto.IssueRecordSeen && e.Link != nil && e.Link.Kind == agentproto.ResourceFlow && e.Now == agentproto.SeenClosed && e.Link.Note != "" &&
		slices.ContainsFunc(comments, func(cm agentproto.IssueCommentView) bool {
			return cm.By.Kind == agentproto.IssueByKong && cm.By.ID == e.Link.ID && cm.AtMs >= e.AtMs && cm.AtMs-e.AtMs < (10*together).Milliseconds()
		})
}

// ---- what becomes of a run when its task changes ----

// alongState asks whether the runs that work on tasks go along with what the
// user just did to those tasks.
type alongState struct {
	open bool
	// stage is where the tasks were moved, and over says that they were closed
	// or, with gone, deleted.
	stage      string
	over, gone bool
	runs       []string
	// text is what is to become different, in the user's words.
	text string
}

// asking reports whether a dialog lies over the page.
func (ctl *Controller) asking() bool { return ctl.make.open || ctl.move.open || ctl.along.open }

// setStage moves tasks to a stage. A run that has been further asks whether it
// goes back there as well; one that has yet to come there stays where it is.
func (ctl *Controller) setStage(tx locales.Messages, ids []string, stage string) {
	under := ctl.underWay()
	was := map[string]string{}
	var back []string
	var ahead *agentchat.FlowEntry
	for _, e := range ctl.get(ids) {
		if e.Stage == stage {
			continue
		}
		was[e.ID] = e.Stage
		order := ctl.stagesOf(e.Project)
		for _, run := range under[e.ID] {
			to, now := slices.Index(order, stage), slices.Index(order, run.Stage)
			switch {
			case run.Stage == "" || strings.EqualFold(run.Stage, stage) || !ctl.host.Flows().Reachable(run):
			case to < now && slices.ContainsFunc(run.Stages, func(s string) bool { return strings.EqualFold(s, stage) }):
				back = append(back, run.ID)
			case len(ids) == 1:
				ahead = run
			}
		}
	}
	ctl.edit(tx, ids, agentproto.IssueEdit{Stage: &stage})
	switch {
	case len(back) > 0:
		ctl.along = alongState{open: true, stage: stage, runs: back}
	case ahead != nil:
		now := ahead.Stage
		ctl.offerUndo(ids, func(tx locales.Messages) string {
			return tx.IssueStageAlone(ctl.firstName(ids), stageLabel(tx, stage), stageLabel(tx, now))
		}, func(tx locales.Messages) {
			for id, stage := range was {
				ctl.edit(tx, []string{id}, agentproto.IssueEdit{Stage: &stage})
			}
		})
	}
}

// askToEnd asks whether the runs that work on tasks end with them.
func (ctl *Controller) askToEnd(ids []string, gone bool) {
	under := ctl.underWay()
	var runs []string
	for _, id := range ids {
		for _, run := range under[id] {
			if ctl.host.Flows().Reachable(run) {
				runs = append(runs, run.ID)
			}
		}
	}
	if len(runs) > 0 {
		ctl.along = alongState{open: true, over: true, gone: gone, runs: runs}
	}
}

// goAlong has the runs do what the user agreed to.
func (ctl *Controller) goAlong(tx locales.Messages) {
	st := &ctl.along
	if !st.open {
		return
	}
	st.open = false
	act := agentproto.FlowAct{Do: agentproto.FlowDoEnd}
	if !st.over {
		act = agentproto.FlowAct{Do: agentproto.FlowDoBack, Stage: st.stage, Text: strings.TrimSpace(st.text)}
	}
	for _, id := range st.runs {
		act.Flow = id
		ctl.host.Flows().Act(act, func(_ *agentchat.FlowEntry, err error) {
			if err != nil {
				ctl.host.QueueToast("error", tx.IssueRunNotChanged(), ctl.host.FormatError(err))
			}
		})
	}
}

// alongDialog asks it.
func (d *pen) alongDialog() {
	ctl, tx, st := d.ctl, d.tx, &d.ctl.along
	runs := func() []*agentchat.FlowEntry {
		var out []*agentchat.FlowEntry
		for _, id := range st.runs {
			if e, ok := ctl.host.Flows().Get(id); ok && !e.Over() {
				out = append(out, e)
			}
		}
		return out
	}
	live.Sync(func() {
		if st.open && len(runs()) == 0 {
			st.open = false
		}
	})
	d.dialog("issues-along", 440, &st.open, func(o opened) {
		title, text, leave, go_ := tx.IssueBackTitle(stageLabel(tx, st.stage)), tx.IssueBackText(), tx.IssueBackLeave(), tx.IssueBackGo()
		if st.over {
			title, text, leave, go_ = tx.IssueEndTitle(), tx.IssueEndClosed(), tx.IssueEndLeave(), tx.IssueEndGo()
			if st.gone {
				text = tx.IssueEndDeleted()
			}
		}
		o.panel.OverlayShortcut(0, ui.KeyEnter, func() { ctl.goAlong(tx) })
		ui.Column().Style(wide, s.Padding(18, 18, 16, 18), s.Gap(6), s.Shrink(1), s.MinHeight(0)).Children(func() {
			d.asks(o, title, text)
			ui.Column().Style(wide, s.MarginTop(8), s.Gap(6)).Children(func() {
				live.Each(runs, func(e *agentchat.FlowEntry) string { return e.ID }, func(_ string, now func() *agentchat.FlowEntry) { d.alongRun(live.Read(now)) })
			})
			if !st.over {
				d.alongWhy()
			}
		})
		d.foot(o, 14, func() {
			d.quiet("leave", leave).OnClick(func() { st.open = false })
			d.accent("go", go_, "", nil, nil).OnClick(func() { ctl.goAlong(tx) })
		})
	})
}

// alongWhy is where the user says what is to become different.
func (d *pen) alongWhy() {
	p, hint := d.p, d.tx.IssueBackWhy()
	field := ui.TextAreaBase(live.Field(func() *string { return &d.ctl.along.text })).Lines(2, 6).Placeholder(hint)
	field.OnTextKey(func(k ui.TextKey) bool {
		if k.Key == ui.KeyEnter && (k.Mods == 0 || k.Mods == ui.Cmd) && !d.touch {
			d.ctl.goAlong(d.tx)
			return true
		}
		return false
	})
	field.Key("why").Style(wide, s.MarginTop(4), s.Padding(9, 11), s.Radius(9), s.FontSize(kit.FontBody), s.LineHeight(1.5), s.TextColor(p.Text), s.PlaceholderColor(d.tones.Tertiary), s.BorderWidth(1), s.BorderColor(p.Text.Alpha(.12))).
		Label(hint).FocusRing(false)
	if !d.touch {
		field.AutoFocus()
	}
}

// alongRun is a run that is asked about: its Workflow, its task, and the stage
// it is at.
func (d *pen) alongRun(e *agentchat.FlowEntry) {
	ui.Row().Style(wide, s.Height(38), s.Padding(0, 12), s.Radius(9), s.Gap(9), middle, stays, s.Background(d.p.Text.Alpha(.04))).Children(func() {
		kit.WorkflowIcon.DrawView(13, d.tones.Secondary, sfsymbols.Medium, true).Style(stays)
		d.line(d.ctl.runTitle(d.tx, e), kit.FontBody, kit.WeightMedium, d.p.Text).Style(gives)
		if ref, ok := e.Owner.ForTask(); ok {
			if t, ok := d.ctl.issues().Get(ref.ID); ok {
				d.line(d.ctl.name(t), kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Style(digits, gives)
			}
		}
		ui.Spacer()
		kit.FlowSteps(d.p, d.st, e.Steps)
		if e.Stage != "" {
			d.line(stageLabel(d.tx, e.Stage), kit.FontLabel, kit.WeightRegular, d.tones.Secondary).Style(stays)
		}
	})
}
