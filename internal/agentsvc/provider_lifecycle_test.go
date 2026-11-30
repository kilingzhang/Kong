package agentsvc

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type lifecycleBackgroundDriver struct {
	*crossEngineSteerMockDriver
	backgroundMu sync.Mutex
	states       map[string]SessionBackgroundSnapshot
}

func (d *lifecycleBackgroundDriver) BackgroundStateForSession(id string, _ time.Time) SessionBackgroundSnapshot {
	d.backgroundMu.Lock()
	defer d.backgroundMu.Unlock()
	return d.states[id]
}

func (d *lifecycleBackgroundDriver) HasBackgroundWorkForSession(id string, now time.Time) bool {
	state := d.BackgroundStateForSession(id, now)
	return state.Count > 0 || state.WakeupPending
}

func (d *lifecycleBackgroundDriver) BackgroundStatesBySession() map[string]SessionBackgroundSnapshot {
	d.backgroundMu.Lock()
	defer d.backgroundMu.Unlock()
	states := make(map[string]SessionBackgroundSnapshot)
	for id, state := range d.states {
		if state.Count > 0 || state.WakeupPending {
			states[id] = state
		}
	}
	return states
}

func (d *lifecycleBackgroundDriver) ActiveSessions(time.Time) []string {
	var ids []string
	for id := range d.BackgroundStatesBySession() {
		ids = append(ids, id)
	}
	return ids
}

func (*lifecycleBackgroundDriver) EnsurePendingWakeupQueueWatcher(string) {}

func (d *lifecycleBackgroundDriver) setBackground(id string, state SessionBackgroundSnapshot) {
	d.backgroundMu.Lock()
	d.states[id] = state
	d.backgroundMu.Unlock()
}

type lifecycleProviderSession struct {
	*crossEngineSteerMockSession
	count atomic.Int32
	wake  atomic.Bool
	steer atomic.Int32
}

func (p *lifecycleProviderSession) RunningBackgroundTaskCount() int  { return int(p.count.Load()) }
func (p *lifecycleProviderSession) HasPendingBackgroundWakeup() bool { return p.wake.Load() }
func (p *lifecycleProviderSession) SteerTurn(context.Context, ProviderTurnRequest) (string, bool, error) {
	p.steer.Add(1)
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.activeTurnID, true, nil
}

func newLifecycleService(t *testing.T) (*Service, *lifecycleBackgroundDriver, agentproto.Project) {
	t.Helper()
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	driver := &lifecycleBackgroundDriver{
		crossEngineSteerMockDriver: &crossEngineSteerMockDriver{name: agentproto.DriverCodex},
		states:                     make(map[string]SessionBackgroundSnapshot),
	}
	svc.RegisterDriver(driver)
	svc.RegisterDriver(&crossEngineSteerMockDriver{name: agentproto.DriverACP})
	project, _, err := svc.AddProject("Lifecycle", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return svc, driver, project
}

func newLifecycleSession(t *testing.T, svc *Service, driver *lifecycleBackgroundDriver, project agentproto.Project) (agentproto.Session, *lifecycleProviderSession) {
	t.Helper()
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: project.ID, Title: "Lifecycle", Engine: agentproto.EngineCodex,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = svc.StartTurnWithOptions(context.Background(), sess.ID, "Work", agentproto.TurnOptions{}); err != nil {
		t.Fatal(err)
	}
	driver.mu.Lock()
	provider := &lifecycleProviderSession{crossEngineSteerMockSession: driver.activeSessions[sess.ID]}
	driver.mu.Unlock()
	svc.providers.providerMu.Lock()
	svc.providers.providerSessions[sess.ID].ps = provider
	svc.providers.providerMu.Unlock()
	sess, _, _ = svc.store.FindSession(sess.ID)
	return sess, provider
}

func setLifecycleBackground(driver *lifecycleBackgroundDriver, provider *lifecycleProviderSession, id, source string, active bool) {
	var count int32
	if active {
		count = 1
	}
	switch source {
	case "provider_tasks":
		provider.count.Store(count)
	case "provider_wakeup":
		provider.wake.Store(active)
	case "driver_tasks":
		driver.setBackground(id, SessionBackgroundSnapshot{Count: int(count)})
	case "driver_wakeup":
		driver.setBackground(id, SessionBackgroundSnapshot{WakeupPending: active})
	}
}

func TestProviderReplacementPreservesBackgroundWork(t *testing.T) {
	for _, operation := range []string{"cross_engine_steer", "fresh_context", "fresh_steer_fallback", "handoff", "reopen"} {
		t.Run(operation, func(t *testing.T) {
			for _, source := range []string{"provider_tasks", "provider_wakeup", "driver_tasks", "driver_wakeup"} {
				t.Run(source, func(t *testing.T) {
					testProviderReplacementBackground(t, operation, source)
				})
			}
		})
	}
}

func testProviderReplacementBackground(t *testing.T, operation, source string) {
	t.Helper()
	svc, driver, project := newLifecycleService(t)
	sess, provider := newLifecycleSession(t, svc, driver, project)
	setLifecycleBackground(driver, provider, sess.ID, source, true)
	if operation != "cross_engine_steer" {
		provider.finishTurn("completed")
	}
	queued, err := svc.EnqueueTurn(context.Background(), agentproto.StartTurnOptions{SessionID: sess.ID, Prompt: "Keep queued"})
	if err != nil || queued.Queued == nil {
		t.Fatalf("enqueue: %+v, %v", queued, err)
	}
	before, _, _ := svc.store.FindSession(sess.ID)
	if err := invokeLifecycleReplacement(svc, driver, before, operation); err == nil {
		t.Fatal("replacement must reject unfinished background work")
	}
	after, _, _ := svc.store.FindSession(sess.ID)
	if !provider.Alive() || driver.interruptCalls != 0 || provider.steer.Load() != 0 {
		t.Fatalf("rejection affected provider: alive=%v interrupts=%d steers=%d", provider.Alive(), driver.interruptCalls, provider.steer.Load())
	}
	if before.ActiveThreadRef != after.ActiveThreadRef || !reflect.DeepEqual(before.ProviderThreads, after.ProviderThreads) || !reflect.DeepEqual(before.UserSelection, after.UserSelection) {
		t.Fatalf("rejection changed source thread or selection: before=%+v after=%+v", before, after)
	}
	if queue := svc.QueuedTurns(sess.ID); len(queue) != 1 || queue[0].ID != queued.Queued.ID {
		t.Fatalf("rejection changed queue: %+v", queue)
	}
	setLifecycleBackground(driver, provider, sess.ID, source, false)
	if err := invokeLifecycleReplacement(svc, driver, after, operation); err != nil {
		t.Fatalf("replacement after clearing work: %v", err)
	}
	if provider.Alive() {
		t.Fatal("cleared replacement did not close the old provider")
	}
}

func invokeLifecycleReplacement(svc *Service, driver *lifecycleBackgroundDriver, sess agentproto.Session, operation string) error {
	ctx := context.Background()
	switch operation {
	case "cross_engine_steer":
		_, _, _, err := svc.SteerTurnDetailed(ctx, agentproto.StartTurnOptions{SessionID: sess.ID, Prompt: "Switch", Engine: agentproto.EngineAntigravity})
		return err
	case "fresh_context":
		_, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "Fresh", agentproto.TurnOptions{FreshContext: true})
		return err
	case "fresh_steer_fallback":
		_, _, _, err := svc.SteerTurnDetailed(ctx, agentproto.StartTurnOptions{SessionID: sess.ID, Prompt: "Fresh", FreshContext: true})
		return err
	case "handoff":
		_, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "Switch", agentproto.TurnOptions{Engine: agentproto.EngineAntigravity})
		return err
	case "reopen":
		_, project, _ := svc.store.FindSession(sess.ID)
		svc.providers.providerMu.Lock()
		existing := svc.providers.providerSessions[sess.ID]
		svc.providers.providerMu.Unlock()
		managed, err := svc.acquireManagedProviderSession(ctx, providerDriverTurnInput{
			drv: driver, sess: sess, proj: project, cwd: project.RootPath, effProfile: sess.UserSelection,
			decision: TransitionDecision{Kind: TransitionRestartAndResume, ResumeNativeThreadID: sess.ActiveNativeThreadID()},
		}, CapabilitiesForDriver(driver), "", existing)
		if managed != nil {
			_ = managed.ps.Close()
		}
		return err
	}
	return errors.New("unknown replacement operation")
}

func TestSameEngineSteerPreservesActiveBackgroundWork(t *testing.T) {
	svc, driver, project := newLifecycleService(t)
	sess, provider := newLifecycleSession(t, svc, driver, project)
	provider.count.Store(1)
	provider.wake.Store(true)
	driver.setBackground(sess.ID, SessionBackgroundSnapshot{Count: 1, WakeupPending: true})
	for index, fresh := range []bool{false, true} {
		_, turnID, steered, err := svc.SteerTurnDetailed(context.Background(), agentproto.StartTurnOptions{
			SessionID: sess.ID, Prompt: "Adjust", Engine: agentproto.EngineCodex, FreshContext: fresh,
		})
		if err != nil || !steered || turnID == "" || provider.steer.Load() != int32(index+1) || !provider.Alive() || driver.interruptCalls != 0 {
			t.Fatalf("same-engine steer must remain available: fresh=%v turn=%q steered=%v err=%v", fresh, turnID, steered, err)
		}
	}
}

func TestSameEngineSendPreservesBackgroundWork(t *testing.T) {
	for _, source := range []string{"provider_tasks", "provider_wakeup", "driver_tasks", "driver_wakeup"} {
		t.Run(source, func(t *testing.T) {
			svc, driver, project := newLifecycleService(t)
			sess, provider := newLifecycleSession(t, svc, driver, project)
			setLifecycleBackground(driver, provider, sess.ID, source, true)
			provider.finishTurn("completed")
			_, turnID, err := svc.StartTurnWithOptions(context.Background(), sess.ID, "Continue", agentproto.TurnOptions{})
			if err != nil || turnID == "" || !provider.Alive() || !svc.hasBackgroundWorkForSession(sess.ID, time.Now()) {
				t.Fatalf("ordinary same-engine send changed background work: turn=%q err=%v", turnID, err)
			}
			driver.mu.Lock()
			starts, interrupts := len(driver.startedPrompts), driver.interruptCalls
			driver.mu.Unlock()
			if starts != 2 || interrupts != 0 {
				t.Fatalf("ordinary send: starts=%d interrupts=%d", starts, interrupts)
			}
		})
	}
}
