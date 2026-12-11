//go:build !ios && !android

package claude

import (
	"context"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"
)

type requeueSelectionDriver struct {
	mu      sync.Mutex
	turns   []agentsvc.ProviderTurnRequest
	session *requeueSelectionSession
}

func (d *requeueSelectionDriver) Name() string { return agentproto.DriverFake }

func (d *requeueSelectionDriver) OpenSession(_ context.Context, cfg agentsvc.ProviderSessionConfig) (agentsvc.ProviderSession, error) {
	session := &requeueSelectionSession{driver: d, cfg: cfg, alive: true}
	d.mu.Lock()
	d.session = session
	d.mu.Unlock()
	return session, nil
}

func (d *requeueSelectionDriver) ListModels(context.Context, string) ([]agentproto.ModelOption, error) {
	return nil, nil
}

func (d *requeueSelectionDriver) ListSkills(context.Context, string) ([]agentproto.SkillMeta, error) {
	return nil, nil
}

func (d *requeueSelectionDriver) Close() error { return nil }

func (d *requeueSelectionDriver) recordedTurns() []agentsvc.ProviderTurnRequest {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]agentsvc.ProviderTurnRequest(nil), d.turns...)
}

type requeueSelectionSession struct {
	driver *requeueSelectionDriver
	cfg    agentsvc.ProviderSessionConfig
	mu     sync.Mutex
	alive  bool
}

func (s *requeueSelectionSession) Driver() string             { return agentproto.DriverFake }
func (s *requeueSelectionSession) ProviderInstanceID() string { return s.cfg.ProviderInstanceID }
func (s *requeueSelectionSession) ServerID() string           { return s.cfg.ServerID }
func (s *requeueSelectionSession) NativeThreadID() string {
	return "requeue-thread-" + s.cfg.SessionID
}
func (s *requeueSelectionSession) Cwd() string           { return s.cfg.Cwd }
func (s *requeueSelectionSession) RuntimeMode() string   { return s.cfg.RuntimeMode }
func (s *requeueSelectionSession) CurrentModel() string  { return s.cfg.Profile.Model }
func (s *requeueSelectionSession) CurrentEffort() string { return s.cfg.Profile.Effort }
func (s *requeueSelectionSession) Alive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.alive
}
func (s *requeueSelectionSession) SwitchModelInSession(context.Context, string, string, string) error {
	return nil
}
func (s *requeueSelectionSession) AttachMCP(context.Context, string, string) error { return nil }
func (s *requeueSelectionSession) StartTurn(_ context.Context, req agentsvc.ProviderTurnRequest) (string, error) {
	s.driver.mu.Lock()
	s.driver.turns = append(s.driver.turns, req)
	s.driver.mu.Unlock()
	return "requeue-turn-1", nil
}
func (s *requeueSelectionSession) SteerTurn(context.Context, agentsvc.ProviderTurnRequest) (string, bool, error) {
	return "", false, agentsvc.ErrUnsupportedCapability
}
func (s *requeueSelectionSession) InterruptTurn(context.Context, string) error { return nil }
func (s *requeueSelectionSession) ForkSession(context.Context, agentsvc.ProviderForkOptions) (string, error) {
	return "", agentsvc.ErrUnsupportedCapability
}
func (s *requeueSelectionSession) Close() error {
	s.mu.Lock()
	s.alive = false
	s.mu.Unlock()
	return nil
}

func TestRequeueClaudeUnreadSteerUsesLatestSessionSelection(t *testing.T) {
	svc, err := agentsvc.New(agentsvc.Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()

	mockDriver := &requeueSelectionDriver{}
	svc.RegisterDriver(mockDriver)
	project, _, err := svc.AddProject("requeue-selection", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID:       project.ID,
		Engine:          agentproto.EngineFake,
		Model:           "fake-new",
		ReasoningEffort: "high",
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}
	if _, err := svc.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.Status = "running"
	}); err != nil {
		t.Fatalf("mark running: %v", err)
	}

	claudeDriver := NewDriver(Options{Service: svc})
	claudeDriver.RequeueClaudeUnreadSteer(sess.ID, agentsvc.ProviderTurnRequest{
		Prompt:      "recover the unread steer",
		Model:       "fake-old",
		Effort:      "low",
		ServiceTier: "fast",
		RuntimeMode: agentproto.RuntimeModeReadOnly,
	})

	deadline := time.Now().Add(5 * time.Second)
	for len(svc.QueuedTurns(sess.ID)) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	queued := svc.QueuedTurns(sess.ID)
	if len(queued) != 1 {
		t.Fatalf("expected one requeued steer, got %+v", queued)
	}
	if queued[0].Engine != "" || queued[0].Model != "" ||
		queued[0].ReasoningEffort != "" || queued[0].ServiceTier != "" ||
		queued[0].RuntimeMode != "" {
		t.Fatalf("requeued steer pinned stale request settings: %+v", queued[0])
	}

	if _, err := svc.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.Status = "idle"
	}); err != nil {
		t.Fatalf("mark idle: %v", err)
	}
	svc.DrainNextQueuedTurn(sess.ID)

	turns := mockDriver.recordedTurns()
	if len(turns) != 1 {
		t.Fatalf("expected one started turn, got %+v", turns)
	}
	if turns[0].Model != "fake-new" || turns[0].Effort != "high" {
		t.Fatalf("requeued steer used a stale selection: %+v", turns[0])
	}
}
