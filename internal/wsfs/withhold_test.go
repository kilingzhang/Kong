//go:build !ios && !android

package wsfs

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
)

// A file that is held back is not there for the other computer, and cannot be
// replaced from there either: the project still has it.
func TestWithheldFilesAreNotShown(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".tool"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".tool/starts.json", ".tool/notes.md"} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	store := NewLeaseStore()
	store.SetDisableSleepLock(true)
	t.Cleanup(store.CloseAll)
	lease, err := store.CreateLease(CreateLeaseOptions{
		HostDeviceKey: "host-a", SessionID: "sess-1", RootPath: repo, RuntimeMode: agentproto.RuntimeModeWorkspaceWrite,
		Withhold: func(rel string) bool { return rel == ".tool/starts.json" },
	})
	if err != nil {
		t.Fatal(err)
	}
	auth := kongproto.WSFSAuth{AttachmentID: lease.Attachment.AttachmentID, CapabilityToken: lease.Attachment.CapabilityToken}

	list, err := store.ReaddirPlus(kongproto.WSFSReaddirPlusInput{WSFSAuth: auth, Path: ".tool"})
	if err != nil || len(list.Entries) != 1 || list.Entries[0].Name != "notes.md" {
		t.Fatalf("listing = %+v, %v", list.Entries, err)
	}
	if _, err := store.Stat(kongproto.WSFSStatInput{WSFSAuth: auth, Path: ".tool/starts.json"}); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat = %v", err)
	}
	if _, err := store.Read(kongproto.WSFSReadInput{WSFSAuth: auth, Path: ".tool/starts.json"}, false); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read = %v", err)
	}
	if _, err := store.Write(kongproto.WSFSWriteInput{WSFSAuth: auth, Path: ".tool/starts.json", Create: true, Truncate: true}); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("write = %v", err)
	}
	if _, err := store.Rename(kongproto.WSFSRenameInput{WSFSAuth: auth, OldPath: ".tool/notes.md", NewPath: ".tool/starts.json", Replace: true}); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("rename = %v", err)
	}
	if raw, err := os.ReadFile(filepath.Join(repo, ".tool", "starts.json")); err != nil || string(raw) != "{}" {
		t.Fatalf("the project's file = %q, %v", raw, err)
	}
}
