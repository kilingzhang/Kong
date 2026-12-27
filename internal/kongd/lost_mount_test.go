//go:build !ios && !android

package kongd

import (
	"context"
	"strings"
	"testing"
	"time"

	"kong/internal/kongproto"
)

// The system takes a mount away without telling the server: on macOS it ends
// the file system extension when Kong.app is replaced, and the folder of every
// chat is empty from then on
// (docs/incidents/2026-12-26-an-update-emptied-the-project-folders.md).
func TestAFolderTheSystemRemovedIsMountedAgain(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	sess := p.create(t, ctx, nil)
	p.send(t, ctx, sess.ID, "first")
	mounts := p.chat.transports.wsfsMounts
	mounter := mounts.mounter.(*testInMemMounter)
	device := p.session(t, sess.ID).ProjectHost
	if !p.chat.folderThere(device, sess.ID) {
		t.Fatal("the folder is not there after the first message")
	}

	// A turn that runs does not wait for the next message: the watch finds the
	// mount gone and puts it back.
	now := time.Now()
	mounter.gone.Store(true)
	if p.chat.folderThere(device, sess.ID) {
		t.Fatal("an empty folder counts as the project's folder")
	}
	mounts.restoreLost(now)
	if mounter.gone.Load() || mounter.tries.Load() != 1 {
		t.Fatalf("the mount was not put back: gone=%v after %d tries", mounter.gone.Load(), mounter.tries.Load())
	}
	if !p.chat.folderThere(device, sess.ID) {
		t.Fatal("the folder that was put back is not used")
	}

	// With the file system extension off nothing can be mounted. The tries are
	// spaced out, because each one runs a program of the system.
	mounter.refuse.Store(true)
	mounter.gone.Store(true)
	mounts.restoreLost(now)
	mounts.restoreLost(now.Add(time.Second))
	if got := mounter.tries.Load(); got != 2 {
		t.Fatalf("%d tries, want one more and none a second later", got-1)
	}
	mounts.restoreLost(now.Add(lostMountCheckEvery))
	if got := mounter.tries.Load(); got != 3 {
		t.Fatalf("%d tries, want another after the wait", got)
	}

	// A message says why it cannot go on. It does not start the agent in the
	// empty folder.
	started := len(p.prompts())
	_, err := p.chat.rpc.CallRaw(ctx, "agent.turn.start", map[string]any{"session_id": sess.ID, "prompt": "second", "skip_translation": true})
	if err == nil || !strings.Contains(err.Error(), kongproto.ErrCodeMountUnavailable) {
		t.Fatalf("a message without the folder: %v, want %s", err, kongproto.ErrCodeMountUnavailable)
	}
	if got := len(p.prompts()); got != started {
		t.Fatalf("the agent got %d more message(s) in an empty folder", got-started)
	}

	// Once mounting works, the next message mounts the folder anew.
	mounter.refuse.Store(false)
	made := mounter.mounts.Load()
	p.send(t, ctx, sess.ID, "third")
	if mounter.mounts.Load() != made+1 || mounter.gone.Load() {
		t.Fatalf("the folder was not mounted anew: %d mounts made, gone=%v", mounter.mounts.Load()-made, mounter.gone.Load())
	}
	if !p.chat.folderThere(device, sess.ID) {
		t.Fatal("the folder mounted anew is not used")
	}
}

// An install by hand asks the server how many chats work right now in a folder
// of another computer, and waits for none: replacing Kong.app takes those
// folders away for a moment.
func TestTheStatusCountsChatsWorkingInAMountedFolder(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	p := newChatHomePair(t, ctx)
	sess := p.create(t, ctx, nil)
	p.send(t, ctx, sess.ID, "first")
	inUse := func() int { return p.chat.status(nil).FoldersInUse }
	eventually(t, "the first turn to end", func() bool { return inUse() == 0 })
	if !p.mounted(sess.ID) {
		t.Fatal("the folder is not mounted after the first message")
	}

	p.chat.engine.setHold(true)
	callInto(t, ctx, p.chat.rpc, "agent.turn.start", map[string]any{"session_id": sess.ID, "prompt": "second", "skip_translation": true}, nil)
	eventually(t, "the agent to work", func() bool { return p.chat.agent.HasActiveTurn(sess.ID) })
	if got := inUse(); got != 1 {
		t.Fatalf("%d chats count as working in a mounted folder, want 1", got)
	}
	if got := p.project.status(nil).FoldersInUse; got != 0 {
		t.Fatalf("the project's computer counts %d, and it mounts nothing", got)
	}
	p.chat.engine.endHeldTurn("completed")
	eventually(t, "the count to go back to none", func() bool { return inUse() == 0 })
}
