//go:build !ios && !android

package kongd

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// TestFoldersAreListedAhead: a file tree gets what the folders on screen hold
// before anyone opens them, as far as they are small and belong there.
func TestFoldersAreListedAhead(t *testing.T) {
	srv := managementServer(t)
	device := deviceTestPrincipal(testDeviceKey(0x47))
	root := t.TempDir()
	small := filepath.Join(root, "small")
	writeTestFile(t, filepath.Join(small, "b.go"), "package b")
	writeTestFile(t, filepath.Join(small, ".env"), "A=1")
	if err := os.MkdirAll(filepath.Join(small, "inner"), 0o755); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(root, "empty")
	if err := os.MkdirAll(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	large := filepath.Join(root, "large")
	for i := range aheadFolderEntries + 1 {
		writeTestFile(t, filepath.Join(large, fmt.Sprintf("f%d", i)), "x")
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(small, link); err != nil && runtime.GOOS != "windows" {
		t.Fatal(err)
	}
	asked := kongrpc.FSListAheadInput{Folders: []string{
		small, empty, large, link, filepath.Join(small, "b.go"), filepath.Join(root, "missing"),
	}}

	anonymous := kongproto.Principal{Kind: "anonymous", Admission: kongproto.AdmissionAnonymous, Transport: "tcp"}
	if _, apiErr := fsRPC(t, srv, anonymous, "fs.list_ahead", asked); apiErr == nil || apiErr.Status != http.StatusForbidden {
		t.Fatalf("an anonymous client: %v, want 403", apiErr)
	}
	out, apiErr := fsRPC(t, srv, device, "fs.list_ahead", asked)
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	got := map[string][]string{}
	for _, folder := range out.(kongrpc.FSListAheadOutput).Folders {
		names := []string{}
		for _, entry := range folder.Entries {
			names = append(names, entry.Name)
		}
		got[folder.Path] = names
	}
	if len(got) != 2 || !slices.Equal(got[small], []string{"inner", ".env", "b.go"}) || got[empty] == nil || len(got[empty]) != 0 {
		t.Fatalf("listed ahead = %v, want the small and the empty folder", got)
	}

	// Together they stay small, too.
	var many []string
	for i := range 20 {
		dir := filepath.Join(root, fmt.Sprintf("many%d", i))
		many = append(many, dir)
		for j := range 200 {
			writeTestFile(t, filepath.Join(dir, fmt.Sprintf("f%d", j)), "")
		}
	}
	out, apiErr = fsRPC(t, srv, device, "fs.list_ahead", kongrpc.FSListAheadInput{Folders: many})
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	if folders := out.(kongrpc.FSListAheadOutput).Folders; len(folders) != aheadEntries/200 {
		t.Fatalf("%d folders of 200 files came at once, want %d", len(folders), aheadEntries/200)
	}
}

// TestLookingAheadAsksForNoAccess: macOS asks the person before an app reads
// some folders; one they only see in a list is no reason to ask.
func TestLookingAheadAsksForNoAccess(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("only macOS asks")
	}
	for path, asks := range map[string]bool{
		"/Users/me/Documents":                true,
		"/Users/me/documents":                true,
		"/Users/me/Documents/project":        false,
		"/Users/me/Library":                  true,
		"/Users/me/Library/Containers/com.x": true,
		"/Users/me/Pictures/A.photoslibrary": true,
		"/Users/me/code/app/Library":         false,
		"/Users/me/code":                     false,
		"/Users/mean/Documents":              false,
		"/Volumes/Stick":                     true,
		"/Volumes/Stick/project":             false,
		"/opt/project":                       false,
	} {
		if got := asksForAccess("/Users/me", path); got != asks {
			t.Errorf("%s: may ask = %v, want %v", path, got, asks)
		}
	}
}
