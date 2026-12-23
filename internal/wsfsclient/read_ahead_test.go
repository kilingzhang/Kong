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

// roadTransport answers after a round trip and counts the requests that are on
// the road together.
type roadTransport struct {
	*mockWSFSTransport
	roundTrip time.Duration

	countMu  sync.Mutex
	reads    int
	now, max int
	// lose is how many of the next reads get no answer.
	lose int
}

func (r *roadTransport) Call(ctx context.Context, method string, in, out any) error {
	if method != "wsfs.read" {
		return r.mockWSFSTransport.Call(ctx, method, in, out)
	}
	r.countMu.Lock()
	r.reads++
	r.now++
	r.max = max(r.max, r.now)
	lost := r.lose > 0
	if lost {
		r.lose--
	}
	r.countMu.Unlock()
	defer func() {
		r.countMu.Lock()
		r.now--
		r.countMu.Unlock()
	}()
	time.Sleep(r.roundTrip)
	if lost {
		return kongproto.ErrDeadlineExceeded("no reply within the budget")
	}
	return r.mockWSFSTransport.Call(ctx, method, in, out)
}

func newRoadClient(t *testing.T, size int) (*Client, *roadTransport, []byte) {
	t.Helper()
	tr := &roadTransport{mockWSFSTransport: newMockWSFSTransport(), roundTrip: 40 * time.Millisecond}
	data := make([]byte, size)
	for i := range data {
		data[i] = byte(i * 7 / 5)
	}
	tr.files["pic.png"] = data
	c := New(Options{Attachment: kongproto.WorkspaceAttachment{AttachmentID: "att-1"}, Transport: tr})
	t.Cleanup(func() { c.Close(false) })
	return c, tr, data
}

func TestReadAsksForPiecesTogether(t *testing.T) {
	c, tr, data := newRoadClient(t, 5*pieceBytes/2)
	got, eof, err := c.ReadAt(context.Background(), "pic.png", 0, len(data))
	if err != nil || !eof || !bytes.Equal(got, data) {
		t.Fatalf("read %d bytes, eof %v, err %v", len(got), eof, err)
	}
	if tr.reads != 3 || tr.max != 3 {
		t.Fatalf("%d requests, %d together, want 3 together", tr.reads, tr.max)
	}
}

func TestReadFromFrontToBackFetchesAhead(t *testing.T) {
	c, tr, data := newRoadClient(t, 12*pieceBytes+100)
	var got []byte
	for off := 0; off < len(data); off += 512 << 10 {
		part, _, err := c.ReadAt(context.Background(), "pic.png", int64(off), 512<<10)
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, part...)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("read %d bytes, want the file's %d", len(got), len(data))
	}
	tr.countMu.Lock()
	defer tr.countMu.Unlock()
	if tr.reads != 13 {
		t.Fatalf("%d requests for 13 pieces: a piece was asked for twice or not at all", tr.reads)
	}
	if tr.max < 4 || tr.max > maxPieceFetches {
		t.Fatalf("%d requests together, want 4 to %d", tr.max, maxPieceFetches)
	}
}

// A program that looks at the start of a file wants no more of it.
func TestReadOfTheStartFetchesNothingAhead(t *testing.T) {
	c, tr, _ := newRoadClient(t, 12*pieceBytes)
	if _, _, err := c.ReadAt(context.Background(), "pic.png", 0, 4096); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * tr.roundTrip)
	tr.countMu.Lock()
	defer tr.countMu.Unlock()
	if tr.reads != 1 {
		t.Fatalf("%d requests for the first 4 KiB, want 1", tr.reads)
	}
}

func TestReadIsRepeatedOnceAfterAStall(t *testing.T) {
	c, tr, data := newRoadClient(t, 1000)
	tr.lose = 1
	got, _, err := c.ReadAt(context.Background(), "pic.png", 0, len(data))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("one lost request failed the read: %v", err)
	}
	c.cache.Clear()
	tr.lose = 2
	if _, _, err := c.ReadAt(context.Background(), "pic.png", 0, len(data)); ClassifyError(err) != ErrorKindLinkDown {
		t.Fatalf("a host that does not answer gave %v", err)
	}
}

// A piece that left before a write must not serve a read after it.
func TestReadAfterAWriteDoesNotJoinAnOlderPiece(t *testing.T) {
	c, tr, _ := newRoadClient(t, pieceBytes)
	old := c.fetchPiece("pic.png", 0, c.pieces.slots, false)
	time.Sleep(tr.roundTrip / 4)
	c.cache.InvalidatePath("", "pic.png")
	if c.fetchPiece("pic.png", 0, c.pieces.slots, false) == old {
		t.Fatal("joined a request that left before the change")
	}
}
