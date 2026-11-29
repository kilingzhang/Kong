//go:build !ios && !android

package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestRecordSessionWithFakeCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fake CLI fixture is POSIX-only")
	}
	workDir := t.TempDir()
	fakeCLI := filepath.Join(t.TempDir(), "fake-claude")
	script := `#!/bin/sh
while IFS= read -r line; do
  case "$line" in
    *'"subtype":"initialize"'*)
      printf '%s\n' '{"type":"control_response","response":{"request_id":"rec-init-1","subtype":"success","response":{"session_id":"fake-sess-rec-1"}}}'
      ;;
    *'"type":"user"'*)
      printf '%s\n' '{"type":"system","subtype":"init","cwd":"'"$PWD"'","model":"claude-sonnet-4-6","session_id":"fake-sess-rec-1"}'
      printf '%s\n' '{"type":"control_request","request_id":"perm-1","request":{"subtype":"can_use_tool","tool_name":"Write","tool_use_id":"toolu_1","input":{"file_path":"'"$PWD"'/a.txt"}}}'
      ;;
    *'"type":"control_response"'*)
      printf '%s\n' '{"type":"assistant","message":{"id":"msg_1","model":"claude-sonnet-4-6","content":[{"type":"text","text":"done"}]},"session_id":"fake-sess-rec-1"}'
      printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"done","session_id":"fake-sess-rec-1"}'
      ;;
  esac
done
`
	if err := os.WriteFile(fakeCLI, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	outPath := filepath.Join(t.TempDir(), "claude_transcript.ndjson")
	entries, err := recordSession(ctx, recordConfig{
		Scenario:       "fake_write",
		ExecutablePath: fakeCLI,
		Model:          "claude-sonnet-4-6",
		PermissionMode: "auto",
		Cwd:            workDir,
		OutPath:        outPath,
		Prompts:        []string{"write a.txt"},
	})
	if err != nil {
		t.Fatalf("recordSession failed: %v", err)
	}
	if err := writeTranscript(outPath, entries); err != nil {
		t.Fatalf("writeTranscript failed: %v", err)
	}

	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if strings.Contains(text, workDir) {
		t.Fatalf("expected temp workspace path %q to be redacted in output", workDir)
	}
	if !strings.Contains(text, "/tmp/claude-replay-fake_write") {
		t.Fatalf("expected canonical replay path in output: %s", text)
	}

	var types []string
	for _, ln := range strings.Split(strings.TrimSpace(text), "\n") {
		var e recordedEntry
		if err := json.Unmarshal([]byte(ln), &e); err != nil {
			t.Fatalf("invalid jsonl line: %v", err)
		}
		types = append(types, e.Type+":"+e.Label)
	}
	joined := strings.Join(types, ",")
	for _, want := range []string{
		"transcript_start:",
		"expect_outbound:query.open",
		"expect_outbound:prompt.offer:1",
		"emit_inbound:permission.request:Write",
		"expect_outbound:permission.response:Write",
		"emit_inbound:result",
		"runtime_exit:",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing recorded entry %q in %s", want, joined)
		}
	}
}
