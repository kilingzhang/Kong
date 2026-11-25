//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeUnifiedDriver struct {
	driverName string
	mu         sync.Mutex
	turnSeq    int
	lastReq    ProviderTurnRequest
}

func (d *fakeUnifiedDriver) Name() string { return d.driverName }

func (d *fakeUnifiedDriver) OpenSession(_ context.Context, cfg ProviderSessionConfig) (ProviderSession, error) {
	return &fakeUnifiedSession{
		driver:  d,
		cfg:     cfg,
		thread:  firstNonEmptyString(cfg.ResumeNativeThreadID, d.driverName+"-thread-1"),
		alive:   true,
		onEvent: cfg.OnEvent,
	}, nil
}

func (d *fakeUnifiedDriver) ListModels(context.Context, string) ([]ModelOption, error) {
	return nil, ErrUnsupportedCapability
}

func (d *fakeUnifiedDriver) ListSkills(context.Context, string) ([]SkillMeta, error) {
	return nil, ErrUnsupportedCapability
}

func (d *fakeUnifiedDriver) Close() error { return nil }

type fakeUnifiedSession struct {
	driver  *fakeUnifiedDriver
	cfg     ProviderSessionConfig
	thread  string
	alive   bool
	onEvent func(SessionEvent)
}

func (s *fakeUnifiedSession) Driver() string             { return s.driver.driverName }
func (s *fakeUnifiedSession) ProviderInstanceID() string { return s.cfg.ProviderInstanceID }
func (s *fakeUnifiedSession) ServerID() string           { return s.cfg.ServerID }
func (s *fakeUnifiedSession) NativeThreadID() string     { return s.thread }
func (s *fakeUnifiedSession) Cwd() string                { return s.cfg.Cwd }
func (s *fakeUnifiedSession) CurrentModel() string       { return s.cfg.Profile.Model }
func (s *fakeUnifiedSession) CurrentEffort() string      { return s.cfg.Profile.Effort }
func (s *fakeUnifiedSession) RuntimeMode() string        { return s.cfg.RuntimeMode }
func (s *fakeUnifiedSession) Alive() bool                { return s.alive }
func (s *fakeUnifiedSession) AttachMCP(context.Context, string, string) error {
	return nil
}
func (s *fakeUnifiedSession) SwitchModelInSession(context.Context, string, string, string) error {
	return nil
}
func (s *fakeUnifiedSession) InterruptTurn(context.Context, string) error { return nil }
func (s *fakeUnifiedSession) ForkSession(context.Context, ProviderForkOptions) (string, error) {
	return "", ErrUnsupportedCapability
}
func (s *fakeUnifiedSession) Close() error {
	s.alive = false
	return nil
}

func (s *fakeUnifiedSession) StartTurn(_ context.Context, req ProviderTurnRequest) (string, error) {
	s.driver.mu.Lock()
	s.driver.turnSeq++
	turnID := s.driver.driverName + "-turn-" + string(rune('0'+s.driver.turnSeq))
	s.driver.lastReq = req
	s.driver.mu.Unlock()

	if s.onEvent != nil {
		s.onEvent(SessionEvent{
			Type:      "turn_started",
			SessionID: s.cfg.SessionID,
			ThreadID:  s.thread,
			TurnID:    turnID,
			Status:    "running",
		})
		go func() {
			time.Sleep(15 * time.Millisecond)
			reply := TurnItem{
				ID:     turnID + "-assistant",
				Kind:   "assistant",
				Text:   "Reviewed the attached image and report.",
				Status: "completed",
			}
			s.onEvent(SessionEvent{
				Type:      "item_completed",
				SessionID: s.cfg.SessionID,
				ThreadID:  s.thread,
				TurnID:    turnID,
				ItemID:    reply.ID,
				Text:      reply.Text,
				Item:      &reply,
			})
			s.onEvent(SessionEvent{
				Type:      "turn_completed",
				SessionID: s.cfg.SessionID,
				ThreadID:  s.thread,
				TurnID:    turnID,
				Status:    "completed",
			})
		}()
	}
	return turnID, nil
}

func (s *fakeUnifiedSession) SteerTurn(_ context.Context, req ProviderTurnRequest) (string, bool, error) {
	return req.TurnIDHint, true, nil
}

func waitForSessionIdle(t *testing.T, svc *Service, sessionID string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if sess, _, ok := svc.store.FindSession(sessionID); ok && sess.Status != "running" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for session %s to become idle", sessionID)
}

func TestUnifiedProviderHistoryPersistsMediaAndAdaptsCrossCuttingFeatures(t *testing.T) {
	for _, k := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(k, "")
	}

	cases := []struct {
		name       string
		engine     string
		driverName string
		instanceID string
		model      string
	}{
		{
			name:       "claude",
			engine:     EngineClaude,
			driverName: DriverClaude,
			instanceID: "claude:default",
			model:      "claude-opus-4-6",
		},
		{
			name:       "generic_acp_opencode",
			engine:     EngineOpenCode,
			driverName: DriverACP,
			instanceID: "acp:opencode",
			model:      "opencode-default",
		},
		{
			name:       "pi",
			engine:     EnginePi,
			driverName: DriverPi,
			instanceID: "pi:default",
			model:      "pi-default",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stateDir := t.TempDir()
			projDir := t.TempDir()
			imgPath := filepath.Join(projDir, "layout-bug.png")
			if err := os.WriteFile(imgPath, []byte("\x89PNG\r\n\x1a\nfake"), 0o644); err != nil {
				t.Fatal(err)
			}
			docPath := filepath.Join(projDir, "spec.pdf")
			if err := os.WriteFile(docPath, []byte("%PDF-1.4\n"), 0o644); err != nil {
				t.Fatal(err)
			}

			svc, err := New(Options{StateDir: stateDir})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			drv := &fakeUnifiedDriver{driverName: tc.driverName}
			svc.RegisterDriver(drv)

			proj, _, err := svc.AddProject("Demo", projDir)
			if err != nil {
				t.Fatalf("AddProject: %v", err)
			}
			sess, _, err := svc.CreateSessionWithOptions(CreateSessionOptions{
				ProjectID: proj.ID,
				Engine:    tc.engine,
				Model:     tc.model,
				UserSelection: &ExecutionProfile{
					Driver:             tc.driverName,
					ProviderInstanceID: tc.instanceID,
					Model:              tc.model,
				},
			})
			if err != nil {
				t.Fatalf("CreateSessionWithOptions: %v", err)
			}

			_, turn1, err := svc.StartTurnWithOptions(context.Background(), sess.ID, "Please fix this layout mismatch", TurnOptions{
				Engine: tc.engine,
				Model:  tc.model,
				Media: []MediaInput{
					{Kind: MediaKindLocalImage, Path: imgPath, Name: "layout-bug.png"},
					{Kind: MediaKindFile, Path: docPath, Name: "spec.pdf"},
				},
				Mentions: []MentionInput{{Name: "main.go", Path: filepath.Join(projDir, "main.go")}},
			})
			if err != nil {
				t.Fatalf("StartTurnWithOptions turn1: %v", err)
			}
			waitForSessionIdle(t, svc, sess.ID)

			_, turn2, err := svc.StartTurnWithOptions(context.Background(), sess.ID, "Follow up question", TurnOptions{
				Engine: tc.engine,
				Model:  tc.model,
			})
			if err != nil {
				t.Fatalf("StartTurnWithOptions turn2: %v", err)
			}
			waitForSessionIdle(t, svc, sess.ID)
			if err := svc.Close(); err != nil {
				t.Fatalf("svc.Close: %v", err)
			}

			// Restart Service against the same isolated StateDir (no live provider session, no native JSONL).
			restarted, err := New(Options{StateDir: stateDir})
			if err != nil {
				t.Fatalf("New restarted: %v", err)
			}
			defer restarted.Close()

			res, err := restarted.HydrateSession(context.Background(), sess.ID)
			if err != nil {
				t.Fatalf("HydrateSession after restart: %v", err)
			}
			if len(res.Turns) != 2 {
				t.Fatalf("expected 2 persisted turns after restart, got %d (%+v)", len(res.Turns), res.Turns)
			}
			if res.Turns[0].TurnID != turn1 || res.Turns[1].TurnID != turn2 {
				t.Fatalf("unexpected turn IDs: got [%s, %s], want [%s, %s]", res.Turns[0].TurnID, res.Turns[1].TurnID, turn1, turn2)
			}
			if len(res.Turns[0].Items) < 2 {
				t.Fatalf("expected user + assistant items in turn 1, got %+v", res.Turns[0].Items)
			}
			userItem := res.Turns[0].Items[0]
			if userItem.Kind != "user" {
				t.Fatalf("first item kind = %q, want user", userItem.Kind)
			}
			if userItem.Text != "Please fix this layout mismatch" {
				t.Fatalf("user text = %q", userItem.Text)
			}
			if len(userItem.Media) != 2 || userItem.Media[0].Kind != MediaKindLocalImage || userItem.Media[0].Path != imgPath {
				t.Fatalf("user media not preserved after restart: %+v", userItem.Media)
			}
			if len(userItem.Attachments) != 2 {
				t.Fatalf("user attachments not preserved after restart: %+v", userItem.Attachments)
			}
			if len(userItem.Mentions) != 1 || userItem.Mentions[0].Name != "main.go" {
				t.Fatalf("user mentions not preserved after restart: %+v", userItem.Mentions)
			}
			if res.Turns[0].Items[1].Kind != "assistant" || !strings.Contains(res.Turns[0].Items[1].Text, "Reviewed") {
				t.Fatalf("assistant reply missing after restart: %+v", res.Turns[0].Items)
			}

			// 1. FirstUserMessages must work for Claude, ACP, and Pi without falling back to Codex.
			firstMsgs := restarted.FirstUserMessages(context.Background(), []string{sess.ID})
			preview := firstMsgs.Items[sess.ID]
			if preview == nil {
				t.Fatalf("FirstUserMessages returned nil for %s", tc.name)
			}
			if preview.Text != "Please fix this layout mismatch" {
				t.Fatalf("FirstUserMessages text = %q", preview.Text)
			}
			if len(preview.Media) == 0 || preview.Media[0].Path != imgPath {
				t.Fatalf("FirstUserMessages media = %+v, want %q", preview.Media, imgPath)
			}

			// 2. LoadOlderTurns must return turn1 before turn2.
			older, err := restarted.LoadOlderTurns(context.Background(), sess.ID, turn2, olderTurnsBudgetBytes)
			if err != nil {
				t.Fatalf("LoadOlderTurns: %v", err)
			}
			if len(older.Turns) != 1 || older.Turns[0].TurnID != turn1 {
				t.Fatalf("LoadOlderTurns got %+v, want [%s]", older.Turns, turn1)
			}

			// 3. loadSingleHydratedTurn must resolve turn1 without hitting Codex.
			reloadedSess, reloadedProj, ok := restarted.store.FindSession(sess.ID)
			if !ok {
				t.Fatalf("FindSession failed")
			}
			single, found, err := restarted.loadSingleHydratedTurn(context.Background(), reloadedSess, reloadedProj, turn1, "", maxHydrateItemTextBytes, maxItemOutputBytes)
			if err != nil || !found || single.TurnID != turn1 {
				t.Fatalf("loadSingleHydratedTurn failed: found=%v err=%v turn=%+v", found, err, single)
			}

			// 4. RegenerateSessionTitle must succeed for generic ACP/Pi (and Claude fallback) instead of failing with Codex error.
			if tc.engine != EngineClaude {
				titled, _, err := restarted.RegenerateSessionTitle(context.Background(), sess.ID)
				if err != nil {
					t.Fatalf("RegenerateSessionTitle: %v", err)
				}
				if strings.TrimSpace(titled.Title) == "" {
					t.Fatalf("expected non-empty derived title for %s", tc.name)
				}
			}
		})
	}
}

func TestClaudeImportedHistoryPreservedWhenNewKongTurnCompletes(t *testing.T) {
	for _, k := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(k, "")
	}
	stateDir := t.TempDir()
	claudeCfgDir := t.TempDir()
	projDir := t.TempDir()
	nativeID := "11111111-2222-4333-8444-555555555555"

	projSlug := filepath.Join(claudeCfgDir, "projects", "-imported")
	if err := os.MkdirAll(projSlug, 0o755); err != nil {
		t.Fatal(err)
	}
	jsonl := strings.Join([]string{
		`{"type":"user","uuid":"u1","sessionId":"` + nativeID + `","cwd":"` + filepath.ToSlash(projDir) + `","message":{"role":"user","content":"Imported turn 1"}}`,
		`{"type":"assistant","uuid":"a1","sessionId":"` + nativeID + `","message":{"role":"assistant","content":[{"type":"text","text":"Imported answer 1"}]}}`,
		`{"type":"user","uuid":"u2","sessionId":"` + nativeID + `","cwd":"` + filepath.ToSlash(projDir) + `","message":{"role":"user","content":"Follow up in Kong"}}`,
		`{"type":"assistant","uuid":"a2","sessionId":"` + nativeID + `","message":{"role":"assistant","content":[{"type":"text","text":"Reviewed the attached image and report."}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(projSlug, nativeID+".jsonl"), []byte(jsonl), 0o644); err != nil {
		t.Fatal(err)
	}

	svc, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer svc.Close()
	svc.claudeCfg.ConfigDir = claudeCfgDir
	svc.RegisterDriver(&fakeUnifiedDriver{driverName: DriverClaude})

	proj, _, err := svc.AddProject("Imported", projDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    EngineClaude,
		Model:     "claude-opus-4-6",
		UserSelection: &ExecutionProfile{
			Driver:             DriverClaude,
			ProviderInstanceID: "claude:default",
			Model:              "claude-opus-4-6",
		},
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}
	_, _, err = svc.store.UpdateSession(sess.ID, func(st *Session) {
		st.BindProviderThread(DriverClaude, "claude:default", "", nativeID, time.Now().UnixMilli())
	})
	if err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}

	imgPath := filepath.Join(projDir, "shot.png")
	if err := os.WriteFile(imgPath, []byte("\x89PNG\r\n\x1a\nfake"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurnWithOptions(context.Background(), sess.ID, "Follow up in Kong", TurnOptions{
		Engine: EngineClaude,
		Model:  "claude-opus-4-6",
		Media:  []MediaInput{{Kind: MediaKindLocalImage, Path: imgPath, Name: "shot.png"}},
	}); err != nil {
		t.Fatalf("StartTurnWithOptions: %v", err)
	}
	waitForSessionIdle(t, svc, sess.ID)

	res, err := svc.HydrateSession(context.Background(), sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession: %v", err)
	}
	if len(res.Turns) != 2 {
		t.Fatalf("expected imported turn 1 + new Kong turn 2, got %d (%+v)", len(res.Turns), res.Turns)
	}
	if res.Turns[0].Items[0].Text != "Imported turn 1" {
		t.Fatalf("turn 1 text = %q, want Imported turn 1", res.Turns[0].Items[0].Text)
	}
	if len(res.Turns[1].Items[0].Media) != 1 || res.Turns[1].Items[0].Media[0].Path != imgPath {
		t.Fatalf("turn 2 lost media: %+v", res.Turns[1].Items[0].Media)
	}
}

func TestParseAntigravityTranscriptRestoresInlineAttachments(t *testing.T) {
	dir := t.TempDir()
	transcriptPath := filepath.Join(dir, "transcript.jsonl")
	row := map[string]any{
		"step_index": 1,
		"type":       "USER_INPUT",
		"content":    "Check this screen\n\n[Image: /tmp/screen-a.png]\n[File: /tmp/design.pdf]",
		"created_at": time.Now().UTC().Format(time.RFC3339Nano),
	}
	raw, _ := json.Marshal(row)
	if err := os.WriteFile(transcriptPath, append(raw, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	turns := parseAntigravityTranscriptJSONL(transcriptPath, "conv-1")
	if len(turns) != 1 || len(turns[0].Items) != 1 {
		t.Fatalf("unexpected turns: %+v", turns)
	}
	u := turns[0].Items[0]
	if u.Text != "Check this screen" {
		t.Fatalf("text = %q, want Check this screen", u.Text)
	}
	if len(u.Media) != 2 || u.Media[0].Kind != MediaKindLocalImage || u.Media[0].Path != "/tmp/screen-a.png" || u.Media[1].Path != "/tmp/design.pdf" {
		t.Fatalf("media = %+v", u.Media)
	}
}
