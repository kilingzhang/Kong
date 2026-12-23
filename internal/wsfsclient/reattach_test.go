//go:build !ios && !android

package wsfsclient

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"kong/internal/kongproto"
)

// restartingTransport is a host that forgets its leases when it restarts, and
// knows only the ones it gave since.
type restartingTransport struct {
	*mockWSFSTransport
	token atomic.Value
}

func (r *restartingTransport) Call(ctx context.Context, method string, in, out any) error {
	var auth kongproto.WSFSAuth
	raw, _ := json.Marshal(in)
	_ = json.Unmarshal(raw, &auth)
	if auth.CapabilityToken != r.token.Load() {
		return kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, "workspace attachment lease not found")
	}
	return r.mockWSFSTransport.Call(ctx, method, in, out)
}

// restart gives the host another token and starts its count of changes anew.
func (r *restartingTransport) restart(token string, files map[string][]byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.token.Store(token)
	r.writeSeq, r.gen = 0, 1
	for name, data := range files {
		r.files[name] = data
	}
}

// writeNow changes a file and waits until the host has it.
func writeNow(ctx context.Context, cli *Client, name string) error {
	wb := cli.NewWriteBuffer(name, true, true, false, nil)
	if err := cli.StageWrite(ctx, wb, 0, []byte("x")); err != nil {
		return err
	}
	return cli.FlushWriteBuffer(ctx, wb)
}

func newReattachingClient(t *testing.T, opts Options) (*Client, *restartingTransport) {
	t.Helper()
	tr := &restartingTransport{mockWSFSTransport: newMockWSFSTransport()}
	tr.token.Store("tok-1")
	opts.Attachment = kongproto.WorkspaceAttachment{AttachmentID: "att-1", CapabilityToken: "tok-1", RepoName: "repo"}
	opts.Transport = tr
	cli := New(opts)
	t.Cleanup(func() { cli.Close(true) })
	return cli, tr
}

// A host that restarted lends the folder again. The mount goes on with the new
// lease: what was asked for in between succeeds, and nothing from before the
// restart is taken for what the files say now.
func TestAMountOutlivesARestartOfTheHost(t *testing.T) {
	ctx := context.Background()
	var (
		cli   *Client
		tr    *restartingTransport
		asked atomic.Int32
	)
	cli, tr = newReattachingClient(t, Options{Reattach: func(context.Context) (kongproto.WorkspaceAttachment, error) {
		asked.Add(1)
		return kongproto.WorkspaceAttachment{AttachmentID: "att-1", CapabilityToken: tr.token.Load().(string), RepoName: "repo", InitialGen: 1}, nil
	}})
	tr.restart("tok-1", map[string][]byte{"a.txt": []byte("before")})
	if got := mustRead(t, cli, "a.txt", 16); string(got) != "before" {
		t.Fatalf("read %q", got)
	}
	for range 3 {
		if err := writeNow(ctx, cli, "b.txt"); err != nil {
			t.Fatal(err)
		}
	}
	if cli.MaxWriteSeq() != 3 {
		t.Fatalf("write seq = %d, want 3", cli.MaxWriteSeq())
	}

	tr.restart("tok-2", map[string][]byte{"a.txt": []byte("after")})
	if err := writeNow(ctx, cli, "c.txt"); err != nil {
		t.Fatalf("a change right after the restart: %v", err)
	}
	if got := mustRead(t, cli, "a.txt", 16); string(got) != "after" {
		t.Fatalf("read %q after the restart", got)
	}
	// A command on the host waits for the last change made here. A number from
	// before the restart would have it wait for one that never comes.
	if cli.MaxWriteSeq() != 1 || asked.Load() != 1 {
		t.Fatalf("write seq = %d, asked %d times, want 1 and once", cli.MaxWriteSeq(), asked.Load())
	}
}

func TestAMountEndsWhenTheHostDoesNotLendTheFolderAgain(t *testing.T) {
	revoked := make(chan struct{})
	cli, tr := newReattachingClient(t, Options{
		Reattach: func(context.Context) (kongproto.WorkspaceAttachment, error) {
			return kongproto.WorkspaceAttachment{}, kongproto.NewAPIError(kongproto.ErrCodeNotFound, 404, "project not found")
		},
		OnRevoked: func() { close(revoked) },
	})
	tr.restart("tok-2", nil)
	if _, err := cli.Stat(context.Background(), "a.txt"); err == nil {
		t.Fatal("a file of a folder that is gone was found")
	}
	cli.RenewSoon()
	select {
	case <-revoked:
	case <-time.After(5 * time.Second):
		t.Fatal("the mount was not told")
	}
	if !cli.Ended() {
		t.Fatal("the client goes on")
	}
}

// A turn cannot wait for ever for the computer that has its files.
func TestAHostThatStaysAwayIsReportedOnce(t *testing.T) {
	var away atomic.Int32
	cli, tr := newReattachingClient(t, Options{
		AwayAfter: 2 * time.Second,
		OnAway:    func() { away.Add(1) },
		Reattach: func(context.Context) (kongproto.WorkspaceAttachment, error) {
			return kongproto.WorkspaceAttachment{}, ErrLinkDown
		},
	})
	tr.mu.Lock()
	tr.offline = true
	tr.mu.Unlock()
	_, _ = cli.Stat(context.Background(), "a.txt")
	for deadline := time.Now().Add(10 * time.Second); away.Load() == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("nobody was told that the host stays away")
		}
	}
	time.Sleep(renewRetryInterval + time.Second)
	if away.Load() != 1 || cli.Ended() {
		t.Fatalf("told %d times, ended %v: the mount has to wait for the host", away.Load(), cli.Ended())
	}
}
