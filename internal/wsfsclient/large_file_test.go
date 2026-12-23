//go:build !ios && !android

package wsfsclient

import (
	"bytes"
	"context"
	"sync"
	"testing"
	"time"

	"kong/internal/kongproto"
)

// countingTransport answers one method after a round trip and counts how many
// of its requests are on the road together.
type countingTransport struct {
	*mockWSFSTransport
	method    string
	roundTrip time.Duration

	countMu      sync.Mutex
	n, now, most int
	// failFrom and failTo are the first and the last request that fail.
	failFrom, failTo int
	lastLongFirst    bool
}

func (r *countingTransport) Call(ctx context.Context, method string, in, out any) error {
	if method != r.method {
		return r.mockWSFSTransport.Call(ctx, method, in, out)
	}
	r.countMu.Lock()
	r.n++
	n := r.n
	r.now++
	r.most = max(r.most, r.now)
	failed := r.failFrom <= n && n <= r.failTo
	r.countMu.Unlock()
	defer func() {
		r.countMu.Lock()
		r.now--
		r.countMu.Unlock()
	}()
	if r.lastLongFirst && n%2 == 0 {
		time.Sleep(r.roundTrip / 2)
	} else {
		time.Sleep(r.roundTrip)
	}
	if failed {
		return kongproto.ErrDeadlineExceeded("no reply within the budget")
	}
	return r.mockWSFSTransport.Call(ctx, method, in, out)
}

func newCountingClient(t *testing.T, method string) (*Client, *countingTransport) {
	t.Helper()
	tr := &countingTransport{mockWSFSTransport: newMockWSFSTransport(), method: method, roundTrip: 40 * time.Millisecond}
	c := New(Options{Attachment: kongproto.WorkspaceAttachment{AttachmentID: "att-1"}, Transport: tr})
	t.Cleanup(func() { c.Close(false) })
	return c, tr
}

func numbered(size int) []byte {
	data := make([]byte, size)
	for i := range data {
		data[i] = byte(i*7/5 + i>>16)
	}
	return data
}

func TestLargeFileReadFromFrontToBackFetchesAhead(t *testing.T) {
	c, tr := newCountingClient(t, "wsfs.read_bulk")
	data := numbered(9*largePieceBytes + 100)
	tr.files["big.bin"] = data
	for range 2 {
		var got []byte
		for off := 0; off < len(data); off += 700_000 {
			part, eof, err := c.ReadAt(context.Background(), "big.bin", int64(off), 700_000)
			if err != nil || eof != (off+700_000 >= len(data)) {
				t.Fatalf("read at %d: eof %v, %v", off, eof, err)
			}
			got = append(got, part...)
		}
		if !bytes.Equal(got, data) {
			t.Fatal("the file read back differs")
		}
		c.large.mu.Lock()
		held := len(c.large.pieces)
		c.large.mu.Unlock()
		if held != 0 {
			t.Fatalf("%d pieces held after the end of the file", held)
		}
	}
	tr.countMu.Lock()
	defer tr.countMu.Unlock()
	if tr.n > 2*11 {
		t.Fatalf("%d requests to read 10 pieces twice", tr.n)
	}
	if tr.most < 2 || tr.most > largeAhead+1 {
		t.Fatalf("%d requests together, want 2 to %d", tr.most, largeAhead+1)
	}
}

func TestLargeFileReadHereAndThereFetchesNothingAhead(t *testing.T) {
	c, tr := newCountingClient(t, "wsfs.read_bulk")
	data := numbered(9 * largePieceBytes)
	tr.files["big.bin"] = data
	for _, off := range []int64{5 << 20, 1 << 20, 7 << 20} {
		got, _, err := c.ReadAt(context.Background(), "big.bin", off, 4096)
		if err != nil || !bytes.Equal(got, data[off:off+4096]) {
			t.Fatalf("read at %d: %v", off, err)
		}
	}
	if tr.n != 3 {
		t.Fatalf("%d requests for 3 reads", tr.n)
	}
}

// Pieces of the file as it was must not be joined to pieces of it as it is.
func TestLargeFileThatChangedIsReadAgain(t *testing.T) {
	c, tr := newCountingClient(t, "wsfs.read_bulk")
	tr.files["big.bin"] = numbered(6 * largePieceBytes)
	ctx := context.Background()
	for off := int64(0); off < 2<<20; off += 1 << 20 {
		if _, _, err := c.ReadAt(ctx, "big.bin", off, 1<<20); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(2 * tr.roundTrip)
	changed := bytes.Repeat([]byte{9}, 5*largePieceBytes)
	tr.mu.Lock()
	tr.files["big.bin"] = changed
	tr.mu.Unlock()
	c.cache.InvalidatePath("", "big.bin")
	got, _, err := c.ReadAt(ctx, "big.bin", 2<<20, 1<<20)
	if err != nil || !bytes.Equal(got, changed[:1<<20]) {
		t.Fatalf("a piece from before the change was served (%v)", err)
	}
}

func TestSavingSendsPiecesTogether(t *testing.T) {
	c, tr := newCountingClient(t, "wsfs.write")
	tr.lastLongFirst = true
	ctx := context.Background()
	data := numbered(5<<20 + 77)
	wb := c.NewWriteBuffer("out.bin", true, true, false, nil)
	for off := 0; off < len(data); off += 64 << 10 {
		if err := c.StageWrite(ctx, wb, int64(off), data[off:min(off+64<<10, len(data))]); err != nil {
			t.Fatal(err)
		}
		if got, want := wb.PendingExtent(), int64(min(off+64<<10, len(data))); got != want && got != 0 {
			t.Fatalf("pending extent %d after writing up to %d", got, want)
		}
	}
	if err := c.FlushWriteBuffer(ctx, wb); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(tr.files["out.bin"], data) {
		t.Fatal("the host has another content after the flush")
	}
	if tr.most != maxWritesAhead {
		t.Fatalf("%d pieces together, want %d", tr.most, maxWritesAhead)
	}
	if st, err := c.Stat(ctx, "out.bin"); err != nil || st.Size != int64(len(data)) || wb.PendingExtent() != 0 {
		t.Fatalf("size %d, %v, pending %d", st.Size, err, wb.PendingExtent())
	}
}

func TestAPieceThatWasLostIsReportedOrSentAgain(t *testing.T) {
	c, tr := newCountingClient(t, "wsfs.write")
	tr.failFrom, tr.failTo = 3, 3
	ctx := context.Background()
	data := numbered(4 << 20)
	wb := c.NewWriteBuffer("out.bin", true, true, false, nil)
	for off := 0; off < len(data); off += 512 << 10 {
		if err := c.StageWrite(ctx, wb, int64(off), data[off:off+512<<10]); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.FlushWriteBuffer(ctx, wb); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(tr.files["out.bin"], data) {
		t.Fatal("the flush succeeded without the lost piece")
	}

	// While pieces keep getting lost the flush must fail, and nothing may
	// be dropped.
	wb = c.NewWriteBuffer("two.bin", false, false, false, nil)
	tr.countMu.Lock()
	tr.failFrom, tr.failTo = tr.n+1, tr.n+2
	tr.countMu.Unlock()
	_ = c.StageWrite(ctx, wb, 0, data[:512<<10])
	if err := c.FlushWriteBuffer(ctx, wb); err == nil {
		t.Fatal("the flush succeeded without the piece")
	}
	if err := c.FlushWriteBuffer(ctx, wb); err != nil || !bytes.Equal(tr.files["two.bin"], data[:512<<10]) {
		t.Fatalf("the piece was dropped (%v)", err)
	}
}

func TestWritesToTheSamePlaceKeepTheirOrder(t *testing.T) {
	c, tr := newCountingClient(t, "wsfs.write")
	tr.lastLongFirst = true
	ctx := context.Background()
	wb := c.NewWriteBuffer("out.bin", false, false, false, nil)
	for i := range 6 {
		if err := c.StageWrite(ctx, wb, 0, bytes.Repeat([]byte{byte(i)}, 512<<10)); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.FlushWriteBuffer(ctx, wb); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(tr.files["out.bin"], bytes.Repeat([]byte{5}, 512<<10)) {
		t.Fatal("an earlier write came after a later one")
	}
}

// Replies arrive in any order; the size of a file is the newest one's.
func TestAnOlderReplyDoesNotSetTheSize(t *testing.T) {
	c, tr := newCountingClient(t, "none")
	tr.files["out.bin"] = make([]byte, 20)
	c.changed("", "out.bin", kongproto.WSFSStat{Kind: kongproto.WSFSKindFile, Size: 20}, 2, 2)
	c.changed("", "out.bin", kongproto.WSFSStat{Kind: kongproto.WSFSKindFile, Size: 10}, 1, 1)
	if st, err := c.Stat(context.Background(), "out.bin"); err != nil || st.Size != 20 {
		t.Fatalf("size %d, %v, want 20", st.Size, err)
	}
}
