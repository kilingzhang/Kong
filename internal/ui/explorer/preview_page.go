package explorer

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// asset shows a file in the viewer page, which loads again as the file changes.
func (d *preview) asset() {
	fp, a := d.fp, &d.fp.richView.asset
	query := assetViewerConfig(d.t.Dark, d.p, d.tx)
	ground := fmt.Sprintf("#%02x%02x%02x", d.p.Canvas.R, d.p.Canvas.G, d.p.Canvas.B)
	live.Sync(func() {
		want := strings.Join([]string{
			fp.serverID, fp.path, fp.modTime.Format(time.RFC3339Nano), strconv.FormatInt(fp.fileSize, 10), query,
		}, "\x00")
		if a.loaded == want {
			return
		}
		a.query, a.background, a.loaded = query, ground, want
		fp.richView.docErr = ""
		fp.ensureDocView(d.ex)
	})
	d.page()
}

// page shows a document in a web view.
func (d *preview) page() {
	type stand struct {
		view    *mygo.WebView
		waits   bool
		problem string
	}
	fp, rv := d.fp, &d.fp.richView
	made := func() bool { return rv.docView != nil && !rv.docView.IsDestroyed() }
	live.Sync(func() {
		if !made() && rv.docErr == "" {
			fp.ensureDocView(d.ex)
		}
	})
	live.From(func() stand {
		if made() {
			return stand{view: rv.docView}
		}
		return stand{waits: rv.docErr == "" && (d.ex.host.RuntimeReady() || rv.docRoute != nil), problem: rv.docErr}
	}, func(now stand) {
		switch {
		case now.view != nil:
			d.document(now.view)
		case now.waits:
			kit.ShowLoadingLate(ui.Column().Key("fp-doc-pending-"+d.id).Style(s.Grow(1), s.Align(s.Center), s.Justify(s.Center))).Children(func() {
				kit.RenderPixelOrbitSpinner(18, d.t.Dark, d.p, d.still)
			})
		case fp.kind == fileKindPDF || fp.kind == fileKindAsset || now.problem != "":
			d.noDocument(now.problem)
		default:
			// Without web views the text of a page is still of use.
			d.sourceText()
		}
	})
}

// document is the page, and over it what is wrong with it.
func (d *preview) document(view *mygo.WebView) {
	rv := &d.fp.richView
	ui.Column().Key("fp-doc-wrap-"+d.id).Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0), s.Padding(10)).Children(func() {
		kit.RenderResizeSmoothWebView("fp-doc-wv-"+d.id, view, kit.ResizeSmoothWebViewOpts{Radius: 8, Background: d.p.Canvas, BackSwipe: true})
		live.From(func() string { return pathfmt.ShortenHomeInText(rv.docErr) }, func(why string) {
			if why != "" {
				kit.ProblemOver{Key: "fp-doc-err-" + d.id, Message: why, Inset: 10, Dismiss: d.tx.AgentDismissNotice(), OnDismiss: func() { rv.docErr = "" }}.Render()
			}
		})
	})
}

func (d *preview) noDocument(why string) {
	fp := d.fp
	icon := kit.FileHTMLIcon
	switch fp.kind {
	case fileKindPDF:
		icon = kit.FilePDFIcon
	case fileKindAsset:
		icon = kit.FilePreviewIconForPath(fp.path)
	}
	live.From(func() string {
		return fmt.Sprintf("%s (%s)", kit.RemotePathBase(fp.path), kit.FormatByteSize(fp.fileSize))
	}, func(about string) {
		if why != "" {
			about += "\n\n" + pathfmt.ShortenHomeInText(why)
		}
		kit.RenderFilePreviewEmptyCard(d.p, icon, d.tx.FilePreviewRenderUnavailable(), about, func() { d.elsewhere("doc", fp.mediaSourcePath(), true) })
	})
}
