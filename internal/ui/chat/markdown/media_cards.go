package markdown

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"
	"kong/internal/ui/kit"
	"kong/locales"
)

type inlineVideoCardMeta struct {
	t             *ui.Theme
	p             kit.Palette
	tones         Tones
	tx            locales.Messages
	serverID      string
	blockID       string
	baseDir       string
	cardKey       string
	title         string
	fileName      string
	extBadge      string
	stageBackdrop ui.Color
	stageH        float32
	item          mediaItem
	// openElsewhere opens the video in the file preview, or the browser when
	// it is on the web; openLabel says which.
	openElsewhere func()
	openLabel     string
	remoteFS      bool
	hasErr        bool
	disableMotion bool
}

type inlineMediaCardArgs struct {
	t        *ui.Theme
	p        kit.Palette
	tones    Tones
	tx       locales.Messages
	serverID string
	blockID  string
	baseDir  string
	remoteFS bool
	cardKey  string
	item     mediaItem
	// document is the whole document the card is in.
	document func() *parser.Document
	// serverOf returns the computer that has the file of an item in document.
	serverOf func(item mediaItem) (serverID string, pending bool)
	// searching says that serverID may still turn out to be another computer.
	searching bool
	// web is MediaBlockArgs.Web, and openLink opens a link of the document.
	web      bool
	openLink func(dest string)
}

// loadImage loads the image item of a document whose files are on serverID.
func (ctl *Controller) loadImage(item mediaItem, serverID, baseDir string) *ImageThumb {
	if item.web {
		return ctl.host.LoadWebPicture(item.rawDest)
	}
	return ctl.host.LoadMarkdownImage(serverID, baseDir, item.rawDest)
}

func (ctl *Controller) renderInlineImageCard(mc *ui.Context, args inlineMediaCardArgs) {
	p, tones, tx, sid, baseDir, cardKey, item :=
		args.p, args.tones, args.tx, args.serverID, args.baseDir, args.cardKey, args.item
	thumb := ctl.loadImage(item, sid, baseDir)
	if thumb != nil && thumb.OK && thumb.Src != nil {
		w, h := ui.ImageSize(thumb.Src)
		maxW, maxH := ctl.inlineImageBounds(mc)
		dispW, dispH := kit.FitMediaBoxSize(w, h, maxW, maxH)
		radius := float32(8)
		if dispW > 0 && dispH > 0 {
			radius = min(float32(8), max(float32(3), min(dispW, dispH)*0.2))
		}
		img := ui.Image(mc.Key("md-img-open-"+cardKey), thumb.Src).
			Radius(radius).Fit(ui.Contain).Cursor(ui.CursorZoomIn).
			Role(ui.RoleImage).Label(item.alt)
		if dispW > 0 && dispH > 0 {
			img.Width(dispW).MaxWidthPercent(100).MaxHeight(dispH).AspectRatio(w / h)
		} else {
			img.MaxWidth(maxW).MaxHeight(maxH)
		}
		if item.title != "" {
			img.Tooltip(item.title)
		} else {
			img.Tooltip(tx.AgentImagePreviewTitle())
		}
		borderCol := tones.CardBorder
		if img.Hovered() {
			borderCol = p.Accent.Alpha(0.65)
		}
		img.Border(1, borderCol)
		if img.Clicked() {
			ctl.openDocumentImage(args)
		}
		return
	}
	label := imageLabel(item)
	searching := args.searching && thumb != nil && thumb.Failure == kit.ImageFailureMissing
	if thumb != nil && !thumb.Loading && !searching && thumb.Failure != kit.ImageFailureNone {
		ctl.renderFailedImageCard(mc, args, label, thumb.Failure)
		return
	}
	isLoading := searching || thumb != nil && thumb.Loading
	ph := ui.Row(mc.Key("md-img-ph-"+cardKey)).Padding(6, 10).Radius(6).Gap(6).AlignItems(ui.Center).
		Background(tones.CardBg).Border(0.5, tones.CardBorder)
	ph.Role(ui.RoleImage).Label(item.alt)
	ph.Children(func() {
		if isLoading {
			kit.RenderPixelOrbitSpinner(mc, 14, args.t.Dark, p, ctl.host.MotionDisabled(mc))
		}
		ui.Text(mc, label).FontSize(kit.FontLabel).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
	})
}

func imageLabel(item mediaItem) string {
	if item.alt != "" {
		return item.alt
	}
	if name := kit.WebAddressFile(item.rawDest); item.web && name != "" {
		return name
	}
	return kit.RemotePathBase(item.rawDest)
}

// openDocumentImage previews the clicked image among all its document shows.
func (ctl *Controller) openDocumentImage(args inlineMediaCardArgs) {
	d := args.document()
	var images []PreviewImage
	index := -1
	for block := 1; block < d.Len(); block++ {
		items, ok := ctl.extractMediaParagraph(d, block, args.baseDir, args.remoteFS, args.web)
		if !ok {
			continue
		}
		for _, item := range items {
			if item.kind != MediaImage {
				continue
			}
			if index < 0 && item.rawDest == args.item.rawDest && item.alt == args.item.alt {
				index = len(images)
			}
			images = append(images, PreviewImage{Label: imageLabel(item), Load: func() *ImageThumb {
				server, _ := args.serverOf(item)
				return ctl.loadImage(item, server, args.baseDir)
			}})
		}
	}
	if index >= 0 {
		ctl.host.OpenImagePreview(images, index)
	}
}

// renderFailedImageCard says which picture failed and why, and loads it again
// when tapped.
func (ctl *Controller) renderFailedImageCard(mc *ui.Context, args inlineMediaCardArgs, label string, failure kit.ImageFailure) {
	p, tones, tx := args.p, args.tones, args.tx
	reason := failure.Text(tx)
	touch := kit.UsesTouchControls(mc)
	buttonH := float32(28)
	if touch {
		buttonH = 36
	}
	card := ui.ButtonBase(mc.Key("md-img-failed-"+args.cardKey)).
		Width(440).MaxWidthPercent(100).Padding(10, 12).Radius(12).Gap(10).AlignItems(ui.Center).
		Background(tones.CardBg).Border(0.5, tones.CardBorder).
		Label(tx.AgentRetryAction() + ": " + label + ". " + reason)
	if card.Pressed() {
		card.Background(p.Pressed)
	} else if card.Hovered() {
		card.Background(p.Hover)
	}
	card.OnClick(func() {
		if args.item.web {
			ctl.host.RetryWebPicture(args.item.rawDest)
		} else {
			ctl.host.RetryMarkdownImage(args.serverID, args.baseDir, args.item.rawDest)
		}
		mc.Services().Invalidate()
	})
	card.Children(func() {
		ui.Box(mc).Size(32, 32).Radius(8).Center().Shrink(0).
			Background(p.SurfaceRaised).Border(0.5, tones.CardBorder).Children(func() {
			kit.AgentVisionIcon.StandardView(mc, tones.Secondary)
		})
		ui.Column(mc).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(mc, label).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…")
			ui.Text(mc, reason).FontSize(kit.FontCaption).TextColor(tones.Secondary)
		})
		ui.Row(mc).Height(buttonH).Padding(0, 11).Radius(6).Gap(6).Center().Shrink(0).
			Background(p.SurfaceRaised).Border(0.5, p.BorderStrong).Children(func() {
			kit.RefreshIcon.StandardView(mc, p.Text)
			ui.Text(mc, tx.AgentRetryAction()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
		})
	})
}

func (ctl *Controller) renderMissingOrRemoteVideoCard(c *ui.Context, m inlineVideoCardMeta) bool {
	p, tones, tx := m.p, m.tones, m.tx
	cardKey, title, fileName, remoteFS := m.cardKey, m.title, m.fileName, m.remoteFS
	item, openElsewhere := m.item, m.openElsewhere
	// Missing local file: show a clear compact card instead of a broken placeholder chip.
	if !remoteFS && !item.exists {
		card := ui.Row(c.Key("md-video-missing-"+cardKey)).
			Width(440).MaxWidthPercent(100).Padding(10, 12).Radius(12).Gap(10).AlignItems(ui.Center).
			Background(tones.CardBg).Border(0.5, tones.CardBorder)
		card.Children(func() {
			ui.Box(c).Size(32, 32).Radius(8).Center().Shrink(0).
				Background(p.SurfaceRaised).Border(0.5, tones.CardBorder).Children(func() {
				kit.FileVideoIcon.StandardView(c, tones.Secondary)
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, title).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…")
				ui.Text(c, tx.FilePreviewNotFoundTitle()+" · "+fileName).FontSize(kit.FontCaption).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
			})
		})
		return true
	}

	// Remote filesystem video: open in the split file preview on click.
	if remoteFS {
		card := ui.ButtonBase(c.Key("md-video-remote-"+cardKey)).
			Width(440).MaxWidthPercent(100).Padding(10, 12).Radius(12).Gap(10).AlignItems(ui.Center).
			Background(tones.CardBg).Border(0.5, tones.CardBorder).
			Label(title).Tooltip(tx.FilePreviewOpenSplit())
		if card.Pressed() {
			card.Background(p.Pressed)
		} else if card.Hovered() {
			card.Background(p.Hover)
		}
		card.OnClick(openElsewhere)
		card.Children(func() {
			ui.Box(c).Size(32, 32).Radius(8).Center().Shrink(0).
				Background(p.AccentContainer).Children(func() {
				kit.FileVideoIcon.StandardView(c, p.Accent)
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, title).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…")
				ui.Text(c, fileName).FontSize(kit.FontCaption).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
			})
			kit.ExternalOpenIcon.StandardView(c, tones.Secondary).Shrink(0)
		})
		return true
	}

	return false
}

func (ctl *Controller) renderActiveVideoCard(c *ui.Context, m inlineVideoCardMeta, iv *InlineVideoState) {
	p, tones, tx := m.p, m.tones, m.tx
	cardKey, title, blockID, baseDir := m.cardKey, m.title, m.blockID, m.baseDir
	stageH, stageBackdrop, item, openElsewhere := m.stageH, m.stageBackdrop, m.item, m.openElsewhere
	player := iv.Player
	if player.Err() != nil {
		ui.Row(c).FillWidth().Padding(12, 14).Gap(10).AlignItems(ui.Center).Children(func() {
			kit.StatusErrorIcon.StandardView(c, p.Danger).Shrink(0)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, title).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…")
				ui.Text(c, tx.FilePreviewVideoError()).FontSize(kit.FontCaption).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
			})
			openBtn := ui.ButtonBase(c.Key("md-video-err-split-"+cardKey)).Height(26).Padding(0, 9).Radius(6).Center().
				Background(p.SurfaceRaised).Border(0.5, tones.CardBorder).Label(m.openLabel)
			if openBtn.Hovered() {
				openBtn.Background(p.Hover)
			}
			openBtn.OnClick(openElsewhere)
			openBtn.Children(func() {
				ui.Text(c, m.openLabel).FontSize(kit.FontCaption).TextColor(p.Text).SingleLine()
			})
		})
		return
	}

	ready := player.Ready()
	buffering := player.Buffering()
	playing := player.Playing()
	if !ready || buffering {
		c.After(kit.FilePreviewVideoPollDelay)
	}

	stage := ui.ButtonBase(c.Key("md-video-stage-" + cardKey)).
		FillWidth().Height(stageH).Clip().Background(stageBackdrop).
		Label(title)
	openLightbox := func() {
		ctl.host.OpenVideoPreview(VideoPreviewRequest{
			Title: title, Path: item.resolved, ModTime: item.modTime, Size: item.size,
			BlockID: blockID, BaseDir: baseDir, Borrowed: player, FromInline: true,
		})
	}
	inLightbox := ctl.host.IsVideoPlayerInLightbox(player)
	stage.OnClick(func() {
		if inLightbox || !ready {
			return
		}
		if player.Playing() {
			player.Pause()
		} else {
			ctl.host.StopAudioPlayback()
			ctl.host.PauseExplorerVideoPreviews()
			player.Play()
		}
		c.Services().Invalidate()
	})
	if stage.DoubleClicked() && !inLightbox {
		openLightbox()
	}
	stage.Children(func() {
		if !inLightbox {
			ui.Video(c, player).Fill().Fit(ui.Contain)
		}
		if inLightbox {
			ui.Column(c).Absolute().Fill().Center().Gap(8).IgnoreInput(true).Children(func() {
				kit.RDFullScreenIcon.StandardView(c, ui.RGBA(255, 255, 255, 0.72))
				ui.Text(c, tx.MdVideoPreviewTitle()).FontSize(kit.FontLabel).TextColor(ui.RGBA(255, 255, 255, 0.72)).SingleLine()
			})
		} else if !ready || buffering {
			kit.RenderVideoWaiting(c, tx, buffering, "")
		} else if !playing {
			ui.Box(c).Absolute().Fill().Center().IgnoreInput(true).Children(func() {
				ui.Box(c).Size(44, 44).Radius(22).Center().
					Background(ui.RGBA(12, 14, 20, 0.62)).Border(1, ui.RGBA(255, 255, 255, 0.24)).Children(func() {
					kit.PlayIcon.StandardView(c, ui.RGBA(255, 255, 255, 0.96)).Translate(1, 0)
				})
			})
		}
	})

	ctl.renderActiveVideoControls(c, m, iv, openLightbox)
}

func (ctl *Controller) renderActiveVideoControls(c *ui.Context, m inlineVideoCardMeta, iv *InlineVideoState, openLightbox func()) {
	p, tx, cardKey, disableMotion, openElsewhere := m.p, m.tx, m.cardKey, m.disableMotion, m.openElsewhere
	player := iv.Player
	ready := player.Ready()
	playing := player.Playing()
	pos := player.Position()
	dur := player.Duration()
	muted := player.Muted()
	loop := player.Loop()
	mono := ctl.host.MonoFontFamily()
	monoSize := ctl.host.ScaledCardMonoFont(kit.FontCaption)

	controls := ui.Row(c.Key("md-video-controls-"+cardKey)).
		FillWidth().Padding(8, 12).Gap(8).AlignItems(ui.Center)
	controls.Children(func() {
		playLabel := tx.FilePreviewVideoPlay()
		playIcon := kit.PlayIcon
		if playing {
			playLabel = tx.FilePreviewVideoPause()
			playIcon = kit.PauseIcon
		}
		playBg, playFg := p.Accent, p.AccentOnSolid
		if !ready {
			playBg, playFg = p.SurfaceRaised, p.Muted
		}
		playBtn := ui.ButtonBase(c.Key("md-video-play-"+cardKey)).
			Size(28, 28).Radius(14).Center().Shrink(0).
			Background(playBg).Label(playLabel).Tooltip(playLabel).Disabled(!ready)
		if ready {
			if playBtn.Pressed() {
				playBtn.Background(p.Accent.Alpha(0.84))
				if !disableMotion && !kit.UsesTouchControls(c) {
					playBtn.Scale(0.95, 0.95)
				}
			} else if playBtn.Hovered() {
				playBtn.Background(p.Accent.Alpha(0.92))
			}
		}
		playBtn.Children(func() {
			iconEl := playIcon.StandardView(c, playFg)
			if !playing {
				iconEl.Translate(0.5, 0)
			}
		})
		playBtn.OnClick(func() {
			if !ready {
				return
			}
			if player.Playing() {
				player.Pause()
			} else {
				ctl.host.StopAudioPlayback()
				ctl.host.PauseExplorerVideoPreviews()
				player.Play()
			}
			c.Services().Invalidate()
		})

		ui.Text(c, kit.FormatMediaClock(pos)).Font(mono).FontSize(monoSize).
			TextColor(p.Muted).FontFeatures("tnum").SingleLine().Shrink(0)

		scrub := ui.ButtonBase(c.Key("md-video-scrub-" + cardKey)).
			Grow(1).MinWidth(36).Height(20).Radius(6).
			Label(tx.FilePreviewVideoSeek()).Disabled(!ready || dur <= 0)
		scrubbing := kit.BindScrubberDrag(c, scrub, ready && dur > 0, func(frac float64) {
			player.Seek(time.Duration(float64(dur) * frac))
		})
		// The exit transition can paint this scrubber after the element expires.
		showThumb := scrub.Hovered() || playing || scrubbing
		scrub.Draw(func(pt *ui.Painter, r ui.Rect) {
			trackH := float32(4)
			ty := r.Y + (r.H-trackH)*0.5
			pt.Fill(ui.Rect{X: r.X, Y: ty, W: r.W, H: trackH}, p.BorderStrong.Alpha(0.9), 2)
			var frac float32
			if dur > 0 {
				frac = float32(max(0.0, min(1.0, pos.Seconds()/dur.Seconds())))
			}
			if frac > 0 {
				pt.Fill(ui.Rect{X: r.X, Y: ty, W: r.W * frac, H: trackH}, p.Accent, 2)
			}
			if showThumb {
				kx := r.X + r.W*frac - 4.5
				ky := r.Y + r.H*0.5 - 4.5
				pt.Fill(ui.Rect{X: kx, Y: ky, W: 9, H: 9}, p.Accent, 4.5)
			}
		})

		ui.Text(c, kit.FormatMediaClock(dur)).Font(mono).FontSize(monoSize).
			TextColor(p.Muted).FontFeatures("tnum").SingleLine().Shrink(0)

		muteLabel := tx.FilePreviewVideoMute()
		if muted {
			muteLabel = tx.FilePreviewVideoUnmute()
		}
		muteBtn := ui.ButtonBase(c.Key("md-video-mute-"+cardKey)).
			Size(26, 26).Radius(6).Center().Shrink(0).Label(muteLabel).Tooltip(muteLabel)
		kit.StyleMediaToggle(p, muteBtn, muted)
		muteBtn.Children(func() {
			icon := kit.SpeakerLoudIcon
			if muted {
				icon = kit.SpeakerMutedIcon
			}
			icon.StandardView(c, p.Muted)
		})
		muteBtn.OnClick(func() {
			iv.Muted = !player.Muted()
			player.SetMuted(iv.Muted)
		})

		loopBtn := ui.ButtonBase(c.Key("md-video-loop-"+cardKey)).
			Size(26, 26).Radius(6).Center().Shrink(0).Label(tx.FilePreviewVideoLoop()).Tooltip(tx.FilePreviewVideoLoop())
		kit.StyleMediaToggle(p, loopBtn, loop)
		loopBtn.Children(func() {
			kit.LoopIcon.StandardView(c, p.Muted)
		})
		loopBtn.OnClick(func() {
			iv.Loop = !player.Loop()
			player.SetLoop(iv.Loop)
		})

		fsBtn := ui.ButtonBase(c.Key("md-video-lightbox-"+cardKey)).
			Size(26, 26).Radius(7).Center().Shrink(0).Label(tx.MdVideoPreviewOpen()).Tooltip(tx.MdVideoPreviewOpen())
		if fsBtn.Pressed() {
			fsBtn.Background(p.Pressed)
		} else if fsBtn.Hovered() {
			fsBtn.Background(p.Hover)
		}
		fsBtn.Children(func() {
			kit.RDFullScreenIcon.StandardView(c, p.Muted)
		})
		fsBtn.OnClick(openLightbox)

		splitBtn := ui.ButtonBase(c.Key("md-video-split-"+cardKey)).
			Size(26, 26).Radius(6).Center().Shrink(0).Label(m.openLabel).Tooltip(m.openLabel)
		if splitBtn.Pressed() {
			splitBtn.Background(p.Pressed)
		} else if splitBtn.Hovered() {
			splitBtn.Background(p.Hover)
		}
		splitBtn.Children(func() {
			kit.ExternalOpenIcon.StandardView(c, p.Muted)
		})
		splitBtn.OnClick(openElsewhere)
	})
}

func (ctl *Controller) renderIdleVideoCard(c *ui.Context, m inlineVideoCardMeta) {
	p, tones, tx := m.p, m.tones, m.tx
	cardKey, title, fileName, extBadge := m.cardKey, m.title, m.fileName, m.extBadge
	blockID, baseDir, stageH, stageBackdrop := m.blockID, m.baseDir, m.stageH, m.stageBackdrop
	item, hasErr, disableMotion, openElsewhere := m.item, m.hasErr, m.disableMotion, m.openElsewhere
	mono := ctl.host.MonoFontFamily()
	runtimeReady := ctl.host.RuntimeReady()

	// Idle video card (0 AVPlayers allocated until user clicks Play).
	stage := ui.ButtonBase(c.Key("md-video-poster-" + cardKey)).
		FillWidth().Height(stageH).Clip().Background(stageBackdrop).
		Label(tx.FilePreviewVideoPlay() + ": " + title).Tooltip(tx.FilePreviewVideoPlay())
	stage.OnClick(func() {
		if runtimeReady {
			ctl.toggleInlineVideo(cardKey, item.resolved, item.modTime)
		} else {
			openElsewhere()
		}
	})
	stage.Children(func() {
		// Format badge at top-left.
		ui.Row(c).Absolute().Left(10).Top(10).Padding(2, 7).Radius(6).Gap(4).AlignItems(ui.Center).
			Background(ui.RGBA(255, 255, 255, 0.10)).Border(0.5, ui.RGBA(255, 255, 255, 0.14)).
			IgnoreInput(true).Children(func() {
			kit.FileVideoIcon.StandardView(c, ui.RGBA(255, 255, 255, 0.84))
			ui.Text(c, extBadge).Font(mono).FontSize(kit.FontMicro).FontWeight(kit.WeightStrong).
				TextColor(ui.RGBA(255, 255, 255, 0.88)).SingleLine()
		})

		// Centered play affordance.
		ui.Box(c).Fill().Center().IgnoreInput(true).Children(func() {
			playCircleBg := ui.RGBA(255, 255, 255, 0.16)
			if stage.Pressed() {
				playCircleBg = p.Accent.Alpha(0.88)
			} else if stage.Hovered() {
				playCircleBg = p.Accent
			}
			circle := ui.Box(c).Size(48, 48).Radius(24).Center().
				Background(playCircleBg).Border(1, ui.RGBA(255, 255, 255, 0.24))
			if stage.Pressed() && !disableMotion {
				circle.Scale(0.94, 0.94)
			}
			circle.Children(func() {
				kit.PlayIcon.StandardView(c, ui.RGBA(255, 255, 255, 0.96)).Translate(1, 0)
			})
		})
	})

	footer := ui.Row(c.Key("md-video-footer-"+cardKey)).
		FillWidth().Padding(9, 12).Gap(8).AlignItems(ui.Center)
	footer.Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, title).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…")
			meta := fileName
			if item.size > 0 {
				if title != fileName {
					meta = fmt.Sprintf("%s · %s", fileName, kit.FormatByteSize(item.size))
				} else {
					meta = kit.FormatByteSize(item.size)
				}
			}
			if hasErr {
				meta = tx.FilePreviewVideoError()
			}
			if meta != "" {
				ui.Text(c, meta).FontSize(kit.FontCaption).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
			}
		})

		if hasErr && runtimeReady && !item.web {
			extBtn := ui.ButtonBase(c.Key("md-video-ext-"+cardKey)).
				Height(26).Padding(0, 8).Radius(6).Center().Shrink(0).
				Background(p.SurfaceRaised).Border(0.5, tones.CardBorder).
				Label(tx.FilePreviewOpenExternal()).Tooltip(tx.FilePreviewOpenExternal())
			if extBtn.Hovered() {
				extBtn.Background(p.Hover)
			}
			extBtn.Children(func() {
				ui.Text(c, tx.FilePreviewOpenExternal()).FontSize(kit.FontCaption).TextColor(p.Text).SingleLine()
			})
			extBtn.OnClick(func() {
				go func(pth string) { _ = mygo.Shell.OpenPath(pth) }(item.resolved)
			})
		}

		fsBtn := ui.ButtonBase(c.Key("md-video-open-lightbox-"+cardKey)).
			Size(28, 28).Radius(7).Center().Shrink(0).
			Label(tx.MdVideoPreviewOpen()).Tooltip(tx.MdVideoPreviewOpen())
		if fsBtn.Pressed() {
			fsBtn.Background(p.Pressed)
		} else if fsBtn.Hovered() {
			fsBtn.Background(p.Hover)
		}
		fsBtn.Children(func() {
			kit.RDFullScreenIcon.StandardView(c, tones.Secondary)
		})
		fsBtn.OnClick(func() {
			ctl.host.OpenVideoPreview(VideoPreviewRequest{
				Title: title, Path: item.resolved, ModTime: item.modTime, Size: item.size,
				BlockID: blockID, BaseDir: baseDir,
			})
		})

		splitBtn := ui.ButtonBase(c.Key("md-video-open-split-"+cardKey)).
			Size(28, 28).Radius(7).Center().Shrink(0).
			Label(m.openLabel).Tooltip(m.openLabel)
		if splitBtn.Pressed() {
			splitBtn.Background(p.Pressed)
		} else if splitBtn.Hovered() {
			splitBtn.Background(p.Hover)
		}
		splitBtn.Children(func() {
			kit.ExternalOpenIcon.StandardView(c, tones.Secondary)
		})
		splitBtn.OnClick(openElsewhere)
	})
}

func (ctl *Controller) renderInlineVideoCard(c *ui.Context, args inlineMediaCardArgs) {
	t, p, tones, tx, serverID, blockID, baseDir, remoteFS, cardKey, item :=
		args.t, args.p, args.tones, args.tx, args.serverID, args.blockID, args.baseDir, args.remoteFS, args.cardKey, args.item
	fileName := kit.RemotePathBase(item.resolved)
	if item.web {
		fileName = kit.WebAddressFile(item.resolved)
	}
	title := item.alt
	if title == "" {
		title = fileName
	}
	extBadge := strings.ToUpper(strings.TrimPrefix(kit.RemotePathExt(fileName), "."))
	if extBadge == "" {
		extBadge = "VIDEO"
	}
	openElsewhere, openLabel := func() {
		ctl.PauseInlineVideo()
		ctl.host.OpenFilePreviewFromBlock(blockID, baseDir, item.resolved, serverID)
		c.Services().Invalidate()
	}, tx.FilePreviewOpenSplit()
	if item.web {
		openLabel = tx.AgentOpenURL()
		openElsewhere = func() {
			ctl.PauseInlineVideo()
			if args.openLink != nil {
				args.openLink(item.resolved)
			}
		}
	}
	meta := inlineVideoCardMeta{
		t: t, p: p, tones: tones, tx: tx,
		serverID: serverID, blockID: blockID, baseDir: baseDir,
		cardKey: cardKey, title: title, fileName: fileName, extBadge: extBadge,
		item: item, openElsewhere: openElsewhere, openLabel: openLabel, remoteFS: remoteFS,
	}
	if ctl.renderMissingOrRemoteVideoCard(c, meta) {
		return
	}

	iv := &ctl.InlineVideo
	if iv.Key == cardKey && iv.Path == item.resolved && iv.Player != nil && !iv.ModTime.Equal(item.modTime) {
		ctl.CloseInlineVideo()
	}
	isActive := iv.Key == cardKey && iv.Path == item.resolved && iv.Player != nil
	meta.hasErr = iv.Key == cardKey && iv.Path == item.resolved && iv.ErrMsg != ""
	meta.disableMotion = ctl.host.MotionDisabled(c)
	meta.stageBackdrop = ui.RGBA(12, 14, 20, 1)
	if !t.Dark {
		meta.stageBackdrop = ui.RGBA(18, 20, 27, 0.96)
	}
	maxVideoW, maxStageH := ctl.inlineVideoBounds(c)
	cardW := min(maxVideoW, InlineMarkdownVideoIdleMaxWidth)
	meta.stageH = min(InlineMarkdownVideoIdleStageHeight, maxStageH)
	if isActive && iv.Player.Err() == nil {
		vw, vh := iv.Player.Size()
		cardW, meta.stageH = SizeInlineVideoCard(vw, vh, maxVideoW, maxStageH)
	}

	card := ui.Column(c.Key("md-video-card-"+cardKey)).
		Width(cardW).MaxWidthPercent(100).Radius(12).Clip().
		Background(tones.CardBg).Border(0.5, tones.CardBorder)
	card.Children(func() {
		if isActive {
			ctl.renderActiveVideoCard(c, meta, iv)
			return
		}
		ctl.renderIdleVideoCard(c, meta)
	})
}

func (ctl *Controller) renderInlineAudioCard(c *ui.Context, args inlineMediaCardArgs) {
	p, tones, tx, serverID, blockID, baseDir, remoteFS, cardKey, item :=
		args.p, args.tones, args.tx, args.serverID, args.blockID, args.baseDir, args.remoteFS, args.cardKey, args.item
	isDataURI := len(item.resolved) >= 11 && strings.EqualFold(item.resolved[:11], "data:audio/")
	fileName := kit.RemotePathBase(item.resolved)
	if isDataURI {
		fileName = "audio"
	}
	title := item.alt
	if title == "" {
		title = fileName
	}

	if !remoteFS && !item.exists && !isDataURI {
		ui.Row(c.Key("md-audio-missing-"+cardKey)).
			Width(340).MaxWidthPercent(100).Padding(9, 12).Radius(12).Gap(10).AlignItems(ui.Center).
			Background(tones.CardBg).Border(0.5, tones.CardBorder).Children(func() {
			kit.SpeakerLoudIcon.StandardView(c, tones.Secondary).Shrink(0)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, title).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…")
				ui.Text(c, tx.FilePreviewNotFoundTitle()+" · "+fileName).FontSize(kit.FontCaption).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
			})
		})
		return
	}

	resolvedSrc := ctl.host.ResolvedAudioSource(serverID, item.resolved)
	loadingRemote := ctl.host.RemoteAudioLoading(serverID, item.resolved)
	active, playing, pos, dur := ctl.host.AudioPlaybackState(resolvedSrc)
	if (!remoteFS || resolvedSrc != item.resolved || isDataURI) && dur <= 0 {
		if metaDur := ctl.host.AudioDurationMeta(resolvedSrc); metaDur > 0 {
			dur = metaDur
		}
	}
	canPlay := item.resolved != "" && !loadingRemote
	mono := ctl.host.MonoFontFamily()

	card := ui.Row(c.Key("md-audio-card-"+cardKey)).
		Width(360).MaxWidthPercent(100).Padding(8, 12).Radius(12).Gap(10).AlignItems(ui.Center).
		Background(tones.CardBg).Border(0.5, tones.CardBorder)
	card.Children(func() {
		playIcon := kit.PlayIcon
		playLbl := tx.AgentAudioPlay()
		if loadingRemote {
			playIcon = kit.StatusWorkingIcon
			playLbl = tx.FilePreviewLoading()
		} else if playing {
			playIcon = kit.PauseIcon
			playLbl = tx.AgentAudioStop()
		}
		playBtn := ui.ButtonBase(c.Key("md-audio-play-"+cardKey)).
			Size(30, 30).Radius(15).Center().Shrink(0).
			Background(p.Accent).Label(playLbl).Tooltip(playLbl).Disabled(!canPlay)
		if canPlay {
			if playBtn.Pressed() {
				playBtn.Background(p.Accent.Alpha(0.84))
			} else if playBtn.Hovered() {
				playBtn.Background(p.Accent.Alpha(0.92))
			}
			playBtn.OnClick(func() {
				ctl.host.ToggleAudioPlaybackForServer(serverID, item.resolved)
			})
		}
		playBtn.Children(func() {
			iconEl := playIcon.StandardView(c, p.AccentOnSolid)
			if !playing && !loadingRemote {
				iconEl.Translate(0.5, 0)
			}
		})

		ui.Column(c).Grow(1).MinWidth(0).Gap(5).Children(func() {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, title).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).
					Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
				clockText := ""
				if active && dur > 0 {
					clockText = kit.FormatAudioClock(pos) + " / " + kit.FormatAudioClock(dur)
				} else if dur > 0 {
					clockText = kit.FormatAudioClock(dur)
				} else if active {
					clockText = kit.FormatAudioClock(pos)
				}
				if clockText != "" {
					ui.Text(c, clockText).Font(mono).FontSize(kit.FontCaption).FontFeatures("tnum").
						TextColor(tones.Secondary).SingleLine().Shrink(0)
				}
			})

			scrub := ui.ButtonBase(c.Key("md-audio-scrub-" + cardKey)).
				FillWidth().Height(14).Radius(4).Label(tx.FilePreviewVideoSeek()).Disabled(!active || dur <= 0)
			_ = kit.BindScrubberDrag(c, scrub, active && dur > 0, func(frac float64) {
				ctl.host.SeekAudioPlayback(frac)
			})
			scrub.Draw(func(pt *ui.Painter, r ui.Rect) {
				trackH := float32(3.5)
				ty := r.Y + (r.H-trackH)*0.5
				pt.Fill(ui.Rect{X: r.X, Y: ty, W: r.W, H: trackH}, p.BorderStrong.Alpha(0.85), 2)
				var frac float32
				if active && dur > 0 {
					frac = float32(max(0.0, min(1.0, pos.Seconds()/dur.Seconds())))
				}
				if frac > 0 {
					pt.Fill(ui.Rect{X: r.X, Y: ty, W: r.W * frac, H: trackH}, p.Accent, 2)
				}
			})
		})

		if !isDataURI {
			splitBtn := ui.ButtonBase(c.Key("md-audio-split-"+cardKey)).
				Size(26, 26).Radius(6).Center().Shrink(0).
				Label(tx.FilePreviewOpenSplit()).Tooltip(tx.FilePreviewOpenSplit())
			if splitBtn.Pressed() {
				splitBtn.Background(p.Pressed)
			} else if splitBtn.Hovered() {
				splitBtn.Background(p.Hover)
			}
			splitBtn.Children(func() {
				kit.ExternalOpenIcon.StandardView(c, tones.Secondary)
			})
			splitBtn.OnClick(func() {
				ctl.host.OpenFilePreviewFromBlock(blockID, baseDir, item.resolved, serverID)
				c.Services().Invalidate()
			})
		}
	})
}
