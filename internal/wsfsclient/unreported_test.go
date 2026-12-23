//go:build !ios && !android

package wsfsclient

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"time"

	"kong/internal/kongproto"
)

// hookedTransport runs before for each request, and answers directory
// listings from the files of the mock.
type hookedTransport struct {
	*mockWSFSTransport
	before func(method string)
	// fail answers a request with an error instead of the mock.
	fail func(method string) error
}

func (h *hookedTransport) Call(ctx context.Context, method string, in, out any) error {
	if h.before != nil {
		h.before(method)
	}
	if h.fail != nil {
		if err := h.fail(method); err != nil {
			return err
		}
	}
	if method != "wsfs.readdir_plus" {
		return h.mockWSFSTransport.Call(ctx, method, in, out)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	res := kongproto.WSFSReaddirPlusOutput{WorkspaceGen: h.gen}
	for name, data := range h.files {
		res.Entries = append(res.Entries, kongproto.WSFSDirEntry{Name: name, Stat: kongproto.WSFSStat{
			Name: name, Kind: kongproto.WSFSKindFile, Size: int64(len(data)), Mode: 0o644,
		}})
	}
	raw, _ := json.Marshal(res)
	return json.Unmarshal(raw, out)
}

func (h *hookedTransport) put(name string, data []byte) {
	h.mu.Lock()
	h.files[name] = data
	h.mu.Unlock()
}

// newUnreportedClient returns a client whose copies run out after ttl, and a
// function that takes the paths the mount was told of so far.
func newUnreportedClient(t *testing.T, ttl time.Duration) (*Client, *hookedTransport, func() []string) {
	t.Helper()
	tr := &hookedTransport{mockWSFSTransport: newMockWSFSTransport()}
	var mu sync.Mutex
	var told []string
	cli := New(Options{
		Attachment: kongproto.WorkspaceAttachment{AttachmentID: "att-1", CapabilityToken: "tok-1", RepoName: "repo"},
		Transport:  tr,
		OnInvalidate: func(paths []string) {
			mu.Lock()
			told = append(told, paths...)
			mu.Unlock()
		},
	})
	t.Cleanup(func() { cli.Close(true) })
	// The stream opens with a ping, which may clear the cache.
	for deadline := time.Now().Add(5 * time.Second); cli.streamGen.Load() == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the changes stream did not open with a ping")
		}
	}
	// Pages stay until something drops them, so that a page left over from
	// an earlier version shows.
	cli.cache.SetTTLs(ttl, 0)
	return cli, tr, func() []string {
		mu.Lock()
		defer mu.Unlock()
		paths := told
		told = nil
		return paths
	}
}

func mustRead(t *testing.T, cli *Client, name string, length int) []byte {
	t.Helper()
	data, _, err := cli.ReadAt(context.Background(), name, 0, length)
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return data
}

// The host does not watch every folder, so a change can arrive without a
// report. Whichever answer brings the news, the content read before must go
// and the mount must be told.
func TestWSFSClientDropsContentWhenAnyAnswerShowsAnotherVersion(t *testing.T) {
	const ttl = 30 * time.Millisecond
	ctx := context.Background()
	for name, ask := range map[string]func(*testing.T, *Client){
		"stat": func(t *testing.T, cli *Client) {
			if _, err := cli.Stat(ctx, "out.txt"); err != nil {
				t.Fatal(err)
			}
		},
		"listing": func(t *testing.T, cli *Client) {
			if _, err := cli.ReaddirPlus(ctx, "."); err != nil {
				t.Fatal(err)
			}
		},
		"read of another page": func(t *testing.T, cli *Client) {
			if _, _, err := cli.ReadAt(ctx, "out.txt", DefaultPageBytes, 4); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			cli, tr, told := newUnreportedClient(t, ttl)
			tr.put("out.txt", bytes.Repeat([]byte("a"), DefaultPageBytes+10))
			if got := mustRead(t, cli, "out.txt", 4); string(got) != "aaaa" {
				t.Fatalf("read %q", got)
			}
			tr.put("out.txt", bytes.Repeat([]byte("b"), DefaultPageBytes+20))
			time.Sleep(2 * ttl)
			ask(t, cli)
			if got := mustRead(t, cli, "out.txt", 4); string(got) != "bbbb" {
				t.Fatalf("read %q after the host changed the file", got)
			}
			if got := told(); !slices.Equal(got, []string{"out.txt"}) {
				t.Fatalf("the mount was told of %v, want out.txt once", got)
			}
		})
	}
}

func TestWSFSClientTellsTheMountOfAFileDeletedOnTheHost(t *testing.T) {
	const ttl = 30 * time.Millisecond
	cli, tr, told := newUnreportedClient(t, ttl)
	tr.put("out.txt", []byte("built\n"))
	mustRead(t, cli, "out.txt", 16)
	tr.mu.Lock()
	delete(tr.files, "out.txt")
	tr.mu.Unlock()
	time.Sleep(2 * ttl)
	if _, err := cli.Stat(context.Background(), "out.txt"); ClassifyError(err) != ErrorKindNotFound {
		t.Fatalf("stat of the deleted file: %v", err)
	}
	if got := told(); !slices.Equal(got, []string{"out.txt"}) {
		t.Fatalf("the mount was told of %v, want out.txt once", got)
	}
	// A file that appears was never handed out, so there is nothing to correct.
	tr.put("out.txt", []byte("again\n"))
	cli.cache.InvalidatePath("", "out.txt")
	if got := mustRead(t, cli, "out.txt", 16); string(got) != "again\n" {
		t.Fatalf("read %q", got)
	}
	if got := told(); len(got) != 0 {
		t.Fatalf("the mount was told of %v for a new file", got)
	}
}

// A request that fails because the file is gone ends the life of the copy that
// made the program send it. Every further try would fail the same way.
func TestWSFSClientAsksAgainAfterARequestFoundTheFileMissing(t *testing.T) {
	ctx := context.Background()
	mode := uint32(0o600)
	for name, request := range map[string]func(*Client) error{
		"truncate": func(cli *Client) error { return cli.Truncate(ctx, "out.txt", 0) },
		"write": func(cli *Client) error {
			wb := cli.NewWriteBuffer("out.txt", false, false, false, nil)
			if err := cli.StageWrite(ctx, wb, 0, make([]byte, maxCoalesceBufferBytes)); err != nil {
				return err
			}
			return cli.FlushWriteBuffer(ctx, wb)
		},
		"setattr": func(cli *Client) error {
			_, err := cli.SetAttr(ctx, "out.txt", SetAttrRequest{Mode: &mode})
			return err
		},
		"remove": func(cli *Client) error { return cli.Remove(ctx, "out.txt", false) },
		"rename": func(cli *Client) error { return cli.Rename(ctx, "out.txt", "new.txt", true) },
	} {
		t.Run(name, func(t *testing.T) {
			cli, tr, told := newUnreportedClient(t, time.Minute)
			tr.put("out.txt", []byte("built\n"))
			if _, err := cli.Stat(ctx, "out.txt"); err != nil {
				t.Fatal(err)
			}
			tr.mu.Lock()
			delete(tr.files, "out.txt")
			tr.mu.Unlock()
			tr.fail = func(method string) error {
				if method == "wsfs.stat" {
					return nil
				}
				return kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, "openat out.txt: no such file or directory")
			}
			if err := request(cli); ClassifyError(err) != ErrorKindNotFound {
				t.Fatalf("error %v, want that the file does not exist", err)
			}
			if _, err := cli.Stat(ctx, "out.txt"); ClassifyError(err) != ErrorKindNotFound {
				t.Fatalf("stat afterwards: error %v, want that the file does not exist", err)
			}
			if got := told(); !slices.Equal(got, []string{"out.txt"}) {
				t.Fatalf("the mount was told of %v, want out.txt once", got)
			}
		})
	}
}

// A system keeps that a file is missing, so a listing that shows the file has to
// be passed on.
func TestWSFSClientTellsTheMountOfAMissingFileInAListing(t *testing.T) {
	cli, tr, told := newUnreportedClient(t, time.Minute)
	ctx := context.Background()
	if _, err := cli.Stat(ctx, "new.txt"); ClassifyError(err) != ErrorKindNotFound {
		t.Fatalf("stat of a missing file: %v", err)
	}
	tr.put("new.txt", []byte("new\n"))
	tr.put("other.txt", []byte("never asked for\n"))
	if _, err := cli.ReaddirPlus(ctx, "."); err != nil {
		t.Fatal(err)
	}
	if got := told(); !slices.Equal(got, []string{"new.txt"}) {
		t.Fatalf("the mount was told of %v, want new.txt", got)
	}
}

// A read that spans pages must not join the start of one version to the end
// of another.
func TestWSFSClientReadStartsOverWhenTheFileChangesUnderIt(t *testing.T) {
	cli, tr, _ := newUnreportedClient(t, time.Minute)
	size := 3 * pieceBytes
	tr.put("out.txt", bytes.Repeat([]byte("a"), size))
	// The parts are asked for together, so the hook runs on several goroutines.
	var mu sync.Mutex
	reads := 0
	tr.before = func(method string) {
		if method != "wsfs.read" {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if reads++; reads == 2 {
			tr.put("out.txt", bytes.Repeat([]byte("b"), size-5))
		}
	}
	got := mustRead(t, cli, "out.txt", size)
	if want := bytes.Repeat([]byte("b"), size-5); !bytes.Equal(got, want) {
		t.Fatalf("read %d bytes with %d of the old version, want %d of the new one", len(got), bytes.Count(got, []byte("a")), len(want))
	}

	// A file that never stands still is returned as it was read.
	version := byte('c')
	tr.before = func(method string) {
		if method == "wsfs.read" {
			mu.Lock()
			defer mu.Unlock()
			size++
			version++
			tr.put("log.txt", bytes.Repeat([]byte{version}, size))
		}
	}
	tr.put("log.txt", bytes.Repeat([]byte{version}, size))
	if got := mustRead(t, cli, "log.txt", 2*pieceBytes); len(got) != 2*pieceBytes {
		t.Fatalf("read %d bytes of a file that keeps changing, want %d", len(got), 2*pieceBytes)
	}
}

// On a slow link the host's report of a write arrives before the reply to it.
func TestWSFSClientKeepsItsOwnWriteFromTheMount(t *testing.T) {
	cli, tr, told := newUnreportedClient(t, time.Minute)
	tr.put("main.go", []byte("v1\n"))
	mustRead(t, cli, "main.go", 16)
	raw, _ := json.Marshal(kongproto.WSFSChangeEvent{
		Type: "changes", AttachmentID: "att-1", WorkspaceGen: 2, ChangedPaths: []string{"main.go"},
		OriginAttachmentID: "att-1", OriginWriteSeq: cli.MaxWriteSeq() + 1,
	})
	tr.streamCh <- string(raw)
	for deadline := time.Now().Add(5 * time.Second); cli.streamGen.Load() != 2; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the report did not arrive")
		}
	}
	if got := told(); len(got) != 0 {
		t.Fatalf("the mount was told of this client's own write: %v", got)
	}
}
