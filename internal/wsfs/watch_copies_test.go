//go:build !ios && !android

package wsfs

import (
	"fmt"
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/kongproto"
)

// copies keeps listings the way a runner does: as long as nothing is reported.
type copies struct {
	t      *testing.T
	store  *LeaseStore
	auth   kongproto.WSFSAuth
	ch     <-chan kongproto.WSFSChangeEvent
	folder map[string]map[string]string
}

func describeEntry(kind string, size int64) string {
	if kind == kongproto.WSFSKindDir {
		return kind
	}
	return fmt.Sprintf("%s of %d", kind, size)
}

func (c *copies) list(folder string) {
	out, err := c.store.ReaddirPlus(kongproto.WSFSReaddirPlusInput{WSFSAuth: c.auth, Path: folder, Limit: 10000})
	if err != nil || !out.Reported {
		return
	}
	names := make(map[string]string)
	for _, e := range out.Entries {
		names[e.Name] = describeEntry(e.Stat.Kind, e.Stat.Size)
	}
	c.folder[folder] = names
}

// takeReports drops what the host says has changed.
func (c *copies) takeReports() {
	for {
		select {
		case ev := <-c.ch:
			if ev.Reset {
				clear(c.folder)
			}
			for _, p := range ev.ChangedPaths {
				delete(c.folder, path.Dir(p))
				for folder := range c.folder {
					if folder == p || strings.HasPrefix(folder, p+"/") {
						delete(c.folder, folder)
					}
				}
			}
		default:
			return
		}
	}
}

// differences says where the copies are not what is on the disk.
func (c *copies) differences(root string) (wrong []string) {
	for folder, names := range c.folder {
		entries, err := os.ReadDir(filepath.Join(root, folder))
		if err != nil {
			wrong = append(wrong, folder+" is gone")
			continue
		}
		now := make(map[string]string)
		for _, e := range entries {
			info, err := e.Info()
			if err != nil {
				c.t.Fatal(err)
			}
			kind := kongproto.WSFSKindFile
			if e.IsDir() {
				kind = kongproto.WSFSKindDir
			}
			now[e.Name()] = describeEntry(kind, info.Size())
		}
		for name, was := range names {
			if now[name] != was {
				wrong = append(wrong, fmt.Sprintf("%s/%s is %q, not %q", folder, name, now[name], was))
			}
		}
		for name := range now {
			if _, ok := names[name]; !ok {
				wrong = append(wrong, fmt.Sprintf("%s/%s is new", folder, name))
			}
		}
	}
	return wrong
}

// settle waits until the copies are true. Reports are late on a busy computer,
// and one that never comes fails the test.
func (c *copies) settle(root, who string) {
	c.t.Helper()
	began := time.Now()
	for {
		c.takeReports()
		wrong := c.differences(root)
		if len(wrong) == 0 {
			return
		}
		if time.Since(began) > 5*time.Second {
			c.t.Fatalf("%s is never told that %s", who, strings.Join(wrong, "; "))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Two sessions keep copies of a project in which another program makes, changes,
// moves and deletes files and folders at random. Once that is quiet, each copy
// that is left is what is on the disk.
func TestCopiesOfTheProjectStayTrue(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	folders := func(r *rand.Rand) string {
		p := fmt.Sprintf("f%d", r.IntN(4))
		for r.IntN(2) == 0 {
			p += fmt.Sprintf("/f%d", r.IntN(4))
		}
		return p
	}
	seed := uint64(time.Now().UnixNano())
	t.Logf("seed %d", seed)
	r := rand.New(rand.NewPCG(seed, 1))
	for i := range 60 {
		writeAt(t, root, fmt.Sprintf("%s/a%d", folders(r), i%5), "x")
	}
	var both []*copies
	shared := newSharedWatches()
	for range 2 {
		store, _, auth, ch := newWatchedLeaseWithin(t, root, shared)
		both = append(both, &copies{t: t, store: store, auth: auth, ch: ch, folder: make(map[string]map[string]string)})
	}
	kept := 0
	for round := range 12 {
		for range 60 {
			at := filepath.Join(root, folders(r))
			file := filepath.Join(at, fmt.Sprintf("a%d", r.IntN(5)))
			// Many of these fail, since what they need is not there.
			switch r.IntN(8) {
			case 0, 1:
				_ = os.MkdirAll(at, 0o755)
				_ = os.WriteFile(file, make([]byte, r.IntN(100)), 0o644)
			case 2:
				_ = os.WriteFile(file, make([]byte, r.IntN(100)), 0o644)
			case 3:
				_ = os.WriteFile(file+".tmp", make([]byte, r.IntN(100)), 0o644)
				_ = os.Rename(file+".tmp", file)
			case 4:
				_ = os.Remove(file)
			case 5:
				_ = os.Rename(at, filepath.Join(root, folders(r)))
			case 6:
				if r.IntN(3) == 0 {
					_ = os.RemoveAll(at)
				}
			case 7:
				away := filepath.Join(outside, fmt.Sprint(r.IntN(3)))
				if os.Rename(at, away) != nil {
					_ = os.Rename(away, at)
				}
			}
			for _, c := range both {
				if r.IntN(3) == 0 {
					c.takeReports()
					c.list(folders(r))
				}
			}
		}
		for _, c := range both {
			c.list(".")
		}
		for i, c := range both {
			c.settle(root, fmt.Sprintf("round %d: session %d", round, i))
			kept += len(c.folder)
		}
	}
	if kept == 0 {
		t.Error("no copy was left to compare")
	}
	t.Logf("%d copies compared", kept)
}
