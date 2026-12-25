//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"io"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestUploadAttachmentFileStreamsMultipleChunks(t *testing.T) {
	_, _, dir := startPhase1TestServer(t, daemonctl.Config{})
	sock := filepath.Join(dir, "s.sock")
	ep := "unix://" + sock

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config:      daemonctl.Config{StateDir: dir, SocketPath: sock, Endpoint: ep},
		Endpoint:    ep,
		ClientLabel: "upload-stream-test",
		ClientKind:  "cli",
	})
	if err != nil {
		t.Fatalf("ConnectControl: %v", err)
	}
	defer cli.Close(ctx)

	// Create a >2-chunk payload (~1.2 MiB) so UploadAttachmentFile exercises multi-chunk streaming.
	payload := make([]byte, (512<<10)*2+12345)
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
	_, _, dir := startPhase1TestServer(t, daemonctl.Config{})
	sock := filepath.Join(dir, "s.sock")
	ep := "unix://" + sock

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config:      daemonctl.Config{StateDir: dir, SocketPath: sock, Endpoint: ep},
		Endpoint:    ep,
		ClientLabel: "download-stream-test",
		ClientKind:  "cli",
	})
	if err != nil {
		t.Fatalf("ConnectControl: %v", err)
	}
	defer cli.Close(ctx)

	payload := make([]byte, (512<<10)+98765)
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
	_, _, dir := startPhase1TestServer(t, daemonctl.Config{})
	sock := filepath.Join(dir, "s.sock")
	ep := "unix://" + sock

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config:      daemonctl.Config{StateDir: dir, SocketPath: sock, Endpoint: ep},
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

	var out kongrpc.FSStatOutput
	if err := cli.Call(ctx, "fs.stat", kongrpc.FSStatInput{Path: filepath.Join(regFile, "nested")}, &out); err != nil {
		t.Fatalf("fs.stat ENOTDIR returned error instead of missing output: %v", err)
	}
	if out.Exists || out.Kind != "missing" {
		t.Fatalf("expected ENOTDIR path to report missing, got %+v", out)
	}

	longSeg := filepath.Join(dir, strings.Repeat("a", 5000))
	var outLong kongrpc.FSStatOutput
	if err := cli.Call(ctx, "fs.stat", kongrpc.FSStatInput{Path: longSeg}, &outLong); err != nil {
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

func TestUnfinishedUploadIsKeptForSomeDays(t *testing.T) {
	srv, _, dir := startPhase1TestServer(t, daemonctl.Config{})
	sock := filepath.Join(dir, "s.sock")
	ep := "unix://" + sock

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config:      daemonctl.Config{StateDir: dir, SocketPath: sock, Endpoint: ep},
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
	hc, baseURL := cli.HTTPClient(10 * time.Second)
	u := baseURL + "/api/fs/upload?filename=clip.mp4&upload_id=" + uploadID + "&offset=0&final=1"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, &failingAfterNReader{data: payload, fail: 16 * 1024})
	if err != nil {
		t.Fatal(err)
	}
	req.ContentLength = int64(len(payload))
	cli.PrepareNodeHTTPRequest(req)
	if resp, dErr := hc.Do(req); dErr == nil {
		_ = resp.Body.Close()
		t.Fatal("expected aborted request body error")
	}

	arrived := func() string {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodHead, baseURL+"/api/fs/upload?filename=clip.mp4&upload_id="+uploadID, nil)
		if err != nil {
			t.Fatal(err)
		}
		cli.PrepareNodeHTTPRequest(req)
		resp, err := hc.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.Header.Get(kongproto.HeaderUploadOffset)
	}
	if got := arrived(); got == "0" || got == "" {
		t.Fatalf("what arrived before the disconnect was not kept: offset %q", got)
	}

	// Files of messages that were never sent go after some days, finished ones
	// stay, whatever they are called.
	path, err := cli.UploadAttachmentBytes(ctx, "movie.part", "", payload)
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-unfinishedUploadsKept - time.Hour)
	parts, err := filepath.Glob(filepath.Join(srv.uploadsDir(), "*", "*"+uploadPartExt))
	if err != nil || len(parts) != 1 {
		t.Fatalf("unfinished uploads: %v, %v", parts, err)
	}
	srv.dropUnfinishedUploads(time.Now())
	if arrived() == "0" {
		t.Fatal("an upload of today was dropped")
	}
	for _, f := range []string{path, parts[0]} {
		if err := os.Chtimes(f, old, old); err != nil {
			t.Fatal(err)
		}
	}
	srv.dropUnfinishedUploads(time.Now())
	if got := arrived(); got != "0" {
		t.Fatalf("an old unfinished upload is still there: offset %q", got)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("a finished upload was dropped: %v", err)
	}
}

// brokenRoad closes the first connection that carried its bytes, once, or
// calls off instead when it is set.
type brokenRoad struct {
	left atomic.Int64
	sent atomic.Int64
	off  func()
}

type brokenRoadConn struct {
	net.Conn
	road *brokenRoad
}

func (c brokenRoadConn) Write(p []byte) (int, error) {
	before := c.road.left.Add(-int64(len(p))) + int64(len(p))
	if before > 0 && before < int64(len(p)) && c.road.off != nil {
		c.road.off()
	} else if before > 0 && before < int64(len(p)) {
		n, _ := c.Conn.Write(p[:before])
		c.road.sent.Add(int64(n))
		_ = c.Conn.Close()
		return n, net.ErrClosed
	}
	n, err := c.Conn.Write(p)
	c.road.sent.Add(int64(n))
	return n, err
}

// TestUploadGoesOnWhereItBrokeOff also covers a file that travels while its
// message is still being written, and is finished when the message is sent.
func TestUploadGoesOnWhereItBrokeOff(t *testing.T) {
	_, _, dir := startPhase1TestServer(t, daemonctl.Config{})
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	road := &brokenRoad{}
	road.left.Store(1 << 40)
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{CustomDial: func(ctx context.Context) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, "unix", filepath.Join(dir, "s.sock"))
		return brokenRoadConn{conn, road}, err
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close(context.Background())
	content := make([]byte, 3<<20)
	for i := range content {
		content[i] = byte(i * i >> 7)
	}
	local := filepath.Join(t.TempDir(), "photo.jpg")
	if err := os.WriteFile(local, content, 0o600); err != nil {
		t.Fatal(err)
	}

	up := kongrpc.NewFileUpload("", local, "photo.jpg", "image/jpeg")
	road.sent.Store(0)
	road.left.Store(2 << 20)
	if _, err := cli.SendUpload(ctx, up, false); err != nil {
		t.Fatalf("a broken road ended the upload: %v", err)
	}
	if sent := road.sent.Load(); sent > int64(len(content))*3/2 {
		t.Fatalf("%d bytes were sent for a file of %d: it began again", sent, len(content))
	}
	road.sent.Store(0)
	var path string
	for range 2 { // the reply to the first may be lost
		if path, err = cli.SendUpload(ctx, up, true); err != nil {
			t.Fatal(err)
		}
	}
	if sent := road.sent.Load(); sent > 4<<10 {
		t.Fatalf("finishing sent %d bytes", sent)
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, content) {
		t.Fatalf("the file arrived with %d of %d bytes: %v", len(got), len(content), err)
	}
	if filepath.Ext(path) != ".jpg" {
		t.Fatalf("finished as %s", path)
	}
}

// A file taken out of a message while it travels stops at once. It is thrown
// away on the other computer, or goes on when it is put back.
func TestUploadThatWasCalledOff(t *testing.T) {
	srv, _, dir := startPhase1TestServer(t, daemonctl.Config{})
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	road := &brokenRoad{}
	cli, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{CustomDial: func(ctx context.Context) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, "unix", filepath.Join(dir, "s.sock"))
		return brokenRoadConn{conn, road}, err
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close(context.Background())
	content := bytes.Repeat([]byte("0123456789abcdef"), 24<<20/16)
	local := filepath.Join(t.TempDir(), "clip.mov")
	if err := os.WriteFile(local, content, 0o600); err != nil {
		t.Fatal(err)
	}
	unfinished := func() []string {
		parts, _ := filepath.Glob(filepath.Join(srv.uploadsDir(), "*", "*"+uploadPartExt))
		return parts
	}
	sendHalf := func() *kongrpc.FileUpload {
		t.Helper()
		up := kongrpc.NewFileUpload("", local, "clip.mov", "video/quicktime")
		sending, off := context.WithCancel(ctx)
		defer off()
		road.off = off
		road.sent.Store(0)
		road.left.Store(4 << 20)
		if _, err := cli.SendUpload(sending, up, false); err == nil {
			t.Fatal("the upload went on although it was called off")
		}
		if sent := road.sent.Load(); sent > 12<<20 {
			t.Fatalf("%d MiB of a file of %d MiB were sent after the first 4", sent>>20, len(content)>>20)
		}
		waitCond(t, 5*time.Second, "what arrived", func() bool { return len(unfinished()) == 1 })
		return up
	}

	up := sendHalf()
	road.sent.Store(0)
	path, err := cli.SendUpload(ctx, up, true)
	if err != nil {
		t.Fatal(err)
	}
	if sent := road.sent.Load(); sent >= int64(len(content)) {
		t.Fatalf("%d bytes were sent after it was put back: it began again", sent)
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, content) {
		t.Fatalf("the file arrived with %d of %d bytes: %v", len(got), len(content), err)
	}

	if err := cli.DropUpload(ctx, sendHalf()); err != nil {
		t.Fatal(err)
	}
	if parts := unfinished(); len(parts) != 0 {
		t.Fatalf("still there after it was thrown away: %v", parts)
	}
	// What is finished stays: a message shows it.
	if err := cli.DropUpload(ctx, up); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("a finished file was thrown away: %v", err)
	}
}
