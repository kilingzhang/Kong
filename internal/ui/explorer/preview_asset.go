package explorer

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/assetviewer"
	"kong/internal/ui/kit"
	"kong/locales"
)

const (
	// assetViewerDir is where a mount serves the viewer page, beside the
	// project files the page reads.
	assetViewerDir = "/.kong-viewer/"
	// assetPreviewMaxBytes keeps a web view from loading more than it can hold.
	assetPreviewMaxBytes = 512 << 20
	// The policy keeps a file from reaching the network or running anything
	// written in it: inline script stays off. The texture transcoder builds its
	// bindings with eval.
	assetViewerPolicy = "default-src 'self' kong-file: blob: data:; " +
		"script-src 'self' kong-file: blob: 'unsafe-eval' 'wasm-unsafe-eval'; style-src 'self' kong-file: blob: 'unsafe-inline'"
)

type fpAssetState struct {
	// previewMode is off while a text format shows its source.
	previewMode bool
	// kind is the viewer that opens the file.
	kind assetviewer.Kind
	// query and background are what the next view loads with, from the last
	// render; loaded names the file and look the view on screen was made for.
	query      string
	background string
	loaded     string
}

// serveAssetViewer answers a mount's requests for the viewer page.
func serveAssetViewer(w http.ResponseWriter, r *http.Request) bool {
	name, ok := strings.CutPrefix(r.URL.Path, assetViewerDir)
	if !ok {
		return false
	}
	data, err := readViewerFile(name)
	if err != nil {
		http.NotFound(w, r)
		return true
	}
	if ct := webAssetContentType(name); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.Header().Set("Content-Security-Policy", assetViewerPolicy)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
	return true
}

// readViewerFile reads one of the viewer's files. The large decoders are
// embedded compressed.
func readViewerFile(name string) ([]byte, error) {
	data, err := fs.ReadFile(assetviewer.Files(), name)
	if err == nil {
		return data, nil
	}
	packed, packedErr := assetviewer.Files().Open(name + ".gz")
	if packedErr != nil {
		return nil, err
	}
	defer packed.Close()
	unpacked, err := gzip.NewReader(packed)
	if err != nil {
		return nil, err
	}
	return io.ReadAll(unpacked)
}

// assetViewerURL is the viewer page of the mounted entry file.
func (m *htmlPreviewMount) assetViewerURL(kind assetviewer.Kind, size int64, query string) string {
	u := url.URL{Scheme: htmlPreviewScheme, Host: m.token, Path: assetViewerDir + "index.html"}
	u.RawQuery = url.Values{
		"file": {m.entryRel},
		"kind": {string(kind)},
		"size": {strconv.FormatInt(size, 10)},
		"cfg":  {query},
	}.Encode()
	return u.String()
}

func cssColor(c ui.Color) string {
	return fmt.Sprintf("#%02x%02x%02x%02x", c.R, c.G, c.B, c.A)
}

// assetViewerConfig is how the viewer page looks and speaks.
func assetViewerConfig(dark bool, p kit.Palette, tx locales.Messages) string {
	raw, _ := json.Marshal(map[string]any{
		"dark": dark,
		"colors": map[string]string{
			"bg": cssColor(p.Canvas), "panel": cssColor(p.SurfaceSubtle), "text": cssColor(p.Text),
			"muted": cssColor(p.Muted), "border": cssColor(p.Border), "accent": cssColor(p.Accent),
		},
		"strings": assetViewerStrings(tx),
	})
	return string(raw)
}

// renderFilePreviewAssetView shows the viewer, loading it again when the
// file, the theme or the language changed.
func (ex *Controller) renderFilePreviewAssetView(c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, blockID string, fp *filePreviewPane) {
	a := &fp.richView.asset
	a.query = assetViewerConfig(t.Dark, p, tx)
	a.background = fmt.Sprintf("#%02x%02x%02x", p.Canvas.R, p.Canvas.G, p.Canvas.B)
	want := strings.Join([]string{
		fp.serverID, fp.path, fp.modTime.Format(time.RFC3339Nano), strconv.FormatInt(fp.fileSize, 10),
		fp.edit.savedAt.Format(time.RFC3339Nano), a.query,
	}, "\x00")
	if a.loaded != want {
		a.loaded = want
		fp.richView.docErr = ""
		fp.ensureDocView(ex)
	}
	ex.renderFilePreviewDocView(c, t, p, tx, blockID, fp)
}

// assetKindLabel names the sort of file in the footer.
func assetKindLabel(tx locales.Messages, kind assetviewer.Kind, path string) string {
	label := ""
	switch kind {
	case assetviewer.Model:
		label = tx.FilePreviewAssetModel()
	case assetviewer.Texture:
		label = tx.FilePreviewAssetTexture()
	case assetviewer.Font:
		label = tx.FilePreviewAssetFont()
	case assetviewer.Blend:
		label = tx.FilePreviewAssetBlend()
	case assetviewer.CAD:
		label = tx.FilePreviewAssetCad()
	case assetviewer.Archive:
		label = tx.FilePreviewAssetArchive()
	case assetviewer.Document:
		label = tx.FilePreviewAssetDocument()
	case assetviewer.Sheet:
		label = tx.FilePreviewAssetSheet()
	case assetviewer.Data:
		label = tx.FilePreviewAssetData()
	case assetviewer.MIDI:
		label = tx.FilePreviewAssetMidi()
	case assetviewer.Hex:
		label = tx.FilePreviewAssetBinary()
	}
	if ext := strings.TrimPrefix(kit.RemotePathExt(path), "."); ext != "" {
		label += " · " + strings.ToUpper(ext)
	}
	return label
}
