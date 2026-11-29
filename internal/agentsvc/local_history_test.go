//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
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

func (d *fakeUnifiedDriver) ListModels(context.Context, string) ([]agentproto.ModelOption, error) {
	return nil, ErrUnsupportedCapability
}

func (d *fakeUnifiedDriver) ListSkills(context.Context, string) ([]agentproto.SkillMeta, error) {
	return nil, ErrUnsupportedCapability
}

func (d *fakeUnifiedDriver) Close() error { return nil }

type fakeUnifiedSession struct {
	driver  *fakeUnifiedDriver
	cfg     ProviderSessionConfig
	thread  string
	alive   bool
	onEvent func(agentproto.SessionEvent)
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
		s.onEvent(agentproto.SessionEvent{
			Type:      "turn_started",
			SessionID: s.cfg.SessionID,
			ThreadID:  s.thread,
			TurnID:    turnID,
			Status:    "running",
		})
		go func() {
			time.Sleep(15 * time.Millisecond)
			reply := agentproto.TurnItem{
				ID:     turnID + "-assistant",
				Kind:   "assistant",
				Text:   "Reviewed the attached image and report.",
				Status: "completed",
			}
			s.onEvent(agentproto.SessionEvent{
				Type:      "item_completed",
				SessionID: s.cfg.SessionID,
				ThreadID:  s.thread,
				TurnID:    turnID,
				ItemID:    reply.ID,
				Text:      reply.Text,
				Item:      &reply,
			})
			s.onEvent(agentproto.SessionEvent{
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
			engine:     agentproto.EngineClaude,
			driverName: agentproto.DriverClaude,
			instanceID: "claude:default",
			model:      "claude-opus-4-6",
		},
		{
			name:       "generic_acp_opencode",
			engine:     agentproto.EngineOpenCode,
			driverName: agentproto.DriverACP,
			instanceID: "acp:opencode",
			model:      "opencode-default",
		},
		{
			name:       "pi",
			engine:     agentproto.EnginePi,
			driverName: agentproto.DriverPi,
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
			sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
				ProjectID: proj.ID,
				Engine:    tc.engine,
				Model:     tc.model,
				UserSelection: &agentproto.ExecutionProfile{
					Driver:             tc.driverName,
					ProviderInstanceID: tc.instanceID,
					Model:              tc.model,
				},
			})
			if err != nil {
				t.Fatalf("CreateSessionWithOptions: %v", err)
			}

			_, turn1, err := svc.StartTurnWithOptions(context.Background(), sess.ID, "Please fix this layout mismatch", agentproto.TurnOptions{
				Engine: tc.engine,
				Model:  tc.model,
				Media: []agentproto.MediaInput{
					{Kind: agentproto.MediaKindLocalImage, Path: imgPath, Name: "layout-bug.png"},
					{Kind: agentproto.MediaKindFile, Path: docPath, Name: "spec.pdf"},
				},
				Mentions: []agentproto.MentionInput{{Name: "main.go", Path: filepath.Join(projDir, "main.go")}},
			})
			if err != nil {
				t.Fatalf("StartTurnWithOptions turn1: %v", err)
			}
			waitForSessionIdle(t, svc, sess.ID)

			_, turn2, err := svc.StartTurnWithOptions(context.Background(), sess.ID, "Follow up question", agentproto.TurnOptions{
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
			if len(userItem.Media) != 2 || userItem.Media[0].Kind != agentproto.MediaKindLocalImage || userItem.Media[0].Path != imgPath {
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

			// 1. LoadOlderTurns must return turn1 before turn2.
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
			if tc.engine != agentproto.EngineClaude {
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
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(projSlug, nativeID+".jsonl"), []byte(jsonl), 0o644); err != nil {
		t.Fatal(err)
	}

	svc, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer svc.Close()
	svc.claude.cfg.ConfigDir = claudeCfgDir
	svc.RegisterDriver(&fakeUnifiedDriver{driverName: agentproto.DriverClaude})

	proj, _, err := svc.AddProject("Imported", projDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	importedCount, snap, err := svc.SyncExternalClaudeThreads(context.Background(), proj.ID, false)
	if err != nil {
		t.Fatalf("SyncExternalClaudeThreads: %v", err)
	}
	if importedCount != 1 {
		t.Fatalf("expected 1 imported Claude session, got %d", importedCount)
	}
	var sess agentproto.Session
	for _, s := range snap.Sessions {
		if s.EffectiveEngine() == agentproto.EngineClaude && s.ProjectID == proj.ID {
			sess = s
			break
		}
	}
	if sess.ID == "" {
		t.Fatalf("imported session not found in snapshot: %+v", snap.Sessions)
	}
	if hist := svc.loadLocalHistory(localHistoryNamespaceClaude, sess.ID); len(hist.Turns) != 1 || hist.Turns[0].Items[0].Text != "Imported turn 1" {
		t.Fatalf("expected SyncExternalClaudeThreads to materialize turn 1 into SQLite, got %+v", hist.Turns)
	}

	imgPath := filepath.Join(projDir, "shot.png")
	if err := os.WriteFile(imgPath, []byte("\x89PNG\r\n\x1a\nfake"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.StartTurnWithOptions(context.Background(), sess.ID, "Follow up in Kong", agentproto.TurnOptions{
		Engine: agentproto.EngineClaude,
		Model:  "claude-opus-4-6",
		Media:  []agentproto.MediaInput{{Kind: agentproto.MediaKindLocalImage, Path: imgPath, Name: "shot.png"}},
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
	if len(u.Media) != 2 || u.Media[0].Kind != agentproto.MediaKindLocalImage || u.Media[0].Path != "/tmp/screen-a.png" || u.Media[1].Path != "/tmp/design.pdf" {
		t.Fatalf("media = %+v", u.Media)
	}
}

func TestClaudeActiveTurnHydrateDoesNotDuplicateNativeTranscript(t *testing.T) {
	for _, k := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(k, "")
	}
	stateDir := t.TempDir()
	claudeCfgDir := t.TempDir()
	projDir := t.TempDir()
	nativeID := "22222222-3333-4444-8555-666666666666"
	imgPath := filepath.Join(projDir, "shot.png")
	if err := os.WriteFile(imgPath, []byte("\x89PNG\r\n\x1a\nfake"), 0o644); err != nil {
		t.Fatal(err)
	}

	projSlug := filepath.Join(claudeCfgDir, "projects", "-active")
	if err := os.MkdirAll(projSlug, 0o755); err != nil {
		t.Fatal(err)
	}
	writeJSONL := func(lines ...string) {
		t.Helper()
		body := strings.Join(lines, "\n") + "\n"
		if err := os.WriteFile(filepath.Join(projSlug, nativeID+".jsonl"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	svc, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer svc.Close()
	svc.claude.cfg.ConfigDir = claudeCfgDir

	proj, _, err := svc.AddProject("ActiveClaude", projDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineClaude,
		Model:     "claude-opus-4-6",
		UserSelection: &agentproto.ExecutionProfile{
			Driver:             agentproto.DriverClaude,
			ProviderInstanceID: "claude:default",
			Model:              "claude-opus-4-6",
		},
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}
	sess, _, err = svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.Status = "running"
		st.BindProviderThread(agentproto.DriverClaude, "claude:default", "", nativeID, time.Now().UnixMilli())
	})
	if err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}

	// Case 1: Brand-new session, Turn 1 is actively running (native JSONL already wrote user message
	// with ultrathink effort prefix and image attachment, while live stream has synthetic "claude-turn-1").
	turnID := "claude-turn-1"
	prompt := "Why is there no data here in the prod orchestration?"
	writeJSONL(
		`{"type":"user","uuid":"u1-native","sessionId":"` + nativeID + `","cwd":"` + filepath.ToSlash(projDir) + `","message":{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"iVBORw0KGgo="}},{"type":"text","text":"ultrathink\n\n` + prompt + `\n\nAttached files:\n- [Attached image is saved at: ` + filepath.ToSlash(imgPath) + `]"}]}}`,
	)
	svc.setActiveTurn(sess.ID, turnID)
	liveUser := agentproto.TurnItem{
		ID:          turnID + "-user",
		Kind:        "user",
		Text:        prompt,
		Media:       []agentproto.MediaInput{{Kind: agentproto.MediaKindLocalImage, Path: imgPath, Name: "shot.png"}},
		StartedAtMs: time.Now().UnixMilli(),
		Status:      "completed",
	}
	svc.emitEvent(agentproto.SessionEvent{
		Type:      "turn_started",
		SessionID: sess.ID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		Status:    "running",
	})
	svc.emitEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: sess.ID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		ItemID:    liveUser.ID,
		Text:      liveUser.Text,
		Status:    "user",
		Item:      &liveUser,
	})

	hyd, err := svc.HydrateSession(context.Background(), sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession: %v", err)
	}
	if len(hyd.Turns) != 1 {
		t.Fatalf("brand-new active Turn 1 must not duplicate native JSONL turn: got %d turns (%+v)", len(hyd.Turns), hyd.Turns)
	}
	if hyd.Turns[0].TurnID != turnID {
		t.Fatalf("turn ID = %q, want %q", hyd.Turns[0].TurnID, turnID)
	}

	// Thread-read and multi-engine Claude loader must also avoid duplicating Turn 1.
	readTurns, err := svc.loadTurnsForThreadRead(context.Background(), sess)
	if err != nil {
		t.Fatalf("loadTurnsForThreadRead: %v", err)
	}
	if len(readTurns) != 1 || readTurns[0].TurnID != turnID {
		t.Fatalf("loadTurnsForThreadRead got %d turns (%+v), want 1 live turn", len(readTurns), readTurns)
	}
	multiSnap, _, _ := svc.loadPersistedHistoryForEngine(context.Background(), agentproto.EngineClaude, sess, proj, HistoryLoadOptions{})
	if len(multiSnap.Turns) != 0 {
		t.Fatalf("loadPersistedHistoryForEngine(claude) got %d base turns (%+v), want 0 while Turn 1 is live", len(multiSnap.Turns), multiSnap.Turns)
	}

	// Case 2: Imported CLI session (materialized into SQLite at import time) + active Kong Turn 1 in flight.
	importedNativeID := "44444444-5555-4666-8777-888888888888"
	importedBody := strings.Join([]string{
		`{"type":"user","uuid":"u0-imported","sessionId":"` + importedNativeID + `","cwd":"` + filepath.ToSlash(projDir) + `","message":{"role":"user","content":"Imported earlier question"}}`,
		`{"type":"assistant","uuid":"a0-imported","sessionId":"` + importedNativeID + `","message":{"role":"assistant","content":[{"type":"text","text":"Imported earlier answer"}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(projSlug, importedNativeID+".jsonl"), []byte(importedBody), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.SyncExternalClaudeThreadsSelected(context.Background(), proj.ID, false, []string{importedNativeID}); err != nil {
		t.Fatalf("SyncExternalClaudeThreadsSelected: %v", err)
	}
	impSess, _, ok := svc.store.FindSessionByThreadIDAny(importedNativeID)
	if !ok {
		t.Fatalf("imported session %s not found", importedNativeID)
	}
	// Simulate Claude CLI appending the active Kong prompt to native JSONL while live turn is still in flight.
	importedWithLive := importedBody + `{"type":"user","uuid":"u1-native","sessionId":"` + importedNativeID + `","cwd":"` + filepath.ToSlash(projDir) + `","message":{"role":"user","content":[{"type":"text","text":"` + prompt + `"}]}}` + "\n"
	if err := os.WriteFile(filepath.Join(projSlug, importedNativeID+".jsonl"), []byte(importedWithLive), 0o644); err != nil {
		t.Fatal(err)
	}
	svc.setActiveTurn(impSess.ID, turnID)
	svc.emitEvent(agentproto.SessionEvent{
		Type:      "turn_started",
		SessionID: impSess.ID,
		ThreadID:  importedNativeID,
		TurnID:    turnID,
		Status:    "running",
	})
	svc.emitEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: impSess.ID,
		ThreadID:  importedNativeID,
		TurnID:    turnID,
		ItemID:    liveUser.ID,
		Text:      liveUser.Text,
		Status:    "user",
		Item:      &liveUser,
	})
	hydImported, err := svc.HydrateSession(context.Background(), impSess.ID)
	if err != nil {
		t.Fatalf("HydrateSession (imported): %v", err)
	}
	if len(hydImported.Turns) != 2 {
		t.Fatalf("imported active turn hydrate got %d turns (%+v), want 2 (1 imported + 1 active)", len(hydImported.Turns), hydImported.Turns)
	}
	if hydImported.Turns[0].TurnID != "u0-imported" || hydImported.Turns[1].TurnID != turnID {
		t.Fatalf("unexpected turn IDs: %q, %q", hydImported.Turns[0].TurnID, hydImported.Turns[1].TurnID)
	}

	// Case 3: Image-only (empty text) brand-new active turn must also deduplicate.
	svc.clearActiveTurn(sess.ID)
	svc.streams.streamMu.Lock()
	delete(svc.streams.streamBySession, sess.ID)
	svc.streams.streamMu.Unlock()
	imgOnlyTurnID := "claude-turn-2"
	writeJSONL(
		`{"type":"user","uuid":"u-img-only","sessionId":"` + nativeID + `","cwd":"` + filepath.ToSlash(projDir) + `","message":{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"iVBORw0KGgo="}},{"type":"text","text":"Attached files:\n- [Attached image is saved at: ` + filepath.ToSlash(imgPath) + `]"}]}}`,
	)
	svc.setActiveTurn(sess.ID, imgOnlyTurnID)
	imgOnlyUser := agentproto.TurnItem{
		ID:          imgOnlyTurnID + "-user",
		Kind:        "user",
		Media:       []agentproto.MediaInput{{Kind: agentproto.MediaKindLocalImage, Path: imgPath, Name: "shot.png"}},
		StartedAtMs: time.Now().UnixMilli(),
		Status:      "completed",
	}
	svc.emitEvent(agentproto.SessionEvent{
		Type:      "turn_started",
		SessionID: sess.ID,
		ThreadID:  nativeID,
		TurnID:    imgOnlyTurnID,
		Status:    "running",
	})
	svc.emitEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: sess.ID,
		ThreadID:  nativeID,
		TurnID:    imgOnlyTurnID,
		ItemID:    imgOnlyUser.ID,
		Status:    "user",
		Item:      &imgOnlyUser,
	})
	hydImgOnly, err := svc.HydrateSession(context.Background(), sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession (image-only): %v", err)
	}
	if len(hydImgOnly.Turns) != 1 || hydImgOnly.Turns[0].TurnID != imgOnlyTurnID {
		t.Fatalf("image-only active turn hydrate got %d turns (%+v), want 1 live turn", len(hydImgOnly.Turns), hydImgOnly.Turns)
	}
}

func TestAntigravityThreadReadDoesNotDuplicateActiveTurn(t *testing.T) {
	for _, k := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(k, "")
	}
	stateDir := t.TempDir()
	projDir := t.TempDir()
	extAppDir := t.TempDir()
	threadID := "33333333-4444-4555-8666-777777777777"

	logDir := filepath.Join(extAppDir, "brain", threadID, ".system_generated", "logs")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		t.Fatal(err)
	}
	row, _ := json.Marshal(map[string]any{
		"step_index": 1,
		"type":       "USER_INPUT",
		"content":    "Investigate duplicate user bubble",
		"created_at": time.Now().UTC().Format(time.RFC3339Nano),
	})
	if err := os.WriteFile(filepath.Join(logDir, "transcript.jsonl"), append(row, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}

	svc, err := New(Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer svc.Close()

	proj, _, err := svc.AddProject("ActiveAgy", projDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineAntigravity,
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}
	sess, _, err = svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.Status = "running"
		st.BindProviderThread(DriverAntigravity, "antigravity:default", "", threadID, time.Now().UnixMilli())
	})
	if err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}
	svc.saveLocalHistory(localHistoryNamespaceAntigravity, sess.ID, persistedSessionHistory{
		SessionID:          sess.ID,
		ThreadID:           threadID,
		ExternalAppDataDir: extAppDir,
	})

	turnID := "turn-agy-live-1"
	svc.setActiveTurn(sess.ID, turnID)
	liveUser := agentproto.TurnItem{
		ID:          "user-1",
		Kind:        "user",
		Text:        "Investigate duplicate user bubble",
		StartedAtMs: time.Now().UnixMilli(),
		Status:      "completed",
	}
	svc.emitEvent(agentproto.SessionEvent{
		Type:      "turn_started",
		SessionID: sess.ID,
		ThreadID:  threadID,
		TurnID:    turnID,
		Status:    "running",
	})
	svc.emitEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: sess.ID,
		ThreadID:  threadID,
		TurnID:    turnID,
		ItemID:    liveUser.ID,
		Text:      liveUser.Text,
		Status:    "user",
		Item:      &liveUser,
	})

	turns, err := svc.loadTurnsForThreadRead(context.Background(), sess)
	if err != nil {
		t.Fatalf("loadTurnsForThreadRead: %v", err)
	}
	if len(turns) != 1 || turns[0].TurnID != turnID {
		t.Fatalf("Antigravity loadTurnsForThreadRead got %d turns (%+v), want 1 live turn", len(turns), turns)
	}
}

func TestOverlayLiveStreamDedupesImageOnlyPrimaryUserItem(t *testing.T) {
	for _, k := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(k, "")
	}
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer svc.Close()

	sessID := "sess-img-dedup"
	turnID := "turn-1"
	imgPath := "/tmp/same-screenshot.png"
	liveUser := agentproto.TurnItem{
		ID:          turnID + "-user",
		Kind:        "user",
		Media:       []agentproto.MediaInput{{Kind: agentproto.MediaKindLocalImage, Path: imgPath, Name: "same-screenshot.png"}},
		StartedAtMs: time.Now().UnixMilli(),
		Status:      "completed",
	}
	svc.emitEvent(agentproto.SessionEvent{
		Type:      "turn_started",
		SessionID: sessID,
		TurnID:    turnID,
		Status:    "running",
	})
	svc.emitEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: sessID,
		TurnID:    turnID,
		ItemID:    liveUser.ID,
		Status:    "user",
		Item:      &liveUser,
	})

	base := []agentproto.HydrateTurn{{
		TurnID: turnID,
		Status: "inProgress",
		Items: []agentproto.TurnItem{{
			ID:     "server-item-1",
			Kind:   "user",
			Media:  []agentproto.MediaInput{{Kind: agentproto.MediaKindLocalImage, Path: imgPath, Name: "same-screenshot.png"}},
			Status: "completed",
		}},
	}}
	merged, _ := svc.overlayLiveStreamOnHydrate(sessID, turnID, base)
	if len(merged) != 1 || len(merged[0].Items) != 1 {
		t.Fatalf("expected 1 deduplicated image-only user item, got %+v", merged)
	}
}

func TestOverlayLiveStreamOnHydrateWithSeqBoundsConcurrentTurnCompletion(t *testing.T) {
	for _, k := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(k, "")
	}
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer svc.Close()

	const sessID = "sess-hydrate-seq"
	const turnID = "turn-1"

	svc.deliverSessionEvent(agentproto.SessionEvent{Type: "turn_started", SessionID: sessID, TurnID: turnID})
	svc.deliverSessionEvent(agentproto.SessionEvent{
		Type:      "item_started",
		SessionID: sessID,
		TurnID:    turnID,
		ItemID:    "cmd-1",
		Status:    "command",
		Item:      &agentproto.TurnItem{ID: "cmd-1", Kind: "command", Status: "running"},
	})
	preSeq := svc.SessionLastSeq(sessID)
	if preSeq != 2 {
		t.Fatalf("preSeq = %d, want 2", preSeq)
	}

	// Case 1: Turn stays active while persisted history is read -> live overlay
	// captures newer live events atomically at snapSeq.
	svc.deliverSessionEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: sessID,
		TurnID:    turnID,
		ItemID:    "cmd-1",
		Status:    "command",
		Item:      &agentproto.TurnItem{ID: "cmd-1", Kind: "command", Status: "completed"},
	})
	turns, active, snapSeq := svc.overlayLiveStreamOnHydrateWithSeq(sessID, turnID, nil, preSeq, turnID)
	if active != turnID || snapSeq != 3 || len(turns) != 1 {
		t.Fatalf("active turn overlay: turns=%d active=%q snapSeq=%d, want 1/%q/3", len(turns), active, snapSeq, turnID)
	}

	// Case 2: Turn completes after preSeq while persisted history was still
	// reading pre-completion disk state -> st.liveItems is cleared, so seq MUST
	// stay bounded to preSeq rather than skipping turn_completed.
	preCompleteSeq := svc.SessionLastSeq(sessID)
	svc.deliverSessionEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: sessID,
		TurnID:    turnID,
		ItemID:    "msg-final",
		Status:    "assistant",
		Text:      "Final answer",
		Item:      &agentproto.TurnItem{ID: "msg-final", Kind: "assistant", Text: "Final answer", Status: "completed"},
	})
	svc.deliverSessionEvent(agentproto.SessionEvent{Type: "turn_completed", SessionID: sessID, TurnID: turnID, Status: "completed"})
	if cur := svc.SessionLastSeq(sessID); cur != 5 {
		t.Fatalf("cur lastSeq = %d, want 5", cur)
	}

	_, _, boundedSeq := svc.overlayLiveStreamOnHydrateWithSeq(sessID, "", nil, preCompleteSeq, turnID)
	if boundedSeq != preCompleteSeq {
		t.Fatalf("boundedSeq = %d, want preCompleteSeq=%d (must not skip concurrent turn_completed at seq 5)", boundedSeq, preCompleteSeq)
	}
}

func TestProviderTurnIDUniquenessPreservesPersistedHistoryAcrossRestarts(t *testing.T) {
	for _, k := range []string{"KONG_SERVER_SOCK", "KONG_SERVER", "KONG_STATE_DIR"} {
		t.Setenv(k, "")
	}

	seen := make(map[string]bool, 64)
	for range 20 {
		for _, prefix := range []string{"claude-turn", "pi-turn", "acp-turn", ""} {
			id := NewProviderTurnID(prefix)
			wantPrefix := prefix + "-"
			if prefix == "" {
				wantPrefix = "turn-"
			}
			if !strings.HasPrefix(id, wantPrefix) || len(id) <= len(wantPrefix) {
				t.Fatalf("NewProviderTurnID(%q) = %q, expected %q<hex>", prefix, id, wantPrefix)
			}
			if seen[id] {
				t.Fatalf("duplicate NewProviderTurnID generated: %q", id)
			}
			seen[id] = true
		}
	}

	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer svc.Close()

	proj, _, err := svc.AddProject("PersistTurnProj", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID,
		Engine:    agentproto.EngineClaude,
		Model:     "claude-opus-4-6",
	})
	if err != nil {
		t.Fatalf("CreateSessionWithOptions: %v", err)
	}
	nativeID := "55555555-6666-4777-8888-999999999999"
	sess, _, err = svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.BindProviderThread(agentproto.DriverClaude, "claude:default", "", nativeID, time.Now().UnixMilli())
	})
	if err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}

	persistTurn := func(turnID, prompt, reply string) {
		svc.deliverSessionEvent(agentproto.SessionEvent{Type: "turn_started", SessionID: sess.ID, ThreadID: nativeID, TurnID: turnID, Status: "running"})
		svc.deliverSessionEvent(agentproto.SessionEvent{
			Type:      "item_completed",
			SessionID: sess.ID,
			ThreadID:  nativeID,
			TurnID:    turnID,
			ItemID:    turnID + "-assistant-1",
			Status:    "completed",
			Item: &agentproto.TurnItem{
				ID:     turnID + "-assistant-1",
				Kind:   "assistant",
				Text:   reply,
				Status: "completed",
			},
		})
		endEv := agentproto.SessionEvent{Type: "turn_completed", SessionID: sess.ID, ThreadID: nativeID, TurnID: turnID, Status: "completed"}
		svc.persistProviderTurnSnapshot(sess.ID, sess, endEv, &activeTurnTracking{
			prompt:      prompt,
			startedAtMs: time.Now().UnixMilli(),
		})
		svc.deliverSessionEvent(endEv)
	}

	turn1 := NewProviderTurnID("claude-turn")
	turn2 := NewProviderTurnID("claude-turn")
	persistTurn(turn1, "First prompt", "First reply")
	persistTurn(turn2, "Second prompt", "Second reply")

	hyd, err := svc.HydrateSession(context.Background(), sess.ID)
	if err != nil {
		t.Fatalf("HydrateSession: %v", err)
	}
	if len(hyd.Turns) != 2 {
		t.Fatalf("expected 2 preserved turns after persisting unique turn IDs, got %d (%+v)", len(hyd.Turns), hyd.Turns)
	}
	if hyd.Turns[0].TurnID != turn1 || hyd.Turns[1].TurnID != turn2 {
		t.Fatalf("turn IDs = [%q, %q], want [%q, %q]", hyd.Turns[0].TurnID, hyd.Turns[1].TurnID, turn1, turn2)
	}
	if hyd.Turns[0].Items[0].Text != "First prompt" || hyd.Turns[0].Items[1].Text != "First reply" {
		t.Fatalf("turn 1 overwritten or corrupted: %+v", hyd.Turns[0].Items)
	}
	if hyd.Turns[1].Items[0].Text != "Second prompt" || hyd.Turns[1].Items[1].Text != "Second reply" {
		t.Fatalf("turn 2 corrupted: %+v", hyd.Turns[1].Items)
	}
}
