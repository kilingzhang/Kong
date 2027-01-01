package chat

import (
	"cmp"
	"context"
	"slices"
	"time"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

// The chats that belong to a chat, a schedule or a Bot, as the card and the
// pages of these list them (docs/specs/session-list.md 5). The archive stays on
// the computers: the app reads the part it shows.

// ownedArchive is what the archives hold of one owner.
type ownedArchive struct {
	// open and limit are what the answers were asked with: how many of the
	// owner's chats were outside the archive, and how many to send.
	open, limit int
	servers     []string
	asked       int
	// again is when a computer that failed to answer is asked once more.
	again time.Time
	parts map[string]ownedArchivePart
}

type ownedArchivePart struct {
	sessions []agentproto.Session
	total    int
}

// maxOwnedArchives is of how many owners the answers are kept.
const maxOwnedArchives = 48

// ownedArchiveRetry is how long a computer that failed to answer is left alone.
const ownedArchiveRetry = 20 * time.Second

// AgentOwnedChats returns the chats that belong to an owner, with up to archived
// of those in the archive. What the archive holds comes a moment later, when
// the computers have answered.
func (a *Controller) AgentOwnedChats(owner agentproto.SessionOwner, archived int) agentproto.OwnedChats {
	if owner.ID == "" {
		return agentproto.OwnedChats{}
	}
	out := agentproto.OwnedChats{Open: a.agentOwnedOpen(owner)}
	if archived <= 0 || a.gwMgr == nil {
		return out
	}
	st := a.ownedArchive(owner, len(out.Open), archived)
	for _, sid := range st.servers {
		part := st.parts[sid]
		out.ArchivedTotal += part.total
		for _, s := range part.sessions {
			if _, back := a.AgentFindSession(s.ID); back {
				out.ArchivedTotal--
				continue
			}
			out.Archived = append(out.Archived, s)
		}
	}
	slices.SortStableFunc(out.Archived, func(x, y agentproto.Session) int { return cmp.Compare(archivedAt(y), archivedAt(x)) })
	out.Archived = out.Archived[:min(len(out.Archived), archived)]
	return out
}

// AgentScheduleRuns returns the chats a schedule opened, the newest first and
// limit at most, and how many there are.
func (a *Controller) AgentScheduleRuns(taskID string, limit int) ([]agentproto.Session, int) {
	chats := a.AgentOwnedChats(agentproto.SessionOwner{Kind: agentproto.OwnerSchedule, ID: taskID}, limit)
	var runs []agentproto.Session
	for _, s := range chats.Open {
		if !s.IsSubagent() && s.Lineage.Kind != agentproto.LineageKindFlowNode {
			runs = append(runs, *s)
		}
	}
	slices.SortStableFunc(runs, func(x, y agentproto.Session) int { return cmp.Compare(y.CreatedAt, x.CreatedAt) })
	total := len(runs) + chats.ArchivedTotal
	runs = append(runs, chats.Archived...)
	return runs[:min(len(runs), limit)], total
}

func archivedAt(s agentproto.Session) int64 {
	if s.ArchivedAt == nil {
		return 0
	}
	return *s.ArchivedAt
}

func (a *Controller) agentOwnedOpen(owner agentproto.SessionOwner) []*agentproto.Session {
	rows := a.AgentSessionRows()
	dc := a.ensureIndexDerivedCache()
	if dc == nil {
		return nil
	}
	list, ok := dc.owned[owner]
	if !ok {
		list = rows.OwnedBy(owner)
		if dc.owned == nil {
			dc.owned = map[agentproto.SessionOwner][]*agentproto.Session{}
		}
		dc.owned[owner] = list
	}
	return list
}

// ownedArchive returns what is known of an owner's archived chats, and asks
// again when chats of it came or went, more are wanted, or another computer is
// in reach.
func (a *Controller) ownedArchive(owner agentproto.SessionOwner, open, limit int) *ownedArchive {
	st := a.ownedArchives[owner]
	if st == nil {
		if a.ownedArchives == nil || len(a.ownedArchives) >= maxOwnedArchives {
			a.ownedArchives = map[agentproto.SessionOwner]*ownedArchive{}
		}
		st = &ownedArchive{open: -1, parts: map[string]ownedArchivePart{}}
		a.ownedArchives[owner] = st
	}
	servers, failed := a.reachableServerIDs(), !st.again.IsZero() && time.Now().After(st.again)
	if !failed && st.open == open && st.limit >= limit && slices.Equal(st.servers, servers) {
		return st
	}
	st.open, st.limit, st.servers, st.again = open, max(st.limit, limit), servers, time.Time{}
	st.asked++
	asked, most := st.asked, st.limit
	for _, sid := range servers {
		a.gwMgr.RunAgentRPC(func() {
			sessions, total, err := a.gwMgr.ArchivedOf(context.Background(), sid, owner, most)
			a.AgentRunMain(func() {
				if st.asked != asked {
					return
				}
				if err != nil {
					st.again = time.Now().Add(ownedArchiveRetry)
					return
				}
				st.parts[sid] = ownedArchivePart{sessions, total}
				a.Host.InvalidateAllWindows()
			})
		})
	}
	return st
}

// reachableServerIDs are the computers that can answer now.
func (a *Controller) reachableServerIDs() []string {
	var out []string
	if a.gwMgr.HasControlBackendFor(kit.LocalServerID) {
		out = append(out, kit.LocalServerID)
	}
	for _, host := range a.gwMgr.RemoteHostsSnapshot() {
		if host.ID != kit.LocalServerID && !host.Disabled && a.gwMgr.HasControlBackendFor(host.ID) && !a.gwMgr.IsRemoteHostConfirmedOffline(host.ID) {
			out = append(out, host.ID)
		}
	}
	return out
}

// AgentOpenOwned opens a chat that belongs to something. One that works for a
// chat opens beside that chat when blockID shows it. One in the archive comes
// back first, until it settles again by itself.
func (a *Controller) AgentOpenOwned(sess agentproto.Session, blockID string) {
	open := func() {
		chat := ""
		if blk := a.Host.EnsureLayout().Blocks[blockID]; blk != nil {
			chat = blk.SessionID
		}
		switch {
		case sess.IsSubagent():
			a.Host.Companion().OpenSubagentPane(sess.ID, blockID)
		case chat != "" && agentproto.WorksForChat(&sess):
			a.Host.Companion().OpenHelperPane(sess.ID, chat, blockID)
		default:
			a.BindActivePaneToSession(sess.ID)
			return
		}
		a.RecordWorkspaceNav()
	}
	if _, ok := a.AgentFindSession(sess.ID); ok {
		open()
		return
	}
	a.AgentUnarchiveSessionWithDone(sess.ID, open)
}
