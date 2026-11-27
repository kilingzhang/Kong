//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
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

func TestFSStatTreatsNotDirAndNameTooLongAsMissing(t *testing.T) {
	_, _, dir := startPhase1TestServer(t, Config{})
	sock := filepath.Join(dir, "s.sock")
	ep := "unix://" + sock

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cli, err := ConnectControl(ctx, ClientOptions{
		Config:      Config{StateDir: dir, SocketPath: sock, Endpoint: ep},
		Endpoint:    ep,
		ClientLabel: "fs-stat-missing-test",
		ClientKind:  "cli",
	})
	if err != nil {
		t.Fatalf("ConnectControl: %v", err)
	}
	defer cli.Close(ctx)

	regFile := filepath.Join(t.TempDir(), "regular.go")
	if err := os.WriteFile(regFile, []byte("package p\n"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	var out FSStatOutput
	if _, err := cli.Call(ctx, "fs.stat", FSStatInput{Path: filepath.Join(regFile, "nested")}, &out); err != nil {
		t.Fatalf("fs.stat ENOTDIR returned error instead of missing output: %v", err)
	}
	if out.Exists || out.Kind != "missing" {
		t.Fatalf("expected ENOTDIR path to report missing, got %+v", out)
	}

	longSeg := filepath.Join(dir, strings.Repeat("a", 5000))
	var outLong FSStatOutput
	if _, err := cli.Call(ctx, "fs.stat", FSStatInput{Path: longSeg}, &outLong); err != nil {
		t.Fatalf("fs.stat ENAMETOOLONG returned error instead of missing output: %v", err)
	}
	if outLong.Exists || outLong.Kind != "missing" {
		t.Fatalf("expected ENAMETOOLONG path to report missing, got %+v", outLong)
	}
}

type failingAfterNReader struct {
	data []byte
	pos  int
	fail int
}

func (r *failingAfterNReader) Read(p []byte) (int, error) {
	if r.pos >= r.fail {
		return 0, io.ErrUnexpectedEOF
	}
	rem := r.fail - r.pos
	if rem > len(p) {
		rem = len(p)
	}
	n := copy(p[:rem], r.data[r.pos:r.pos+rem])
	r.pos += n
	return n, nil
}

func TestResumableUploadRetainsPartOnDisconnectAndNoFallbackOnError(t *testing.T) {
	_, _, dir := startPhase1TestServer(t, Config{})
	sock := filepath.Join(dir, "s.sock")
	ep := "unix://" + sock

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cli, err := ConnectControl(ctx, ClientOptions{
		Config:      Config{StateDir: dir, SocketPath: sock, Endpoint: ep},
		Endpoint:    ep,
		ClientLabel: "resume-retention-test",
		ClientKind:  "cli",
	})
	if err != nil {
		t.Fatalf("ConnectControl: %v", err)
	}
	defer cli.Close(ctx)

	payload := bytes.Repeat([]byte("R"), 64*1024)
	uploadID := "20261126abcdef0123456789"
	hc, baseURL := cli.pooledMediaHTTPClient()
	u := baseURL + "/api/fs/upload?filename=clip.mp4&upload_id=" + uploadID + "&offset=0&final=1"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, &failingAfterNReader{data: payload, fail: 16 * 1024})
	if err != nil {
		t.Fatal(err)
	}
	req.ContentLength = int64(len(payload))
	cli.attachClientHTTPHeaders(req)
	if resp, dErr := hc.Do(req); dErr == nil {
		_ = resp.Body.Close()
		t.Fatal("expected aborted request body error")
	}

	off, err := cli.QueryNodeResumableUploadOffset(ctx, "", uploadID, "clip.mp4")
	if err != nil {
		t.Fatalf("QueryNodeResumableUploadOffset: %v", err)
	}
	if off == 0 {
		t.Fatal("expected partial .part bytes to be retained after disconnect with explicit upload_id, got offset 0")
	}

	// Transport/context error in tryBinaryUploadNode must NOT fall back to Base64 RPC.
	brokenCli := &Client{endpoint: "http://127.0.0.1:1"}
	cancelCtx, cancelNow := context.WithCancel(ctx)
	cancelNow()
	_, fallback, upErr := brokenCli.tryBinaryUploadNode(cancelCtx, "", "clip.mp4", "video/mp4", bytes.NewReader(payload))
	if fallback || upErr == nil {
		t.Fatalf("expected transport/canceled error without Base64 fallback, got fallback=%v err=%v", fallback, upErr)
	}
}
