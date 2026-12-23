//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"kong/internal/agentproto"
)

func (s *Service) saveRollbackRecord(sessionID string, rec rollbackRecord) error {
	key := validSessionHistoryKey(sessionID)
	if s.db == nil || key == "" {
		return errors.New("this chat cannot be saved, so it cannot be rolled back")
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return s.db.PutEngineSessionState(rollbackNamespace, key, string(raw), s.currentTime().UnixMilli())
}

func (s *Service) loadRollbackRecord(sessionID string) (rollbackRecord, bool) {
	key := validSessionHistoryKey(sessionID)
	if s.db == nil || key == "" {
		return rollbackRecord{}, false
	}
	raw, _, ok, err := s.db.GetEngineSessionState(rollbackNamespace, key)
	var rec rollbackRecord
	if err != nil || !ok || json.Unmarshal([]byte(raw), &rec) != nil {
		return rollbackRecord{}, false
	}
	return rec, true
}

func (s *Service) deleteRollbackRecord(sessionID string) {
	if key := validSessionHistoryKey(sessionID); s.db != nil && key != "" {
		_ = s.db.DeleteEngineSessionState(rollbackNamespace, key)
	}
}

// PreviewRollback says what rolling back to beforeTurnID (or the last message,
// when empty) would do. It changes nothing.
func (s *Service) PreviewRollback(ctx context.Context, sessionID, beforeTurnID string) (agentproto.RollbackPreview, error) {
	sess, proj, ok := s.store.FindSession(sessionID)
	if !ok {
		return agentproto.RollbackPreview{}, ErrSessionNotFound
	}
	keep := dropMessages(1)
	if id := strings.TrimSpace(beforeTurnID); id != "" {
		keep = keepBefore(id)
	}
	plan, err := s.planRollback(ctx, sess, proj, keep)
	if err != nil {
		return agentproto.RollbackPreview{}, err
	}
	out := agentproto.RollbackPreview{Messages: messagesIn(plan.dropped)}
	for _, cut := range plan.cuts {
		if cut.touched() && len(plan.kept) > 0 && !s.canBranch(sess, cut, plan) {
			out.Summary = true
		}
	}
	if len(plan.dropped) > 0 {
		out.Files = s.filesOf(sess.ID).preview(ctx, plan.droppedTurns())
	}
	return out, nil
}

func (s *Service) canBranch(sess agentproto.Session, cut agentCut, plan *rollbackPlan) bool {
	drv, ok := s.DriverForEngine(cut.engine)
	if !ok {
		return false
	}
	if hc, ok := drv.(SessionHistoryCutter); ok {
		hist, exact := hc.CutHistory(sess, plan.histories[cut.namespace], len(cut.kept))
		return exact || (hist.PendingNativeFork != nil && hist.PendingNativeFork.ResumeAt != "")
	}
	if s.canRewind(cut) {
		return true
	}
	if _, ok := drv.(SessionBranchDriver); !ok {
		return false
	}
	_, ok = branchPointFor(cut.oldThread, cut.kept, cut.dropped)
	return ok
}
