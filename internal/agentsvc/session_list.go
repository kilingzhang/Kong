//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"kong/internal/agentproto"
)

type sessionListEntry struct {
	SessionID          string `json:"session_id"`
	ProjectID          string `json:"project_id"`
	Title              string `json:"title"`
	Status             string `json:"status"`
	Engine             string `json:"engine"`
	Model              string `json:"model,omitempty"`
	ReasoningEffort    string `json:"reasoning_effort,omitempty"`
	RuntimeMode        string `json:"runtime_mode"`
	ServerID           string `json:"server_id,omitempty"`
	LineageKind        string `json:"lineage_kind,omitempty"`
	ParentSessionID    string `json:"parent_session_id,omitempty"`
	ForkedFromID       string `json:"forked_from_id,omitempty"`
	SpawnedBySessionID string `json:"spawned_by_session_id,omitempty"`
	WorktreePath       string `json:"worktree_path,omitempty"`
	Branch             string `json:"branch,omitempty"`
	Archived           bool   `json:"archived"`
	UpdatedAtMs        int64  `json:"updated_at_ms"`
	Computer           string `json:"computer,omitempty"` // another of the user's computers, for a bot's list
}

// HandleSessionListMCP implements `session_list` / `kong session list`.
func (s *Service) HandleSessionListMCP(_ context.Context, callerSessionID string, rawArgs json.RawMessage) (json.RawMessage, error) {
	var in struct {
		ProjectID       string `json:"project_id"`
		IncludeArchived bool   `json:"include_archived"`
		Lineage         string `json:"lineage"`
		LinkedTo        string `json:"linked_to"`
		Limit           int    `json:"limit"`
	}
	if len(rawArgs) > 0 {
		if err := json.Unmarshal(rawArgs, &in); err != nil {
			return nil, fmt.Errorf("invalid session_list arguments: %w", err)
		}
	}
	// A bot's chat lists every project on every computer by default.
	everyComputer := false
	caller, _, hasCaller := s.store.FindSessionAny(strings.TrimSpace(callerSessionID))
	if hasCaller {
		everyComputer = botSeesEveryComputer(caller)
	}
	projectFilter := strings.TrimSpace(in.ProjectID)
	if projectFilter == "*" {
		projectFilter = ""
	} else if projectFilter == "" && hasCaller && !everyComputer {
		projectFilter = caller.ProjectID
	}
	everyComputer = everyComputer && projectFilter == ""
	lineage := strings.ToLower(strings.TrimSpace(in.Lineage))
	if lineage == "" {
		lineage = "all"
	}
	linkedAnchor := strings.TrimSpace(in.LinkedTo)
	if strings.EqualFold(linkedAnchor, "self") {
		linkedAnchor = strings.TrimSpace(callerSessionID)
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}

	snap := s.Index()
	var linkedSet map[string]bool
	if linkedAnchor != "" {
		linkedSet = sessionsLinkedFamily(snap.Sessions, linkedAnchor)
	}
	listed := func(sess agentproto.Session) bool {
		if sess.IsHiddenChild() || sess.IsRunnerCopy() {
			return false
		}
		if (sess.ArchivedAt != nil || sess.Status == "archived") && !in.IncludeArchived {
			return false
		}
		hasParent := strings.TrimSpace(sess.Lineage.ParentSessionID) != "" || sess.SidebarGroupParentID() != ""
		return !(lineage == "root" && hasParent) && !(lineage == "children" && !hasParent)
	}
	filtered := make([]computerSession, 0, len(snap.Sessions))
	for _, sess := range snap.Sessions {
		if linkedSet != nil && !linkedSet[sess.ID] {
			continue
		}
		if projectFilter != "" && sess.ProjectID != projectFilter {
			continue
		}
		if listed(sess) {
			filtered = append(filtered, computerSession{Session: sess})
		}
	}
	if everyComputer && linkedSet == nil {
		filtered = append(filtered, s.peerComputerSessions(filtered, listed)...)
	}
	sort.Slice(filtered, func(i, j int) bool {
		return filtered[i].UpdatedAt > filtered[j].UpdatedAt
	})
	total := len(filtered)
	if len(filtered) > limit {
		filtered = filtered[:limit]
	}
	out := make([]sessionListEntry, 0, len(filtered))
	for _, sess := range filtered {
		selection := sess.EffectiveUserSelection()
		out = append(out, sessionListEntry{
			SessionID:          sess.ID,
			ProjectID:          sess.ProjectID,
			Title:              sess.Title,
			Status:             sess.Status,
			Engine:             agentproto.EngineForProfile(selection),
			Model:              selection.Model,
			ReasoningEffort:    selection.Effort,
			RuntimeMode:        agentproto.NormalizeRuntimeMode(sess.RuntimeMode),
			ServerID:           selection.ServerID,
			LineageKind:        sess.Lineage.Kind,
			ParentSessionID:    sess.Lineage.ParentSessionID,
			ForkedFromID:       sess.Lineage.ForkedFromID,
			SpawnedBySessionID: sess.Lineage.SpawnedBySessionID,
			WorktreePath:       sess.WorktreePath,
			Branch:             sess.Branch,
			Archived:           sess.ArchivedAt != nil || sess.Status == "archived",
			UpdatedAtMs:        sess.UpdatedAt,
			Computer:           sess.computer,
		})
	}
	return json.Marshal(map[string]any{
		"sessions": out,
		"total":    total,
	})
}
