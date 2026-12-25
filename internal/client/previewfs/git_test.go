package previewfs

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"kong/internal/kongrpc"
)

func TestRemotePathHelpers(t *testing.T) {
	if rel, ok := RemoteRelativeSlashPath("/Users/dev/Kong", "/Users/dev/Kong/internal/kongd/git_ops.go"); !ok || rel != "internal/kongd/git_ops.go" {
		t.Fatalf("posix remote rel failed: ok=%v rel=%q", ok, rel)
	}
	if rel, ok := RemoteRelativeSlashPath(`F:\AI\Apps\ComfyUI-aki`, `f:\AI\Apps\ComfyUI-aki\web\app.ts`); !ok || rel != "web/app.ts" {
		t.Fatalf("windows remote rel failed: ok=%v rel=%q", ok, rel)
	}
	if got := JoinRemotePath(`C:\Users\dev`, "work"); got != `C:\Users\dev\work` {
		t.Fatalf("JoinRemotePath windows = %q", got)
	}
	if got := JoinRemotePath("/Users/dev", "Kong"); got != "/Users/dev/Kong" {
		t.Fatalf("JoinRemotePath posix = %q", got)
	}
	if got := RemotePathBase(`C:\Users\dev\Kong\`); got != "Kong" {
		t.Fatalf("RemotePathBase windows = %q", got)
	}
}

func TestGitInfoThatCouldNotBeLearnedIsAskedForAgain(t *testing.T) {
	cache := NewGitCache()
	away := true
	call := func(_ context.Context, _ string, _, out any) error {
		if away {
			return errors.New("no road")
		}
		*out.(*kongrpc.FSGitInfoOutput) = kongrpc.FSGitInfoOutput{IsRepo: true, Root: "/repo", Files: map[string]string{"a.go": "M"}}
		return nil
	}
	mod := time.Unix(1, 0)
	if info, ok := LoadGitFileInfo(context.Background(), cache, call, "k", "/repo/a.go", mod); ok || info.RepoRoot != "" {
		t.Fatalf("without an answer: %+v, %v", info, ok)
	}
	away = false
	if info, ok := LoadGitFileInfo(context.Background(), cache, call, "k", "/repo/a.go", mod); !ok || info.Status != "M" {
		t.Fatalf("with an answer: %+v, %v", info, ok)
	}
}

func TestGitCacheInvalidatePrefix(t *testing.T) {
	cache := NewGitCache()
	calls := 0
	call := func(_ context.Context, method string, in any, out any) error {
		if method != "fs.git_info" {
			t.Fatalf("unexpected method %q", method)
		}
		calls++
		*out.(*kongrpc.FSGitInfoOutput) = kongrpc.FSGitInfoOutput{
			IsRepo: true,
			Root:   "/repo",
			Files:  map[string]string{"a.go": "M", "sub/b.go": "M"},
		}
		return nil
	}
	mod := time.Unix(1, 0)

	LoadGitFileInfo(context.Background(), cache, call, "@srv//repo/a.go", "/repo/a.go", mod)
	LoadGitFileInfo(context.Background(), cache, call, "@srv//repo/a.go", "/repo/a.go", mod)
	LoadGitFileInfo(context.Background(), cache, call, "@srv//repo/sub/b.go", "/repo/sub/b.go", mod)
	if calls != 2 {
		t.Fatalf("expected 2 RPCs before invalidation, got %d", calls)
	}

	cache.InvalidatePrefix("@srv//repo")
	LoadGitFileInfo(context.Background(), cache, call, "@srv//repo/a.go", "/repo/a.go", mod)
	LoadGitFileInfo(context.Background(), cache, call, "@srv//repo/sub/b.go", "/repo/sub/b.go", mod)
	if calls != 4 {
		t.Fatalf("expected refetch after invalidation, got %d RPCs", calls)
	}

	// A sibling path with the same textual prefix but outside the repo stays cached.
	LoadGitFileInfo(context.Background(), cache, call, "@srv//repo2/c.go", "/repo2/c.go", mod)
	LoadGitFileInfo(context.Background(), cache, call, "@srv//repo2/c.go", "/repo2/c.go", mod)
	if calls != 5 {
		t.Fatalf("expected sibling repo path to stay cached, got %d RPCs", calls)
	}
}

// A file whose changes are all staged, or that is new, takes no more round
// trips than another, and a computer that could not say is not "no changes".
func TestLoadGitDiffTakesOneRoundTrip(t *testing.T) {
	const trip = 200 * time.Millisecond
	away := errors.New("no road")
	for name, tc := range map[string]struct {
		status, unstaged, staged string
		err                      error
		diff, kind               string
		trips                    int
	}{
		"not staged":        {status: "M", unstaged: "-a\n+b\n", diff: "-a\n+b\n", kind: "update", trips: 1},
		"staged":            {status: "M", staged: "+c\n", diff: "+c\n", kind: "update", trips: 1},
		"both":              {status: "M", unstaged: "+b\n", staged: "+c\n", diff: "+b\n", kind: "update", trips: 1},
		"added":             {status: "A", staged: "+new\n", diff: "+new\n", kind: "add", trips: 1},
		"added, says none":  {status: "A", diff: "the text", kind: "add", trips: 2},
		"not tracked":       {status: "U", diff: "the text", kind: "add", trips: 1},
		"nothing changed":   {status: "M", err: errors.New("no changes"), trips: 1},
		"the road was lost": {status: "R", err: away, trips: 1},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				call := func(_ context.Context, method string, in, out any) error {
					time.Sleep(trip)
					if errors.Is(tc.err, away) {
						return away
					}
					switch method {
					case "fs.git_diff":
						diff := tc.unstaged
						if in.(kongrpc.FSGitDiffInput).Staged {
							diff = tc.staged
						}
						out.(*kongrpc.FSGitDiffOutput).Diff = diff
					case "fs.read":
						out.(*kongrpc.FSReadOutput).Content = "the text"
					}
					return nil
				}
				begin := time.Now()
				diff, kind, err := LoadGitDiff(call, GitFileInfo{RepoRoot: "/repo", Status: tc.status}, "/repo/a.go")
				if tc.err != nil {
					if err == nil || err.Error() != tc.err.Error() {
						t.Fatalf("err = %v, want %v", err, tc.err)
					}
				} else if err != nil || diff != tc.diff || kind != tc.kind {
					t.Fatalf("got %q %q %v, want %q %q", diff, kind, err, tc.diff, tc.kind)
				}
				if took := time.Since(begin); took != time.Duration(tc.trips)*trip {
					t.Fatalf("took %v, want %d round trips", took, tc.trips)
				}
			})
		})
	}
}
