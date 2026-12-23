//go:build !ios && !android

package agentsvc

import (
	"path/filepath"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// SetProjectExtraRoots updates authorized external directories (including optional "*")
// for an active project and persists the change.
func (s *Store) SetProjectExtraRoots(projectID string, extraRoots []kongproto.ExtraRoot) (agentproto.Project, agentproto.IndexSnapshot, error) {
	pid := strings.TrimSpace(projectID)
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
	cleaned := make([]kongproto.ExtraRoot, 0, len(extraRoots))
	seenAlias := make(map[string]bool)
	for _, er := range extraRoots {
		scope := strings.TrimSpace(er.Scope)
		if scope == "" {
			scope = kongproto.ExtraRootScopeDir
		}
		if scope == kongproto.ExtraRootScopeAll {
			if seenAlias["*"] {
				continue
			}
			seenAlias["*"] = true
			cleaned = append(cleaned, kongproto.ExtraRoot{
				Alias:    "*",
				Scope:    kongproto.ExtraRootScopeAll,
				ReadOnly: er.ReadOnly,
			})
			continue
		}
		alias := strings.TrimSpace(er.Alias)
		hostPath := filepath.Clean(strings.TrimSpace(er.HostPath))
		if alias == "" || hostPath == "" || seenAlias[alias] {
			continue
		}
		seenAlias[alias] = true
		cleaned = append(cleaned, kongproto.ExtraRoot{
			Alias:    alias,
			Scope:    kongproto.ExtraRootScopeDir,
			ReadOnly: er.ReadOnly,
			HostPath: hostPath,
		})
	}
	prev := cloneProject(s.projects[idx])
	s.projects[idx].ExtraRoots = cleaned
	s.projects[idx].UpdatedAt = s.now().UnixMilli()
	s.revision++
	if err := s.saveLocked(); err != nil {
		s.projects[idx] = prev
		s.revision--
		return agentproto.Project{}, agentproto.IndexSnapshot{}, err
	}
	return cloneProject(s.projects[idx]), s.snapshotLocked(), nil
}
