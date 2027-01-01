package sidebar

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// OpenDecisionDeck closes overlapping popups and opens the standalone Decision Deck overlay.
func (s *Controller) OpenDecisionDeck() {
	s.CloseQuickPalette()
	s.shelves.HoverCard = SidebarHoverCardState{}
	dd := &s.palette.DecisionDeck
	dd.Open = true
	dd.SteerDraft = ""
	dd.ReplyDraft = ""
	dd.ModelPickerOpen = false
	dd.RulesExpanded = false
	queue := s.decisionDeckQueue()
	if len(queue) > 0 {
		if dd.SelectedID == "" || !containsSessionID(queue, dd.SelectedID) {
			dd.SelectedID = queue[0].ID
		}
		dd.SessionIDsSnapshot = sessionIDsOf(queue)
	} else {
		dd.SelectedID = ""
		dd.SessionIDsSnapshot = nil
	}
}

// CloseDecisionDeck dismisses the standalone Decision Deck overlay and resets transient inputs.
func (s *Controller) CloseDecisionDeck() {
	dd := &s.palette.DecisionDeck
	dd.Open = false
	dd.ModelPickerOpen = false
	dd.SteerDraft = ""
	dd.ReplyDraft = ""
}

// ToggleDecisionDeck toggles the Decision Deck overlay visibility.
func (s *Controller) ToggleDecisionDeck() {
	if s.palette.DecisionDeck.Open {
		s.CloseDecisionDeck()
		return
	}
	s.OpenDecisionDeck()
}

// DecisionDeckOpen reports whether the standalone Decision Deck overlay is open.
func (s *Controller) DecisionDeckOpen() bool {
	return s.palette.DecisionDeck.Open
}

func (s *Controller) decisionDeckQueue() []agentproto.Session {
	type rankedSess struct {
		sess agentproto.Session
		rank int
	}
	var ranked []rankedSess
	rows := s.h.SessionRows()
	for _, sess := range s.h.IndexSessions() {
		if sess.ArchivedAt != nil || sess.SettledAt != nil || sess.IsHiddenChild() || s.h.IsUntouchedEmptySession(sess) {
			continue
		}
		// A helper is here with its own question, which is answered on its card.
		own, approvals := s.OwnPendingCounts(sess)
		row := sess
		if !rows.Has(&sess) {
			found, ok := s.h.FindSession(rows.Row(sess.ID))
			if own == 0 || !ok {
				continue
			}
			row = found
		}
		if !s.h.IsSessionInScope(row) {
			continue
		}
		rank, ok := sidebarAttentionAwaitingInput, own > 0
		if kit.SessionHasPendingApproval(sess, own, approvals) {
			rank = sidebarAttentionPendingApproval
		} else if _, room := s.roomRow(sess.ID); own == 0 && s.helpers(sess.ID).Waiting == 0 && !room {
			rank, ok = s.sessionAttentionRank(sess)
		}
		if ok {
			ranked = append(ranked, rankedSess{sess: sess, rank: rank})
		}
	}
	slices.SortStableFunc(ranked, func(a, b rankedSess) int {
		if a.rank != b.rank {
			return a.rank - b.rank
		}
		ax, ay := max(a.sess.UpdatedAt, a.sess.CreatedAt), max(b.sess.UpdatedAt, b.sess.CreatedAt)
		if ax != ay {
			if ax > ay {
				return -1
			}
			return 1
		}
		return strings.Compare(a.sess.ID, b.sess.ID)
	})
	out := make([]agentproto.Session, len(ranked))
	for i := range ranked {
		out[i] = ranked[i].sess
	}
	return out
}

func (s *Controller) syncDecisionDeckSelection(queue []agentproto.Session) int {
	dd := &s.palette.DecisionDeck
	if len(queue) == 0 {
		if dd.SelectedID != "" {
			dd.SelectedID = ""
			dd.SteerDraft = ""
			dd.ReplyDraft = ""
			dd.ModelPickerOpen = false
			dd.RulesExpanded = false
		}
		dd.SessionIDsSnapshot = nil
		return -1
	}

	nextID := ""
	if dd.SelectedID != "" {
		for i := range queue {
			if queue[i].ID == dd.SelectedID {
				nextID = dd.SelectedID
				dd.SessionIDsSnapshot = sessionIDsOf(queue)
				return i
			}
		}
		if idx := slices.Index(dd.SessionIDsSnapshot, dd.SelectedID); idx >= 0 {
			for i := idx + 1; i < len(dd.SessionIDsSnapshot); i++ {
				if containsSessionID(queue, dd.SessionIDsSnapshot[i]) {
					nextID = dd.SessionIDsSnapshot[i]
					break
				}
			}
			if nextID == "" {
				for i := idx - 1; i >= 0; i-- {
					if containsSessionID(queue, dd.SessionIDsSnapshot[i]) {
						nextID = dd.SessionIDsSnapshot[i]
						break
					}
				}
			}
		}
	}
	if nextID == "" {
		nextID = queue[0].ID
	}
	s.selectDecisionDeckSession(nextID)
	dd.SessionIDsSnapshot = sessionIDsOf(queue)
	for i := range queue {
		if queue[i].ID == nextID {
			return i
		}
	}
	return 0
}

func (s *Controller) selectDecisionDeckSession(id string) {
	dd := &s.palette.DecisionDeck
	if dd.SelectedID != id {
		dd.SelectedID = id
		dd.SteerDraft = ""
		dd.ReplyDraft = ""
		dd.ModelPickerOpen = false
		dd.RulesExpanded = false
	}
}

func (s *Controller) stepDecisionDeck(queue []agentproto.Session, delta int) {
	if len(queue) <= 1 || delta == 0 {
		return
	}
	cur := 0
	for i := range queue {
		if queue[i].ID == s.palette.DecisionDeck.SelectedID {
			cur = i
			break
		}
	}
	next := (cur + delta + len(queue)) % len(queue)
	s.selectDecisionDeckSession(queue[next].ID)
}

func containsSessionID(list []agentproto.Session, id string) bool {
	for i := range list {
		if list[i].ID == id {
			return true
		}
	}
	return false
}

func sessionIDsOf(list []agentproto.Session) []string {
	if len(list) == 0 {
		return nil
	}
	out := make([]string, len(list))
	for i := range list {
		out[i] = list[i].ID
	}
	return out
}

func approvalRiskReasonLabel(tx locales.Messages, reason string) string {
	switch reason {
	case agentproto.RiskReasonReadOnly:
		return tx.DecisionDeckRiskReadOnly()
	case agentproto.RiskReasonLocalBuildTest:
		return tx.DecisionDeckRiskLocalBuild()
	case agentproto.RiskReasonFileWrite:
		return tx.DecisionDeckRiskFileWrite()
	case agentproto.RiskReasonLocalCommand:
		return tx.DecisionDeckRiskLocalCmd()
	case agentproto.RiskReasonDestructiveCommand:
		return tx.DecisionDeckRiskDestructive()
	case agentproto.RiskReasonExternalPublish:
		return tx.DecisionDeckRiskExternalPublish()
	case agentproto.RiskReasonPrivilegeEscalation:
		return tx.DecisionDeckRiskPrivilege()
	case agentproto.RiskReasonUserInput:
		return tx.DecisionDeckRiskUserInput()
	case agentproto.RiskReasonConfirmTool:
		return tx.DecisionDeckRiskConfirmTool()
	default:
		return ""
	}
}

func renderApprovalRiskPill(
	c *ui.Context,
	t *ui.Theme,
	p kit.Palette,
	tx locales.Messages,
	level agentproto.ApprovalRiskLevel,
	reason string,
) {
	statusColors := kit.SidebarSessionStatusColors(t.Dark)
	lbl := tx.DecisionDeckRiskMedium()
	fg := statusColors.Pending
	switch level {
	case agentproto.ApprovalRiskLow:
		lbl = tx.DecisionDeckRiskLow()
		fg = statusColors.Completed
	case agentproto.ApprovalRiskHigh:
		lbl = tx.DecisionDeckRiskHigh()
		fg = statusColors.Failed
	}
	if reasonLbl := approvalRiskReasonLabel(tx, reason); reasonLbl != "" {
		lbl += " · " + reasonLbl
	}
	ui.Row(c).Padding(2, 7).Radius(5).Shrink(0).
		Background(fg.Alpha(0.14)).Border(0.5, fg.Alpha(0.28)).Children(func() {
		ui.Text(c, lbl).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
	})
}
