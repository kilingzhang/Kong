//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongdb"
	"kong/internal/kongproto"
)

// This is the side of the computer that holds a project and lends its folder
// to chats that live on others (docs/specs/chat-home.md 4). A loan stands for
// such a chat here: whoever asks which chats use a folder, a worktree or a
// service gets it as a session, next to those of this computer.

// ErrLentSessionIsLocal is returned for a session this computer has itself.
var ErrLentSessionIsLocal = errors.New("that chat lives on the computer that holds its project")

// lentHeardFor is how long a loan that said it works counts as working without
// being heard of again.
const lentHeardFor = time.Duration(kongproto.WSFSDefaultLeaseTTLMs) * time.Millisecond

func (s *Store) loadLentLocked() error {
	rows, err := s.db.ListLentWorkspaces()
	if err != nil {
		return fmt.Errorf("read lent workspaces: %w", err)
	}
	s.lent = make(map[string]agentproto.LentWorkspace, len(rows))
	for _, r := range rows {
		var loan agentproto.LentWorkspace
		if err := json.Unmarshal([]byte(r.DataJSON), &loan); err != nil {
			return fmt.Errorf("decode lent workspace %s: %w", r.SessionID, err)
		}
		s.lent[loan.SessionID] = loan
	}
	return nil
}

// Loan returns the loan to a chat on another computer.
func (s *Store) Loan(sessionID string) (agentproto.LentWorkspace, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	loan, ok := s.lent[strings.TrimSpace(sessionID)]
	return loan, ok
}

// putLoan stores a loan after change, which starts from what is known.
func (s *Store) putLoan(sessionID string, change func(*agentproto.LentWorkspace)) (agentproto.LentWorkspace, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	loan, known := s.lent[sessionID]
	if !known {
		if slices.ContainsFunc(s.sessions, func(sess agentproto.Session) bool { return sess.ID == sessionID }) {
			return agentproto.LentWorkspace{}, ErrLentSessionIsLocal
		}
		loan = agentproto.LentWorkspace{SessionID: sessionID, CreatedAtMs: s.now().UnixMilli()}
	}
	before := loan
	change(&loan)
	if loan == before {
		return loan, nil
	}
	if s.db != nil {
		data, err := json.Marshal(loan)
		if err != nil {
			return before, err
		}
		if err := s.db.PutLentWorkspace(kongdb.LentWorkspaceRow{
			SessionID: loan.SessionID, ChatHost: loan.ChatHost, ProjectID: loan.ProjectID,
			State: loan.State, DataJSON: string(data), UpdatedAtMs: s.now().UnixMilli(),
		}); err != nil {
			return before, err
		}
	}
	if s.lent == nil {
		s.lent = map[string]agentproto.LentWorkspace{}
	}
	s.lent[sessionID] = loan
	return loan, nil
}

func (s *Store) dropLoan(sessionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db != nil {
		if err := s.db.DeleteLentWorkspace(sessionID); err != nil {
			return err
		}
	}
	delete(s.lent, sessionID)
	return nil
}

// loans returns the loans that match, oldest first.
func (s *Store) loans(match func(agentproto.LentWorkspace) bool) []agentproto.LentWorkspace {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.loansLocked(match)
}

func (s *Store) loansLocked(match func(agentproto.LentWorkspace) bool) []agentproto.LentWorkspace {
	var out []agentproto.LentWorkspace
	for _, loan := range s.lent {
		if match == nil || match(loan) {
			out = append(out, loan)
		}
	}
	slices.SortFunc(out, func(a, b agentproto.LentWorkspace) int {
		if a.CreatedAtMs != b.CreatedAtMs {
			return int(a.CreatedAtMs - b.CreatedAtMs)
		}
		return strings.Compare(a.SessionID, b.SessionID)
	})
	return out
}

// folderUsers returns every chat that uses a folder of this computer: its own,
// except those that work in the folder of another one, and those that live on
// other computers. The rules for worktrees and services ask this, never the
// list of sessions.
func (s *Store) folderUsers() []agentproto.Session {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.folderUsersLocked()
}

func (s *Store) folderUsersLocked() []agentproto.Session {
	out := make([]agentproto.Session, 0, len(s.sessions)+len(s.lent))
	for i := range s.sessions {
		if s.sessions[i].ProjectHost == "" {
			out = append(out, agentproto.CloneSession(s.sessions[i]))
		}
	}
	now := s.now()
	for _, loan := range s.loansLocked(nil) {
		out = append(out, loanAsSession(loan, now))
	}
	return out
}

// loanAsSession is the chat of loan as far as this computer has to know it.
func loanAsSession(loan agentproto.LentWorkspace, now time.Time) agentproto.Session {
	sess := agentproto.Session{
		ID:              loan.SessionID,
		ProjectID:       loan.ProjectID,
		Title:           loan.Title,
		RuntimeMode:     agentproto.NormalizeRuntimeMode(loan.RuntimeMode),
		WorktreePath:    loan.WorktreePath,
		WorktreeLeaseID: loan.WorktreeLeaseID,
		Branch:          loan.Branch,
		Status:          "idle",

		ActiveServiceCount: loan.Services,
		CreatedAt:          loan.CreatedAtMs,
		UpdatedAt:          max(loan.SeenAtMs, loan.CreatedAtMs),
		Lineage:            agentproto.SessionLineage{Kind: agentproto.LineageKindRoot},
	}
	if loan.SettledAtMs > 0 {
		sess.LastSettledAt = &loan.SettledAtMs
	}
	switch loan.State {
	case agentproto.LentWorkspaceSettled:
		sess.SettledAt = &loan.SinceMs
	case agentproto.LentWorkspaceArchived:
		sess.ArchivedAt = &loan.SinceMs
		sess.Status = "archived"
	default:
		if loan.Working && now.Sub(time.UnixMilli(loan.SeenAtMs)) < lentHeardFor {
			sess.Status = "running"
		}
	}
	return sess
}

// folderUser finds a chat that uses a folder of this computer, with the
// project it works on. The chat can live on another computer.
func (s *Service) folderUser(sessionID string) (agentproto.Session, agentproto.Project, bool) {
	if sess, proj, ok := s.store.FindSessionAny(sessionID); ok && sess.ProjectHost == "" {
		return sess, proj, true
	}
	loan, ok := s.store.Loan(sessionID)
	if !ok {
		return agentproto.Session{}, agentproto.Project{}, false
	}
	proj, ok := s.store.FindProject(loan.ProjectID)
	return loanAsSession(loan, s.currentTime()), proj, ok
}

// LentSession returns a chat that lives on another computer and works on a
// project of this one, the way the tools that run here for it need it.
func (s *Service) LentSession(sessionID string) (agentproto.Session, agentproto.Project, bool) {
	if _, ok := s.store.Loan(sessionID); !ok {
		return agentproto.Session{}, agentproto.Project{}, false
	}
	return s.folderUser(sessionID)
}

// LendWorkspace notes that the chat of in works on a project here, and returns
// which folder it gets. The caller makes the lease.
func (s *Service) LendWorkspace(ctx context.Context, in agentproto.AttachWorkspaceInput) (agentproto.AttachWorkspaceOutput, error) {
	in.SessionID, in.ChatHost = strings.TrimSpace(in.SessionID), strings.TrimSpace(in.ChatHost)
	if in.SessionID == "" || in.ChatHost == "" {
		return agentproto.AttachWorkspaceOutput{}, errors.New("a session and its computer are required")
	}
	proj, ok := s.store.FindProject(strings.TrimSpace(in.ProjectID))
	if !ok {
		return agentproto.AttachWorkspaceOutput{}, ErrProjectNotFound
	}
	asked := agentproto.Session{
		ID: in.SessionID, ProjectID: proj.ID,
		WorktreePath: strings.TrimSpace(in.WorktreePath), WorktreeLeaseID: strings.TrimSpace(in.WorktreeLeaseID),
		Branch: strings.TrimSpace(in.Branch),
	}
	if _, err := s.restoreWorktree(ctx, asked, proj); err != nil {
		return agentproto.AttachWorkspaceOutput{}, err
	}
	dir := s.resolveSessionCwd(asked, proj)
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return agentproto.AttachWorkspaceOutput{}, fmt.Errorf("project directory unavailable: %s", dir)
	}
	branch := strings.TrimSpace(in.Branch)
	if head, ok := readGitHeadBranchDirect(checkoutPathKey(dir)); ok {
		branch = head
	}
	loan, err := s.store.putLoan(in.SessionID, func(l *agentproto.LentWorkspace) {
		l.ChatHost = in.ChatHost
		l.ProjectID = proj.ID
		l.Title = strings.TrimSpace(in.Title)
		l.RuntimeMode = agentproto.NormalizeRuntimeMode(in.RuntimeMode)
		l.WorktreePath = ""
		if asked.WorktreePath != "" || asked.WorktreeLeaseID != "" {
			l.WorktreePath = dir
		}
		l.WorktreeLeaseID = asked.WorktreeLeaseID
		l.Branch = branch
		l.Services = s.runningServices(in.SessionID)
		l.SetState(agentproto.LentWorkspaceInUse, in.ToldAtMs)
		l.ToldAtMs = in.ToldAtMs
		l.SeenAtMs = s.currentTime().UnixMilli()
	})
	if err != nil {
		return agentproto.AttachWorkspaceOutput{}, err
	}
	if loan.WorktreePath != "" {
		s.recordLentFilesEarly(loan.SessionID)
	}
	return agentproto.AttachWorkspaceOutput{Project: proj, Checkout: dir, Branch: loan.Branch, Git: hasLocalGitDirFast(dir), Services: loan.Services}, nil
}

// LentWorkspaceSeen notes that a chat on another computer renewed its loan.
func (s *Service) LentWorkspaceSeen(sessionID string, working bool) {
	if _, ok := s.store.Loan(sessionID); !ok {
		return
	}
	now := s.currentTime().UnixMilli()
	_, _ = s.store.putLoan(sessionID, func(l *agentproto.LentWorkspace) {
		// Written only now and then, because renewals are frequent. A loan
		// that works is written often enough to keep counting as working.
		if l.Working != working || now-l.SeenAtMs > (time.Minute).Milliseconds() {
			l.Working, l.SeenAtMs = working, now
		}
	})
}

// applyLoanState takes in what the chat's computer says about one of its chats.
func (s *Service) applyLoanState(ctx context.Context, from string, in agentproto.LentStateInput) error {
	if in.State == agentproto.LentWorkspaceArchived || in.State == agentproto.LentWorkspaceDeleted {
		// A member of a hive may not have asked for its folder yet.
		if rooms := s.roomsHere(); rooms != nil {
			rooms.ChatGone(ctx, from, in.SessionID)
		}
		if e := s.FlowEngine(); e != nil {
			e.ChatGone(ctx, from, in.SessionID)
		}
	}
	loan, ok := s.store.Loan(in.SessionID)
	if !ok || loan.ChatHost != from || in.ToldAtMs < loan.ToldAtMs {
		return nil
	}
	if in.State == agentproto.LentWorkspaceDeleted {
		s.takeBackLoan(loan)
		s.DeleteSessionServices(ctx, loan.SessionID)
		if err := s.store.dropLoan(loan.SessionID); err != nil {
			return err
		}
		if loan.WorktreePath != "" {
			NewWorktreeCleanupService(s).OnSessionDeletedWithOptions(ctx, loanAsSession(loan, s.currentTime()), in.RemoveWorktree)
		}
		return nil
	}
	updated, err := s.store.putLoan(loan.SessionID, func(l *agentproto.LentWorkspace) {
		l.SetState(in.State, in.SinceMs)
		l.ToldAtMs, l.Working, l.SeenAtMs = in.ToldAtMs, in.Working, s.currentTime().UnixMilli()
		if title := strings.TrimSpace(in.Title); title != "" {
			l.Title = title
		}
	})
	if err != nil {
		return err
	}
	s.loanLetGo(ctx, updated)
	return nil
}

// loanLetGo does here what follows when a chat is settled or archived.
func (s *Service) loanLetGo(ctx context.Context, loan agentproto.LentWorkspace) {
	switch loan.State {
	case agentproto.LentWorkspaceSettled:
		s.takeBackLoan(loan)
	case agentproto.LentWorkspaceArchived:
		s.takeBackLoan(loan)
		s.StopSessionServicesForSession(ctx, loan.SessionID)
		if s.callbacks.onSessionArchived != nil {
			s.callbacks.onSessionArchived(loan.SessionID)
		}
		NewWorktreeCleanupService(s).OnSessionArchived(ctx, loanAsSession(loan, s.currentTime()))
	default:
		return
	}
	if loan.WorktreePath != "" {
		NewWorktreeCleanupService(s).ScheduleNextCleanup()
	}
}

func (s *Service) takeBackLoan(loan agentproto.LentWorkspace) {
	if h := s.attachedHooks(); h.TakeBack != nil {
		h.TakeBack(loan.SessionID)
	}
}

// updateLoanWorkspace moves a chat of another computer to another checkout
// here, and tells it.
func (s *Service) updateLoanWorkspace(sessionID string, patch agentproto.SessionWorkspacePatch) error {
	loan, err := s.moveLoan(sessionID, patch)
	if err == nil {
		s.tellLoan(loan)
	}
	return err
}

// moveLoan is updateLoanWorkspace for a change that the chat's computer asked
// for itself, so it knows.
func (s *Service) moveLoan(sessionID string, patch agentproto.SessionWorkspacePatch) (agentproto.LentWorkspace, error) {
	conflict := false
	loan, err := s.store.putLoan(sessionID, func(l *agentproto.LentWorkspace) {
		if patch.ExpectedWorktreePath != nil && l.WorktreePath != strings.TrimSpace(*patch.ExpectedWorktreePath) ||
			patch.ExpectedBranch != nil && l.Branch != strings.TrimSpace(*patch.ExpectedBranch) {
			conflict = true
			return
		}
		if patch.WorktreePath != nil {
			if normalizeWorktreePathKey(l.WorktreePath) != normalizeWorktreePathKey(*patch.WorktreePath) {
				l.WorktreeLeaseID = ""
			}
			l.WorktreePath = strings.TrimSpace(*patch.WorktreePath)
		}
		if patch.WorktreeLeaseID != nil {
			l.WorktreeLeaseID = strings.TrimSpace(*patch.WorktreeLeaseID)
		}
		if patch.Branch != nil {
			l.Branch = strings.TrimSpace(*patch.Branch)
		}
	})
	if err == nil && conflict {
		err = ErrWorkspaceConflict
	}
	return loan, err
}

// tellLoan tells the chat's computer what this one knows about its checkout.
func (s *Service) tellLoan(loan agentproto.LentWorkspace) {
	if err := s.sendPeerNote(loan.ChatHost, agentproto.PeerNoteLoanChanged, agentproto.LoanChanged{
		SessionID: loan.SessionID, WorktreePath: loan.WorktreePath, WorktreeLeaseID: loan.WorktreeLeaseID,
		Branch: loan.Branch, Services: loan.Services,
	}); err != nil {
		s.diagEvent("lent_workspace", "note_failed", map[string]any{"session_id": loan.SessionID, "error": err.Error()})
	}
}

// loanServicesChanged tells a chat of another computer how many of its services
// run here. It reports false for a chat of this computer.
func (s *Service) loanServicesChanged(sessionID string, running int) bool {
	loan, ok := s.store.Loan(sessionID)
	if !ok {
		return false
	}
	if loan.Services != running {
		if updated, err := s.store.putLoan(sessionID, func(l *agentproto.LentWorkspace) { l.Services = running }); err == nil {
			s.tellLoan(updated)
		}
	}
	return true
}

// loansReleased asks the chats of other computers in users whether they still
// need their folder, before it is removed without the user asking for it. It
// returns why the folder has to stay, or nothing. A computer that does not
// answer keeps it.
func (s *Service) loansReleased(ctx context.Context, users []agentproto.Session) (keep string) {
	for _, user := range users {
		loan, ok := s.store.Loan(user.ID)
		if !ok {
			continue
		}
		check := s.attachedHooks().CheckLoan
		if check == nil {
			return "chat_computer_unreachable"
		}
		now, err := check(ctx, loan.ChatHost, loan.SessionID)
		if err != nil {
			return "chat_computer_unreachable"
		}
		if now.State == agentproto.LentWorkspaceDeleted {
			s.takeBackLoan(loan)
			_ = s.store.dropLoan(loan.SessionID)
			continue
		}
		if now.Working || now.State != loan.State {
			_, _ = s.store.putLoan(loan.SessionID, func(l *agentproto.LentWorkspace) {
				l.SetState(now.State, now.SinceMs)
				l.ToldAtMs, l.Working, l.SeenAtMs = now.ToldAtMs, now.Working, s.currentTime().UnixMilli()
			})
			return "chat_in_use"
		}
	}
	return ""
}

// removeProjectLoans ends what chats of other computers do in a project that
// is being removed, and tells those computers.
func (s *Service) removeProjectLoans(ctx context.Context, projectID string) {
	told := map[string]bool{}
	for _, loan := range s.store.loans(func(l agentproto.LentWorkspace) bool { return l.ProjectID == projectID }) {
		if !loan.Gone() {
			updated, err := s.store.putLoan(loan.SessionID, func(l *agentproto.LentWorkspace) {
				l.SetState(agentproto.LentWorkspaceArchived, s.currentTime().UnixMilli())
				l.Working = false
			})
			if err == nil {
				s.loanLetGo(ctx, updated)
			}
		}
		if told[loan.ChatHost] {
			continue
		}
		told[loan.ChatHost] = true
		if err := s.sendPeerNote(loan.ChatHost, agentproto.PeerNoteProjectRemoved, agentproto.ProjectRemoved{ProjectID: projectID}); err != nil {
			s.diagEvent("lent_workspace", "note_failed", map[string]any{"project_id": projectID, "error": err.Error()})
		}
	}
}
