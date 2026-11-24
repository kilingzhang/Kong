//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestUploadAttachmentFileStreamsMultipleChunks(t *testing.T) {
	_, _, dir := startPhase1TestServer(t, Config{})
	sock := filepath.Join(dir, "s.sock")
	ep := "unix://" + sock

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cli, err := ConnectControl(ctx, ClientOptions{
		Config:      Config{StateDir: dir, SocketPath: sock, Endpoint: ep},
		Endpoint:    ep,
		ClientLabel: "upload-stream-test",
		ClientKind:  "cli",
	})
	if err != nil {
		t.Fatalf("ConnectControl: %v", err)
	}
	defer cli.Close(ctx)

	// Create a >2-chunk payload (~1.2 MiB) so UploadAttachmentFile exercises multi-chunk streaming.
	payload := make([]byte, maxUploadChunkBytes*2+12345)
	for i := range payload {
		payload[i] = byte((i*31 + 7) & 0xff)
	}
	srcPath := filepath.Join(t.TempDir(), "sample-clip.mp4")
	if err := os.WriteFile(srcPath, payload, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	remotePath, err := cli.UploadAttachmentFile(ctx, srcPath, "sample-clip.mp4", "video/mp4")
	if err != nil {
		t.Fatalf("UploadAttachmentFile: %v", err)
	}
	got, err := os.ReadFile(remotePath)
	if err != nil {
		t.Fatalf("ReadFile(%q): %v", remotePath, err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("uploaded payload mismatch: got %d bytes, want %d bytes", len(got), len(payload))
	}

	// Empty file upload also succeeds cleanly.
	emptyPath := filepath.Join(t.TempDir(), "empty.mov")
	if err := os.WriteFile(emptyPath, nil, 0o600); err != nil {
		t.Fatalf("WriteFile empty: %v", err)
	}
	remoteEmpty, err := cli.UploadAttachmentFile(ctx, emptyPath, "empty.mov", "video/quicktime")
	if err != nil {
		t.Fatalf("UploadAttachmentFile empty: %v", err)
	}
	emptyGot, err := os.ReadFile(remoteEmpty)
	if err != nil || len(emptyGot) != 0 {
		t.Fatalf("uploaded empty file got (%d bytes, err=%v), want 0", len(emptyGot), err)
	}
}

func TestDownloadFileStreamOverClientTransport(t *testing.T) {
	_, _, dir := startPhase1TestServer(t, Config{})
	sock := filepath.Join(dir, "s.sock")
	ep := "unix://" + sock

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cli, err := ConnectControl(ctx, ClientOptions{
		Config:      Config{StateDir: dir, SocketPath: sock, Endpoint: ep},
		Endpoint:    ep,
		ClientLabel: "download-stream-test",
		ClientKind:  "cli",
	})
	if err != nil {
		t.Fatalf("ConnectControl: %v", err)
	}
	defer cli.Close(ctx)

	payload := make([]byte, maxUploadChunkBytes+98765)
	for i := range payload {
		payload[i] = byte((i*17 + 3) & 0xff)
	}
	remoteVideo := filepath.Join(t.TempDir(), "mobile_demo.mp4")
	if err := os.WriteFile(remoteVideo, payload, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	var buf bytes.Buffer
	n, err := cli.DownloadFileStream(ctx, remoteVideo, &buf)
	if err != nil {
		t.Fatalf("DownloadFileStream: %v", err)
	}
	if n != int64(len(payload)) {
		t.Fatalf("downloaded %d bytes, want %d", n, len(payload))
	}
	if !bytes.Equal(buf.Bytes(), payload) {
		t.Fatal("downloaded payload mismatch")
	}
}
