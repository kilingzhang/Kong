//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"kong/internal/agentproto"
)

func isolateCreationPolicyTest(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR",
		"ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL", "CLAUDE_CODE_MODEL_CATALOG",
		"KONG_CREATION_HELPERS_DIR",
	} {
		t.Setenv(key, "")
	}
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))
	t.Setenv("PATH", t.TempDir())
}

func newCreationPolicyService(t *testing.T, stateDir string, enabled func() bool) *Service {
	t.Helper()
	svc, err := New(Options{StateDir: stateDir, CreationModeEnabled: enabled})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := svc.Close(); err != nil {
			t.Errorf("close service: %v", err)
		}
	})
	return svc
}

func requireCreationPolicyDisabled(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, ErrCreationModeDisabled) {
		t.Fatalf("error = %v, want ErrCreationModeDisabled", err)
	}
	if err.Error() != "Enable Creation Mode in Settings to use this session." {
		t.Fatalf("error text = %q", err.Error())
	}
}

func TestCreationPolicyDefaultOffDoesNotSetUpWorkspace(t *testing.T) {
	isolateCreationPolicyTest(t)
	for _, test := range []struct {
		name    string
		enabled func() bool
	}{
		{name: "nil"},
		{name: "explicit_false", enabled: func() bool { return false }},
	} {
		t.Run(test.name, func(t *testing.T) {
			stateDir := t.TempDir()
			svc := newCreationPolicyService(t, stateDir, test.enabled)
			repoDir := filepath.Join(stateDir, "creation", "repo")
			before := svc.store.Snapshot()
			if len(before.Projects) != 0 || len(before.Sessions) != 0 {
				t.Fatalf("default-off service set up creation metadata: %+v", before)
			}
			for _, createNew := range []bool{false, true} {
				proj, sess, _, err := svc.EnsureCreationSession(agentproto.CreationProjectName, repoDir, "Creation", createNew)
				requireCreationPolicyDisabled(t, err)
				if proj.ID != "" || sess.ID != "" {
					t.Fatalf("disabled creation returned project %q, session %q", proj.ID, sess.ID)
				}
			}
			_, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{Role: agentproto.SessionRoleCreation})
			requireCreationPolicyDisabled(t, err)
			if after := svc.store.Snapshot(); !reflect.DeepEqual(before, after) {
				t.Fatalf("disabled creation changed metadata: before=%+v after=%+v", before, after)
			}
			if _, err := os.Stat(filepath.Join(stateDir, "creation")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("disabled creation set up workspace: %v", err)
			}
		})
	}
}

func TestCreationPolicyInstructionsFollowRoleAndProject(t *testing.T) {
	isolateCreationPolicyTest(t)
	var enabled atomic.Bool
	svc := newCreationPolicyService(t, t.TempDir(), enabled.Load)
	normalProject := agentproto.Project{ID: "normal", RootPath: t.TempDir()}
	creationProject := normalProject
	creationProject.Meta = map[string]string{agentproto.ProjectMetaSystemKey: agentproto.SessionRoleCreation}
	for _, test := range []struct {
		name string
		sess agentproto.Session
		proj agentproto.Project
		want bool
	}{
		{name: "normal", proj: normalProject},
		{name: "creation_role", sess: agentproto.Session{Lineage: agentproto.SessionLineage{Role: agentproto.SessionRoleCreation}}, proj: normalProject, want: true},
		{name: "creation_project", proj: creationProject, want: true},
		{name: "creation_child", sess: agentproto.Session{Lineage: agentproto.SessionLineage{Role: agentproto.SessionRoleWorker, ParentSessionID: "parent"}}, proj: creationProject, want: true},
		{name: "normal_child", sess: agentproto.Session{Lineage: agentproto.SessionLineage{Role: agentproto.SessionRoleWorker, ParentSessionID: "parent"}}, proj: normalProject},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, on := range []bool{false, true, false} {
				enabled.Store(on)
				err := svc.CheckCreationPolicy(test.sess, test.proj)
				if test.want && !on {
					requireCreationPolicyDisabled(t, err)
				} else if err != nil {
					t.Fatalf("enabled=%v: policy error: %v", on, err)
				}
				instructions := svc.CreationInstructions(test.sess, test.proj)
				if on && test.want {
					if !strings.Contains(instructions, test.proj.RootPath) || !strings.Contains(instructions, svc.stateDir) {
						t.Fatalf("missing creation workspace instructions: %q", instructions)
					}
				} else if instructions != "" {
					t.Fatalf("enabled=%v: unexpected creation instructions: %q", on, instructions)
				}
			}
		})
	}
}

func TestCreationPolicyDefaultOffRejectsLineageRoleOverride(t *testing.T) {
	isolateCreationPolicyTest(t)
	svc := newCreationPolicyService(t, t.TempDir(), nil)
	proj, _, _, err := svc.store.AddProject("Normal", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	before := svc.store.Snapshot()
	for _, role := range []string{"", agentproto.SessionRoleWorker} {
		sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
			ProjectID: proj.ID,
			Role:      role,
			Lineage:   &agentproto.SessionLineage{Role: agentproto.SessionRoleCreation},
		})
		requireCreationPolicyDisabled(t, err)
		if sess.ID != "" {
			t.Fatalf("role=%q: lineage override created session %q", role, sess.ID)
		}
		if after := svc.store.Snapshot(); !reflect.DeepEqual(before, after) {
			t.Fatalf("role=%q: lineage override changed metadata: %+v", role, after)
		}
	}
}

type creationPolicyDriver struct {
	fakeUnifiedDriver
	opens atomic.Int32
	work  atomic.Int32
}

func (d *creationPolicyDriver) OpenSession(ctx context.Context, cfg ProviderSessionConfig) (ProviderSession, error) {
	d.opens.Add(1)
	provider, err := d.fakeUnifiedDriver.OpenSession(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return &creationPolicyProvider{ProviderSession: provider, driver: d}, nil
}

type creationPolicyProvider struct {
	ProviderSession
	driver *creationPolicyDriver
}

func (s *creationPolicyProvider) StartTurn(context.Context, ProviderTurnRequest) (string, error) {
	s.driver.work.Add(1)
	return "policy-turn", nil
}

func (s *creationPolicyProvider) SteerTurn(context.Context, ProviderTurnRequest) (string, bool, error) {
	s.driver.work.Add(1)
	return "policy-turn", true, nil
}

func (s *creationPolicyProvider) ForkSession(context.Context, ProviderForkOptions) (string, error) {
	s.driver.work.Add(1)
	return "policy-fork", nil
}

func (s *creationPolicyProvider) Compact(context.Context) error {
	s.driver.work.Add(1)
	return nil
}

func TestCreationPolicyDisableBlocksExistingProviderWork(t *testing.T) {
	isolateCreationPolicyTest(t)
	for _, kind := range []string{"creation_role", "creation_project", "creation_child"} {
		t.Run(kind, func(t *testing.T) {
			var enabled atomic.Bool
			enabled.Store(true)
			svc := newCreationPolicyService(t, t.TempDir(), enabled.Load)
			var proj agentproto.Project
			var err error
			role := ""
			if kind == "creation_role" {
				proj, _, _, err = svc.store.AddProject("Normal", t.TempDir())
				role = agentproto.SessionRoleCreation
			} else {
				proj, _, err = svc.store.EnsureCreationProject(agentproto.CreationProjectName, t.TempDir())
			}
			if err != nil {
				t.Fatal(err)
			}
			sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Role: role, Engine: agentproto.EngineFake})
			if err != nil {
				t.Fatal(err)
			}
			if kind == "creation_child" {
				sess, err = svc.SpawnChildSession(context.Background(), SpawnChildSessionOptions{ParentSessionID: sess.ID, Profile: sess.UserSelection})
				if err != nil {
					t.Fatal(err)
				}
				if sess.IsCreation() || sess.Lineage.ParentSessionID == "" {
					t.Fatalf("expected non-creation-role child: %+v", sess.Lineage)
				}
			}
			driver := &creationPolicyDriver{fakeUnifiedDriver: fakeUnifiedDriver{driverName: agentproto.EngineFake}}
			svc.RegisterDriver(driver)
			input := providerDriverTurnInput{
				drv: driver, sess: sess, proj: proj, cwd: proj.RootPath,
				effProfile: sess.UserSelection, effRuntime: sess.RuntimeMode,
				decision: TransitionDecision{Kind: TransitionReuse},
			}
			managed, err := svc.acquireManagedProviderSession(context.Background(), input, agentproto.ProviderCapabilities{}, "", nil)
			if err != nil {
				t.Fatalf("enabled acquisition: %v", err)
			}
			svc.providers.providerMu.Lock()
			svc.providers.providerSessions[sess.ID] = managed
			svc.providers.providerMu.Unlock()
			sess, _, err = svc.store.UpdateSession(sess.ID, func(current *agentproto.Session) {
				current.BindProviderThread(driver.Name(), "", "", managed.ps.NativeThreadID(), current.UpdatedAt)
			})
			if err != nil {
				t.Fatal(err)
			}
			input.sess = sess
			enabled.Store(false)
			before := svc.store.Snapshot()
			for name, run := range creationPolicyBlockedOperations(svc, sess, proj, input, managed) {
				t.Run(name, func(t *testing.T) {
					requireCreationPolicyDisabled(t, run())
					if driver.opens.Load() != 1 || driver.work.Load() != 0 {
						t.Fatalf("disabled policy reached provider: opens=%d work=%d", driver.opens.Load(), driver.work.Load())
					}
					if after := svc.store.Snapshot(); !reflect.DeepEqual(before, after) {
						t.Fatalf("disabled operation mutated metadata: before=%+v after=%+v", before, after)
					}
					if queued := svc.QueuedTurns(sess.ID); len(queued) != 0 {
						t.Fatalf("disabled operation queued work: %+v", queued)
					}
				})
			}
			checkCreationPolicyPreservesQueuedWork(t, svc, sess, driver)
			enabled.Store(true)
			reused, err := svc.acquireManagedProviderSession(context.Background(), input, agentproto.ProviderCapabilities{}, "", managed)
			if err != nil || reused != managed || driver.opens.Load() != 1 {
				t.Fatalf("re-enable did not reuse provider binding: provider=%p want=%p opens=%d error=%v", reused, managed, driver.opens.Load(), err)
			}
		})
	}
}

func checkCreationPolicyPreservesQueuedWork(t *testing.T, svc *Service, sess agentproto.Session, driver *creationPolicyDriver) {
	t.Helper()
	queued := []agentproto.QueuedTurn{
		{ID: "policy-queued-first", Prompt: "Keep the first prompt", CreatedAtMs: 1},
		{ID: "policy-queued-second", Prompt: "Keep the second prompt", CreatedAtMs: 2},
	}
	meta := agentproto.TurnOptions{IsSchedulerTurn: true, FreshContext: true}
	svc.queue.queueMu.Lock()
	err := svc.replaceQueuedTurnsLocked(sess.ID, queued)
	if svc.queue.queuedMetaByID == nil {
		svc.queue.queuedMetaByID = make(map[string]agentproto.TurnOptions)
	}
	svc.queue.queuedMetaByID[queued[0].ID] = meta
	svc.queue.queueMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	before := svc.store.Snapshot()
	for name, run := range map[string]func(*testing.T){
		"enqueueSchedulerWakeTurn": func(t *testing.T) {
			requireCreationPolicyDisabled(t, svc.enqueueSchedulerWakeTurn(sess.ID, "blocked wake", meta))
		},
		"SteerQueuedTurn": func(t *testing.T) {
			_, err := svc.SteerQueuedTurn(context.Background(), sess.ID, queued[0].ID)
			requireCreationPolicyDisabled(t, err)
		},
		"drainNextQueuedTurn": func(t *testing.T) {
			svc.drainNextQueuedTurn(sess.ID)
		},
	} {
		t.Run(name, func(t *testing.T) {
			run(t)
			if got := svc.QueuedTurns(sess.ID); !reflect.DeepEqual(queued, got) {
				t.Fatalf("disabled operation changed queued prompts: got=%+v want=%+v", got, queued)
			}
			svc.queue.queueMu.Lock()
			gotMeta, hasMeta := svc.queue.queuedMetaByID[queued[0].ID]
			draining := svc.queue.drainingBySession[sess.ID]
			svc.queue.queueMu.Unlock()
			if !hasMeta || !reflect.DeepEqual(meta, gotMeta) || draining {
				t.Fatalf("disabled operation changed queue state: metadata=%+v present=%v draining=%v", gotMeta, hasMeta, draining)
			}
			if after := svc.store.Snapshot(); !reflect.DeepEqual(before, after) {
				t.Fatalf("disabled operation changed persisted queue: before=%+v after=%+v", before, after)
			}
			if driver.opens.Load() != 1 || driver.work.Load() != 0 {
				t.Fatalf("disabled queue reached provider: opens=%d work=%d", driver.opens.Load(), driver.work.Load())
			}
		})
	}
}

func creationPolicyBlockedOperations(svc *Service, sess agentproto.Session, proj agentproto.Project, input providerDriverTurnInput, managed *managedProviderSession) map[string]func() error {
	ctx := context.Background()
	return map[string]func() error{
		"EnsureCreationSession": func() error {
			_, _, _, err := svc.EnsureCreationSession(agentproto.CreationProjectName, proj.RootPath, "Creation", true)
			return err
		},
		"CreateSessionWithOptions": func() error {
			_, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{ProjectID: proj.ID, Role: sess.Lineage.Role})
			return err
		},
		"StartTurnWithOptions": func() error {
			_, _, err := svc.StartTurnWithOptions(ctx, sess.ID, "blocked", agentproto.TurnOptions{})
			return err
		},
		"EnqueueTurn": func() error {
			_, err := svc.EnqueueTurn(ctx, agentproto.StartTurnOptions{SessionID: sess.ID, Prompt: "blocked"})
			return err
		},
		"ForkSession": func() error {
			_, _, err := svc.ForkSession(ctx, agentproto.ForkSessionOptions{SessionID: sess.ID})
			return err
		},
		"CreateSideChat": func() error {
			_, _, err := svc.CreateSideChat(agentproto.CreateSideChatOptions{ParentSessionID: sess.ID})
			return err
		},
		"SpawnChildSession": func() error {
			_, err := svc.SpawnChildSession(ctx, SpawnChildSessionOptions{ParentSessionID: sess.ID})
			return err
		},
		"WakeSession": func() error { return svc.WakeSession(ctx, sess.ID, "blocked", nil, nil) },
		"SteerTurnDetailed": func() error {
			_, _, _, err := svc.SteerTurnDetailed(ctx, agentproto.StartTurnOptions{SessionID: sess.ID, Prompt: "blocked"})
			return err
		},
		"CompactSession": func() error { return svc.CompactSession(ctx, sess.ID) },
		"executeScheduledOrDirectTurnWithEpoch": func() error {
			_, _, err := svc.executeScheduledOrDirectTurnWithEpoch(ctx, sess.ID, "blocked", agentproto.TurnOptions{IsSchedulerTurn: true}, 0)
			return err
		},
		"acquireManagedProviderSession": func() error {
			_, err := svc.acquireManagedProviderSession(ctx, input, agentproto.ProviderCapabilities{}, "", managed)
			return err
		},
		"acquireManagedProviderSession_fresh": func() error {
			_, err := svc.acquireManagedProviderSession(ctx, input, agentproto.ProviderCapabilities{}, "", nil)
			return err
		},
	}
}

func TestCreationPolicyRestartDefaultOffRetainsHistory(t *testing.T) {
	isolateCreationPolicyTest(t)
	stateDir := t.TempDir()
	svc := newCreationPolicyService(t, stateDir, func() bool { return true })
	proj, sess, _, err := svc.EnsureCreationSession(agentproto.CreationProjectName, t.TempDir(), "Historical creation", false)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err = svc.store.UpdateSession(sess.ID, func(current *agentproto.Session) {
		current.UserSelection = agentproto.ExecutionProfile{Driver: agentproto.EngineFake}
		current.BindProviderThread(agentproto.EngineFake, "", "", "historical-thread", current.UpdatedAt)
	})
	if err != nil {
		t.Fatal(err)
	}
	history := PersistedSessionHistory{
		SessionID: sess.ID, ThreadID: "historical-thread",
		Turns: []agentproto.HydrateTurn{{TurnID: "historical-turn", Status: "completed", Items: []agentproto.TurnItem{
			{ID: "historical-user", Kind: "user", Text: "Keep this request", Status: "completed"},
			{ID: "historical-answer", Kind: "assistant", Text: "Keep this answer", Status: "completed"},
		}}},
	}
	svc.SaveLocalHistory(LocalHistoryNamespaceFake, sess.ID, history)
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := newCreationPolicyService(t, stateDir, nil)
	gotSession, gotProject, ok := restarted.FindSession(sess.ID)
	if !ok || gotProject.ID != proj.ID || !gotProject.IsCreation() || !gotSession.IsCreation() {
		t.Fatalf("historical creation session missing after restart: session=%+v project=%+v", gotSession, gotProject)
	}
	if !reflect.DeepEqual(sess.ProviderThreads, gotSession.ProviderThreads) {
		t.Fatalf("restart changed provider bindings: %+v", gotSession.ProviderThreads)
	}
	requireCreationPolicyDisabled(t, restarted.CheckCreationPolicy(gotSession, gotProject))
	if got := restarted.CreationInstructions(gotSession, gotProject); got != "" {
		t.Fatalf("default-off restart injected instructions: %q", got)
	}
	_, _, err = restarted.StartTurnWithOptions(context.Background(), sess.ID, "blocked", agentproto.TurnOptions{})
	requireCreationPolicyDisabled(t, err)
	gotHistory := restarted.LoadLocalHistory(LocalHistoryNamespaceFake, sess.ID)
	if !reflect.DeepEqual(history, gotHistory) {
		t.Fatalf("restart changed history: got=%+v want=%+v", gotHistory, history)
	}
	hydrated, err := restarted.HydrateSession(context.Background(), sess.ID)
	if err != nil {
		t.Fatalf("read historical session while disabled: %v", err)
	}
	if !reflect.DeepEqual(history.Turns, hydrated.Turns) {
		t.Fatalf("disabled history is not readable: got=%+v want=%+v", hydrated.Turns, history.Turns)
	}
}
