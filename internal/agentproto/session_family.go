package agentproto

import (
	"slices"
	"strings"

	"kong/internal/kongproto"
)

// Folders are what the user put together: the copies of a chat, and chats they
// dragged onto one another. What works for a chat is in the chat's own row
// (RowsOf) and goes with it.

// SessionFamily groups a visible parent session with its grouped visible child sessions.
type SessionFamily struct {
	Parent   Session
	Children []Session
}

func rawSessionEntityID(sessionID string) string {
	s := strings.TrimSpace(sessionID)
	if !strings.HasPrefix(s, "@") {
		return s
	}
	slash := strings.IndexByte(s, '/')
	if slash <= 1 || slash >= len(s)-1 {
		return s
	}
	return strings.TrimSpace(s[slash+1:])
}

func stepSessionFamilyParentID(cur *Session, overrides map[string]string, rawToFullID map[string]string) string {
	if cur.IsHiddenChild() {
		if pid := strings.TrimSpace(cur.Lineage.ParentSessionID); pid != "" && pid != cur.ID {
			return pid
		}
		return cur.FolderParentID()
	}
	rawCur := rawSessionEntityID(cur.ID)
	if ov, hasOv := overrides[rawCur]; hasOv {
		ov = strings.TrimSpace(ov)
		if ov == "" || ov == kongproto.SidebarSessionGroupDetached {
			return ""
		}
		rawTarget := rawSessionEntityID(ov)
		if rawTarget == "" || rawTarget == rawCur {
			return ""
		}
		if fullID, ok := rawToFullID[rawTarget]; ok && fullID != cur.ID {
			return fullID
		}
		return ""
	}
	return cur.FolderParentID()
}

func buildRawSessionIDMap(allByID map[string]*Session) map[string]string {
	rawToFullID := make(map[string]string, len(allByID))
	for id, sess := range allByID {
		raw := rawSessionEntityID(id)
		if raw == "" {
			continue
		}
		if existingID, ok := rawToFullID[raw]; ok {
			if existing := allByID[existingID]; !existing.IsHiddenChild() && sess.IsHiddenChild() {
				continue
			}
		}
		rawToFullID[raw] = id
	}
	return rawToFullID
}

func collectFamilyMemberIDs(families []SessionFamily, sessionID string) []string {
	for i := range families {
		if families[i].Parent.ID != sessionID {
			continue
		}
		out := make([]string, 0, 1+len(families[i].Children))
		out = append(out, families[i].Parent.ID)
		for j := range families[i].Children {
			cid := families[i].Children[j].ID
			if cid != "" && !slices.Contains(out, cid) {
				out = append(out, cid)
			}
		}
		return out
	}
	return []string{sessionID}
}

// BuildSessionFamilies groups pool sessions under their highest visible ancestor in pool,
// honoring manual SidebarSessionGroups overrides and optional pinned-child detachment.
// pool and allByID point at the caller's sessions, so a large index is walked
// without copying it; each grouped session is copied once, into the result.
func BuildSessionFamilies(pool []*Session, allByID map[string]*Session, overrides map[string]string, detachPinnedChild bool) []SessionFamily {
	if len(pool) == 0 {
		return nil
	}
	inPool := make(map[string]*Session, len(pool))
	rawToFullID := buildRawSessionIDMap(allByID)
	for _, sess := range pool {
		inPool[sess.ID] = sess
		if raw := rawSessionEntityID(sess.ID); raw != "" {
			rawToFullID[raw] = sess.ID
		}
	}
	// path and visited are reused across sessions; most sessions have no
	// parent and return before touching them.
	var path []string
	visited := make(map[string]bool)
	resolveRoot := func(sess *Session) string {
		pid := stepSessionFamilyParentID(sess, overrides, rawToFullID)
		if pid == "" || pid == sess.ID {
			return sess.ID
		}
		path = append(path[:0], sess.ID)
		clear(visited)
		visited[sess.ID] = true
		for pid != "" && !visited[pid] {
			visited[pid] = true
			if _, ok := inPool[pid]; ok {
				path = append(path, pid)
			}
			parent, ok := allByID[pid]
			if !ok {
				break
			}
			pid = stepSessionFamilyParentID(parent, overrides, rawToFullID)
		}
		rootID := path[len(path)-1]
		if detachPinnedChild && inPool[rootID].PinnedAt == nil {
			for i := len(path) - 2; i >= 0; i-- {
				if inPool[path[i]].PinnedAt != nil {
					return path[i]
				}
			}
		}
		return rootID
	}

	out := make([]SessionFamily, 0, len(pool))
	famIndex := make(map[string]int, len(pool))
	for _, sess := range pool {
		rootID := resolveRoot(sess)
		idx, ok := famIndex[rootID]
		if !ok {
			idx = len(out)
			famIndex[rootID] = idx
			out = append(out, SessionFamily{Parent: *inPool[rootID]})
		}
		if rootID != sess.ID {
			out[idx].Children = append(out[idx].Children, *sess)
		}
	}
	return out
}

// sessionFamilyIndex points every session with an ID in each list at its
// entry, later lists overriding earlier ones, for BuildSessionFamilies.
func sessionFamilyIndex(lists ...[]Session) map[string]*Session {
	n := 0
	for _, list := range lists {
		n += len(list)
	}
	byID := make(map[string]*Session, n)
	for _, list := range lists {
		for i := range list {
			if list[i].ID != "" {
				byID[list[i].ID] = &list[i]
			}
		}
	}
	return byID
}

// ResolveSessionFamilySettleIDs returns sessionID followed by the open chats of
// its folder, and what works for them. A helper that is at work or asks the user
// stays open, and settles by itself once it is done.
func ResolveSessionFamilySettleIDs(allSessions []Session, overrides map[string]string, sessionID string) []string {
	return familyIDs(allSessions, overrides, sessionID, false, func(s *Session) bool {
		return s.SettledAt == nil && !s.HasActiveWork() && !needsUser(s)
	})
}

// ResolveSessionFamilyArchiveIDs returns sessionID followed by the chats of its
// folder in the same shelf (active or settled), and all that works for them.
func ResolveSessionFamilyArchiveIDs(allSessions []Session, overrides map[string]string, sessionID string) []string {
	return familyIDs(allSessions, overrides, sessionID, true, func(*Session) bool { return true })
}

// familyIDs is a chat, its folder in its shelf, and those in the rows of these
// that takes picks. A chat without a row has no folder. Settled chats have one
// only when settled is set.
func familyIDs(allSessions []Session, overrides map[string]string, sessionID string, settled bool, takes func(*Session) bool) []string {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil
	}
	rows := RowsOf(allSessions)
	target := rows.byID[sessionID]
	if target == nil {
		return []string{sessionID}
	}
	ids := []string{sessionID}
	if rows.Has(target) && (target.SettledAt == nil || settled) {
		pool := make([]*Session, 0, len(rows.order))
		for _, id := range rows.order {
			if s := rows.byID[id]; rows.Has(s) && (s.SettledAt == nil) == (target.SettledAt == nil) {
				pool = append(pool, s)
			}
		}
		ids = collectFamilyMemberIDs(BuildSessionFamilies(pool, rows.byID, overrides, target.SettledAt == nil), sessionID)
	}
	for _, id := range slices.Clone(ids) {
		for _, s := range rows.InRow(id) {
			if !s.IsSubagent() && takes(s) && !slices.Contains(ids, s.ID) {
				ids = append(ids, s.ID)
			}
		}
	}
	return ids
}

// ResolveSessionFamilyUnreadIDs returns those of sessionID, its folder and what is
// in their rows that currently have HasUnread set.
func ResolveSessionFamilyUnreadIDs(allSessions []Session, overrides map[string]string, sessionID string) []string {
	memberIDs := ResolveSessionFamilyArchiveIDs(allSessions, overrides, sessionID)
	if len(memberIDs) == 0 {
		return nil
	}
	unreadByID := make(map[string]bool, len(allSessions))
	for _, sess := range allSessions {
		if sess.ArchivedAt == nil && sess.HasUnread {
			unreadByID[sess.ID] = true
		}
	}
	var out []string
	for _, id := range memberIDs {
		if unreadByID[id] {
			out = append(out, id)
		}
	}
	return out
}

// ResolveArchivedSessionFamilyUnarchiveIDs returns sessionID followed by archived visible
// child sessions grouped under it so restoring a parent can offer restoring its children.
func ResolveArchivedSessionFamilyUnarchiveIDs(archivedSessions, activeSessions []Session, overrides map[string]string, sessionID string) []string {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil
	}
	allByID := sessionFamilyIndex(activeSessions, archivedSessions)
	archivedPool := make([]*Session, 0, len(archivedSessions))
	for i := range archivedSessions {
		sess := &archivedSessions[i]
		if sess.ID != "" && InUserList(sess) {
			archivedPool = append(archivedPool, sess)
		}
	}
	return collectFamilyMemberIDs(BuildSessionFamilies(archivedPool, allByID, overrides, false), sessionID)
}

// ResolveSessionFamilyActiveChildIDs returns the IDs of all chats that are not in
// the archive and that are in the folder of parentID, settled or not, or work for
// it.
func ResolveSessionFamilyActiveChildIDs(allSessions []Session, overrides map[string]string, parentID string) []string {
	parentID = strings.TrimSpace(parentID)
	if parentID == "" {
		return nil
	}
	allByID := make(map[string]*Session, len(allSessions))
	for i := range allSessions {
		if sess := &allSessions[i]; sess.ArchivedAt == nil && sess.ID != "" {
			allByID[sess.ID] = sess
		}
	}
	parentSess, ok := allByID[parentID]
	if !ok {
		return nil
	}
	parentPinned := parentSess.PinnedAt != nil
	rawToFullID := buildRawSessionIDMap(allByID)
	var children []string
	for _, s := range RowsOf(allSessions).InRow(parentID) {
		if !s.IsSubagent() {
			children = append(children, s.ID)
		}
	}
	for i := range allSessions {
		sess := &allSessions[i]
		if sess.ArchivedAt != nil || !InUserList(sess) || sess.ID == "" || sess.ID == parentID {
			continue
		}
		if !parentPinned && sess.PinnedAt != nil {
			continue
		}
		cur := sess
		visited := map[string]bool{sess.ID: true}
		matched := false
		for {
			pid := stepSessionFamilyParentID(cur, overrides, rawToFullID)
			if pid == "" || visited[pid] {
				break
			}
			visited[pid] = true
			anc, exists := allByID[pid]
			if !exists {
				break
			}
			if pid == parentID {
				matched = true
				break
			}
			if !parentPinned && anc.PinnedAt != nil {
				break
			}
			cur = anc
		}
		if matched && !slices.Contains(children, sess.ID) {
			children = append(children, sess.ID)
		}
	}
	return children
}
