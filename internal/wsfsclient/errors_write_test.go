//go:build !ios && !android

package wsfsclient

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"kong/internal/kongproto"
)

func TestClassifyErrorNamesWhyAnOperationFailed(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		err  error
		want ErrorKind
	}{
		{"nil", nil, ErrorKindOther},
		{"not found", errors.New("open foo.txt: no such file or directory"), ErrorKindNotFound},
		{"a path with a colon", errors.New("open permissions/notes-exist.md: is a directory"), ErrorKindIsDirectory},
		{"host without the method", kongproto.NewAPIError(kongproto.ErrCodeMethodNotFound, 404, "unknown method"), ErrorKindUnsupported},
		{"host too old for the method", kongproto.NewAPIError(kongproto.ErrCodeUnsupportedByPeer, 501, "peer does not serve wsfs.setattr"), ErrorKindUnsupported},
		{"link lost", kongproto.NewAPIError(kongproto.ErrCodeLinkLost, 503, "host away"), ErrorKindLinkDown},
		{"host offline", errors.New(`workspace host "host-a" is offline`), ErrorKindLinkDown},
		{"timed out", context.DeadlineExceeded, ErrorKindLinkDown},
		{"read only root", os.ErrPermission, ErrorKindPermission},
		{"too large", errors.New("write payload exceeds 8388608 bytes"), ErrorKindTooLarge},
		{"no space", errors.New("write: no space left on device"), ErrorKindNoSpace},
		{"directory not empty", errors.New("remove: directory not empty"), ErrorKindNotEmpty},
		{"scan storm", ErrScanStorm, ErrorKindBusy},
		{"other", errors.New("something else"), ErrorKindOther},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassifyError(tc.err); got != tc.want {
				t.Fatalf("ClassifyError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestLeaseErrorsAreToldApart(t *testing.T) {
	t.Parallel()
	expired := kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "workspace attachment lease expired")
	gone := kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, "workspace attachment lease not found")
	if !IsLeaseExpired(expired) {
		t.Fatal("an expired lease must be recognized")
	}
	if IsLeaseExpired(gone) || IsLeaseExpired(nil) {
		t.Fatal("only a refused request about the lease running out counts as expired")
	}
	// The same sentence with another code belongs to something else.
	if IsLeaseExpired(kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "lease expired")) {
		t.Fatal("the code decides as much as the sentence")
	}
	// A request that names a file is not about the lease.
	if IsLeaseExpired(errors.New("open notes/lease expired.md: no such file or directory")) {
		t.Fatal("a path must not make a request look like an expired lease")
	}
	replaced := kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "workspace capability token rejected")
	if !isLeaseGone(gone) || !isLeaseGone(replaced) || isLeaseGone(expired) || isLeaseGone(nil) {
		t.Fatal("only a lease the host does not have counts as gone")
	}
	if !isLeaseGone(errors.New("workspace attachment lease not found")) {
		t.Fatal("the host's own sentence must be recognized")
	}
}

func TestFlushWriteBufferKeepsWhatItCouldNotSend(t *testing.T) {
	t.Parallel()
	tr := newMockWSFSTransport()
	cli := newRecoveryClient(tr, nil)
	defer cli.Close(false)
	ctx := context.Background()

	wb := cli.NewWriteBuffer("notes.txt", true, true, false, nil)
	if err := cli.StageWrite(ctx, wb, 0, []byte("aaaa")); err != nil {
		t.Fatal(err)
	}
	if err := cli.StageWrite(ctx, wb, 10, []byte("bbbb")); err != nil {
		t.Fatal(err)
	}

	// The first request fails: both ranges, and the create and truncate
	// flags, are still waiting.
	tr.mu.Lock()
	tr.failWriteCall = tr.writeCalls + 1
	tr.mu.Unlock()
	if err := cli.FlushWriteBuffer(ctx, wb); err == nil {
		t.Fatal("FlushWriteBuffer must report that the host did not take the write")
	}
	if got := wb.PendingExtent(); got != 14 {
		t.Fatalf("pending extent = %d, want 14", got)
	}
	wb.mu.Lock()
	create, truncate := wb.create, wb.truncate
	wb.mu.Unlock()
	if !create || !truncate {
		t.Fatalf("create, truncate = %v, %v; both must be asked for again", create, truncate)
	}

	// The second range fails after the first is on the host: only the
	// second is still waiting, and nothing is sent twice.
	tr.mu.Lock()
	tr.failWriteCall = tr.writeCalls + 2
	tr.mu.Unlock()
	if err := cli.FlushWriteBuffer(ctx, wb); err == nil {
		t.Fatal("FlushWriteBuffer must report that the host did not take the second range")
	}
	if got := wb.PendingExtent(); got != 14 {
		t.Fatalf("pending extent = %d, want 14", got)
	}
	tr.mu.Lock()
	onHost := string(tr.files["notes.txt"])
	tr.mu.Unlock()
	if onHost != "aaaa" {
		t.Fatalf("host file = %q, want %q", onHost, "aaaa")
	}

	// With the host answering again, what is left goes out.
	if err := cli.FlushWriteBuffer(ctx, wb); err != nil {
		t.Fatalf("FlushWriteBuffer: %v", err)
	}
	if got := wb.PendingExtent(); got != 0 {
		t.Fatalf("pending extent = %d, want 0", got)
	}
	tr.mu.Lock()
	onHost = string(tr.files["notes.txt"])
	tr.mu.Unlock()
	if want := "aaaa" + strings.Repeat("\x00", 6) + "bbbb"; onHost != want {
		t.Fatalf("host file = %q, want %q", onHost, want)
	}
}
