//go:build !ios && !android

package agentsvc

import (
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestTurnMediaHelpersUnit(t *testing.T) {
	for _, imgPath := range []string{"a.png", "b.JPG", " c.jpeg ", "d.gif", "e.webp", "f.bmp", "g.tif", "h.TIFF"} {
		if !agentproto.IsImageAttachmentExt(imgPath) {
			t.Fatalf("expected IsImageAttachmentExt(%q) == true", imgPath)
		}
	}
	for _, nonImg := range []string{"vector.svg", "clip.mp3", "doc.pdf", "main.go", ""} {
		if agentproto.IsImageAttachmentExt(nonImg) {
			t.Fatalf("expected IsImageAttachmentExt(%q) == false", nonImg)
		}
	}
	for _, audPath := range []string{"a.wav", "b.MP3", "c.m4a", "d.aac", "e.ogg", "f.oga", "g.flac", "h.webm", "i.opus", "j.mpga", "k.mpeg"} {
		if !agentproto.IsAudioAttachmentExt(audPath) {
			t.Fatalf("expected IsAudioAttachmentExt(%q) == true", audPath)
		}
	}
	for _, nonAud := range []string{"photo.png", "vector.svg", "notes.txt", ""} {
		if agentproto.IsAudioAttachmentExt(nonAud) {
			t.Fatalf("expected IsAudioAttachmentExt(%q) == false", nonAud)
		}
	}

	rawMedia := []agentproto.MediaInput{
		{Path: "/tmp/dir/../shot.png", Detail: " HIGH ", Name: "Screenshot"},
		{URL: "https://cdn.example.com/pic.png?w=800", Detail: "low"},
		{FileID: "file-img-1", Detail: "invalid"},
		{URL: "data:audio/wav;base64,UklGRg==", Name: "Inline clip", DurationMs: 1200, MimeType: "audio/wav"},
		{URL: "https://cdn.example.com/voice.mp3?token=abc"},
		{Path: "/tmp/voice.m4a", Detail: "high", DurationMs: 2500, MimeType: "audio/mp4"},
		{Path: "/tmp/vector.svg"},
		{Path: "/tmp/shot.png"},
	}
	rawAttachments := []string{
		"/tmp/shot.png",
		"/tmp/vector.svg",
		"/tmp/extra.wav",
		"/tmp/dir/../main.go",
	}
	cleanAtts, cleanMedia := normalizeMediaAndAttachments(rawAttachments, rawMedia)
	if len(cleanMedia) != 9 {
		t.Fatalf("expected 9 deduplicated media items, got %d: %+v", len(cleanMedia), cleanMedia)
	}
	wantAtts := []string{"/tmp/shot.png", "/tmp/voice.m4a", "/tmp/vector.svg", "/tmp/extra.wav", "/tmp/main.go"}
	if !slices.Equal(cleanAtts, wantAtts) {
		t.Fatalf("cleanAttachments=%v, want %v", cleanAtts, wantAtts)
	}

	tmp := t.TempDir()
	rolloutSingle := filepath.Join(tmp, "rollout-tps-single.jsonl")
	singleLines := []string{
		`{"timestamp":"2026-11-15T23:00:00.000Z","type":"event_msg","payload":{"type":"task_started","turn_id":"t-1"}}`,
		`{"timestamp":"2026-11-15T23:00:02.500Z","type":"token_usage_record","payload":{"thread_id":"thr-1"}}`,
		`{"timestamp":"2026-11-15T23:00:02.520Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":1000,"cached_input_tokens":800,"output_tokens":100,"reasoning_output_tokens":20,"total_tokens":1100},"last_token_usage":{"input_tokens":1000,"cached_input_tokens":800,"output_tokens":100,"reasoning_output_tokens":20,"total_tokens":1100},"model_context_window":475000}}}`,
	}
	if err := os.WriteFile(rolloutSingle, []byte(strings.Join(singleLines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if singleSnap := readRolloutLatestTokenUsage(rolloutSingle); singleSnap == nil || singleSnap.LastOutputTokens != 100 || singleSnap.TokensPerSecond != 0 {
		t.Fatalf("expected rollout recovery to keep counters and leave TPS unset, got %+v", singleSnap)
	}
	rolloutZero := filepath.Join(tmp, "rollout-tps-zero.jsonl")
	zeroLine := `{"timestamp":"2026-11-15T23:20:00.000Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":50000,"cached_input_tokens":40000,"output_tokens":500,"reasoning_output_tokens":0,"total_tokens":50500},"last_token_usage":{"input_tokens":0,"cached_input_tokens":0,"output_tokens":0,"reasoning_output_tokens":0,"total_tokens":0},"model_context_window":475000}}}`
	if err := os.WriteFile(rolloutZero, []byte(zeroLine+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if zeroSnap := readRolloutLatestTokenUsage(rolloutZero); zeroSnap == nil || zeroSnap.TotalTokens != 50500 || zeroSnap.TokensPerSecond != 0 {
		t.Fatalf("expected zero-last rollout snapshot to keep counters and TPS=0, got %+v", zeroSnap)
	}

	mdNorm, mdAdd, mdDel, _ := NormalizeFileChangeDiffForPathWithLimit("", "add", "- first item\n- second item\n", false, maxItemOutputBytes)
	if mdAdd != 2 || mdDel != 0 || mdNorm != "@@ -0,0 +1,2 @@\n+- first item\n+- second item" {
		t.Fatalf("markdown list add = (+%d -%d) %q", mdAdd, mdDel, mdNorm)
	}
}
