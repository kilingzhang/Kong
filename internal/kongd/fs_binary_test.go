//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// TestFileIsSentByVersionAndPart asks for a file as the file view does: its
// beginning, what follows that, and later only whether it changed.
func TestFileIsSentByVersionAndPart(t *testing.T) {
	_, _, dir := startPhase1TestServer(t, daemonctl.Config{})
	sock := filepath.Join(dir, "s.sock")
	endpoint := "unix://" + sock
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	client, err := kongrpc.ConnectControl(ctx, kongrpc.ClientOptions{
		Config:      daemonctl.Config{StateDir: dir, SocketPath: sock, Endpoint: endpoint},
		Endpoint:    endpoint,
		ClientLabel: "file-parts-test",
		ClientKind:  "cli",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close(ctx)
	read := func(ask kongrpc.FileAsk) (string, kongrpc.FileSent, error) {
		var got bytes.Buffer
		sent, err := client.ReadNodeFile(ctx, ask, &got)
		return got.String(), sent, err
	}

	text := strings.Repeat("one line of a long log\n", 20_000)
	path := writeTestFile(t, filepath.Join(t.TempDir(), "long.log"), text)
	size := int64(len(text))
	head, sent, err := read(kongrpc.FileAsk{Path: path, First: 1000})
	if err != nil || head != text[:1000] || sent.Size != size || sent.Tag == "" {
		t.Fatalf("beginning: %d bytes, %+v, %v", len(head), sent, err)
	}
	version := sent.Tag
	rest, sent, err := read(kongrpc.FileAsk{Path: path, From: 1000})
	if err != nil || head+rest != text || sent.Tag != version {
		t.Fatalf("rest: %d bytes, %+v, %v", len(rest), sent, err)
	}
	if part, sent, err := read(kongrpc.FileAsk{Path: path, From: 1000, First: 23}); err != nil || part != text[1000:1023] || sent.Size != size {
		t.Fatalf("a part: %q, %+v, %v", part, sent, err)
	}
	if part, sent, err := read(kongrpc.FileAsk{Path: path, From: size + 5}); err != nil || part != "" || sent.Size != size {
		t.Fatalf("after the end: %q, %+v, %v", part, sent, err)
	}
	if got, sent, err := read(kongrpc.FileAsk{Path: path, Known: version}); err != nil || got != "" || !sent.Unchanged || sent.Tag != version {
		t.Fatalf("unchanged: %d bytes, %+v, %v", len(got), sent, err)
	}

	// Another text of the same length, a moment later.
	changed := "ONE" + text[3:]
	writeTestFile(t, path, changed)
	if got, sent, err := read(kongrpc.FileAsk{Path: path, Known: version}); err != nil || got != changed || sent.Unchanged || sent.Tag == version {
		t.Fatalf("changed: %d bytes, %+v, %v", len(got), sent, err)
	}

	for asked, want := range map[string]string{
		filepath.Dir(path):                         kongproto.ErrCodeBadRequest,
		filepath.Join(filepath.Dir(path), "other"): kongproto.ErrCodeNotFound,
		testPipe(t): kongproto.ErrCodeBadRequest,
	} {
		_, _, err := read(kongrpc.FileAsk{Path: asked})
		if apiErr, ok := kongproto.AsAPIError(err); !ok || apiErr.Code != want {
			t.Fatalf("%s: %v, want %s", asked, err, want)
		}
	}
}

// TestSmallPictureIsSentByVersion: a chat checks its pictures again and again,
// and one that did not change is not sent again.
func TestSmallPictureIsSentByVersion(t *testing.T) {
	_, _, dir := startPhase1TestServer(t, daemonctl.Config{})
	sock := filepath.Join(dir, "s.sock")
	endpoint := "unix://" + sock
	client, err := kongrpc.ConnectControl(t.Context(), kongrpc.ClientOptions{
		Config:   daemonctl.Config{StateDir: dir, SocketPath: sock, Endpoint: endpoint},
		Endpoint: endpoint, ClientLabel: "small-picture-test", ClientKind: "cli",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close(t.Context())
	path := writeTestFile(t, filepath.Join(t.TempDir(), "shot.png"), string(makeLargeTestPNG(t, 1500, 900)))
	var first, second bytes.Buffer
	meta, _, err := client.DownloadImagePreview(t.Context(), kongrpc.ImageAsk{Path: path, MaxSide: 400}, &first)
	if err != nil || !meta.IsPreview || meta.Tag == "" || meta.Unchanged {
		t.Fatalf("first: %+v, %v", meta, err)
	}
	meta, _, err = client.DownloadImagePreview(t.Context(), kongrpc.ImageAsk{Path: path, MaxSide: 400, Known: meta.Tag}, &second)
	if err != nil || !meta.Unchanged || second.Len() != 0 {
		t.Fatalf("again: %+v, %d bytes, %v", meta, second.Len(), err)
	}

	// A picture that only its own program can read, and that is large, is not
	// sent in vain.
	path = writeTestFile(t, filepath.Join(t.TempDir(), "photo.heic"), strings.Repeat("raw", fsImagePreviewMaxOriginalBytes/3+1))
	second.Reset()
	_, _, err = client.DownloadImagePreview(t.Context(), kongrpc.ImageAsk{Path: path, MaxSide: 400}, &second)
	if apiErr, ok := kongproto.AsAPIError(err); !ok || apiErr.Code != kongproto.ErrCodeTooLarge || second.Len() != 0 {
		t.Fatalf("a large picture that cannot be made smaller: %v, %d bytes", err, second.Len())
	}
}
