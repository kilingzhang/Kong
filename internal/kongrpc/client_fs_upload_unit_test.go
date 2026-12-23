package kongrpc

import (
	"bytes"
	"context"
	"testing"
)

func TestUploadThatWasCancelledFails(t *testing.T) {
	c := &Client{endpoint: "http://127.0.0.1:1"}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if path, err := c.upload(ctx, "", "clip.mp4", "video/mp4", bytes.NewReader([]byte("R"))); err == nil {
		t.Fatalf("a cancelled upload gave %q", path)
	}
}
