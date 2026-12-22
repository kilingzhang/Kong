package explorer

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kong/internal/assetviewer"
)

func TestAssetPreviewClassifiesGameFiles(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct {
		name, body string
		kind       fileContentKind
		source     bool
	}{
		{"head.glb", "glTF\x02\x00\x00\x00", fileKindAsset, false},
		{"Head.FBX", "Kaydara FBX Binary  \x00", fileKindAsset, false},
		{"cube.obj", "v 0 0 0\n", fileKindAsset, true},
		{"build.obj", "d\x86\x00\x00", fileKindAsset, false},
		{"skin.tga", "\x00\x00\x02", fileKindAsset, false},
		{"ui.ttf", "\x00\x01\x00\x00", fileKindAsset, false},
		{"level.blend", "BLENDER-v400", fileKindAsset, false},
		{"report.docx", "PK\x03\x04\x00", fileKindAsset, false},
		{"game.pak", "\x00\x01\x02", fileKindAsset, false},
		{"server.key", "-----BEGIN PRIVATE KEY-----\n", fileKindCode, true},
		{"deck.key", "PK\x03\x04\x00", fileKindAsset, false},
		{"config.ini", "\xff\xfea\x00=\x001\x00", fileKindCode, true},
	} {
		path := filepath.Join(dir, tc.name)
		if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
			t.Fatal(err)
		}
		res := loadFilePreviewDataBase(path, 0)
		if res.kind != tc.kind || (res.text != "") != tc.source {
			t.Errorf("%s: kind %s, source %v", tc.name, fileKindSnapshotName(res.kind), res.text != "")
		}
	}
}

func TestAssetPreviewSwitchesToSourceOnlyForTextFormats(t *testing.T) {
	ex, _ := newTestController()
	fp := newFilePreviewPane()
	fp.path = "/p/cube.obj"
	fp.applyLoadResult(ex, fileLoadResult{kind: fileKindAsset, text: "v 0 0 0\n"})
	if !fp.supportsPreviewMode() || !fp.previewModeActive() || fp.showingSourceText() {
		t.Fatal("a text model should open rendered, with its source one switch away")
	}
	fp.setPreviewMode(false)
	if !fp.showingSourceText() || fp.edState.Buffer == nil {
		t.Fatal("source mode should show the text")
	}
	fp.path = "/p/head.glb"
	fp.applyLoadResult(ex, fileLoadResult{kind: fileKindAsset})
	if fp.supportsPreviewMode() || fp.showingSourceText() || fp.edState.Buffer != nil {
		t.Fatal("a binary model has no source view")
	}
}

func TestAssetViewerMountServesViewerAndProjectFiles(t *testing.T) {
	root := t.TempDir()
	model := filepath.Join(root, "refs", "a model#1.glb")
	if err := os.MkdirAll(filepath.Dir(model), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(model, []byte("glTF"), 0o600); err != nil {
		t.Fatal(err)
	}
	registry := newHTMLPreviewRegistry()
	rootDir, entry, ok := resolveHTMLPreviewMount(root, model)
	if !ok {
		t.Fatal("no mount")
	}
	caller := new(int)
	m := registry.Mount("local", true, rootDir, entry, caller, serveLocalHTMLFile)
	viewer, err := url.Parse(m.assetViewerURL(assetviewer.Model, 4, `{"dark":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if q := viewer.Query(); q.Get("file") != "refs/a model#1.glb" || q.Get("kind") != "model" {
		t.Fatalf("viewer query %q", viewer.RawQuery)
	}
	get := func(u string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		registry.serve(rec, httptest.NewRequest(http.MethodGet, u, nil), caller)
		return rec
	}
	for _, name := range []string{"index.html", "viewer.js", "viewer.css", "draco/draco_decoder.wasm", "basis/basis_transcoder.wasm", "occt/occt-import-js.wasm", "archive/libarchive.wasm"} {
		rec := get(htmlPreviewScheme + "://" + viewer.Host + assetViewerDir + name)
		if rec.Code != http.StatusOK || rec.Body.Len() == 0 {
			t.Errorf("%s: status %d, %d bytes", name, rec.Code, rec.Body.Len())
		}
	}
	if rec := get(htmlPreviewScheme + "://" + viewer.Host + "/refs/a%20model%231.glb"); rec.Body.String() != "glTF" {
		t.Errorf("model: status %d, body %q", rec.Code, rec.Body.String())
	}
	if rec := get(htmlPreviewScheme + "://" + viewer.Host + assetViewerDir + "../assetviewer.go"); rec.Code == http.StatusOK && strings.Contains(rec.Body.String(), "package") {
		t.Error("the viewer directory must not reach outside its files")
	}
}
