//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	worktreeHandoffOpenTag  = "<kong_worktree_handoff>"
	worktreeHandoffCloseTag = "</kong_worktree_handoff>"
)

var (
	worktreeHandoffFlushDelay = 50 * time.Millisecond
	worktreeHandoffWaitBudget = 8 * time.Second
	worktreeHandoffRetryDelay = 250 * time.Millisecond
)

func sanitizeWorktreeHandoffField(v string) string {
	v = strings.ReplaceAll(v, "\r", " ")
	v = strings.ReplaceAll(v, "\n", " ")
	return strings.TrimSpace(v)
}

// FormatWorktreeHandoffPrompt wraps an automatic worktree handoff continuation prompt
// in a structured envelope so live streaming and provider-history hydration normalize it
// into a system notification instead of rendering a user message bubble.
func FormatWorktreeHandoffPrompt(branch, worktreePath, continuationPrompt string) string {
	body := strings.TrimSpace(continuationPrompt)
	var b strings.Builder
	b.WriteString(worktreeHandoffOpenTag)
	b.WriteByte('\n')
	if br := sanitizeWorktreeHandoffField(branch); br != "" {
		b.WriteString("branch: ")
		b.WriteString(br)
		b.WriteByte('\n')
	}
	if wt := sanitizeWorktreeHandoffField(worktreePath); wt != "" {
		b.WriteString("path: ")
		b.WriteString(wt)
		b.WriteByte('\n')
	}
	b.WriteByte('\n')
	b.WriteString(body)
	b.WriteByte('\n')
	b.WriteString(worktreeHandoffCloseTag)
	return b.String()
}

// ParseWorktreeHandoffPrompt parses Kong's structured worktree handoff continuation prompt.
// Returns ok=false unless both opening and closing tags match strictly.
func ParseWorktreeHandoffPrompt(text string) (branch, worktreePath, continuation string, ok bool) {
	norm := strings.ReplaceAll(text, "\r\n", "\n")
	trimmed := strings.TrimSpace(norm)
	if !strings.HasPrefix(trimmed, worktreeHandoffOpenTag+"\n") {
		return "", "", "", false
	}
	inner, hasClose := strings.CutSuffix(strings.TrimPrefix(trimmed, worktreeHandoffOpenTag+"\n"), "\n"+worktreeHandoffCloseTag)
	if !hasClose {
		return "", "", "", false
	}
	var header, body string
	if strings.HasPrefix(inner, "\n") {
		body = strings.TrimPrefix(inner, "\n")
	} else {
		var hasSep bool
		header, body, hasSep = strings.Cut(inner, "\n\n")
		if !hasSep {
			return "", "", "", false
		}
	}
	if header != "" {
		for _, line := range strings.Split(header, "\n") {
			line = strings.TrimSpace(line)
			switch {
			case strings.HasPrefix(line, "branch:"):
				branch = strings.TrimSpace(strings.TrimPrefix(line, "branch:"))
			case strings.HasPrefix(line, "path:"):
				worktreePath = strings.TrimSpace(strings.TrimPrefix(line, "path:"))
			default:
				return "", "", "", false
			}
		}
	}
	return branch, worktreePath, strings.TrimSpace(body), true
}

func normalizeWorktreeHandoffTurnItem(ti *agentproto.TurnItem) bool {
	if ti == nil || ti.Kind != "user" {
		return false
	}
	branch, worktreePath, _, matched := ParseWorktreeHandoffPrompt(ti.Text)
	if !matched {
		cleaned := agentproto.StripHandoffContext(ti.Text)
		if cleaned != ti.Text {
			branch, worktreePath, _, matched = ParseWorktreeHandoffPrompt(cleaned)
		}
	}
	if !matched {
		return false
	}
	ti.Kind = agentproto.TurnItemKindNotification
	ti.Source = agentproto.TurnItemSourceWorktreeHandoff
	ti.Phase = ""
	ti.Status = agentproto.SubagentStatusCompleted
	ti.Text = branch
	if worktreePath != "" {
		ti.Cwd = worktreePath
	}
	ti.Attachments = nil
	ti.Media = nil
	ti.Skills = nil
	ti.Mentions = nil
	return true
}

// WorktreeMCPStatusResult is returned by worktree_status.
type WorktreeMCPStatusResult struct {
	InWorktree     bool     `json:"in_worktree"`
	WorktreePath   string   `json:"worktree_path,omitempty"`
	TaskFolderRoot string   `json:"task_folder_root,omitempty"`
	ProjectRoot    string   `json:"project_root,omitempty"`
	Branch         string   `json:"branch,omitempty"`
	IsGitRepo      bool     `json:"is_git_repo"`
	DirtyFiles     []string `json:"dirty_files,omitempty"`
	CanHandoff     bool     `json:"can_handoff"`
	Reason         string   `json:"reason,omitempty"`
}

// WorktreeMCPHandoffArgs is the JSON input accepted by worktree_handoff.
type WorktreeMCPHandoffArgs struct {
	Branch             string   `json:"branch,omitempty"`
	BaseRef            string   `json:"base_ref,omitempty"`
	StartFromOrigin    bool     `json:"start_from_origin,omitempty"`
	RunSetupScript     *bool    `json:"run_setup_script,omitempty"`
	ContinuationPrompt string   `json:"continuation_prompt,omitempty"`
	Repositories       []string `json:"repositories,omitempty"`
}

// WorktreeMCPHandoffResult is returned by worktree_handoff.
type WorktreeMCPHandoffResult struct {
	OK                    bool   `json:"ok"`
	WorktreePath          string `json:"worktree_path,omitempty"`
	TaskFolderRoot        string `json:"task_folder_root,omitempty"`
	Branch                string `json:"branch,omitempty"`
	ContinuationScheduled bool   `json:"continuation_scheduled,omitempty"`
	Message               string `json:"message,omitempty"`
}

// IsSessionEligibleForWorktreeMCP reports whether sess should expose worktree_status
// (and worktree_handoff before entering a worktree). Only active local non-hidden Git
// sessions expose worktree tools; non-Git, sidechat/subagent, and archived sessions
// expose 0 worktree MCP tools and incur 0 loopback HTTP overhead.
func (s *Service) IsSessionEligibleForWorktreeMCP(sess *agentproto.Session) bool {
	if s == nil || sess == nil {
		return false
	}
	if sess.ArchivedAt != nil || sess.Status == "archived" {
		return false
	}
	if sess.IsHiddenChild() || sess.IsCreation() {
		return false
	}
	if strings.TrimSpace(sess.UserSelection.ServerID) != "" && !strings.EqualFold(strings.TrimSpace(sess.UserSelection.ServerID), "local") {
		return false
	}
	proj, ok := s.store.FindProject(sess.ProjectID)
	if !ok || strings.TrimSpace(proj.RootPath) == "" {
		return false
	}
	return hasLocalGitDirFast(proj.RootPath)
}

func hasLocalGitDirFast(dir string) bool {
	cur := filepath.Clean(strings.TrimSpace(dir))
	if cur == "" {
		return false
	}
	for i := 0; i < 32; i++ {
		if _, err := os.Stat(filepath.Join(cur, ".git")); err == nil {
			return true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return false
}

// HandleWorktreeStatusMCP implements the worktree_status control MCP tool.
func (s *Service) HandleWorktreeStatusMCP(ctx context.Context, sessionID string, rawArgs json.RawMessage) (json.RawMessage, error) {
	var in struct {
		SessionID string `json:"session_id"`
	}
	if len(strings.TrimSpace(string(rawArgs))) > 0 {
		if err := json.Unmarshal(rawArgs, &in); err != nil {
			return nil, fmt.Errorf("invalid worktree_status arguments: %w", err)
		}
	}
	_, targetID, err := s.resolveCallerAndTarget(sessionID, in.SessionID)
	if err != nil {
		return nil, err
	}
	sess, proj, ok := s.FindSessionAny(targetID)
	if !ok {
		return nil, ErrSessionNotFound
	}
	inWT := strings.TrimSpace(sess.WorktreePath) != ""
	isGit := hasLocalGitDirFast(proj.RootPath)
	cwd := proj.RootPath
	if inWT {
		cwd = sess.WorktreePath
	}
	branch := strings.TrimSpace(sess.Branch)
	if branch == "" && isGit {
		branch = currentGitBranchQuick(ctx, cwd)
	}
	var dirty []string
	if isGit && cwd != "" {
		cmd := exec.CommandContext(ctx, "git", "status", "--porcelain", "--untracked-files=normal")
		cmd.Dir = cwd
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
		if out, err := cmd.Output(); err == nil {
			for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
				if t := strings.TrimSpace(line); t != "" {
					dirty = append(dirty, t)
					if len(dirty) >= 50 {
						break
					}
				}
			}
		}
	}
	canHandoff := !inWT && isGit && sess.ArchivedAt == nil && sess.Status != "archived" && !sess.IsHiddenChild()
	reason := ""
	if inWT {
		reason = "already_in_worktree"
	} else if !isGit {
		reason = "not_a_git_repository"
	}
	res := WorktreeMCPStatusResult{
		InWorktree:     inWT,
		WorktreePath:   sess.WorktreePath,
		TaskFolderRoot: sess.TaskFolderRoot,
		ProjectRoot:    proj.RootPath,
		Branch:         branch,
		IsGitRepo:      isGit,
		DirtyFiles:     dirty,
		CanHandoff:     canHandoff,
		Reason:         reason,
	}
	return json.Marshal(res)
}

// HandleWorktreeHandoffMCP implements worktree_handoff: creates an isolated worktree
// for sessionID, atomically rebinds the session with CAS (rolling back on conflict), runs
// any configured RunOnWorktreeCreate script, hides worktree MCP tools, and dispatches
// continuation_prompt in the new worktree via TransitionCreateWithHandoff.
func (s *Service) HandleWorktreeHandoffMCP(ctx context.Context, sessionID string, rawArgs json.RawMessage) (json.RawMessage, error) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil, ErrSessionNotFound
	}
	var args WorktreeMCPHandoffArgs
	if len(rawArgs) > 0 {
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return nil, fmt.Errorf("invalid worktree_handoff arguments: %w", err)
		}
	}

	// Per-session serialization lock.
	s.wt.worktreeLaunchMu.Lock()
	if s.wt.worktreeHandoffInFlight == nil {
		s.wt.worktreeHandoffInFlight = make(map[string]bool)
	}
	if s.wt.worktreeHandoffInFlight[sid] {
		s.wt.worktreeLaunchMu.Unlock()
		return nil, errors.New("a worktree handoff is already in progress for this session")
	}
	s.wt.worktreeHandoffInFlight[sid] = true
	s.wt.worktreeLaunchMu.Unlock()
	defer func() {
		s.wt.worktreeLaunchMu.Lock()
		delete(s.wt.worktreeHandoffInFlight, sid)
		s.wt.worktreeLaunchMu.Unlock()
	}()

	sess, proj, ok := s.FindSessionAny(sid)
	if !ok {
		return nil, ErrSessionNotFound
	}
	if sess.ArchivedAt != nil || sess.Status == "archived" {
		return nil, errors.New("cannot hand off an archived session to a worktree")
	}
	if strings.TrimSpace(sess.WorktreePath) != "" {
		return nil, errors.New("session is already running in a worktree")
	}
	if !hasLocalGitDirFast(proj.RootPath) {
		return nil, errors.New("project is not a local Git repository")
	}
	wtMgr := s.Worktrees()
	if wtMgr == nil {
		return nil, errors.New("worktree manager is unavailable")
	}

	resolved := s.ResolveWorktreeSettings(proj.ID)
	branch := strings.TrimSpace(args.Branch)
	if branch == "" {
		if strings.TrimSpace(args.ContinuationPrompt) != "" {
			slug := DeterministicBranchSlug(args.ContinuationPrompt, "handoff")
			prefix := strings.TrimSpace(resolved.BranchNamePrefix)
			if prefix != "" && !strings.HasSuffix(prefix, "/") {
				prefix += "/"
			}
			branch = prefix + slug
		} else {
			branch = BuildTemporaryWorktreeBranchName(resolved.BranchNamingMode, resolved.BranchNamePrefix)
		}
	}

	branchExistedBefore := gitBranchExistsLocal(proj.RootPath, branch)
	lease, err := wtMgr.Acquire(ctx, WorktreeAcquireOptions{
		ProjectID:         proj.ID,
		ProjectRoot:       proj.RootPath,
		SessionID:         sid,
		Origin:            agentproto.WorktreeOriginSession,
		Branch:            branch,
		BaseRef:           strings.TrimSpace(args.BaseRef),
		StartFromOrigin:   args.StartFromOrigin,
		UseBranchHashPath: true,
	})
	if err != nil {
		return nil, fmt.Errorf("acquire worktree: %w", err)
	}

	emptyExpected := ""
	wtPath := lease.Path
	wtLeaseID := lease.ID
	wtBranch := lease.Branch
	updated, _, err := s.UpdateSessionWorkspace(sid, agentproto.SessionWorkspacePatch{
		WorktreePath:         &wtPath,
		WorktreeLeaseID:      &wtLeaseID,
		Branch:               &wtBranch,
		ExpectedWorktreePath: &emptyExpected,
	})
	if err != nil {
		_ = wtMgr.Release(context.Background(), lease.ID, true)
		if !branchExistedBefore {
			s.deleteBranchBestEffort(proj.RootPath, lease.Branch)
		}
		return nil, fmt.Errorf("rebind session workspace (rolled back): %w", err)
	}

	// Run optional RunOnWorktreeCreate setup script when requested (default true) and PTY is available.
	shouldRunSetup := args.RunSetupScript == nil || *args.RunSetupScript
	if shouldRunSetup {
		if script, hasScript := FindWorktreeSetupScript(proj.Scripts); hasScript {
			s.wt.worktreeLaunchMu.Lock()
			pty := s.wt.worktreeSetupPTY
			s.wt.worktreeLaunchMu.Unlock()
			if pty != nil {
				runner := NewWorktreeSetupScriptRunner(pty)
				if run, runErr := runner.Start(ctx, WorktreeSetupScriptInput{
					SessionID:    sid,
					ProjectRoot:  proj.RootPath,
					WorktreePath: wtPath,
					Branch:       wtBranch,
					BaseRef:      strings.TrimSpace(args.BaseRef),
					Script:       script,
				}); runErr == nil && !script.Async {
					select {
					case <-run.Done:
					case <-ctx.Done():
					}
				}
			}
		}
	}

	// Update MCP gateway snapshot so kong_worktree_* tools hide in the new worktree session.
	if gw := s.Gateway(); gw != nil {
		if updater, ok := gw.(interface{ UpdateSessionSnapshot(*agentproto.Session) }); ok {
			updater.UpdateSessionSnapshot(&updated)
		}
	}

	contPrompt := strings.TrimSpace(args.ContinuationPrompt)
	contScheduled := contPrompt != ""
	if contScheduled {
		wrappedPrompt := FormatWorktreeHandoffPrompt(wtBranch, wtPath, contPrompt)
		s.scheduleWorktreeHandoffContinuation(sid, wrappedPrompt, contPrompt)
	}

	msg := fmt.Sprintf("Session moved to isolated worktree %s on branch %s.", wtPath, wtBranch)
	if contScheduled {
		msg += " A continuation turn has been scheduled in the new worktree; stop this turn now so work resumes in the new workspace."
	} else {
		msg += " This turn's process still runs in the previous directory. Confirm the new worktree path and branch to the user and finish this turn without editing files; the user's next message will run in the new worktree."
	}

	res := WorktreeMCPHandoffResult{
		OK:                    true,
		WorktreePath:          wtPath,
		Branch:                wtBranch,
		ContinuationScheduled: contScheduled,
		Message:               msg,
	}
	return json.Marshal(res)
}

func (s *Service) scheduleWorktreeHandoffContinuation(targetSID, prompt, titleSeed string) {
	if s == nil || s.closed.Load() {
		return
	}
	s.sched.schedWG.Add(1)
	go func() {
		defer s.sched.schedWG.Done()
		ctx := s.sched.schedCtx
		if ctx == nil {
			ctx = context.Background()
		}
		waitCtx := func(d time.Duration) bool {
			if d <= 0 {
				return ctx.Err() == nil && !s.closed.Load()
			}
			timer := time.NewTimer(d)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return false
			case <-timer.C:
				return !s.closed.Load() && ctx.Err() == nil
			}
		}
		// Give the tool result a moment to flush cleanly to the active turn, then interrupt
		// any still-running old-cwd turn before dispatching the continuation turn in the new worktree.
		if !waitCtx(worktreeHandoffFlushDelay) {
			return
		}
		if s.hasActiveOrStartingTurn(targetSID) {
			_ = s.InterruptTurn(ctx, targetSID)
			deadline := time.NewTimer(worktreeHandoffWaitBudget)
			ticker := time.NewTicker(25 * time.Millisecond)
			for s.hasActiveOrStartingTurn(targetSID) {
				select {
				case <-ctx.Done():
					ticker.Stop()
					deadline.Stop()
					return
				case <-deadline.C:
					goto doneWait
				case <-ticker.C:
				}
			}
		doneWait:
			ticker.Stop()
			deadline.Stop()
		}
		if ctx.Err() != nil || s.closed.Load() {
			return
		}
		turnOpts := agentproto.TurnOptions{
			IsSchedulerTurn:   true,
			SkipTranslation:   true,
			FallbackTitleSeed: titleSeed,
		}
		queueIfBusy := func() bool {
			sess, _, ok := s.store.FindSession(targetSID)
			if !ok {
				return false
			}
			if !s.hasActiveOrStartingTurn(targetSID) && !s.isSessionBusyForQueue(targetSID, sess) {
				return false
			}
			if qErr := s.enqueueSchedulerWakeTurn(targetSID, prompt, turnOpts); qErr == nil {
				s.diagEvent("agent", "worktree_handoff.continuation_queued", map[string]any{"session_id": targetSID})
				return true
			}
			return false
		}
		if queueIfBusy() {
			return
		}
		err := s.dispatchWorktreeInitialTurn(ctx, targetSID, prompt, turnOpts)
		if err == nil {
			return
		}
		if queueIfBusy() {
			return
		}
		if !waitCtx(worktreeHandoffRetryDelay) {
			return
		}
		if queueIfBusy() {
			return
		}
		if err = s.dispatchWorktreeInitialTurn(ctx, targetSID, prompt, turnOpts); err != nil {
			if queueIfBusy() {
				return
			}
			s.diagEvent("agent", "worktree_handoff.continuation_failed", map[string]any{
				"session_id": targetSID,
				"error":      err.Error(),
			})
		}
	}()
}
