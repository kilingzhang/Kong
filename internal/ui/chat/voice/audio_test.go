package voice

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
)

type remoteAudioTestHost struct {
	*fakeHost
	usesGatewayFS bool
	fetchCalls    atomic.Int32
	fetched       chan struct{}
}

func (h *remoteAudioTestHost) UsesGatewayFS(string) bool        { return h.usesGatewayFS }
func (h *remoteAudioTestHost) HasControlBackendFor(string) bool { return h.usesGatewayFS }
func (h *remoteAudioTestHost) CallServerNode(_ context.Context, _ string, method string, _ any, out any) error {
	if method == "fs.stat" {
		if st, ok := out.(*kongrpc.FSStatOutput); ok {
			st.Exists = true
			st.Size = 128
		}
	}
	return nil
}
func (h *remoteAudioTestHost) FetchNodeMediaToCache(context.Context, pathfmt.MediaFile) (string, error) {
	h.fetchCalls.Add(1)
	if h.fetched != nil {
		select {
		case h.fetched <- struct{}{}:
		default:
		}
	}
	return "", nil
}

func TestLocalAudioOnRemoteServerAvoidsRemoteDownload(t *testing.T) {
	stateDir := t.TempDir()
	voiceDir := filepath.Join(stateDir, "voice")
	if err := os.MkdirAll(voiceDir, 0o755); err != nil {
		t.Fatal(err)
	}
	localClip := filepath.Join(voiceDir, "memo.wav")
	if err := os.WriteFile(localClip, []byte("not-decoded-yet"), 0o644); err != nil {
		t.Fatal(err)
	}

	h := &remoteAudioTestHost{
		fakeHost:      &fakeHost{stateDir: stateDir},
		usesGatewayFS: true,
		fetched:       make(chan struct{}, 1),
	}
	ctrl := New(h)

	if got := ctrl.ResolvedAudioSource("dev", localClip); got != localClip {
		t.Fatalf("ResolvedAudioSource(local client file) = %q, want %q", got, localClip)
	}
	if ctrl.RemoteAudioLoading("dev", localClip) {
		t.Fatal("expected RemoteAudioLoading false for local client recording")
	}

	ctrl.ToggleAudioPlaybackForServer("dev", localClip)
	if n := h.fetchCalls.Load(); n != 0 {
		t.Fatalf("expected zero remote fetches for local recording, got %d", n)
	}
	if ctrl.RemoteAudioLoading("dev", localClip) {
		t.Fatal("expected RemoteAudioLoading to stay false for local recording")
	}

	// Non-existent remote workspace audio on "dev" still uses remote loading.
	remoteClip := "/Users/dev/Kong/testdata/remote.wav"
	if ctrl.RemoteAudioLoading("dev", remoteClip) {
		t.Fatal("expected initial RemoteAudioLoading false before toggle")
	}
	ctrl.ToggleAudioPlaybackForServer("dev", remoteClip)
	select {
	case <-h.fetched:
	case <-time.After(2 * time.Second):
		t.Fatal("expected remote clip on dev to trigger FetchNodeMediaToCache")
	}
	if n := h.fetchCalls.Load(); n == 0 {
		t.Fatal("expected fetchCalls > 0 for remote clip")
	}
}

func TestPlaybackErrorDoesNotClobberActiveClip(t *testing.T) {
	ctrl := New(&fakeHost{})
	ctrl.Playback.mu.Lock()
	ctrl.Playback.source = "playing.wav"
	ctrl.Playback.playing = true
	ctrl.Playback.pos = 3 * time.Second
	ctrl.Playback.dur = 9 * time.Second
	ctrl.Playback.mu.Unlock()

	ctrl.setPlaybackError("broken.wav", "audio file not found")

	active, playing, pos, dur, errMsg := ctrl.AudioPlaybackState("playing.wav")
	if !active || !playing || pos != 3*time.Second || dur != 9*time.Second || errMsg != "" {
		t.Fatalf("active clip state changed: active=%v playing=%v pos=%v dur=%v err=%q", active, playing, pos, dur, errMsg)
	}
	active, playing, _, _, errMsg = ctrl.AudioPlaybackState("broken.wav")
	if active || playing || errMsg != "audio file not found" {
		t.Fatalf("failed clip state = active=%v playing=%v err=%q", active, playing, errMsg)
	}
}

// Drawing asks for the length of a recording on every frame. The file is only
// looked at now and then, and a change still shows.
func TestAudioMetaIsNotReadFromDiskOnEveryFrame(t *testing.T) {
	path := filepath.Join(t.TempDir(), "memo.wav")
	if err := os.WriteFile(path, []byte("one"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctrl := New(&fakeHost{stateDir: t.TempDir()})
	first := ctrl.ProbeAudioMeta(path)
	ctrl.ProbeAudioMeta(path)
	if err := os.WriteFile(path, []byte("longer"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := ctrl.ProbeAudioMeta(path); got != first {
		t.Fatalf("the file was read again at once: %+v", got)
	}
	ctrl.AudioCache.checkedAt[path] = time.Now().Add(-audioMetaFreshFor)
	if got := ctrl.ProbeAudioMeta(path); got.SizeBytes != 6 {
		t.Fatalf("the change does not show: %+v", got)
	}
}
