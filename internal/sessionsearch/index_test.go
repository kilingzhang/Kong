package sessionsearch

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/klauspost/compress/zstd"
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

// writeTestRollout writes one user turn per prompt to a rollout file for
// threadID under home, compressing it with zstd when compressed is set.
func writeTestRollout(t *testing.T, home, threadID string, compressed bool, prompts ...string) string {
	t.Helper()
	name := "rollout-2026-12-11T10-00-00-" + threadID + ".jsonl"
	if compressed {
		name += ".zst"
	}
	path := filepath.Join(home, "sessions", "2026", "12", "11", name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	for i, prompt := range prompts {
		for _, value := range []any{
			map[string]any{"type": "turn_context", "payload": map[string]any{"turn_id": threadID + "-t" + strconv.Itoa(i)}},
			map[string]any{"type": "response_item", "payload": map[string]any{
				"type": "message", "role": "user",
				"content": []map[string]any{{"type": "input_text", "text": prompt}},
			}},
		} {
			raw, err := json.Marshal(value)
			if err != nil {
				t.Fatal(err)
			}
			buf.Write(append(raw, '\n'))
		}
	}
	data := buf.Bytes()
	if compressed {
		enc, err := zstd.NewWriter(nil)
		if err != nil {
			t.Fatal(err)
		}
		data = enc.EncodeAll(data, nil)
		_ = enc.Close()
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestIngestOfAnUnchangedSessionChangesNothing guards the background pass that
// revisits every session: a session whose rollouts did not grow must not bump
// the revision, which keys the search cache, nor mark the snapshot for saving.
func TestIngestOfAnUnchangedSessionChangesNothing(t *testing.T) {
	home := t.TempDir()
	threadID := "01a1ec6c-292f-76f1-9b23-f5620a133878"
	path := writeTestRollout(t, home, threadID, false, "first question about deploys")
	saves := 0
	idx := New(Options{CodexHome: home, Save: func(Snapshot) error { saves++; return nil }})
	meta := Meta{ID: "sess-1", NativeThreadID: threadID, UpdatedAt: 1}
	if !idx.IngestSession(meta) {
		t.Fatal("first ingest reported no change")
	}
	_ = idx.save()
	rev, savedBefore := idx.Revision(), saves
	for range 3 {
		if idx.IngestSession(meta) {
			t.Fatal("an unchanged rollout must not report a change")
		}
	}
	if idx.Revision() != rev {
		t.Fatalf("revision moved from %d to %d without new lines", rev, idx.Revision())
	}
	if err := idx.save(); err != nil || saves != savedBefore {
		t.Fatalf("an unchanged index was saved again (saves %d -> %d, err %v)", savedBefore, saves, err)
	}

	// The rollout grows after discovery cached its size. The new turn is read
	// incrementally, and the next pass is quiet again instead of mistaking the
	// stale size for a truncated file.
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	writeRolloutLine(t, f, map[string]any{"type": "turn_context", "payload": map[string]any{"turn_id": "t-later"}})
	writeRolloutLine(t, f, map[string]any{"type": "response_item", "payload": map[string]any{
		"type": "message", "role": "user",
		"content": []map[string]any{{"type": "input_text", "text": "second question about rollbacks"}},
	}})
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if !idx.IngestSession(meta) {
		t.Fatal("appended lines were not ingested")
	}
	if idx.IngestSession(meta) {
		t.Fatal("the pass after an append must not rebuild or report a change")
	}
	if outline, _ := idx.Outline("sess-1"); len(outline.Turns) != 2 {
		t.Fatalf("turns = %+v, want both questions", outline.Turns)
	}
}

// TestRebuildKeepsTurnsOfEveryCompressedSegment covers a session with two
// threads whose rollouts are both compressed. When one of them is rewritten,
// the rebuild must parse the unchanged one again rather than drop its turns.
func TestRebuildKeepsTurnsOfEveryCompressedSegment(t *testing.T) {
	home := t.TempDir()
	first := "01a1ec6c-292f-76f1-9b23-f5620a133878"
	second := "02b2fd7d-393f-87f2-ac34-a6731b244989"
	writeTestRollout(t, home, first, true, "alpha question")
	secondPath := writeTestRollout(t, home, second, true, "beta question")
	idx := New(Options{CodexHome: home})
	meta := Meta{ID: "sess-1", NativeThreadID: second, ThreadIDs: []string{first}, UpdatedAt: 1}
	if !idx.IngestSession(meta) {
		t.Fatal("first ingest reported no change")
	}
	if outline, _ := idx.Outline("sess-1"); len(outline.Turns) != 2 {
		t.Fatalf("turns = %+v, want one per thread", outline.Turns)
	}

	writeTestRollout(t, home, second, true, "beta question", "gamma question")
	later := time.Now().Add(time.Minute)
	if err := os.Chtimes(secondPath, later, later); err != nil {
		t.Fatal(err)
	}
	if !idx.IngestSession(meta) {
		t.Fatal("a rewritten compressed rollout was not ingested")
	}
	outline, _ := idx.Outline("sess-1")
	var users []string
	for _, turn := range outline.Turns {
		users = append(users, turn.User)
	}
	joined := strings.Join(users, " | ")
	for _, want := range []string{"alpha", "beta", "gamma"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("turns after rebuild = %q, missing %q", joined, want)
		}
	}
}

// TestIndexRestsBetweenSearches covers an hour after a single search while a
// chat goes on: the index follows it for a while, saves now and then, and
// then neither reads nor writes until the next search, which finds the rest.
func TestIndexRestsBetweenSearches(t *testing.T) {
	home := t.TempDir()
	threadID := "01a1ec6c-292f-76f1-9b23-f5620a133878"
	path := writeTestRollout(t, home, threadID, false, "first question about deploys")
	metas := []Meta{{ID: "sess-1", NativeThreadID: threadID, UpdatedAt: 1}}
	synctest.Test(t, func(t *testing.T) {
		var saved Snapshot
		saves := 0
		idx := New(Options{CodexHome: home, Save: func(s Snapshot) error {
			saves, saved = saves+1, s
			return nil
		}})
		ask := func(i int) {
			t.Helper()
			f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			writeRolloutLine(t, f, map[string]any{"type": "turn_context", "payload": map[string]any{"turn_id": "t" + strconv.Itoa(i)}})
			writeRolloutLine(t, f, map[string]any{"type": "response_item", "payload": map[string]any{
				"type": "message", "role": "user",
				"content": []map[string]any{{"type": "input_text", "text": "question " + strconv.Itoa(i)}},
			}})
		}
		idx.Warm(metas)
		synctest.Wait()
		if idx.Indexed(metas) != 1 {
			t.Fatal("the search did not start reading")
		}
		for i := range 20 {
			ask(i)
			time.Sleep(time.Minute)
			synctest.Wait()
		}
		rev, savesSoFar := idx.Revision(), saves
		if savesSoFar == 0 || savesSoFar > 4 {
			t.Fatalf("saved %d times in the 20 minutes after a search, want a few", savesSoFar)
		}
		if outline, _ := idx.Outline("sess-1"); len(saved.Outlines) != 1 || len(saved.Outlines[0].Turns) != len(outline.Turns) {
			t.Fatal("the index went to rest with outlines it had not saved")
		}
		for i := range 40 {
			ask(20 + i)
			time.Sleep(time.Minute)
			synctest.Wait()
		}
		if idx.Revision() != rev || saves != savesSoFar {
			t.Fatalf("a resting index went on working: revision %d to %d, saves %d to %d", rev, idx.Revision(), savesSoFar, saves)
		}

		idx.Warm(metas)
		synctest.Wait()
		if idx.Revision() == rev {
			t.Fatal("the next search did not read what is new")
		}
		if err := idx.Close(); err != nil || saves != savesSoFar+1 {
			t.Fatalf("closing saved %d times, want once (err %v)", saves-savesSoFar, err)
		}
		if err := idx.Close(); err != nil || saves != savesSoFar+1 {
			t.Fatal("an index without changes was saved again")
		}
		synctest.Wait()
	})
}
