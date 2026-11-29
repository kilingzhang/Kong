//go:build !ios && !android

package agentsvc

import (
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeClaudeTranscriptForTest(t *testing.T, sessionID string, lines ...string) string {
	t.Helper()
	cfgDir := t.TempDir()
	projDir := filepath.Join(cfgDir, "projects", "-tmp-repo")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(projDir, sessionID+".jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return cfgDir
}

func TestReadClaudeTranscriptTurnsRestoresAttachedImageMedia(t *testing.T) {
	imagePath := filepath.Join(t.TempDir(), "paste-1795623019162591000.png")
	cfgDir := writeClaudeTranscriptForTest(t, "sess-image", strings.Join([]string{
		`{"type":"user","uuid":"u1","cwd":"/tmp/repo","message":{"role":"user","content":[`,
		`{"type":"image","source":{"type":"base64","media_type":"image/png","data":"iVBORw0KGgo="}},`,
		`{"type":"text","text":"这里有点丑啊 布局 ui 和整体不协调\n\nAttached files:\n- [Attached image is saved at: ` + imagePath + `]"}]}}`,
	}, ""))

	turns, _ := ReadClaudeTranscriptTurns(cfgDir, "sess-image")
	if len(turns) != 1 || len(turns[0].Items) != 1 {
		t.Fatalf("expected one user turn with one item, got %+v", turns)
	}
	item := turns[0].Items[0]
	if strings.Contains(item.Text, "Attached files:") || strings.Contains(item.Text, "Attached image is saved") {
		t.Fatalf("expected synthetic attachment prompt to be stripped from display text, got %q", item.Text)
	}
	if item.Text != "这里有点丑啊 布局 ui 和整体不协调" {
		t.Fatalf("unexpected restored user text: %q", item.Text)
	}
	if len(item.Media) != 1 {
		t.Fatalf("expected attached image media to be restored, got %+v", item.Media)
	}
	if item.Media[0].Kind != agentproto.MediaKindLocalImage || item.Media[0].Path != imagePath {
		t.Fatalf("unexpected restored media: %+v", item.Media[0])
	}
}

func TestReadClaudeTranscriptTurnsRestoresAttachmentOnlyMessages(t *testing.T) {
	imagePath := "/tmp/pasted-images/sess/paste-2.png"
	cfgDir := writeClaudeTranscriptForTest(t, "sess-media-only",
		`{"type":"user","uuid":"u1","cwd":"/tmp/repo","message":{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"iVBORw0KGgo="}},{"type":"text","text":"Attached files:\n- [Attached image is saved at: `+imagePath+`]"}]}}`)

	turns, _ := ReadClaudeTranscriptTurns(cfgDir, "sess-media-only")
	if len(turns) != 1 || len(turns[0].Items) != 1 {
		t.Fatalf("expected one user turn with one item, got %+v", turns)
	}
	item := turns[0].Items[0]
	if item.Text != "" {
		t.Fatalf("expected media-only user text to be empty, got %q", item.Text)
	}
	if len(item.Media) != 1 || item.Media[0].Path != imagePath {
		t.Fatalf("expected attachment-only media to be restored, got %+v", item.Media)
	}
}

func TestReadClaudeTranscriptTurnsRestoresFileAttachmentChips(t *testing.T) {
	cfgDir := writeClaudeTranscriptForTest(t, "sess-files",
		`{"type":"user","uuid":"u1","cwd":"/tmp/repo","message":{"role":"user","content":[{"type":"text","text":"检查这些文件\n\nAttached files:\n- [Attached PDF is saved at: /tmp/report.pdf]\n- /tmp/notes.txt (extracted text saved at: /tmp/notes.txt.sidecar)"}]}}`)

	turns, _ := ReadClaudeTranscriptTurns(cfgDir, "sess-files")
	if len(turns) != 1 || len(turns[0].Items) != 1 {
		t.Fatalf("expected one user turn with one item, got %+v", turns)
	}
	item := turns[0].Items[0]
	if item.Text != "检查这些文件" {
		t.Fatalf("unexpected restored user text: %q", item.Text)
	}
	if len(item.Media) != 2 {
		t.Fatalf("expected two restored file chips, got %+v", item.Media)
	}
	if item.Media[0].Path != "/tmp/report.pdf" || item.Media[1].Path != "/tmp/notes.txt" {
		t.Fatalf("unexpected restored file paths: %+v", item.Media)
	}
}

func TestReadClaudeTranscriptTurnsStripsAttachmentBlockBeforeCommandText(t *testing.T) {
	cfgDir := writeClaudeTranscriptForTest(t, "sess-command",
		`{"type":"user","uuid":"u1","cwd":"/tmp/repo","message":{"role":"user","content":[{"type":"text","text":"Compare this\n\nAttached files:\n- [Attached image is saved at: /tmp/shot.png]"},{"type":"text","text":"/review"}]}}`)

	turns, _ := ReadClaudeTranscriptTurns(cfgDir, "sess-command")
	if len(turns) != 1 || len(turns[0].Items) != 1 {
		t.Fatalf("expected one user turn with one item, got %+v", turns)
	}
	item := turns[0].Items[0]
	if item.Text != "Compare this\n\n/review" {
		t.Fatalf("unexpected restored user text: %q", item.Text)
	}
	if len(item.Media) != 1 || item.Media[0].Path != "/tmp/shot.png" {
		t.Fatalf("expected image media to survive command text, got %+v", item.Media)
	}
}
