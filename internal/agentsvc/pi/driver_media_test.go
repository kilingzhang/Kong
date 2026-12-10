//go:build !ios && !android

package pi

import (
	"encoding/base64"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"testing"

	"kong/internal/agentsvc"
)

func TestEncodePiPromptImagesHandlesLocalImageAndInfersMime(t *testing.T) {
	dir := t.TempDir()
	jpgBytes := []byte("\xff\xd8\xff\xe0fake-jpeg")
	jpgPath := filepath.Join(dir, "photo.jpg")
	if err := os.WriteFile(jpgPath, jpgBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	pngBytes := []byte("\x89PNG\r\n\x1a\nfake-png")
	pngPath := filepath.Join(dir, "clip.png")
	if err := os.WriteFile(pngPath, pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	imgs := encodePiPromptImages(agentsvc.ProviderTurnRequest{
		Media: []agentproto.MediaInput{
			{Kind: agentproto.MediaKindLocalImage, Path: jpgPath, Name: "photo.jpg"},
		},
		Attachments: []string{jpgPath, pngPath},
	})
	if len(imgs) != 2 {
		t.Fatalf("expected 2 deduplicated images, got %d: %+v", len(imgs), imgs)
	}
	if imgs[0]["mimeType"] != "image/jpeg" || imgs[0]["data"] != base64.StdEncoding.EncodeToString(jpgBytes) {
		t.Fatalf("unexpected jpeg image payload: %+v", imgs[0])
	}
	if imgs[1]["mimeType"] != "image/png" || imgs[1]["data"] != base64.StdEncoding.EncodeToString(pngBytes) {
		t.Fatalf("unexpected png image payload: %+v", imgs[1])
	}
}

func TestEncodePiPromptImagesBoundsAndSniff(t *testing.T) {
	dir := t.TempDir()

	oversized := filepath.Join(dir, "too-big.png")
	f, err := os.Create(oversized)
	if err != nil {
		t.Fatalf("create oversized file: %v", err)
	}
	if err := f.Truncate(maxPiInlineImageBytes + 1); err != nil {
		_ = f.Close()
		t.Fatalf("truncate oversized file: %v", err)
	}
	_ = f.Close()

	// Valid PNG magic header without any file extension; MIME must be sniffed from content.
	pngPayload := append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, make([]byte, 32)...)
	noExtPath := filepath.Join(dir, "clipboard-shot")
	if err := os.WriteFile(noExtPath, pngPayload, 0o600); err != nil {
		t.Fatalf("write extensionless png: %v", err)
	}

	imgs := encodePiPromptImages(agentsvc.ProviderTurnRequest{
		Media: []agentproto.MediaInput{
			{Kind: agentproto.MediaKindLocalImage, Path: oversized},
			{Kind: agentproto.MediaKindLocalImage, Path: noExtPath},
		},
	})
	if len(imgs) != 1 {
		t.Fatalf("encoded %d images (oversized should be skipped), got %+v", len(imgs), imgs)
	}
	if imgs[0]["mimeType"] != "image/png" || imgs[0]["data"] != base64.StdEncoding.EncodeToString(pngPayload) {
		t.Fatalf("unexpected sniffed image payload: %+v", imgs[0])
	}
}
