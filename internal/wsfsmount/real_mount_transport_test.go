//go:build !ios && !android

package wsfsmount_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"kong/internal/kongproto"
	"kong/internal/projectsetup"
	"kong/internal/wsfs"
	"kong/internal/wsfsclient"
	"kong/internal/wsfsmount"
)

// leaseTransport serves wsfsclient RPCs from an in-process lease store. The
// real-mount tests only need to exercise the OS mount path; the wire transport
// is covered by the mesh end-to-end tests.
type leaseTransport struct {
	store *wsfs.LeaseStore
}

func (t *leaseTransport) Call(_ context.Context, method string, in any, out any) error {
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	var result any
	switch method {
	case "wsfs.stat":
		var req kongproto.WSFSStatInput
		if err := json.Unmarshal(raw, &req); err != nil {
			return err
		}
		result, err = t.store.Stat(req)
	case "wsfs.readdir_plus":
		var req kongproto.WSFSReaddirPlusInput
		if err := json.Unmarshal(raw, &req); err != nil {
			return err
		}
		result, err = t.store.ReaddirPlus(req)
	case "wsfs.tree":
		var req kongproto.WSFSTreeInput
		if err := json.Unmarshal(raw, &req); err != nil {
			return err
		}
		result, err = t.store.Tree(req)
	case "wsfs.read_files":
		var req kongproto.WSFSReadFilesInput
		if err := json.Unmarshal(raw, &req); err != nil {
			return err
		}
		if req.AtStart {
			lease, err := t.store.Authorize(req.AttachmentID, req.CapabilityToken)
			if err != nil {
				return err
			}
			req.Paths = projectsetup.ReadAtStart(lease.RootPath)
		}
		result, err = t.store.ReadFiles(req)
	case "wsfs.read", "wsfs.read_bulk":
		var req kongproto.WSFSReadInput
		if err := json.Unmarshal(raw, &req); err != nil {
			return err
		}
		result, err = t.store.Read(req, method == "wsfs.read_bulk")
	case "wsfs.write":
		var req kongproto.WSFSWriteInput
		if err := json.Unmarshal(raw, &req); err != nil {
			return err
		}
		result, err = t.store.Write(req)
	case "wsfs.mkdir":
		var req kongproto.WSFSMkdirInput
		if err := json.Unmarshal(raw, &req); err != nil {
			return err
		}
		result, err = t.store.Mkdir(req)
	case "wsfs.rename":
		var req kongproto.WSFSRenameInput
		if err := json.Unmarshal(raw, &req); err != nil {
			return err
		}
		result, err = t.store.Rename(req)
	case "wsfs.remove":
		var req kongproto.WSFSRemoveInput
		if err := json.Unmarshal(raw, &req); err != nil {
			return err
		}
		result, err = t.store.Remove(req)
	case "wsfs.symlink":
		var req kongproto.WSFSSymlinkInput
		if err := json.Unmarshal(raw, &req); err != nil {
			return err
		}
		result, err = t.store.Symlink(req)
	case "wsfs.setattr":
		var req kongproto.WSFSSetAttrInput
		if err := json.Unmarshal(raw, &req); err != nil {
			return err
		}
		result, err = t.store.SetAttr(req)
	case "wsfs.sync":
		var req kongproto.WSFSSyncInput
		if err := json.Unmarshal(raw, &req); err != nil {
			return err
		}
		result, err = t.store.Sync(req)
	case "wsfs.lease.renew":
		var req kongproto.WSFSLeaseRenewInput
		if err := json.Unmarshal(raw, &req); err != nil {
			return err
		}
		var expiresAt int64
		var gen uint64
		expiresAt, gen, err = t.store.Renew(req.AttachmentID, req.CapabilityToken, false)
		result = kongproto.WSFSLeaseRenewOutput{ExpiresAtUnixMs: expiresAt, WorkspaceGen: gen}
	case "wsfs.lease.release":
		var req kongproto.WSFSLeaseReleaseInput
		if err := json.Unmarshal(raw, &req); err != nil {
			return err
		}
		result = kongproto.WSFSLeaseReleaseOutput{Released: t.store.Release(req.AttachmentID)}
	default:
		return errors.New("unsupported method " + method)
	}
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return json.Unmarshal(encoded, out)
}

func (t *leaseTransport) OpenChangesStream(ctx context.Context, _, _ string) (io.ReadCloser, error) {
	return &blockingReader{ctx: ctx}, nil
}

// liveLeaseTransport is leaseTransport with the change stream the workspace
// host opens for every mount in use. What another program writes on the host
// is reported at once, instead of being found when a cached copy grows old.
// The frames are the ones the host sends: its current generation first, then
// each change.
type liveLeaseTransport struct {
	leaseTransport
}

func (t *liveLeaseTransport) OpenChangesStream(ctx context.Context, attachmentID, token string) (io.ReadCloser, error) {
	events, unsubscribe, generation, err := t.store.Subscribe(attachmentID, token)
	if err != nil {
		return nil, err
	}
	reader, writer := io.Pipe()
	go func() {
		defer unsubscribe()
		encoder := json.NewEncoder(writer)
		write := func(event kongproto.WSFSChangeEvent) bool {
			return encoder.Encode(event) == nil
		}
		if !write(kongproto.WSFSChangeEvent{Type: "ping", AttachmentID: attachmentID, WorkspaceGen: generation}) {
			return
		}
		for {
			select {
			case <-ctx.Done():
				_ = writer.CloseWithError(ctx.Err())
				return
			case event, open := <-events:
				if !open {
					_ = write(kongproto.WSFSChangeEvent{Type: "revoked", AttachmentID: attachmentID})
					_ = writer.Close()
					return
				}
				if !write(event) {
					return
				}
			}
		}
	}()
	return reader, nil
}

type blockingReader struct {
	ctx context.Context
}

func (r *blockingReader) Read([]byte) (int, error) {
	<-r.ctx.Done()
	return 0, r.ctx.Err()
}

func (r *blockingReader) Close() error { return nil }

// mountRealWorkspace mounts a workspace of a few files through mounter. It
// returns the mount and the workspace as the host has it and as the mount
// shows it, and removes the mount when the test ends. Its transport answers
// requests and reports no change, so what the host changes later reaches the
// mount when a cached copy has grown old.
func mountRealWorkspace(t *testing.T, mounter wsfsmount.Mounter) (*wsfsmount.MountHandle, realMount) {
	t.Helper()
	return mountRealWorkspaceThrough(t, mounter, func(store *wsfs.LeaseStore) wsfsclient.Transport {
		return &leaseTransport{store: store}
	})
}

// mountRealWorkspaceReporting is mountRealWorkspace with a transport that
// also reports the changes the host makes.
func mountRealWorkspaceReporting(t *testing.T, mounter wsfsmount.Mounter) (*wsfsmount.MountHandle, realMount) {
	t.Helper()
	return mountRealWorkspaceThrough(t, mounter, func(store *wsfs.LeaseStore) wsfsclient.Transport {
		return &liveLeaseTransport{leaseTransport{store: store}}
	})
}

func mountRealWorkspaceThrough(t *testing.T, mounter wsfsmount.Mounter, transportFor func(*wsfs.LeaseStore) wsfsclient.Transport) (*wsfsmount.MountHandle, realMount) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "hello.txt"), []byte("hello from the host\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "sub", "inside.txt"), []byte("nested\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	large := bytes.Repeat([]byte("0123456789abcdef"), 16*1024)
	if err := os.WriteFile(filepath.Join(root, "large.bin"), large, 0o644); err != nil {
		t.Fatal(err)
	}

	store := wsfs.NewLeaseStore()
	store.SetDisableSleepLock(true)
	t.Cleanup(store.CloseAll)
	lease, err := store.CreateLease(wsfs.CreateLeaseOptions{
		HostDeviceKey: "host:real-mount-test",
		SessionID:     "session-real-mount-test",
		RepoName:      "workspace",
		RootPath:      root,
		RuntimeMode:   "workspace-write",
		TTL:           10 * time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	client := wsfsclient.New(wsfsclient.Options{
		Attachment: *lease.Attachment.Clone(),
		Transport:  transportFor(store),
	})

	handle, err := mounter.Mount(ctx, client, "workspace")
	if err != nil {
		client.Close(false)
		t.Fatalf("mount: %v", err)
	}
	t.Cleanup(func() {
		if _, err := os.Stat(handle.MountRoot); err == nil {
			if err := handle.Unmount(true); err != nil {
				t.Logf("cleanup unmount: %v", err)
			}
		}
	})
	t.Logf("mounted at %s", handle.MountRoot)

	waitFor(t, 10*time.Second, func() error {
		_, err := os.ReadDir(handle.MountRoot)
		return err
	})

	assertFile := func(name string, want []byte) {
		t.Helper()
		got, err := os.ReadFile(filepath.Join(handle.MountRoot, name))
		if err != nil {
			t.Fatalf("read %s through mount: %v", name, err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("%s content mismatch: got %d bytes, want %d bytes (sha256 %x vs %x)",
				name, len(got), len(want), sha256.Sum256(got), sha256.Sum256(want))
		}
	}
	assertFile("hello.txt", []byte("hello from the host\n"))
	assertFile("sub/inside.txt", []byte("nested\n"))
	assertFile("large.bin", large)
	return handle, realMount{t: t, mount: handle.MountRoot, root: root}
}

// runRealMountAgain mounts, unmounts and mounts another folder at the same
// path, the way a session is unmounted and shared again. Neither folder may
// lose a file, and nothing of the first may show in the second.
func runRealMountAgain(t *testing.T, mounter wsfsmount.Mounter) {
	t.Helper()
	handle, first := mountRealWorkspace(t, mounter)
	first.writeThrough("only-first.txt", []byte("of the first\n"))
	first.writeThrough("sub/inside.txt", []byte("changed\n"))
	if runtime.GOOS != "windows" {
		// A program that still has a file open does not keep the mount.
		held, err := os.Open(first.at("large.bin"))
		if err != nil {
			t.Fatal(err)
		}
		defer held.Close()
	}
	if err := handle.Unmount(true); err != nil {
		t.Fatalf("unmount: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(first.mount)); !os.IsNotExist(err) {
		t.Fatalf("the mount point is still there: %v", err)
	}

	handle, second := mountRealWorkspace(t, mounter)
	if second.mount != first.mount {
		t.Fatalf("the mount moved from %q to %q", first.mount, second.mount)
	}
	second.assertMountMissing("only-first.txt")
	second.writeThrough("only-second.txt", []byte("of the second\n"))
	if err := handle.Unmount(true); err != nil {
		t.Fatalf("second unmount: %v", err)
	}

	first.assertHost("hello.txt", []byte("hello from the host\n"))
	first.assertHost("only-first.txt", []byte("of the first\n"))
	first.assertHost("sub/inside.txt", []byte("changed\n"))
	first.assertHostMissing("only-second.txt")
	second.assertHost("hello.txt", []byte("hello from the host\n"))
	second.assertHost("sub/inside.txt", []byte("nested\n"))
	second.assertHost("only-second.txt", []byte("of the second\n"))
}

// runRealMountRoundTrip verifies reads, the directory listing, writes,
// mkdir, rename, remove, and unmount against the host tree, then the cases
// of realMountCases.
func runRealMountRoundTrip(t *testing.T, mounter wsfsmount.Mounter) {
	t.Helper()
	handle, m := mountRealWorkspace(t, mounter)
	entries, err := os.ReadDir(m.mount)
	if err != nil {
		t.Fatal(err)
	}
	names := make(map[string]bool, len(entries))
	for _, entry := range entries {
		names[entry.Name()] = true
	}
	for _, want := range []string{"hello.txt", "large.bin", "sub", wsfsclient.VirtualNoIndexFile} {
		if !names[want] {
			t.Fatalf("directory listing missing %q: %v", want, names)
		}
	}

	m.writeThrough("created-by-mount.txt", []byte("written through the mount\n"))
	overwritten := []byte("overwritten through the mount\n")
	m.writeThrough("hello.txt", overwritten)
	m.assertMount("hello.txt", overwritten)

	if err := os.Mkdir(m.at("newdir"), 0o755); err != nil {
		t.Fatalf("mkdir through mount: %v", err)
	}
	m.writeThrough("newdir/child.txt", []byte("child\n"))
	if err := os.Mkdir(m.at("emptydir"), 0o755); err != nil {
		t.Fatalf("mkdir empty directory through mount: %v", err)
	}
	if _, err := os.Stat(m.host("emptydir")); err != nil {
		t.Fatalf("host did not receive empty directory: %v", err)
	}
	if err := os.Remove(m.at("emptydir")); err != nil {
		t.Fatalf("remove empty directory through mount: %v", err)
	}
	m.assertHostMissing("emptydir")

	if err := os.Remove(m.at("sub/inside.txt")); err != nil {
		t.Fatalf("remove original file through mount: %v", err)
	}
	m.assertHostMissing("sub/inside.txt")

	if err := os.Rename(m.at("created-by-mount.txt"), m.at("renamed.txt")); err != nil {
		t.Fatalf("rename through mount: %v", err)
	}
	if _, err := os.Stat(m.host("renamed.txt")); err != nil {
		t.Fatalf("host did not receive rename: %v", err)
	}
	m.assertHostMissing("created-by-mount.txt")

	if err := os.Remove(m.at("renamed.txt")); err != nil {
		t.Fatalf("remove through mount: %v", err)
	}
	m.assertHostMissing("renamed.txt")

	runRealMountCases(t, m)

	start := time.Now()
	if err := handle.Unmount(false); err != nil {
		t.Fatalf("unmount: %v", err)
	}
	t.Logf("unmount took %s", time.Since(start))
	if _, err := os.ReadDir(handle.MountRoot); err == nil {
		t.Fatalf("mount root %s is still readable after unmount", handle.MountRoot)
	}
}

func waitFor(t *testing.T, timeout time.Duration, fn func() error) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		err := fn()
		if err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %s: %v", timeout, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
}
