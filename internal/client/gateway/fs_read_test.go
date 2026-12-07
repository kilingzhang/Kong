package gateway_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"kong/internal/client/gateway"
	"kong/internal/kongrpc"
)

// fsReadHost answers fs.read the way kongd does: it reads limit+1 bytes to
// report truncation and sends text as UTF-8, anything else as base64.
type fsReadHost struct {
	content  []byte
	delay    time.Duration
	inflight atomic.Int32
	maxSeen  atomic.Int32
	calls    atomic.Int32
}

func (h *fsReadHost) call(_ context.Context, _ string, method string, params, out any) (uint64, error) {
	if method != "fs.read" {
		return 0, nil
	}
	h.calls.Add(1)
	n := h.inflight.Add(1)
	defer h.inflight.Add(-1)
	for {
		m := h.maxSeen.Load()
		if n <= m || h.maxSeen.CompareAndSwap(m, n) {
			break
		}
	}
	time.Sleep(h.delay)
	in := params.(kongrpc.FSReadInput)
	o := out.(*kongrpc.FSReadOutput)
	total := int64(len(h.content))
	o.Size = total
	if in.Offset >= total {
		o.EOF = true
		return 1, nil
	}
	end := min(total, in.Offset+int64(in.Limit)+1)
	chunk := h.content[in.Offset:end]
	o.Truncated = len(chunk) > in.Limit
	if o.Truncated {
		chunk = chunk[:in.Limit]
	}
	o.EOF = !o.Truncated && in.Offset+int64(len(chunk)) >= total
	if utf8.Valid(chunk) {
		o.Encoding, o.Content = "utf8", string(chunk)
	} else {
		o.Encoding, o.Content = "base64", base64.StdEncoding.EncodeToString(chunk)
	}
	return 1, nil
}

func newFSReadManager(h *fsReadHost) *gateway.Manager {
	rt := gateway.NewRuntime()
	rt.Client = &stubGatewayClient{connected: true, callFn: h.call}
	return gateway.NewManager(gateway.ManagerConfig{RT: &rt})
}

func TestReadNodeFileBytesMatchesFileAcrossChunkBoundaries(t *testing.T) {
	const chunk = 512 << 10
	sizes := []int{0, 10, chunk - 1, chunk, chunk + 1, 3 * chunk, 4 * chunk, 4*chunk + 1, 10 * chunk}
	for _, size := range sizes {
		content := make([]byte, size)
		for i := range content {
			content[i] = byte('a' + i%26)
		}
		if size > 3 {
			content[size/3] = 0xff // force a base64 chunk somewhere
		}
		for _, maxBytes := range []int64{2 << 20, 8 << 20} {
			h := &fsReadHost{content: content}
			raw, total, truncated, err := newFSReadManager(h).ReadNodeFileBytes(context.Background(), "local", "/f", maxBytes)
			if err != nil {
				t.Fatalf("size %d max %d: %v", size, maxBytes, err)
			}
			want := content[:min(int64(size), maxBytes)]
			if !bytes.Equal(raw, want) {
				t.Fatalf("size %d max %d: got %d bytes, want %d", size, maxBytes, len(raw), len(want))
			}
			if total != int64(size) {
				t.Fatalf("size %d max %d: total = %d", size, maxBytes, total)
			}
			if wantTrunc := int64(size) > maxBytes; truncated != wantTrunc {
				t.Fatalf("size %d max %d: truncated = %v, want %v", size, maxBytes, truncated, wantTrunc)
			}
		}
	}
}

func TestReadNodeFileBytesRequestsLaterChunksTogether(t *testing.T) {
	content := bytes.Repeat([]byte("0123456789abcdef"), (2<<20)/16)
	h := &fsReadHost{content: content, delay: 20 * time.Millisecond}
	start := time.Now()
	raw, _, truncated, err := newFSReadManager(h).ReadNodeFileBytes(context.Background(), "local", "/f", 2<<20)
	elapsed := time.Since(start)
	if err != nil || truncated || !bytes.Equal(raw, content) {
		t.Fatalf("read = %d bytes truncated=%v err=%v", len(raw), truncated, err)
	}
	if h.calls.Load() != 4 {
		t.Fatalf("fs.read calls = %d, want 4 chunks", h.calls.Load())
	}
	if h.maxSeen.Load() < 3 {
		t.Fatalf("max chunks in flight = %d, want the 3 chunks after the first together", h.maxSeen.Load())
	}
	// One round trip for the first chunk, one for the rest.
	if elapsed > 70*time.Millisecond {
		t.Fatalf("2 MiB read took %v, want about two round trips", elapsed)
	}
}

func TestReadNodeFileBytesFollowsAFileThatGrowsMidRead(t *testing.T) {
	h := &fsReadHost{content: bytes.Repeat([]byte("x"), 600<<10)}
	var once sync.Once
	rt := gateway.NewRuntime()
	rt.Client = &stubGatewayClient{connected: true, callFn: func(ctx context.Context, nodeID, method string, params, out any) (uint64, error) {
		seq, err := h.call(ctx, nodeID, method, params, out)
		// The file doubles after the first reply reported its size.
		once.Do(func() { h.content = bytes.Repeat([]byte("x"), 1200<<10) })
		return seq, err
	}}
	mgr := gateway.NewManager(gateway.ManagerConfig{RT: &rt})
	raw, total, truncated, err := mgr.ReadNodeFileBytes(context.Background(), "local", "/f", 2<<20)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) != 1200<<10 || total != 1200<<10 || truncated {
		t.Fatalf("read %d bytes total=%d truncated=%v, want the grown file", len(raw), total, truncated)
	}
}
