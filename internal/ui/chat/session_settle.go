package chat

import (
	"context"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

const (
	settleFamilyUndoToastID = "settle-family-undo"
	archiveUndoToastID      = "archive-undo"
)

type settleHostGroup struct {
	sid string
	ids []string
}

type settleRollbackSnapshot struct {
	found        bool
	prevSettled  *int64
	prevPinned   *int64
	prevPinOrder string
	prevUnread   bool
	prevAckedKey string
}

func buildSettleHostGroups(ids []string) []settleHostGroup {
	groups := make([]settleHostGroup, 0, 2)
	idxBySID := make(map[string]int, 2)
	for _, rawID := range ids {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		sid, _ := kit.SplitServerEntityID(id)
		if idx, ok := idxBySID[sid]; ok {
			groups[idx].ids = append(groups[idx].ids, id)
			continue
		}
		idxBySID[sid] = len(groups)
		groups = append(groups, settleHostGroup{sid: sid, ids: []string{id}})
	}
	return groups
}

func (a *Controller) applyLocalSessionSettled(ids []string, settled bool) map[string]settleRollbackSnapshot {
	snaps := make(map[string]settleRollbackSnapshot, len(ids))
	nowMs := time.Now().UnixMilli()
	anyMutated := false
	for _, id := range ids {
		var snap settleRollbackSnapshot
		a.mutateAgentIndexSession(id, func(s *agentproto.Session) bool {
			if !snap.found {
				snap.found = true
				snap.prevSettled = s.SettledAt
				snap.prevPinned = s.PinnedAt
				snap.prevPinOrder = s.PinOrderKey
				snap.prevUnread = s.HasUnread
				snap.prevAckedKey = s.AckedUnreadKey
			}
			if settled {
				t := nowMs
				s.SettledAt = &t
				s.PinnedAt = nil
				s.PinOrderKey = ""
				s.ClearUnread()
			} else {
				s.SettledAt = nil
			}
			return true
		})
		snaps[id] = snap
		if snap.found {
			anyMutated = true
		}
		if settled && a.State.SidebarShelves.KeepActiveUnreadSessionID == id {
			a.State.SidebarShelves.KeepActiveUnreadSessionID = ""
		}
	}
	if anyMutated {
		a.Host.MobileRuntime().SyncLiveActivity()
		a.Host.InvalidateAllWindows()
	}
	return snaps
}

func (a *Controller) restoreLocalSessionSettled(ids []string, snaps map[string]settleRollbackSnapshot) bool {
	restored := false
	for _, id := range ids {
		snap, ok := snaps[id]
		if !ok || !snap.found {
			continue
		}
		if a.mutateAgentIndexSession(id, func(s *agentproto.Session) bool {
			s.SettledAt = snap.prevSettled
			s.PinnedAt = snap.prevPinned
			s.PinOrderKey = snap.prevPinOrder
			s.HasUnread = snap.prevUnread
			s.AckedUnreadKey = snap.prevAckedKey
			return true
		}) {
			restored = true
		}
	}
	return restored
}

func (a *Controller) settleSessionHostGroup(
	group settleHostGroup,
	settled bool,
	snaps map[string]settleRollbackSnapshot,
	onSucceeded func(succeededIDs []string),
) {
	if len(group.ids) == 0 {
		return
	}
	gen := a.gwMgr.ServerGenFor(group.sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx := context.Background()

		var out struct {
			SettledIDs []string                  `json:"settled_ids,omitempty"`
			Index      *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		params := map[string]any{
			"session_id": group.ids[0],
			"settled":    settled,
		}
		if len(group.ids) > 1 || settled {
			params["session_ids"] = group.ids
		}
		_, err := a.gwMgr.CallAgentRPC(ctx, group.sid, "agent.session.settle", params, &out)

		var firstErr error
		var failedIDs, succeededIDs []string
		if err != nil {
			firstErr = err
			failedIDs = group.ids
		} else if len(group.ids) > 1 && len(out.SettledIDs) == 0 {
			// Fallback for older remote servers that ignore session_ids and omit settled_ids.
			succeededIDs = append(succeededIDs, group.ids[0])
			for _, extraID := range group.ids[1:] {
				var extraOut struct {
					Index *agentproto.IndexSnapshot `json:"index,omitempty"`
				}
				_, extraErr := a.gwMgr.CallAgentRPC(ctx, group.sid, "agent.session.settle", map[string]any{
					"session_id": extraID,
					"settled":    settled,
				}, &extraOut)
				if extraErr != nil {
					if firstErr == nil {
						firstErr = extraErr
					}
					failedIDs = append(failedIDs, extraID)
					continue
				}
				if extraOut.Index != nil {
					out.Index = extraOut.Index
				}
				succeededIDs = append(succeededIDs, extraID)
			}
		} else if len(out.SettledIDs) > 0 {
			succeededIDs = out.SettledIDs
		} else {
			succeededIDs = group.ids
		}

		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(group.sid) != gen {
				return
			}
			if out.Index != nil {
				a.gwMgr.RecordMutationAgentIndex(group.sid, out.Index)
			}
			if len(failedIDs) > 0 {
				if settled {
					a.Host.CloseToastID(settleFamilyUndoToastID)
				}
				if a.restoreLocalSessionSettled(failedIDs, snaps) {
					a.Host.MobileRuntime().SyncLiveActivity()
				}
			}
			if settled {
				for _, id := range succeededIDs {
					a.agentUnbindSessionPanes(id)
				}
			}
			if onSucceeded != nil && len(succeededIDs) > 0 {
				onSucceeded(succeededIDs)
			}
			if firstErr != nil {
				a.Host.QueueErrorToast(firstErr)
			}
			a.Host.InvalidateAllWindows()
		})
	})
}

func (a *Controller) undoSettledSessions(targetIDs []string, prevSnaps map[string]settleRollbackSnapshot) {
	if len(targetIDs) == 0 {
		return
	}
	undoSnaps := a.applyLocalSessionSettled(targetIDs, false)
	for _, group := range buildSettleHostGroups(targetIDs) {
		a.settleSessionHostGroup(group, false, undoSnaps, func(succeededIDs []string) {
			for _, id := range succeededIDs {
				if snap, ok := prevSnaps[id]; ok && snap.prevPinned != nil {
					a.AgentSetSessionPinned(id, true)
				}
			}
		})
	}
}

// rowsAmong counts the chats among ids that the list shows. Helpers go with
// theirs unseen.
func (a *Controller) rowsAmong(ids []string) int {
	rows, n := a.AgentSessionRows(), 0
	for _, id := range ids {
		if sess, ok := a.AgentFindSession(id); ok && rows.Has(&sess) {
			n++
		}
	}
	return max(n, 1)
}

// AgentSetSessionSettled marks sessionID settled (cascading to all active grouped child
// sessions under it) or reopens only sessionID when settled is false.
func (a *Controller) AgentSetSessionSettled(sessionID string, settled bool) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return
	}
	targetIDs := []string{sessionID}
	if settled {
		targetIDs = agentproto.ResolveSessionFamilySettleIDs(
			a.State.Index.Sessions,
			a.AgentSidebarSessionGroups(),
			sessionID,
		)
		if len(targetIDs) == 0 {
			return
		}
	}
	rows := a.rowsAmong(targetIDs)
	snaps := a.applyLocalSessionSettled(targetIDs, settled)
	// A slip of the thumb is easier than one of the mouse: on the phone one chat can
	// be taken back as well.
	if settled && (rows > 1 || a.Host.UsesPhoneSessionRoot()) {
		undone := false
		a.Host.QueueToastSpec(ui.Toast{
			ID:      settleFamilyUndoToastID,
			Type:    "success",
			Title:   a.Host.Msg().AgentSettledFamilyToast(rows),
			Action:  a.Host.Msg().AgentUndoAction(),
			Timeout: 6 * time.Second,
			OnAction: func() {
				if undone {
					return
				}
				undone = true
				a.undoSettledSessions(targetIDs, snaps)
			},
		})
	}
	for _, group := range buildSettleHostGroups(targetIDs) {
		a.settleSessionHostGroup(group, settled, snaps, nil)
	}
}

// AgentToggleSessionSettled toggles settled state on sessionID via AgentSetSessionSettled.
func (a *Controller) AgentToggleSessionSettled(sessionID string) {
	if sess, ok := a.AgentFindSession(sessionID); ok {
		a.AgentSetSessionSettled(sessionID, sess.SettledAt == nil)
	}
}

// AgentBatchSettleSessions settles multiple non-running sessions (and their grouped families)
// in one undoable batch.
func (a *Controller) AgentBatchSettleSessions(sessionIDs []string) {
	if len(sessionIDs) == 0 {
		return
	}
	seen := make(map[string]bool, len(sessionIDs)*2)
	targetIDs := make([]string, 0, len(sessionIDs))
	groups := a.AgentSidebarSessionGroups()
	for _, rawID := range sessionIDs {
		id := strings.TrimSpace(rawID)
		if id == "" || seen[id] {
			continue
		}
		sess, ok := a.AgentFindSession(id)
		if !ok || sess.SettledAt != nil || sess.HasActiveWork() {
			continue
		}
		familyIDs := agentproto.ResolveSessionFamilySettleIDs(a.State.Index.Sessions, groups, id)
		familyBusy := false
		for _, mid := range familyIDs {
			if m, mOK := a.AgentFindSession(mid); mOK && m.HasActiveWork() {
				familyBusy = true
				break
			}
		}
		if familyBusy {
			continue
		}
		for _, mid := range familyIDs {
			if mid == "" || seen[mid] {
				continue
			}
			if m, mOK := a.AgentFindSession(mid); !mOK || m.SettledAt != nil || m.HasActiveWork() {
				continue
			}
			seen[mid] = true
			targetIDs = append(targetIDs, mid)
		}
	}
	if len(targetIDs) == 0 {
		return
	}
	rows := a.rowsAmong(targetIDs)
	snaps := a.applyLocalSessionSettled(targetIDs, true)
	undone := false
	a.Host.QueueToastSpec(ui.Toast{
		ID:      settleFamilyUndoToastID,
		Type:    "success",
		Title:   a.Host.Msg().AgentSettledFamilyToast(rows),
		Action:  a.Host.Msg().AgentUndoAction(),
		Timeout: 6 * time.Second,
		OnAction: func() {
			if undone {
				return
			}
			undone = true
			a.undoSettledSessions(targetIDs, snaps)
		},
	})
	for _, group := range buildSettleHostGroups(targetIDs) {
		a.settleSessionHostGroup(group, true, snaps, nil)
	}
}
