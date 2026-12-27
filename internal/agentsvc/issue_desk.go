//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/issues"
	"kong/internal/agentsvc/ledger"
	"kong/internal/codehost"
)

// The tasks whose home is this computer (docs/specs/tasks.md), and the way to
// those on the user's other computers. In code a task is an issue.

const (
	issueFilePart = 256 << 10
	// issuesCheckEvery is how often tasks deleted too long ago are removed.
	issuesCheckEvery = 6 * time.Hour
)

type issueDesk struct {
	mod *issues.Module
	// hosts reads GitHub and GitLab, and links knows what was read when.
	hosts codehost.Reader
	links hostLinks
	// code notes which chat changed which file here, and finds the commits and
	// the requests that came of it.
	code   *ledger.Ledger
	follow sync.Once
	// work is what the ledger has to note, in order for each chat.
	work inOrder

	// binding is held while a session takes up or leaves a task, so what the
	// tasks hear of it comes in that order.
	binding sync.Mutex

	mu        sync.Mutex
	onChanged func(agentproto.IssueSummary)
	// told is what the turn that starts in a session tells of its task.
	told map[string]issueTold
	// read is the last record that a session read of its task in full, or wrote
	// the description with. Kong forgets it when it restarts.
	read map[string]issueTold
	// hives is what the tasks of the hives here know of them, and flows what
	// the tasks of the Workflow runs here know of those.
	hives map[string]*hiveTold
	flows map[string]*flowTold
}

// openIssues reads the tasks of this computer.
func (s *Service) openIssues() error {
	if s.db == nil {
		return nil
	}
	dir := ""
	if s.stateDir != "" {
		dir = filepath.Join(s.stateDir, "issues")
	}
	mod, err := issues.New(issues.Options{
		DB: s.db, Dir: dir, Device: s.thisComputer, Now: s.currentTime,
		OnChanged: func(sum agentproto.IssueSummary) {
			s.issues.mu.Lock()
			tell := s.issues.onChanged
			s.issues.mu.Unlock()
			if tell != nil {
				tell(sum)
			}
		},
	})
	if err != nil {
		return err
	}
	s.issues.mod, s.issues.code = mod, s.openLedger()
	s.cleanUpIssues()
	return nil
}

func (s *Service) cleanUpIssues() {
	if s.isClosed() {
		return
	}
	s.issues.mod.RemoveExpired()
	time.AfterFunc(issuesCheckEvery, s.cleanUpIssues)
}

// SetIssueListener installs what hears every task here that changed. It must
// not block or call back.
func (s *Service) SetIssueListener(fn func(agentproto.IssueSummary)) {
	s.issues.mu.Lock()
	s.issues.onChanged = fn
	s.issues.mu.Unlock()
}

// Issues are the tasks whose home is this computer, or nil without a database.
func (s *Service) Issues() *issues.Module { return s.issues.mod }

// callAgentAPI makes one of the user's agent.* calls on another of their
// computers.
func (s *Service) callAgentAPI(ctx context.Context, device, method string, in, out any) error {
	s.elsewhere.directory.mu.RLock()
	call := s.elsewhere.directory.AgentAPI
	s.elsewhere.directory.mu.RUnlock()
	if call == nil {
		return ErrPeerOffline
	}
	return call(ctx, device, method, in, out)
}

// MoveIssue gives a task another home. The other computer has to be connected.
func (s *Service) MoveIssue(ctx context.Context, by agentproto.IssueAuthor, in agentproto.IssueMoveInput) (agentproto.Issue, error) {
	is, err := s.issues.mod.Issue(in.ID)
	if err != nil {
		return agentproto.Issue{}, err
	}
	if in.To == "" || in.To == s.thisComputer() {
		return agentproto.Issue{}, errors.New("choose another device for the task")
	}
	if is.MovedTo == in.To {
		return is, nil
	}
	var got agentproto.IssueNumberOutput
	err = s.callAgentAPI(ctx, in.To, "agent.issue.number", agentproto.IssueNumberInput{ID: in.ID, Take: true}, &got)
	if errors.Is(err, ErrPeerOffline) {
		return agentproto.Issue{}, fmt.Errorf("%s is not connected. Connect it to move the task there", s.computerName(in.To))
	}
	if err != nil {
		return agentproto.Issue{}, err
	}
	is, err = s.issues.mod.Leave(in.ID, in.Change, by, in.To, got.Number)
	if err != nil {
		return agentproto.Issue{}, err
	}
	s.PeerConnected(in.To)
	return is, nil
}

// applyIssueArrives takes in a task that moved here from the computer from:
// first its files, then its records, so it is never here in part.
func (s *Service) applyIssueArrives(ctx context.Context, from string, in agentproto.IssueArrival) error {
	mod := s.issues.mod
	if mod == nil {
		return errors.New("tasks are not running yet")
	}
	var records []agentproto.IssueRecord
	for {
		var page agentproto.IssueRecordsOutput
		ask := agentproto.IssueRecordsInput{ID: in.ID, After: int64(len(records))}
		if err := s.callAgentAPI(ctx, from, "agent.issue.records", ask, &page); err != nil {
			return err
		}
		records = append(records, page.Records...)
		if !page.More || len(page.Records) == 0 {
			break
		}
	}
	for _, f := range issues.Files(records) {
		if err := s.fetchIssueFile(ctx, from, in.ID, f.Path); err != nil {
			return err
		}
	}
	err := mod.Arrive(in.ID, records)
	if errors.Is(err, issues.ErrMoved) || errors.Is(err, issues.ErrRefused) {
		// It went on to a third computer, which was told as well, or it was
		// written by a Kong that knows more. Trying again would not help, and
		// the old home still has it all.
		s.diagEvent("issues", "arrival_refused", map[string]any{"device": from, "issue": in.ID, "error": err.Error()})
		return nil
	}
	return err
}

func (s *Service) fetchIssueFile(ctx context.Context, from, id, path string) error {
	mod := s.issues.mod
	if mod.HasFile(id, path) {
		return nil
	}
	for offset := int64(0); ; {
		var part agentproto.IssueFileOutput
		if err := s.callAgentAPI(ctx, from, "agent.issue.file.read", agentproto.IssueFileInput{ID: id, Path: path, Offset: offset}, &part); err != nil {
			return err
		}
		if part.Size < 0 {
			return nil // gone there as well
		}
		end := offset + int64(len(part.Data))
		last := end >= part.Size || len(part.Data) == 0
		if err := mod.WriteFile(id, path, offset, part.Data, last); err != nil {
			return err
		}
		if last {
			return nil
		}
		offset = end
	}
}

// IssueFile reads a part of a file of a task here. A file that is gone has a
// negative size, so a device that copies the task goes on without it.
func (s *Service) IssueFile(in agentproto.IssueFileInput) (agentproto.IssueFileOutput, error) {
	mod := s.issues.mod
	if !mod.HasFile(in.ID, in.Path) {
		return agentproto.IssueFileOutput{Size: -1}, nil
	}
	data, size, err := mod.ReadFile(in.ID, in.Path, in.Offset, issueFilePart)
	return agentproto.IssueFileOutput{Data: data, Size: size}, err
}
