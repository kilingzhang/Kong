//go:build !ios && !android

package agentsvc_test

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/acp"
	"kong/internal/agentsvc/antigravity"
	"kong/internal/agentsvc/claude"
	"kong/internal/agentsvc/codex"
	"kong/internal/agentsvc/fake"
	"kong/internal/agentsvc/pi"
)

type complianceMockTransport struct {
	mu       sync.Mutex
	onSend   func(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error)
	notifyFn agentsvc.MockJSONRPCNotificationHandler
	reqFn    agentsvc.MockJSONRPCRequestHandler
}

func (m *complianceMockTransport) Send(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
	m.mu.Lock()
	h := m.onSend
	m.mu.Unlock()
	if h != nil {
		return h(ctx, req)
	}
	return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
}

func (m *complianceMockTransport) Notify(context.Context, agentsvc.MockJSONRPCNotification) error {
	return nil
}

func (m *complianceMockTransport) OnRequest(fn agentsvc.MockJSONRPCRequestHandler) {
	m.mu.Lock()
	m.reqFn = fn
	m.mu.Unlock()
}

func (m *complianceMockTransport) OnNotify(fn agentsvc.MockJSONRPCNotificationHandler) {
	m.mu.Lock()
	m.notifyFn = fn
	m.mu.Unlock()
}

func (m *complianceMockTransport) Close() error { return nil }

func TestAdapterCompliance(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	workDir := filepath.Join(tmp, "repo")

	tr := &complianceMockTransport{
		onSend: func(_ context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, error) {
			switch req.Method {
			case "model/list":
				b, _ := json.Marshal(map[string]any{
					"data": []any{
						map[string]any{
							"id":                     "gpt-5.4",
							"model":                  "gpt-5.4",
							"displayName":            "GPT-5.4",
							"description":            "Coding model",
							"hidden":                 false,
							"isDefault":              true,
							"defaultReasoningEffort": "medium",
							"supportedReasoningEfforts": []any{
								map[string]any{"reasoningEffort": "medium", "description": "Medium"},
							},
						},
					},
				})
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
			case "skills/list":
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{"data":[]}`)}, nil
			case "thread/start":
				b, _ := json.Marshal(map[string]any{
					"approvalPolicy":    "on-request",
					"approvalsReviewer": "user",
					"cwd":               workDir,
					"model":             "gpt-5.4",
					"modelProvider":     "openai",
					"sandbox":           map[string]any{"type": "workspaceWrite"},
					"thread": map[string]any{
						"id": "thr-comp-1", "cwd": workDir, "modelProvider": "openai", "cliVersion": "1.0.0",
						"createdAt": 1700000000, "updatedAt": 1700000000, "preview": "", "source": "exec",
						"status": map[string]any{"type": "idle"}, "turns": []any{}, "ephemeral": false,
					},
				})
				return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, nil
			}
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: json.RawMessage(`{}`)}, nil
		},
	}

	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "/usr/local/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatalf("agentsvc.New: %v", err)
	}
	defer svc.Close()

	drivers := []struct {
		name              string
		wantSessionDriver string
		drv               agentsvc.ProviderDriver
		instanceID        string
		wantModels        bool
		canOpenOffline    bool
		wantSteerCap      bool
		wantModelSwitch   bool
		wantDevInstr      bool
	}{
		{
			name:              agentproto.DriverCodex,
			wantSessionDriver: agentproto.DriverCodex,
			drv:               codex.NewDriver(codex.Options{Service: svc}),
			instanceID:        "codex:default",
			wantModels:        true,
			canOpenOffline:    true,
			wantSteerCap:      true,
			wantModelSwitch:   true,
			wantDevInstr:      true,
		},
		{
			name:              agentproto.DriverFake,
			wantSessionDriver: agentproto.DriverFake,
			drv:               fake.NewDemoDriver(svc, tmp, 5*time.Millisecond),
			instanceID:        "fake:default",
			wantModels:        true,
			canOpenOffline:    true,
			wantSteerCap:      true,
			wantModelSwitch:   true,
		},
		{
			name:              agentproto.DriverClaude,
			wantSessionDriver: agentproto.DriverClaude,
			drv:               claude.NewDriver(claude.Options{Service: svc, ExecutablePath: filepath.Join(tmp, "missing-claude"), ModelCatalog: []agentproto.ModelOption{{ID: "claude-opus-4-6", Model: "claude-opus-4-6", DisplayName: "Claude Opus 4.6"}}}),
			instanceID:        "claude:default",
			wantModels:        true,
			wantSteerCap:      true,
			wantModelSwitch:   true,
		},
		{
			name:              agentproto.DriverACP,
			wantSessionDriver: agentproto.DriverACP,
			drv: acp.NewDriver(acp.Options{Service: svc, Backends: map[string]acp.BackendConfig{acp.BackendPi: {ExecutablePath: filepath.Join(tmp, "missing-pi")}}, ModelCatalogProvider: func(_ context.Context, _ string) ([]agentproto.ModelOption, error) {
				return []agentproto.ModelOption{{ID: "pi-1", Model: "pi-1"}}, nil
			}}),
			instanceID:      "acp:pi",
			wantModels:      true,
			wantModelSwitch: true,
		},
		{
			name:              agentsvc.DriverAntigravity,
			wantSessionDriver: agentproto.DriverACP,
			drv:               antigravity.NewDriver(antigravity.Options{Service: svc}),
			instanceID:        "acp:antigravity",
			canOpenOffline:    true,
			wantModelSwitch:   true,
		},
		{
			name:              agentproto.DriverPi,
			wantSessionDriver: agentproto.DriverPi,
			drv: pi.NewDriver(pi.Options{Service: svc, ExecutablePath: filepath.Join(tmp, "missing-pi"), ModelCatalogProvider: func(_ context.Context, _ string) ([]agentproto.ModelOption, error) {
				return []agentproto.ModelOption{{ID: "pi-default", Model: "pi-default"}}, nil
			}}),
			instanceID:      "pi:default",
			wantModels:      true,
			wantModelSwitch: true,
		},
	}

	for _, tc := range drivers {
		t.Run(tc.name, func(t *testing.T) {
			if tc.drv.Name() != tc.name {
				t.Fatalf("Name() = %q, want %q", tc.drv.Name(), tc.name)
			}
			caps := agentsvc.CapabilitiesForDriver(tc.drv)
			if caps.SupportsNonDestructiveSteer != tc.wantSteerCap ||
				caps.SupportsInSessionModelSwitch != tc.wantModelSwitch ||
				caps.SupportsDeveloperInstructions != tc.wantDevInstr {
				t.Fatalf("unexpected Capabilities() for %s: %+v", tc.name, caps)
			}
			models, mErr := tc.drv.ListModels(ctx, tc.instanceID)
			if tc.wantModels && (mErr != nil || len(models) == 0) {
				t.Fatalf("ListModels(%s) = (%+v, %v), want non-empty models", tc.name, models, mErr)
			}
			ps, oErr := tc.drv.OpenSession(ctx, agentsvc.ProviderSessionConfig{
				SessionID:          "sess-comp-" + tc.name,
				ProviderInstanceID: tc.instanceID,
				Cwd:                workDir,
				RuntimeMode:        agentproto.RuntimeModeWorkspaceWrite,
			})
			if tc.canOpenOffline {
				if oErr != nil || ps == nil {
					t.Fatalf("OpenSession(%s) failed: ps=%v err=%v", tc.name, ps, oErr)
				}
				if ps.Driver() != tc.wantSessionDriver || !ps.Alive() {
					t.Fatalf("unexpected ProviderSession state for %s: driver=%q alive=%v", tc.name, ps.Driver(), ps.Alive())
				}
				if cErr := ps.Close(); cErr != nil {
					t.Fatalf("ps.Close(%s): %v", tc.name, cErr)
				}
			} else if oErr == nil {
				_ = ps.Close()
				t.Fatalf("expected OpenSession(%s) against nonexistent binary to return an error", tc.name)
			}
			if cErr := tc.drv.Close(); cErr != nil {
				t.Fatalf("drv.Close(%s): %v", tc.name, cErr)
			}
		})
	}
}

type complianceEventRecorder struct {
	mu          sync.Mutex
	events      []agentproto.SessionEvent
	steps       []agentsvc.StepEvent
	thoughtCh   chan struct{}
	thoughtOnce sync.Once
	turnDoneCh  chan agentproto.SessionEvent
}

func newComplianceRecorder() *complianceEventRecorder {
	return &complianceEventRecorder{
		thoughtCh:  make(chan struct{}, 1),
		turnDoneCh: make(chan agentproto.SessionEvent, 8),
	}
}

func (r *complianceEventRecorder) onEvent(ev agentproto.SessionEvent) {
	r.mu.Lock()
	r.events = append(r.events, ev)
	r.mu.Unlock()

	isThought := ev.Type == "reasoning_text_delta" || ev.Type == "reasoning_summary_delta" ||
		(ev.Item != nil && ev.Item.Kind == "thought")
	if isThought {
		r.thoughtOnce.Do(func() { close(r.thoughtCh) })
	}
	if ev.Type == "turn_completed" {
		r.turnDoneCh <- ev
	}
}

func (r *complianceEventRecorder) onStep(st agentsvc.StepEvent) {
	r.mu.Lock()
	r.steps = append(r.steps, st)
	r.mu.Unlock()
}

func (r *complianceEventRecorder) snapshot() ([]agentproto.SessionEvent, []agentsvc.StepEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]agentproto.SessionEvent(nil), r.events...), append([]agentsvc.StepEvent(nil), r.steps...)
}

func waitForSignal(t *testing.T, ch <-chan struct{}, label string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", label)
	}
}

func waitForTurnCompleted(t *testing.T, ch <-chan agentproto.SessionEvent, skipInterrupted bool) agentproto.SessionEvent {
	t.Helper()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case ev := <-ch:
			if skipInterrupted && ev.Status == "interrupted" {
				continue
			}
			return ev
		case <-timer.C:
			t.Fatalf("timed out waiting for turn_completed")
			return agentproto.SessionEvent{}
		}
	}
}

type complianceDriverFixture struct {
	name             string
	openScenarioSess func(t *testing.T, rec *complianceEventRecorder) (agentsvc.ProviderSession, string, func())
}

func openComplianceDriverFixtures(t *testing.T, workDir string) []complianceDriverFixture {
	t.Helper()
	return []complianceDriverFixture{
		{
			name: agentproto.DriverFake,
			openScenarioSess: func(t *testing.T, rec *complianceEventRecorder) (agentsvc.ProviderSession, string, func()) {
				drv := fake.NewDriverWithOptions(fake.Options{ComplianceMode: true})
				sessID := "sess-comp-fake"
				ps, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
					SessionID:          sessID,
					ProviderInstanceID: "fake:default",
					Cwd:                workDir,
					RuntimeMode:        agentproto.RuntimeModeWorkspaceWrite,
					OnEvent:            rec.onEvent,
					OnStep:             rec.onStep,
				})
				if err != nil {
					t.Fatalf("fake OpenSession: %v", err)
				}
				return ps, sessID, func() { _ = ps.Close(); _ = drv.Close() }
			},
		},
		{
			name: agentproto.DriverCodex,
			openScenarioSess: func(t *testing.T, rec *complianceEventRecorder) (agentsvc.ProviderSession, string, func()) {
				peer := newComplianceCodexPeer()
				svc, err := agentsvc.New(agentsvc.Options{
					StateDir: filepath.Join(t.TempDir(), "state"),
					CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
						return peer, "/usr/local/bin/codex", nil
					},
				})
				if err != nil {
					t.Fatalf("agentsvc.New for codex compliance: %v", err)
				}
				drv := codex.NewDriver(codex.Options{Service: svc})
				svc.RegisterDriver(drv)
				proj, _, err := svc.AddProject("comp-repo", workDir)
				if err != nil {
					t.Fatalf("AddProject: %v", err)
				}
				sess, _, err := svc.CreateSession(proj.ID, "Codex Compliance", "", "")
				if err != nil {
					t.Fatalf("CreateSession: %v", err)
				}
				ps, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
					SessionID:          sess.ID,
					ProviderInstanceID: "codex:default",
					Cwd:                workDir,
					RuntimeMode:        agentproto.RuntimeModeWorkspaceWrite,
					OnEvent:            rec.onEvent,
					OnStep:             rec.onStep,
				})
				if err != nil {
					t.Fatalf("codex OpenSession: %v", err)
				}
				return ps, sess.ID, func() { _ = ps.Close(); _ = drv.Close(); _ = svc.Close() }
			},
		},
		{
			name: agentproto.DriverClaude,
			openScenarioSess: func(t *testing.T, rec *complianceEventRecorder) (agentsvc.ProviderSession, string, func()) {
				drv := claude.NewDriver(claude.Options{
					ExecutablePath:   "/usr/local/bin/claude",
					DefaultConfigDir: t.TempDir(),
					BaseEnv:          []string{"PATH=/usr/bin:/bin"},
					StdioFactory:     complianceClaudePipeFactory(),
					BootTimeout:      5 * time.Second,
					InterruptGrace:   2 * time.Second,
					ModelCatalog: []agentproto.ModelOption{
						{ID: "claude-sonnet-4-6", Model: "claude-sonnet-4-6", DisplayName: "Claude Sonnet 4.6"},
					},
				})
				sessID := "sess-comp-claude"
				ps, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
					SessionID:          sessID,
					ProviderInstanceID: "claude:default",
					Cwd:                workDir,
					RuntimeMode:        agentproto.RuntimeModeWorkspaceWrite,
					Profile:            agentproto.ExecutionProfile{Model: "claude-sonnet-4-6"},
					OnEvent:            rec.onEvent,
					OnStep:             rec.onStep,
				})
				if err != nil {
					t.Fatalf("claude OpenSession: %v", err)
				}
				return ps, sessID, func() { _ = ps.Close(); _ = drv.Close() }
			},
		},
		{
			name: agentproto.DriverACP,
			openScenarioSess: func(t *testing.T, rec *complianceEventRecorder) (agentsvc.ProviderSession, string, func()) {
				drv := acp.NewDriver(acp.Options{
					KongExecutable: "/usr/local/bin/kong",
					StdioFactory:   complianceACPPipeFactory(),
				})
				sessID := "sess-comp-acp"
				ps, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
					SessionID:          sessID,
					ProviderInstanceID: "acp:pi",
					Cwd:                workDir,
					RuntimeMode:        agentproto.RuntimeModeWorkspaceWrite,
					OnEvent:            rec.onEvent,
					OnStep:             rec.onStep,
				})
				if err != nil {
					t.Fatalf("acp OpenSession: %v", err)
				}
				return ps, sessID, func() { _ = ps.Close(); _ = drv.Close() }
			},
		},
		{
			name: agentproto.DriverPi,
			openScenarioSess: func(t *testing.T, rec *complianceEventRecorder) (agentsvc.ProviderSession, string, func()) {
				drv := pi.NewDriver(pi.Options{
					ExecutablePath: "/usr/local/bin/pi",
					StdioFactory:   compliancePiPipeFactory(),
				})
				sessID := "sess-comp-pi"
				ps, err := drv.OpenSession(context.Background(), agentsvc.ProviderSessionConfig{
					SessionID:          sessID,
					ProviderInstanceID: "pi:default",
					Cwd:                workDir,
					RuntimeMode:        agentproto.RuntimeModeWorkspaceWrite,
					OnEvent:            rec.onEvent,
					OnStep:             rec.onStep,
				})
				if err != nil {
					t.Fatalf("pi OpenSession: %v", err)
				}
				return ps, sessID, func() { _ = ps.Close(); _ = drv.Close() }
			},
		},
	}
}

func TestAdapterComplianceStreamingSemantics(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	workDir := t.TempDir()

	for _, fx := range openComplianceDriverFixtures(t, workDir) {
		t.Run(fx.name, func(t *testing.T) {
			t.Run("ChronologicalThoughtToolInterleaving", func(t *testing.T) {
				rec := newComplianceRecorder()
				ps, sessID, cleanup := fx.openScenarioSess(t, rec)
				defer cleanup()

				if _, err := ps.StartTurn(ctx, agentsvc.ProviderTurnRequest{
					SessionID: sessID,
					Prompt:    "compliance:interleave",
				}); err != nil {
					t.Fatalf("StartTurn: %v", err)
				}
				done := waitForTurnCompleted(t, rec.turnDoneCh, false)
				if done.Status != "completed" {
					t.Fatalf("turn_completed.Status = %q, want completed (err=%q)", done.Status, done.Error)
				}

				events, _ := rec.snapshot()
				var (
					turnStartIdx   = -1
					turnDoneIdx    = -1
					cmdStartIdx    = -1
					cmdDoneIdx     = -1
					firstThought   = -1
					secondThought  = -1
					assistantStart = -1
					cmdItem        *agentproto.TurnItem
					assistantText  strings.Builder
				)
				for i, ev := range events {
					switch ev.Type {
					case "turn_started":
						if turnStartIdx == -1 {
							turnStartIdx = i
						}
					case "turn_completed":
						turnDoneIdx = i
					case "reasoning_text_delta", "reasoning_summary_delta":
						if firstThought == -1 {
							firstThought = i
						} else if cmdDoneIdx != -1 && secondThought == -1 {
							secondThought = i
						}
					case "agent_delta":
						if assistantStart == -1 {
							assistantStart = i
						}
						assistantText.WriteString(ev.Delta)
					case "item_started", "item_completed":
						if ev.Item == nil {
							continue
						}
						switch ev.Item.Kind {
						case "thought":
							if firstThought == -1 {
								firstThought = i
							} else if cmdDoneIdx != -1 && secondThought == -1 {
								secondThought = i
							}
							if ev.Type == "item_completed" {
								if strings.TrimSpace(ev.Item.Text) != "" {
									t.Fatalf("completed thought item for %s must not populate Text (use ThoughtText/ThoughtSummary): %+v", fx.name, ev.Item)
								}
								if strings.TrimSpace(ev.Item.ThoughtText) == "" && strings.TrimSpace(ev.Item.ThoughtSummary) == "" {
									t.Fatalf("completed thought item for %s must populate ThoughtText or ThoughtSummary: %+v", fx.name, ev.Item)
								}
							}
						case "command":
							if ev.Type == "item_started" && cmdStartIdx == -1 {
								cmdStartIdx = i
							}
							if ev.Type == "item_completed" {
								cmdDoneIdx = i
								cp := *ev.Item
								cmdItem = &cp
							}
						case "assistant":
							if assistantStart == -1 {
								assistantStart = i
							}
							if ev.Type == "item_completed" && strings.TrimSpace(ev.Item.Text) != "" {
								assistantText.Reset()
								assistantText.WriteString(ev.Item.Text)
							}
						default:
							t.Fatalf("unexpected TurnItem kind %q in single-tool turn (expected only thought/command/assistant, no group wrappers)", ev.Item.Kind)
						}
					}
				}
				if turnStartIdx != 0 || firstThought < 0 || cmdStartIdx < 0 || cmdDoneIdx < 0 || secondThought < 0 || assistantStart < 0 || turnDoneIdx < 0 {
					t.Fatalf("missing timeline milestones for %s: turnStart=%d th1=%d cmdStart=%d cmdDone=%d th2=%d asst=%d turnDone=%d",
						fx.name, turnStartIdx, firstThought, cmdStartIdx, cmdDoneIdx, secondThought, assistantStart, turnDoneIdx)
				}
				if !(turnStartIdx < firstThought && firstThought < cmdStartIdx && cmdStartIdx < cmdDoneIdx && cmdDoneIdx < secondThought && secondThought < assistantStart && assistantStart < turnDoneIdx) {
					t.Fatalf("chronological interleaving violated for %s: turnStart=%d th1=%d cmdStart=%d cmdDone=%d th2=%d asst=%d turnDone=%d",
						fx.name, turnStartIdx, firstThought, cmdStartIdx, cmdDoneIdx, secondThought, assistantStart, turnDoneIdx)
				}
				if cmdItem == nil || !strings.Contains(cmdItem.Output, "README.md") || cmdItem.ExitCode == nil || *cmdItem.ExitCode != 0 {
					t.Fatalf("unexpected completed command item for %s: %+v", fx.name, cmdItem)
				}
				if !strings.Contains(assistantText.String(), "Found README.md.") {
					t.Fatalf("assistant text = %q, want substring %q", assistantText.String(), "Found README.md.")
				}
			})

			t.Run("TurnInterrupt", func(t *testing.T) {
				rec := newComplianceRecorder()
				ps, sessID, cleanup := fx.openScenarioSess(t, rec)
				defer cleanup()

				turnID, err := ps.StartTurn(ctx, agentsvc.ProviderTurnRequest{
					SessionID: sessID,
					Prompt:    "compliance:interrupt",
				})
				if err != nil {
					t.Fatalf("StartTurn: %v", err)
				}
				waitForSignal(t, rec.thoughtCh, fx.name+" initial thought before interrupt")
				if err := ps.InterruptTurn(ctx, turnID); err != nil {
					t.Fatalf("InterruptTurn: %v", err)
				}
				done := waitForTurnCompleted(t, rec.turnDoneCh, false)
				if done.Status != "interrupted" {
					t.Fatalf("turn_completed.Status = %q, want interrupted", done.Status)
				}
			})

			t.Run("TurnSteer", func(t *testing.T) {
				rec := newComplianceRecorder()
				ps, sessID, cleanup := fx.openScenarioSess(t, rec)
				defer cleanup()

				turnID, err := ps.StartTurn(ctx, agentsvc.ProviderTurnRequest{
					SessionID: sessID,
					Prompt:    "compliance:steer",
				})
				if err != nil {
					t.Fatalf("StartTurn: %v", err)
				}
				waitForSignal(t, rec.thoughtCh, fx.name+" initial thought before steer")
				if _, _, err := ps.SteerTurn(ctx, agentsvc.ProviderTurnRequest{
					SessionID:  sessID,
					TurnIDHint: turnID,
					Prompt:     "focus on main.go",
				}); err != nil {
					t.Fatalf("SteerTurn: %v", err)
				}
				done := waitForTurnCompleted(t, rec.turnDoneCh, fx.name == agentproto.DriverACP)
				if done.Status != "completed" {
					t.Fatalf("steered turn_completed.Status = %q, want completed (err=%q)", done.Status, done.Error)
				}
				events, _ := rec.snapshot()
				var assistantText strings.Builder
				for _, ev := range events {
					if ev.Type == "agent_delta" {
						assistantText.WriteString(ev.Delta)
					} else if ev.Type == "item_completed" && ev.Item != nil && ev.Item.Kind == "assistant" && strings.TrimSpace(ev.Item.Text) != "" {
						assistantText.Reset()
						assistantText.WriteString(ev.Item.Text)
					}
				}
				if !strings.Contains(assistantText.String(), "Steered: focus on main.go") {
					t.Fatalf("steered assistant text = %q, want substring %q", assistantText.String(), "Steered: focus on main.go")
				}
			})

			t.Run("TurnErrorState", func(t *testing.T) {
				rec := newComplianceRecorder()
				ps, sessID, cleanup := fx.openScenarioSess(t, rec)
				defer cleanup()

				if _, err := ps.StartTurn(ctx, agentsvc.ProviderTurnRequest{
					SessionID: sessID,
					Prompt:    "compliance:error",
				}); err != nil {
					t.Fatalf("StartTurn: %v", err)
				}
				done := waitForTurnCompleted(t, rec.turnDoneCh, false)
				if done.Status != "failed" || strings.TrimSpace(done.Error) == "" {
					t.Fatalf("turn_completed = %+v, want Status=failed with non-empty Error", done)
				}
			})
		})
	}
}
