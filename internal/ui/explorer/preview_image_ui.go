package explorer

import (
	"context"
	"fmt"
	"math"
	"os"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/locales"
)

const (
	imgBackdropSubtle uint8 = iota
	imgBackdropChecker
	imgBackdropDark
	imgBackdropLight
)

func imageZoomClamp(z float32) float32 {
	if z < 0.25 {
		return 0.25
	}
	if z > 4.0 {
		return 4.0
	}
	return z
}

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

func (ex *Controller) renderFilePreviewImageBody(c *ui.Context, p kit.Palette, blk *BlockRef, fp *filePreviewPane, paneW float32) {
	tx := ex.host.Tx(c)
	viewW := fp.mediaView.imgViewport.Bounds(c).W
	viewH := fp.mediaView.imgViewport.Bounds(c).H
	if viewW <= 0 {
		viewW = max(float32(160), paneW)
	}
	if viewH <= 0 {
		if blk != nil && blk.LastBoundsH > 0 {
			viewH = max(float32(180), blk.LastBoundsH-90)
		} else if _, winH := c.Size(); winH > 0 {
			viewH = max(float32(180), winH-160)
		} else {
			viewH = 360
		}
	}

	imgW, imgH := float32(fp.mediaView.imgW), float32(fp.mediaView.imgH)
	if imgW <= 0 || imgH <= 0 {
		imgW, imgH = ui.ImageSize(fp.mediaView.imgSrc)
	}
	if imgW <= 0 || imgH <= 0 {
		imgW, imgH = 320, 240
	}

	availW := max(float32(64), viewW-36)
	availH := max(float32(64), viewH-64)
	fitScale := min(availW/imgW, availH/imgH)
	if fitScale > 1 {
		fitScale = 1
	}
	activeScale := fitScale
	if fp.mediaView.imgZoom > 0 {
		activeScale = fp.mediaView.imgZoom
	}
	drawW := max(float32(1), float32(math.Round(float64(imgW*activeScale))))
	drawH := max(float32(1), float32(math.Round(float64(imgH*activeScale))))

	ex.lookCloser(fp, drawW)

	stageBg := p.SurfaceSubtle
	switch fp.mediaView.imgBackdrop {
	case imgBackdropDark:
		stageBg = ui.RGB(18, 20, 24)
	case imgBackdropLight:
		stageBg = ui.RGB(246, 247, 249)
	case imgBackdropChecker:
		stageBg = p.Pane
	}

	ui.Column(c.Key("fp-img-wrap-" + fp.blockID)).Fill().MinHeight(0).MinWidth(0).
		Background(stageBg).Bind(&fp.mediaView.imgViewport).Children(func() {
		sc := ui.ScrollBoth(c.Key("fp-img-scroll-" + fp.blockID)).Fill().Grow(1).MinHeight(0).MinWidth(0).
			TrackScroll(&fp.mediaView.imgScroll)
		sc.Children(func() {
			minRowW := max(viewW, drawW+32)
			minRowH := max(max(float32(64), viewH-44), drawH+32)
			ui.Row(c.Key("fp-img-stage-" + fp.blockID)).MinWidth(minRowW).MinHeight(minRowH).Center().Padding(16).Children(func() {
				src := fp.mediaView.imgSrc
				if src == nil {
					return
				}
				name := kit.RemotePathBase(fp.path)
				card := ui.ButtonBase(c.Key("fp-img-open-"+fp.blockID)).Size(drawW, drawH).
					Radius(6).Border(0.5, p.Border.Alpha(0.7)).Label(name).Cursor(ui.CursorZoomIn)
				if fp.mediaView.imgBackdrop == imgBackdropChecker {
					card.Background(ui.RGB(218, 222, 228))
				}
				card.Children(func() {
					ui.Image(c, src).Fill().Radius(5)
				})
				ex.host.AttachContextMenu(c, p, card, "fp-img-menu-"+fp.blockID, name, func() []kit.ActionSheetItem { return ex.saveItems(fp) })
				if card.DoubleClicked() {
					if fp.mediaView.imgZoom == 0 {
						fp.mediaView.imgZoom = 1.0
					} else {
						fp.mediaView.imgZoom = 0
						fp.mediaView.imgScroll = ui.ScrollState{}
					}
				} else if card.Clicked() && fp.mediaView.imgZoom == 0 {
					ex.host.OpenImagePreview(fp.pictureView())
				}
			})
		})

		ex.renderImagePreviewControlsBar(c, p, tx, fp, activeScale)
		kit.BackSwipeSideways(c, "fp-img-back-"+fp.blockID, &fp.mediaView.imgScroll)
	})
}

func (ex *Controller) renderImagePreviewControlsBar(c *ui.Context, p kit.Palette, tx locales.Messages, fp *filePreviewPane, activeScale float32) {
	pct := int(math.Round(float64(activeScale * 100)))
	ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(p.Border.Alpha(0.7))
	ui.Row(c.Key("fp-img-bar-"+fp.blockID)).FillWidth().Height(34).Shrink(0).Padding(0, 12).Gap(6).
		AlignItems(ui.Center).Background(p.SurfaceRaised).Children(func() {
		explorerToolIconBtn(c, explorerToolBtnOpts{
			p: p, key: "fp-img-zout-" + fp.blockID, icon: kit.ZoomOutIcon, label: tx.FilePreviewImageZoomOut(),
			disableMotion: ex.host.MotionDisabled(c),
			onClick: func() {
				cur := activeScale
				fp.mediaView.imgZoom = imageZoomClamp(cur / 1.25)
			},
		})
		ui.Text(c, fmt.Sprintf("%d%%", pct)).Font(ex.host.MonoFontFamily()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).
			TextColor(p.Text).FontFeatures("tnum").SingleLine().MinWidth(38).TextAlign(ui.Center)
		explorerToolIconBtn(c, explorerToolBtnOpts{
			p: p, key: "fp-img-zin-" + fp.blockID, icon: kit.ZoomInIcon, label: tx.FilePreviewImageZoomIn(),
			disableMotion: ex.host.MotionDisabled(c),
			onClick: func() {
				cur := activeScale
				fp.mediaView.imgZoom = imageZoomClamp(cur * 1.25)
			},
		})
		explorerToolIconBtn(c, explorerToolBtnOpts{
			p: p, key: "fp-img-fit-" + fp.blockID, icon: kit.RDScaleFitIcon, label: tx.FilePreviewImageFit(),
			active: fp.mediaView.imgZoom == 0, disableMotion: ex.host.MotionDisabled(c),
			onClick: func() {
				fp.mediaView.imgZoom = 0
				fp.mediaView.imgScroll = ui.ScrollState{}
			},
		})
		explorerToolIconBtn(c, explorerToolBtnOpts{
			p: p, key: "fp-img-100-" + fp.blockID, icon: kit.RDScaleActualIcon, label: tx.FilePreviewImageActual(),
			active: math.Abs(float64(fp.mediaView.imgZoom-1.0)) < 0.01, disableMotion: ex.host.MotionDisabled(c),
			onClick: func() { fp.mediaView.imgZoom = 1.0 },
		})

		ui.Box(c).Grow(1)

		bgBtn := ui.ButtonBase(c.Key("fp-img-bg-"+fp.blockID)).Height(22).Padding(0, 8).Radius(6).
			Center().Shrink(1).MinWidth(0).Border(0.5, p.Border).Label(tx.FilePreviewImageBackdrop()).Tooltip(tx.FilePreviewImageBackdrop())
		if bgBtn.Hovered() {
			bgBtn.Background(p.Hover)
		}
		bgBtn.Children(func() {
			ui.Text(c, tx.FilePreviewImageBackdrop()).FontSize(kit.FontCaption).TextColor(p.Muted).SingleLine().Ellipsis("…").MinWidth(0)
		})
		bgBtn.OnClick(func() {
			fp.mediaView.imgBackdrop = (fp.mediaView.imgBackdrop + 1) % 4
		})

		if fp.mediaView.imgSrc != nil {
			openFull := ui.ButtonBase(c.Key("fp-img-lb-"+fp.blockID)).Size(24, 24).Radius(6).Center().Shrink(0).Label(tx.FilePreviewPaneTitle())
			if openFull.Hovered() {
				openFull.Background(p.Hover)
			}
			openFull.Children(func() { kit.ZoomIcon.StandardView(c, p.Muted) })
			openFull.OnClick(func() {
				ex.host.OpenImagePreview(fp.pictureView())
			})
		}
	})
}
