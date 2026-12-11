package sessionsearch

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeRolloutLine(t *testing.T, f *os.File, value any) {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(append(raw, '\n')); err != nil {
		t.Fatal(err)
	}
}

func TestIndexIngestsRolloutIncrementallyAndSearches(t *testing.T) {
	home := t.TempDir()
	threadID := "01a1ec6c-292f-76f1-9b23-f5620a133878"
	path := filepath.Join(home, "sessions", "2026", "12", "11", "rollout-2026-12-11T10-00-00-"+threadID+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	writeRolloutLine(t, f, map[string]any{"type": "session_meta", "payload": map[string]any{"session_id": threadID}})
	writeRolloutLine(t, f, map[string]any{"type": "turn_context", "payload": map[string]any{"turn_id": "t1"}})
	writeRolloutLine(t, f, map[string]any{"type": "response_item", "payload": map[string]any{
		"type": "message", "role": "user",
		"content": []map[string]any{{"type": "input_text", "text": "部署以后服务一直启动失败，帮我看看日志"}},
	}})
	writeRolloutLine(t, f, map[string]any{"type": "response_item", "payload": map[string]any{
		"type": "message", "role": "assistant", "phase": "commentary",
		"content": []map[string]any{{"type": "output_text", "text": "我先检查服务日志"}},
	}})
	writeRolloutLine(t, f, map[string]any{"type": "response_item", "payload": map[string]any{
		"type": "message", "role": "assistant", "phase": "final_answer",
		"content": []map[string]any{{"type": "output_text", "text": "已修正连接池配置并补充健康检查"}},
	}})
	writeRolloutLine(t, f, map[string]any{"type": "turn_context", "payload": map[string]any{"turn_id": "t2"}})
	writeRolloutLine(t, f, map[string]any{"type": "response_item", "payload": map[string]any{
		"type": "message", "role": "user",
		"content": []map[string]any{{"type": "input_text", "text": "再加一个回滚方案"}},
	}})
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	idx := New(Options{CodexHome: home, Now: time.Now})
	meta := Meta{
		ID: "sess-1", Title: "部署启动修复", NativeThreadID: threadID,
		ProjectName: "Kong", ProjectPath: "/Users/me/Kong", UpdatedAt: 100,
	}
	if !idx.IngestSession(meta) {
		t.Fatal("ingest reported no change")
	}
	outline, ok := idx.Outline("sess-1")
	if !ok || len(outline.Turns) != 2 {
		t.Fatalf("outline = %+v", outline)
	}
	if outline.Turns[0].Reply == "" {
		t.Fatalf("final assistant reply missing: %+v", outline.Turns[0])
	}
	if strings.Contains(outline.Turns[0].Reply, "我先检查") {
		t.Fatalf("commentary leaked into outline: %q", outline.Turns[0].Reply)
	}

	hits, indexed := idx.Search("回滚方案", []Meta{meta}, 10)
	if indexed != 1 || len(hits) != 1 {
		t.Fatalf("indexed=%d hits=%+v", indexed, hits)
	}
	if !strings.Contains(hits[0].Subtitle, "回滚") {
		t.Fatalf("subtitle = %q", hits[0].Subtitle)
	}

	f, err = os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	writeRolloutLine(t, f, map[string]any{"type": "turn_context", "payload": map[string]any{"turn_id": "t3"}})
	writeRolloutLine(t, f, map[string]any{"type": "response_item", "payload": map[string]any{
		"type": "message", "role": "user",
		"content": []map[string]any{{"type": "input_text", "text": "把迁移脚本也补上"}},
	}})
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if !idx.IngestSession(meta) {
		t.Fatal("second ingest reported no change")
	}
	outline, _ = idx.Outline("sess-1")
	if len(outline.Turns) != 3 {
		t.Fatalf("turns after append = %d", len(outline.Turns))
	}
}

func TestShouldSkipSemanticUsesTitleMatch(t *testing.T) {
	metas := []Meta{{ID: "s1", Title: "部署失败排查"}}
	hits := []Hit{{SessionID: "s1", Score: 1, Evidence: "部署失败排查"}}
	if !ShouldSkipSemantic("部署失败", hits, metas) {
		t.Fatal("title-covered query should skip semantic search")
	}
	if ShouldSkipSemantic("数据库迁移", nil, metas) {
		t.Fatal("unrelated query should not skip semantic search")
	}
}

func TestSearchMatchesSessionAndNativeThreadIDs(t *testing.T) {
	idx := New(Options{})
	meta := Meta{
		ID:             "sess-abc123",
		Title:          "Unrelated title",
		NativeThreadID: "01a1ec6c-292f-76f1-9b23-f5620a133878",
	}
	for _, query := range []string{"sess-abc123", "01a1ec6c-292f"} {
		hits, _ := idx.Search(query, []Meta{meta}, 10)
		if len(hits) != 1 || hits[0].SessionID != meta.ID {
			t.Fatalf("query %q hits = %+v", query, hits)
		}
	}
}
