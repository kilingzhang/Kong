//go:build !ios && !android

package acp

import (
	"encoding/base64"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kong/internal/agentsvc"
)

func TestBuildACPPromptBlocksIncludesMediaAndAttachments(t *testing.T) {
	dir := t.TempDir()
	imgBytes := []byte("\x89PNG\r\n\x1a\nfake-png")
	imgPath := filepath.Join(dir, "ui.png")
	if err := os.WriteFile(imgPath, imgBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	pdfPath := filepath.Join(dir, "report.pdf")
	if err := os.WriteFile(pdfPath, []byte("%PDF-1.4\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	req := agentsvc.ProviderTurnRequest{
		Prompt: "Inspect these",
		Media: []agentproto.MediaInput{
			{Kind: agentproto.MediaKindLocalImage, Path: imgPath, Name: "ui.png"},
		},
		Attachments: []string{imgPath, pdfPath},
		Mentions:    []agentproto.MentionInput{{Name: "report.pdf", Path: pdfPath}},
	}

	// With image capability enabled: image becomes inline base64 block, PDF becomes resource_link, no duplicates.
	blocks := buildACPPromptBlocks(req, "", acpPromptCaps{Image: true})
	if len(blocks) != 3 {
		t.Fatalf("expected 3 blocks (text + image + resource_link), got %d: %+v", len(blocks), blocks)
	}
	if blocks[1]["type"] != "image" || blocks[1]["mimeType"] != "image/png" || blocks[1]["data"] != base64.StdEncoding.EncodeToString(imgBytes) {
		t.Fatalf("unexpected image block: %+v", blocks[1])
	}
	if blocks[2]["type"] != "resource_link" || !strings.HasSuffix(blocks[2]["uri"].(string), "/report.pdf") {
		t.Fatalf("unexpected resource_link block: %+v", blocks[2])
	}

	// Without image capability: image falls back to resource_link + text reference.
	fallbackBlocks := buildACPPromptBlocks(req, "", acpPromptCaps{Image: false})
	if len(fallbackBlocks) != 3 {
		t.Fatalf("expected 3 fallback blocks, got %d: %+v", len(fallbackBlocks), fallbackBlocks)
	}
	if !strings.Contains(fallbackBlocks[0]["text"].(string), "[Image: "+imgPath+"]") {
		t.Fatalf("expected image path fallback in text block, got %q", fallbackBlocks[0]["text"])
	}
	if fallbackBlocks[1]["type"] != "resource_link" {
		t.Fatalf("expected resource_link for image fallback, got %+v", fallbackBlocks[1])
	}
}
