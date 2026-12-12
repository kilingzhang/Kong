// Worktree lease target for the Tear model tests.
//
// The bridge creates one throwaway git repository and a state directory at
// startup, then drives the real agentsvc/worktree Manager: acquire, release,
// list, sample statuses, branch-record updates, orphan reclamation, and a
// manager reload from the persisted lease store. Git runs with a sanitized
// global configuration so a developer's signing or hook settings cannot change
// the modeled behavior.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/worktree"
)

const worktreeDirtyFile = "tear-dirty.txt"

type worktreeAction struct {
	Op                string   `json:"op"`
	ProjectID         string   `json:"projectId"`
	MemberName        string   `json:"memberName"`
	Origin            string   `json:"origin"`
	Branch            string   `json:"branch"`
	UseBranchHashPath bool     `json:"useBranchHashPath"`
	NoRoot            bool     `json:"noRoot"`
	LeaseID           string   `json:"leaseId"`
	Force             bool     `json:"force"`
	ActiveIDs         []string `json:"activeIds"`
	NewBranch         string   `json:"newBranch"`
}

type worktreeLeaseView struct {
	ID         string `json:"id"`
	ProjectID  string `json:"projectId"`
	SessionID  string `json:"sessionId,omitempty"`
	MemberName string `json:"memberName,omitempty"`
	Origin     string `json:"origin,omitempty"`
	Path       string `json:"path"`
	Branch     string `json:"branch"`
	BaseRef    string `json:"baseRef,omitempty"`
	BaseSHA    string `json:"baseSha,omitempty"`
	CreatedAt  int64  `json:"createdAt"`
}

type worktreeStatusView struct {
	LeaseID      string   `json:"leaseId"`
	Path         string   `json:"path"`
	Branch       string   `json:"branch"`
	HeadSHA      string   `json:"headSha,omitempty"`
	Dirty        bool     `json:"dirty"`
	TouchedFiles []string `json:"touchedFiles,omitempty"`
}

type worktreeReply struct {
	Lease     *worktreeLeaseView   `json:"lease,omitempty"`
	Leases    []worktreeLeaseView  `json:"leases"`
	Reclaimed []string             `json:"reclaimed,omitempty"`
	Statuses  []worktreeStatusView `json:"statuses,omitempty"`
	Exists    bool                 `json:"exists,omitempty"`
	Touched   bool                 `json:"touched,omitempty"`
	Error     string               `json:"error,omitempty"`
}

type worktreeServer struct {
	mu      sync.Mutex
	root    string
	repo    string
	state   string
	headSHA string
	manager *worktree.Manager
}

func runGit(dir string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=Kong Tear",
		"GIT_AUTHOR_EMAIL=tear@kong.invalid",
		"GIT_COMMITTER_NAME=Kong Tear",
		"GIT_COMMITTER_EMAIL=tear@kong.invalid",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return out, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return out, nil
}

func newWorktreeServer() *worktreeServer {
	// Sanitize the process environment so the Manager's own git invocations
	// share the isolated configuration.
	for _, kv := range [][2]string{
		{"GIT_CONFIG_NOSYSTEM", "1"},
		{"GIT_CONFIG_GLOBAL", "/dev/null"},
		{"GIT_TERMINAL_PROMPT", "0"},
		{"GIT_AUTHOR_NAME", "Kong Tear"},
		{"GIT_AUTHOR_EMAIL", "tear@kong.invalid"},
		{"GIT_COMMITTER_NAME", "Kong Tear"},
		{"GIT_COMMITTER_EMAIL", "tear@kong.invalid"},
	} {
		_ = os.Setenv(kv[0], kv[1])
	}
	root, err := os.MkdirTemp("", fmt.Sprintf("kong-tear-worktree-%d-", os.Getpid()))
	if err != nil {
		panic("tear worktree: temp dir: " + err.Error())
	}
	repo := filepath.Join(root, "repo")
	state := filepath.Join(root, "state")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		panic("tear worktree: repo dir: " + err.Error())
	}
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("tear worktree fixture\n"), 0o644); err != nil {
		panic("tear worktree: fixture: " + err.Error())
	}
	for _, args := range [][]string{
		{"init", "-b", "main"},
		{"add", "."},
		{"commit", "-m", "initial commit"},
	} {
		if _, err := runGit(repo, args...); err != nil {
			panic("tear worktree: " + err.Error())
		}
	}
	shaOut, err := runGit(repo, "rev-parse", "HEAD")
	if err != nil {
		panic("tear worktree: " + err.Error())
	}
	if err := os.MkdirAll(state, 0o755); err != nil {
		panic("tear worktree: state dir: " + err.Error())
	}
	s := &worktreeServer{
		root:    root,
		repo:    repo,
		state:   state,
		headSHA: strings.TrimSpace(string(shaOut)),
	}
	s.openManagerLocked()
	return s
}

func (s *worktreeServer) openManagerLocked() {
	m, err := worktree.NewManager(worktree.Options{StateDir: s.state, MaxConcurrency: 4})
	if err != nil {
		panic("tear worktree: manager: " + err.Error())
	}
	s.manager = m
}

func leaseView(l agentsvc.WorktreeLease) worktreeLeaseView {
	return worktreeLeaseView{
		ID:         l.ID,
		ProjectID:  l.ProjectID,
		SessionID:  l.SessionID,
		MemberName: l.MemberName,
		Origin:     l.Origin,
		Path:       l.Path,
		Branch:     l.Branch,
		BaseRef:    l.BaseRef,
		BaseSHA:    l.BaseSHA,
		CreatedAt:  l.CreatedAt,
	}
}

func (s *worktreeServer) allLeasesLocked() []worktreeLeaseView {
	seen := make(map[string]bool)
	out := make([]worktreeLeaseView, 0)
	for _, projectID := range []string{"proj-a", "proj-b"} {
		for _, lease := range s.manager.ListByProject(projectID) {
			if seen[lease.ID] {
				continue
			}
			seen[lease.ID] = true
			out = append(out, leaseView(lease))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt < out[j].CreatedAt
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (s *worktreeServer) replyLocked() worktreeReply {
	return worktreeReply{Leases: s.allLeasesLocked()}
}

func (s *worktreeServer) handle(req request) response {
	var a worktreeAction
	if err := json.Unmarshal(req.Action, &a); err != nil {
		return response{ID: req.ID, Error: err.Error()}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	switch a.Op {
	case "acquire":
		root := s.repo
		if a.NoRoot {
			root = ""
		}
		lease, err := s.manager.Acquire(ctx, agentsvc.WorktreeAcquireOptions{
			ProjectID:         a.ProjectID,
			ProjectRoot:       root,
			SessionID:         "sess-tear",
			MemberName:        a.MemberName,
			Origin:            a.Origin,
			Branch:            a.Branch,
			BaseRef:           "HEAD",
			UseBranchHashPath: a.UseBranchHashPath,
		})
		rep := s.replyLocked()
		if err != nil {
			rep.Error = err.Error()
			return response{ID: req.ID, OK: true, Result: rep}
		}
		view := leaseView(lease)
		rep.Lease = &view
		return response{ID: req.ID, OK: true, Result: rep}
	case "release":
		err := s.manager.Release(ctx, a.LeaseID, a.Force)
		rep := s.replyLocked()
		if err != nil {
			rep.Error = err.Error()
		}
		return response{ID: req.ID, OK: true, Result: rep}
	case "get":
		lease, ok := s.manager.Get(a.LeaseID)
		rep := s.replyLocked()
		rep.Exists = ok
		if ok {
			view := leaseView(lease)
			rep.Lease = &view
		}
		return response{ID: req.ID, OK: true, Result: rep}
	case "list":
		leases := s.manager.ListByProject(a.ProjectID)
		views := make([]worktreeLeaseView, 0, len(leases))
		for _, lease := range leases {
			views = append(views, leaseView(lease))
		}
		rep := s.replyLocked()
		rep.Leases = views
		return response{ID: req.ID, OK: true, Result: rep}
	case "sample":
		statuses, err := s.manager.SampleStatuses(ctx, a.ProjectID)
		rep := s.replyLocked()
		if err != nil {
			rep.Error = err.Error()
			return response{ID: req.ID, OK: true, Result: rep}
		}
		views := make([]worktreeStatusView, 0, len(statuses))
		for _, st := range statuses {
			views = append(views, worktreeStatusView{
				LeaseID:      st.LeaseID,
				Path:         st.Path,
				Branch:       st.Branch,
				HeadSHA:      st.HeadSHA,
				Dirty:        st.Dirty,
				TouchedFiles: st.TouchedFiles,
			})
		}
		sort.Slice(views, func(i, j int) bool { return views[i].LeaseID < views[j].LeaseID })
		rep.Statuses = views
		return response{ID: req.ID, OK: true, Result: rep}
	case "reclaim":
		active := make(map[string]bool, len(a.ActiveIDs))
		for _, id := range a.ActiveIDs {
			active[strings.TrimSpace(id)] = true
		}
		reclaimed, err := s.manager.ReclaimOrphans(ctx, active)
		rep := s.replyLocked()
		rep.Reclaimed = reclaimed
		if err != nil {
			rep.Error = err.Error()
		}
		return response{ID: req.ID, OK: true, Result: rep}
	case "touch_dirty":
		lease, ok := s.manager.Get(a.LeaseID)
		if !ok {
			rep := s.replyLocked()
			rep.Error = "lease not found"
			return response{ID: req.ID, OK: true, Result: rep}
		}
		if err := os.WriteFile(filepath.Join(lease.Path, worktreeDirtyFile), []byte("uncommitted\n"), 0o644); err != nil {
			rep := s.replyLocked()
			rep.Error = err.Error()
			return response{ID: req.ID, OK: true, Result: rep}
		}
		rep := s.replyLocked()
		rep.Touched = true
		return response{ID: req.ID, OK: true, Result: rep}
	case "update_branch":
		s.manager.UpdateLeaseBranch(a.LeaseID, a.NewBranch)
		rep := s.replyLocked()
		lease, ok := s.manager.Get(a.LeaseID)
		rep.Exists = ok
		if ok {
			view := leaseView(lease)
			rep.Lease = &view
		}
		return response{ID: req.ID, OK: true, Result: rep}
	case "restart":
		s.openManagerLocked()
		return response{ID: req.ID, OK: true, Result: s.replyLocked()}
	case "snapshot":
		return response{ID: req.ID, OK: true, Result: s.replyLocked()}
	default:
		return response{ID: req.ID, Error: fmt.Sprintf("unknown op %q", a.Op)}
	}
}
