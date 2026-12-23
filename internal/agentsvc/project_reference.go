//go:build !ios && !android

package agentsvc

import (
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"kong/internal/agentproto"
)

// ErrProjectElsewhere is the reason a project cannot be used here: its
// computer has not told this one about it yet.
var ErrProjectElsewhere = errors.New("the computer that holds this project is not connected")

// A chat here can work on a project of another computer (docs/specs/chat-home.md
// 3.2). The store then keeps a reference to that project. FindSession hands it
// out the way the agent sees it, with the folder where it is mounted here, so
// what runs an agent needs no other path. FindProject and the project list
// never return one: whoever acts on a project's folder means one of this
// computer.

// mountPathFunc returns where this computer mounts the folder that device
// lends to a session. It is the same for every loan of that session.
type mountPathFunc func(device, sessionID, name string) string

func (s *Store) setMountPath(fn mountPathFunc) {
	s.mu.Lock()
	s.mountPath = fn
	s.mu.Unlock()
}

// PutProjectReference adds or refreshes the reference to a project that
// another computer holds.
func (s *Store) PutProjectReference(ref agentproto.Project) (agentproto.IndexSnapshot, bool, error) {
	if !ref.IsElsewhere() || strings.TrimSpace(ref.ID) == "" {
		return agentproto.IndexSnapshot{}, false, ErrProjectNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	prev := slices.Clone(s.projects)
	idx := slices.IndexFunc(s.projects, func(p agentproto.Project) bool { return p.ID == ref.ID })
	if idx < 0 {
		s.projects = append(s.projects, cloneProject(ref))
	} else {
		have := s.projects[idx]
		if !have.IsElsewhere() {
			// This computer holds the project itself.
			return agentproto.IndexSnapshot{}, false, ErrProjectNotFound
		}
		ref.Host = ref.Host.Clone()
		ref.Host.Hooks = have.Host.Hooks
		if reflect.DeepEqual(cloneProject(have), cloneProject(ref)) {
			return s.snapshotLocked(), false, nil
		}
		s.projects[idx] = cloneProject(ref)
	}
	s.revision++
	if err := s.saveLocked(); err != nil {
		s.projects = prev
		s.revision--
		return agentproto.IndexSnapshot{}, false, err
	}
	return s.snapshotLocked(), true, nil
}

// ChooseProjectHooks notes what the user decided about hooks of a project that
// another computer holds. choose gets the choices made so far and changes them.
func (s *Store) ChooseProjectHooks(projectID string, choose func(map[string]agentproto.HookChoice)) (agentproto.IndexSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx := slices.IndexFunc(s.projects, func(p agentproto.Project) bool { return p.ID == projectID && p.IsElsewhere() })
	if idx < 0 {
		return agentproto.IndexSnapshot{}, ErrProjectNotFound
	}
	prev := s.projects[idx]
	next := cloneProject(prev)
	if next.Host.Hooks == nil {
		next.Host.Hooks = make(map[string]agentproto.HookChoice)
	}
	choose(next.Host.Hooks)
	s.projects[idx] = next
	s.revision++
	if err := s.saveLocked(); err != nil {
		s.projects[idx] = prev
		s.revision--
		return agentproto.IndexSnapshot{}, err
	}
	return s.snapshotLocked(), nil
}

// ProjectReference returns the reference to a project that another computer
// holds.
func (s *Store) ProjectReference(projectID string) (agentproto.Project, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for i := range s.projects {
		if s.projects[i].ID == projectID && s.projects[i].IsElsewhere() {
			return cloneProject(s.projects[i]), true
		}
	}
	return agentproto.Project{}, false
}

// projectSeenBy returns project the way the agent of sess sees it.
func projectSeenBy(sess *agentproto.Session, project agentproto.Project) agentproto.Project {
	out := cloneProject(project)
	if out.IsElsewhere() {
		out.RootPath = sess.MountRoot()
	}
	return out
}

// placeSessionLocked fills in where a new session's project is. A session on
// another computer's project gets the folder it will be mounted at, and a
// child that runs inside its parent's agent shares the parent's.
func (s *Store) placeSessionLocked(sess *agentproto.Session) error {
	idx := slices.IndexFunc(s.projects, func(p agentproto.Project) bool { return p.ID == sess.ProjectID })
	if idx < 0 || !s.projects[idx].IsElsewhere() {
		return nil
	}
	project := &s.projects[idx]
	sess.ProjectHost = project.Host.Device
	if parentID := sess.Lineage.ParentSessionID; parentID != "" && sess.ProviderSubagent != nil {
		if at := slices.IndexFunc(s.sessions, func(p agentproto.Session) bool { return p.ID == parentID }); at >= 0 {
			sess.AttachedWorkspace = s.sessions[at].AttachedWorkspace.Clone()
		}
	}
	if sess.MountRoot() != "" {
		return nil
	}
	if s.mountPath == nil {
		return ErrProjectElsewhere
	}
	root := s.mountPath(project.Host.Device, sess.ID, firstNonEmptyString(strings.TrimSpace(project.Name), lastPathElement(project.RootPath)))
	if root == "" {
		return ErrProjectElsewhere
	}
	sess.AttachedWorkspace = &agentproto.AttachedWorkspaceState{MountRoot: filepath.Clean(root)}
	return nil
}

// lastPathElement returns the last folder of a path of any system.
func lastPathElement(path string) string {
	path = strings.TrimRight(strings.TrimSpace(path), `/\`)
	return path[strings.LastIndexAny(path, `/\`)+1:]
}

// pruneProjectReferenceLocked drops the reference no session needs any more.
func (s *Store) pruneProjectReferenceLocked(projectID string) bool {
	if slices.ContainsFunc(s.sessions, func(sess agentproto.Session) bool { return sess.ProjectID == projectID }) {
		return false
	}
	before := len(s.projects)
	s.projects = slices.DeleteFunc(s.projects, func(p agentproto.Project) bool { return p.ID == projectID && p.IsElsewhere() })
	return len(s.projects) != before
}
