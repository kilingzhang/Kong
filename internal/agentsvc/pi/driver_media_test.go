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
