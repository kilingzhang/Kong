//go:build !ios && !android

package agentsvc

import (
	"fmt"
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/issues"
)

// The stages of a project's tasks belong to the project's own record, on its
// device (docs/specs/tasks.md 2.4).

// SetProjectIssueStages gives a project its own stages, or the usual ones for
// none. Its tasks keep the stage they have.
func (s *Service) SetProjectIssueStages(projectID string, stages []string) (agentproto.Project, agentproto.IndexSnapshot, error) {
	stages, err := issues.CleanStages(stages)
	if err != nil {
		return agentproto.Project{}, agentproto.IndexSnapshot{}, err
	}
	proj, snap, err := s.store.SetProjectIssueStages(projectID, stages)
	if err != nil {
		return agentproto.Project{}, agentproto.IndexSnapshot{}, err
	}
	s.notifyIndexChanged(snap)
	return proj, snap, nil
}

// SetProjectIssueStages stores the stages of an active project.
func (s *Store) SetProjectIssueStages(projectID string, stages []string) (agentproto.Project, agentproto.IndexSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.projects, func(p agentproto.Project) bool { return p.ID == projectID && p.ArchivedAt == nil })
	if i < 0 {
		return agentproto.Project{}, agentproto.IndexSnapshot{}, ErrProjectNotFound
	}
	prev := cloneProject(s.projects[i])
	s.projects[i].IssueStages = stages
	s.projects[i].UpdatedAt = s.now().UnixMilli()
	s.revision++
	if err := s.saveLocked(); err != nil {
		s.projects[i] = prev
		s.revision--
		return agentproto.Project{}, agentproto.IndexSnapshot{}, err
	}
	return cloneProject(s.projects[i]), s.snapshotLocked(), nil
}

// stagesOf are the stages a task of p can have. It reports false when the
// project's computer cannot say now.
func (c issueCall) stagesOf(p *agentproto.IssueProject) ([]string, bool) {
	if p == nil {
		return agentproto.DefaultIssueStages, true
	}
	var proj agentproto.Project
	known := false
	if p.Device == c.thisComputer() {
		proj, known = c.store.FindProject(p.ID)
	} else {
		for _, o := range c.otherComputers() {
			if i := slices.IndexFunc(o.Projects, func(q agentproto.Project) bool { return q.ID == p.ID }); i >= 0 && o.HostID == p.Device {
				proj, known = o.Projects[i], true
			}
		}
	}
	if known && len(proj.IssueStages) == 0 {
		return agentproto.DefaultIssueStages, true
	}
	return proj.IssueStages, known
}

// stage finds the stage an agent names among those a task of p can have. now is
// the one it has.
func (c issueCall) stage(name string, p *agentproto.IssueProject, now string) (string, error) {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" || strings.EqualFold(name, "none") {
		return "", nil
	}
	if strings.EqualFold(name, now) {
		return now, nil
	}
	stages, known := c.stagesOf(p)
	if i := slices.IndexFunc(stages, func(s string) bool { return strings.EqualFold(s, name) }); i >= 0 {
		return stages[i], nil
	}
	if !known {
		return name, nil
	}
	return "", fmt.Errorf("no stage %q. This task can have %s, or none", name, strings.Join(stages, ", "))
}
