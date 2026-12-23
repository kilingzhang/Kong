//go:build !ios && !android

package wsfsclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"sync"
	"testing"
	"time"

	"kong/internal/kongproto"
)

// treeTransport is a host with folders of small files behind a round trip. It
// counts the requests by method and path.
type treeTransport struct {
	*mockWSFSTransport
	roundTrip time.Duration
	// pageLimit is how many entries one listing reply holds.
	pageLimit int

	treeMu sync.Mutex
	tree   map[string]string
	asked  map[string]int
	edits  int64
}

func (h *treeTransport) statLocked(p string) (kongproto.WSFSStat, bool) {
	if data, ok := h.tree[p]; ok {
		return kongproto.WSFSStat{Name: path.Base(p), Kind: kongproto.WSFSKindFile, Size: int64(len(data)), ModTimeUnixMs: 1000 + int64(data[0])}, true
	}
	for file := range h.tree {
		for dir := path.Dir(file); ; dir = path.Dir(dir) {
			if dir == p {
				return kongproto.WSFSStat{Name: path.Base(p), Kind: kongproto.WSFSKindDir, ModTimeUnixMs: 1000 + h.edits}, true
			}
			if dir == "." {
				break
			}
		}
	}
	return kongproto.WSFSStat{}, false
}

func (h *treeTransport) Call(ctx context.Context, method string, in, out any) error {
	raw, _ := json.Marshal(in)
	var req struct {
		Path   string `json:"path"`
		Offset int64  `json:"offset"`
		Cursor int    `json:"cursor"`
	}
	_ = json.Unmarshal(raw, &req)
	if method != "wsfs.stat" && method != "wsfs.read" && method != "wsfs.readdir_plus" {
		return h.mockWSFSTransport.Call(ctx, method, in, out)
	}
	time.Sleep(h.roundTrip / 2)
	defer time.Sleep(h.roundTrip / 2)
	h.treeMu.Lock()
	defer h.treeMu.Unlock()
	h.asked[method+" "+req.Path]++
	h.asked[method]++
	st, ok := h.statLocked(req.Path)
	if !ok {
		return errors.New("not_found: no such file")
	}
	var reply any
	switch method {
	case "wsfs.stat":
		reply = kongproto.WSFSStatOutput{Stat: st, WorkspaceGen: 1}
	case "wsfs.read":
		reply = kongproto.WSFSReadOutput{Data: []byte(h.tree[req.Path])[req.Offset:], EOF: true, Stat: st, WorkspaceGen: 1}
	default:
		names := map[string]bool{}
		for file := range h.tree {
			for p := file; p != "."; p = path.Dir(p) {
				if path.Dir(p) == req.Path {
					names[path.Base(p)] = true
				}
			}
		}
		sorted := make([]string, 0, len(names))
		for name := range names {
			sorted = append(sorted, name)
		}
		slices.Sort(sorted)
		res := kongproto.WSFSReaddirPlusOutput{WorkspaceGen: 1}
		end := min(req.Cursor+h.pageLimit, len(sorted))
		for _, name := range sorted[req.Cursor:end] {
			st, _ := h.statLocked(path.Join(req.Path, name))
			res.Entries = append(res.Entries, kongproto.WSFSDirEntry{Name: name, Stat: st})
		}
		res.HasMore, res.NextCursor = end < len(sorted), end
		reply = res
	}
	b, _ := json.Marshal(reply)
	return json.Unmarshal(b, out)
}

func (h *treeTransport) count(what string) int {
	h.treeMu.Lock()
	defer h.treeMu.Unlock()
	return h.asked[what]
}

func (h *treeTransport) write(p, data string) {
	h.treeMu.Lock()
	defer h.treeMu.Unlock()
	h.tree[p] = data
	h.edits++
}

func newTreeClient(t *testing.T, folders, files int) (*Client, *treeTransport) {
	t.Helper()
	h := &treeTransport{mockWSFSTransport: newMockWSFSTransport(), roundTrip: 40 * time.Millisecond, pageLimit: 1000, tree: map[string]string{}, asked: map[string]int{}}
	for d := range folders {
		for f := range files {
			p := fmt.Sprintf("src/d%02d/f%03d.go", d, f)
			h.tree[p] = "a content of " + p
		}
	}
	c := New(Options{Attachment: kongproto.WorkspaceAttachment{AttachmentID: "att-1"}, Transport: h})
	c.osMount.Store(true)
	c.cache.SetTTLs(osMountCacheTTL, osMountCacheTTL)
	t.Cleanup(func() { c.Close(false) })
	return c, h
}

func readSmall(t *testing.T, c *Client, p, want string) {
	t.Helper()
	st, err := c.Stat(context.Background(), p)
	if err != nil {
		t.Fatalf("stat %s: %v", p, err)
	}
	got, _, err := c.ReadAt(context.Background(), p, 0, int(st.Size))
	if err != nil || string(got) != want {
		t.Fatalf("read %s = %q, %v, want %q", p, got, err, want)
	}
}

func TestReadingManySmallFilesFetchesTheNextOnes(t *testing.T) {
	c, h := newTreeClient(t, 1, 40)
	start := time.Now()
	for f := range 40 {
		p := fmt.Sprintf("src/d00/f%03d.go", f)
		readSmall(t, c, p, "a content of "+p)
	}
	took := time.Since(start)
	// One at a time they are 80 round trips.
	if took > 20*h.roundTrip {
		t.Errorf("40 small files took %v, over 20 round trips", took)
	}
	for f := range 40 {
		if p := fmt.Sprintf("src/d00/f%03d.go", f); h.count("wsfs.read "+p) != 1 {
			t.Errorf("%s was read %d times, want once", p, h.count("wsfs.read "+p))
		}
	}
	if n := h.count("wsfs.readdir_plus"); n != 1 {
		t.Errorf("%d listings, want 1", n)
	}
	if n := h.count("wsfs.stat"); n > 3 {
		t.Errorf("%d lookups, want at most 3", n)
	}
}

func TestReadingOneFileFetchesNoOthers(t *testing.T) {
	c, h := newTreeClient(t, 1, 40)
	readSmall(t, c, "src/d00/f000.go", "a content of src/d00/f000.go")
	readSmall(t, c, "src/d00/f000.go", "a content of src/d00/f000.go")
	time.Sleep(3 * h.roundTrip)
	if reads, lists := h.count("wsfs.read"), h.count("wsfs.readdir_plus"); reads != 1 || lists != 0 {
		t.Fatalf("%d reads and %d listings for one file, want 1 and 0", reads, lists)
	}
}

func TestGoingThroughATreeListsTheNextFolders(t *testing.T) {
	c, h := newTreeClient(t, 12, 3)
	ctx := context.Background()
	start := time.Now()
	for _, dir := range []string{".", "src"} {
		if _, err := c.ReaddirPlus(ctx, dir); err != nil {
			t.Fatal(err)
		}
	}
	for d := range 12 {
		dir := fmt.Sprintf("src/d%02d", d)
		entries, err := c.ReaddirPlus(ctx, dir)
		if err != nil || len(entries) != 3 {
			t.Fatalf("listing %s: %d entries, %v", dir, len(entries), err)
		}
	}
	if took := time.Since(start); took > 8*h.roundTrip {
		t.Errorf("14 folders took %v, over 8 round trips", took)
	}
	if n := h.count("wsfs.readdir_plus"); n != 14 {
		t.Errorf("%d listings for 14 folders", n)
	}
}

// What was fetched ahead follows the same rules as anything else cached: a
// change made here or reported by the host makes it unusable.
func TestFilesFetchedAheadFollowChanges(t *testing.T) {
	c, h := newTreeClient(t, 1, 10)
	for f := range 3 {
		p := fmt.Sprintf("src/d00/f%03d.go", f)
		readSmall(t, c, p, "a content of "+p)
	}
	time.Sleep(3 * h.roundTrip)
	last := "src/d00/f009.go"
	if h.count("wsfs.read "+last) != 1 {
		t.Fatal("the last file was not fetched ahead")
	}
	h.write(last, "b new content")
	c.cache.InvalidatePath("", last)
	readSmall(t, c, last, "b new content")

	// A change that lands while a piece is on its way must win over it.
	c.cache.Clear()
	c.walk.release(mountKey(last))
	if _, err := c.ReaddirPlus(context.Background(), "src/d00"); err != nil {
		t.Fatal(err)
	}
	c.filesAhead("src/d00", "f008.go")
	time.Sleep(h.roundTrip * 3 / 4)
	h.write(last, "c newer content")
	c.cache.InvalidatePath("", last)
	time.Sleep(h.roundTrip)
	readSmall(t, c, last, "c newer content")
}

func TestAFolderOfSeveralListingsIsLeftAlone(t *testing.T) {
	c, h := newTreeClient(t, 1, 40)
	h.pageLimit = 10
	for f := range 20 {
		p := fmt.Sprintf("src/d00/f%03d.go", f)
		readSmall(t, c, p, "a content of "+p)
	}
	if n := h.count("wsfs.readdir_plus"); n != 1 {
		t.Fatalf("%d listing requests for a long folder, want 1", n)
	}
}
