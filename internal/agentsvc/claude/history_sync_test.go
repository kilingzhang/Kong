//go:build !ios && !android

package claude

import (
	"context"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type historyFakeClaudeDriver struct {
	*Driver
}

func (d *historyFakeClaudeDriver) OpenSession(_ context.Context, cfg agentsvc.ProviderSessionConfig) (agentsvc.ProviderSession, error) {
	return &historyFakeClaudeSession{
		cfg:    cfg,
		thread: agentsvc.FirstNonEmptyString(cfg.ResumeNativeThreadID, "claude-thread-1"),
		alive:  true,
	}, nil
}

type historyFakeClaudeSession struct {
	cfg    agentsvc.ProviderSessionConfig
	thread string
	alive  bool
}

func (s *historyFakeClaudeSession) Driver() string             { return agentproto.DriverClaude }
func (s *historyFakeClaudeSession) ProviderInstanceID() string { return s.cfg.ProviderInstanceID }
func (s *historyFakeClaudeSession) ServerID() string           { return s.cfg.ServerID }
func (s *historyFakeClaudeSession) NativeThreadID() string     { return s.thread }
func (s *historyFakeClaudeSession) Cwd() string                { return s.cfg.Cwd }
func (s *historyFakeClaudeSession) CurrentModel() string       { return s.cfg.Profile.Model }
func (s *historyFakeClaudeSession) CurrentEffort() string      { return s.cfg.Profile.Effort }
func (s *historyFakeClaudeSession) RuntimeMode() string        { return s.cfg.RuntimeMode }
func (s *historyFakeClaudeSession) Alive() bool                { return s.alive }
func (s *historyFakeClaudeSession) AttachMCP(context.Context, string, string) error {
	return nil
}
func (s *historyFakeClaudeSession) SwitchModelInSession(context.Context, string, string, string) error {
	return nil
}
func (s *historyFakeClaudeSession) InterruptTurn(context.Context, string) error { return nil }
func (s *historyFakeClaudeSession) SteerTurn(context.Context, agentsvc.ProviderTurnRequest) (string, bool, error) {
	return "", false, nil
}
func (s *historyFakeClaudeSession) ForkSession(context.Context, agentsvc.ProviderForkOptions) (string, error) {
	return "", agentsvc.ErrUnsupportedCapability
}
func (s *historyFakeClaudeSession) Close() error {
	s.alive = false
	return nil
}
func (s *historyFakeClaudeSession) StartTurn(_ context.Context, req agentsvc.ProviderTurnRequest) (string, error) {
	turnID := "claude-turn-1"
	if s.cfg.OnEvent != nil {
		s.cfg.OnEvent(agentproto.SessionEvent{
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
			s.cfg.OnEvent(agentproto.SessionEvent{
				Type:      "item_completed",
				SessionID: s.cfg.SessionID,
				ThreadID:  s.thread,
				TurnID:    turnID,
				ItemID:    reply.ID,
				Text:      reply.Text,
				Status:    "completed",
				Item:      &reply,
			})
			s.cfg.OnEvent(agentproto.SessionEvent{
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

func waitForClaudeTestSessionIdle(t *testing.T, svc *agentsvc.Service, sessionID string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		sess, _, ok := svc.FindSession(sessionID)
		if ok && sess.Status == "idle" {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("session %s did not return to idle", sessionID)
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

	svc, err := agentsvc.New(agentsvc.Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer svc.Close()
	drv := &historyFakeClaudeDriver{Driver: NewDriver(Options{Service: svc})}
	drv.rt.mu.Lock()
	drv.rt.cfg.ConfigDir = claudeCfgDir
	drv.rt.mu.Unlock()
	svc.RegisterDriver(drv)

	proj, _, err := svc.AddProject("Imported", projDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	importedCount, snap, err := drv.SyncExternalClaudeThreads(context.Background(), proj.ID, false)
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
	if hist := svc.LoadLocalHistory(agentsvc.LocalHistoryNamespaceClaude, sess.ID); len(hist.Turns) != 1 || hist.Turns[0].Items[0].Text != "Imported turn 1" {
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
	waitForClaudeTestSessionIdle(t, svc, sess.ID)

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

	svc, err := agentsvc.New(agentsvc.Options{StateDir: stateDir})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer svc.Close()
	drv := NewDriver(Options{Service: svc})
	drv.rt.mu.Lock()
	drv.rt.cfg.ConfigDir = claudeCfgDir
	drv.rt.mu.Unlock()
	svc.RegisterDriver(drv)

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
	sess, _, err = svc.UpdateSessionWithIndex(sess.ID, func(st *agentproto.Session) {
		st.Status = "running"
		st.BindProviderThread(agentproto.DriverClaude, "claude:default", "", nativeID, time.Now().UnixMilli())
	})
	if err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}

	turnID := "claude-turn-1"
	prompt := "Why is there no data here in the prod orchestration?"
	writeJSONL(
		`{"type":"user","uuid":"u1-native","sessionId":"` + nativeID + `","cwd":"` + filepath.ToSlash(projDir) + `","message":{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"iVBORw0KGgo="}},{"type":"text","text":"ultrathink\n\n` + prompt + `\n\nAttached files:\n- [Attached image is saved at: ` + filepath.ToSlash(imgPath) + `]"}]}}`,
	)
	svc.StartOutOfTurnRuntime(sess.ID, turnID)
	liveUser := agentproto.TurnItem{
		ID:          turnID + "-user",
		Kind:        "user",
		Text:        prompt,
		Media:       []agentproto.MediaInput{{Kind: agentproto.MediaKindLocalImage, Path: imgPath, Name: "shot.png"}},
		StartedAtMs: time.Now().UnixMilli(),
		Status:      "completed",
	}
	svc.EmitSessionEvent(agentproto.SessionEvent{
		Type:      "turn_started",
		SessionID: sess.ID,
		ThreadID:  nativeID,
		TurnID:    turnID,
		Status:    "running",
	})
	svc.EmitSessionEvent(agentproto.SessionEvent{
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

	readRes, err := svc.ReadThreadHistory(context.Background(), sess.ID, agentsvc.ThreadReadRequest{
		ThreadID: sess.ID,
		View:     "messages",
	})
	if err != nil {
		t.Fatalf("ReadThreadHistory: %v", err)
	}
	if readRes.Thread.TurnCount != 1 || len(readRes.Items) != 1 {
		t.Fatalf("ReadThreadHistory got %d turns / %d items (%+v), want 1 live turn", readRes.Thread.TurnCount, len(readRes.Items), readRes)
	}
	multiSnap, err := drv.LoadPersistedTurns(context.Background(), sess, proj, agentsvc.HistoryLoadOptions{})
	if err != nil || len(multiSnap.Turns) != 0 {
		t.Fatalf("LoadPersistedTurns(claude) got %d base turns (%+v) err=%v, want 0 while Turn 1 is live", len(multiSnap.Turns), multiSnap.Turns, err)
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
	if _, _, err := drv.SyncExternalClaudeThreadsSelected(context.Background(), proj.ID, false, []string{importedNativeID}); err != nil {
		t.Fatalf("SyncExternalClaudeThreadsSelected: %v", err)
	}
	impSess, _, ok := svc.FindSessionByThreadIDAny(importedNativeID)
	if !ok {
		t.Fatalf("imported session %s not found", importedNativeID)
	}
	importedWithLive := importedBody + `{"type":"user","uuid":"u1-native","sessionId":"` + importedNativeID + `","cwd":"` + filepath.ToSlash(projDir) + `","message":{"role":"user","content":[{"type":"text","text":"` + prompt + `"}]}}` + "\n"
	if err := os.WriteFile(filepath.Join(projSlug, importedNativeID+".jsonl"), []byte(importedWithLive), 0o644); err != nil {
		t.Fatal(err)
	}
	svc.StartOutOfTurnRuntime(impSess.ID, turnID)
	svc.EmitSessionEvent(agentproto.SessionEvent{
		Type:      "turn_started",
		SessionID: impSess.ID,
		ThreadID:  importedNativeID,
		TurnID:    turnID,
		Status:    "running",
	})
	svc.EmitSessionEvent(agentproto.SessionEvent{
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
	svc.CompleteTurnRuntime(sess.ID, turnID)
	imgNativeID := "55555555-6666-4777-8888-999999999999"
	imgSess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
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
		t.Fatalf("CreateSessionWithOptions (image-only): %v", err)
	}
	imgSess, _, err = svc.UpdateSessionWithIndex(imgSess.ID, func(st *agentproto.Session) {
		st.Status = "running"
		st.BindProviderThread(agentproto.DriverClaude, "claude:default", "", imgNativeID, time.Now().UnixMilli())
	})
	if err != nil {
		t.Fatalf("UpdateSession (image-only): %v", err)
	}
	imgOnlyTurnID := "claude-turn-2"
	imgBody := `{"type":"user","uuid":"u-img-only","sessionId":"` + imgNativeID + `","cwd":"` + filepath.ToSlash(projDir) + `","message":{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"iVBORw0KGgo="}},{"type":"text","text":"Attached files:\n- [Attached image is saved at: ` + filepath.ToSlash(imgPath) + `]"}]}}` + "\n"
	if err := os.WriteFile(filepath.Join(projSlug, imgNativeID+".jsonl"), []byte(imgBody), 0o644); err != nil {
		t.Fatal(err)
	}
	svc.StartOutOfTurnRuntime(imgSess.ID, imgOnlyTurnID)
	imgOnlyUser := agentproto.TurnItem{
		ID:          imgOnlyTurnID + "-user",
		Kind:        "user",
		Media:       []agentproto.MediaInput{{Kind: agentproto.MediaKindLocalImage, Path: imgPath, Name: "shot.png"}},
		StartedAtMs: time.Now().UnixMilli(),
		Status:      "completed",
	}
	svc.EmitSessionEvent(agentproto.SessionEvent{
		Type:      "turn_started",
		SessionID: imgSess.ID,
		ThreadID:  imgNativeID,
		TurnID:    imgOnlyTurnID,
		Status:    "running",
	})
	svc.EmitSessionEvent(agentproto.SessionEvent{
		Type:      "item_completed",
		SessionID: imgSess.ID,
		ThreadID:  imgNativeID,
		TurnID:    imgOnlyTurnID,
		ItemID:    imgOnlyUser.ID,
		Status:    "user",
		Item:      &imgOnlyUser,
	})
	hydImgOnly, err := svc.HydrateSession(context.Background(), imgSess.ID)
	if err != nil {
		t.Fatalf("HydrateSession (image-only): %v", err)
	}
	if len(hydImgOnly.Turns) != 1 || hydImgOnly.Turns[0].TurnID != imgOnlyTurnID {
		t.Fatalf("image-only active turn hydrate got %d turns (%+v), want 1 live turn", len(hydImgOnly.Turns), hydImgOnly.Turns)
	}
}
