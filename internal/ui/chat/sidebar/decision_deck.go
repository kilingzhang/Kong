package sidebar

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// OpenDecisionDeck closes overlapping popups and opens the standalone Decision Deck overlay.
func (ctl *Controller) OpenDecisionDeck() {
	ctl.CloseQuickPalette()
	ctl.hover.close()
	dd := &ctl.palette.DecisionDeck
	dd.Open = true
	dd.SteerDraft = ""
	dd.ReplyDraft = ""
	dd.ModelPickerOpen = false
	dd.RulesExpanded = false
	queue := ctl.decisionDeckQueue()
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
func (ctl *Controller) CloseDecisionDeck() {
	dd := &ctl.palette.DecisionDeck
	dd.Open = false
	dd.ModelPickerOpen = false
	dd.SteerDraft = ""
	dd.ReplyDraft = ""
}

// ToggleDecisionDeck toggles the Decision Deck overlay visibility.
func (ctl *Controller) ToggleDecisionDeck() {
	if ctl.palette.DecisionDeck.Open {
		ctl.CloseDecisionDeck()
		return
	}
	ctl.OpenDecisionDeck()
}

// DecisionDeckOpen reports whether the standalone Decision Deck overlay is open.
func (ctl *Controller) DecisionDeckOpen() bool {
	return ctl.palette.DecisionDeck.Open
}

func (ctl *Controller) decisionDeckQueue() []agentproto.Session {
	type rankedSess struct {
		sess agentproto.Session
		rank int
	}
	var ranked []rankedSess
	rows := ctl.h.SessionRows()
	for _, sess := range ctl.h.IndexSessions() {
		if sess.ArchivedAt != nil || sess.SettledAt != nil || sess.IsHiddenChild() || ctl.h.IsUntouchedEmptySession(sess) {
			continue
		}
		// A helper is here with its own question, which is answered on its card.
		own, approvals := ctl.OwnPendingCounts(sess)
		row := sess
		if !rows.Has(&sess) {
			found, ok := ctl.h.FindSession(rows.Row(sess.ID))
			if own == 0 || !ok {
				continue
			}
			row = found
		}
		if !ctl.h.IsSessionInScope(row) {
			continue
		}
		rank, ok := sidebarAttentionAwaitingInput, own > 0
		if kit.SessionHasPendingApproval(sess, own, approvals) {
			rank = sidebarAttentionPendingApproval
		} else if _, room := ctl.roomRow(sess.ID); own == 0 && ctl.helpers(sess.ID).Waiting == 0 && !room {
			rank, ok = ctl.sessionAttentionRank(sess)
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

func (ctl *Controller) syncDecisionDeckSelection(queue []agentproto.Session) int {
	dd := &ctl.palette.DecisionDeck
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
	ctl.selectDecisionDeckSession(nextID)
	dd.SessionIDsSnapshot = sessionIDsOf(queue)
	for i := range queue {
		if queue[i].ID == nextID {
			return i
		}
	}
	return 0
}

func (ctl *Controller) selectDecisionDeckSession(id string) {
	dd := &ctl.palette.DecisionDeck
	if dd.SelectedID != id {
		dd.SelectedID = id
		dd.SteerDraft = ""
		dd.ReplyDraft = ""
		dd.ModelPickerOpen = false
		dd.RulesExpanded = false
	}
}

func (ctl *Controller) stepDecisionDeck(queue []agentproto.Session, delta int) {
	if len(queue) <= 1 || delta == 0 {
		return
	}
	cur := 0
	for i := range queue {
		if queue[i].ID == ctl.palette.DecisionDeck.SelectedID {
			cur = i
			break
		}
	}
	next := (cur + delta + len(queue)) % len(queue)
	ctl.selectDecisionDeckSession(queue[next].ID)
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

// riskPill says how much an approval could do, and why.
func (d *pen) riskPill(level agentproto.ApprovalRiskLevel, reason string) {
	label, tone := d.tx.DecisionDeckRiskMedium(), d.states.Pending
	switch level {
	case agentproto.ApprovalRiskLow:
		label, tone = d.tx.DecisionDeckRiskLow(), d.states.Completed
	case agentproto.ApprovalRiskHigh:
		label, tone = d.tx.DecisionDeckRiskHigh(), d.states.Failed
	}
	if why := approvalRiskReasonLabel(d.tx, reason); why != "" {
		label += " · " + why
	}
	ui.Row().Style(s.Padding(2, 7), s.Radius(5), stays, s.Background(tone.Alpha(.14)), s.BorderWidth(.5), s.BorderColor(tone.Alpha(.28))).Children(func() {
		d.line(label, kit.FontCaption, kit.WeightMedium, tone)
	})
}
