//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// fsRPC calls one file API method on behalf of p.
func fsRPC(t *testing.T, srv *Server, p kongproto.Principal, method string, in any) (any, *kongproto.APIError) {
	t.Helper()
	payload, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	srv.mu.Lock()
	entry, registered := srv.goMethods[method]
	srv.mu.Unlock()
	if !registered {
		t.Fatalf("method %s is not registered", method)
	}
	return entry.handler(context.Background(), p, payload)
}

func writeTestFile(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func smallTestPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			img.Set(x, y, color.RGBA{R: 200, G: 40, B: 40, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestFileAPIOpensEveryFileToYourDevices: what an agent, a Bot or Kong keeps in
// Kong's own folder opens on the user's other devices like any other file, and
// a client that is not one of them reaches nothing.
func TestFileAPIOpensEveryFileToYourDevices(t *testing.T) {
	srv := managementServer(t)
	stateDir := srv.cfg.StateDir
	video := writeTestFile(t, filepath.Join(stateDir, "providers", "antigravity", "default", "antigravity-acp", "brain", "conv-1", "video.txt"), "a video")
	note := writeTestFile(t, filepath.Join(stateDir, "bots", "bot_abc", "USER.md"), "likes short answers")
	plain := writeTestFile(t, filepath.Join(t.TempDir(), "note.txt"), "a project file")
	device := deviceTestPrincipal(testDeviceKey(0x47))
	anonymous := kongproto.Principal{Kind: "anonymous", Admission: kongproto.AdmissionAnonymous, Transport: "tcp"}

	for _, path := range []string{video, note, plain} {
		dir := filepath.Dir(path)
		made, moved := filepath.Join(dir, "new"), filepath.Join(dir, "moved.txt")
		for _, call := range []struct {
			method string
			input  any
		}{
			{"fs.stat", kongrpc.FSStatInput{Path: path}},
			{"fs.read", kongrpc.FSReadInput{Path: path}},
			{"fs.list", kongrpc.FSListInput{Path: dir}},
			{"fs.search", kongrpc.FSSearchInput{Path: dir, Query: filepath.Base(path)}},
			{"fs.git_info", kongrpc.FSGitInfoInput{Path: dir}},
			{"fs.write", kongrpc.FSWriteInput{Path: path, Content: "edited"}},
			{"fs.mkdir", kongrpc.FSMkdirInput{Path: made}},
			{"fs.rename", kongrpc.FSRenameInput{OldPath: path, NewPath: moved}},
			{"fs.delete", kongrpc.FSDeleteInput{Path: moved}},
		} {
			if _, apiErr := fsRPC(t, srv, anonymous, call.method, call.input); apiErr == nil || apiErr.Status != http.StatusForbidden {
				t.Fatalf("an anonymous client: %s in %s = %v, want 403", call.method, dir, apiErr)
			}
			if _, apiErr := fsRPC(t, srv, device, call.method, call.input); apiErr != nil {
				t.Fatalf("one of your devices: %s in %s: %v", call.method, dir, apiErr)
			}
		}
	}
	for _, dir := range []string{stateDir, filepath.Join(stateDir, "providers")} {
		if _, apiErr := fsRPC(t, srv, device, "fs.list", kongrpc.FSListInput{Path: dir}); apiErr != nil {
			t.Fatalf("one of your devices must list %s: %v", dir, apiErr)
		}
	}
}

// A path of another system is nowhere on this computer, asked alone or together
// with others, and the answer without a path tells the client not to ask again.
func TestStatOfAPathThatCannotBeHere(t *testing.T) {
	srv := managementServer(t)
	device := deviceTestPrincipal(testDeviceKey(0x4b))
	gone := filepath.Join(t.TempDir(), "gone.txt")
	for _, in := range []kongrpc.FSStatInput{{Path: "no/root.txt"}, {Path: "no/root.txt", Paths: []string{gone}}} {
		out, apiErr := fsRPC(t, srv, device, "fs.stat", in)
		if apiErr != nil {
			t.Fatal(apiErr)
		}
		stat := out.(kongrpc.FSStatOutput)
		if stat.Exists || stat.Kind != "missing" || stat.Path != "" {
			t.Fatalf("%v: %+v", in, stat)
		}
		if len(in.Paths) == 1 && (len(stat.Paths) != 1 || stat.Paths[0].Path != gone) {
			t.Fatalf("a missing file comes without its path: %+v", stat.Paths)
		}
	}
	if _, apiErr := fsRPC(t, srv, kongproto.Principal{Kind: "anonymous", Admission: kongproto.AdmissionAnonymous, Transport: "tcp"},
		"fs.stat", kongrpc.FSStatInput{Path: "no/root.txt"}); apiErr == nil || apiErr.Status != http.StatusForbidden {
		t.Fatalf("an anonymous client got %v, want 403", apiErr)
	}
}

// TestFileSearchLooksInsideKongsFolder covers a search that starts above it.
func TestFileSearchLooksInsideKongsFolder(t *testing.T) {
	srv := managementServer(t)
	const needle = "kong-search-needle"
	inside := writeTestFile(t, filepath.Join(srv.cfg.StateDir, "providers", needle+".txt"), "made by an agent")
	out, apiErr := fsRPC(t, srv, deviceTestPrincipal(testDeviceKey(0x4a)), "fs.search",
		kongrpc.FSSearchInput{Path: filepath.Dir(srv.cfg.StateDir), Query: needle, IncludeHidden: true})
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	if !slices.ContainsFunc(out.(kongrpc.FSSearchOutput).Entries, func(e kongrpc.FSSearchEntry) bool { return e.Path == inside }) {
		t.Fatalf("the search did not find %s: %+v", inside, out)
	}
}

// TestFileDownloadsFollowTheDeviceLink covers the HTTP entry points of the
// file API, as a device link reaches them.
func TestFileDownloadsFollowTheDeviceLink(t *testing.T) {
	srv := managementServer(t)
	pngBytes := smallTestPNG(t)
	picture := writeTestFile(t, filepath.Join(srv.cfg.StateDir, "providers", "shot.png"), string(pngBytes))
	yours, stranger := testDeviceKey(0x48), testDeviceKey(0x49)
	srv.devicesList().add(yours, "Phone", "ios", kongproto.DeviceAddedNearby)
	get := func(key, route string) *httptest.ResponseRecorder {
		handler := srv.remoteServeHandler(func(*http.Request) (kongproto.Principal, error) {
			return srv.linkPrincipal(kongproto.Principal{Transport: "link", Path: "lan", RemoteAddr: "p2p://" + key}, key), nil
		})
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, route+"?path="+url.QueryEscape(picture), nil))
		return w
	}
	for _, route := range []string{"/api/fs/download", "/api/fs/image"} {
		if w := get(yours, route); w.Code != http.StatusOK {
			t.Fatalf("%s for one of your devices = %d %s", route, w.Code, w.Body.String())
		}
		if w := get(stranger, route); w.Code != http.StatusForbidden {
			t.Fatalf("%s for another device = %d, want 403", route, w.Code)
		}
	}
	if w := get(yours, "/api/fs/download"); !bytes.Equal(w.Body.Bytes(), pngBytes) {
		t.Fatalf("the download has %d bytes, want %d", w.Body.Len(), len(pngBytes))
	}
	anonymous := kongproto.Principal{Kind: "anonymous", Admission: kongproto.AdmissionAnonymous, Transport: "tcp"}
	for name, handler := range map[string]http.HandlerFunc{"download": srv.handleFSDownloadBinary, "image": srv.handleFSImagePreview} {
		req := httptest.NewRequest(http.MethodGet, "/?path="+url.QueryEscape(picture), nil)
		w := httptest.NewRecorder()
		handler(w, req.WithContext(context.WithValue(req.Context(), ctxKeyPrincipal{}, anonymous)))
		if w.Code != http.StatusForbidden {
			t.Fatalf("%s for an anonymous client = %d, want 403", name, w.Code)
		}
	}
}

// Paths asked in one request get the answers they would get one by one.
func TestStatOfManyPaths(t *testing.T) {
	srv := managementServer(t)
	device := deviceTestPrincipal(testDeviceKey(0x47))
	dir := t.TempDir()
	file := writeTestFile(t, filepath.Join(dir, "a.txt"), "text")
	link, broken := filepath.Join(dir, "link"), filepath.Join(dir, "broken")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "gone"), broken); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	writeTestFile(t, filepath.Join(home, "note.md"), "note")

	want := []kongrpc.FSPathKind{
		{Path: file, Kind: "file"},
		{Path: dir, Kind: "directory"},
		{Path: filepath.Join(dir, "none"), Kind: "missing"},
		{Path: filepath.Join(file, "below a file"), Kind: "missing"},
		{Kind: "missing"}, // no absolute path
		{Path: link, Kind: "directory"},
		{Path: broken, Kind: "file"},
		{Path: filepath.Join(home, "note.md"), Kind: "file"},
	}
	asked := []string{file, dir, want[2].Path, want[3].Path, "docs/plan.md", link, broken, "~/note.md"}
	res, apiErr := fsRPC(t, srv, device, "fs.stat", kongrpc.FSStatInput{Path: asked[0], Paths: asked[1:]})
	if apiErr != nil {
		t.Fatal(apiErr)
	}
	out := res.(kongrpc.FSStatOutput)
	if out.Path != file || !out.Exists || out.IsDir || !slices.Equal(out.Paths, want[1:]) {
		t.Fatalf("got %+v\nwant %+v", out, want)
	}
	for i, path := range asked {
		one, apiErr := fsRPC(t, srv, device, "fs.stat", kongrpc.FSStatInput{Path: path})
		if apiErr != nil {
			if want[i].Path != "" {
				t.Errorf("%s alone: %v", path, apiErr)
			}
			continue
		}
		if st := one.(kongrpc.FSStatOutput); st.Path != want[i].Path || st.Exists == (want[i].Kind == "missing") || st.IsDir != (want[i].Kind == "directory") {
			t.Errorf("%s alone: %+v, together %+v", path, st, want[i])
		}
	}
	anonymous := kongproto.Principal{Kind: "anonymous", Admission: kongproto.AdmissionAnonymous, Transport: "tcp"}
	if _, apiErr := fsRPC(t, srv, anonymous, "fs.stat", kongrpc.FSStatInput{Path: file, Paths: []string{dir}}); apiErr == nil || apiErr.Status != http.StatusForbidden {
		t.Errorf("an anonymous client got %v, want 403", apiErr)
	}
}
