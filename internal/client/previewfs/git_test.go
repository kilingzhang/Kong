package previewfs

import "testing"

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
