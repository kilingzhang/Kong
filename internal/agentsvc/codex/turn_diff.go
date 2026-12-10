//go:build !ios && !android

package codex

import (
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"strings"
)

// recordTurnDiffChanges folds applied file changes into the thread's current
// turn diff and publishes turn_diff_updated when the rendered diff changed.
func (d *Driver) recordTurnDiffChanges(threadID, turnID string, changes []agentproto.FileChangeMeta) {
	if len(changes) == 0 || strings.TrimSpace(threadID) == "" {
		return
	}
	diff, changed := d.turnDiffs.update(threadID, turnID, changes)
	if !changed {
		return
	}
	d.publishTurnDiff(threadID, turnID, diff)
}

// update folds changes into the thread's current turn and returns the rendered
// diff when it changed. A new turn ID starts from an empty diff.
func (t *turnDiffTracker) update(threadID, turnID string, changes []agentproto.FileChangeMeta) (string, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.byThread == nil {
		t.byThread = make(map[string]*agentsvc.TurnDiffAccumulator)
	}
	st := t.byThread[threadID]
	if st == nil || (turnID != "" && st.TurnID != turnID) {
		st = &agentsvc.TurnDiffAccumulator{TurnID: turnID}
		t.byThread[threadID] = st
	}
	if !st.Record(changes) {
		return "", false
	}
	return st.Render(), true
}

func (d *Driver) clearTurnDiff(threadID string) {
	d.turnDiffs.clear(threadID)
}

func (t *turnDiffTracker) clear(threadID string) {
	t.mu.Lock()
	delete(t.byThread, threadID)
	t.mu.Unlock()
}

func (t *turnDiffTracker) clearAll() {
	t.mu.Lock()
	t.byThread = nil
	t.mu.Unlock()
}

func (d *Driver) publishTurnDiff(threadID, turnID, diff string) {
	if d.svc == nil {
		if openSess, isSub := d.resolveSessionByThreadID(threadID); openSess != nil && !isSub {
			openSess.setTurnRuntimeMeta(nil, diff)
			openSess.emitSessionEvent(agentproto.SessionEvent{
				Type: "turn_diff_updated", ThreadID: threadID, TurnID: turnID, Text: diff,
			})
		}
		return
	}
	sess, _, ok := d.svc.FindSessionByThreadID(threadID)
	if !ok {
		return
	}
	capped, changed := d.svc.SetSessionTurnDiff(sess.ID, diff)
	if !changed {
		return
	}
	d.svc.EmitSessionEvent(agentproto.SessionEvent{
		Type:      "turn_diff_updated",
		SessionID: sess.ID,
		ThreadID:  threadID,
		TurnID:    turnID,
		Text:      capped,
	})
}
