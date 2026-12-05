//go:build !ios && !android

package agentsvc

import (
	"kong/internal/agentproto"
	"strings"
)

const maxApprovalRulesPerProject = 64

// AddProjectApprovalRule persists a deduplicated auto-approve rule on projectID.
func (s *Store) AddProjectApprovalRule(projectID string, rule agentproto.ProjectApprovalRule) (agentproto.Project, agentproto.IndexSnapshot, error) {
	pid := strings.TrimSpace(projectID)
	pattern := strings.TrimSpace(rule.Pattern)
	if pid == "" || rule.Kind == "" || pattern == "" {
		return agentproto.Project{}, agentproto.IndexSnapshot{}, ErrProjectNotFound
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	idx := -1
	for i := range s.projects {
		if s.projects[i].ID == pid && s.projects[i].ArchivedAt == nil {
			idx = i
			break
		}
	}
	if idx < 0 {
		return agentproto.Project{}, agentproto.IndexSnapshot{}, ErrProjectNotFound
	}

	nowMs := s.now().UnixMilli()
	prev := cloneProject(s.projects[idx])
	existing := agentproto.CloneProjectApprovalRules(s.projects[idx].ApprovalRules)

	rule.Pattern = pattern
	rule.Label = strings.TrimSpace(rule.Label)
	if rule.Label == "" {
		rule.Label = pattern
	}
	if rule.CreatedAt <= 0 {
		rule.CreatedAt = nowMs
	}
	if strings.TrimSpace(rule.ID) == "" {
		rule.ID = newID("rule")
	}

	updated := make([]agentproto.ProjectApprovalRule, 0, len(existing)+1)
	replaced := false
	for _, r := range existing {
		if r.Kind == rule.Kind && strings.EqualFold(strings.TrimSpace(r.Pattern), pattern) {
			if r.ID != "" {
				rule.ID = r.ID
			}
			updated = append(updated, rule)
			replaced = true
			continue
		}
		updated = append(updated, r)
	}
	if !replaced {
		updated = append(updated, rule)
	}
	if len(updated) > maxApprovalRulesPerProject {
		updated = append([]agentproto.ProjectApprovalRule(nil), updated[len(updated)-maxApprovalRulesPerProject:]...)
	}

	s.projects[idx].ApprovalRules = updated
	s.projects[idx].UpdatedAt = nowMs
	s.revision++
	if err := s.saveLocked(); err != nil {
		s.projects[idx] = prev
		s.revision--
		return agentproto.Project{}, agentproto.IndexSnapshot{}, err
	}
	return cloneProject(s.projects[idx]), s.snapshotLocked(), nil
}

// RemoveProjectApprovalRule removes ruleID from projectID and returns the updated project and index snapshot.
func (s *Store) RemoveProjectApprovalRule(projectID, ruleID string) (agentproto.Project, agentproto.IndexSnapshot, error) {
	pid := strings.TrimSpace(projectID)
	rid := strings.TrimSpace(ruleID)
	if pid == "" {
		return agentproto.Project{}, agentproto.IndexSnapshot{}, ErrProjectNotFound
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	idx := -1
	for i := range s.projects {
		if s.projects[i].ID == pid && s.projects[i].ArchivedAt == nil {
			idx = i
			break
		}
	}
	if idx < 0 {
		return agentproto.Project{}, agentproto.IndexSnapshot{}, ErrProjectNotFound
	}
	if rid == "" {
		return cloneProject(s.projects[idx]), s.snapshotLocked(), nil
	}

	kept := make([]agentproto.ProjectApprovalRule, 0, len(s.projects[idx].ApprovalRules))
	removed := false
	for _, r := range s.projects[idx].ApprovalRules {
		if r.ID == rid {
			removed = true
			continue
		}
		kept = append(kept, r)
	}
	if !removed {
		return cloneProject(s.projects[idx]), s.snapshotLocked(), nil
	}
	if len(kept) == 0 {
		kept = nil
	}

	prev := cloneProject(s.projects[idx])
	s.projects[idx].ApprovalRules = kept
	s.projects[idx].UpdatedAt = s.now().UnixMilli()
	s.revision++
	if err := s.saveLocked(); err != nil {
		s.projects[idx] = prev
		s.revision--
		return agentproto.Project{}, agentproto.IndexSnapshot{}, err
	}
	return cloneProject(s.projects[idx]), s.snapshotLocked(), nil
}

// RemoveProjectApprovalRule deletes a learned project approval rule and broadcasts the updated index.
func (s *Service) RemoveProjectApprovalRule(projectID, ruleID string) (agentproto.Project, agentproto.IndexSnapshot, error) {
	if s == nil || s.store == nil {
		return agentproto.Project{}, agentproto.IndexSnapshot{}, ErrProjectNotFound
	}
	proj, snap, err := s.store.RemoveProjectApprovalRule(projectID, ruleID)
	if err != nil {
		return proj, snap, err
	}
	s.notifyIndexChanged(snap)
	return proj, s.withPendingCounts(snap), nil
}

func (s *Service) tryAutoApproveByProjectRule(
	req agentproto.PendingRequest,
	resolve func(agentproto.RequestDecision) (any, string, error),
) (any, bool) {
	if s == nil || s.store == nil || resolve == nil || strings.TrimSpace(req.SessionID) == "" {
		return nil, false
	}
	_, proj, ok := s.store.FindSession(req.SessionID)
	if !ok || len(proj.ApprovalRules) == 0 {
		return nil, false
	}
	level, _, pattern, canRemember := agentproto.ClassifyApprovalRisk(req)
	if level == agentproto.ApprovalRiskHigh || !canRemember || pattern == "" {
		return nil, false
	}
	matched := false
	for _, rule := range proj.ApprovalRules {
		if agentproto.MatchesProjectApprovalRule(rule, req) {
			matched = true
			break
		}
	}
	if !matched {
		return nil, false
	}
	wireResp, _, err := resolve(agentproto.RequestDecision{
		Action:             "accept",
		HandlerAttribution: "rule",
	})
	if err != nil {
		return nil, false
	}
	if req.ItemID != "" && req.Kind != agentproto.PendingRequestMcpElicitation {
		s.recordItemApproval(firstNonEmptyString(req.SubagentSessionID, req.SessionID), req.ItemID, "accepted_by_rule", "rule")
	}
	s.emitEvent(agentproto.SessionEvent{
		Type:               "request_resolved",
		SessionID:          req.SessionID,
		ThreadID:           req.ThreadID,
		TurnID:             req.TurnID,
		ItemID:             req.ItemID,
		RequestID:          req.ID,
		RequestKind:        req.Kind,
		Outcome:            "accepted_by_rule",
		HandlerAttribution: "rule",
	})
	return wireResp, true
}

func (s *Service) maybeSaveProjectApprovalRule(req agentproto.PendingRequest, decision agentproto.RequestDecision) {
	if s == nil || s.store == nil || !decision.RememberForProject {
		return
	}
	if !strings.EqualFold(strings.TrimSpace(decision.Action), "accept") {
		return
	}
	level, _, derivedPattern, canRemember := agentproto.ClassifyApprovalRisk(req)
	if level == agentproto.ApprovalRiskHigh || !canRemember || derivedPattern == "" {
		return
	}
	if want := strings.TrimSpace(decision.RulePattern); want != "" && !strings.EqualFold(want, derivedPattern) {
		return
	}
	sess, _, ok := s.store.FindSession(req.SessionID)
	if !ok {
		return
	}
	label := strings.TrimPrefix(derivedPattern, "cmd:")
	label = strings.TrimPrefix(label, "tool:")
	if _, snap, err := s.store.AddProjectApprovalRule(sess.ProjectID, agentproto.ProjectApprovalRule{
		Kind:    req.Kind,
		Pattern: derivedPattern,
		Label:   label,
	}); err == nil {
		s.notifyIndexChanged(snap)
	}
}
