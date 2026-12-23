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
	"strings"
	"testing"

	"kong/internal/kongdb"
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

type fsTestCall struct {
	name   string
	method string
	input  func(string) any
}

// TestFileAPIKeepsKongsOwnFilesOnThisComputer covers another one of the
// user's devices: it reads what the user made, but not Kong's own files on
// this computer, such as kong.db and this computer's device key.
func TestFileAPIKeepsKongsOwnFilesOnThisComputer(t *testing.T) {
	srv := managementServer(t)
	stateDir := srv.cfg.StateDir
	database := filepath.Join(stateDir, kongdb.FileName)
	if _, err := os.Stat(database); err != nil {
		t.Fatalf("the server must have created %s: %v", kongdb.FileName, err)
	}
	deviceKey := writeTestFile(t, filepath.Join(stateDir, "device", "agent-device", "key.json"), "device key material")
	login := writeTestFile(t, filepath.Join(stateDir, "providers", "antigravity", "default", "acp_token.json"), "provider login")
	attachment := writeTestFile(t, filepath.Join(stateDir, "uploads", "20260101", "deadbeef-photo.txt"), "uploaded on this device")
	pasted := writeTestFile(t, filepath.Join(stateDir, "pasted-images", "owner", "clip.txt"), "pasted text")
	outside := t.TempDir()
	plain := writeTestFile(t, filepath.Join(outside, "note.txt"), "a plain project file")
	// A link placed elsewhere that leads into the state directory.
	link := filepath.Join(outside, "kong")
	if err := os.Symlink(stateDir, link); err != nil {
		t.Fatal(err)
	}
	// A link inside a shared folder that leads back to a private folder.
	escape := filepath.Join(stateDir, "uploads", "escape")
	if err := os.Symlink(filepath.Join(stateDir, "device"), escape); err != nil {
		t.Fatal(err)
	}

	type target struct {
		name string
		path string
	}
	private := []target{
		{"kong.db", database},
		{"a device key", deviceKey},
		{"a provider login", login},
		{"the state directory itself", stateDir},
		{"a private folder through a link", filepath.Join(link, "device", "agent-device", "key.json")},
		{"a private folder through a link inside a shared folder", filepath.Join(escape, "agent-device", "key.json")},
		{"a file that does not exist yet", filepath.Join(stateDir, "device", "new-key.json")},
	}
	// The same directory spelled with its name in upper case, on a disk that
	// does not tell the two apart.
	cased := filepath.Join(filepath.Dir(stateDir), strings.ToUpper(filepath.Base(stateDir)), kongdb.FileName)
	if _, err := os.Stat(cased); err == nil {
		private = append(private, target{"the state directory in other letter case", cased})
	}
	calls := []fsTestCall{
		{"read", "fs.read", func(path string) any { return kongrpc.FSReadInput{Path: path} }},
		{"list", "fs.list", func(path string) any { return kongrpc.FSListInput{Path: path} }},
		{"stat", "fs.stat", func(path string) any { return kongrpc.FSStatInput{Path: path} }},
		{"search", "fs.search", func(path string) any { return kongrpc.FSSearchInput{Path: path, Query: "key"} }},
		{"write", "fs.write", func(path string) any { return kongrpc.FSWriteInput{Path: path, Content: "replaced"} }},
		{"delete", "fs.delete", func(path string) any { return kongrpc.FSDeleteInput{Path: path, Recursive: true} }},
		{"mkdir", "fs.mkdir", func(path string) any { return kongrpc.FSMkdirInput{Path: filepath.Join(path, "new")} }},
	}
	moves := []kongrpc.FSRenameInput{
		{OldPath: deviceKey, NewPath: filepath.Join(outside, "stolen.json")},
		{OldPath: plain, NewPath: filepath.Join(stateDir, "device", "planted.json")},
	}

	deviceKey2 := testDeviceKey(0x47)
	device := deviceTestPrincipal(deviceKey2)
	callers := []struct {
		name string
		p    kongproto.Principal
	}{
		{"one of your devices", device},
		{"an anonymous client", kongproto.Principal{Kind: "anonymous", Admission: kongproto.AdmissionAnonymous, Transport: "tcp"}},
	}
	for _, caller := range callers {
		for _, item := range private {
			for _, call := range calls {
				if out, apiErr := fsRPC(t, srv, caller.p, call.method, call.input(item.path)); apiErr == nil || apiErr.Status != http.StatusForbidden {
					t.Fatalf("%s: %s on %s = %+v, %v; want 403", caller.name, call.name, item.name, out, apiErr)
				}
			}
		}
		for _, move := range moves {
			if _, apiErr := fsRPC(t, srv, caller.p, "fs.rename", move); apiErr == nil || apiErr.Status != http.StatusForbidden {
				t.Fatalf("%s: fs.rename %s = %v, want 403", caller.name, move.OldPath, apiErr)
			}
		}
	}

	// Nothing above reached the disk.
	for path, want := range map[string]string{deviceKey: "device key material", login: "provider login"} {
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Fatalf("a refused request changed %s: %q, %v", path, got, err)
		}
	}
	for _, path := range []string{database, filepath.Join(stateDir, "device")} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("a refused request removed %s: %v", path, err)
		}
	}
	for _, path := range []string{
		filepath.Join(stateDir, "new"),
		filepath.Join(stateDir, "device", "new-key.json"),
		filepath.Join(stateDir, "device", "planted.json"),
		filepath.Join(outside, "stolen.json"),
	} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("a refused request created %s (%v)", path, err)
		}
	}

	// One of your devices reads and lists what the user made; a client that
	// is not one of your devices reads nothing.
	readable := []target{
		{"an uploaded attachment", attachment},
		{"a pasted image", pasted},
		{"a project file", plain},
	}
	anonymous := kongproto.Principal{Kind: "anonymous", Admission: kongproto.AdmissionAnonymous, Transport: "tcp"}
	for _, item := range readable {
		if out, apiErr := fsRPC(t, srv, anonymous, "fs.read", kongrpc.FSReadInput{Path: item.path}); apiErr == nil || apiErr.Status != http.StatusForbidden {
			t.Fatalf("an anonymous client read %s: %+v, %v; want 403", item.name, out, apiErr)
		}
		out, apiErr := fsRPC(t, srv, device, "fs.read", kongrpc.FSReadInput{Path: item.path})
		if apiErr != nil {
			t.Fatalf("one of your devices must read %s: %v", item.name, apiErr)
		}
		if read, ok := out.(kongrpc.FSReadOutput); !ok || read.Size == 0 {
			t.Fatalf("fs.read on %s returned %+v", item.name, out)
		}
	}
	if _, apiErr := fsRPC(t, srv, device, "fs.list", kongrpc.FSListInput{Path: filepath.Dir(attachment)}); apiErr != nil {
		t.Fatalf("one of your devices must list the uploads folder: %v", apiErr)
	}

	// The local owner keeps the whole disk.
	local := localTestPrincipal()
	for _, item := range []target{{"a device key", deviceKey}, {"kong.db", database}} {
		out, apiErr := fsRPC(t, srv, local, "fs.read", kongrpc.FSReadInput{Path: item.path})
		if apiErr != nil {
			t.Fatalf("the local owner must read %s: %v", item.name, apiErr)
		}
		if read, ok := out.(kongrpc.FSReadOutput); !ok || read.Size == 0 {
			t.Fatalf("fs.read on %s returned %+v", item.name, out)
		}
	}
	if _, apiErr := fsRPC(t, srv, local, "fs.list", kongrpc.FSListInput{Path: stateDir}); apiErr != nil {
		t.Fatalf("the local owner must list the state directory: %v", apiErr)
	}

	// The same rule holds on a real device link.
	srv.devicesList().add(deviceKey2, "Phone", "ios", kongproto.DeviceAddedNearby)
	download := func(key, path string) *httptest.ResponseRecorder {
		linkHandler := srv.remoteServeHandler(func(*http.Request) (kongproto.Principal, error) {
			return srv.linkPrincipal(kongproto.Principal{Transport: "link", Path: "lan", RemoteAddr: "p2p://" + key}, key), nil
		})
		req := httptest.NewRequest(http.MethodGet, "/api/fs/download?path="+url.QueryEscape(path), nil)
		w := httptest.NewRecorder()
		linkHandler.ServeHTTP(w, req)
		return w
	}
	if w := download(deviceKey2, database); w.Code != http.StatusForbidden {
		t.Fatalf("download of kong.db on a device link = %d %s, want 403", w.Code, w.Body.String())
	}
	if w := download(testDeviceKey(0x48), attachment); w.Code != http.StatusForbidden {
		t.Fatalf("download of an attachment by a device that is not one of yours = %d %q, want 403", w.Code, w.Body.String())
	}
	if w := download(deviceKey2, attachment); w.Code != http.StatusOK || w.Body.String() != "uploaded on this device" {
		t.Fatalf("download of an attachment on a device link = %d %q", w.Code, w.Body.String())
	}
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

// TestImagePreviewKeepsKongsOwnFilesOnThisComputer covers the HTTP entry
// points of the file API, which do not go through the RPC methods.
func TestImagePreviewKeepsKongsOwnFilesOnThisComputer(t *testing.T) {
	srv := managementServer(t)
	stateDir := srv.cfg.StateDir
	pngBytes := smallTestPNG(t)
	sharedImage := writeTestFile(t, filepath.Join(stateDir, "attachments", "image-1.png"), string(pngBytes))
	// A file in a private folder that is a real image, so only the path rule
	// can tell the two requests apart.
	privateImage := writeTestFile(t, filepath.Join(stateDir, "device", "wallpaper.png"), string(pngBytes))
	device := deviceTestPrincipal(testDeviceKey(0x49))
	anonymous := kongproto.Principal{Kind: "anonymous", Admission: kongproto.AdmissionAnonymous, Transport: "tcp"}

	serve := func(handler http.HandlerFunc, p kongproto.Principal, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/?path="+url.QueryEscape(path), nil)
		req = req.WithContext(context.WithValue(req.Context(), ctxKeyPrincipal{}, p))
		w := httptest.NewRecorder()
		handler(w, req)
		return w
	}
	for name, handler := range map[string]http.HandlerFunc{
		"download": srv.handleFSDownloadBinary,
		"image":    srv.handleFSImagePreview,
	} {
		for _, caller := range []struct {
			name string
			p    kongproto.Principal
		}{{"one of your devices", device}, {"an anonymous client", anonymous}} {
			if w := serve(handler, caller.p, privateImage); w.Code != http.StatusForbidden {
				t.Fatalf("%s: %s of an image in a private folder = %d, want 403", name, caller.name, w.Code)
			}
		}
		if w := serve(handler, localTestPrincipal(), privateImage); w.Code == http.StatusForbidden {
			t.Fatalf("%s: the local owner must read an image in a private folder, got %d", name, w.Code)
		}
	}
	if w := serve(srv.handleFSDownloadBinary, anonymous, sharedImage); w.Code != http.StatusForbidden {
		t.Fatalf("download of an attachment image for an anonymous client = %d, want 403", w.Code)
	}
	if w := serve(srv.handleFSImagePreview, anonymous, sharedImage); w.Code != http.StatusForbidden {
		t.Fatalf("preview of an attachment image for an anonymous client = %d, want 403", w.Code)
	}
	if w := serve(srv.handleFSDownloadBinary, device, sharedImage); w.Code != http.StatusOK || !bytes.Equal(w.Body.Bytes(), pngBytes) {
		t.Fatalf("download of an attachment image for one of your devices = %d (%d bytes)", w.Code, w.Body.Len())
	}
	if w := serve(srv.handleFSImagePreview, device, sharedImage); w.Code != http.StatusOK {
		t.Fatalf("preview of an attachment image for one of your devices = %d %s", w.Code, w.Body.String())
	}
}

// TestFileSearchSkipsKongsOwnFolderForOtherDevices covers a search that
// starts above the state directory. To another device it must not list the
// names of Kong's own files; the local owner keeps the whole result.
func TestFileSearchSkipsKongsOwnFolderForOtherDevices(t *testing.T) {
	srv := managementServer(t)
	stateDir := srv.cfg.StateDir
	const needle = "kong-owned-needle"
	private := writeTestFile(t, filepath.Join(stateDir, "providers", needle+"-login.json"), "provider login")
	above := filepath.Dir(stateDir)
	plain := writeTestFile(t, filepath.Join(above, needle+"-note.txt"), "a plain file")
	device := deviceTestPrincipal(testDeviceKey(0x4a))
	anonymous := kongproto.Principal{Kind: "anonymous", Admission: kongproto.AdmissionAnonymous, Transport: "tcp"}

	search := func(p kongproto.Principal) []string {
		out, apiErr := fsRPC(t, srv, p, "fs.search", kongrpc.FSSearchInput{Path: above, Query: needle, IncludeHidden: true})
		if apiErr != nil {
			t.Fatalf("fs.search from %s: %v", above, apiErr)
		}
		result, ok := out.(kongrpc.FSSearchOutput)
		if !ok {
			t.Fatalf("fs.search returned %+v", out)
		}
		var paths []string
		for _, entry := range result.Entries {
			paths = append(paths, entry.Path)
		}
		return paths
	}

	if _, apiErr := fsRPC(t, srv, anonymous, "fs.search", kongrpc.FSSearchInput{Path: above, Query: needle, IncludeHidden: true}); apiErr == nil || apiErr.Status != http.StatusForbidden {
		t.Fatalf("an anonymous client: fs.search = %v, want 403", apiErr)
	}
	for name, caller := range map[string]kongproto.Principal{"one of your devices": device} {
		found := search(caller)
		if !slices.Contains(found, plain) {
			t.Fatalf("%s: an ordinary file next to the state directory was not found, got %v", name, found)
		}
		for _, path := range found {
			if path == private || strings.HasPrefix(path, stateDir+string(filepath.Separator)) {
				t.Fatalf("%s: a search from above listed a file of the state directory: %s", name, path)
			}
		}
	}
	if !slices.Contains(search(localTestPrincipal()), private) {
		t.Fatal("the local owner must find a file of the state directory from above")
	}
}

// TestFileAPIOpensABotsNotesToYourDevices: the Bot's page on a phone or
// another Mac opens and edits them. Nothing else in the folder opens, and a
// link among them opens nothing.
func TestFileAPIOpensABotsNotesToYourDevices(t *testing.T) {
	srv := managementServer(t)
	bot := filepath.Join(srv.cfg.StateDir, "bots", "bot_abc")
	user := writeTestFile(t, filepath.Join(bot, "USER.md"), "likes short answers")
	note := writeTestFile(t, filepath.Join(bot, "memory", "2026-12-17.md"), "sorted the receipts")
	full := deviceTestPrincipal(testDeviceKey(0x4b))
	restricted := kongproto.Principal{Kind: "anonymous", Admission: kongproto.AdmissionAnonymous, Transport: "tcp"}

	for _, path := range []string{user, note} {
		for _, call := range []struct {
			method string
			input  any
		}{
			{"fs.stat", kongrpc.FSStatInput{Path: path}},
			{"fs.read", kongrpc.FSReadInput{Path: path}},
			{"fs.write", kongrpc.FSWriteInput{Path: path, Content: "edited on the phone"}},
		} {
			if _, apiErr := fsRPC(t, srv, full, call.method, call.input); apiErr != nil {
				t.Fatalf("%s %s: %v", call.method, path, apiErr)
			}
		}
		if _, apiErr := fsRPC(t, srv, restricted, "fs.read", kongrpc.FSReadInput{Path: path}); apiErr == nil || apiErr.Status != http.StatusForbidden {
			t.Fatalf("an anonymous client read %s: %v", path, apiErr)
		}
	}

	link := filepath.Join(bot, "SOUL.md")
	if err := os.Symlink(filepath.Join(srv.cfg.StateDir, kongdb.FileName), link); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		link,
		filepath.Join(bot, "avatar.png"),
		filepath.Join(bot, "memory", "key.md"),
		filepath.Join(bot, "other", "USER.md"),
		filepath.Join(srv.cfg.StateDir, "bots", "skills", "USER.md"),
		filepath.Join(srv.cfg.StateDir, "device", "USER.md"),
		bot,
	} {
		if _, apiErr := fsRPC(t, srv, full, "fs.read", kongrpc.FSReadInput{Path: path}); apiErr == nil || apiErr.Status != http.StatusForbidden {
			t.Fatalf("read %s: %v, want 403", path, apiErr)
		}
	}
}

// TestFileAPIReadsAnAgentsArtifactsOnYourDevices: the screenshots a chat
// embeds live in the agent's folder inside the state directory. Your devices
// read them; they change nothing there, and the login beside it stays private.
func TestFileAPIReadsAnAgentsArtifactsOnYourDevices(t *testing.T) {
	srv := managementServer(t)
	stateDir := srv.cfg.StateDir
	home := filepath.Join(stateDir, "providers", "antigravity", "default", "antigravity-acp")
	pngBytes := smallTestPNG(t)
	shot := writeTestFile(t, filepath.Join(home, "brain", "conv-1", "scratch", "shot.png"), string(pngBytes))
	login := writeTestFile(t, filepath.Join(home, "antigravity-oauth-token"), "provider login")
	device := deviceTestPrincipal(testDeviceKey(0x4c))
	anonymous := kongproto.Principal{Kind: "anonymous", Admission: kongproto.AdmissionAnonymous, Transport: "tcp"}

	for _, call := range []struct {
		method string
		input  any
	}{
		{"fs.stat", kongrpc.FSStatInput{Path: shot}},
		{"fs.read", kongrpc.FSReadInput{Path: shot}},
	} {
		if _, apiErr := fsRPC(t, srv, device, call.method, call.input); apiErr != nil {
			t.Fatalf("%s of an artifact: %v", call.method, apiErr)
		}
		if _, apiErr := fsRPC(t, srv, anonymous, call.method, call.input); apiErr == nil || apiErr.Status != http.StatusForbidden {
			t.Fatalf("an anonymous client: %s = %v, want 403", call.method, apiErr)
		}
	}
	serve := func(handler http.HandlerFunc, path string) int {
		req := httptest.NewRequest(http.MethodGet, "/?path="+url.QueryEscape(path), nil)
		req = req.WithContext(context.WithValue(req.Context(), ctxKeyPrincipal{}, device))
		w := httptest.NewRecorder()
		handler(w, req)
		return w.Code
	}
	for name, handler := range map[string]http.HandlerFunc{
		"download": srv.handleFSDownloadBinary,
		"image":    srv.handleFSImagePreview,
	} {
		if code := serve(handler, shot); code != http.StatusOK {
			t.Fatalf("%s of an artifact = %d, want 200", name, code)
		}
		if code := serve(handler, login); code != http.StatusForbidden {
			t.Fatalf("%s of the provider login = %d, want 403", name, code)
		}
	}

	link := filepath.Join(home, "brain", "conv-1", "token.png")
	if err := os.Symlink(login, link); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{login, link, filepath.Join(home, "brain")} {
		if _, apiErr := fsRPC(t, srv, device, "fs.read", kongrpc.FSReadInput{Path: path}); apiErr == nil || apiErr.Status != http.StatusForbidden {
			t.Fatalf("read %s: %v, want 403", path, apiErr)
		}
	}
	for _, call := range []struct {
		method string
		input  any
	}{
		{"fs.write", kongrpc.FSWriteInput{Path: shot, Content: "replaced"}},
		{"fs.delete", kongrpc.FSDeleteInput{Path: shot}},
	} {
		if _, apiErr := fsRPC(t, srv, device, call.method, call.input); apiErr == nil || apiErr.Status != http.StatusForbidden {
			t.Fatalf("%s of an artifact = %v, want 403", call.method, apiErr)
		}
	}
}

// TestFileAPIOpensTheBotsWorkFolderToYourDevices: a Bot names the files it
// made in its chat, and they open on all of your devices. What lies beside
// that folder, such as the sealed logins, stays private.
func TestFileAPIOpensTheBotsWorkFolderToYourDevices(t *testing.T) {
	srv := managementServer(t)
	bots := filepath.Join(srv.cfg.StateDir, "bots")
	letter := writeTestFile(t, filepath.Join(bots, "workspace", "2026 letter", "dossier.md"), "the year")
	sealed := writeTestFile(t, filepath.Join(bots, "apps.sealed"), "sealed logins")
	cookies := writeTestFile(t, filepath.Join(bots, "browser", "Default", "Cookies"), "cookies")
	sibling := writeTestFile(t, filepath.Join(bots, "workspace-old", "note.md"), "note")
	nested := writeTestFile(t, filepath.Join(srv.cfg.StateDir, "device", "bots", "workspace", "key.json"), "key")
	escape := filepath.Join(bots, "workspace", "up")
	if err := os.Symlink(bots, escape); err != nil {
		t.Fatal(err)
	}
	device := deviceTestPrincipal(testDeviceKey(0x4d))
	anonymous := kongproto.Principal{Kind: "anonymous", Admission: kongproto.AdmissionAnonymous, Transport: "tcp"}

	for _, call := range []struct {
		method string
		input  any
	}{
		{"fs.stat", kongrpc.FSStatInput{Path: letter}},
		{"fs.read", kongrpc.FSReadInput{Path: letter}},
		{"fs.list", kongrpc.FSListInput{Path: filepath.Dir(letter)}},
		{"fs.list", kongrpc.FSListInput{Path: filepath.Join(bots, "workspace")}},
		{"fs.write", kongrpc.FSWriteInput{Path: letter, Content: "the year, edited"}},
	} {
		if _, apiErr := fsRPC(t, srv, anonymous, call.method, call.input); apiErr == nil || apiErr.Status != http.StatusForbidden {
			t.Errorf("an anonymous client: %s = %v, want 403", call.method, apiErr)
		}
		if _, apiErr := fsRPC(t, srv, device, call.method, call.input); apiErr != nil {
			t.Errorf("one of your devices: %s: %v", call.method, apiErr)
		}
	}
	out, apiErr := fsRPC(t, srv, device, "fs.stat", kongrpc.FSStatInput{Path: filepath.Join(bots, "workspace", "gone.md")})
	if st, ok := out.(kongrpc.FSStatOutput); apiErr != nil || !ok || st.Exists {
		t.Errorf("stat of a file that is not there = %+v, %v", out, apiErr)
	}
	for _, path := range []string{
		sealed, cookies, sibling, nested, bots, escape,
		filepath.Join(escape, "apps.sealed"),
		filepath.Join(bots, "workspace", "..", "apps.sealed"),
	} {
		for method, input := range map[string]any{
			"fs.stat":  kongrpc.FSStatInput{Path: path},
			"fs.read":  kongrpc.FSReadInput{Path: path},
			"fs.list":  kongrpc.FSListInput{Path: path},
			"fs.write": kongrpc.FSWriteInput{Path: path, Content: "replaced"},
		} {
			if _, apiErr := fsRPC(t, srv, device, method, input); apiErr == nil || apiErr.Status != http.StatusForbidden {
				t.Errorf("%s of %s = %v, want 403", method, path, apiErr)
			}
		}
	}
}
