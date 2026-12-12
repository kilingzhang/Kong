package termsvc

import (
	"testing"
)

func TestRestartSpawnFailureNotifiesViewers(t *testing.T) {
	sess := &session{
		svc:  &Service{},
		id:   "term-1",
		cwd:  t.TempDir(),
		subs: make(map[*mirrorSub]struct{}),
	}
	sub := &mirrorSub{sess: sess, wake: make(chan struct{}, 1), done: make(chan struct{})}
	sess.subs[sub] = struct{}{}

	if _, err := sess.restart("", []string{"/nonexistent/kong-tear-shell"}); err == nil {
		t.Fatal("expected restart with a missing executable to fail")
	}

	info := sess.snapshotInfo()
	if !info.Exited || info.ExitCode != -1 {
		t.Fatalf("failed restart left session running-looking: exited=%v code=%d", info.Exited, info.ExitCode)
	}
	meta := sub.takeMeta()
	if meta == nil || !meta.Exited {
		t.Fatalf("attached viewer was not notified of the exit state: %+v", meta)
	}
	select {
	case <-sub.wake:
	default:
		t.Fatal("attached viewer pump was not woken")
	}
}
