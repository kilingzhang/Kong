//go:build !ios && !android

package wsfsmount_test

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/wsfs"
	"kong/internal/wsfsclient"
)

// distantHost is the workspace host behind a road. Each request takes a time of
// its own in both directions, so that replies overtake each other and the
// reports of changes. It counts what was asked.
type distantHost struct {
	liveLeaseTransport
	wait func() time.Duration

	mu    sync.Mutex
	asked map[string]int
}

func (h *distantHost) Call(ctx context.Context, method string, in, out any) error {
	h.mu.Lock()
	h.asked[method]++
	h.mu.Unlock()
	time.Sleep(h.wait())
	err := h.liveLeaseTransport.Call(ctx, method, in, out)
	time.Sleep(h.wait())
	return err
}

// requests counts what was asked besides the renewal of the lease.
func (h *distantHost) requests() (n int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for method, count := range h.asked {
		if !strings.HasPrefix(method, "wsfs.lease.") {
			n += count
		}
	}
	return n
}

func newDistantClient(t *testing.T, root string, wait func() time.Duration) (*wsfsclient.Client, *distantHost) {
	t.Helper()
	store := wsfs.NewLeaseStore()
	store.SetDisableSleepLock(true)
	t.Cleanup(store.CloseAll)
	lease, err := store.CreateLease(wsfs.CreateLeaseOptions{
		HostDeviceKey: "host-a", SessionID: "sess-kept", RepoName: "repo", RootPath: root,
		RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		t.Fatal(err)
	}
	host := &distantHost{wait: wait, asked: map[string]int{}}
	host.store = store
	client := wsfsclient.New(wsfsclient.Options{Attachment: lease.Attachment, Transport: host})
	client.TuneForOSMount()
	t.Cleanup(func() { client.Close(false) })
	return client, host
}

func putFile(t *testing.T, root, rel, data string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

// Programs on both computers change, move and delete the same files at once,
// over a road on which answers and reports overtake each other. Once it is
// quiet, the copies kept here must be what is on the disk there.
func TestKeptCopiesEndUpAsTheDisk(t *testing.T) {
	for seed := range uint64(6) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			for d := range 5 {
				for f := range 6 {
					putFile(t, root, fmt.Sprintf("d%d/f%d.txt", d, f), "first")
				}
			}
			putFile(t, root, "node_modules/pkg/index.js", "x")
			var mu sync.Mutex
			shared := rand.New(rand.NewPCG(seed, 1))
			client, _ := newDistantClient(t, root, func() time.Duration {
				mu.Lock()
				defer mu.Unlock()
				return time.Duration(shared.IntN(12)) * time.Millisecond
			})
			ctx := t.Context()
			end := time.Now().Add(4 * time.Second)
			var workers sync.WaitGroup
			start := func(n int, work func(r *rand.Rand)) {
				for i := range n {
					workers.Go(func() {
						r := rand.New(rand.NewPCG(seed, uint64(i+10*n)))
						for time.Now().Before(end) {
							work(r)
						}
					})
				}
			}
			anyFile := func(r *rand.Rand) string { return fmt.Sprintf("d%d/f%d.txt", r.IntN(7), r.IntN(9)) }
			// Programs here look around.
			start(4, func(r *rand.Rand) {
				switch r.IntN(3) {
				case 0:
					_, _ = client.ReaddirPlus(ctx, []string{".", "d0", "d1", "d2", "d5", "d6", "node_modules"}[r.IntN(7)])
				case 1:
					_, _ = client.Stat(ctx, anyFile(r))
				default:
					_, _, _ = client.ReadAt(ctx, anyFile(r), 0, 4096)
				}
			})
			// Programs here change files.
			start(2, func(r *rand.Rand) {
				p := anyFile(r)
				switch r.IntN(6) {
				case 0:
					_ = client.Remove(ctx, p, false)
				case 1:
					_ = client.Rename(ctx, p, anyFile(r), true)
				case 2:
					_ = client.Mkdir(ctx, path.Dir(p), 0o755, true)
				default:
					wb := client.NewWriteBuffer(p, true, true, false, nil)
					_ = client.StageWrite(ctx, wb, 0, []byte(strings.Repeat("r", 1+r.IntN(200))))
					_ = client.FlushWriteBuffer(ctx, wb)
				}
				time.Sleep(time.Duration(r.IntN(20)) * time.Millisecond)
			})
			// Programs there change them as well.
			start(3, func(r *rand.Rand) {
				p := filepath.Join(root, filepath.FromSlash(anyFile(r)))
				switch r.IntN(8) {
				case 0:
					_ = os.Remove(p)
				case 1:
					_ = os.Rename(p, filepath.Join(root, filepath.FromSlash(anyFile(r))))
				case 2:
					_ = os.RemoveAll(filepath.Dir(p))
				case 3:
					_ = os.Rename(filepath.Dir(p), filepath.Join(root, fmt.Sprintf("d%d", r.IntN(7))))
				default:
					_ = os.MkdirAll(filepath.Dir(p), 0o755)
					_ = os.WriteFile(p, []byte(strings.Repeat("h", 1+r.IntN(200))), 0o644)
				}
				time.Sleep(time.Duration(r.IntN(25)) * time.Millisecond)
			})
			workers.Wait()
			// Copies that nobody reports on live for three seconds.
			time.Sleep(3500 * time.Millisecond)
			compareWithDisk(t, client, root)
		})
	}
}

func compareWithDisk(t *testing.T, client *wsfsclient.Client, root string) {
	t.Helper()
	ctx := t.Context()
	same := func(rel string, st kongproto.WSFSStat, info fs.FileInfo, from string) {
		if (st.Kind == kongproto.WSFSKindDir) != info.IsDir() ||
			!info.IsDir() && st.Size != info.Size() || st.ModTimeUnixMs != info.ModTime().UnixMilli() {
			t.Errorf("%s says %s is %s of %d bytes at %d; the disk has %d bytes at %d", from, rel, st.Kind, st.Size, st.ModTimeUnixMs, info.Size(), info.ModTime().UnixMilli())
		}
	}
	err := filepath.WalkDir(root, func(full string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, full)
		rel = filepath.ToSlash(rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.IsDir() {
			want, _ := os.ReadFile(full)
			got, _, err := client.ReadAt(ctx, rel, 0, 4096)
			if err != nil || !bytes.Equal(got, want) {
				t.Errorf("reading %s: %d bytes, %v; the disk has %d", rel, len(got), err, len(want))
			}
		} else {
			entries, err := client.ReaddirPlus(ctx, rel)
			if err != nil {
				t.Errorf("listing %s: %v", rel, err)
			}
			listed := map[string]kongproto.WSFSStat{}
			for _, e := range entries {
				if e.Name != wsfsclient.VirtualNoIndexFile {
					listed[e.Name] = e.Stat
				}
			}
			onDisk, _ := os.ReadDir(full)
			for _, de := range onDisk {
				info, _ := de.Info()
				if st, ok := listed[de.Name()]; ok {
					same(path.Join(rel, de.Name()), st, info, "the listing")
				} else {
					t.Errorf("the listing of %s lacks %s", rel, de.Name())
				}
				delete(listed, de.Name())
			}
			for name := range listed {
				t.Errorf("the listing of %s still has %s", rel, name)
			}
		}
		st, err := client.Stat(ctx, rel)
		if err != nil {
			t.Errorf("looking up %s: %v", rel, err)
			return nil
		}
		same(rel, st, info, "the lookup")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for d := range 7 {
		for f := range 9 {
			rel := fmt.Sprintf("d%d/f%d.txt", d, f)
			if _, err := os.Lstat(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
				if _, err := client.Stat(ctx, rel); err == nil {
					t.Errorf("%s is still there for the lookup", rel)
				}
			}
		}
	}
}

// A search through a project that nobody changes costs a few requests once, and
// none when it runs again later.
func TestGoingThroughAQuietProjectAgainAsksNothing(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for d := range 30 {
		for f := range 10 {
			putFile(t, root, fmt.Sprintf("src/p%02d/f%d.go", d, f), "package p")
		}
	}
	client, host := newDistantClient(t, root, func() time.Duration { return 20 * time.Millisecond })
	walk := func() time.Duration {
		began := time.Now()
		if _, err := client.ReaddirPlus(t.Context(), "src"); err != nil {
			t.Fatal(err)
		}
		for d := range 30 {
			dir := fmt.Sprintf("src/p%02d", d)
			if _, err := client.Stat(t.Context(), dir); err != nil {
				t.Fatal(err)
			}
			entries, err := client.ReaddirPlus(t.Context(), dir)
			if err != nil || len(entries) != 10 {
				t.Fatalf("%d entries, %v", len(entries), err)
			}
			for _, e := range entries {
				if _, _, err := client.ReadAt(t.Context(), dir+"/"+e.Name, 0, 4096); err != nil {
					t.Fatal(err)
				}
			}
			// Tools ask for files that are not there in every folder.
			for _, missing := range []string{"package.json", "go.mod", ".gitignore"} {
				if _, err := client.Stat(t.Context(), dir+"/"+missing); err == nil {
					t.Fatal("found a file that is not there")
				}
			}
		}
		return time.Since(began)
	}
	first := walk()
	asked := host.requests()
	time.Sleep(3500 * time.Millisecond)
	second := walk()
	t.Logf("first: %d requests, %v; again: %d requests, %v", asked, first, host.requests()-asked, second)
	if again := host.requests() - asked; again != 0 {
		t.Errorf("going through it again took %d requests", again)
	}
}

// What an agent looks at when it starts is there before it is: its instructions,
// the heads of the skills, and the branch. None of it costs a round trip.
func TestAnAgentThatIsExpectedStartsWithoutAsking(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	putFile(t, root, ".git/HEAD", "ref: refs/heads/main\n")
	putFile(t, root, ".git/config", "[core]\n")
	putFile(t, root, "CLAUDE.md", "@AGENTS.md\n")
	putFile(t, root, "AGENTS.md", "Be kind.\n")
	putFile(t, root, ".claude/skills/one/SKILL.md", "one")
	putFile(t, root, ".claude/skills/one/more.md", "more")
	putFile(t, root, ".claude/commands/two.md", "two")
	for i := range 50 {
		putFile(t, root, fmt.Sprintf("src/f%d.go", i), "package p")
	}
	client, host := newDistantClient(t, root, func() time.Duration { return 10 * time.Millisecond })
	ctx := t.Context()
	client.ExpectAgent()
	time.Sleep(500 * time.Millisecond)
	ahead := host.requests()
	read := func(p, want string) {
		t.Helper()
		if got, _, err := client.ReadAt(ctx, p, 0, 4096); err != nil || string(got) != want {
			t.Errorf("%s reads %q, %v", p, got, err)
		}
	}
	start := func() {
		read("CLAUDE.md", "@AGENTS.md\n")
		read("AGENTS.md", "Be kind.\n")
		read(".claude/skills/one/SKILL.md", "one")
		read(".claude/commands/two.md", "two")
		read(".git/HEAD", "ref: refs/heads/main\n")
		read(".git/config", "[core]\n")
		if _, err := client.ReaddirPlus(ctx, ".claude/skills"); err != nil {
			t.Error(err)
		}
		for _, missing := range []string{".claude/settings.json", ".mcp.json", ".git/index", ".git/commondir", "src/.git"} {
			if _, err := client.Stat(ctx, missing); err == nil {
				t.Errorf("found %s", missing)
			}
		}
	}
	start()
	time.Sleep(3500 * time.Millisecond) // Copies that nobody reports on are gone by then.
	client.ExpectAgent()
	start()
	if ahead != 2 || host.requests() != ahead {
		t.Errorf("%d requests came ahead, and the agent made %d more", ahead, host.requests()-ahead)
	}
	putFile(t, root, ".git/HEAD.lock", "ref: refs/heads/new\n")
	if err := os.Rename(filepath.Join(root, ".git", "HEAD.lock"), filepath.Join(root, ".git", "HEAD")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	read(".git/HEAD", "ref: refs/heads/new\n")
}
