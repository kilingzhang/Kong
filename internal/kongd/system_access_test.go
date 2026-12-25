//go:build darwin && !ios

package kongd

import (
	"context"
	"testing"
	"time"

	"kong/internal/daemonctl"
	"kong/internal/kongproto"
)

// linkedForFileAccess links two computers, B without file access, and returns
// B with what A knows of its file access.
func linkedForFileAccess(t *testing.T, ctx context.Context) (srvB *Server, askB func(), known func() string) {
	t.Helper()
	t.Setenv("KONG_FSKIT_TEST_SOCKET", "off")
	srvA, dirA, cardA := startLinkedTestServer(t, daemonctl.Config{})
	srvB, dirB, cardB := startLinkedTestServer(t, daemonctl.Config{})
	cliA, cliB := dialLocalControl(t, ctx, dirA), dialLocalControl(t, ctx, dirB)
	linkTestServers(t, ctx, srvA, srvB, cliA, cliB, cardA, cardB)
	known = func() string {
		p, ok := roomComputers{srvA}.peer(cardB.HostID)
		if !ok || !p.online {
			return ""
		}
		return p.mount
	}
	eventually(t, "A to see B's file access as it is", func() bool {
		m := known()
		return m != "" && m != kongproto.AttachedWorkspaceStatusReady
	})
	return srvB, func() {
		if err := cliB.Call(ctx, "server.status", nil, nil); err != nil {
			t.Fatal(err)
		}
	}, known
}

// TestOthersLearnWhenFileAccessComesOn: the person switches file access on in
// the system's settings, and the other computers see it without asking again.
func TestOthersLearnWhenFileAccessComesOn(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	srvB, _, known := linkedForFileAccess(t, ctx)

	srvB.awaitFileAccess(20*time.Millisecond, 30*time.Second)
	time.Sleep(100 * time.Millisecond)
	if known() == kongproto.AttachedWorkspaceStatusReady {
		t.Fatal("A sees file access before it is on")
	}
	t.Setenv("KONG_FSKIT_TEST_SOCKET", "on")
	eventually(t, "A to learn that file access is on", func() bool { return known() == kongproto.AttachedWorkspaceStatusReady })
}

// TestAskingAComputerTellsTheOthersItsFileAccess: file access was switched on or
// off without Set Up, so nothing waits for it. Whoever asks that computer how it
// is, as Check Again does, has it tell the others.
func TestAskingAComputerTellsTheOthersItsFileAccess(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	_, askB, known := linkedForFileAccess(t, ctx)

	t.Setenv("KONG_FSKIT_TEST_SOCKET", "on")
	askB()
	eventually(t, "A to learn that file access is on", func() bool { return known() == kongproto.AttachedWorkspaceStatusReady })
	t.Setenv("KONG_FSKIT_TEST_SOCKET", "off")
	askB()
	eventually(t, "A to learn that file access is off again", func() bool { return known() != kongproto.AttachedWorkspaceStatusReady })
}

// Finding out takes the system a moment. Nobody waits for that but the first
// who asks, and a system that does not answer holds up nothing.
func TestSystemAccessIsFoundOutBeside(t *testing.T) {
	srv := managementServer(t)
	a := &srv.meshSync.access
	answers := make(chan string)
	asked := make(chan struct{}, 8)
	a.ask = func() systemAccess {
		asked <- struct{}{}
		status := <-answers
		return systemAccess{files: status == kongproto.AttachedWorkspaceStatusReady, filesStatus: status}
	}
	go func() { answers <- kongproto.AttachedWorkspaceStatusFSKitDisabled }()
	if got := srv.systemAccess(); got.files || got.filesStatus != kongproto.AttachedWorkspaceStatusFSKitDisabled {
		t.Fatalf("the first answer is %+v", got)
	}
	<-asked

	a.mu.Lock()
	a.foundAt = time.Now().Add(-2 * systemAccessMaxAge)
	a.mu.Unlock()
	started := time.Now()
	for range 3 {
		if st := srv.status(nil); st.Capabilities.AttachedWorkspaceStatus != kongproto.AttachedWorkspaceStatusFSKitDisabled {
			t.Fatalf("while finding out, the status says %q", st.Capabilities.AttachedWorkspaceStatus)
		}
	}
	if took := time.Since(started); took > 2*time.Second {
		t.Fatalf("the status waited %v for the system", took)
	}
	<-asked
	answers <- kongproto.AttachedWorkspaceStatusReady
	eventually(t, "the new answer", func() bool { return srv.systemAccess().files })
	if len(asked) != 0 {
		t.Fatalf("one aged answer had it found out %d times", 1+len(asked))
	}
}
