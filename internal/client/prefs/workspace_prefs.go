package prefs

import (
	"fmt"
	"math"
	"strings"
	"time"
)

// IsToolbarItemHidden reports whether id is present in HiddenToolbar.
func (p *RemoteDesktopPreferences) IsToolbarItemHidden(id string) bool {
	if p == nil {
		return false
	}
	for _, hidden := range p.HiddenToolbar {
		if hidden == id {
			return true
		}
	}
	return false
}

// ToggleToolbarItemHidden toggles id inside HiddenToolbar and reports whether prefs changed.
func (p *RemoteDesktopPreferences) ToggleToolbarItemHidden(id string) bool {
	if p == nil {
		return false
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return false
	}
	next := make([]string, 0, len(p.HiddenToolbar)+1)
	found := false
	for _, h := range p.HiddenToolbar {
		if h == id {
			found = true
			continue
		}
		next = append(next, h)
	}
	if !found {
		next = append(next, id)
	}
	p.HiddenToolbar = next
	return true
}

// AddQuickInput appends a custom quick-input entry with a unique ID and reports whether prefs changed.
func (p *RemoteDesktopPreferences) AddQuickInput(label, text string) bool {
	if p == nil || text == "" {
		return false
	}
	label = strings.TrimSpace(label)
	id := fmt.Sprintf("qi-%d", len(p.QuickInputs)+1)
	for {
		dup := false
		for _, it := range p.QuickInputs {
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
	p.QuickInputs = append(p.QuickInputs, RDQuickInput{
		ID:    id,
		Label: label,
		Text:  text,
	})
	return true
}

// RemoveQuickInput removes any quick input matching id and reports whether any existed.
func (p *RemoteDesktopPreferences) RemoveQuickInput(id string) bool {
	if p == nil {
		return false
	}
	next := make([]RDQuickInput, 0, len(p.QuickInputs))
	removed := false
	for _, it := range p.QuickInputs {
		if it.ID == id {
			removed = true
			continue
		}
		next = append(next, it)
	}
	p.QuickInputs = next
	return removed
}

// ComposerSelectionKey names the composer selection remembered for a project.
// Every device has its own agents and models, so a project whose agent runs on
// another device remembers one selection for each of them.
func ComposerSelectionKey(projectID, deviceID string) string {
	if projectID == "" || deviceID == "" {
		return projectID
	}
	return projectID + "#" + deviceID
}

// LookupProjectSelection resolves remembered composer selections for projectID,
// falling back across qualified remote IDs and matching local host IDs for MeshProfile continuity.
func (p *ComposerPreferences) LookupProjectSelection(
	projectID string,
	localServerID string,
	ownHostID string,
	splitEntityID func(string) (serverID, rawID string),
	hasLocalProject func(string) bool,
) (ComposerProjectSelection, bool) {
	pid := strings.TrimSpace(projectID)
	if p == nil || pid == "" || len(p.Projects) == 0 {
		return ComposerProjectSelection{}, false
	}
	if sel, ok := p.Projects[pid]; ok {
		return sel.Clone(), true
	}
	if splitEntityID == nil {
		return ComposerProjectSelection{}, false
	}
	// Cross-device MeshProfile fallback: a project used locally on another node
	// is persisted under its unqualified raw ID (`proj-...`), whereas controlling
	// that node remotely qualifies it as `@<peer>/<rawID>` (and vice versa).
	sid, rawID := splitEntityID(pid)
	if sid != localServerID && rawID != "" {
		rawProjectID, _, _ := strings.Cut(rawID, "#")
		conflictsLocal := hasLocalProject != nil && hasLocalProject(rawProjectID)
		if !conflictsLocal {
			if sel, ok := p.Projects[rawID]; ok {
				return sel.Clone(), true
			}
		}
		return ComposerProjectSelection{}, false
	}
	ownHostID = strings.TrimSpace(ownHostID)
	ownHex := strings.TrimPrefix(ownHostID, "hostid:")
	if ownHex != "" {
		suffix := "/" + pid
		for key, sel := range p.Projects {
			if !strings.HasSuffix(key, suffix) {
				continue
			}
			kSID, kRaw := splitEntityID(key)
			if kRaw == pid && kSID != localServerID && (strings.EqualFold(kSID, ownHostID) || strings.Contains(strings.ToLower(kSID), strings.ToLower(ownHex))) {
				return sel.Clone(), true
			}
		}
	}
	return ComposerProjectSelection{}, false
}

// SetProjectSelection stores or deletes the normalized composer selection for projectID
// and reports whether any stored value changed.
func (p *ComposerPreferences) SetProjectSelection(projectID string, sel ComposerProjectSelection) bool {
	if p == nil {
		return false
	}
	pid := strings.TrimSpace(projectID)
	if pid == "" {
		return false
	}
	sel = sel.Normalized()
	if prev, ok := p.Projects[pid]; ok && prev.Equal(sel) {
		return false
	}
	if sel.IsZero() {
		if _, ok := p.Projects[pid]; !ok {
			return false
		}
		delete(p.Projects, pid)
		return true
	}
	if p.Projects == nil {
		p.Projects = make(map[string]ComposerProjectSelection)
	}
	p.Projects[pid] = sel
	return true
}

// SetLastProjectID updates LastProjectID unless skipProject(pid) returns true or the value is unchanged.
func (p *ComposerPreferences) SetLastProjectID(projectID string, skipProject func(string) bool) bool {
	if p == nil {
		return false
	}
	pid := strings.TrimSpace(projectID)
	if pid == "" || (skipProject != nil && skipProject(pid)) {
		return false
	}
	if strings.TrimSpace(p.LastProjectID) == pid {
		return false
	}
	p.LastProjectID = pid
	return true
}

const (
	// maxUsedProjects is how many projects' last use a device remembers.
	maxUsedProjects = 64
	// projectUseStep is how much newer a repeated use of the most recent
	// project must be to be stored again: it changes no order, only the disk.
	projectUseStep = 10 * time.Minute
)

// NoteProjectUsed records that the user used projectID at now and reports
// whether anything worth saving changed.
func (p *ComposerPreferences) NoteProjectUsed(projectID string, now time.Time) bool {
	pid := strings.TrimSpace(projectID)
	if p == nil || pid == "" {
		return false
	}
	at := now.UnixMilli()
	prev, newest := p.ProjectUsedAt[pid], int64(0)
	oldestID, oldest := "", int64(math.MaxInt64)
	for id, used := range p.ProjectUsedAt {
		newest = max(newest, used)
		if id != pid && used < oldest {
			oldestID, oldest = id, used
		}
	}
	if prev > 0 && prev == newest && at-prev < projectUseStep.Milliseconds() {
		return false
	}
	if p.ProjectUsedAt == nil {
		p.ProjectUsedAt = make(map[string]int64)
	}
	if prev == 0 && len(p.ProjectUsedAt) >= maxUsedProjects {
		delete(p.ProjectUsedAt, oldestID)
	}
	p.ProjectUsedAt[pid] = max(at, newest+1)
	return true
}
