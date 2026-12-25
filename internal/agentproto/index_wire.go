package agentproto

import (
	"maps"
	"reflect"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	// Wire projection bounds keep IndexSnapshot compact across bootstrap,
	// index list, and realtime index broadcasts while preserving every field
	// consumed by desktop/mobile list, sidebar, badge, and card UIs.
	wireSubagentPromptMaxRunes         = 160
	wireSubagentResultMaxRunes         = 160
	wireSettledSubagentResultMaxRunes  = 120
	wireOrchestratorActivePlanMaxBytes = 4096
	wireClaudeCronPromptMaxBytes       = 4096
	wireLastErrorMaxBytes              = 512

	// subagentPromptStoreMaxBytes caps persisted ProviderSubagent.Prompt in
	// agent_store.json so long spawned prompts never bloat the on-disk index
	// (full prompts live in the provider rollout/thread and hydrate on demand).
	SubagentPromptStoreMaxBytes = 4096
)

// previewWireRunes bounds a wire preview to maxRunes including the ellipsis
// that marks a cut, so projected previews never exceed their stated budget.
func previewWireRunes(raw string, maxRunes int) string {
	text := strings.TrimSpace(raw)
	if maxRunes <= 0 || text == "" {
		return ""
	}
	if utf8.RuneCountInString(text) <= maxRunes {
		return text
	}
	if maxRunes == 1 {
		return "…"
	}
	return PreviewMarkdownSourceWithBudget(text, maxRunes-1)
}

// IndexDelta carries an incremental change between two wire-projected
// IndexSnapshot revisions. Clients apply it onto their cached snapshot when
// cur.Revision falls within [BaseRevision, max(BaseRevision, BaseMaxRevision)]
// and fall back to agent.index.list on a revision gap.
type IndexDelta struct {
	BaseRevision              uint64             `json:"base_revision"`
	BaseMaxRevision           uint64             `json:"base_max_revision,omitempty"`
	Revision                  uint64             `json:"revision"`
	Projects                  []Project          `json:"projects,omitempty"`
	ProjectRefs               []Project          `json:"project_refs,omitempty"`
	ProjectsReplaced          bool               `json:"projects_replaced,omitempty"` // both lists
	Profiles                  []ExecutionProfile `json:"profiles,omitempty"`
	ProfilesReplaced          bool               `json:"profiles_replaced,omitempty"`
	UpsertedSessions          []Session          `json:"upserted_sessions,omitempty"`
	RemovedSessionIDs         []string           `json:"removed_session_ids,omitempty"`
	UpsertedArchivedSessions  []Session          `json:"upserted_archived_sessions,omitempty"`
	RemovedArchivedSessionIDs []string           `json:"removed_archived_session_ids,omitempty"`
}

// IndexReply answers agent.index.list: the whole index, or, for a client that
// said which revision it knows, only what is newer.
type IndexReply struct {
	IndexSnapshot
	// InstanceID is the server process the revisions come from.
	InstanceID string `json:"instance_id,omitempty"`
	// Unchanged is set when the client has everything.
	Unchanged bool `json:"unchanged,omitempty"`
	// Delta leads from the revision the client knows to the newest one.
	Delta *IndexDelta `json:"delta,omitempty"`
}

func TruncateWireUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// StripInternalSessionFields returns a copy of sess with server-internal
// handoff/dedup SideChat payloads removed while preserving all full-detail
// fields needed when hydrating or inspecting a single session (such as full
// Orchestrator.ActivePlan and ProviderSubagent text).
func StripInternalSessionFields(sess Session) Session {
	out := sess
	out.EarlierThreads, out.RetiredThreads = nil, nil // only the session's own server reads them
	out.ContextClearedAtMs = 0
	if sess.TurnStall != nil {
		st := *sess.TurnStall
		if len(st.Command) > 120 {
			st.Command = TruncateWireUTF8Bytes(st.Command, 120)
		}
		out.TurnStall = &st
	}
	if r := sess.ResourceProtection; r != nil {
		cp := *r
		cp.Queue = nil
		cp.QueueOpts = nil
		cp.Event.Processes = nil
		cp.Event.MarkerProofs = nil
		out.ResourceProtection = &cp
	}
	if sess.SideChat != nil {
		sc := &SideChatState{
			ForkPending:              sess.SideChat.ForkPending,
			ForkedFromParent:         sess.SideChat.ForkedFromParent,
			CompletedTurnID:          sess.SideChat.CompletedTurnID,
			ContextDelivered:         sess.SideChat.ContextDelivered,
			MergeBackPending:         sess.SideChat.MergeBackPending,
			MergeBackSourceSessionID: sess.SideChat.MergeBackSourceSessionID,
		}
		if sess.SideChat.MergedBackAt != nil {
			v := *sess.SideChat.MergedBackAt
			sc.MergedBackAt = &v
		}
		if !sc.ForkPending &&
			!sc.ForkedFromParent &&
			sc.CompletedTurnID == "" &&
			!sc.ContextDelivered &&
			!sc.MergeBackPending &&
			sc.MergeBackSourceSessionID == "" &&
			sc.MergedBackAt == nil {
			out.SideChat = nil
		} else {
			out.SideChat = sc
		}
	}
	return out
}

// ProjectSessionForWire returns a copy of sess stripped of server-internal
// handoff/dedup payloads and bounded to UI preview limits for index transport.
func ProjectSessionForWire(sess Session) Session {
	out := StripInternalSessionFields(sess)
	if len(sess.ProviderThreads) > 0 {
		out.ProviderThreads = slices.Clone(sess.ProviderThreads)
	} else {
		out.ProviderThreads = nil
	}
	out.UserSelection = sess.UserSelection.Clone()
	if len(out.UserSelection.DefaultSkills) == 0 {
		out.UserSelection.DefaultSkills = nil
	}
	if len(out.UserSelection.FailoverChain) == 0 {
		out.UserSelection.FailoverChain = nil
	}
	if sess.PendingSelection != nil {
		cp := sess.PendingSelection.Clone()
		out.PendingSelection = &cp
	}
	if sess.PinnedAt != nil {
		v := *sess.PinnedAt
		out.PinnedAt = &v
	}
	if sess.TurnStartedAt != nil {
		v := *sess.TurnStartedAt
		out.TurnStartedAt = &v
	}
	if sess.SettledAt != nil {
		v := *sess.SettledAt
		out.SettledAt = &v
	}
	if sess.LastReadAt != nil {
		v := *sess.LastReadAt
		out.LastReadAt = &v
	}
	if sess.ArchivedAt != nil {
		v := *sess.ArchivedAt
		out.ArchivedAt = &v
	}

	if sess.ProviderSubagent != nil {
		sm := sess.ProviderSubagent.Clone()
		settled := IsSubagentSettledStatus(sm.Status)
		if settled {
			// Settled subagents' full prompt/result live in the parent turn item
			// and child session history; omitting Prompt and keeping a 120-rune
			// Result preview avoids bloating IndexSnapshot across hundreds of
			// historical subagents.
			sm.Prompt = ""
			sm.Result = previewWireRunes(sm.Result, wireSettledSubagentResultMaxRunes)
		} else {
			sm.Prompt = previewWireRunes(sm.Prompt, wireSubagentPromptMaxRunes)
			sm.Result = previewWireRunes(sm.Result, wireSubagentResultMaxRunes)
		}
		if sm.Workflow != nil {
			sm.Workflow = sm.Workflow.ProjectForWire(settled)
		}
		out.ProviderSubagent = sm
	}

	out.Schedulers = sess.Schedulers.Clone()
	if out.Schedulers.Orchestrator != nil && len(out.Schedulers.Orchestrator.ActivePlan) > wireOrchestratorActivePlanMaxBytes {
		out.Schedulers.Orchestrator.ActivePlan = TruncateWireUTF8Bytes(out.Schedulers.Orchestrator.ActivePlan, wireOrchestratorActivePlanMaxBytes)
	}
	if out.Schedulers.ClaudeCron != nil {
		for i := range out.Schedulers.ClaudeCron.Jobs {
			if len(out.Schedulers.ClaudeCron.Jobs[i].Prompt) > wireClaudeCronPromptMaxBytes {
				out.Schedulers.ClaudeCron.Jobs[i].Prompt = TruncateWireUTF8Bytes(out.Schedulers.ClaudeCron.Jobs[i].Prompt, wireClaudeCronPromptMaxBytes)
			}
		}
	}

	if len(out.LastError) > wireLastErrorMaxBytes {
		out.LastError = TruncateWireUTF8Bytes(out.LastError, wireLastErrorMaxBytes)
	}
	out.Triage = ProjectTriageForWire(sess.Triage)
	out.TopPending = ProjectPendingSummaryForWire(sess.TopPending)
	out.UsageLimitRecovery = CloneUsageLimitRecoveryState(sess.UsageLimitRecovery)
	out.RestartRecovery = CloneRestartRecoveryState(sess.RestartRecovery)
	return out
}

// ProjectIndexForWire returns a slim, wire-safe copy of snap suitable for
// server.bootstrap, agent.index.list, mutation responses, and index events.
func ProjectIndexForWire(snap IndexSnapshot) IndexSnapshot {
	out := IndexSnapshot{
		Revision: snap.Revision,
	}
	out.Projects = projectsForWire(snap.Projects)
	out.ProjectRefs = projectsForWire(snap.ProjectRefs)
	if len(snap.Sessions) > 0 {
		out.Sessions = make([]Session, len(snap.Sessions))
		for i, s := range snap.Sessions {
			out.Sessions[i] = ProjectSessionForWire(s)
		}
	}
	if len(snap.ArchivedSessions) > 0 {
		out.ArchivedSessions = make([]Session, len(snap.ArchivedSessions))
		for i, s := range snap.ArchivedSessions {
			out.ArchivedSessions[i] = ProjectSessionForWire(s)
		}
	}
	if len(snap.Profiles) > 0 {
		out.Profiles = make([]ExecutionProfile, len(snap.Profiles))
		for i, p := range snap.Profiles {
			cp := p.Clone()
			if len(cp.DefaultSkills) == 0 {
				cp.DefaultSkills = nil
			}
			if len(cp.FailoverChain) == 0 {
				cp.FailoverChain = nil
			}
			out.Profiles[i] = cp
		}
	}
	return out
}

// projectsForWire returns copies of projects that share nothing with the store.
func projectsForWire(projects []Project) []Project {
	if len(projects) == 0 {
		return nil
	}
	out := make([]Project, len(projects))
	for i, p := range projects {
		cp := p
		if p.PinnedAt != nil {
			v := *p.PinnedAt
			cp.PinnedAt = &v
		}
		if p.ArchivedAt != nil {
			v := *p.ArchivedAt
			cp.ArchivedAt = &v
		}
		cp.Host = p.Host.Clone()
		cp.Meta = nil
		if len(p.Meta) > 0 {
			cp.Meta = maps.Clone(p.Meta)
		}
		cp.Scripts = nil
		if len(p.Scripts) > 0 {
			cp.Scripts = slices.Clone(p.Scripts)
		}
		cp.ApprovalRules = CloneProjectApprovalRules(p.ApprovalRules)
		out[i] = cp
	}
	return out
}

// IndexDeltaHasChanges reports whether delta modifies any projects, profiles,
// or sessions rather than merely advancing revision metadata.
func IndexDeltaHasChanges(d IndexDelta) bool {
	return d.ProjectsReplaced ||
		d.ProfilesReplaced ||
		len(d.UpsertedSessions) > 0 ||
		len(d.RemovedSessionIDs) > 0 ||
		len(d.UpsertedArchivedSessions) > 0 ||
		len(d.RemovedArchivedSessionIDs) > 0
}

// ComputeIndexDelta diffs two wire-projected IndexSnapshots and reports whether
// any wire-visible field changed between prev and next.
func ComputeIndexDelta(prev, next IndexSnapshot) (IndexDelta, bool) {
	delta := IndexDelta{
		BaseRevision: prev.Revision,
		Revision:     next.Revision,
	}
	changed := false

	if !reflect.DeepEqual(prev.Projects, next.Projects) || !reflect.DeepEqual(prev.ProjectRefs, next.ProjectRefs) {
		delta.Projects = next.Projects
		delta.ProjectRefs = next.ProjectRefs
		delta.ProjectsReplaced = true
		changed = true
	}
	if !reflect.DeepEqual(prev.Profiles, next.Profiles) {
		delta.Profiles = next.Profiles
		delta.ProfilesReplaced = true
		changed = true
	}

	upserted, removed := diffSessionSlices(prev.Sessions, next.Sessions)
	if len(upserted) > 0 || len(removed) > 0 {
		delta.UpsertedSessions = upserted
		delta.RemovedSessionIDs = removed
		changed = true
	}

	archUpserted, archRemoved := diffSessionSlices(prev.ArchivedSessions, next.ArchivedSessions)
	if len(archUpserted) > 0 || len(archRemoved) > 0 {
		delta.UpsertedArchivedSessions = archUpserted
		delta.RemovedArchivedSessionIDs = archRemoved
		changed = true
	}

	return delta, changed
}

func diffSessionSlices(prev, next []Session) (upserted []Session, removed []string) {
	prevByID := make(map[string]Session, len(prev))
	for _, s := range prev {
		prevByID[s.ID] = s
	}
	nextIDs := make(map[string]struct{}, len(next))
	for _, s := range next {
		nextIDs[s.ID] = struct{}{}
		old, exists := prevByID[s.ID]
		if !exists || !reflect.DeepEqual(old, s) {
			upserted = append(upserted, s)
		}
	}
	for _, s := range prev {
		if _, ok := nextIDs[s.ID]; !ok {
			removed = append(removed, s.ID)
		}
	}
	return upserted, removed
}

// IndexDeltaKnown reports whether an index held at a revision already has what
// delta brings: delta is older, or led to that very revision before the index
// was fetched.
func IndexDeltaKnown(held uint64, delta IndexDelta) bool {
	if delta.Revision != held {
		return delta.Revision < held
	}
	return !IndexDeltaHasChanges(delta) || held > max(delta.BaseRevision, delta.BaseMaxRevision)
}

// ApplyIndexDelta applies delta onto cur when cur.Revision falls within
// [delta.BaseRevision, max(delta.BaseRevision, delta.BaseMaxRevision)].
// Returns (cur, false) on a revision mismatch so the caller can resync via
// agent.index.list.
func ApplyIndexDelta(cur IndexSnapshot, delta IndexDelta) (IndexSnapshot, bool) {
	maxBase := delta.BaseRevision
	if delta.BaseMaxRevision > maxBase {
		maxBase = delta.BaseMaxRevision
	}
	if cur.Revision < delta.BaseRevision || cur.Revision > maxBase {
		return cur, false
	}
	out := IndexSnapshot{
		Projects:         cur.Projects,
		ProjectRefs:      cur.ProjectRefs,
		Profiles:         cur.Profiles,
		Sessions:         cur.Sessions,
		ArchivedSessions: cur.ArchivedSessions,
		Revision:         delta.Revision,
	}
	if delta.ProjectsReplaced {
		out.Projects = slices.Clone(delta.Projects)
		out.ProjectRefs = slices.Clone(delta.ProjectRefs)
	}
	if delta.ProfilesReplaced {
		out.Profiles = slices.Clone(delta.Profiles)
	}
	if len(delta.UpsertedSessions) > 0 || len(delta.RemovedSessionIDs) > 0 {
		out.Sessions = applySessionSliceDelta(cur.Sessions, delta.UpsertedSessions, delta.RemovedSessionIDs)
		sortActiveSessions(out.Sessions)
	}
	if len(delta.UpsertedArchivedSessions) > 0 || len(delta.RemovedArchivedSessionIDs) > 0 {
		out.ArchivedSessions = applySessionSliceDelta(cur.ArchivedSessions, delta.UpsertedArchivedSessions, delta.RemovedArchivedSessionIDs)
		sortArchivedSessions(out.ArchivedSessions)
	}
	out.ArchivedSessions = withoutSessions(out.ArchivedSessions, delta.UpsertedSessions)
	return out, true
}

// withoutSessions is archived without the sessions that are active again: a
// delta for a client that asked to omit the archive does not say they left it.
func withoutSessions(archived, active []Session) []Session {
	if len(archived) == 0 || len(active) == 0 {
		return archived
	}
	back := make(map[string]bool, len(active))
	for i := range active {
		back[active[i].ID] = true
	}
	isBack := func(s Session) bool { return back[s.ID] }
	if !slices.ContainsFunc(archived, isBack) {
		return archived
	}
	return slices.DeleteFunc(slices.Clone(archived), isBack)
}

func applySessionSliceDelta(cur []Session, upserted []Session, removed []string) []Session {
	removedSet := make(map[string]struct{}, len(removed))
	for _, id := range removed {
		if id = strings.TrimSpace(id); id != "" {
			removedSet[id] = struct{}{}
		}
	}
	upsertByID := make(map[string]Session, len(upserted))
	for _, s := range upserted {
		upsertByID[s.ID] = s
	}

	next := make([]Session, 0, len(cur)+len(upserted))
	seen := make(map[string]struct{}, len(cur)+len(upserted))
	for _, s := range cur {
		if _, drop := removedSet[s.ID]; drop {
			continue
		}
		if replacement, ok := upsertByID[s.ID]; ok {
			next = append(next, replacement)
		} else {
			next = append(next, s)
		}
		seen[s.ID] = struct{}{}
	}
	for _, s := range upserted {
		if _, ok := seen[s.ID]; ok {
			continue
		}
		if _, drop := removedSet[s.ID]; drop {
			continue
		}
		next = append(next, s)
	}
	return next
}

func sortActiveSessions(sessions []Session) {
	sort.SliceStable(sessions, func(i, j int) bool {
		if sessions[i].UpdatedAt != sessions[j].UpdatedAt {
			return sessions[i].UpdatedAt > sessions[j].UpdatedAt
		}
		return sessions[i].ID < sessions[j].ID
	})
}

func sortArchivedSessions(archived []Session) {
	sort.SliceStable(archived, func(i, j int) bool {
		var ai, aj int64
		if archived[i].ArchivedAt != nil {
			ai = *archived[i].ArchivedAt
		}
		if archived[j].ArchivedAt != nil {
			aj = *archived[j].ArchivedAt
		}
		if ai != aj {
			return ai > aj
		}
		if archived[i].UpdatedAt != archived[j].UpdatedAt {
			return archived[i].UpdatedAt > archived[j].UpdatedAt
		}
		return archived[i].ID < archived[j].ID
	})
}
