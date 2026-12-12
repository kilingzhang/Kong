package previewfs

import (
	"context"
	"testing"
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

	LoadGitFileInfo(cache, call, "@srv//repo/a.go", "/repo/a.go", mod)
	LoadGitFileInfo(cache, call, "@srv//repo/a.go", "/repo/a.go", mod)
	LoadGitFileInfo(cache, call, "@srv//repo/sub/b.go", "/repo/sub/b.go", mod)
	if calls != 2 {
		t.Fatalf("expected 2 RPCs before invalidation, got %d", calls)
	}

	cache.InvalidatePrefix("@srv//repo")
	LoadGitFileInfo(cache, call, "@srv//repo/a.go", "/repo/a.go", mod)
	LoadGitFileInfo(cache, call, "@srv//repo/sub/b.go", "/repo/sub/b.go", mod)
	if calls != 4 {
		t.Fatalf("expected refetch after invalidation, got %d RPCs", calls)
	}

	// A sibling path with the same textual prefix but outside the repo stays cached.
	LoadGitFileInfo(cache, call, "@srv//repo2/c.go", "/repo2/c.go", mod)
	LoadGitFileInfo(cache, call, "@srv//repo2/c.go", "/repo2/c.go", mod)
	if calls != 5 {
		t.Fatalf("expected sibling repo path to stay cached, got %d RPCs", calls)
	}
}
