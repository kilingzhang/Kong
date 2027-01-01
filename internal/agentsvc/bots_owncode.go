//go:build !ios && !android

package agentsvc

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/steplock"
)

// How a step of a bot's own work is held to its folders, and the copy of a
// project it changes code in (docs/specs/bot-initiative.md, section 5). The
// step runs in a lock that the computer keeps, and Kong commits for it.

const (
	// ownBranchKept is how long a branch may lie before its bot says once that
	// it is still there, and ownBranchSaid how long it has to say so.
	ownBranchKept = 14 * 24 * time.Hour
	ownBranchSaid = 30 * 24 * time.Hour
	// maxCommitted is how many files of a commit a step reads the names of.
	maxCommitted = 40
)

// OwnCopies makes and keeps the copies of projects that bots change code in of
// their own accord. It is plain Git, without a model.
type OwnCopies interface {
	// Dir is the folder that holds the copy of a piece of work. It is there
	// once a copy is.
	Dir(workID string) (string, error)
	// Make copies a project onto a new branch, from the newest commit of its
	// main branch. branch gets a number when there is one of that name.
	Make(ctx context.Context, workID string, p agentproto.Project, branch string) (agentproto.OwnWorkCopy, error)
	// Restore brings the folder of a copy back from its branch.
	Restore(ctx context.Context, workID string, at agentproto.OwnWorkCopy) (agentproto.OwnWorkCopy, error)
	// Open are the files that are changed there and not committed.
	Open(ctx context.Context, at agentproto.OwnWorkCopy) ([]string, error)
	// Commit commits all of them. It returns the files that the branch changes,
	// and whether there was anything to commit.
	Commit(ctx context.Context, at agentproto.OwnWorkCopy, message string) (files []string, committed bool, err error)
	// Drop removes the folder, and the branch when nothing was committed on it.
	Drop(ctx context.Context, workID string, at agentproto.OwnWorkCopy) error
	// Waits reports whether the branch is still there with work that the
	// project does not have.
	Waits(ctx context.Context, at agentproto.OwnWorkCopy) (bool, error)
}

// SetOwnCopies installs what makes the copies.
func (s *Service) SetOwnCopies(c OwnCopies) {
	s.hooks.hookMu.Lock()
	s.hooks.ownCopies = c
	s.hooks.hookMu.Unlock()
}

func (s *Service) ownCopies() OwnCopies {
	s.hooks.hookMu.RLock()
	defer s.hooks.hookMu.RUnlock()
	return s.hooks.ownCopies
}

// stepHold is how the agent of a profile is held to the folders of a step on
// this computer. whole says that it runs in the lock with all it is, so that
// it may not get through a step there.
func (s *Service) stepHold(prof agentproto.ExecutionProfile) (held, whole bool) {
	drv, ok := s.DriverForProfile(prof)
	if !ok {
		return false, false
	}
	h, ok := drv.(StepHolder)
	if !ok {
		return false, false
	}
	return h.HoldsSteps()
}

// changesCode reports whether a step with an agent may change code, in a copy.
func (s *Service) changesCode(w agentproto.OwnWork, prof agentproto.ExecutionProfile) bool {
	held, whole := s.stepHold(prof)
	return held && !(whole && w.Loose) && s.ownCopies() != nil
}

// StepLock is what holds a session to the folders of the step of a bot's own
// work it takes. It is nil for any other session, and for a step whose agent
// cannot be held here: that one gets no copy.
func (s *Service) StepLock(sessionID string) *steplock.Lock {
	if s == nil || s.bots == nil {
		return nil
	}
	sess, _, ok := s.store.FindSessionAny(strings.TrimSpace(sessionID))
	if !ok || !sess.IsOwnStep() {
		return nil
	}
	held, whole := s.stepHold(sess.EffectiveUserSelection())
	w, _ := s.ownPiece(sess.Helper.WorkID)
	if !held || whole && w.Loose {
		return nil
	}
	folders := []string{s.ownStepFolder(sess)}
	if copies := s.ownCopies(); copies != nil {
		if dir, err := copies.Dir(sess.Helper.WorkID); err == nil {
			folders = append(folders, dir)
		}
	}
	home, _ := os.UserHomeDir()
	lock := steplock.New(home, folders...)
	return &lock
}

// noteLock takes note of how a step ended for an agent that runs in the lock
// with all it is. It reports whether the next one should do without the lock:
// the agent broke off in it, and none of its kind ever got through.
func (s *Service) noteLock(sess agentproto.Session, workID string, well, stopped bool) (fails bool) {
	prof := sess.EffectiveUserSelection()
	w, _ := s.ownPiece(workID)
	if held, whole := s.stepHold(prof); !held || !whole || w.Loose || stopped {
		return false
	}
	engine := agentproto.EngineForProfile(prof)
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	if !well {
		return !m.meta.LockWorks[engine]
	}
	if !m.meta.LockWorks[engine] {
		if m.meta.LockWorks == nil {
			m.meta.LockWorks = map[string]bool{}
		}
		m.meta.LockWorks[engine] = true
		s.saveBotsNoteLocked("own_work")
	}
	return false
}

// ownStepFolder is the folder a step writes in, where it also begins.
func (s *Service) ownStepFolder(sess agentproto.Session) string {
	if s.bots == nil {
		return ""
	}
	root, err := s.bots.files.dir(sess.BotID)
	if err != nil {
		return ""
	}
	return filepath.Join(root, ownWorkDir, filepath.Base(sess.Helper.WorkID))
}

type ownCopyArgs struct {
	Project string `json:"project"`
	Subject string `json:"subject"`
}

// HandleOwnCopy runs an own_copy tool call: a step gets a copy of a project to
// change code in, or the one its piece of work has already.
func (s *Service) HandleOwnCopy(ctx context.Context, sessionID string, raw json.RawMessage) (json.RawMessage, error) {
	b, err := s.botOfSession(ctx, sessionID, agentproto.CtrlMCPToolBotCopy)
	if err != nil {
		return nil, err
	}
	refuse := func(field, reason string) (json.RawMessage, error) {
		return nil, &agentproto.BotInvalidError{Field: field, Reason: reason}
	}
	sess, _ := s.botSession(ctx, sessionID)
	if !sess.IsOwnStep() {
		return refuse("session", "own_copy is for work the bot took up itself")
	}
	var in ownCopyArgs
	if err := json.Unmarshal(raw, &in); err != nil {
		return refuse("project", err.Error())
	}
	copies := s.ownCopies()
	if copies == nil || s.StepLock(sessionID) == nil {
		return refuse("session", "Kong cannot hold this agent to a copy on this computer, so this work changes no code. End it with a draft that says what to change and why, and shows that it works")
	}
	p, err := s.ownCopyProject(in.Project)
	if err != nil {
		return refuse("project", err.Error())
	}
	s.bots.own.copying.Lock()
	defer s.bots.own.copying.Unlock()
	w, ok := s.ownPiece(sess.Helper.WorkID)
	if !ok || !w.GoesOn() || w.StepMs == 0 {
		return refuse("session", "this work is over, or another step has it now")
	}
	var at agentproto.OwnWorkCopy
	switch {
	case w.Copy != nil && w.Copy.ProjectID != p.ID:
		return refuse("project", "this work has its copy of "+w.Copy.Project+" already, in "+w.Copy.Path+". A change to another project is a piece of work of its own")
	case w.Copy != nil && w.Copy.Lease != "":
		at = *w.Copy
	case w.Copy != nil:
		if at, err = copies.Restore(ctx, w.ID, *w.Copy); err == nil {
			break
		}
		// They took the branch over, or deleted it. The work goes on from what
		// the project has now.
		fallthrough
	default:
		if at, err = copies.Make(ctx, w.ID, p, ownBranch(b, in.Subject)); err != nil {
			return refuse("project", err.Error())
		}
	}
	if _, ok := s.changeOwnWork(w.ID, func(w *agentproto.OwnWork) bool { w.Copy = &at; return true }); !ok {
		_ = copies.Drop(context.WithoutCancel(ctx), w.ID, at)
		return refuse("session", "this work is over")
	}
	s.diagEvent("agent", "bots.own_copy", map[string]any{"bot_id": b.ID, "work": w.ID, "project": p.ID, "branch": at.Branch, "base": at.Base})
	return json.Marshal(map[string]any{
		"path": at.Path, "branch": at.Branch, "from": at.Base,
		"next": "Work in path. Kong commits there when you give commit with keep.",
	})
}

// ownBranch is the name of a branch for a bot's own work.
func ownBranch(b agentproto.Bot, subject string) string {
	word := func(text, otherwise string) string {
		parts := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool { return (r < 'a' || r > 'z') && (r < '0' || r > '9') })
		return cmp.Or(SanitizeBranchName(strings.Join(parts, "-")), otherwise)
	}
	return "bot/" + word(b.Name, strings.TrimPrefix(b.ID, agentproto.BotIDPrefix)) + "/" + word(subject, "change")
}

// ownCopyProject finds the project of this computer a step means, by its name,
// ID, or folder.
func (s *Service) ownCopyProject(want string) (agentproto.Project, error) {
	want = strings.TrimSpace(want)
	var found []agentproto.Project
	for _, p := range s.Index().Projects {
		if p.IsSystem() || p.ArchivedAt != nil || p.RootPath == "" || want == "" {
			continue
		}
		if p.ID == want || filepath.Clean(want) == filepath.Clean(p.RootPath) {
			return p, nil
		}
		if strings.EqualFold(p.Name, want) {
			found = append(found, p)
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return agentproto.Project{}, fmt.Errorf("there is no project %q on this computer", want)
	}
	return agentproto.Project{}, fmt.Errorf("there are %d projects named %q. Give its folder", len(found), want)
}

// commitOwnCopy commits what a step changed in its copy, and returns what the
// step hears of it.
func (s *Service) commitOwnCopy(ctx context.Context, workID, message string) (string, error) {
	message = strings.TrimSpace(message)
	copies := s.ownCopies()
	s.bots.own.copying.Lock()
	defer s.bots.own.copying.Unlock()
	w, _ := s.ownPiece(workID)
	switch {
	case copies == nil || w.Copy == nil || w.Copy.Lease == "":
		return "", errors.New("this work has no copy of a project. Get one with own_copy and make the change there")
	case message == "":
		return "", errors.New("say in it what the change does")
	}
	files, committed, err := copies.Commit(ctx, *w.Copy, message)
	if err != nil {
		return "", err
	}
	s.changeOwnWork(workID, func(w *agentproto.OwnWork) bool {
		if w.Copy == nil {
			return false
		}
		w.Copy.Files = len(files)
		return true
	})
	if !committed {
		return "Nothing had changed since the last commit.", nil
	}
	s.diagEvent("agent", "bots.own_commit", map[string]any{"bot_id": w.BotID, "work": w.ID, "branch": w.Copy.Branch, "files": len(files)})
	list := strings.Join(files[:min(len(files), maxCommitted)], ", ")
	if more := len(files) - maxCommitted; more > 0 {
		list += fmt.Sprintf(", and %d more", more)
	}
	return fmt.Sprintf("Kong committed it on %s. What the branch changes now, %d in all: %s. Take out what does not belong to the change, and commit again.", w.Copy.Branch, len(files), list), nil
}

// openInCopy are the files a piece of work changed in its copy and did not
// commit.
func (s *Service) openInCopy(ctx context.Context, workID string) ([]string, error) {
	w, _ := s.ownPiece(workID)
	copies := s.ownCopies()
	if copies == nil || w.Copy == nil || w.Copy.Lease == "" {
		return nil, nil
	}
	return copies.Open(ctx, *w.Copy)
}

// clearOwnCopies removes the folders of work that is over. What was committed
// stays on its branch, for the user to take over. A folder one of their chats
// works in stays as long as the chat does.
func (s *Service) clearOwnCopies() {
	copies := s.ownCopies()
	if copies == nil {
		return
	}
	var over []agentproto.OwnWork
	for _, w := range s.ownPieces("") {
		if !w.GoesOn() && w.Copy != nil && w.Copy.Lease != "" && len(s.ownStepHelpers(w.ID)) == 0 && len(s.sessionsInCheckout(w.Copy.Path, false)) == 0 {
			over = append(over, w)
		}
	}
	if len(over) == 0 || !s.bots.own.copying.TryLock() {
		return
	}
	s.bots.wg.Go(func() {
		defer s.bots.own.copying.Unlock()
		for _, w := range over {
			if s.ownWorkGoesOn(w.ID) {
				continue // the user said something about it meanwhile
			}
			if err := copies.Drop(s.bots.ctx, w.ID, *w.Copy); err != nil {
				s.diagEvent("agent", "bots.own_copy_failed", map[string]any{"bot_id": w.BotID, "work": w.ID, "error": err.Error()})
				continue
			}
			s.changeOwnWork(w.ID, func(w *agentproto.OwnWork) bool {
				if w.Copy.Committed() {
					w.Copy.Lease = ""
				} else {
					w.Copy = nil
				}
				return true
			})
		}
	})
}

func (s *Service) ownWorkGoesOn(id string) bool {
	w, ok := s.ownPiece(id)
	return ok && w.GoesOn()
}

// ownLeases are the worktrees that bots' own work uses.
func (s *Service) ownLeases() (ids []string) {
	if s.bots == nil {
		return nil
	}
	for _, w := range s.ownPieces("") {
		if w.Copy != nil && w.Copy.Lease != "" {
			ids = append(ids, w.Copy.Lease)
		}
	}
	return ids
}

// oldOwnBranches is the finished work of a bot whose branch the user left
// where it is, a line each. The bot says so once.
func (s *Service) oldOwnBranches(ctx context.Context, b agentproto.Bot, now time.Time) (ids, lines []string) {
	copies := s.ownCopies()
	if copies == nil {
		return nil, nil
	}
	for _, w := range s.ownPieces(b.ID) {
		age := now.Sub(time.UnixMilli(w.EndMs))
		if w.State != agentproto.OwnWorkFinished || !w.Copy.Committed() || w.Copy.Reminded || age < ownBranchKept || age > ownBranchSaid {
			continue
		}
		if waits, err := copies.Waits(ctx, *w.Copy); err != nil || !waits {
			continue
		}
		ids = append(ids, w.ID)
		lines = append(lines, fmt.Sprintf("- %s in %s, from %s: %s", w.Copy.Branch, w.Copy.Project, time.UnixMilli(w.EndMs).In(now.Location()).Format("Mon 01-02"), w.Result))
	}
	return ids, lines
}
