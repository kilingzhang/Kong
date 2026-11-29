//go:build !ios && !android

package agentsvc_test

import (
	"bytes"
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/antigravity"
	"kong/internal/agentsvc/claude"
	"kong/internal/agentsvc/codex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCodexListAndSelectiveImportExternalThreads(t *testing.T) {
	tmp := t.TempDir()
	repoDir := filepath.Join(tmp, "repo")
	otherDir := filepath.Join(tmp, "other-repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(otherDir, 0o755); err != nil {
		t.Fatal(err)
	}

	tr := &codexMockTransport{}

	m2BaseTransportHandlers(repoDir, tr, func(ctx context.Context, req agentsvc.MockJSONRPCRequest) (agentsvc.MockJSONRPCResponse, bool, error) {
		if req.Method != "thread/list" {
			return agentsvc.MockJSONRPCResponse{}, false, nil
		}
		var p struct {
			Archived *bool `json:"archived"`
		}
		_ = json.Unmarshal(req.Params, &p)
		if p.Archived != nil && *p.Archived {
			archThread := m2ThreadWire("thr-arch", repoDir, []any{})
			archThread["name"] = "Archived Session"
			archThread["updatedAt"] = int64(1730000100)
			b, _ := json.Marshal(map[string]any{"data": []any{archThread}})
			return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
		}
		thr1 := m2ThreadWire("thr-one", repoDir, []any{})
		thr1["name"] = "Alpha Thread"
		thr1["updatedAt"] = int64(1730000300)
		thr2 := m2ThreadWire("thr-two", repoDir, []any{})
		thr2["name"] = "Beta Thread"
		thr2["updatedAt"] = int64(1730000200)
		other := m2ThreadWire("thr-other", otherDir, []any{})
		other["name"] = "Unrelated Repo"
		b, _ := json.Marshal(map[string]any{"data": []any{thr1, thr2, other}})
		return agentsvc.MockJSONRPCResponse{ID: req.ID, Result: b}, true, nil
	})

	svc, err := agentsvc.New(agentsvc.Options{
		StateDir: filepath.Join(tmp, "state"),
		CodexTransportFactory: func(context.Context) (agentsvc.MockJSONRPCTransport, string, error) {
			return tr, "/opt/homebrew/bin/codex", nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	t.Cleanup(func() { _ = svc.Close() })

	proj, _, err := svc.AddProject("Repo", repoDir)
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	candidates, err := svc.ListExternalThreads(ctx, proj.ID, true)
	if err != nil {
		t.Fatalf("ListExternalThreads: %v", err)
	}
	if len(candidates) != 3 {
		t.Fatalf("expected 3 candidates (excluding unrelated cwd), got %+v", candidates)
	}
	if candidates[0].ThreadID != "thr-one" || candidates[1].ThreadID != "thr-two" || candidates[2].ThreadID != "thr-arch" {
		t.Fatalf("expected descending UpdatedAtMs order, got %+v", candidates)
	}
	if !candidates[2].Archived || candidates[0].AlreadyImported {
		t.Fatalf("unexpected candidate flags: %+v", candidates)
	}

	// Empty non-nil slice imports nothing.
	imported, _, err := svc.SyncExternalThreadsSelected(ctx, proj.ID, true, []string{})
	if err != nil || imported != 0 {
		t.Fatalf("expected 0 imported for empty selection, got imported=%d err=%v", imported, err)
	}

	// Selective import of only thr-two.
	imported, snap, err := svc.SyncExternalThreadsSelected(ctx, proj.ID, true, []string{"thr-two"})
	if err != nil {
		t.Fatalf("SyncExternalThreadsSelected: %v", err)
	}
	if imported != 1 {
		t.Fatalf("expected 1 imported thread, got %d", imported)
	}
	if !slices.ContainsFunc(snap.Sessions, func(s agentproto.Session) bool { return s.ActiveNativeThreadID() == "thr-two" }) {
		t.Fatalf("expected thr-two in snapshot sessions: %+v", snap.Sessions)
	}
	if slices.ContainsFunc(snap.Sessions, func(s agentproto.Session) bool { return s.ActiveNativeThreadID() == "thr-one" }) {
		t.Fatalf("unselected thr-one should not be imported: %+v", snap.Sessions)
	}
	if slices.ContainsFunc(snap.ArchivedSessions, func(s agentproto.Session) bool { return s.ActiveNativeThreadID() == "thr-arch" }) {
		t.Fatalf("unselected thr-arch should not be imported: %+v", snap.ArchivedSessions)
	}

	// Re-listing now marks thr-two as AlreadyImported.
	after, err := svc.ListExternalThreads(ctx, proj.ID, true)
	if err != nil {
		t.Fatalf("ListExternalThreads(after): %v", err)
	}
	for _, cand := range after {
		wantImported := cand.ThreadID == "thr-two"
		if cand.AlreadyImported != wantImported {
			t.Fatalf("candidate %s AlreadyImported=%v, want %v", cand.ThreadID, cand.AlreadyImported, wantImported)
		}
	}
}

func TestClaudeListAndSelectiveImportExternalThreads(t *testing.T) {
	stateDir := t.TempDir()
	claudeCfgDir := t.TempDir()
	repoDir := t.TempDir()

	projSlug := filepath.Join(claudeCfgDir, "projects", "-selective-demo")
	if err := os.MkdirAll(projSlug, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTranscript := func(id, prompt string) {
		body := `{"type":"user","uuid":"u1","sessionId":"` + id + `","cwd":"` + filepath.ToSlash(repoDir) + `","message":{"role":"user","content":"` + prompt + `"}}` + "\n" +
			`{"type":"assistant","uuid":"a1","sessionId":"` + id + `","message":{"role":"assistant","model":"claude-sonnet-4-6","content":[{"type":"text","text":"Done."}]}}` + "\n"
		if err := os.WriteFile(filepath.Join(projSlug, id+".jsonl"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	id1 := "11111111-1111-4111-8111-111111111111"
	id2 := "22222222-2222-4222-8222-222222222222"
	writeTranscript(id1, "First Claude task")
	writeTranscript(id2, "Second Claude task")

	svc, err := agentsvc.New(agentsvc.Options{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	svc.RegisterDriver(claude.NewDriver(claude.Options{Service: svc}))
	t.Cleanup(func() { _ = svc.Close() })

	ctx := context.Background()
	cfgRaw, _ := json.Marshal(agentproto.ClaudeConfig{ConfigDir: claudeCfgDir})
	if _, err := svc.ProviderConfigure(ctx, agentproto.EngineClaude, cfgRaw); err != nil {
		t.Fatalf("ConfigureClaude: %v", err)
	}
	proj, _, err := svc.AddProject("Claude Repo", repoDir)
	if err != nil {
		t.Fatal(err)
	}

	candidates, err := svc.ProviderExternalSessionsList(ctx, agentproto.EngineClaude, proj.ID, false)
	if err != nil {
		t.Fatalf("ProviderExternalSessionsList: %v", err)
	}
	if len(candidates) != 2 {
		t.Fatalf("expected 2 Claude candidates, got %+v", candidates)
	}

	imported, snap, err := svc.ProviderExternalSessionsSync(ctx, agentproto.EngineClaude, proj.ID, true, []string{id1})
	if err != nil {
		t.Fatalf("ProviderExternalSessionsSync: %v", err)
	}
	if imported != 1 {
		t.Fatalf("expected 1 imported Claude session, got %d", imported)
	}
	if !slices.ContainsFunc(snap.Sessions, func(s agentproto.Session) bool { return s.ActiveNativeThreadID() == id1 }) {
		t.Fatalf("expected %s to be imported", id1)
	}
	if slices.ContainsFunc(snap.Sessions, func(s agentproto.Session) bool { return s.ActiveNativeThreadID() == id2 }) {
		t.Fatalf("expected unselected %s not to be imported", id2)
	}

	after, err := svc.ProviderExternalSessionsList(ctx, agentproto.EngineClaude, proj.ID, false)
	if err != nil {
		t.Fatalf("ProviderExternalSessionsList(after): %v", err)
	}
	for _, cand := range after {
		want := cand.ThreadID == id1
		if cand.AlreadyImported != want {
			t.Fatalf("Claude candidate %s AlreadyImported=%v, want %v", cand.ThreadID, cand.AlreadyImported, want)
		}
	}
}

func TestAntigravityListAndSelectiveImportExternalThreads(t *testing.T) {
	homeDir := t.TempDir()
	stateDir := t.TempDir()
	repoDir := t.TempDir()

	extConvDir := filepath.Join(homeDir, ".gemini", "antigravity-cli", "conversations")
	if err := os.MkdirAll(extConvDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeMeta := func(id, title, updatedAt string) {
		raw, _ := json.Marshal(map[string]any{
			"cwd":       repoDir,
			"title":     title,
			"createdAt": "2026-11-19T01:00:00Z",
			"updatedAt": updatedAt,
		})
		if err := os.WriteFile(filepath.Join(extConvDir, id+".meta"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeMeta("agy-conv-1", "Antigravity One", "2026-11-19T02:00:00Z")
	writeMeta("agy-conv-2", "Antigravity Two", "2026-11-19T03:00:00Z")

	svc, err := agentsvc.New(agentsvc.Options{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	svc.RegisterDriver(antigravity.NewDriver(antigravity.Options{Service: svc}))
	svc.TestSetKongCLIHomeDir(homeDir)
	t.Cleanup(func() { _ = svc.Close() })

	proj, _, err := svc.AddProject("Agy Repo", repoDir)
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	candidates, err := svc.ProviderExternalSessionsList(ctx, agentproto.EngineAntigravity, proj.ID, true)
	if err != nil {
		t.Fatalf("ProviderExternalSessionsList: %v", err)
	}
	if len(candidates) != 2 {
		t.Fatalf("expected 2 Antigravity candidates, got %+v", candidates)
	}
	if candidates[0].ThreadID != "agy-conv-2" || candidates[1].ThreadID != "agy-conv-1" {
		t.Fatalf("expected newest Antigravity conversation first, got %+v", candidates)
	}

	imported, snap, err := svc.ProviderExternalSessionsSync(ctx, agentproto.EngineAntigravity, proj.ID, true, []string{"agy-conv-1"})
	if err != nil {
		t.Fatalf("ProviderExternalSessionsSync: %v", err)
	}
	if imported != 1 {
		t.Fatalf("expected 1 imported Antigravity session, got %d", imported)
	}
	if !slices.ContainsFunc(snap.Sessions, func(s agentproto.Session) bool { return s.ActiveNativeThreadID() == "agy-conv-1" }) {
		t.Fatalf("expected agy-conv-1 to be imported")
	}
	if slices.ContainsFunc(snap.Sessions, func(s agentproto.Session) bool { return strings.TrimSpace(s.ActiveNativeThreadID()) == "agy-conv-2" }) {
		t.Fatalf("expected unselected agy-conv-2 not to be imported")
	}

	after, err := svc.ProviderExternalSessionsList(ctx, agentproto.EngineAntigravity, proj.ID, true)
	if err != nil {
		t.Fatalf("ProviderExternalSessionsList(after): %v", err)
	}
	for _, cand := range after {
		want := cand.ThreadID == "agy-conv-1"
		if cand.AlreadyImported != want {
			t.Fatalf("Antigravity candidate %s AlreadyImported=%v, want %v", cand.ThreadID, cand.AlreadyImported, want)
		}
	}
}

func TestExternalPathMatchingWindowsCaseInsensitive(t *testing.T) {
	if got := agentsvc.TestCanonicalPathKeyForOS(`C:\Users\dev`, "windows"); got != `c:\users\dev` {
		t.Fatalf("expected lowercase Windows path key, got %q", got)
	}
	if !agentsvc.TestEqualCleanPathsForOS(`F:\DeepFace`, `f:\deepface`, "windows") {
		t.Fatal("expected Windows path comparison to be case-insensitive")
	}
	if agentsvc.TestEqualCleanPathsForOS(`/Users/dev/Repo`, `/Users/dev/repo`, "darwin") {
		t.Fatal("expected darwin path comparison to remain case-sensitive")
	}
}

func TestListExternalClaudeTranscriptsHeadTailAndCache(t *testing.T) {
	stateDir := t.TempDir()
	claudeCfgDir := t.TempDir()
	repoOne := t.TempDir()
	repoTwo := t.TempDir()

	projSlug := filepath.Join(claudeCfgDir, "projects", "-large-demo")
	if err := os.MkdirAll(projSlug, 0o755); err != nil {
		t.Fatal(err)
	}

	largeID := "33333333-3333-4333-8333-333333333333"
	secondID := "44444444-4444-4444-8444-444444444444"
	largeFile := filepath.Join(projSlug, largeID+".jsonl")
	secondFile := filepath.Join(projSlug, secondID+".jsonl")

	var buf bytes.Buffer
	buf.WriteString(`{"type":"user","uuid":"u1","sessionId":"` + largeID + `","cwd":"` + filepath.ToSlash(repoOne) + `","message":{"role":"user","content":"Initial prompt"}}` + "\n")
	buf.WriteString(`{"type":"assistant","uuid":"a1","sessionId":"` + largeID + `","message":{"role":"assistant","model":"claude-sonnet-4-6","content":[{"type":"text","text":"Working"}]}}` + "\n")
	midLine := `{"type":"assistant","uuid":"a-mid","sessionId":"` + largeID + `","message":{"role":"assistant","content":[{"type":"text","text":"` + strings.Repeat("x", 64*1024) + `"}]}}` + "\n"
	for i := 0; i < 48; i++ {
		buf.WriteString(midLine)
	}
	buf.WriteString(`{"type":"summary","customTitle":"EOF Title"}` + "\n")
	if err := os.WriteFile(largeFile, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secondFile, []byte(
		`{"type":"user","uuid":"u2","sessionId":"`+secondID+`","cwd":"`+filepath.ToSlash(repoTwo)+`","message":{"role":"user","content":"Second repo prompt"}}`+"\n"+
			`{"type":"assistant","uuid":"a2","sessionId":"`+secondID+`","message":{"role":"assistant","model":"claude-opus-4-6","content":[{"type":"text","text":"Ready"}]}}`+"\n",
	), 0o644); err != nil {
		t.Fatal(err)
	}

	sums := claude.ListExternalClaudeTranscripts(claudeCfgDir, repoOne)
	if len(sums) != 1 || sums[0].SessionID != largeID || sums[0].Title != "EOF Title" || sums[0].Model != "claude-sonnet-4-6" {
		t.Fatalf("expected head+tail scan to extract cwd, model, and EOF customTitle, got %+v", sums)
	}

	// Second call hits the stat cache cleanly.
	cachedSums := claude.ListExternalClaudeTranscripts(claudeCfgDir, repoOne)
	if len(cachedSums) != 1 || cachedSums[0].Title != "EOF Title" {
		t.Fatalf("expected cached summary on second call, got %+v", cachedSums)
	}

	// Appending a new title invalidates the stat cache entry.
	f, err := os.OpenFile(largeFile, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, wErr := f.WriteString(`{"type":"summary","customTitle":"Renamed EOF Title"}` + "\n"); wErr != nil {
		_ = f.Close()
		t.Fatal(wErr)
	}
	_ = f.Close()
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(largeFile, future, future)

	updatedSums := claude.ListExternalClaudeTranscripts(claudeCfgDir, repoOne)
	if len(updatedSums) != 1 || updatedSums[0].Title != "Renamed EOF Title" {
		t.Fatalf("expected cache invalidation after append, got %+v", updatedSums)
	}

	// Multi-project scan (projectID == "") should discover sessions for both tracked projects.
	svc, err := agentsvc.New(agentsvc.Options{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	svc.RegisterDriver(claude.NewDriver(claude.Options{Service: svc}))
	t.Cleanup(func() { _ = svc.Close() })
	ctx := context.Background()
	cfgRaw, _ := json.Marshal(agentproto.ClaudeConfig{ConfigDir: claudeCfgDir})
	if _, err := svc.ProviderConfigure(ctx, agentproto.EngineClaude, cfgRaw); err != nil {
		t.Fatalf("ConfigureClaude: %v", err)
	}
	if _, _, err := svc.AddProject("RepoOne", repoOne); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.AddProject("RepoTwo", repoTwo); err != nil {
		t.Fatal(err)
	}
	allCands, err := svc.ProviderExternalSessionsList(ctx, agentproto.EngineClaude, "", false)
	if err != nil {
		t.Fatalf("ProviderExternalSessionsList(all): %v", err)
	}
	if len(allCands) != 2 {
		t.Fatalf("expected 2 Claude candidates across both projects, got %+v", allCands)
	}
}

func TestClaudeSelectiveReSyncRefreshesExistingSessionInPlace(t *testing.T) {
	stateDir := t.TempDir()
	claudeCfgDir := t.TempDir()
	repoDir := t.TempDir()

	projSlug := filepath.Join(claudeCfgDir, "projects", "-resync-demo")
	if err := os.MkdirAll(projSlug, 0o755); err != nil {
		t.Fatal(err)
	}
	sid := "55555555-5555-4555-8555-555555555555"
	jsonlPath := filepath.Join(projSlug, sid+".jsonl")
	initial := strings.Join([]string{
		`{"type":"user","uuid":"u1","sessionId":"` + sid + `","cwd":"` + filepath.ToSlash(repoDir) + `","timestamp":"2026-11-26T01:00:00Z","message":{"role":"user","content":"Initial question"}}`,
		`{"type":"assistant","uuid":"a1","parentUuid":"u1","sessionId":"` + sid + `","timestamp":"2026-11-26T01:00:05Z","message":{"role":"assistant","model":"claude-opus-4-6","content":[{"type":"text","text":"Initial answer"}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(jsonlPath, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}

	svc, err := agentsvc.New(agentsvc.Options{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(codex.NewDriver(codex.Options{Service: svc}))
	svc.RegisterDriver(claude.NewDriver(claude.Options{Service: svc}))
	t.Cleanup(func() { _ = svc.Close() })

	ctx := context.Background()
	cfgRaw, _ := json.Marshal(agentproto.ClaudeConfig{ConfigDir: claudeCfgDir})
	if _, err := svc.ProviderConfigure(ctx, agentproto.EngineClaude, cfgRaw); err != nil {
		t.Fatalf("ConfigureClaude: %v", err)
	}
	proj, _, err := svc.AddProject("Resync Repo", repoDir)
	if err != nil {
		t.Fatal(err)
	}

	imported, snap, err := svc.ProviderExternalSessionsSync(ctx, agentproto.EngineClaude, proj.ID, true, []string{sid})
	if err != nil || imported != 1 || len(snap.Sessions) != 1 {
		t.Fatalf("initial import failed: imported=%d sessions=%d err=%v", imported, len(snap.Sessions), err)
	}
	origSessID := snap.Sessions[0].ID

	// Append a compaction boundary and a second turn externally.
	appended := initial + strings.Join([]string{
		`{"type":"system","subtype":"compact_boundary","uuid":"cb1","parentUuid":null,"logicalParentUuid":"a1","sessionId":"` + sid + `","timestamp":"2026-11-26T02:00:00Z"}`,
		`{"type":"user","uuid":"u2","parentUuid":"cb1","sessionId":"` + sid + `","timestamp":"2026-11-26T02:01:00Z","message":{"role":"user","content":"Follow up after compact"}}`,
		`{"type":"assistant","uuid":"a2","parentUuid":"u2","sessionId":"` + sid + `","timestamp":"2026-11-26T02:01:05Z","message":{"role":"assistant","model":"claude-opus-4-6","content":[{"type":"text","text":"Follow up answer"}]}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(jsonlPath, []byte(appended), 0o644); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(jsonlPath, future, future)

	// Bulk sync (threadIDs == nil) must NOT re-import or duplicate existing sessions.
	bulkCount, bulkSnap, err := svc.ProviderExternalSessionsSync(ctx, agentproto.EngineClaude, proj.ID, false, nil)
	if err != nil || bulkCount != 0 || len(bulkSnap.Sessions) != 1 {
		t.Fatalf("expected bulk sync to skip existing session, got count=%d sessions=%d err=%v", bulkCount, len(bulkSnap.Sessions), err)
	}

	// Explicit selection sync must refresh the existing session in place.
	resynced, resyncSnap, err := svc.ProviderExternalSessionsSync(ctx, agentproto.EngineClaude, proj.ID, true, []string{sid})
	if err != nil {
		t.Fatalf("ProviderExternalSessionsSync(resync): %v", err)
	}
	if resynced != 1 {
		t.Fatalf("expected 1 refreshed session, got %d", resynced)
	}
	if len(resyncSnap.Sessions) != 1 || resyncSnap.Sessions[0].ID != origSessID || resyncSnap.Sessions[0].MessageCount != 2 {
		t.Fatalf("expected same session %s with MessageCount=2, got %+v", origSessID, resyncSnap.Sessions)
	}

	hyd, err := svc.HydrateSession(ctx, origSessID)
	if err != nil {
		t.Fatalf("HydrateSession: %v", err)
	}
	if len(hyd.Turns) != 2 {
		t.Fatalf("expected 2 hydrated turns after re-sync, got %d (%+v)", len(hyd.Turns), hyd.Turns)
	}
	if hyd.Turns[0].Items[0].Text != "Initial question" || hyd.Turns[1].Items[0].Text != "Follow up after compact" {
		t.Fatalf("unexpected turn texts after re-sync: %+v", hyd.Turns)
	}
	sawCompaction := false
	for _, it := range hyd.Turns[0].Items {
		if it.Kind == "compaction" {
			sawCompaction = true
		}
	}
	if !sawCompaction {
		t.Fatalf("expected compaction divider in turn 0, got %+v", hyd.Turns[0].Items)
	}

	cands, err := svc.ProviderExternalSessionsList(ctx, agentproto.EngineClaude, proj.ID, false)
	if err != nil || len(cands) != 1 || !cands[0].AlreadyImported {
		t.Fatalf("expected AlreadyImported=true after re-sync, got %+v err=%v", cands, err)
	}
}
