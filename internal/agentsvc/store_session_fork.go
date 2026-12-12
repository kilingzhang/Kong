//go:build !ios && !android

package agentsvc

import (
	"strings"

	"kong/internal/agentproto"
)

// CreateForkedSession persists a forked child session linked to src.
func (s *Store) CreateForkedSession(src agentproto.Session, newThreadID, title, model, effort, runtimeMode string, titleAuto bool) (agentproto.Session, agentproto.IndexSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	hasProj := false
	for i := range s.projects {
		if s.projects[i].ID == src.ProjectID && s.projects[i].ArchivedAt == nil {
			hasProj = true
			break
		}
	}
	if !hasProj {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, ErrProjectNotFound
	}

	nowMs := s.now().UnixMilli()
	sourceSel := agentproto.NormalizeExecutionProfile(src.UserSelection)
	nativeSel, selected := ForkSelectionProfiles(src, model, effort)
	sel := selected
	var pending *agentproto.ExecutionProfile
	if strings.TrimSpace(newThreadID) != "" &&
		!sameForkProvider(sourceSel, selected) {
		// The native fork belongs to the source provider. Keep that provider as
		// the live selection and stage the user's newer choice for the first turn.
		sel = nativeSel
		staged := selected.Clone()
		pending = &staged
	}
	mode := src.RuntimeMode
	if strings.TrimSpace(runtimeMode) != "" {
		mode = runtimeMode
	}

	var sc *agentproto.SideChatState
	if inline := agentproto.SideChatInlineContext(src); inline != "" {
		sc = &agentproto.SideChatState{ContextDigest: inline}
	}

	forked := agentproto.Session{
		ID:        newID("sess"),
		ProjectID: src.ProjectID,
		Title:     strings.TrimSpace(title),
		TitleAuto: titleAuto && strings.TrimSpace(title) != "",
		Lineage: agentproto.SessionLineage{
			Kind:         agentproto.LineageKindRoot,
			ForkedFromID: src.ID,
			Role:         src.Lineage.Role,
		},
		SideChat:         sc,
		UserSelection:    sel,
		PendingSelection: pending,
		RuntimeMode:      agentproto.NormalizeRuntimeMode(mode),
		ProviderThreads:  []agentproto.ProviderThreadBinding{},
		Status:           "idle",
		CreatedAt:        nowMs,
		UpdatedAt:        nowMs,
	}
	if strings.TrimSpace(newThreadID) != "" {
		binding := sourceSel
		if active, ok := src.ActiveThread(); ok {
			binding = agentproto.NormalizeExecutionProfile(agentproto.ExecutionProfile{
				Driver:             active.Driver,
				ProviderInstanceID: active.ProviderInstanceID,
				ServerID:           active.ServerID,
			})
		}
		forked.BindProviderThread(binding.Driver, binding.ProviderInstanceID, binding.ServerID, newThreadID, nowMs)
	}
	if err := s.appendSessionLocked(forked); err != nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, err
	}
	return agentproto.CloneSession(forked), s.snapshotLocked(), nil
}

// ForkSelectionProfiles resolves the provider selection for a native fork and
// the selection the forked session should use. A native thread always belongs
// to the source provider, so a cross-provider selection stays staged rather
// than being sent to the old provider as a foreign model name.
func ForkSelectionProfiles(src agentproto.Session, model, effort string) (native, selected agentproto.ExecutionProfile) {
	source := agentproto.NormalizeExecutionProfile(src.UserSelection)
	selected = src.EffectiveUserSelection()
	if strings.TrimSpace(model) != "" {
		selected.Model = strings.TrimSpace(model)
	}
	if strings.TrimSpace(effort) != "" {
		selected.Effort = strings.TrimSpace(effort)
	}
	selected = agentproto.NormalizeExecutionProfile(selected)
	native = selected
	if !sameForkProvider(source, selected) {
		native = source
	}
	return native, selected
}

// sameForkProvider reports whether a native forked thread can back both
// execution selections without crossing providers or remote hosts.
func sameForkProvider(a, b agentproto.ExecutionProfile) bool {
	an := agentproto.NormalizeExecutionProfile(a)
	bn := agentproto.NormalizeExecutionProfile(b)
	return strings.EqualFold(strings.TrimSpace(an.Driver), strings.TrimSpace(bn.Driver)) &&
		strings.TrimSpace(an.ProviderInstanceID) == strings.TrimSpace(bn.ProviderInstanceID) &&
		strings.TrimSpace(an.ServerID) == strings.TrimSpace(bn.ServerID)
}
