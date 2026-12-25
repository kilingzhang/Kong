package agentsvc

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// folderLender stands in for the computer that lends its project's folder.
type folderLender struct {
	mu     sync.Mutex
	asked  []agentproto.AttachWorkspaceInput
	branch string
	err    error
	// answers holds every answer back until something is received from it.
	answers chan struct{}
	silent  bool // nothing was heard of it lately
	mounted bool
	given   int // how often the folder was given back
}

func (l *folderLender) set(change func(*folderLender)) {
	l.mu.Lock()
	defer l.mu.Unlock()
	change(l)
}

func (l *folderLender) questions() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.asked)
}

func (l *folderLender) borrow(ctx context.Context, _ string, in agentproto.AttachWorkspaceInput) (BorrowedFolder, error) {
	l.mu.Lock()
	l.asked = append(l.asked, in)
	answers := l.answers
	l.mu.Unlock()
	if answers != nil {
		select {
		case <-answers:
		case <-ctx.Done():
			return BorrowedFolder{}, ctx.Err()
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.err != nil {
		return BorrowedFolder{}, l.err
	}
	l.mounted = true
	out := BorrowedFolder{MountRoot: "/mounts/" + in.SessionID}
	out.Project = agentproto.Project{ID: in.ProjectID, Name: "Game", RootPath: "/game"}
	out.Branch = l.branch
	out.Attachment = kongproto.WorkspaceAttachment{AttachmentID: "a", SessionID: in.SessionID, RuntimeMode: in.RuntimeMode}
	if in.Engine != "" {
		out.Setup = &kongproto.ProjectSetup{Rules: "for " + in.Engine + " below " + in.MountRoot}
	}
	return out, nil
}

func newBorrowingChat(t *testing.T) (*Service, *folderLender, agentproto.Session) {
	t.Helper()
	s, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	lender := &folderLender{branch: "main"}
	s.SetAttachedWorkspaceHooks(AttachedWorkspaceHooks{
		MountPath: func(_, sessionID, name string) string { return filepath.Join("/mounts", sessionID, name) },
		Borrow:    lender.borrow,
		FolderThere: func(device, _ string) bool {
			lender.mu.Lock()
			defer lender.mu.Unlock()
			return device == "far" && lender.mounted && !lender.silent
		},
		GiveBack: func(string) { lender.set(func(l *folderLender) { l.mounted, l.given = false, l.given+1 }) },
		ProjectOn: func(context.Context, string, string) (agentproto.Project, error) {
			return agentproto.NewProjectReference(agentproto.Project{ID: "p", Name: "Game", RootPath: "/game"}, "far", ""), nil
		},
	})
	if _, err := s.ensureProjectReference(t.Context(), "far", "p"); err != nil {
		t.Fatal(err)
	}
	sess, _, err := s.store.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: "p", Engine: agentproto.EngineClaude, Title: "Chat"})
	if err != nil {
		t.Fatal(err)
	}
	return s, lender, sess
}

func TestAFolderIsAskedForOnlyWhenItHasToBe(t *testing.T) {
	s, lender, sess := newBorrowingChat(t)
	mode := sess.RuntimeModeFor("")
	take := func(mode string) agentproto.Session {
		t.Helper()
		got, proj, err := s.takeProjectFolder(t.Context(), sess, mode)
		if err != nil || proj.RootPath != got.MountRoot() {
			t.Fatalf("project at %q, chat at %q, %v", proj.RootPath, got.MountRoot(), err)
		}
		return got
	}
	want := func(n int, why string) {
		t.Helper()
		if got := lender.questions(); got != n {
			t.Fatalf("%s: %d questions, want %d", why, got, n)
		}
	}
	aged := func() {
		s.elsewhere.folders.mu.Lock()
		s.elsewhere.folders.bySession[sess.ID].at = time.Now().Add(-10 * time.Second)
		s.elsewhere.folders.mu.Unlock()
	}

	take(mode)
	want(1, "the first message")
	if in := lender.asked[0]; in.Engine != agentproto.EngineClaude || in.MountRoot != sess.MountRoot() {
		t.Fatalf("the agent that starts is not named: %+v", in)
	}
	take(mode)
	want(1, "the turn that begins right after")

	// The agent that starts takes the settings that came along. The next one
	// needs them anew.
	if setup := s.takeProjectSetup(sess.ID, agentproto.EngineCodex); setup != nil {
		t.Fatalf("Codex got the settings of Claude: %+v", setup)
	}
	take(mode)
	want(2, "settings that are gone")
	if setup := s.takeProjectSetup(sess.ID, agentproto.EngineClaude); setup == nil || setup.Rules != "for claude below "+sess.MountRoot() {
		t.Fatalf("the settings that came along are %+v", setup)
	}

	// From here on the agent runs.
	s.providers.providerMu.Lock()
	s.providers.providerSessions = map[string]*managedProviderSession{sess.ID: {ps: &mockHandoffProviderSession{drv: &mockHandoffProviderDriver{name: agentproto.DriverClaude}}}}
	s.providers.providerMu.Unlock()
	take(mode)
	want(2, "a message to an agent that is there")

	// Later its computer is asked beside the message.
	aged()
	lender.set(func(l *folderLender) { l.branch, l.answers = "other", make(chan struct{}) })
	if got := take(mode); got.Branch != "main" {
		t.Fatalf("branch %q before the answer", got.Branch)
	}
	take(mode)
	waitUntilWake(t, 5*time.Second, func() bool { return lender.questions() == 3 }, "one question beside the message")
	lender.answers <- struct{}{}
	waitUntilWake(t, 5*time.Second, func() bool {
		got, _, _ := s.store.FindSession(sess.ID)
		return got.Branch == "other"
	}, "the answer to count")
	want(3, "two messages at once")
	if in := lender.asked[2]; in.Engine != "" {
		t.Fatalf("settings were asked for although the agent runs: %+v", in)
	}
	lender.set(func(l *folderLender) { l.answers = nil })

	take(agentproto.RuntimeModeReadOnly)
	want(4, "another access mode")
	lender.set(func(l *folderLender) { l.silent = true })
	take(agentproto.RuntimeModeReadOnly)
	want(5, "a computer that is not heard")
	lender.set(func(l *folderLender) { l.silent = false })

	// What is wrong with the folder is heard beside one message and refuses the
	// next.
	aged()
	gone := errors.New("project directory unavailable: /game")
	lender.set(func(l *folderLender) { l.err = gone })
	take(agentproto.RuntimeModeReadOnly)
	waitUntilWake(t, 5*time.Second, func() bool {
		s.elsewhere.folders.mu.Lock()
		defer s.elsewhere.folders.mu.Unlock()
		f := s.elsewhere.folders.bySession[sess.ID]
		return f.asking == nil && f.request.SessionID == ""
	}, "the refusal to count")
	if _, _, err := s.takeProjectFolder(t.Context(), sess, agentproto.RuntimeModeReadOnly); !errors.Is(err, gone) {
		t.Fatalf("the next message got %v", err)
	}
}

// Everybody who needs the folder waits for the same answer, and somebody who
// gives up does not end the question.
func TestOneQuestionForEverybody(t *testing.T) {
	s, lender, sess := newBorrowingChat(t)
	lender.answers = make(chan struct{})
	mode := sess.RuntimeModeFor("")
	hasty, giveUp := context.WithCancel(t.Context())
	left := make(chan error, 1)
	go func() {
		_, _, err := s.takeProjectFolder(hasty, sess, mode)
		left <- err
	}()
	waitUntilWake(t, 5*time.Second, func() bool { return lender.questions() == 1 }, "the question")
	giveUp()
	if err := <-left; !errors.Is(err, context.Canceled) {
		t.Fatalf("who gave up got %v", err)
	}
	patient := make(chan error, 1)
	go func() {
		_, _, err := s.takeProjectFolder(t.Context(), sess, mode)
		patient <- err
	}()
	time.Sleep(20 * time.Millisecond)
	lender.answers <- struct{}{}
	if err := <-patient; err != nil || lender.questions() != 1 {
		t.Fatalf("%v after %d questions", err, lender.questions())
	}
}

func TestAFolderGivenBackMeanwhileStaysAway(t *testing.T) {
	s, lender, sess := newBorrowingChat(t)
	lender.answers = make(chan struct{})
	question := s.askForFolder(sess, s.loanRequest(sess, sess.RuntimeModeFor("")))
	waitUntilWake(t, 5*time.Second, func() bool { return lender.questions() == 1 }, "the question")
	s.giveBackProjectFolder(sess)
	lender.answers <- struct{}{}
	<-question.done
	waitUntilWake(t, 5*time.Second, func() bool {
		lender.mu.Lock()
		defer lender.mu.Unlock()
		return !lender.mounted && lender.given == 2
	}, "the folder to be given back again")
}
