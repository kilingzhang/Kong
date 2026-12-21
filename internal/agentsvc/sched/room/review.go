//go:build !ios && !android

package room

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"kong/internal/agentproto"
)

// The final review (docs/specs/hive.md 4.6) and the conclusion of Each on
// their own (4.7).

// reviewerLocked picks who reviews the whole: the reachable member that did
// the fewest tasks, preferring one on another engine than the member that
// did the most. In Each on their own the opener writes the conclusion.
// Members that let the review go are passed over.
func (m *Module) reviewerLocked(lr *liveRoom) string {
	s := lr.state
	var cands []agentproto.RoomMember
	for _, mem := range s.members {
		if s.canWork(mem.ID) && !m.awayLocked(mem) && !lr.letGo[mem.ID] {
			cands = append(cands, mem)
		}
	}
	if len(cands) == 0 {
		return ""
	}
	if s.open.Mode == agentproto.RoomModeEach {
		if op := s.opener(); op != "" && !lr.letGo[op] && !m.awayLocked(*mustMember(s, op)) {
			return op
		}
		return cands[0].ID
	}
	done := map[string]int{}
	for _, t := range s.tasks {
		if t.State == agentproto.RoomTaskDone {
			done[t.Holder]++
		}
	}
	most, mostEngine := -1, ""
	for _, mem := range s.members {
		if done[mem.ID] > most {
			most, mostEngine = done[mem.ID], mem.Agent
		}
	}
	best := cands[0]
	for _, c := range cands[1:] {
		switch {
		case done[c.ID] < done[best.ID]:
			best = c
		case done[c.ID] == done[best.ID] && c.Agent != mostEngine && best.Agent == mostEngine:
			best = c
		}
	}
	return best.ID
}

func mustMember(s *State, id string) *agentproto.RoomMember {
	mem, _ := s.member(id)
	return mem
}

// reviewDueLocked reports whether the room's work is all in: every task done
// and, with own copies, merged, and every member the person spoke to done
// answering, so a conclusion sees every answer.
func reviewDueLocked(lr *liveRoom) bool {
	s := lr.state
	if s.phase != phaseWorking || s.paused || !s.allDone() || len(lr.merging) > 0 {
		return false
	}
	for _, mem := range s.members {
		if !mem.Left && (lr.toHear[mem.ID] || lr.heard[mem.ID]) {
			return false
		}
	}
	if s.open.Files == agentproto.RoomFilesOwn {
		for _, t := range s.tasks {
			if !t.Merged {
				return false
			}
		}
	}
	return true
}

// startReviewLocked hands the review to a member, or hands it on from one
// that cannot finish it. With nobody left to review, the room waits for the
// person.
func (m *Module) startReviewLocked(lr *liveRoom, from, why string) effects {
	if from == "" {
		lr.letGo = map[string]bool{}
	} else {
		lr.letGo[from] = true
	}
	reviewer := m.reviewerLocked(lr)
	if reviewer == "" {
		stop := "nobody in the room can review the whole"
		if why != "" {
			stop = "the review stopped: " + why
		}
		if !lr.state.paused {
			_ = m.commitLocked(lr, agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordPause, Pause: &agentproto.RoomPause{On: true, By: agentproto.RoomAuthorKong, Why: stop}})
		}
		return effects{}
	}
	var tasks []string
	for _, t := range lr.state.tasks {
		tasks = append(tasks, t.ID)
	}
	if m.commitLocked(lr, agentproto.RoomRecord{Author: agentproto.RoomAuthorKong, Kind: agentproto.RoomRecordReview, Review: &agentproto.RoomReview{Reviewer: reviewer, Tasks: tasks}}) != nil {
		return effects{}
	}
	lr.reminded[reviewer] = false
	// What the reviewer runs from now on is the review's, not its last task's.
	m.holdLocked(lr, reviewer, holdReview)
	var fx effects
	if rc := refreshFor(lr, reviewer); rc.sessionID != "" {
		fx.refresh = append(fx.refresh, rc)
	}
	wake, note := "Every task is done: review the whole, and finish with room_task done and your conclusion", agentproto.KongWake(agentproto.RoomWakeReview, "")
	if lr.state.open.Mode == agentproto.RoomModeEach {
		wake, note = "Every answer is in: write the one conclusion, and finish with room_task done", agentproto.KongWake(agentproto.RoomWakeReviewEach, "")
	}
	if from != "" {
		wake = fmt.Sprintf("%s could not finish the review (%s): you review the whole now, and finish with room_task done and your conclusion", displayName(lr.state, from), why)
		note = agentproto.KongWake(agentproto.RoomWakeReviewTakeover, displayName(lr.state, from))
	}
	if w, ok := m.wakeLocked(lr, reviewer, wake, note); ok {
		fx.add(w)
	}
	return fx
}

// FinishReview ends the room with the reviewer's conclusion: its point in
// one sentence on a line of its own, then what the person needs to know.
// With own copies, what the reviewer put right is merged first.
func (m *Module) FinishReview(ctx context.Context, roomID, member, conclusion string) (string, error) {
	if strings.TrimSpace(conclusion) == "" {
		return "", errors.New("room: the conclusion is empty")
	}
	m.mu.Lock()
	lr := m.rooms[roomID]
	if lr == nil {
		m.mu.Unlock()
		return "", ErrNoRoom
	}
	if lr.state.phase != phaseReviewing || lr.state.reviewer != member {
		m.mu.Unlock()
		return "", fmt.Errorf("%w: you are not reviewing this room", ErrDenied)
	}
	mem, _ := lr.state.member(member)
	own := lr.state.open.Files == agentproto.RoomFilesOwn && m.copies != nil
	sessionID, branch, name := mem.SessionID, lr.state.open.Branch, mem.Name
	m.mu.Unlock()

	merged := ""
	if own {
		res, err := m.copies.Finish(ctx, sessionID, branch, "Final review ("+name+")")
		switch {
		case err != nil:
			return "", fmt.Errorf("room: Kong could not merge what you put right: %w", err)
		case len(res.Conflicts) > 0:
			return "", fmt.Errorf("room: what you put right does not merge with the room's work (%s): bring it in with `git merge %s`, resolve, and finish again", strings.Join(res.Conflicts, ", "), branch)
		case res.Commit != "":
			merged = fmt.Sprintf(" Kong merged what you put right into the room branch as %s.", shortCommit(res.Commit))
		}
	}

	m.mu.Lock()
	lr = m.rooms[roomID]
	if lr == nil || lr.state.phase != phaseReviewing || lr.state.reviewer != member {
		m.mu.Unlock()
		return "", errors.New("room: the review moved on meanwhile")
	}
	err := m.commitLocked(lr, agentproto.RoomRecord{Author: member, Kind: agentproto.RoomRecordFinished, Finished: &agentproto.RoomFinished{Conclusion: conclusion}})
	if err == nil {
		lr.reminded[member] = false
	}
	m.mu.Unlock()
	if err != nil {
		return "", err
	}
	return "The room has finished with your conclusion." + merged + " It waits for the person; end your turn.", nil
}

// reviewSection is what the reviewer's turn is told about the review.
func reviewSection(b *strings.Builder, lr *liveRoom, member, where string) {
	s := lr.state
	if s.phase != phaseReviewing || s.reviewer != member {
		return
	}
	if s.open.Mode == agentproto.RoomModeEach {
		b.WriteString("\nEvery answer is in, and you write the one conclusion. Finish with room_task done and the conclusion as its result: the answer in one sentence on a line of its own; where the answers agree; where they differ and who is right there (check it yourself); and what you advise.\nThe answers:\n")
		for _, t := range s.tasks {
			fmt.Fprintf(b, "- %s: %s\n", displayName(s, t.Holder), cutForBrief(t.Result, t.ID))
		}
		return
	}
	b.WriteString("\nEvery task is done, and you review the whole")
	switch {
	case where != "" && lr.behind[member] != "":
		b.WriteString(" in your own copy, once you have brought the room's newest work into it")
	case where != "":
		b.WriteString(" in your own copy, which Kong moved up to the room's newest work")
	}
	b.WriteString(". Check that the parts hold together, put right what does not, and run the project's checks. Then finish with room_task done and your conclusion as its result: the point in one sentence on a line of its own, then what the person needs to know.\nWhat was done:\n")
	for _, t := range s.tasks {
		fmt.Fprintf(b, "- %s %q by %s: %s%s\n", t.ID, t.Title, displayName(s, t.Holder), firstLine(t.Result), checksLine(t.Checks))
	}
}

// checksLine sums up a task's checks: the last run of each command.
func checksLine(checks []agentproto.RoomCheck) string {
	if len(checks) == 0 {
		return ""
	}
	last := map[string]bool{}
	var order []string
	for _, c := range checks {
		if _, seen := last[c.Command]; !seen {
			order = append(order, c.Command)
		}
		last[c.Command] = c.Passed
	}
	var parts []string
	for _, cmd := range order {
		state := "passed"
		if !last[cmd] {
			state = "failed"
		}
		parts = append(parts, fmt.Sprintf("`%s` %s", agentproto.TruncateRunes(cmd, 80), state))
	}
	return " (checks: " + strings.Join(parts, ", ") + ")"
}

// maxAnswerRunes cuts one answer in the reviewer's brief; room_read has all of it.
const maxAnswerRunes = 3000

func cutForBrief(text, task string) string {
	r := []rune(strings.TrimSpace(text))
	if len(r) <= maxAnswerRunes {
		return string(r)
	}
	return string(r[:maxAnswerRunes]) + fmt.Sprintf(" [cut; room_read task %s has all of it]", task)
}
