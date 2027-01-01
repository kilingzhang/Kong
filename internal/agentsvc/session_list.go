//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"

	"kong/internal/agentproto"
)

type sessionListEntry struct {
	SessionID          string `json:"session_id"`
	ProjectID          string `json:"project_id"`
	Title              string `json:"title"`
	Status             string `json:"status"`
	WaitingFor         string `json:"waiting_for,omitempty"` // "approval" | "question"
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
	Computer           string `json:"computer,omitempty"` // another of the user's computers
	// Owner is what the chat works for, when the user did not open it, and
	// InUserList says that it has a row of its own in the user's list.
	Owner      *sessionOwnerEntry `json:"owner,omitempty"`
	InUserList bool               `json:"in_user_list"`
}

// sessionOwnerEntry is agentproto.SessionOwner for agents.
type sessionOwnerEntry struct {
	Kind string `json:"kind"` // "session" | "flow" | "schedule" | "bot"
	ID   string `json:"id,omitempty"`
}

func ownerEntry(sess *agentproto.Session) *sessionOwnerEntry {
	owner := agentproto.OwnerOf(sess)
	if owner.Kind == agentproto.OwnerUser {
		return nil
	}
	return &sessionOwnerEntry{Kind: owner.Kind, ID: owner.ID}
}

// inBotsOwnProject reports whether a session of a bot sits in the bots' own
// project, as its chat does and every helper it gave no project of the
// user's.
func (s *Service) inBotsOwnProject(sess agentproto.Session) bool {
	if sess.BotID == "" || sess.IsBotChat() {
		return sess.IsBotChat()
	}
	p, ok := s.store.FindProject(sess.ProjectID)
	return ok && p.IsBotWorkspace()
}

// HandleSessionListMCP implements `session_list` / `kong session list`. It
// lists the chats on all of the user's computers, as this one last heard of
// them.
func (s *Service) HandleSessionListMCP(_ context.Context, callerSessionID string, rawArgs json.RawMessage) (json.RawMessage, error) {
	var in struct {
		ProjectID       string `json:"project_id"`
		IncludeArchived bool   `json:"include_archived"`
		OpenedBy        string `json:"opened_by"`
		Owner           string `json:"owner"`
		LinkedTo        string `json:"linked_to"`
		Limit           int    `json:"limit"`
	}
	if len(rawArgs) > 0 {
		if err := json.Unmarshal(rawArgs, &in); err != nil {
			return nil, fmt.Errorf("invalid session_list arguments: %w", err)
		}
	}
	// Without a project it lists the caller's own, wherever its chats live. A
	// bot's chat and a helper it gave no project have none, so they list
	// every project.
	caller, _, hasCaller := s.store.FindSessionAny(strings.TrimSpace(callerSessionID))
	self := s.thisComputer()
	projectFilter, projectHost := strings.TrimSpace(in.ProjectID), ""
	if projectFilter == "*" {
		projectFilter = ""
	} else if projectFilter == "" && hasCaller && !s.inBotsOwnProject(caller) {
		projectFilter, projectHost = caller.ProjectID, firstNonEmptyString(caller.ProjectHost, self)
	}
	inProject := func(sess agentproto.Session, device string) bool {
		return (projectFilter == "" || sess.ProjectID == projectFilter) &&
			(projectHost == "" || firstNonEmptyString(sess.ProjectHost, device) == projectHost)
	}
	owner := strings.TrimSpace(in.Owner)
	if strings.EqualFold(owner, "self") {
		owner = strings.TrimSpace(callerSessionID)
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
	computers := s.otherComputers()
	var linkedSet map[string]bool
	if linkedAnchor != "" {
		all := slices.Clone(snap.Sessions)
		for _, c := range computers {
			all = append(all, c.Sessions...)
		}
		linkedSet = sessionsLinkedFamily(all, linkedAnchor)
	}
	listed := func(sess agentproto.Session) bool {
		if sess.IsHiddenChild() || linkedSet != nil && !linkedSet[sess.ID] {
			return false
		}
		if (sess.ArchivedAt != nil || sess.Status == "archived") && !in.IncludeArchived {
			return false
		}
		return agentproto.WasOpenedBy(&sess, in.OpenedBy) && (owner == "" || agentproto.OwnerOf(&sess).ID == owner)
	}
	filtered := make([]computerSession, 0, len(snap.Sessions))
	for _, sess := range snap.Sessions {
		if inProject(sess, self) && listed(sess) {
			filtered = append(filtered, computerSession{Session: sess})
		}
	}
	filtered = append(filtered, sessionsElsewhere(computers, filtered, func(c SessionComputer, sess agentproto.Session) bool {
		return inProject(sess, c.HostID) && listed(sess)
	})...)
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
			WaitingFor:         waitsForWord(sess.Session),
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
			Owner:              ownerEntry(&sess.Session),
			InUserList:         agentproto.InUserList(&sess.Session),
		})
	}
	answer := map[string]any{
		"sessions": out,
		"total":    total,
	}
	if offline := offlineComputers(computers); len(offline) > 0 {
		answer["offline_computers"] = offline // their sessions are as last seen
	}
	return json.Marshal(answer)
}
