//go:build !ios && !android

package wsfsclient

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"kong/internal/kongproto"
)

func newRecoveryClient(tr *mockWSFSTransport, onRevoked func()) *Client {
	return New(Options{
		Attachment: kongproto.WorkspaceAttachment{
			AttachmentID:    "att-1",
			CapabilityToken: "tok-1",
			RepoName:        "repo",
			InitialGen:      1,
		},
		Transport: tr,
		OnRevoked: onRevoked,
	})
}

func TestWSFSClientRevivesLapsedLeaseAndSendsTheRequestAgain(t *testing.T) {
	t.Parallel()
	tr := newMockWSFSTransport()
	tr.files["main.go"] = []byte("package main\n")
	tr.lapsed = true
	cli := newRecoveryClient(tr, nil)
	defer cli.Close(false)

	// Several requests meet the lapsed lease at once. One renewal serves
	// them all, and none of them reports the failure.
	const requests = 8
	errs := make([]error, requests)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = cli.Stat(context.Background(), "main.go")
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("request %d failed although the lease can be renewed: %v", i, err)
		}
	}
	tr.mu.Lock()
	renewals := tr.renewCalls
	tr.mu.Unlock()
	if renewals != 1 {
		t.Fatalf("renewals = %d, want 1", renewals)
	}
	if cli.IsDown() {
		t.Fatal("a renewed lease must not leave the client down")
	}
}

func TestWSFSClientComesBackWhenTheHostDoes(t *testing.T) {
	t.Parallel()
	tr := newMockWSFSTransport()
	tr.files["main.go"] = []byte("package main\n")
	tr.offline = true
	cli := newRecoveryClient(tr, nil)
	defer cli.Close(false)
	ctx := context.Background()

	if _, err := cli.Stat(ctx, "main.go"); err == nil {
		t.Fatal("Stat reached a host that is offline")
	}
	// From then on requests fail at once instead of waiting on the network.
	if _, err := cli.Stat(ctx, "main.go"); !errors.Is(err, ErrLinkDown) {
		t.Fatalf("Stat while the host is away = %v, want ErrLinkDown", err)
	}
	if !cli.IsDown() {
		t.Fatal("the host is away, so the client must be down")
	}

	tr.mu.Lock()
	tr.offline = false
	tr.mu.Unlock()
	deadline := time.Now().Add(8 * time.Second)
	for {
		if _, err := cli.Stat(ctx, "main.go"); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the client did not come back with the host: down=%v", cli.IsDown())
		}
		time.Sleep(50 * time.Millisecond)
	}
	if cli.IsDown() {
		t.Fatal("the host answers again, so the client must not stay down")
	}
}

func TestWSFSClientEndsWhenTheHostLostTheLease(t *testing.T) {
	t.Parallel()
	tr := newMockWSFSTransport()
	tr.files["main.go"] = []byte("package main\n")
	tr.gone = true
	revoked := make(chan struct{})
	cli := newRecoveryClient(tr, func() { close(revoked) })
	defer cli.Close(false)

	cli.kickRenew()
	select {
	case <-revoked:
	case <-time.After(5 * time.Second):
		t.Fatal("a lease the host no longer has must end the client")
	}
	if _, err := cli.Stat(context.Background(), "main.go"); !errors.Is(err, ErrLinkDown) {
		t.Fatalf("Stat after the lease was lost = %v, want ErrLinkDown", err)
	}

	// Nothing can bring the lease back, so the loop stops asking.
	time.Sleep(renewMinGap + 2*renewRetryInterval)
	tr.mu.Lock()
	renewals := tr.renewCalls
	tr.mu.Unlock()
	if renewals != 1 {
		t.Fatalf("renewals = %d, want the single one that found the lease gone", renewals)
	}
}

func TestRevokedOwnerCanCloseTheClientFromTheCallback(t *testing.T) {
	t.Parallel()
	tr := newMockWSFSTransport()
	tr.files["main.go"] = []byte("package main\n")
	closed := make(chan struct{})
	var cli *Client
	cli = newRecoveryClient(tr, func() {
		// The mount manager unmounts the workspace from here, and that
		// closes the client, which waits for its background loops.
		cli.Close(true)
		close(closed)
	})

	tr.streamCh <- `{"type":"revoked","attachment_id":"att-1"}`
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close called from the revoked callback did not return")
	}
}

func TestChangesStreamReconnectClearsWhatChangedInTheGap(t *testing.T) {
	t.Parallel()
	tr := newMockWSFSTransport()
	tr.files["main.go"] = []byte("package main\n")
	cli := newRecoveryClient(tr, nil)
	defer cli.Close(false)
	ctx := context.Background()

	const before = "package main\n"
	got, _, err := cli.ReadAt(ctx, "main.go", 0, 64)
	if err != nil || string(got) != before {
		t.Fatalf("ReadAt = %q, %v", got, err)
	}

	// The stream drops. The host then changes the file, and a response
	// the client receives in the meantime reports the new generation.
	// That report does not mean the client saw the change itself.
	close(tr.streamEnd)
	const after = "package main\nfunc main() {}\n"
	tr.mu.Lock()
	tr.files["main.go"] = []byte(after)
	tr.files["other.go"] = []byte("package other\n")
	tr.gen++
	changed := tr.gen
	tr.mu.Unlock()
	// The stat of main.go is cached, so another file stands for the
	// request whose response carries the new generation.
	if _, err := cli.Stat(ctx, "other.go"); err != nil {
		t.Fatalf("Stat other.go: %v", err)
	}
	if cli.WorkspaceGen() != changed {
		t.Fatalf("workspace generation = %d, want %d from the response", cli.WorkspaceGen(), changed)
	}
	deadline := time.Now().Add(5 * time.Second)
	for cli.streamGen.Load() != changed {
		if time.Now().After(deadline) {
			t.Fatal("the changes stream did not reconnect")
		}
		time.Sleep(5 * time.Millisecond)
	}

	got, _, err = cli.ReadAt(ctx, "main.go", 0, 64)
	if err != nil || string(got) != after {
		t.Fatalf("ReadAt after the stream came back = %q, %v; want %q", got, err, after)
	}
}
