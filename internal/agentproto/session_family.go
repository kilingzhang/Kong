package agentproto

import (
	"slices"
	"strings"

	"kong/internal/kongproto"
)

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

func stepSessionFamilyParentID(cur Session, overrides map[string]string, rawToFullID map[string]string) string {
	if cur.IsHiddenChild() {
		if pid := strings.TrimSpace(cur.Lineage.ParentSessionID); pid != "" && pid != cur.ID {
			return pid
		}
		return cur.SidebarGroupParentID()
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
	return cur.SidebarGroupParentID()
}

func buildRawSessionIDMap(allByID map[string]Session) map[string]string {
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
func BuildSessionFamilies(pool []Session, allByID map[string]Session, overrides map[string]string, detachPinnedChild bool) []SessionFamily {
	if len(pool) == 0 {
		return nil
	}
	inPool := make(map[string]Session, len(pool))
	rawToFullID := buildRawSessionIDMap(allByID)
	for _, sess := range pool {
		inPool[sess.ID] = sess
		if raw := rawSessionEntityID(sess.ID); raw != "" {
			rawToFullID[raw] = sess.ID
		}
	}
	resolveRoot := func(sess Session) string {
		path := []string{sess.ID}
		visited := map[string]bool{sess.ID: true}
		cur := sess
		for {
			pid := stepSessionFamilyParentID(cur, overrides, rawToFullID)
			if pid == "" || visited[pid] {
				break
			}
			visited[pid] = true
			if _, ok := inPool[pid]; ok {
				path = append(path, pid)
			}
			parentSess, ok := allByID[pid]
			if !ok {
				break
			}
			cur = parentSess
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

	rootIDs := make([]string, 0, len(pool))
	byRoot := make(map[string]*SessionFamily, len(pool))
	ensureRoot := func(rootSess Session) *SessionFamily {
		if fam, ok := byRoot[rootSess.ID]; ok {
			return fam
		}
		fam := &SessionFamily{Parent: rootSess}
		byRoot[rootSess.ID] = fam
		rootIDs = append(rootIDs, rootSess.ID)
		return fam
	}

	for _, sess := range pool {
		rootID := resolveRoot(sess)
		fam := ensureRoot(inPool[rootID])
		if rootID != sess.ID {
			fam.Children = append(fam.Children, sess)
		}
	}

	out := make([]SessionFamily, 0, len(rootIDs))
	for _, rid := range rootIDs {
		out = append(out, *byRoot[rid])
	}
	return out
}

// ResolveSessionFamilySettleIDs returns sessionID followed by all active visible child
// sessions grouped under it so settling a parent settles its grouped family together.
func ResolveSessionFamilySettleIDs(allSessions []Session, overrides map[string]string, sessionID string) []string {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil
	}
	allByID := make(map[string]Session, len(allSessions))
	activePool := make([]Session, 0, len(allSessions))
	for _, sess := range allSessions {
		if sess.ArchivedAt != nil {
			continue
		}
		allByID[sess.ID] = sess
		if sess.IsHiddenChild() || sess.SettledAt != nil {
			continue
		}
		activePool = append(activePool, sess)
	}
	return collectFamilyMemberIDs(BuildSessionFamilies(activePool, allByID, overrides, true), sessionID)
}

// ResolveSessionFamilyArchiveIDs returns sessionID followed by visible child sessions
// currently grouped with it in the same shelf pool (active or settled).
func ResolveSessionFamilyArchiveIDs(allSessions []Session, overrides map[string]string, sessionID string) []string {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil
	}
	allByID := make(map[string]Session, len(allSessions))
	activePool := make([]Session, 0, len(allSessions))
	settledPool := make([]Session, 0, 16)
	for _, sess := range allSessions {
		if sess.ArchivedAt != nil {
			continue
		}
		allByID[sess.ID] = sess
		if sess.IsHiddenChild() {
			continue
		}
		if sess.SettledAt != nil {
			settledPool = append(settledPool, sess)
		} else {
			activePool = append(activePool, sess)
		}
	}
	if target, ok := allByID[sessionID]; ok && target.SettledAt != nil {
		return collectFamilyMemberIDs(BuildSessionFamilies(settledPool, allByID, overrides, false), sessionID)
	}
	return collectFamilyMemberIDs(BuildSessionFamilies(activePool, allByID, overrides, true), sessionID)
}

// ResolveSessionFamilyUnreadIDs returns sessionID and any grouped child sessions in
// its current shelf family that currently have HasUnread set.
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
	allByID := make(map[string]Session, len(activeSessions)+len(archivedSessions))
	for _, sess := range activeSessions {
		if sess.ID != "" {
			allByID[sess.ID] = sess
		}
	}
	archivedPool := make([]Session, 0, len(archivedSessions))
	for _, sess := range archivedSessions {
		if sess.ID == "" {
			continue
		}
		allByID[sess.ID] = sess
		if !sess.IsHiddenChild() {
			archivedPool = append(archivedPool, sess)
		}
	}
	return collectFamilyMemberIDs(BuildSessionFamilies(archivedPool, allByID, overrides, false), sessionID)
}

// ResolveSessionFamilyActiveChildIDs returns all non-archived visible child session IDs
// whose non-detached ancestor chain reaches parentID (spanning settled/unsettled boundaries).
func ResolveSessionFamilyActiveChildIDs(allSessions []Session, overrides map[string]string, parentID string) []string {
	parentID = strings.TrimSpace(parentID)
	if parentID == "" {
		return nil
	}
	allByID := make(map[string]Session, len(allSessions))
	for _, sess := range allSessions {
		if sess.ArchivedAt != nil || sess.ID == "" {
			continue
		}
		allByID[sess.ID] = sess
	}
	parentSess, ok := allByID[parentID]
	if !ok {
		return nil
	}
	parentPinned := parentSess.PinnedAt != nil
	rawToFullID := buildRawSessionIDMap(allByID)
	var children []string
	for _, sess := range allSessions {
		if sess.ArchivedAt != nil || sess.IsHiddenChild() || sess.ID == "" || sess.ID == parentID {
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
