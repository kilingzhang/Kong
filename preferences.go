package main

import (
	"fmt"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	creationui "kong/internal/ui/creation"
	"strings"
)

func (a *app) isRDToolbarItemHidden(id string) bool {
	for _, hidden := range a.prefs.RemoteDesktop.HiddenToolbar {
		if hidden == id {
			return true
		}
	}
	return false
}

func (a *app) toggleRDToolbarItemHidden(id string) {
	id = strings.TrimSpace(id)
	if id == "" {
		return
	}
	next := make([]string, 0, len(a.prefs.RemoteDesktop.HiddenToolbar)+1)
	found := false
	for _, h := range a.prefs.RemoteDesktop.HiddenToolbar {
		if h == id {
			found = true
			continue
		}
		next = append(next, h)
	}
	if !found {
		next = append(next, id)
	}
	a.prefs.RemoteDesktop.HiddenToolbar = next
	a.preferencesChanged()
}

func (a *app) addRDQuickInput(label, text string) {
	if text == "" {
		return
	}
	label = strings.TrimSpace(label)
	id := fmt.Sprintf("qi-%d", len(a.prefs.RemoteDesktop.QuickInputs)+1)
	for {
		dup := false
		for _, it := range a.prefs.RemoteDesktop.QuickInputs {
			if it.ID == id {
				dup = true
				break
			}
		}
		if !dup {
			break
		}
		id += "x"
	}
	a.prefs.RemoteDesktop.QuickInputs = append(a.prefs.RemoteDesktop.QuickInputs, prefs.RDQuickInput{
		ID:    id,
		Label: label,
		Text:  text,
	})
	a.preferencesChanged()
}

func (a *app) removeRDQuickInput(id string) {
	next := make([]prefs.RDQuickInput, 0, len(a.prefs.RemoteDesktop.QuickInputs))
	for _, it := range a.prefs.RemoteDesktop.QuickInputs {
		if it.ID != id {
			next = append(next, it)
		}
	}
	a.prefs.RemoteDesktop.QuickInputs = next
	a.preferencesChanged()
}

func (a *app) composerSelectionForProject(projectID string) (prefs.ComposerProjectSelection, bool) {
	pid := strings.TrimSpace(projectID)
	if pid == "" || len(a.prefs.Composer.Projects) == 0 {
		return prefs.ComposerProjectSelection{}, false
	}
	if sel, ok := a.prefs.Composer.Projects[pid]; ok {
		return sel.Clone(), true
	}
	// Cross-device MeshProfile fallback: a project used locally on another node
	// is persisted under its unqualified raw ID (`proj-...`), whereas controlling
	// that node remotely qualifies it as `@<peer>/<rawID>` (and vice versa).
	sid, rawID := splitServerEntityID(pid)
	if sid != localServerID && rawID != "" {
		if _, conflictsLocal := a.agentFindProject(rawID); !conflictsLocal {
			if sel, ok := a.prefs.Composer.Projects[rawID]; ok {
				return sel.Clone(), true
			}
		}
		return prefs.ComposerProjectSelection{}, false
	}
	ownHostID := strings.TrimSpace(a.server.status.HostID)
	if ownHostID == "" {
		if gw := a.gateway(); gw != nil {
			ownHostID = strings.TrimSpace(gw.HostID())
		}
	}
	ownHex := strings.TrimPrefix(ownHostID, "hostid:")
	if ownHex != "" {
		suffix := "/" + pid
		for key, sel := range a.prefs.Composer.Projects {
			if !strings.HasSuffix(key, suffix) {
				continue
			}
			kSID, kRaw := splitServerEntityID(key)
			if kRaw == pid && kSID != localServerID && (strings.EqualFold(kSID, ownHostID) || strings.Contains(strings.ToLower(kSID), strings.ToLower(ownHex))) {
				return sel.Clone(), true
			}
		}
	}
	return prefs.ComposerProjectSelection{}, false
}

func (a *app) setComposerSelectionForProjectFull(projectID string, sel prefs.ComposerProjectSelection) {
	pid := strings.TrimSpace(projectID)
	if pid == "" {
		return
	}
	sel = sel.Normalized()
	if prev, ok := a.prefs.Composer.Projects[pid]; ok && prev.Equal(sel) {
		return
	}
	if sel.IsZero() {
		delete(a.prefs.Composer.Projects, pid)
	} else {
		if a.prefs.Composer.Projects == nil {
			a.prefs.Composer.Projects = make(map[string]prefs.ComposerProjectSelection)
		}
		a.prefs.Composer.Projects[pid] = sel
	}
	if a.persistSettings {
		a.profileSync().PushMeshProfileAsync()
	}
}

func (a *app) rememberedNewSessionProjectID() string {
	if a == nil {
		return ""
	}
	return strings.TrimSpace(a.prefs.Composer.LastProjectID)
}

func (a *app) setRememberedNewSessionProjectID(projectID string) {
	if a == nil {
		return
	}
	pid := strings.TrimSpace(projectID)
	if pid == "" || pid == creationui.VirtualProjectID {
		return
	}
	if proj, ok := a.agentFindProject(pid); ok && proj.IsCreation() {
		return
	}
	if strings.TrimSpace(a.prefs.Composer.LastProjectID) == pid {
		return
	}
	a.prefs.Composer.LastProjectID = pid
	if a.persistSettings {
		a.profileSync().PushMeshProfileAsync()
	}
}

func (a *app) promptSuggestionsEnabledForSession(sessionID string) bool {
	if a == nil {
		return false
	}
	if a.prefs.Developer.PromptSuggestions {
		return true
	}
	if sess, ok := a.agentFindSession(sessionID); ok && sess.EffectiveEngine() == agentproto.EngineFake {
		return true
	}
	return false
}
