package chat

import (
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
	"kong/locales"
)

// mobileFloatingPillH is how high a pill is that floats over the message box of a
// phone.
const mobileFloatingPillH = float32(40)

func (a *Controller) activeSubagentCountForSession(sessID string) int {
	if a == nil || sessID == "" {
		return 0
	}
	n := len(a.State.Index.Sessions)
	if n == 0 {
		return 0
	}
	if a.Host != nil && a.Host.RuntimeReady() {
		seq := a.IndexMutationSeq()
		cache := &a.State.StatCaches.derived
		if !cache.subagentCountsValid || cache.subagentCountsSeq != seq || cache.subagentCountsLen != n {
			if cache.subagentCounts == nil {
				cache.subagentCounts = make(map[string]int, 8)
			} else {
				clear(cache.subagentCounts)
			}
			for _, s := range a.State.Index.Sessions {
				if s.ArchivedAt != nil || !s.IsSubagent() {
					continue
				}
				if p := s.Lineage.ParentSessionID; p != "" && (s.Status == "running" || s.HasActiveWork()) {
					cache.subagentCounts[p]++
				}
			}
			cache.subagentCountsValid = true
			cache.subagentCountsSeq = seq
			cache.subagentCountsLen = n
		}
		return cache.subagentCounts[sessID]
	}
	count := 0
	for _, s := range a.State.Index.Sessions {
		if s.ArchivedAt != nil || !s.IsSubagent() {
			continue
		}
		if s.Lineage.ParentSessionID == sessID && (s.Status == "running" || s.HasActiveWork()) {
			count++
		}
	}
	return count
}

func (a *Controller) mobileFloatingBottomInset() float32 {
	if a.Host.Viewport().KeyboardOpen {
		return 6
	}
	return 10
}

func (a *Controller) agentSessionHasMessages(sv *SessionView, sessID string) bool {
	if sv == nil && sessID != "" {
		sv = a.State.Sessions[sessID]
	}
	if sv != nil && len(sv.Items) > 0 {
		return true
	}
	if sessID != "" {
		if sess, ok := a.AgentFindSession(sessID); ok && sess.MessageCount > 0 {
			return true
		}
	}
	return false
}

// mobileFloatingBottomClearance returns extra bottom scroll padding needed so
// the last timeline item stays unobstructed whenever a persistent floating
// status pill (slow op/error notice or active subagents) or translation orb is
// visible while pinned at the bottom.
func (a *Controller) mobileFloatingBottomClearance(
	tx locales.Messages,
	blk *kit.UIBlock,
	pv *PaneView,
	sv *SessionView,
	sessID string,
) float32 {
	if !a.Host.Viewport().DockedComposer || pv == nil {
		return 0
	}
	var hasChip, hasSubagents bool
	if sessID != "" {
		hasChip = a.agentPendingOverlayLabel(tx, pv, sessID) != "" || a.AgentActionNoticeActive(sessID) != ""
		hasSubagents = a.activeSubagentCountForSession(sessID) > 0
	}
	sidForOrb := ""
	if blk != nil {
		sidForOrb = blk.SessionID
	}
	hasMsgs := a.agentSessionHasMessages(sv, sessID)
	hasOrb := a.Host.Translation().SideOrbVisible(sidForOrb, pv != nil, hasMsgs) && !(a.Host.Viewport().IsShort() && a.Host.Viewport().KeyboardOpen)
	if !hasChip && !hasSubagents && !hasOrb {
		return 0
	}
	var clearH float32
	if hasChip || hasSubagents {
		clearH = mobileFloatingPillH + a.mobileFloatingBottomInset() + 8
	}
	if hasOrb {
		clearH = max(clearH, translationui.SideOrbSize()+a.mobileFloatingBottomInset()+4)
	}
	return clearH
}
