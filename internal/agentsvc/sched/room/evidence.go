//go:build !ios && !android

package room

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/turnfacts"
)

// Evidence over word (docs/specs/hive.md 4.6, 12): which checks passed, what
// a task changed, and its steps come from what Kong observes in member turns,
// not from what the member says.

// holdLocked notes that member holds task from now on (empty: none).
func (m *Module) holdLocked(lr *liveRoom, member, task string) {
	lr.held[member] = append(lr.held[member], heldFrom{atMs: m.now().UnixMilli(), task: task})
}

// holdNextLocked has member hold, once a task left it, the task it still
// holds that it held last, or none.
func (m *Module) holdNextLocked(lr *liveRoom, member string) {
	holds := func(id string) bool {
		t, ok := lr.state.task(id)
		return ok && t.Holder == member && t.State != agentproto.RoomTaskOpen && t.State != agentproto.RoomTaskDone
	}
	h := lr.held[member]
	for i := len(h) - 1; i >= 0; i-- {
		if holds(h[i].task) {
			m.holdLocked(lr, member, h[i].task)
			return
		}
	}
	for _, t := range lr.state.tasks {
		if holds(t.ID) {
			m.holdLocked(lr, member, t.ID)
			return
		}
	}
	m.holdLocked(lr, member, "")
}

// holdReview is what the reviewer holds during the final review: the whole.
const holdReview = "(review)"

// taskAt is the task member held at atMs, or the one it holds now when the
// time is unknown. Only a task it still holds or finished counts, and the
// review while the member is still the reviewer.
func taskAt(lr *liveRoom, member string, atMs int64) string {
	id := ""
	for _, h := range lr.held[member] {
		if atMs == 0 || h.atMs <= atMs {
			id = h.task
		}
	}
	switch {
	case id == "":
		return ""
	case id == holdReview:
		if lr.state.reviewer == member {
			return id
		}
		return ""
	}
	if t, ok := lr.state.task(id); ok && t.Holder == member && t.State != agentproto.RoomTaskOpen {
		return id
	}
	return ""
}

// heldNow is what a room loaded from its records has each member hold, from
// the start: the reviewer the review, everybody else a task under way.
func heldNow(s *State) map[string][]heldFrom {
	held := map[string][]heldFrom{}
	for _, t := range s.tasks {
		if t.Holder != "" && t.State != agentproto.RoomTaskOpen && t.State != agentproto.RoomTaskDone {
			held[t.Holder] = []heldFrom{{task: t.ID}}
		}
	}
	if s.reviewer != "" {
		held[s.reviewer] = []heldFrom{{task: holdReview}}
	}
	return held
}

// startTurnLocked forgets which tasks a member held before the turn
// starting now, except the last one.
func startTurnLocked(lr *liveRoom, member string) {
	if h := lr.held[member]; len(h) > 1 {
		lr.held[member] = []heldFrom{h[len(h)-1]}
	}
}

// turnEnd is what a room goes by of a settled turn. root is the folder the
// member worked in, on the computer of the project.
func turnEnd(root string, outcome agentsvc.TurnOutcome) agentproto.RoomTurnEnd {
	end := agentproto.RoomTurnEnd{
		Status: outcome.Status,
		Reply:  strings.TrimSpace(firstNonEmpty(outcome.AssistantItemText, outcome.AssistantText)),
		Error:  strings.TrimSpace(outcome.ErrorText),
		TurnID: outcome.TurnID, Use: outcome.Use, WorkMs: outcome.DurationMs,
	}
	if outcome.IsRateLimited {
		end.Error = agentproto.RoomWhyNoQuota.Text(firstNonEmpty(end.Error, "its usage limit is reached"))
	}
	end.Checks, end.Changes = turnfacts.Checks(outcome.TurnItems), turnfacts.Changes(root, outcome.TurnItems)
	return end
}

// evidenceLocked records what a member's settled turn did on its tasks: the
// checks it ran, and in a shared folder the files it changed. Two failures
// in a row of the same check bring in another member, once per task.
func (m *Module) evidenceLocked(lr *liveRoom, member string, end agentproto.RoomTurnEnd) effects {
	var recs []agentproto.RoomRecord
	touched := map[string]bool{}
	for _, run := range end.Checks {
		task := taskAt(lr, member, run.AtMs)
		if task == "" {
			continue
		}
		c := agentproto.RoomCheck{Task: task, Member: member, Command: run.Command, Passed: run.Passed, Output: run.Output, AtMs: run.AtMs}
		if task == holdReview {
			c.Task = ""
		} else {
			touched[task] = true
		}
		runs := outdatedChecks(append(lr.state.checksOn(c.Task), checksIn(recs, c.Task)...), c, run.Unclear)
		if !run.Unclear {
			runs = append(runs, c)
		}
		for _, r := range runs {
			recs = append(recs, agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordCheck, Check: &r})
		}
	}
	if lr.state.open.Files == agentproto.RoomFilesShared {
		tasks, files := changedFiles(lr, member, end.Changes)
		for _, task := range tasks {
			recs = append(recs, agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordTask, Task: &agentproto.RoomTaskChange{Task: task, Action: agentproto.RoomTaskChanged, Files: files[task]}})
		}
	}
	if len(recs) == 0 || m.commitLocked(lr, recs...) != nil {
		return effects{}
	}
	var fx effects
	var tasks []string
	for id := range touched {
		tasks = append(tasks, id)
	}
	slices.Sort(tasks)
	for _, id := range tasks {
		fx.add(m.secondLookLocked(lr, id))
	}
	return fx
}

// changedFiles are the files a turn's own edits changed, per task the member
// held when it made each edit, in the order the tasks first come up. The
// outcome's TouchedFiles cover the whole session, so an earlier task's files
// would come along.
func changedFiles(lr *liveRoom, member string, changes []agentproto.FileChanges) ([]string, map[string][]string) {
	var order []string
	byTask := map[string][]string{}
	for _, ch := range changes {
		task := taskAt(lr, member, ch.AtMs)
		if task == "" || task == holdReview {
			continue
		}
		if _, seen := byTask[task]; !seen {
			order = append(order, task)
		}
		byTask[task] = mergePaths(byTask[task], ch.Files)
	}
	return order, byTask
}

// secondLookLocked asks another member, on another engine where there is
// one, to look at a task with fresh eyes once the same check has failed on
// it twice in a row (docs/specs/hive.md 4.6).
func (m *Module) secondLookLocked(lr *liveRoom, taskID string) effects {
	t, ok := lr.state.task(taskID)
	if !ok || lr.helped[taskID] {
		return effects{}
	}
	cmd, output := failedTwice(t.Checks)
	if cmd == "" {
		return effects{}
	}
	holder, ok := lr.state.member(t.Holder)
	if !ok {
		return effects{}
	}
	helper := ""
	for _, pass := range []int{0, 1, 2, 3} {
		for _, mem := range lr.state.members {
			if mem.ID == holder.ID || !lr.state.canWork(mem.ID) || m.awayLocked(mem) {
				continue
			}
			otherEngine := mem.Agent != holder.Agent
			free := !lr.queued[mem.ID] && len(lr.state.holds(mem.ID)) == 0
			// Another engine and free first; then another engine; then free; then anybody.
			if (pass == 0 && otherEngine && free) || (pass == 1 && otherEngine) || (pass == 2 && free) || pass == 3 {
				helper = mem.ID
				break
			}
		}
		if helper != "" {
			break
		}
	}
	if helper == "" {
		return effects{}
	}
	lr.helped[taskID] = true
	h, _ := lr.state.member(helper)
	_ = m.commitLocked(lr, agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordTask, Task: &agentproto.RoomTaskChange{
		Task: taskID, Action: agentproto.RoomTaskNote, Note: fmt.Sprintf("%s failed twice in a row; Kong asked %s to take a fresh look", cmd, h.Name),
	}})
	why := fmt.Sprintf("%s has failed `%s` twice in a row on task %s %q. Look at the approach with fresh eyes, and tell %s what you see with room_say to %s; do not take the task over. The last failing output:\n%s",
		holder.Name, cmd, t.ID, t.Title, holder.Name, holder.Name, output)
	w, _ := m.wakeLocked(lr, helper, why, agentproto.KongWake(agentproto.RoomWakeFreshLook, holder.Name))
	return w
}

// failedTwice returns a check whose last two runs on a task both failed,
// and its last output.
func failedTwice(checks []agentproto.RoomCheck) (string, string) {
	runs := map[string][]agentproto.RoomCheck{}
	var order []string
	for _, c := range checks {
		if _, seen := runs[c.Command]; !seen {
			order = append(order, c.Command)
		}
		runs[c.Command] = append(runs[c.Command], c)
	}
	for _, cmd := range order {
		r := runs[cmd]
		if n := len(r); n >= 2 && failed(r[n-1]) && failed(r[n-2]) {
			return cmd, r[n-1].Output
		}
	}
	return "", ""
}

var checklistRE = regexp.MustCompile(`^\s*[-*]\s*\[([ xX~>-])\]\s*(.+?)\s*$`)

// parseChecklist turns a member's own plan or to-do list into steps.
func parseChecklist(text string) []agentproto.RoomStep {
	var steps []agentproto.RoomStep
	for _, line := range strings.Split(text, "\n") {
		m := checklistRE.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		state := agentproto.RoomStepPending
		switch m[1] {
		case "x", "X":
			state = agentproto.RoomStepDone
		case "-", "~", ">":
			state = agentproto.RoomStepDoing
		}
		steps = append(steps, agentproto.RoomStep{Text: agentproto.TruncateRunes(m[2], 200), State: state})
	}
	return steps
}

// OnStepObserved makes a member's own plan or to-do list, while it holds a
// task, that task's steps (docs/specs/hive.md 4.2). Nothing else a step
// shows changes the room; checks are read when the turn settles.
func (m *Module) OnStepObserved(_ context.Context, s *agentproto.Session, step agentsvc.StepEvent) error {
	if s == nil || step.Kind != agentsvc.StepKindPlan {
		return nil
	}
	steps := parseChecklist(step.Output)
	if len(steps) == 0 {
		return nil
	}
	if hive := roomElsewhere(s); hive != "" {
		m.reportSteps(hive, s, steps)
		return nil
	}
	m.noteSteps(s.ID, "", steps)
	return nil
}

// noteSteps has the task a member holds go by the member's own plan. from is
// the computer the member's chat is on, "" for this one.
func (m *Module) noteSteps(sessionID, from string, steps []agentproto.RoomStep) {
	m.mu.Lock()
	defer m.mu.Unlock()
	lr, member, ok := m.seatLocked(sessionID, from)
	if !ok {
		return
	}
	task := taskAt(lr, member, 0)
	t, ok := lr.state.task(task)
	if !ok || t.State != agentproto.RoomTaskDoing || slices.Equal(t.Steps, steps) {
		return
	}
	now := ""
	for _, st := range steps {
		if st.State == agentproto.RoomStepDoing {
			now = st.Text
			break
		}
	}
	_ = m.commitLocked(lr, agentproto.RoomRecord{Author: member, Kind: agentproto.RoomRecordTask, Task: &agentproto.RoomTaskChange{
		Task: task, Action: agentproto.RoomTaskStep, Steps: steps, Step: now,
	}})
}
