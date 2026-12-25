package kongrpc

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestUploadThatWasCancelledFails(t *testing.T) {
	c := &Client{endpoint: "http://127.0.0.1:1"}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	clip := filepath.Join(t.TempDir(), "clip.mp4")
	if err := os.WriteFile(clip, []byte("R"), 0o600); err != nil {
		t.Fatal(err)
	}
	if path, err := c.UploadAttachmentFile(ctx, clip, "clip.mp4", "video/mp4"); err == nil {
		t.Fatalf("a cancelled upload gave %q", path)
	}
}
