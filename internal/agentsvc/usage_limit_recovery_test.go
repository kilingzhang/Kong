package agentsvc

import (
	"context"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

type usageLimitProbeTestDriver struct {
	name   string
	openFn func(context.Context, ProviderSessionConfig) (ProviderSession, error)
	cached []kongproto.ProviderAccountLimits
	probed []kongproto.ProviderAccountLimits
	mu     sync.Mutex
	probes int
}

func (d *usageLimitProbeTestDriver) Name() string { return d.name }
func (d *usageLimitProbeTestDriver) OpenSession(ctx context.Context, cfg ProviderSessionConfig) (ProviderSession, error) {
	return d.openFn(ctx, cfg)
}
func (d *usageLimitProbeTestDriver) ListModels(context.Context, string) ([]agentproto.ModelOption, error) {
	return nil, nil
}
func (d *usageLimitProbeTestDriver) ListSkills(context.Context, string) ([]agentproto.SkillMeta, error) {
	return nil, nil
}
func (d *usageLimitProbeTestDriver) Close() error { return nil }

func (d *usageLimitProbeTestDriver) CachedUsageLimits() []kongproto.ProviderAccountLimits {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]kongproto.ProviderAccountLimits(nil), d.cached...)
}

func (d *usageLimitProbeTestDriver) ProbeUsageLimits(_ context.Context, refresh bool) []kongproto.ProviderAccountLimits {
	d.mu.Lock()
	defer d.mu.Unlock()
	if refresh {
		d.probes++
		return append([]kongproto.ProviderAccountLimits(nil), d.probed...)
	}
	return append([]kongproto.ProviderAccountLimits(nil), d.cached...)
}

type usageLimitMockSession struct {
	mu      sync.Mutex
	onEvent func(agentproto.SessionEvent)
	prompts []string
	fail    bool
	errText string
}

func (s *usageLimitMockSession) Driver() string             { return agentproto.DriverClaude }
func (s *usageLimitMockSession) ProviderInstanceID() string { return "claude:work" }
func (s *usageLimitMockSession) NativeThreadID() string     { return "thr-rl-1" }
func (s *usageLimitMockSession) Cwd() string                { return "" }
func (s *usageLimitMockSession) RuntimeMode() string        { return "full-access" }
func (s *usageLimitMockSession) CurrentModel() string       { return "claude-sonnet-4-6" }
func (s *usageLimitMockSession) CurrentEffort() string      { return "" }
func (s *usageLimitMockSession) Alive() bool                { return true }
func (s *usageLimitMockSession) SwitchModelInSession(context.Context, string, string, string) error {
	return nil
}
func (s *usageLimitMockSession) AttachMCP(context.Context, string, string) error { return nil }
func (s *usageLimitMockSession) StartTurn(_ context.Context, req ProviderTurnRequest) (string, error) {
	if req.OnTurnStartSent != nil {
		req.OnTurnStartSent()
	}
	s.mu.Lock()
	s.prompts = append(s.prompts, req.Prompt)
	fail := s.fail
	errText := s.errText
	onEv := s.onEvent
	turnID := "turn-" + string(rune('0'+len(s.prompts)))
	s.mu.Unlock()

	if onEv != nil {
		go func() {
			time.Sleep(15 * time.Millisecond)
			onEv(agentproto.SessionEvent{
				Type:   "turn_started",
				TurnID: turnID,
			})
			status := "completed"
			errOut := ""
			if fail {
				status = "failed"
				errOut = errText
			}
			onEv(agentproto.SessionEvent{
				Type:   "turn_completed",
				TurnID: turnID,
				Status: status,
				Error:  errOut,
			})
		}()
	}
	return turnID, nil
}
func (s *usageLimitMockSession) SteerTurn(ctx context.Context, req ProviderTurnRequest) (string, bool, error) {
	tid, err := s.StartTurn(ctx, req)
	return tid, false, err
}
func (s *usageLimitMockSession) InterruptTurn(context.Context, string) error { return nil }
func (s *usageLimitMockSession) ForkSession(context.Context, ProviderForkOptions) (string, error) {
	return "", nil
}
func (s *usageLimitMockSession) Close() error { return nil }

func TestClassifyErrorClassAndResolveUsageLimitResetAt(t *testing.T) {
	if got := ClassifyErrorClass("429 Too Many Requests: hit your 5-hour limit"); got != "usage_limit" {
		t.Fatalf("ClassifyErrorClass(429) = %q, want usage_limit", got)
	}
	if got := ClassifyErrorClass("503 service temporarily unavailable"); got != "transient" {
		t.Fatalf("ClassifyErrorClass(503) = %q, want transient", got)
	}
	if got := ClassifyErrorClass("syntax error in user file"); got != "" {
		t.Fatalf("ClassifyErrorClass(syntax) = %q, want empty", got)
	}

	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	cachedReset := now.Add(20 * time.Minute).Format(time.RFC3339)
	probedReset := now.Add(45 * time.Minute).Format(time.RFC3339)

	drv := &usageLimitProbeTestDriver{
		name: agentproto.DriverClaude,
		openFn: func(context.Context, ProviderSessionConfig) (ProviderSession, error) {
			return nil, nil
		},
		cached: []kongproto.ProviderAccountLimits{
			{
				Driver:     kongproto.ProviderClaude,
				AccountKey: "claude:work",
				Windows: []kongproto.LimitWindow{
					{ID: "5h", UsedPercent: 100, ResetsAt: cachedReset},
				},
			},
		},
		probed: []kongproto.ProviderAccountLimits{
			{
				Driver:     kongproto.ProviderClaude,
				AccountKey: "claude:work",
				Windows: []kongproto.LimitWindow{
					{ID: "5h", UsedPercent: 100, ResetsAt: probedReset},
				},
			},
		},
	}

	svc, err := New(Options{
		StateDir: t.TempDir(),
		Drivers:  map[string]ProviderDriver{agentproto.DriverClaude: drv},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()
	svc.now = func() time.Time { return now }

	if got := svc.ResolveUsageLimitResetAt(t.Context(), agentproto.EngineClaude, "claude:work", ""); got != cachedReset {
		t.Fatalf("cached ResolveUsageLimitResetAt = %q, want %q", got, cachedReset)
	}
	if drv.probes != 0 {
		t.Fatalf("expected zero live probes when cache satisfies resetAt, got %d", drv.probes)
	}

	drv.mu.Lock()
	drv.cached = nil
	drv.mu.Unlock()
	if got := svc.ResolveUsageLimitResetAt(t.Context(), agentproto.EngineClaude, "claude:work", ""); got != probedReset {
		t.Fatalf("refreshed ResolveUsageLimitResetAt = %q, want %q", got, probedReset)
	}
	if drv.probes != 1 {
		t.Fatalf("expected 1 live probe after cache miss, got %d", drv.probes)
	}
}

// A chat waits for the limit of its own login, whatever another one still has.
func TestUsageLimitResetOfTheLoginOfTheChat(t *testing.T) {
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	reset := func(d time.Duration) string { return now.Add(d).Format(time.RFC3339) }
	account := func(login string, used float64, d time.Duration) kongproto.ProviderAccountLimits {
		return kongproto.ProviderAccountLimits{Driver: kongproto.ProviderClaude, AccountKey: "claude:" + login + "@example.com", InstanceIDs: []string{login},
			Windows: []kongproto.LimitWindow{{ID: "five_hour", UsedPercent: used, ResetsAt: reset(d)}}}
	}
	accounts := []kongproto.ProviderAccountLimits{account("default", 100, 10*time.Minute), account("work", 100, 3*time.Hour), account("spare", 5, time.Hour)}
	for login, want := range map[string]string{"claude:work": reset(3 * time.Hour), "claude:default": reset(10 * time.Minute), "spare": ""} {
		if got := resolveUsageLimitResetAtFromAccounts(accounts, kongproto.ProviderClaude, login, "claude-opus-4-6", now); got != want {
			t.Errorf("%s: %q, want %q", login, got, want)
		}
	}
}

func TestUsageLimitRecoveryArmAndRestartRearm(t *testing.T) {
	stateDir := t.TempDir()
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	resetAt := now.Add(5 * time.Second).UTC().Format(time.RFC3339)

	sessMock := &usageLimitMockSession{
		fail:    true,
		errText: "You've hit your 5-hour limit · rate limit 429",
	}
	drv := &usageLimitProbeTestDriver{
		name: agentproto.DriverClaude,
		openFn: func(_ context.Context, cfg ProviderSessionConfig) (ProviderSession, error) {
			sessMock.mu.Lock()
			sessMock.onEvent = cfg.OnEvent
			sessMock.mu.Unlock()
			return sessMock, nil
		},
		cached: []kongproto.ProviderAccountLimits{
			{
				Driver:     kongproto.ProviderClaude,
				AccountKey: "claude:work",
				Windows: []kongproto.LimitWindow{
					{ID: "5h", UsedPercent: 100, ResetsAt: resetAt},
				},
			},
		},
	}

	svc1, err := New(Options{
		StateDir: stateDir,
		Drivers:  map[string]ProviderDriver{agentproto.DriverClaude: drv},
	})
	if err != nil {
		t.Fatalf("New(svc1): %v", err)
	}
	svc1.now = func() time.Time { return now }
	svc1.sched.usageLimitRecovery.jitterFn = func() time.Duration { return 0 }

	proj, _, err := svc1.AddProject("rl-proj", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc1.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Title:     "RL Recovery",
		Engine:    agentproto.EngineClaude,
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}

	if _, _, err := svc1.StartTurnWithOptions(t.Context(), sess.ID, "do work", agentproto.TurnOptions{RuntimeMode: "full-access"}); err != nil {
		t.Fatalf("StartTurnWithOptions: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	var persisted agentproto.Session
	for time.Now().Before(deadline) {
		got, _, ok := svc1.store.FindSession(sess.ID)
		if ok && got.Status == "error" && got.UsageLimitRecovery != nil {
			persisted = got
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if persisted.LastErrorClass != "usage_limit" || persisted.LastErrorResetAt == "" || persisted.UsageLimitRecovery == nil || persisted.UsageLimitRecovery.Attempt != 1 {
		cur, _, _ := svc1.store.FindSession(sess.ID)
		resolved := svc1.ResolveUsageLimitResetAt(t.Context(), cur.EffectiveEngine(), cur.UserSelection.ProviderInstanceID, cur.UserSelection.Model)
		t.Fatalf("expected persisted usage_limit error and recovery state, got status=%q err=%q errClass=%q resetAt=%q rec=%+v resolved=%q prompts=%v",
			cur.Status, cur.LastError, cur.LastErrorClass, cur.LastErrorResetAt, cur.UsageLimitRecovery, resolved, sessMock.prompts)
	}

	_ = svc1.Close()

	now2 := now.Add(6 * time.Second)
	sessMock2 := &usageLimitMockSession{fail: false}
	drv2 := &usageLimitProbeTestDriver{
		name: agentproto.DriverClaude,
		openFn: func(_ context.Context, cfg ProviderSessionConfig) (ProviderSession, error) {
			sessMock2.mu.Lock()
			sessMock2.onEvent = cfg.OnEvent
			sessMock2.mu.Unlock()
			return sessMock2, nil
		},
	}

	svc2, err := New(Options{
		StateDir: stateDir,
		Drivers:  map[string]ProviderDriver{agentproto.DriverClaude: drv2},
	})
	if err != nil {
		t.Fatalf("New(svc2): %v", err)
	}
	defer func() { _ = svc2.Close() }()
	svc2.now = func() time.Time { return now2 }
	svc2.sched.usageLimitRecovery.jitterFn = func() time.Duration { return 0 }
	svc2.sched.usageLimitRecovery.rearmFromStore()

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		got, _, ok := svc2.store.FindSession(sess.ID)
		sessMock2.mu.Lock()
		nPrompts := len(sessMock2.prompts)
		sessMock2.mu.Unlock()
		if ok && nPrompts == 1 && got.Status == "idle" && got.UsageLimitRecovery == nil && got.LastErrorClass == "" {
			if sessMock2.prompts[0] != "Continue" {
				t.Fatalf("recovery prompt = %q, want Continue", sessMock2.prompts[0])
			}
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	got, _, _ := svc2.store.FindSession(sess.ID)
	t.Fatalf("re-armed usage limit recovery did not complete cleanly: status=%q errClass=%q rec=%+v prompts=%v",
		got.Status, got.LastErrorClass, got.UsageLimitRecovery, sessMock2.prompts)
}

func TestUsageLimitRecoveryCancelPaths(t *testing.T) {
	svc := newPropService(t, Options{})
	proj, _, err := svc.AddProject("cancel-rl", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return now }
	resetAt := now.Add(30 * time.Minute).UTC().Format(time.RFC3339)

	armSession := func(title string) string {
		s, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID: proj.ID,
			Title:     title,
			Engine:    agentproto.EngineClaude,
		})
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = svc.store.UpdateSession(s.ID, func(st *agentproto.Session) {
			st.Status = "error"
			st.LastError = "429 rate limit"
			st.LastErrorClass = "usage_limit"
			st.LastErrorResetAt = resetAt
		})
		if err != nil {
			t.Fatal(err)
		}
		svc.maybeArmUsageLimitRecovery(s.ID, "429 rate limit", resetAt)
		got, _, _ := svc.store.FindSession(s.ID)
		if got.UsageLimitRecovery == nil {
			t.Fatalf("expected recovery armed for %s", s.ID)
		}
		return s.ID
	}

	idInt := armSession("interrupt")
	if err := svc.InterruptTurn(t.Context(), idInt); err != nil {
		t.Fatalf("InterruptTurn: %v", err)
	}
	if got, _, _ := svc.store.FindSession(idInt); got.UsageLimitRecovery != nil {
		t.Fatalf("expected recovery cleared on InterruptTurn, got %+v", got.UsageLimitRecovery)
	}

	idSettle := armSession("settle")
	if _, _, err := svc.SetSessionSettled(idSettle, true); err != nil {
		t.Fatalf("SetSessionSettled: %v", err)
	}
	if got, _, _ := svc.store.FindSession(idSettle); got.UsageLimitRecovery != nil {
		t.Fatalf("expected recovery cleared on SetSessionSettled, got %+v", got.UsageLimitRecovery)
	}

	idArch := armSession("archive")
	if _, err := svc.ArchiveSession(t.Context(), idArch); err != nil {
		t.Fatalf("ArchiveSession: %v", err)
	}
	if got, _, ok := svc.store.FindSessionAny(idArch); !ok || got.UsageLimitRecovery != nil {
		t.Fatalf("expected recovery cleared on ArchiveSession, got ok=%v rec=%+v", ok, got.UsageLimitRecovery)
	}
}
