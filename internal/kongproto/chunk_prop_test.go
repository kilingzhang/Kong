package kongproto

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// propChunkPayload fills size bytes from a xorshift stream so large payloads
// do not have to be drawn byte by byte.
func propChunkPayload(size int, seed uint64) []byte {
	out := make([]byte, size)
	x := seed | 1
	for i := range out {
		x ^= x << 13
		x ^= x >> 7
		x ^= x << 17
		out[i] = byte(x)
	}
	return out
}

func propDecodeChunkFrames(t interface{ Fatalf(string, ...any) }, id string, frames [][]byte) []ChunkMessage {
	if len(frames) < 2 {
		t.Fatalf("%s: %d frames, a chunked message always has at least 2", id, len(frames))
	}
	msgs := make([]ChunkMessage, len(frames))
	for i, raw := range frames {
		if len(raw) > MaxMessageBytes {
			t.Fatalf("%s: frame %d is %d bytes, above MaxMessageBytes", id, i, len(raw))
		}
		if err := json.Unmarshal(raw, &msgs[i]); err != nil {
			t.Fatalf("%s: frame %d is not JSON: %v", id, i, err)
		}
		if msgs[i].Type != "chunk" || msgs[i].ID != id || msgs[i].Index != i || msgs[i].Total != len(frames) {
			t.Fatalf("%s: frame %d has metadata %+v", id, i, msgs[i])
		}
	}
	return msgs
}

func propAssertReassemblerAccounting(t interface{ Fatalf(string, ...any) }, r *ChunkReassembler) {
	if len(r.inflight) > MaxConcurrentChunkAssemblies {
		t.Fatalf("%d in-flight assemblies, limit %d", len(r.inflight), MaxConcurrentChunkAssemblies)
	}
	sum := 0
	for id, asm := range r.inflight {
		held, size := 0, 0
		for _, p := range asm.parts {
			if p != nil {
				held++
				size += len(p)
			}
		}
		if held != asm.received || size != asm.totalSize {
			t.Fatalf("assembly %q counts received=%d size=%d but holds %d parts / %d bytes", id, asm.received, asm.totalSize, held, size)
		}
		if asm.received >= asm.total {
			t.Fatalf("assembly %q is complete (%d/%d) but still in flight", id, asm.received, asm.total)
		}
		if asm.totalSize > MaxChunkedMessageBytes {
			t.Fatalf("assembly %q buffers %d bytes, above MaxChunkedMessageBytes", id, asm.totalSize)
		}
		sum += asm.totalSize
	}
	if r.totalBytes != sum {
		t.Fatalf("totalBytes=%d but in-flight assemblies hold %d bytes", r.totalBytes, sum)
	}
	if r.totalBytes > 2*MaxChunkedMessageBytes {
		t.Fatalf("reassembler buffers %d bytes, above twice MaxChunkedMessageBytes", r.totalBytes)
	}
}

// Any set of chunked messages, delivered with their frames interleaved in any
// order, comes back byte for byte, each exactly once and exactly when its last
// frame arrives, and leaves nothing buffered behind.
func TestProp_ChunkFramesReassembleUnderAnyInterleaving(t *testing.T) {
	sizes := []int{
		1, 2, 3, 97, 4096,
		ChunkRawSliceBytes - 1, ChunkRawSliceBytes, ChunkRawSliceBytes + 1,
		2*ChunkRawSliceBytes + 1, 3*ChunkRawSliceBytes + 7,
	}
	rapid.Check(t, func(t *rapid.T) {
		count := rapid.IntRange(1, 3).Draw(t, "messages")
		payloads := make(map[string][]byte, count)
		remaining := make(map[string]int, count)
		var all []ChunkMessage
		for i := 0; i < count; i++ {
			id := fmt.Sprintf("m%d", i)
			size := rapid.OneOf(rapid.IntRange(1, 300), rapid.IntRange(1, 300), rapid.IntRange(1, 300), rapid.SampledFrom(sizes)).Draw(t, "size")
			payload := propChunkPayload(size, rapid.Uint64().Draw(t, "seed"))
			frames, err := EncodeChunkedFrames(id, payload)
			if err != nil {
				t.Fatalf("EncodeChunkedFrames(%d bytes): %v", size, err)
			}
			msgs := propDecodeChunkFrames(t, id, frames)
			payloads[id] = payload
			remaining[id] = len(msgs)
			all = append(all, msgs...)
		}
		order := rapid.Permutation(all).Draw(t, "order")

		var r ChunkReassembler
		for _, msg := range order {
			out, ready, err := r.Add(msg)
			if err != nil {
				t.Fatalf("Add(%s #%d/%d): %v", msg.ID, msg.Index, msg.Total, err)
			}
			remaining[msg.ID]--
			if ready != (remaining[msg.ID] == 0) {
				t.Fatalf("Add(%s #%d): ready=%v with %d frames outstanding", msg.ID, msg.Index, ready, remaining[msg.ID])
			}
			if ready && !bytes.Equal(out, payloads[msg.ID]) {
				t.Fatalf("message %s reassembled to %d bytes that differ from the %d sent", msg.ID, len(out), len(payloads[msg.ID]))
			}
			propAssertReassemblerAccounting(t, &r)
		}
		if len(r.inflight) != 0 || r.totalBytes != 0 {
			t.Fatalf("reassembler kept %d assemblies / %d bytes after every message completed", len(r.inflight), r.totalBytes)
		}
	})
}

type propChunkModelEntry struct {
	total int
	parts map[int][]byte
}

// propChunkModel is the rule the read loops rely on, stated without the size
// caps: a message completes exactly when every index was delivered once with
// one consistent total; a duplicate index or a changed total aborts it; a frame
// with unusable metadata or data is ignored.
type propChunkModel struct {
	entries map[string]*propChunkModelEntry
}

func (m *propChunkModel) add(msg ChunkMessage) (out []byte, ready, rejected bool) {
	if msg.ID == "" || msg.Total < 2 || msg.Index < 0 || msg.Index >= msg.Total {
		return nil, false, true
	}
	if msg.Total > MaxChunkedMessageBytes/ChunkRawSliceBytes+2 {
		return nil, false, true
	}
	data, err := base64.StdEncoding.DecodeString(msg.Data)
	if err != nil {
		return nil, false, true
	}
	entry := m.entries[msg.ID]
	if entry == nil {
		if len(m.entries) >= MaxConcurrentChunkAssemblies {
			return nil, false, true
		}
		entry = &propChunkModelEntry{total: msg.Total, parts: map[int][]byte{}}
		m.entries[msg.ID] = entry
	}
	if _, dup := entry.parts[msg.Index]; dup || entry.total != msg.Total {
		delete(m.entries, msg.ID)
		return nil, false, true
	}
	entry.parts[msg.Index] = data
	if len(entry.parts) < entry.total {
		return nil, false, false
	}
	for i := 0; i < entry.total; i++ {
		out = append(out, entry.parts[i]...)
	}
	delete(m.entries, msg.ID)
	return out, true, false
}

// Under arbitrary frame sequences, including duplicates, wrong totals, bad
// indexes, bad base64 and more senders than there are slots, the reassembler
// agrees with the model above: it never completes a message from an aborted
// assembly and never hands back bytes other than the accepted parts in order.
func TestProp_ChunkReassemblerMatchesModel(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		var r ChunkReassembler
		model := propChunkModel{entries: map[string]*propChunkModelEntry{}}
		idGen := rapid.OneOf(
			rapid.SampledFrom([]string{"a", "b", "c", ""}),
			rapid.Map(rapid.IntRange(0, 24), func(i int) string { return fmt.Sprintf("id-%d", i) }),
		)
		dataGen := rapid.OneOf(
			rapid.Map(rapid.SliceOfN(rapid.Byte(), 0, 6), func(b []byte) string { return base64.StdEncoding.EncodeToString(b) }),
			rapid.SampledFrom([]string{"", "!!!", "QQ", "QQ=="}),
		)
		t.Repeat(map[string]func(*rapid.T){
			"add": func(t *rapid.T) {
				msg := ChunkMessage{
					Type:  "chunk",
					ID:    idGen.Draw(t, "id"),
					Index: rapid.IntRange(-1, 4).Draw(t, "index"),
					Total: rapid.SampledFrom([]int{-1, 0, 1, 2, 2, 3, 3, 4, 35, 1 << 30}).Draw(t, "total"),
					Data:  dataGen.Draw(t, "data"),
				}
				wantOut, wantReady, wantRejected := model.add(msg)
				out, ready, err := r.Add(msg)
				if (err != nil) != wantRejected {
					t.Fatalf("Add(%+v) error=%v, model rejected=%v", msg, err, wantRejected)
				}
				if ready != wantReady || !bytes.Equal(out, wantOut) {
					t.Fatalf("Add(%+v) = (%x, %v), model = (%x, %v)", msg, out, ready, wantOut, wantReady)
				}
				if err != nil && (ready || out != nil) {
					t.Fatalf("Add(%+v) returned data together with error %v", msg, err)
				}
			},
			"": func(t *rapid.T) {
				propAssertReassemblerAccounting(t, &r)
				if len(r.inflight) != len(model.entries) {
					t.Fatalf("%d assemblies in flight, model has %d", len(r.inflight), len(model.entries))
				}
			},
		})
	})
}

// The buffered byte caps hold at their exact boundaries: one assembly never
// exceeds MaxChunkedMessageBytes, all assemblies together never exceed twice
// that, and an aborted assembly gives its bytes back.
func TestChunkReassemblerMemoryBounds(t *testing.T) {
	slice := base64.StdEncoding.EncodeToString(make([]byte, ChunkRawSliceBytes))
	perMessage := MaxChunkedMessageBytes / ChunkRawSliceBytes
	total := perMessage + 2
	var r ChunkReassembler
	for _, id := range []string{"first", "second"} {
		for i := 0; i < perMessage; i++ {
			if _, ready, err := r.Add(ChunkMessage{ID: id, Index: i, Total: total, Data: slice}); err != nil || ready {
				t.Fatalf("Add(%s #%d) = ready %v, err %v", id, i, ready, err)
			}
		}
	}
	propAssertReassemblerAccounting(t, &r)
	if r.totalBytes != 2*MaxChunkedMessageBytes {
		t.Fatalf("totalBytes = %d, want %d", r.totalBytes, 2*MaxChunkedMessageBytes)
	}
	oneByte := base64.StdEncoding.EncodeToString([]byte{1})
	if _, _, err := r.Add(ChunkMessage{ID: "third", Index: 0, Total: 2, Data: oneByte}); !errors.Is(err, ErrChunkedMessageTooLarge) {
		t.Fatalf("a byte past the global cap must be refused, got %v", err)
	}
	if _, held := r.inflight["third"]; held {
		t.Fatal("the refused assembly must not stay in flight")
	}
	if _, _, err := r.Add(ChunkMessage{ID: "first", Index: perMessage, Total: total, Data: oneByte}); !errors.Is(err, ErrChunkedMessageTooLarge) {
		t.Fatalf("a byte past the per-message cap must be refused, got %v", err)
	}
	propAssertReassemblerAccounting(t, &r)
	if r.totalBytes != MaxChunkedMessageBytes || len(r.inflight) != 1 {
		t.Fatalf("after aborting one assembly: %d bytes in %d assemblies, want %d in 1", r.totalBytes, len(r.inflight), MaxChunkedMessageBytes)
	}
}

// Sizes on both sides of every frame-count boundary encode into frames below
// the WebSocket message limit and reassemble exactly, up to the largest
// message the protocol allows.
func TestChunkEncodeBoundarySizes(t *testing.T) {
	for _, size := range []int{
		1, 2, ChunkRawSliceBytes, 2 * ChunkRawSliceBytes, 2*ChunkRawSliceBytes + 1,
		MaxChunkedMessageBytes - 1, MaxChunkedMessageBytes,
	} {
		payload := propChunkPayload(size, uint64(size))
		frames, err := EncodeChunkedFrames("edge", payload)
		if err != nil {
			t.Fatalf("EncodeChunkedFrames(%d): %v", size, err)
		}
		var r ChunkReassembler
		var got []byte
		for i, msg := range propDecodeChunkFrames(t, "edge", frames) {
			out, ready, err := r.Add(msg)
			if err != nil || ready != (i == len(frames)-1) {
				t.Fatalf("size %d frame %d: ready=%v err=%v", size, i, ready, err)
			}
			got = out
		}
		if !bytes.Equal(got, payload) {
			t.Fatalf("size %d: reassembled payload differs", size)
		}
	}
	if _, err := EncodeChunkedFrames("empty", nil); err == nil {
		t.Fatal("an empty payload must not be chunked")
	}
}

// Frames arrive as JSON text from the peer. Feeding any newline-separated
// sequence of them never panics, never breaks the byte accounting and never
// yields a message above the protocol limit.
func FuzzChunkReassembler(f *testing.F) {
	frames, err := EncodeChunkedFrames("seed", []byte("hello chunked world"))
	if err != nil {
		f.Fatal(err)
	}
	f.Add(bytes.Join(frames, []byte("\n")))
	f.Add(bytes.Join([][]byte{frames[1], frames[0], frames[0]}, []byte("\n")))
	f.Add([]byte(`{"type":"chunk","id":"x","index":0,"total":2,"data":"QQ=="}` + "\n" + `{"type":"chunk","id":"x","index":1,"total":3,"data":"Qg=="}`))
	f.Add([]byte(`{"type":"chunk","id":"x","index":-1,"total":2147483647,"data":"%%%"}`))
	f.Add([]byte(`{"id":"","index":5,"total":1}` + "\n" + `not json`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		var r ChunkReassembler
		for _, line := range strings.Split(string(raw), "\n") {
			var msg ChunkMessage
			if json.Unmarshal([]byte(line), &msg) != nil {
				continue
			}
			out, ready, err := r.Add(msg)
			if err != nil && (ready || out != nil) {
				t.Fatalf("Add returned data together with error %v", err)
			}
			if len(out) > MaxChunkedMessageBytes {
				t.Fatalf("reassembled %d bytes, above MaxChunkedMessageBytes", len(out))
			}
			propAssertReassemblerAccounting(t, &r)
		}
	})
}
