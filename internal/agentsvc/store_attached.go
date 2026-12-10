//go:build !ios && !android

package agentsvc

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

const ephemeralProjectPrefix = "proj-ephemeral-"

// IsEphemeralProjectID reports whether projectID is a Runner-side transient
// in-memory project created solely for an attached remote workspace session.
func IsEphemeralProjectID(projectID string) bool {
	return strings.HasPrefix(strings.TrimSpace(projectID), ephemeralProjectPrefix)
}

// CreateEphemeralAttachedSession creates a strictly in-memory project and
// session bound to mountPath on Runner B without persisting to kong.db.
func (s *Store) CreateEphemeralAttachedSession(opts agentproto.CreateSessionOptions, mountPath string) (agentproto.Session, agentproto.IndexSnapshot, error) {
	if opts.AttachedWorkspace == nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, fmt.Errorf("attached_workspace is required")
	}
	cleanMount := filepath.Clean(strings.TrimSpace(mountPath))
	if cleanMount == "" {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, ErrInvalidRootPath
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	nowMs := s.now().UnixMilli()
	sessID := newID("sess")
	projID := ephemeralProjectPrefix + sessID
	repoName := firstNonEmptyString(strings.TrimSpace(opts.AttachedWorkspace.RepoName), filepath.Base(cleanMount))

	proj := agentproto.Project{
		ID:         projID,
		Name:       repoName,
		RootPath:   cleanMount,
		ExtraRoots: append([]kongproto.ExtraRoot(nil), opts.AttachedWorkspace.ExtraRoots...),
		CreatedAt:  nowMs,
		UpdatedAt:  nowMs,
	}
	s.projects = append(s.projects, proj)

	role := strings.TrimSpace(opts.Role)
	lineage := agentproto.SessionLineage{Kind: agentproto.LineageKindRoot, Role: role}
	if opts.Lineage != nil {
		lineage = *opts.Lineage
		if lineage.Kind == "" {
			lineage.Kind = agentproto.LineageKindRoot
		}
	}

	var sel agentproto.ExecutionProfile
	if opts.UserSelection != nil {
		sel = agentproto.NormalizeExecutionProfile(*opts.UserSelection)
	} else {
		sel = agentproto.NewUserSelectionProfile(opts.Engine, opts.Model, opts.ReasoningEffort, opts.ServiceTier)
		if strings.TrimSpace(opts.ContextWindow) != "" {
			sel.ContextWindow = strings.TrimSpace(opts.ContextWindow)
		}
		if opts.AlwaysThinking != nil {
			v := *opts.AlwaysThinking
			sel.AlwaysThinking = &v
		}
		if opts.Ultracode {
			sel.Ultracode = true
		}
		sel = agentproto.NormalizeExecutionProfile(sel)
	}

	mode := agentproto.NormalizeRuntimeMode(firstNonEmptyString(opts.RuntimeMode, opts.AttachedWorkspace.RuntimeMode))
	sess := agentproto.Session{
		ID:              sessID,
		ProjectID:       projID,
		Title:           firstNonEmptyString(strings.TrimSpace(opts.Title), repoName),
		TitleAuto:       opts.TitleAuto,
		Lineage:         lineage,
		UserSelection:   sel,
		RuntimeMode:     mode,
		ProviderThreads: []agentproto.ProviderThreadBinding{},
		Status:          "idle",
		CreatedAt:       nowMs,
		UpdatedAt:       nowMs,
		AttachedWorkspace: &agentproto.AttachedWorkspaceState{
			Mode:       kongproto.WorkspaceAttachModeAttach,
			Ephemeral:  true,
			Attachment: opts.AttachedWorkspace.Clone(),
		},
	}
	s.sessions = append(s.sessions, sess)
	s.revision++
	return agentproto.CloneSession(sess), s.snapshotLocked(), nil
}

func (s *Store) pruneEphemeralProjectLocked(projectID string) {
	if !IsEphemeralProjectID(projectID) {
		return
	}
	for i := range s.sessions {
		if s.sessions[i].ProjectID == projectID {
			return
		}
	}
	for i := range s.projects {
		if s.projects[i].ID == projectID {
			s.projects = slices.Delete(s.projects, i, i+1)
			return
		}
	}
}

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

// DetectUnrealProjectExtraRoot detects whether projectRoot contains a `.uproject`
// file and suggests an installed Unreal Engine directory on the Workspace Host.
func DetectUnrealProjectExtraRoot(projectRoot string) (uprojectFound bool, suggestedDir string) {
	root := filepath.Clean(strings.TrimSpace(projectRoot))
	if root == "" {
		return false, ""
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return false, ""
	}
	for _, ent := range entries {
		if !ent.IsDir() && strings.HasSuffix(strings.ToLower(ent.Name()), ".uproject") {
			uprojectFound = true
			break
		}
	}
	if !uprojectFound {
		return false, ""
	}
	var searchBases []string
	switch runtime.GOOS {
	case "darwin":
		searchBases = append(searchBases, "/Users/Shared/Epic Games")
	case "windows":
		if pf := os.Getenv("ProgramFiles"); pf != "" {
			searchBases = append(searchBases, filepath.Join(pf, "Epic Games"))
		}
	default:
		if home, hErr := os.UserHomeDir(); hErr == nil {
			searchBases = append(searchBases, filepath.Join(home, "UnrealEngine"), "/opt/UnrealEngine")
		}
	}
	for _, base := range searchBases {
		subs, bErr := os.ReadDir(base)
		if bErr != nil {
			continue
		}
		for _, sub := range subs {
			if sub.IsDir() && strings.HasPrefix(sub.Name(), "UE_") {
				return true, filepath.Join(base, sub.Name())
			}
		}
	}
	return true, ""
}
