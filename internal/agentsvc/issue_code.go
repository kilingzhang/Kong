//go:build !ios && !android

package agentsvc

import (
	"cmp"
	"context"
	"errors"
	"path/filepath"
	"slices"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/filehistory"
	"kong/internal/agentsvc/ledger"
	"kong/internal/agentsvc/turnfacts"
	"kong/internal/codehost"
)

// How the code that chats write finds its way to their tasks: this computer
// notes what changed in the projects it has, for chats here and on the user's
// other computers (docs/specs/tasks.md 3.4).

// maxWorkEdits is how many edits of a turn go to another computer.
const maxWorkEdits = 2000

func (s *Service) openLedger() *ledger.Ledger {
	return ledger.New(ledger.Options{
		DB: s.db, Device: s.thisComputer, Now: s.currentTime,
		Top: gitTopLevelFast, Folders: s.projectFolders, Title: s.chatTitle,
		Named: s.issuesOfCommit, Requests: s.requestsOfBranch, Pushed: s.branchPushed, Tell: s.tellIssue,
		Report: func(step string, err error) {
			s.diagEvent("issues", "ledger_failed", map[string]any{"step": step, "error": err.Error()})
		},
	})
}

// followCode looks at the repositories and the code hosts from now on, once this
// computer knows its own ID.
func (s *Service) followCode() {
	code := s.issues.code
	if code == nil || s.thisComputer() == "" {
		return
	}
	s.issues.follow.Do(func() {
		for _, run := range []func(context.Context){code.Run, s.followHostLinks} {
			s.sched.schedWG.Add(1)
			go func() {
				defer s.sched.schedWG.Done()
				run(s.serviceRunCtx())
			}()
		}
	})
}

// projectFolders are the projects this computer has.
func (s *Service) projectFolders() []string {
	var out []string
	for _, p := range s.store.Snapshot().Projects {
		if !p.IsElsewhere() && p.RootPath != "" {
			out = append(out, p.RootPath)
		}
	}
	return out
}

func (s *Service) chatTitle(c ledger.Chat) string {
	if c.Device == s.thisComputer() {
		sess, _, _ := s.store.FindSessionAny(c.ID)
		return sess.Title
	}
	if loan, ok := s.store.Loan(c.ID); ok && loan.Title != "" {
		return loan.Title
	}
	_, sess, _ := s.chatElsewhere(s.serviceRunCtx(), c.ID)
	return sess.Title
}

// issuesOfCommit finds the tasks that the message of a commit names. A number
// alone is not enough: other tools count that way too.
func (s *Service) issuesOfCommit(ctx context.Context, message string) (refs []agentproto.IssueRef, asked bool) {
	for _, n := range issueNames(message, s.allComputers()) {
		if n.ref.ID == "" && (n.number == 0 || len(n.devices) == 0) {
			continue
		}
		asked = true
		if found, _ := s.issuesCalled(ctx, n); len(found) == 1 {
			refs = append(refs, found[0].Ref())
		}
	}
	return refs, asked
}

// requestsOfBranch lists the pull or merge requests of a branch, the newest
// first. When this computer is not signed in to the code host, another one that
// is does it.
func (s *Service) requestsOfBranch(ctx context.Context, repo codehost.Repo, branch string) ([]agentproto.ResourceLink, error) {
	out, err := s.RequestsForIssue(ctx, agentproto.IssueRequestsInput{Repo: repo.Address(), Branch: branch})
	var signIn *codehost.ErrSignIn
	if errors.As(err, &signIn) {
		ctx, cancel := context.WithTimeout(ctx, issueResolveWait)
		defer cancel()
		in := agentproto.IssueRequestsInput{Repo: repo.Address(), Branch: branch}
		if all, elsewhere := askComputers(ctx, s, "agent.issue.requests", in, func(agentproto.IssueRequestsOutput) bool { return true }); elsewhere == nil {
			return all.Links, nil
		}
	}
	return out.Links, err
}

// RequestsForIssue lists the requests of a branch as this computer can read
// them.
func (s *Service) RequestsForIssue(ctx context.Context, in agentproto.IssueRequestsInput) (out agentproto.IssueRequestsOutput, err error) {
	repo, ok := codehost.ParseRepo(in.Repo)
	if !ok || in.Branch == "" {
		return out, errNotRecognized(in.Repo)
	}
	all, err := s.issues.hosts.RequestsOf(ctx, repo, in.Branch, 5)
	for _, r := range all {
		link := hostLink(r.Ref, r.ResourceSeen)
		if at, err := time.Parse(time.RFC3339, r.UpdatedAt); err == nil {
			link.AtMs = at.UnixMilli()
		}
		out.Links = append(out.Links, link)
	}
	return out, err
}

// workChat is the chat that what a session does counts for: a side chat and a
// subagent work for the one they belong to.
func (s *Service) workChat(sess agentproto.Session) agentproto.Session {
	for sess.IsSideChat() || sess.IsSubagent() {
		parent, _, ok := s.store.FindSessionAny(sess.Lineage.ParentSessionID)
		if !ok {
			break
		}
		sess = parent
	}
	return sess
}

// noteTurnWork has the change ledger note what a turn changed: here, or on the
// computer that has the project. Chats without a task are noted as well, since
// they can be linked to one later.
func (s *Service) noteTurnWork(sess agentproto.Session, turnID string, items []agentproto.TurnItem) {
	if s.issues.code == nil || turnID == "" {
		return
	}
	here := agentproto.IssueWork{SessionID: sess.ID, TurnID: turnID}
	there := here
	for _, e := range turnfacts.Edits(items) {
		if sess.ProjectHost != "" && (!isRooted(e.Path) || given(s, sess.ID, e.Path) != e.Path) {
			there.Edits = append(there.Edits, e)
		} else {
			here.Edits = append(here.Edits, e)
		}
	}
	there.Edits = there.Edits[max(0, len(there.Edits)-maxWorkEdits):]
	chat := s.workChat(sess).ID
	s.issues.work.run(&s.sched.schedWG, chat, func() {
		// The chat may have got its task only now.
		holder, _, _ := s.store.FindSessionAny(chat)
		var ref agentproto.IssueRef
		if holder.Issue != nil {
			ref = holder.Issue.IssueRef
		}
		here.Chat, here.Issue, there.Chat, there.Issue = chat, ref, chat, ref
		if s.recordWork(s.thisComputer(), here) || len(there.Edits) > 0 {
			s.noteChangedFiles(holder)
		}
		if sess.ProjectHost != "" && (len(there.Edits) > 0 || sess.WorktreePath != "" && !sess.IsSubagent()) {
			s.noteOwner(sess.ProjectHost, agentproto.PeerNoteIssueWork, there)
		}
	})
}

// noteChangedFiles marks a chat that changed files, so that it can be found while
// it has no task.
func (s *Service) noteChangedFiles(chat agentproto.Session) {
	if chat.ChangedFiles || !chat.MayWorkOnIssue() {
		return
	}
	_, snap, changed, err := s.store.UpdateSessionAny(chat.ID, false, func(st *agentproto.Session) bool {
		st.ChangedFiles = true
		return true
	})
	if err == nil && changed {
		s.notifyIndexChanged(snap)
	}
}

// isRooted reports whether a path of this or another system begins at its root.
func isRooted(path string) bool {
	return filepath.IsAbs(path) || path[0] == '/' || path[0] == '\\' || len(path) > 2 && path[1] == ':'
}

// applyIssueWork takes in what a chat on another computer changed here.
func (s *Service) applyIssueWork(_ context.Context, from string, in agentproto.IssueWork) error {
	if loan, ok := s.store.Loan(in.SessionID); s.issues.code == nil || !ok || loan.ChatHost != from {
		return nil
	}
	s.issues.work.run(&s.sched.schedWG, from+"/"+in.Chat, func() { s.recordWork(from, in) })
	return nil
}

// recordWork notes what a turn of a chat on device changed on this computer. It
// reports whether that were files of a repository.
func (s *Service) recordWork(device string, in agentproto.IssueWork) bool {
	ctx := s.serviceRunCtx()
	if in.Issue.ID == "" {
		// A member of a hive changes files for the hive's task.
		if hive, ok := s.hiveOf(in.Chat); ok {
			if ref := s.issueOfRoom(hive); ref != nil {
				in.Issue = *ref
			}
		}
	}
	work := ledger.Work{Chat: ledger.Chat{Device: device, ID: in.Chat}, TurnID: in.TurnID, Issue: in.Issue}
	folder := ""
	if sess, proj, ok := s.folderUser(in.SessionID); ok {
		folder = s.resolveSessionCwd(sess, proj)
		work.Folder, work.Changed, work.StartedMs = s.ownChanges(ctx, in.SessionID, in.TurnID)
	}
	for _, e := range in.Edits {
		if !filepath.IsAbs(e.Path) {
			if folder == "" {
				continue
			}
			e.Path = filepath.Join(folder, filepath.FromSlash(e.Path))
		}
		work.Edits = append(work.Edits, e)
	}
	var noted bool
	var err error
	if len(work.Edits) == 0 && len(work.Changed) == 0 {
		err = s.issues.code.Committed(ctx, folder)
	} else {
		noted, err = s.issues.code.Record(ctx, work)
	}
	if err != nil && !s.isClosed() {
		s.diagEvent("issues", "ledger_failed", map[string]any{"step": "record", "session_id": in.SessionID, "error": err.Error()})
	}
	return noted
}

// ownChanges lists what is not the same in a chat's own worktree as when a turn
// began, whatever changed it. It is empty when somebody else worked there at the
// same time.
func (s *Service) ownChanges(ctx context.Context, sessionID, turnID string) (folder string, changed []string, startedMs int64) {
	s.withFileRecordsIn(ctx, sessionID, func(ctx context.Context, w *filehistory.Worktree, j *filehistory.Journal, sess agentproto.Session, own bool) error {
		at := slices.IndexFunc(j.Turns, func(t filehistory.Turn) bool { return t.SessionID == sessionID && t.TurnID == turnID })
		if !own || at < 0 || j.Turns[at].Before == "" {
			return nil
		}
		turn := j.Turns[at]
		if slices.ContainsFunc(j.Turns, func(t filehistory.Turn) bool {
			return t.SessionID != sessionID && (t.Open || t.EndedMs >= turn.StartedMs) && (turn.Open || t.StartedMs <= turn.EndedMs)
		}) {
			return nil
		}
		after := turn.After
		if after == "" {
			if after = s.snapshotFiles(ctx, w, j, sess); after == "" {
				return nil
			}
		}
		files, err := w.Changed(ctx, turn.Before, after)
		folder, changed, startedMs = w.Root(), files, turn.StartedMs
		return err
	})
	return folder, changed, startedMs
}

// claimWork says which task the changes of a chat were for, on every computer
// that noted some.
func (s *Service) claimWork(sess agentproto.Session, claim agentproto.IssueClaim) {
	if s.issues.code == nil {
		return
	}
	claim.Chat = sess.ID
	s.issues.work.run(&s.sched.schedWG, sess.ID, func() {
		s.recordClaim(s.thisComputer(), claim)
		if sess.ProjectHost != "" {
			s.noteOwner(sess.ProjectHost, agentproto.PeerNoteIssueClaim, claim)
		}
	})
}

func (s *Service) applyIssueClaim(_ context.Context, from string, in agentproto.IssueClaim) error {
	if s.issues.code != nil {
		s.issues.work.run(&s.sched.schedWG, from+"/"+in.Chat, func() { s.recordClaim(from, in) })
	}
	return nil
}

func (s *Service) recordClaim(device string, in agentproto.IssueClaim) {
	chats := []ledger.Chat{{Device: device, ID: in.Chat}}
	if hive, ok := s.hiveOf(in.Chat); ok && hive.Home == in.Chat {
		for _, m := range hive.Members {
			if m.SessionID != in.Chat {
				chats = append(chats, ledger.Chat{Device: cmp.Or(m.Computer, s.thisComputer()), ID: m.SessionID})
			}
		}
	}
	for _, chat := range chats {
		if err := s.issues.code.Claim(s.serviceRunCtx(), chat, in); err != nil && !s.isClosed() {
			s.diagEvent("issues", "ledger_failed", map[string]any{"step": "claim", "session_id": chat.ID, "error": err.Error()})
		}
	}
}

// LookForCode reads at once what happened in the repositories, after Kong
// itself committed, pushed, or opened a request.
func (s *Service) LookForCode() {
	if s.issues.code == nil {
		return
	}
	s.sched.schedWG.Add(1)
	go func() {
		defer s.sched.schedWG.Done()
		s.issues.code.Look(s.serviceRunCtx())
		s.issues.code.Ask(s.serviceRunCtx(), true)
	}()
}
