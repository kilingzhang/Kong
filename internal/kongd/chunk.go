package kongd

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
)

var errChunkedMessageTooLarge = errors.New("chunked message exceeds MaxChunkedMessageBytes")

// encodeChunkedFrames splits an oversized serialized JSON control message into
// ChunkMessage envelopes whose encoded sizes each stay well below MaxMessageBytes.
func encodeChunkedFrames(id string, encoded []byte) ([][]byte, error) {
	if len(encoded) == 0 {
		return nil, errors.New("empty chunked payload")
	}
	if len(encoded) > MaxChunkedMessageBytes {
		return nil, errChunkedMessageTooLarge
	}
	total := (len(encoded) + chunkRawSliceBytes - 1) / chunkRawSliceBytes
	if total < 2 {
		total = 2
	}
	sliceLen := (len(encoded) + total - 1) / total
	if sliceLen > chunkRawSliceBytes {
		sliceLen = chunkRawSliceBytes
		total = (len(encoded) + sliceLen - 1) / sliceLen
	}
	frames := make([][]byte, 0, total)
	for i := 0; i < total; i++ {
		start := i * sliceLen
		end := min(start+sliceLen, len(encoded))
		chunk := ChunkMessage{
			Type:  "chunk",
			ID:    id,
			Index: i,
			Total: total,
			Data:  base64.StdEncoding.EncodeToString(encoded[start:end]),
		}
		raw, err := json.Marshal(chunk)
		if err != nil {
			return nil, err
		}
		if len(raw) > MaxMessageBytes {
			return nil, fmt.Errorf("encoded chunk %d/%d (%d bytes) exceeds MaxMessageBytes", i, total, len(raw))
		}
		frames = append(frames, raw)
	}
	return frames, nil
}

type chunkAssembly struct {
	total     int
	received  int
	totalSize int
	parts     [][]byte
}

// chunkReassembler reassembles inbound ChunkMessage frames on a single
// control connection read loop.
type chunkReassembler struct {
	inflight   map[string]*chunkAssembly
	totalBytes int
}

func (r *chunkReassembler) add(msg ChunkMessage) ([]byte, bool, error) {
	if msg.ID == "" || msg.Total < 2 || msg.Index < 0 || msg.Index >= msg.Total {
		return nil, false, errors.New("invalid chunk metadata")
	}
	maxChunks := (MaxChunkedMessageBytes+chunkRawSliceBytes-1)/chunkRawSliceBytes + 2
	if msg.Total > maxChunks {
		return nil, false, errChunkedMessageTooLarge
	}
	decoded, err := base64.StdEncoding.DecodeString(msg.Data)
	if err != nil {
		return nil, false, fmt.Errorf("invalid chunk base64: %w", err)
	}
	if r.inflight == nil {
		r.inflight = make(map[string]*chunkAssembly)
	}
	asm, exists := r.inflight[msg.ID]
	if !exists {
		if len(r.inflight) >= maxConcurrentChunkAssemblies {
			return nil, false, errors.New("too many concurrent chunked messages")
		}
		asm = &chunkAssembly{
			total: msg.Total,
			parts: make([][]byte, msg.Total),
		}
		r.inflight[msg.ID] = asm
	} else if asm.total != msg.Total {
		r.drop(msg.ID)
		return nil, false, errors.New("mismatched chunk total")
	}

	if asm.parts[msg.Index] != nil {
		// Duplicate chunk index; drop malformed transfer.
		r.drop(msg.ID)
		return nil, false, errors.New("duplicate chunk index")
	}
	if asm.totalSize+len(decoded) > MaxChunkedMessageBytes || r.totalBytes+len(decoded) > MaxChunkedMessageBytes*2 {
		r.drop(msg.ID)
		return nil, false, errChunkedMessageTooLarge
	}
	asm.parts[msg.Index] = decoded
	asm.received++
	asm.totalSize += len(decoded)
	r.totalBytes += len(decoded)

	if asm.received < asm.total {
		return nil, false, nil
	}

	out := make([]byte, 0, asm.totalSize)
	for _, p := range asm.parts {
		out = append(out, p...)
	}
	r.drop(msg.ID)
	return out, true, nil
}

func (r *chunkReassembler) drop(id string) {
	if asm, ok := r.inflight[id]; ok {
		r.totalBytes = max(0, r.totalBytes-asm.totalSize)
		delete(r.inflight, id)
	}
}
