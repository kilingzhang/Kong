package sidebar

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// SessionDragRef identifies a dragged sidebar session card across local and remote hosts.
type SessionDragRef interface {
	SidebarDragIdentity() (rawID, serverOrHostID string)
}

type sidebarRowRole int

const (
	rowRoleDefault sidebarRowRole = iota
	rowStandalone
	rowFamilyParent
	rowFamilyChild
)

type sidebarDragFrame struct {
	isDraggingAny    bool
	activeSessionID  string
	sourceRootID     string
	hoverCollapsedID string
	listDetachOver   bool
}

// SidebarGroupMutation describes a validated session folder group or detach update.
type SidebarGroupMutation struct {
	ChildID       string
	RawChildID    string
	OverrideValue string
	TargetID      string
	UnpinChild    bool
}

const sidebarSpringExpandDelay = 450 * time.Millisecond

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
	for _, s := range sessions {
		raw := rawSessionID(s.ID)
		if raw == "" {
			continue
		}
		if existing, ok := byRaw[raw]; ok && !existing.IsHiddenChild() && s.IsHiddenChild() {
			continue
		}
		byRaw[raw] = s
	}
	return byRaw
}

func effectiveParentRawStep(cur agentproto.Session, overrides map[string]string, byRaw map[string]agentproto.Session) string {
	if cur.IsHiddenChild() {
		if pid := rawSessionID(cur.Lineage.ParentSessionID); pid != "" && pid != rawSessionID(cur.ID) {
			return pid
		}
		return rawSessionID(cur.SidebarGroupParentID())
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
	return rawSessionID(cur.SidebarGroupParentID())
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
	autoParentRaw := rawSessionID(child.SidebarGroupParentID())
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

func (s *Controller) resolveDragRefSessionID(ref SessionDragRef) string {
	if ref == nil {
		return ""
	}
	rawID, serverOrHostID := ref.SidebarDragIdentity()
	rawID = strings.TrimSpace(rawID)
	if rawID == "" {
		return ""
	}
	if id := s.h.ResolveSessionDragTarget(rawID, serverOrHostID); id != "" {
		return id
	}
	if cur := s.shelves.Drag.SessionID; cur != "" && rawSessionID(cur) == rawID {
		return cur
	}
	for _, sess := range s.h.IndexSessions() {
		if rawSessionID(sess.ID) == rawID {
			return sess.ID
		}
	}
	return rawID
}

func (s *Controller) isGroupedChildSession(sessionID string) (rootID string, ok bool) {
	if sessionID == "" {
		return "", false
	}
	cache := &s.shelves.SidebarBucketsCache
	if !cache.Valid || cache.Sig != s.BucketsSignature() {
		s.FamilyBuckets(time.Now())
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

func (s *Controller) canDropSessionIntoFamily(draggedID, targetRootID string) bool {
	if draggedID == "" || targetRootID == "" || draggedID == targetRootID {
		return false
	}
	sessions := s.h.IndexSessions()
	child, okChild := findSessionByID(sessions, draggedID)
	target, okTarget := findSessionByID(sessions, targetRootID)
	if !okChild || !okTarget || child.IsHiddenChild() || target.IsHiddenChild() {
		return false
	}
	if (child.SettledAt != nil) != (target.SettledAt != nil) {
		return false
	}
	if curRoot, grouped := s.isGroupedChildSession(draggedID); grouped && curRoot == targetRootID {
		return false
	}
	rawChild := rawSessionID(child.ID)
	rawTarget := rawSessionID(target.ID)
	if rawChild == "" || rawTarget == "" || rawChild == rawTarget {
		return false
	}
	return !SidebarGroupCreatesCycle(sessions, s.h.SidebarSessionGroups(), rawChild, rawTarget)
}

func (s *Controller) ensureFamilyExpanded(parentID string) {
	if parentID == "" {
		return
	}
	if s.shelves.FamilyExpanded == nil {
		s.shelves.FamilyExpanded = make(map[string]bool)
	}
	s.shelves.FamilyExpanded[parentID] = true
}

func (s *Controller) attachFamilyCardDropTarget(
	c *ui.Context,
	card ui.Element,
	fam SessionFamily,
	cardRadius float32,
	p kit.Palette,
	expanded bool,
	drag *sidebarDragFrame,
) bool {
	if s.h.UseTouchUI(c) {
		return false
	}
	if ref, dropped := ui.Drop[SessionDragRef](card); dropped {
		if dragID := s.resolveDragRefSessionID(ref); s.canDropSessionIntoFamily(dragID, fam.Parent.ID) {
			s.h.TouchHapticSelection(c)
			s.ensureFamilyExpanded(fam.Parent.ID)
			s.h.SetSidebarSessionGroup(dragID, fam.Parent.ID)
		}
	}
	overRef, over := ui.DragOver[SessionDragRef](card)
	if !over {
		return false
	}
	dragID := s.resolveDragRefSessionID(overRef)
	if !s.canDropSessionIntoFamily(dragID, fam.Parent.ID) {
		return false
	}
	if !expanded && drag != nil {
		drag.hoverCollapsedID = fam.Parent.ID
	}
	card.DrawOver(func(pt *ui.Painter, r ui.Rect) {
		pt.Fill(r, p.Accent.Alpha(0.08), cardRadius)
		pt.Stroke(r, p.Accent.Alpha(0.80), cardRadius, 1.5)
	})
	return true
}

func (s *Controller) attachStandaloneRowDropTarget(
	c *ui.Context,
	row ui.Element,
	sess agentproto.Session,
	rowRadius float32,
	p kit.Palette,
) bool {
	if s.h.UseTouchUI(c) {
		return false
	}
	if ref, dropped := ui.Drop[SessionDragRef](row); dropped {
		if dragID := s.resolveDragRefSessionID(ref); s.canDropSessionIntoFamily(dragID, sess.ID) {
			s.h.TouchHapticSelection(c)
			s.ensureFamilyExpanded(sess.ID)
			s.h.SetSidebarSessionGroup(dragID, sess.ID)
		}
	}
	overRef, over := ui.DragOver[SessionDragRef](row)
	if !over {
		return false
	}
	dragID := s.resolveDragRefSessionID(overRef)
	if !s.canDropSessionIntoFamily(dragID, sess.ID) {
		return false
	}
	row.DrawOver(func(pt *ui.Painter, r ui.Rect) {
		pt.Fill(r, p.Accent.Alpha(0.08), rowRadius)
		pt.Stroke(r, p.Accent.Alpha(0.80), rowRadius, 1.5)
	})
	return true
}

func (s *Controller) renderSidebarStandaloneDropBadge(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	m kit.UIMetrics,
	tx locales.Messages,
	rowH float32,
) {
	badgeH := min(float32(20), max(float32(18), rowH-6))
	bg := s.h.AgentSurfaces(t, p).PopoverBg
	bg.A = 250
	bg = bg.Mix(p.Accent, 0.14)
	bg.A = 250
	ui.Row(c.Key("sidebar-drop-group-badge")).
		Absolute().Right(6).Top((rowH-badgeH)/2).Height(badgeH).
		Padding(0, 6).Radius(6).Gap(4).AlignItems(ui.Center).
		Background(bg).Border(0.75, p.Accent.Alpha(0.55)).
		IgnoreInput(true).Children(func() {
		ui.Box(c).Size(12, 12).Center().Scale(0.75, 0.75).Shrink(0).Children(func() {
			kit.AgentFolderIcon.StandardView(c, p.Accent)
		})
		ui.Text(c, tx.SidebarFamilyDropGroupBadge()).
			FontSize(max(10.5, m.FontSize-2.5)).FontWeight(500).
			TextColor(p.Accent).SingleLine().Shrink(0)
	})
}

func (s *Controller) attachSidebarListDetachTarget(c *ui.Context, listWrap ui.Element, drag *sidebarDragFrame) {
	if s.h.UseTouchUI(c) {
		return
	}
	if ref, dropped := ui.Drop[SessionDragRef](listWrap); dropped {
		if dragID := s.resolveDragRefSessionID(ref); dragID != "" {
			if _, grouped := s.isGroupedChildSession(dragID); grouped {
				s.h.TouchHapticSelection(c)
				s.h.SetSidebarSessionGroup(dragID, "")
			}
		}
	}
	if ref, over := ui.DragOver[SessionDragRef](listWrap); over {
		if dragID := s.resolveDragRefSessionID(ref); dragID != "" {
			if _, grouped := s.isGroupedChildSession(dragID); grouped && drag != nil {
				drag.listDetachOver = true
			}
		}
	}
}

func (s *Controller) renderSidebarDetachDropZone(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	m kit.UIMetrics,
	tx locales.Messages,
	drag *sidebarDragFrame,
) {
	if s.h.UseTouchUI(c) {
		return
	}
	active := drag.sourceRootID != ""
	releasing := !active && s.shelves.Drag.SourceRootID != ""
	if !active && !releasing {
		return
	}
	zone := ui.Row(c.Key("sidebar-detach-drop-zone")).
		Absolute().Left(6).Right(6).Bottom(6).Height(34).Radius(10).
		Padding(0, 10).Gap(6).AlignItems(ui.Center).Justify(ui.Center)
	if releasing {
		zone.Opacity(0)
	}
	if ref, dropped := ui.Drop[SessionDragRef](zone); dropped {
		if dragID := s.resolveDragRefSessionID(ref); dragID != "" {
			if _, grouped := s.isGroupedChildSession(dragID); grouped {
				s.h.TouchHapticSelection(c)
				s.h.SetSidebarSessionGroup(dragID, "")
			}
		}
	}
	pillOver := false
	if ref, over := ui.DragOver[SessionDragRef](zone); over {
		if dragID := s.resolveDragRefSessionID(ref); dragID != "" {
			if _, grouped := s.isGroupedChildSession(dragID); grouped {
				pillOver = true
			}
		}
	}
	if releasing {
		return
	}
	highlighted := drag.listDetachOver || pillOver
	surf := s.h.AgentSurfaces(t, p)
	bg := surf.PopoverBg
	bg.A = 248
	borderCol := surf.PopoverBorder
	borderW := float32(0.75)
	tone := kit.AgentSidebarTextTones(t, p).Section
	label := tx.SidebarFamilyDragOutHint()
	if highlighted {
		bg = bg.Mix(p.Accent, 0.14)
		bg.A = 252
		borderCol = p.Accent.Alpha(0.85)
		borderW = 1.5
		tone = p.Accent
		label = tx.SidebarFamilyReleaseToRemove()
	}
	zone.Background(bg).Border(borderW, borderCol).
		Shadow(0, 4, 14, 0, ui.RGBA(0, 0, 0, 0.18))
	zone.Children(func() {
		kit.AgentFolderRemoveIcon.StandardView(c, tone).Shrink(0)
		ui.Text(c, label).FontSize(max(11.5, m.FontSize-1.5)).FontWeight(500).
			TextColor(tone).SingleLine().Ellipsis("…").MinWidth(0)
	})
}

func (s *Controller) reconcileSidebarDragState(c *ui.Context, drag *sidebarDragFrame) {
	if drag == nil {
		return
	}
	wasDragging := s.shelves.Drag.SessionID != ""
	if drag.activeSessionID == "" {
		if wasDragging {
			s.shelves.Drag = SidebarDragState{}
			c.Invalidate()
		}
		return
	}
	s.shelves.Drag.SessionID = drag.activeSessionID
	s.shelves.Drag.SourceRootID = drag.sourceRootID
	if drag.hoverCollapsedID == "" {
		s.shelves.Drag.HoverTargetID = ""
		s.shelves.Drag.HoverSince = time.Time{}
		return
	}
	if s.shelves.Drag.HoverTargetID != drag.hoverCollapsedID {
		s.shelves.Drag.HoverTargetID = drag.hoverCollapsedID
		s.shelves.Drag.HoverSince = c.Now()
		c.After(sidebarSpringExpandDelay)
		return
	}
	elapsed := c.Now().Sub(s.shelves.Drag.HoverSince)
	if elapsed >= sidebarSpringExpandDelay {
		s.ensureFamilyExpanded(drag.hoverCollapsedID)
		s.shelves.Drag.HoverTargetID = ""
		s.shelves.Drag.HoverSince = time.Time{}
		c.Invalidate()
		return
	}
	c.After(sidebarSpringExpandDelay - elapsed)
}

func (s *Controller) trackDraggingRow(row, btn ui.Element, rc *sidebarRowRenderCtx) {
	if !btn.Dragging() {
		return
	}
	row.Opacity(0.42)
	if s.shelves.SidebarHoverCardID == rc.sess.ID {
		s.shelves.SidebarHoverCardID = ""
		s.shelves.SidebarHoverCardSince = time.Time{}
	}
	if rc.drag != nil {
		rc.drag.activeSessionID = rc.sess.ID
		if rc.rowRole == rowFamilyChild {
			rc.drag.sourceRootID = rc.familyRootID
		}
	}
}
