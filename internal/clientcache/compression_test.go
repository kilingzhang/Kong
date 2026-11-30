package clientcache

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
)

func TestSnapshotCompressionKeepsZstdCompatibility(t *testing.T) {
	// Use a snapshot larger than both windows so the frames carry explicit
	// window sizes rather than using the single-segment format.
	type snapshot struct{ Text string }
	const line = "Build completed. 中文日志。\n"
	want := snapshot{Text: strings.Repeat(line, 1+(8<<20)/len(line))}
	oldEncoder, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1), zstd.WithEncoderLevel(zstd.SpeedDefault))
	if err != nil {
		t.Fatal(err)
	}
	defer oldEncoder.Close()
	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	old := oldEncoder.EncodeAll(raw, nil)
	var restored snapshot
	if err := unmarshalZstd(old, &restored); err != nil || restored != want {
		t.Fatalf("read existing snapshot: %v, restored %d of %d bytes", err, len(restored.Text), len(want.Text))
	}

	current, err := marshalZstd(want)
	if err != nil {
		t.Fatal(err)
	}
	var frame zstd.Header
	if err := frame.Decode(current); err != nil || frame.SingleSegment || frame.WindowSize > 4<<20 {
		t.Fatalf("expected a standard zstd frame with a window up to 4 MiB: window=%d, single=%v, error=%v", frame.WindowSize, frame.SingleSegment, err)
	}
	// The shared reader retains the original options, including support for
	// the larger frames already in client-cache.db.
	restored = snapshot{}
	if err := unmarshalZstd(current, &restored); err != nil || restored != want {
		t.Fatalf("read new snapshot: %v, restored %d of %d bytes", err, len(restored.Text), len(want.Text))
	}
}
