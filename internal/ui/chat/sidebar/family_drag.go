package sidebar

import (
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
)

// SessionDragRef identifies a dragged sidebar session card across local and remote hosts.
type SessionDragRef interface {
	SidebarDragIdentity() (rawID, serverOrHostID string)
}

// SidebarGroupMutation describes a validated session folder group or detach update.
type SidebarGroupMutation struct {
	ChildID       string
	RawChildID    string
	OverrideValue string
	TargetID      string
	UnpinChild    bool
}

func rawSessionID(sessionID string) string {
	_, raw := kit.SplitServerEntityID(strings.TrimSpace(sessionID))
	return strings.TrimSpace(raw)
}

func findSessionByID(sessions []agentproto.Session, id string) (agentproto.Session, bool) {
	for i := range sessions {
		if sessions[i].ID == id {
			return sessions[i], true
		}
	}
	return agentproto.Session{}, false
}

func buildRawSessionMap(sessions []agentproto.Session) map[string]agentproto.Session {
	byRaw := make(map[string]agentproto.Session, len(sessions))
	for _, sess := range sessions {
		raw := rawSessionID(sess.ID)
		if raw == "" {
			continue
		}
		if existing, ok := byRaw[raw]; ok && !existing.IsHiddenChild() && sess.IsHiddenChild() {
			continue
		}
		byRaw[raw] = sess
	}
	return byRaw
}

func effectiveParentRawStep(cur agentproto.Session, overrides map[string]string, byRaw map[string]agentproto.Session) string {
	if cur.IsHiddenChild() {
		if pid := rawSessionID(cur.Lineage.ParentSessionID); pid != "" && pid != rawSessionID(cur.ID) {
			return pid
		}
		return rawSessionID(cur.FolderParentID())
	}
	rawCur := rawSessionID(cur.ID)
	if ov, hasOv := overrides[rawCur]; hasOv {
		ov = strings.TrimSpace(ov)
		if ov == "" || ov == kongproto.SidebarSessionGroupDetached {
			return ""
		}
		rawTarget := rawSessionID(ov)
		if rawTarget == "" || rawTarget == rawCur {
			return ""
		}
		if _, exists := byRaw[rawTarget]; exists {
			return rawTarget
		}
		return ""
	}
	return rawSessionID(cur.FolderParentID())
}

// SidebarGroupCreatesCycle reports whether assigning rawChild under rawTarget would create a cycle.
func SidebarGroupCreatesCycle(sessions []agentproto.Session, overrides map[string]string, rawChild, rawTarget string) bool {
	rawChild = strings.TrimSpace(rawChild)
	rawTarget = strings.TrimSpace(rawTarget)
	if rawChild == "" || rawTarget == "" || rawChild == rawTarget {
		return true
	}
	byRaw := buildRawSessionMap(sessions)
	curRaw := rawTarget
	visited := map[string]bool{rawTarget: true}
	for {
		curSess, hasCur := byRaw[curRaw]
		var parentRaw string
		if hasCur {
			parentRaw = effectiveParentRawStep(curSess, overrides, byRaw)
		} else if ov := strings.TrimSpace(overrides[curRaw]); ov != "" && ov != kongproto.SidebarSessionGroupDetached {
			parentRaw = rawSessionID(ov)
		}
		if parentRaw == "" {
			return false
		}
		if parentRaw == rawChild {
			return true
		}
		if visited[parentRaw] {
			return false
		}
		visited[parentRaw] = true
		curRaw = parentRaw
	}
}

// ResolveSidebarSessionGroupMutation validates and computes the override mutation for grouping or detaching a session.
func ResolveSidebarSessionGroupMutation(
	sessions []agentproto.Session,
	overrides map[string]string,
	childSessionID, targetParentSessionID string,
) (SidebarGroupMutation, bool) {
	child, ok := findSessionByID(sessions, childSessionID)
	if !ok || child.IsHiddenChild() {
		return SidebarGroupMutation{}, false
	}
	rawChild := rawSessionID(child.ID)
	if rawChild == "" {
		return SidebarGroupMutation{}, false
	}
	autoParentRaw := rawSessionID(child.FolderParentID())
	if strings.TrimSpace(targetParentSessionID) == "" {
		val := ""
		if autoParentRaw != "" && autoParentRaw != rawChild {
			val = kongproto.SidebarSessionGroupDetached
		}
		return SidebarGroupMutation{
			ChildID:       child.ID,
			RawChildID:    rawChild,
			OverrideValue: val,
		}, true
	}
	target, ok := findSessionByID(sessions, targetParentSessionID)
	if !ok || target.IsHiddenChild() || (child.SettledAt != nil) != (target.SettledAt != nil) {
		return SidebarGroupMutation{}, false
	}
	rawTarget := rawSessionID(target.ID)
	if rawTarget == "" || rawTarget == rawChild || SidebarGroupCreatesCycle(sessions, overrides, rawChild, rawTarget) {
		return SidebarGroupMutation{}, false
	}
	val := rawTarget
	if autoParentRaw == rawTarget {
		val = ""
	}
	return SidebarGroupMutation{
		ChildID:       child.ID,
		RawChildID:    rawChild,
		OverrideValue: val,
		TargetID:      target.ID,
		UnpinChild:    child.PinnedAt != nil,
	}, true
}

func (ctl *Controller) resolveDragRefSessionID(ref SessionDragRef) string {
	if ref == nil {
		return ""
	}
	rawID, serverOrHostID := ref.SidebarDragIdentity()
	rawID = strings.TrimSpace(rawID)
	if rawID == "" {
		return ""
	}
	if id := ctl.h.ResolveSessionDragTarget(rawID, serverOrHostID); id != "" {
		return id
	}
	for _, sess := range ctl.h.IndexSessions() {
		if rawSessionID(sess.ID) == rawID {
			return sess.ID
		}
	}
	return rawID
}

func (ctl *Controller) isGroupedChildSession(sessionID string) (rootID string, ok bool) {
	if sessionID == "" {
		return "", false
	}
	cache := &ctl.shelves.SidebarBucketsCache
	if !cache.Valid || cache.Sig != ctl.BucketsSignature() {
		ctl.FamilyBuckets(time.Now())
	}
	for _, bucket := range [][]SessionFamily{
		cache.WorkingFamilies,
		cache.PinnedFamilies,
		cache.RecentsAllFamilies,
		cache.ScheduledFamilies,
		cache.SettledFamilies,
	} {
		for i := range bucket {
			fam := &bucket[i]
			for j := range fam.Children {
				if fam.Children[j].ID == sessionID {
					return fam.Parent.ID, true
				}
			}
		}
	}
	return "", false
}

func (ctl *Controller) canDropSessionIntoFamily(draggedID, targetRootID string) bool {
	if draggedID == "" || targetRootID == "" || draggedID == targetRootID {
		return false
	}
	sessions := ctl.h.IndexSessions()
	child, okChild := findSessionByID(sessions, draggedID)
	target, okTarget := findSessionByID(sessions, targetRootID)
	if !okChild || !okTarget || child.IsHiddenChild() || target.IsHiddenChild() {
		return false
	}
	if (child.SettledAt != nil) != (target.SettledAt != nil) {
		return false
	}
	if curRoot, grouped := ctl.isGroupedChildSession(draggedID); grouped && curRoot == targetRootID {
		return false
	}
	rawChild := rawSessionID(child.ID)
	rawTarget := rawSessionID(target.ID)
	if rawChild == "" || rawTarget == "" || rawChild == rawTarget {
		return false
	}
	return !SidebarGroupCreatesCycle(sessions, ctl.h.SidebarSessionGroups(), rawChild, rawTarget)
}

func (ctl *Controller) ensureFamilyExpanded(parentID string) {
	if parentID == "" {
		return
	}
	if ctl.shelves.FamilyExpanded == nil {
		ctl.shelves.FamilyExpanded = make(map[string]bool)
	}
	ctl.shelves.FamilyExpanded[parentID] = true
}
