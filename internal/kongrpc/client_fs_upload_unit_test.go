package kongrpc

import (
	"bytes"
	"context"
	"testing"
)

func TestTryBinaryUploadNodeCanceledNoBase64Fallback(t *testing.T) {
	payload := bytes.Repeat([]byte("R"), 64*1024)
	brokenCli := &Client{endpoint: "http://127.0.0.1:1"}
	cancelCtx, cancelNow := context.WithCancel(context.Background())
	cancelNow()
	_, fallback, upErr := brokenCli.tryBinaryUploadNode(cancelCtx, "", "clip.mp4", "video/mp4", bytes.NewReader(payload))
	if fallback || upErr == nil {
		t.Fatalf("expected transport/canceled error without Base64 fallback, got fallback=%v err=%v", fallback, upErr)
	}
}
