package explorer

import (
	"context"
	"fmt"
	"math"
	"os"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

const (
	imgBackdropSubtle uint8 = iota
	imgBackdropChecker
	imgBackdropDark
	imgBackdropLight
	imgBackdrops
)

const (
	imageBarH    = 34
	imageMargin  = 16
	imageZoomBy  = 1.25
	imageZoomMin = 0.25
	imageZoomMax = 4
)

func (fp *filePreviewPane) pictureView() PictureView {
	m := &fp.mediaView
	return PictureView{
		Label: kit.RemotePathBase(fp.path), Src: m.imgSrc, Width: m.imgW, Height: m.imgH, Size: fp.fileSize, GIFData: m.imgGIF,
		Small: m.imgSmall, ServerID: kit.NormalizeServerID(fp.serverID), Path: fp.path,
	}
}

// closerThan is how much larger than its pixels a smaller version may be drawn.
const closerThan = 1.25

// lookCloser asks for the picture itself once a smaller version, drawn drawW
// wide, no longer looks as sharp. That one shows until then.
func (ex *Controller) lookCloser(fp *filePreviewPane, drawW float32) {
	m, small := &fp.mediaView, fp.load.shown
	if !m.imgSmall || m.imgStop != nil || m.imgFailed || small == nil {
		return
	}
	density := float32(1)
	if ex.host.RuntimeReady() {
		density = max(1, float32(mygo.Screen.PrimaryDisplay().ScaleFactor))
	}
	if w, _ := ui.ImageSize(m.imgSrc); drawW*density <= closerThan*w {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.imgStop = cancel
	path := fp.path
	ex.background(func(onMain func(func())) {
		copied, err := ex.host.FetchNodeMediaToCache(ctx, pathfmt.MediaFile{
			ServerID: small.serverID, Path: path, Size: small.size, ModTime: small.modTime,
			MaxBytes: kit.FilePreviewMaxImageSize, FallbackExt: ".img",
		})
		var data []byte
		if err == nil {
			data, err = os.ReadFile(copied)
		}
		var whole fileLoadResult
		if err == nil {
			whole = pictureResult(path, data, small.size, small.modTime)
			whole.serverID, whole.tag = small.serverID, small.tag
		}
		onMain(func() {
			if ctx.Err() != nil {
				return
			}
			m.imgStop = nil
			shown := fp.load.shown
			if whole.kind != fileKindImage || shown == nil || shown.tag != small.tag {
				m.imgFailed = true
				return
			}
			f := &fileCopy{fileLoadResult: whole, details: shown.details}
			ex.keepFile(path, f)
			fp.show(ex, f)
			ex.host.InvalidateAllWindows()
		})
	})
}

// picture is a picture as large as it is drawn.
type picture struct{ scale, w, h float32 }

// pictureIn is the picture in a pane of the size of room: fitted, never larger
// than it is, or at the size that the reader chose.
func (m *fpMediaViewState) pictureIn(room ui.Size) picture {
	w, h := float32(m.imgW), float32(m.imgH)
	if w <= 0 || h <= 0 {
		w, h = ui.ImageSize(m.imgSrc)
	}
	if w <= 0 || h <= 0 {
		w, h = 320, 240
	}
	scale := m.imgZoom
	if scale <= 0 {
		scale = min(max(64, room.Width-36)/w, max(64, room.Height-64)/h, 1)
	}
	whole := func(v float32) float32 { return max(1, float32(math.Round(float64(v)))) }
	return picture{scale, whole(w * scale), whole(h * scale)}
}

// fit has the picture fill the pane again.
func (m *fpMediaViewState) fit() { m.imgZoom, m.imgScroll = 0, new(ui.ScrollState) }

func (d *preview) image() {
	p, fp, m := d.p, d.fp, &d.fp.mediaView
	stage := live.Of(func() s.Color {
		switch m.imgBackdrop {
		case imgBackdropDark:
			return s.RGB(18, 20, 24)
		case imgBackdropLight:
			return s.RGB(246, 247, 249)
		case imgBackdropChecker:
			return p.Pane
		}
		return p.SurfaceSubtle
	})
	name := kit.RemotePathBase(fp.path)
	ui.Column().Key("fp-img-wrap-"+d.id).Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0), s.Background(stage)).Children(func() {
		space := kit.Space()
		drawn := live.Of(func() picture { return m.pictureIn(space()) })
		d.sharpens(func() float32 { return drawn().w })
		live.From(func() *ui.ScrollState { return m.imgScroll }, func(scroll *ui.ScrollState) {
			ui.Box().Style(s.Grow(1), s.MinHeight(0), s.MinWidth(0)).Children(func() {
				ui.ScrollView().Key("fp-img-scroll-"+d.id).TrackScroll(scroll).Style(s.Overflow(s.ScrollBoth), s.Grow(1), s.MinHeight(0), s.MinWidth(0)).Children(func() {
					ui.Row().Style(s.NoShrink(true), s.Justify(s.Center), s.Padding(imageMargin),
						s.MinWidth(func() float32 { return max(space().Width, drawn().w+2*imageMargin) }),
						s.MinHeight(func() float32 { return max(64, space().Height-imageBarH-10, drawn().h+2*imageMargin) }),
					).Children(func() {
						live.Show(func() bool { return m.imgSrc != nil }, func() {
							twice := false
							card := ui.ButtonBase().Key("fp-img-open-"+d.id).Label(name).Style(s.NoShrink(true), s.Radius(6), s.BorderWidth(0.5), s.BorderColor(p.Border.Alpha(0.7)),
								s.Cursor(s.CursorZoomIn), s.Width(func() float32 { return drawn().w }), s.Height(func() float32 { return drawn().h }),
								s.When(live.Of(func() bool { return m.imgBackdrop == imgBackdropChecker }), s.Background(s.RGB(218, 222, 228))))
							card.OnPointer(func(ev ui.PointerEvent) {
								if ev.Kind == ui.PointerPress {
									twice = ev.Clicks == 2
								}
							}).OnClick(func() {
								switch {
								case twice && m.imgZoom == 0:
									m.imgZoom = 1
								case twice:
									m.fit()
								case m.imgZoom == 0:
									d.ex.host.OpenImagePreview(fp.pictureView())
								}
							}).Children(func() {
								ui.Image(live.Of(func() ui.ImageSource { return m.imgSrc })).Style(s.Width(s.Fill), s.Height(s.Fill), s.Radius(5))
							})
							d.ex.host.AttachContextMenu(p, card, "fp-img-menu-"+d.id, name, func() []kit.ActionSheetItem { return d.ex.saveItems(fp) })
						})
					})
				})
				kit.BackSwipeSideways(scroll)
			})
		})
		d.pictureBar(func() float32 { return drawn().scale })
	})
}

// sharpens asks for the picture itself as a smaller version is drawn too large.
func (d *preview) sharpens(width func() float32) {
	type drawn struct {
		w             float32
		small, failed bool
	}
	m := &d.fp.mediaView
	ui.Watch(live.Of(func() drawn { return drawn{width(), m.imgSmall, m.imgFailed} }), func(now, _ drawn) { d.ex.lookCloser(d.fp, now.w) })
}

// pictureBar zooms the picture and changes what is behind it.
func (d *preview) pictureBar(scale func() float32) {
	p, tx, m := d.p, d.tx, &d.fp.mediaView
	d.hairline(0.7)
	zoom := func(by float32) func() {
		return func() { m.imgZoom = max(imageZoomMin, min(imageZoomMax, scale()*by)) }
	}
	button := func(key string, icon kit.IconRef, label string, on func() bool, click func()) {
		d.tool(tool{key: key + d.id, icon: icon, label: func() string { return label }, on: on, click: click})
	}
	ui.Row().Key("fp-img-bar-"+d.id).Style(s.Height(imageBarH), s.NoShrink(true), s.Padding(0, 12), s.Gap(6), s.Background(p.SurfaceRaised)).Children(func() {
		button("fp-img-zout-", kit.ZoomOutIcon, tx.FilePreviewImageZoomOut(), nil, zoom(1/imageZoomBy))
		line(func() string { return fmt.Sprintf("%d%%", int(math.Round(float64(scale()*100)))) }, kit.FontCaption, d.monoFont(), s.FontWeight(kit.WeightMedium),
			s.TextColor(p.Text), s.FontFeatures("tnum"), s.MinWidth(38), s.TextAlign(s.Center))
		button("fp-img-zin-", kit.ZoomInIcon, tx.FilePreviewImageZoomIn(), nil, zoom(imageZoomBy))
		button("fp-img-fit-", kit.RDScaleFitIcon, tx.FilePreviewImageFit(), func() bool { return m.imgZoom == 0 }, m.fit)
		button("fp-img-100-", kit.RDScaleActualIcon, tx.FilePreviewImageActual(), func() bool { return kit.AbsF(m.imgZoom-1) < 0.01 }, func() { m.imgZoom = 1 })
		ui.Box().Style(s.Grow(1))
		ui.ButtonBase().Key("fp-img-bg-"+d.id).Label(tx.FilePreviewImageBackdrop()).Tooltip(tx.FilePreviewImageBackdrop()).
			Style(s.Height(22), s.Padding(0, 8), s.Radius(6), s.MinWidth(0), s.BorderWidth(0.5), s.BorderColor(p.Border), kit.Hovered(s.Background(p.Hover))).
			OnClick(func() { m.imgBackdrop = (m.imgBackdrop + 1) % imgBackdrops }).
			Children(func() { line(tx.FilePreviewImageBackdrop(), kit.FontCaption, s.TextColor(p.Muted), s.MinWidth(0)) })
		live.Show(func() bool { return m.imgSrc != nil }, func() {
			ui.ButtonBase().Key("fp-img-lb-"+d.id).Label(tx.FilePreviewPaneTitle()).Style(s.Width(24), s.Height(24), s.Radius(6), s.NoShrink(true), kit.Hovered(s.Background(p.Hover))).
				OnClick(func() { d.ex.host.OpenImagePreview(d.fp.pictureView()) }).
				Children(func() { kit.ZoomIcon.StandardView(p.Muted) })
		})
	})
}
