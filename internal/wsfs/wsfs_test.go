//go:build !ios && !android

package wsfs

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

func TestWSFSLeaseOpsPermissionsAndVirtualGit(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	extraDir := filepath.Join(tmp, "ue-engine")
	outsideDir := filepath.Join(tmp, "secret-outside")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(extraDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(repo, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".git", "config"), []byte("[remote \"origin\"]\n\turl = https://alice:s3cr3t@example.com/repo.git\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".git", "packed-refs"), []byte("secret-git-internals"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "src", "run.sh"), []byte("#!/bin/sh\necho old\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extraDir, "Engine.ini"), []byte("[Core]\nVersion=5.5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outsideDir, "id_rsa"), []byte("PRIVATE"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Symlink inside repo pointing outside root must never escape.
	_ = os.Symlink(filepath.Join(outsideDir, "id_rsa"), filepath.Join(repo, "src", "leak"))

	store := NewLeaseStore()
	store.SetDisableSleepLock(true)
	t.Cleanup(store.CloseAll)

	lease, err := store.CreateLease(CreateLeaseOptions{
		HostDeviceKey: "host-a",
		SessionID:     "sess-1",
		RepoName:      "repo",
		RootPath:      repo,
		RuntimeMode:   agentproto.RuntimeModeWorkspaceWrite,
		ExtraRoots: []kongproto.ExtraRoot{
			{Alias: "ue", Scope: kongproto.ExtraRootScopeDir, ReadOnly: true, HostPath: extraDir},
		},
	})
	if err != nil {
		t.Fatalf("CreateLease: %v", err)
	}
	for _, er := range lease.Attachment.ExtraRoots {
		if er.HostPath != "" {
			t.Fatalf("wire ExtraRoot leaked HostPath: %+v", er)
		}
	}

	auth := kongproto.WSFSAuth{
		AttachmentID:    lease.Attachment.AttachmentID,
		CapabilityToken: lease.Attachment.CapabilityToken,
	}

	// Bad token rejected.
	if _, err := store.Stat(kongproto.WSFSStatInput{
		WSFSAuth: kongproto.WSFSAuth{AttachmentID: auth.AttachmentID, CapabilityToken: "bad"},
		Path:     "src/run.sh",
	}); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized, got %v", err)
	}

	// Symlink escape rejected.
	if _, err := store.Read(kongproto.WSFSReadInput{WSFSAuth: auth, Path: "src/leak"}, false); err == nil {
		t.Fatal("expected symlink escape read to fail")
	}

	// Path traversal rejected.
	if _, err := store.Stat(kongproto.WSFSStatInput{WSFSAuth: auth, Path: "../secret-outside/id_rsa"}); err == nil {
		t.Fatal("expected traversal stat to fail")
	}

	// ReaddirPlus lists .git as read-only and Virtual .git hides internals + strips URL credentials.
	rootDir, err := store.ReaddirPlus(kongproto.WSFSReaddirPlusInput{WSFSAuth: auth, Path: "."})
	if err != nil {
		t.Fatalf("ReaddirPlus(.): %v", err)
	}
	if len(rootDir.Entries) != 2 || rootDir.Entries[0].Name != ".git" || !rootDir.Entries[0].Stat.ReadOnly {
		t.Fatalf("unexpected root entries: %+v", rootDir.Entries)
	}
	gitDir, err := store.ReaddirPlus(kongproto.WSFSReaddirPlusInput{WSFSAuth: auth, Path: ".git"})
	if err != nil {
		t.Fatalf("ReaddirPlus(.git): %v", err)
	}
	if len(gitDir.Entries) != 2 || gitDir.Entries[0].Name != "HEAD" || gitDir.Entries[1].Name != "config" {
		t.Fatalf("unexpected virtual .git entries: %+v", gitDir.Entries)
	}
	cfgOut, err := store.Read(kongproto.WSFSReadInput{WSFSAuth: auth, Path: ".git/config"}, false)
	if err != nil {
		t.Fatalf("Read(.git/config): %v", err)
	}
	if strings.Contains(string(cfgOut.Data), "s3cr3t") || strings.Contains(string(cfgOut.Data), "alice:") {
		t.Fatalf(".git/config leaked credentials: %q", string(cfgOut.Data))
	}
	if _, err := store.Read(kongproto.WSFSReadInput{WSFSAuth: auth, Path: ".git/packed-refs"}, false); !os.IsNotExist(err) {
		t.Fatalf("expected ErrNotExist for hidden .git/packed-refs, got %v", err)
	}

	// Write preserves existing executable POSIX mode (0755) when Mode is omitted.
	wOut, err := store.Write(kongproto.WSFSWriteInput{
		WSFSAuth:       auth,
		Path:           "src/run.sh",
		Offset:         0,
		Data:           []byte("#!/bin/sh\necho new\n"),
		Truncate:       true,
		IdempotencyKey: "write-1",
	})
	if err != nil {
		t.Fatalf("Write(src/run.sh): %v", err)
	}
	if wOut.WriteSeq != 1 {
		t.Fatalf("WriteSeq = %d, want 1", wOut.WriteSeq)
	}
	if wOut.Stat.Mode&0o111 == 0 {
		t.Fatalf("expected executable bit preserved, got mode %o", wOut.Stat.Mode)
	}
	// Duplicate idempotency key does not advance write_seq.
	wDup, err := store.Write(kongproto.WSFSWriteInput{
		WSFSAuth:       auth,
		Path:           "src/run.sh",
		Offset:         0,
		Data:           []byte("ignored"),
		Truncate:       true,
		IdempotencyKey: "write-1",
	})
	if err != nil || wDup.WriteSeq != 1 {
		t.Fatalf("expected cached idempotent result with WriteSeq=1, got %+v err=%v", wDup, err)
	}

	// Extra root read works; write rejected because ReadOnly=true.
	erRead, err := store.Read(kongproto.WSFSReadInput{WSFSAuth: auth, RootAlias: "ue", Path: "Engine.ini"}, false)
	if err != nil || !strings.Contains(string(erRead.Data), "5.5") {
		t.Fatalf("extra root read failed: %+v err=%v", erRead, err)
	}
	if _, err := store.Write(kongproto.WSFSWriteInput{
		WSFSAuth:  auth,
		RootAlias: "ue",
		Path:      "Engine.ini",
		Data:      []byte("tamper"),
		Truncate:  true,
	}); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("expected ErrReadOnly on read-only extra root write, got %v", err)
	}

	// Causal barrier returns immediately once write_seq >= 1.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := store.WaitWriteSeq(ctx, auth.AttachmentID, auth.CapabilityToken, 1); err != nil {
		t.Fatalf("WaitWriteSeq(1): %v", err)
	}

	// Self-echo & subscriber notifications work, plus Mkdir/Rename/Remove.
	ch, unsub, _, err := store.Subscribe(auth.AttachmentID, auth.CapabilityToken)
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}
	defer unsub()

	if _, err := store.Mkdir(kongproto.WSFSMkdirInput{WSFSAuth: auth, Path: "src/sub", All: true}); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	if _, err := store.Write(kongproto.WSFSWriteInput{WSFSAuth: auth, Path: "src/sub/a.txt", Data: []byte("hi"), Create: true}); err != nil {
		t.Fatalf("Write(a.txt): %v", err)
	}
	if _, err := store.Rename(kongproto.WSFSRenameInput{WSFSAuth: auth, OldPath: "src/sub/a.txt", NewPath: "src/sub/b.txt", Replace: true}); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	gotB, err := store.Read(kongproto.WSFSReadInput{WSFSAuth: auth, Path: "src/sub/b.txt"}, false)
	if err != nil || string(gotB.Data) != "hi" {
		t.Fatalf("Read(b.txt): %+v err=%v", gotB, err)
	}
	if _, err := store.Remove(kongproto.WSFSRemoveInput{WSFSAuth: auth, Path: "src/sub", Recursive: true}); err != nil {
		t.Fatalf("Remove: %v", err)
	}

	select {
	case ev := <-ch:
		if ev.Type != "changes" || ev.OriginAttachmentID != auth.AttachmentID || ev.OriginWriteSeq == 0 {
			t.Fatalf("unexpected change event: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for change event")
	}

	// Wildcard "*" extra root disabled unless explicitly authorized.
	if _, err := store.Stat(kongproto.WSFSStatInput{WSFSAuth: auth, RootAlias: "*", Path: outsideDir}); err == nil {
		t.Fatal("expected wildcard '*' extra root to be rejected without grant")
	}
	wildLease, err := store.CreateLease(CreateLeaseOptions{
		HostDeviceKey: "host-a",
		SessionID:     "sess-wild",
		RepoName:      "repo",
		RootPath:      repo,
		RuntimeMode:   agentproto.RuntimeModeWorkspaceWrite,
		ExtraRoots: []kongproto.ExtraRoot{
			{Alias: "*", Scope: kongproto.ExtraRootScopeAll, ReadOnly: true},
		},
	})
	if err != nil {
		t.Fatalf("CreateLease wildcard: %v", err)
	}
	wAuth := kongproto.WSFSAuth{
		AttachmentID:    wildLease.Attachment.AttachmentID,
		CapabilityToken: wildLease.Attachment.CapabilityToken,
	}
	relOut := strings.TrimLeft(filepath.ToSlash(filepath.Join(outsideDir, "id_rsa")), "/")
	if runtimeOut, err := store.Read(kongproto.WSFSReadInput{WSFSAuth: wAuth, RootAlias: "*", Path: relOut}, false); err != nil || string(runtimeOut.Data) != "PRIVATE" {
		t.Fatalf("wildcard '*' read failed (%q): %+v err=%v", relOut, runtimeOut, err)
	}
}

// A file opened with truncation and first written away from the beginning
// has nothing left of its previous content.
func TestWSFSWriteTruncatesBeforeAnOffsetWrite(t *testing.T) {
	t.Parallel()

	repo := t.TempDir()
	path := filepath.Join(repo, "log.txt")
	if err := os.WriteFile(path, []byte("old-content-longer-than-the-write"), 0o644); err != nil {
		t.Fatal(err)
	}
	store := NewLeaseStore()
	store.SetDisableSleepLock(true)
	t.Cleanup(store.CloseAll)
	lease, err := store.CreateLease(CreateLeaseOptions{
		HostDeviceKey: "host-a",
		SessionID:     "sess-truncate-offset",
		RepoName:      "repo",
		RootPath:      repo,
		RuntimeMode:   agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		t.Fatalf("CreateLease: %v", err)
	}
	auth := kongproto.WSFSAuth{
		AttachmentID:    lease.Attachment.AttachmentID,
		CapabilityToken: lease.Attachment.CapabilityToken,
	}
	if _, err := store.Write(kongproto.WSFSWriteInput{
		WSFSAuth: auth,
		Path:     "log.txt",
		Offset:   4,
		Data:     []byte("new"),
		Truncate: true,
	}); err != nil {
		t.Fatalf("Write at offset 4 with truncate: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := append([]byte{0, 0, 0, 0}, []byte("new")...)
	if !bytes.Equal(got, want) {
		t.Fatalf("file is %q after the write, want %q", got, want)
	}
}

// The read-only view of .git also covers its name in another case where the
// host would open .git for it, and leaves another directory alone.
func TestRenewRevivesLapsedLeaseUntilItIsReleased(t *testing.T) {
	t.Parallel()

	store := NewLeaseStore()
	store.SetDisableSleepLock(true)
	t.Cleanup(store.CloseAll)

	lease, err := store.CreateLease(CreateLeaseOptions{
		HostDeviceKey: "host-a",
		SessionID:     "sess-1",
		RepoName:      "repo",
		RootPath:      t.TempDir(),
		// A device that sleeps past this comes back to a lapsed lease.
		TTL: 40 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("CreateLease: %v", err)
	}
	att := lease.Attachment
	time.Sleep(80 * time.Millisecond)
	if _, err := store.Authorize(att.AttachmentID, att.CapabilityToken); !errors.Is(err, ErrLeaseExpired) {
		t.Fatalf("Authorize after the lease ran out = %v, want ErrLeaseExpired", err)
	}

	// Another token is refused, also for a lease that ran out.
	if _, _, err := store.Renew(att.AttachmentID, "not-the-token", false); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("Renew with another token = %v, want ErrUnauthorized", err)
	}
	if _, _, err := store.Renew("no-such-lease", att.CapabilityToken, false); !errors.Is(err, ErrLeaseNotFound) {
		t.Fatalf("Renew an unknown lease = %v, want ErrLeaseNotFound", err)
	}
	expMs, _, err := store.Renew(att.AttachmentID, att.CapabilityToken, false)
	if err != nil {
		t.Fatalf("Renew a lapsed lease: %v", err)
	}
	if time.Until(time.UnixMilli(expMs)) <= 0 {
		t.Fatal("Renew returned an expiration in the past")
	}
	if _, err := store.Authorize(att.AttachmentID, att.CapabilityToken); err != nil {
		t.Fatalf("Authorize after Renew: %v", err)
	}

	// A lease the session let go of stays gone.
	if !store.Release(att.AttachmentID) {
		t.Fatal("Release")
	}
	if _, _, err := store.Renew(att.AttachmentID, att.CapabilityToken, false); !errors.Is(err, ErrLeaseNotFound) {
		t.Fatalf("Renew a released lease = %v, want ErrLeaseNotFound", err)
	}
}

func TestWSFSGitPathInAnotherCase(t *testing.T) {
	t.Parallel()

	tmp := t.TempDir()
	repo := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".git", "config"), []byte("[remote \"origin\"]\n\turl = https://alice:s3cr3t@example.com/repo.git\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	probe := filepath.Join(tmp, "CaseProbe")
	if err := os.WriteFile(probe, []byte("p"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, probeErr := os.Stat(filepath.Join(tmp, "caseprobe"))
	ignoresCase := probeErr == nil

	store := NewLeaseStore()
	store.SetDisableSleepLock(true)
	t.Cleanup(store.CloseAll)
	lease, err := store.CreateLease(CreateLeaseOptions{
		HostDeviceKey: "host-a",
		SessionID:     "sess-git-case",
		RepoName:      "repo",
		RootPath:      repo,
		RuntimeMode:   agentproto.RuntimeModeWorkspaceWrite,
	})
	if err != nil {
		t.Fatalf("CreateLease: %v", err)
	}
	auth := kongproto.WSFSAuth{
		AttachmentID:    lease.Attachment.AttachmentID,
		CapabilityToken: lease.Attachment.CapabilityToken,
	}
	if ignoresCase {
		out, err := store.Read(kongproto.WSFSReadInput{WSFSAuth: auth, Path: ".GIT/config"}, false)
		if err != nil {
			t.Fatalf("Read(.GIT/config): %v", err)
		}
		if strings.Contains(string(out.Data), "alice:") {
			t.Fatalf(".GIT/config reached the unsanitized file: %q", out.Data)
		}
		if _, err := store.Write(kongproto.WSFSWriteInput{WSFSAuth: auth, Path: ".Git/config", Data: []byte("x"), Truncate: true}); !errors.Is(err, ErrVirtualGitWrite) {
			t.Fatalf("writing .Git/config: err=%v, want ErrVirtualGitWrite", err)
		}
		if _, err := store.Read(kongproto.WSFSReadInput{WSFSAuth: auth, Path: ".GIT/packed-refs"}, false); !os.IsNotExist(err) {
			t.Fatalf("Read(.GIT/packed-refs): err=%v, want not found", err)
		}
		return
	}
	if _, err := store.Read(kongproto.WSFSReadInput{WSFSAuth: auth, Path: ".GIT/config"}, false); !os.IsNotExist(err) {
		t.Fatalf("the host has no .GIT directory, so reading it: err=%v, want not found", err)
	}
	if err := os.MkdirAll(filepath.Join(repo, ".GIT"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".GIT", "config"), []byte("another directory"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := store.Read(kongproto.WSFSReadInput{WSFSAuth: auth, Path: ".GIT/config"}, false)
	if err != nil || string(out.Data) != "another directory" {
		t.Fatalf("Read(.GIT/config) of a separate directory: %q err=%v", out.Data, err)
	}
}

func TestASessionSharesUnderTheSameIDEachTime(t *testing.T) {
	root := t.TempDir()
	// Each lease is from a host that has just started.
	lease := func(host, session string) kongproto.WorkspaceAttachment {
		t.Helper()
		store := NewLeaseStore()
		store.SetDisableSleepLock(true)
		defer store.CloseAll()
		l, err := store.CreateLease(CreateLeaseOptions{HostDeviceKey: host, SessionID: session, RootPath: root})
		if err != nil {
			t.Fatal(err)
		}
		return l.Attachment
	}

	first, again := lease("host-a", "sess-1"), lease("host-a", "sess-1")
	if first.AttachmentID != again.AttachmentID {
		t.Fatalf("the ID of the session changed from %s to %s", first.AttachmentID, again.AttachmentID)
	}
	if first.CapabilityToken == again.CapabilityToken {
		t.Fatal("two leases have the same token")
	}
	for _, other := range []kongproto.WorkspaceAttachment{lease("host-a", "sess-2"), lease("host-b", "sess-1")} {
		if other.AttachmentID == first.AttachmentID {
			t.Fatalf("session %s of %s shares under the ID of another", other.SessionID, other.HostDeviceKey)
		}
	}
	if lease("host-a", "").AttachmentID == lease("host-a", "").AttachmentID {
		t.Fatal("two shares without a session have the same ID")
	}
}

func TestSessionLeaseStaysWhileItSharesTheSameDirectories(t *testing.T) {
	store := NewLeaseStore()
	store.SetDisableSleepLock(true)
	defer store.CloseAll()
	root, sdk := t.TempDir(), t.TempDir()
	lease := func(mode string, extra ...kongproto.ExtraRoot) *Lease {
		t.Helper()
		l, err := store.LendLease(CreateLeaseOptions{SessionID: "s", RootPath: root, RuntimeMode: mode, ExtraRoots: extra})
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	write := func(l *Lease) error {
		att := l.Wire()
		_, err := store.Write(kongproto.WSFSWriteInput{
			WSFSAuth: kongproto.WSFSAuth{AttachmentID: att.AttachmentID, CapabilityToken: att.CapabilityToken},
			Path:     "a.txt", Data: []byte("x"), Create: true,
		})
		return err
	}

	first := lease(agentproto.RuntimeModeReadOnly)
	if err := write(first); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("a read-only session wrote: %v", err)
	}
	if next := lease(agentproto.RuntimeModeWorkspaceWrite); next != first {
		t.Fatal("a changed access mode replaced the lease")
	}
	if err := write(first); err != nil {
		t.Fatalf("the lease kept the old access mode: %v", err)
	}

	dir := kongproto.ExtraRoot{Alias: "sdk", Scope: kongproto.ExtraRootScopeDir, HostPath: sdk, ReadOnly: true}
	second := lease(agentproto.RuntimeModeWorkspaceWrite, dir)
	if second == first {
		t.Fatal("a newly shared directory did not reach the lease")
	}
	if err := write(first); err == nil {
		t.Fatal("the replaced lease still works")
	}
	if again := lease(agentproto.RuntimeModeWorkspaceWrite, dir); again != second {
		t.Fatal("the same directories replaced the lease")
	}
	if all := lease(agentproto.RuntimeModeWorkspaceWrite, dir, kongproto.ExtraRoot{Scope: kongproto.ExtraRootScopeAll, ReadOnly: true}); all == second {
		t.Fatal("sharing every directory did not reach the lease")
	}
}
