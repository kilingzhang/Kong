package chat

import (
	"context"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
)

type unreadRollbackSnapshot struct {
	found        bool
	prevUnread   bool
	prevAckedKey string
	prevSettled  *int64
}

// archiveSessionHostGroup archives sessions of one computer. done, when set, gets
// those it archived.
func (a *Controller) archiveSessionHostGroup(group settleHostGroup, done func(ids []string)) {
	if len(group.ids) == 0 {
		return
	}
	a.gwMgr.EnsureServerReadyForAction(group.sid)
	gen := a.gwMgr.ServerGenFor(group.sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx := context.Background()

		var out struct {
			ArchivedIDs []string                  `json:"archived_ids,omitempty"`
			Index       *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		params := map[string]any{
			"session_id":  group.ids[0],
			"session_ids": group.ids,
		}
		_, err := a.gwMgr.CallAgentRPC(ctx, group.sid, "agent.session.archive", params, &out)

		var firstErr error
		var succeededIDs []string
		if err != nil {
			firstErr = err
		} else if len(group.ids) > 1 && len(out.ArchivedIDs) == 0 {
			succeededIDs = append(succeededIDs, group.ids[0])
			for _, extraID := range group.ids[1:] {
				var extraOut struct {
					Index *agentproto.IndexSnapshot `json:"index,omitempty"`
				}
				_, extraErr := a.gwMgr.CallAgentRPC(ctx, group.sid, "agent.session.archive", map[string]any{
					"session_id": extraID,
				}, &extraOut)
				if extraErr != nil {
					if firstErr == nil {
						firstErr = extraErr
					}
					continue
				}
				if extraOut.Index != nil {
					out.Index = extraOut.Index
				}
				succeededIDs = append(succeededIDs, extraID)
			}
		} else if len(out.ArchivedIDs) > 0 {
			succeededIDs = out.ArchivedIDs
		} else {
			succeededIDs = group.ids
		}

		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(group.sid) != gen {
				return
			}
			for _, id := range succeededIDs {
				a.AgentCleanupSessionPastedImages(id)
				a.Host.CloseTerminalsForSession(id)
			}
			if len(succeededIDs) > 0 {
				a.deletePersistedSessionDrafts(succeededIDs...)
				if done != nil {
					done(succeededIDs)
				}
			}
			if out.Index != nil {
				a.gwMgr.RecordMutationAgentIndex(group.sid, out.Index)
			}
			a.PruneStaleBlockSessions()
			a.SyncAgentAttachments()
			if firstErr != nil {
				a.Host.QueueErrorToast(firstErr)
			}
			a.Host.InvalidateAllWindows()
		})
	})
}

// AgentArchiveSession archives one session. The phone offers to take it back,
// for there a thumb slips easily.
func (a *Controller) AgentArchiveSession(sessionID string) {
	var done func([]string)
	if a.Host.UsesPhoneSessionRoot() {
		done = func(ids []string) {
			tx := a.Host.Msg()
			undone := false
			a.Host.QueueToastSpec(ui.Toast{
				ID: archiveUndoToastID, Type: "success", Title: tx.AgentArchivedToast(), Action: tx.AgentUndoAction(), Timeout: 6 * time.Second,
				OnAction: func() {
					if !undone {
						undone = true
						a.AgentUnarchiveSessions(ids)
					}
				},
			})
		}
	}
	a.archiveSessions([]string{sessionID}, done)
}

// AgentArchiveSessions archives all specified sessions, grouped by owning host.
func (a *Controller) AgentArchiveSessions(sessionIDs []string) { a.archiveSessions(sessionIDs, nil) }

func (a *Controller) archiveSessions(sessionIDs []string, done func(ids []string)) {
	groups := buildSettleHostGroups(sessionIDs)
	if len(groups) == 0 {
		return
	}
	if v := a.Host.Voice(); v != nil {
		v.StopAllAudioAndRecording()
	}
	for _, group := range groups {
		a.archiveSessionHostGroup(group, done)
	}
}

func (a *Controller) unarchiveSessionHostGroup(group settleHostGroup) {
	if len(group.ids) == 0 {
		return
	}
	a.gwMgr.EnsureServerReadyForAction(group.sid)
	gen := a.gwMgr.ServerGenFor(group.sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx := context.Background()

		var out struct {
			UnarchivedIDs []string                  `json:"unarchived_ids,omitempty"`
			Index         *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		params := map[string]any{
			"session_id": group.ids[0],
		}
		if len(group.ids) > 1 {
			params["session_ids"] = group.ids
		}
		_, err := a.gwMgr.CallAgentRPC(ctx, group.sid, "agent.session.unarchive", params, &out)

		var firstErr error
		if err != nil {
			firstErr = err
		} else if len(group.ids) > 1 && len(out.UnarchivedIDs) == 0 {
			for _, extraID := range group.ids[1:] {
				var extraOut struct {
					Index *agentproto.IndexSnapshot `json:"index,omitempty"`
				}
				_, extraErr := a.gwMgr.CallAgentRPC(ctx, group.sid, "agent.session.unarchive", map[string]any{
					"session_id": extraID,
				}, &extraOut)
				if extraErr != nil {
					if firstErr == nil {
						firstErr = extraErr
					}
					continue
				}
				if extraOut.Index != nil {
					out.Index = extraOut.Index
				}
			}
		}

		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(group.sid) != gen {
				return
			}
			if out.Index != nil {
				a.gwMgr.RecordMutationAgentIndex(group.sid, out.Index)
			}
			if firstErr != nil {
				a.Host.QueueErrorToast(firstErr)
			}
			a.Host.InvalidateAllWindows()
		})
	})
}

// AgentUnarchiveSessions restores archived sessions in batch per owning host.
func (a *Controller) AgentUnarchiveSessions(sessionIDs []string) {
	for _, group := range buildSettleHostGroups(sessionIDs) {
		a.unarchiveSessionHostGroup(group)
	}
}

func (a *Controller) applyLocalClearSessionsUnread(ids []string) (map[string]unreadRollbackSnapshot, string) {
	snaps := make(map[string]unreadRollbackSnapshot, len(ids))
	prevKeepActive := a.State.SidebarShelves.KeepActiveUnreadSessionID
	anyMutated := false
	for _, id := range ids {
		var snap unreadRollbackSnapshot
		a.mutateAgentIndexSession(id, func(s *agentproto.Session) bool {
			if !snap.found {
				snap.found = true
				snap.prevUnread = s.HasUnread
				snap.prevAckedKey = s.AckedUnreadKey
				snap.prevSettled = s.SettledAt
			}
			return s.ClearUnread()
		})
		snaps[id] = snap
		if snap.found {
			anyMutated = true
		}
		if a.State.SidebarShelves.KeepActiveUnreadSessionID == id {
			a.State.SidebarShelves.KeepActiveUnreadSessionID = ""
		}
	}
	if anyMutated {
		a.Host.MobileRuntime().SyncLiveActivity()
		a.Host.InvalidateAllWindows()
	}
	return snaps, prevKeepActive
}

func (a *Controller) clearUnreadHostGroup(
	group settleHostGroup,
	snaps map[string]unreadRollbackSnapshot,
	prevKeepActive string,
) {
	if len(group.ids) == 0 {
		return
	}
	gen := a.gwMgr.ServerGenFor(group.sid)
	a.gwMgr.RunAgentRPC(func() {
		ctx := context.Background()

		var out struct {
			UpdatedIDs []string                  `json:"updated_ids,omitempty"`
			Index      *agentproto.IndexSnapshot `json:"index,omitempty"`
		}
		params := map[string]any{
			"session_id": group.ids[0],
			"unread":     false,
		}
		if len(group.ids) > 1 {
			params["session_ids"] = group.ids
		}
		_, err := a.gwMgr.CallAgentRPC(ctx, group.sid, "agent.session.unread", params, &out)

		var firstErr error
		var failedIDs []string
		if err != nil {
			firstErr = err
			failedIDs = group.ids
		} else if len(group.ids) > 1 && len(out.UpdatedIDs) == 0 {
			for _, extraID := range group.ids[1:] {
				var extraOut struct {
					Index *agentproto.IndexSnapshot `json:"index,omitempty"`
				}
				_, extraErr := a.gwMgr.CallAgentRPC(ctx, group.sid, "agent.session.unread", map[string]any{
					"session_id": extraID,
					"unread":     false,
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
			}
		}

		a.AgentRunMain(func() {
			if a.gwMgr.ServerGenFor(group.sid) != gen {
				return
			}
			if out.Index != nil {
				a.gwMgr.RecordMutationAgentIndex(group.sid, out.Index)
			}
			if len(failedIDs) > 0 {
				restored := false
				for _, id := range failedIDs {
					if id == prevKeepActive {
						a.State.SidebarShelves.KeepActiveUnreadSessionID = prevKeepActive
					}
					snap := snaps[id]
					if !snap.found {
						continue
					}
					if a.mutateAgentIndexSession(id, func(s *agentproto.Session) bool {
						s.HasUnread = snap.prevUnread
						s.AckedUnreadKey = snap.prevAckedKey
						s.SettledAt = snap.prevSettled
						return true
					}) {
						restored = true
					}
				}
				if restored {
					a.Host.MobileRuntime().SyncLiveActivity()
				}
			}
			if firstErr != nil {
				a.Host.QueueErrorToast(firstErr)
			}
			a.Host.InvalidateAllWindows()
		})
	})
}

// AgentClearSessionsUnread clears unread markers across sessionID and any grouped unread children.
func (a *Controller) AgentClearSessionsUnread(sessionID string) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return
	}
	targetIDs := agentproto.ResolveSessionFamilyUnreadIDs(
		a.State.Index.Sessions,
		a.AgentSidebarSessionGroups(),
		sessionID,
	)
	if len(targetIDs) == 0 {
		targetIDs = []string{sessionID}
	}
	snaps, prevKeepActive := a.applyLocalClearSessionsUnread(targetIDs)
	for _, group := range buildSettleHostGroups(targetIDs) {
		a.clearUnreadHostGroup(group, snaps, prevKeepActive)
	}
}
