//go:build !ios && !android

package wsfsclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"testing"
	"time"

	"kong/internal/kongproto"
)

type mockWSFSTransport struct {
	mu       sync.Mutex
	calls    []string
	files    map[string][]byte
	writeSeq uint64
	gen      uint64
	streamCh chan string
	failAll  bool
	// offline fails every request the way the runner reports a host that
	// has no link at the moment.
	offline bool
	// lapsed fails the data requests with an expired lease until the next
	// renewal, as the host does for a device that slept past it.
	lapsed bool
	// gone makes a renewal answer that the host has no such lease.
	gone bool
	// failWriteCall is the 1-based number of the wsfs.write request that
	// fails; 0 is none.
	failWriteCall int
	writeCalls    int
	renewCalls    int
	// streamEnd ends the open changes streams when closed.
	streamEnd chan struct{}
}

func newMockWSFSTransport() *mockWSFSTransport {
	return &mockWSFSTransport{
		files:     make(map[string][]byte),
		gen:       1,
		streamCh:  make(chan string, 16),
		streamEnd: make(chan struct{}),
	}
}

func (m *mockWSFSTransport) Call(_ context.Context, method string, in any, out any) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, method)
	if m.failAll {
		return errors.New("link_lost: peer offline")
	}
	if m.offline {
		return errors.New(`workspace host "host-a" is offline`)
	}
	if method == "wsfs.lease.renew" {
		m.renewCalls++
		if m.gone {
			return kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, "workspace attachment lease not found")
		}
		m.lapsed = false
	} else if m.lapsed {
		return kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "workspace attachment lease expired")
	}

	rawIn, _ := json.Marshal(in)
	switch method {
	case "wsfs.stat":
		var req kongproto.WSFSStatInput
		_ = json.Unmarshal(rawIn, &req)
		data, ok := m.files[req.Path]
		if !ok {
			return errors.New("not_found: no such file")
		}
		res := kongproto.WSFSStatOutput{
			Stat: kongproto.WSFSStat{
				Name:         req.Path,
				Kind:         kongproto.WSFSKindFile,
				Size:         int64(len(data)),
				Mode:         0644,
				OnDemandOnly: len(data) > kongproto.WSFSDefaultCacheBypassBytes,
			},
			WorkspaceGen: m.gen,
		}
		b, _ := json.Marshal(res)
		return json.Unmarshal(b, out)
	case "wsfs.read", "wsfs.read_bulk":
		var req kongproto.WSFSReadInput
		_ = json.Unmarshal(rawIn, &req)
		data, ok := m.files[req.Path]
		if !ok {
			return errors.New("not_found")
		}
		end := min(int(req.Offset)+req.Length, len(data))
		slice := []byte{}
		if int(req.Offset) < len(data) {
			slice = data[req.Offset:end]
		}
		res := kongproto.WSFSReadOutput{
			Data: slice,
			EOF:  end >= len(data),
			Stat: kongproto.WSFSStat{
				Name: req.Path,
				Kind: kongproto.WSFSKindFile,
				Size: int64(len(data)),
				Mode: 0644,
			},
			WorkspaceGen: m.gen,
		}
		b, _ := json.Marshal(res)
		return json.Unmarshal(b, out)
	case "wsfs.write":
		var req kongproto.WSFSWriteInput
		_ = json.Unmarshal(rawIn, &req)
		m.writeCalls++
		if m.failWriteCall == m.writeCalls {
			return errors.New("temporary transport failure")
		}
		m.writeSeq++
		m.gen++
		buf := append([]byte(nil), m.files[req.Path]...)
		// The host empties the file before the write whenever Truncate is
		// set, whichever offset the write goes to.
		if req.Truncate {
			buf = nil
		}
		if req.TruncateSize != nil {
			size := int(*req.TruncateSize)
			if size <= len(buf) {
				buf = buf[:size]
			} else {
				grown := make([]byte, size)
				copy(grown, buf)
				buf = grown
			}
		}
		needLen := int(req.Offset) + len(req.Data)
		if needLen > len(buf) {
			grown := make([]byte, needLen)
			copy(grown, buf)
			buf = grown
		}
		copy(buf[req.Offset:], req.Data)
		m.files[req.Path] = buf
		res := kongproto.WSFSWriteOutput{
			Written:      len(req.Data),
			WriteSeq:     m.writeSeq,
			WorkspaceGen: m.gen,
			Stat: kongproto.WSFSStat{
				Name: req.Path,
				Kind: kongproto.WSFSKindFile,
				Size: int64(len(buf)),
				Mode: 0644,
			},
		}
		b, _ := json.Marshal(res)
		return json.Unmarshal(b, out)
	case "wsfs.lease.renew":
		res := kongproto.WSFSLeaseRenewOutput{ExpiresAtUnixMs: time.Now().Add(time.Minute).UnixMilli(), WorkspaceGen: m.gen}
		b, _ := json.Marshal(res)
		return json.Unmarshal(b, out)
	case "wsfs.lease.release":
		return json.Unmarshal([]byte(`{"released":true}`), out)
	}
	return nil
}

func (m *mockWSFSTransport) OpenChangesStream(ctx context.Context, _, _ string) (io.ReadCloser, error) {
	m.mu.Lock()
	gen := m.gen
	m.mu.Unlock()
	pr, pw := io.Pipe()
	go func() {
		defer pw.Close()
		// Like the host, a stream opens with the generation it is at now.
		if _, err := io.WriteString(pw, fmt.Sprintf(`{"type":"ping","workspace_gen":%d}`+"\n", gen)); err != nil {
			return
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-m.streamEnd:
				return
			case line, ok := <-m.streamCh:
				if !ok {
					return
				}
				if _, err := io.WriteString(pw, line+"\n"); err != nil {
					return
				}
			}
		}
	}()
	return pr, nil
}

// TestWSFSClientReportsChangeFoundAfterCopyRanOut covers a host change that
// no report announced, because the file is not watched. The next time the
// client has to ask the host again and the answer differs, the mount is
// told, as it is for a reported change.
func TestWSFSClientReportsChangeFoundAfterCopyRanOut(t *testing.T) {
	tr := newMockWSFSTransport()
	tr.files["main.go"] = []byte("v1\n")
	var mu sync.Mutex
	var invalidated []string
	cli := New(Options{
		Attachment: kongproto.WorkspaceAttachment{AttachmentID: "att-1", CapabilityToken: "tok-1", RepoName: "repo"},
		Transport:  tr,
		OnInvalidate: func(paths []string) {
			mu.Lock()
			invalidated = append(invalidated, paths...)
			mu.Unlock()
		},
	})
	defer cli.Close(true)
	// The stream opens with a ping, which may clear the cache. Wait for it
	// so that it cannot land between the reads below.
	deadline := time.Now().Add(5 * time.Second)
	for cli.streamGen.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if cli.streamGen.Load() == 0 {
		t.Fatal("the changes stream did not open with a ping")
	}
	cli.cache.SetTTLs(30*time.Millisecond, 0)
	ctx := context.Background()
	if _, err := cli.Stat(ctx, "main.go"); err != nil {
		t.Fatal(err)
	}
	tr.mu.Lock()
	tr.files["main.go"] = []byte("v2, longer\n")
	tr.mu.Unlock()
	// The copy is still good, so nothing is asked and nothing is reported.
	if _, err := cli.Stat(ctx, "main.go"); err != nil {
		t.Fatal(err)
	}
	if len(invalidated) != 0 {
		t.Fatalf("a change the client has not seen yet was reported: %v", invalidated)
	}
	// Once the copy ran out, the host's answer differs and the path is reported.
	time.Sleep(60 * time.Millisecond)
	if st, err := cli.Stat(ctx, "main.go"); err != nil || st.Size != 11 {
		t.Fatalf("Stat after the copy ran out = %+v, %v", st, err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(invalidated) != 1 || invalidated[0] != "main.go" {
		t.Fatalf("reported %v, want main.go once", invalidated)
	}
	// An answer that matches the copy is not a change.
	time.Sleep(60 * time.Millisecond)
	if _, err := cli.Stat(ctx, "main.go"); err != nil {
		t.Fatal(err)
	}
	if len(invalidated) != 1 {
		t.Fatalf("an unchanged file was reported again: %v", invalidated)
	}
}

func TestWSFSClientCacheCoalescingBypassAndSelfEcho(t *testing.T) {
	t.Parallel()
	tr := newMockWSFSTransport()
	tr.files["main.go"] = []byte("package main\nfunc main() {}\n")
	large := bytes.Repeat([]byte("A"), kongproto.WSFSDefaultCacheBypassBytes+1024)
	tr.files["asset.bin"] = large

	var invalidated []string
	var mu sync.Mutex
	revoked := make(chan struct{}, 1)

	cli := New(Options{
		Attachment: kongproto.WorkspaceAttachment{
			AttachmentID:    "att-1",
			CapabilityToken: "tok-1",
			RepoName:        "repo",
			ExtraRoots:      []kongproto.ExtraRoot{{Alias: "ue", Scope: "dir", ReadOnly: true}},
		},
		Transport: tr,
		OnInvalidate: func(paths []string) {
			mu.Lock()
			invalidated = append(invalidated, paths...)
			mu.Unlock()
		},
		OnRevoked: func() {
			select {
			case revoked <- struct{}{}:
			default:
			}
		},
	})
	defer cli.Close(true)

	ctx := context.Background()

	// The stream opens with a ping, which may clear the cache. Wait for it
	// so that it cannot land between the two reads below.
	deadline := time.Now().Add(5 * time.Second)
	for cli.streamGen.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if cli.streamGen.Load() == 0 {
		t.Fatal("the changes stream did not open with a ping")
	}

	// 1. Repeated read hits in-memory page cache (only one wsfs.read RPC).
	b1, eof, err := cli.ReadAt(ctx, "main.go", 0, 1024)
	if err != nil || !eof || string(b1) != "package main\nfunc main() {}\n" {
		t.Fatalf("first ReadAt failed: b=%q eof=%v err=%v", string(b1), eof, err)
	}
	b2, _, err := cli.ReadAt(ctx, "main.go", 0, 1024)
	if err != nil || string(b2) != string(b1) {
		t.Fatalf("cached ReadAt failed: %q err=%v", string(b2), err)
	}
	tr.mu.Lock()
	readCount := 0
	for _, c := range tr.calls {
		if c == "wsfs.read" {
			readCount++
		}
	}
	tr.mu.Unlock()
	if readCount != 1 {
		t.Fatalf("expected 1 wsfs.read RPC due to LRU page cache, got %d", readCount)
	}

	// 2. >4 MiB file bypasses page cache via wsfs.read_bulk (cache bytes stay small).
	cacheBefore := cli.CacheBytes()
	chunk, _, err := cli.ReadAt(ctx, "asset.bin", 0, 4096)
	if err != nil || len(chunk) != 4096 {
		t.Fatalf("ReadAt asset.bin failed: len=%d err=%v", len(chunk), err)
	}
	if cli.CacheBytes() != cacheBefore {
		t.Fatalf("expected >4 MiB file read to bypass page LRU, cache grew %d -> %d", cacheBefore, cli.CacheBytes())
	}

	// 3. Coalesced writes combine sequential chunks into one wsfs.write RPC on Flush.
	wb := cli.NewWriteBuffer("coalesced.txt", true, true, false, nil)
	if err := cli.StageWrite(ctx, wb, 0, []byte("hello ")); err != nil {
		t.Fatal(err)
	}
	if err := cli.StageWrite(ctx, wb, 6, []byte("world")); err != nil {
		t.Fatal(err)
	}
	if err := cli.FlushWriteBuffer(ctx, wb); err != nil {
		t.Fatalf("FlushWriteBuffer: %v", err)
	}
	if cli.MaxWriteSeq() != 1 || string(tr.files["coalesced.txt"]) != "hello world" {
		t.Fatalf("unexpected coalesced write: seq=%d data=%q", cli.MaxWriteSeq(), string(tr.files["coalesced.txt"]))
	}

	// 4. Self-echo change event does not emit duplicate invalidation, while external change does.
	selfEv, _ := json.Marshal(kongproto.WSFSChangeEvent{
		Type:               "changes",
		AttachmentID:       "att-1",
		WorkspaceGen:       2,
		ChangedPaths:       []string{"coalesced.txt"},
		OriginAttachmentID: "att-1",
		OriginWriteSeq:     1,
	})
	tr.streamCh <- string(selfEv)
	time.Sleep(30 * time.Millisecond)
	mu.Lock()
	if len(invalidated) != 0 {
		t.Fatalf("self-echo unexpectedly triggered OnInvalidate: %v", invalidated)
	}
	mu.Unlock()

	extEv, _ := json.Marshal(kongproto.WSFSChangeEvent{
		Type:         "changes",
		AttachmentID: "att-1",
		WorkspaceGen: 3,
		ChangedPaths: []string{"main.go"},
	})
	tr.streamCh <- string(extEv)
	time.Sleep(40 * time.Millisecond)
	mu.Lock()
	if len(invalidated) != 1 || invalidated[0] != "main.go" {
		t.Fatalf("expected external invalidation of main.go, got %v", invalidated)
	}
	mu.Unlock()

	// 5. Revoked event marks client down and fires OnRevoked.
	revEv, _ := json.Marshal(kongproto.WSFSChangeEvent{Type: "revoked", AttachmentID: "att-1"})
	tr.streamCh <- string(revEv)
	select {
	case <-revoked:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for OnRevoked callback")
	}
	if !cli.IsDown() {
		t.Fatal("expected IsDown() == true after revoke")
	}
	if _, _, err := cli.ReadAt(ctx, "main.go", 0, 10); !errors.Is(err, ErrLinkDown) {
		t.Fatalf("expected fast-fail ErrLinkDown after revoke, got %v", err)
	}
}

func TestParseVirtualPathAndNoIndex(t *testing.T) {
	if a, p, sp := ParseVirtualPath(VirtualNoIndexFile); a != "" || sp != "no_index" || p != VirtualNoIndexFile {
		t.Fatalf("unexpected no_index parse: (%q, %q, %q)", a, p, sp)
	}
	if a, p, sp := ParseVirtualPath(VirtualExtraDir + "/ue/Engine/Source.cpp"); a != "ue" || p != "Engine/Source.cpp" || sp != "" {
		t.Fatalf("unexpected extra parse: (%q, %q, %q)", a, p, sp)
	}
}
