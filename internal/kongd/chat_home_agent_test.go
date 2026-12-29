package kongd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/fake"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/wsfsclient"
	"kong/internal/wsfsmount"
)

// recordingDriver is the fake agent under the name of any agent, keeping what
// it was started with and asked.
type recordingDriver struct {
	*fake.Driver
	name  string
	mu    sync.Mutex
	cwds  []string
	turns []agentsvc.ProviderTurnRequest
	// steers are the messages that went into a held turn.
	steers []agentsvc.ProviderTurnRequest
	// project is what the agent that started last got from its project.
	project *agentsvc.BorrowedProject
	// hold makes turns run until endHeldTurn.
	hold bool
	emit func(agentproto.SessionEvent)
	// emits are the same for each chat, by its ID.
	emits map[string]func(agentproto.SessionEvent)
	ask   func(context.Context, agentsvc.ApprovalRequest) (agentproto.RequestDecision, error)

	// openErr is what the next openFails starts of an agent end with.
	openErr   error
	openFails int

	onCompact  func(agentproto.Session, agentproto.Project)
	onStopTask func(sessionID, taskID string) error
}

func (d *recordingDriver) CompactSession(ctx context.Context, sess agentproto.Session, proj agentproto.Project) error {
	if d.onCompact != nil {
		d.onCompact(sess, proj)
	}
	return d.Driver.CompactSession(ctx, sess, proj)
}

func (d *recordingDriver) StopTask(ctx context.Context, sessionID, taskID string) error {
	if d.onStopTask != nil {
		return d.onStopTask(sessionID, taskID)
	}
	return d.Driver.StopTask(ctx, sessionID, taskID)
}

// failOpen makes the next times starts of an agent end with err.
func (d *recordingDriver) failOpen(err error, times int) {
	d.mu.Lock()
	d.openErr, d.openFails = err, times
	d.mu.Unlock()
}

const heldTurnID = "held-turn"

func (d *recordingDriver) setHold(hold bool) {
	d.mu.Lock()
	d.hold = hold
	d.mu.Unlock()
}

func (d *recordingDriver) endHeldTurn(status string) {
	d.mu.Lock()
	emit := d.emit
	d.mu.Unlock()
	emit(agentproto.SessionEvent{Type: "turn_completed", TurnID: heldTurnID, Status: status})
}

// endHeldTurnOf ends the held turn of one chat among several.
func (d *recordingDriver) endHeldTurnOf(sessionID, status string) {
	d.mu.Lock()
	emit := d.emits[sessionID]
	d.mu.Unlock()
	emit(agentproto.SessionEvent{Type: "turn_completed", TurnID: heldTurnID, Status: status})
}

func (d *recordingDriver) Name() string { return d.name }

func (d *recordingDriver) lastProject() *agentsvc.BorrowedProject {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.project
}

type recordingSession struct {
	agentsvc.ProviderSession
	driver *recordingDriver
}

func (d *recordingDriver) OpenSession(ctx context.Context, cfg agentsvc.ProviderSessionConfig) (agentsvc.ProviderSession, error) {
	d.mu.Lock()
	if d.openFails > 0 {
		d.openFails--
		d.mu.Unlock()
		return nil, d.openErr
	}
	d.mu.Unlock()
	ps, err := d.Driver.OpenSession(ctx, cfg)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	d.cwds = append(d.cwds, cfg.Cwd)
	d.project = cfg.Project
	d.emit, d.ask = cfg.OnEvent, cfg.OnApproval
	if d.emits == nil {
		d.emits = map[string]func(agentproto.SessionEvent){}
	}
	d.emits[cfg.SessionID] = cfg.OnEvent
	d.mu.Unlock()
	return &recordingSession{ProviderSession: ps, driver: d}, nil
}

func (s *recordingSession) StartTurn(ctx context.Context, req agentsvc.ProviderTurnRequest) (string, error) {
	s.driver.mu.Lock()
	s.driver.turns = append(s.driver.turns, req)
	hold := s.driver.hold
	s.driver.mu.Unlock()
	if hold {
		return heldTurnID, nil
	}
	return s.ProviderSession.StartTurn(ctx, req)
}

func (s *recordingSession) SteerTurn(ctx context.Context, req agentsvc.ProviderTurnRequest) (string, bool, error) {
	s.driver.mu.Lock()
	hold := s.driver.hold
	if hold {
		s.driver.steers = append(s.driver.steers, req)
	}
	s.driver.mu.Unlock()
	if hold {
		return heldTurnID, true, nil
	}
	return s.ProviderSession.SteerTurn(ctx, req)
}

func (s *recordingSession) InterruptTurn(ctx context.Context, turnID string) error {
	if turnID == heldTurnID {
		s.driver.endHeldTurn("interrupted")
		return nil
	}
	return s.ProviderSession.InterruptTurn(ctx, turnID)
}

// testInMemMounter mounts nothing: it makes an empty folder where the mount
// would be.
type testInMemMounter struct {
	mountDir string

	// gone has the system take the mounts away behind the server's back, and
	// refuse has it mount nothing, as with the file system extension off.
	gone, refuse atomic.Bool
	// mounts counts the mounts made, and tries the times one was to be put back.
	mounts, tries atomic.Int32
}

func (m *testInMemMounter) CheckAvailable() (bool, string) {
	return true, kongproto.AttachedWorkspaceStatusReady
}

func (m *testInMemMounter) TargetPath(attachmentID, repoName string) string {
	return filepath.Join(m.mountDir, attachmentID, repoName)
}

func (m *testInMemMounter) Mount(_ context.Context, client *wsfsclient.Client, repoName string) (*wsfsmount.MountHandle, error) {
	if m.refuse.Load() {
		return nil, fmt.Errorf("%w: the test has mounting turned off", wsfsmount.ErrMountUnavailable)
	}
	att := client.Attachment()
	mp := filepath.Join(m.mountDir, att.AttachmentID, repoName)
	_ = os.MkdirAll(mp, 0o755)
	m.mounts.Add(1)
	m.gone.Store(false)
	return &wsfsmount.MountHandle{
		AttachmentID: att.AttachmentID,
		MountRoot:    mp,
		Client:       client,
		StillMounted: func() bool { return !m.gone.Load() },
		MountAgain: func(context.Context) error {
			m.tries.Add(1)
			if m.refuse.Load() {
				return fmt.Errorf("%w: the test has mounting turned off", wsfsmount.ErrMountUnavailable)
			}
			m.gone.Store(false)
			return nil
		},
	}, nil
}

func callInto(t *testing.T, ctx context.Context, cli *kongrpc.Client, method string, params, out any) {
	t.Helper()
	raw, err := cli.CallRaw(ctx, method, params)
	if err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	if out == nil {
		return
	}
	if err := json.Unmarshal(raw, out); err != nil {
		t.Fatalf("%s reply: %v", method, err)
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
