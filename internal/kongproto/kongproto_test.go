package kongproto

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
)

func TestChunkRoundTripAndLimits(t *testing.T) {
	payload := bytes.Repeat([]byte(`{"k":"value-0123456789"}`), 60000) // ~1.3 MB
	frames, err := EncodeChunkedFrames("ev-1", payload)
	if err != nil {
		t.Fatalf("EncodeChunkedFrames: %v", err)
	}
	if len(frames) < 3 {
		t.Fatalf("expected >=3 frames, got %d", len(frames))
	}
	var reasm ChunkReassembler
	var got []byte
	for i, raw := range frames {
		if len(raw) > MaxMessageBytes {
			t.Fatalf("frame %d exceeds MaxMessageBytes: %d", i, len(raw))
		}
		var cm ChunkMessage
		if err := json.Unmarshal(raw, &cm); err != nil {
			t.Fatalf("unmarshal chunk %d: %v", i, err)
		}
		out, done, err := reasm.Add(cm)
		if err != nil {
			t.Fatalf("reasm.Add(%d): %v", i, err)
		}
		if i < len(frames)-1 && done {
			t.Fatalf("unexpected early completion at frame %d", i)
		}
		if done {
			got = out
		}
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("reassembled payload mismatch: got %d want %d", len(got), len(payload))
	}

	if _, err := EncodeChunkedFrames("big", make([]byte, MaxChunkedMessageBytes+1)); !errors.Is(err, ErrChunkedMessageTooLarge) {
		t.Fatalf("expected ErrChunkedMessageTooLarge, got %v", err)
	}
}

func TestAPIErrorFormatting(t *testing.T) {
	err := NewAPIError(ErrCodeRefused, 403, "local unix required")
	if got := err.Error(); got != "refused (403): local unix required" {
		t.Fatalf("unexpected error string: %q", got)
	}
	var nilErr *APIError
	if nilErr.Error() != "" {
		t.Fatalf("expected empty string for nil APIError")
	}
}
