package main

import (
	"fmt"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	mediaui "kong/internal/ui/chat/media"
	"kong/internal/ui/kit"
	"kong/locales"
	"path/filepath"
	"strings"
	"time"
)

type inlineVideoCardMeta struct {
	t             *ui.Theme
	p             kit.Palette
	tones         agentTones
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
	item          markdownMediaItem
	openInSplit   func()
	remoteFS      bool
	hasErr        bool
	disableMotion bool
}

func (a *app) renderMissingOrRemoteMarkdownVideoCard(c *ui.Context, m inlineVideoCardMeta) bool {
	p, tones, tx := m.p, m.tones, m.tx
	cardKey, title, fileName, remoteFS := m.cardKey, m.title, m.fileName, m.remoteFS
	item, openInSplit := m.item, m.openInSplit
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
				ui.Text(c, title).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…")
				ui.Text(c, tx.FilePreviewNotFoundTitle()+" · "+fileName).FontSize(11).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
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
		card.OnClick(openInSplit)
		card.Children(func() {
			ui.Box(c).Size(32, 32).Radius(8).Center().Shrink(0).
				Background(p.AccentContainer).Children(func() {
				kit.FileVideoIcon.StandardView(c, p.Accent)
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, title).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…")
				ui.Text(c, fileName).FontSize(11).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
			})
			kit.ExternalOpenIcon.StandardView(c, tones.Secondary).Shrink(0)
		})
		return true
	}

	return false
}

func (a *app) renderActiveMarkdownVideoCard(c *ui.Context, m inlineVideoCardMeta, iv *agentInlineVideoState) {
	p, tones, tx := m.p, m.tones, m.tx
	cardKey, title, blockID, baseDir := m.cardKey, m.title, m.blockID, m.baseDir
	stageH, stageBackdrop, item, openInSplit := m.stageH, m.stageBackdrop, m.item, m.openInSplit
	player := iv.player
	playErr := player.Err()
	if playErr != nil {
		ui.Row(c).FillWidth().Padding(12, 14).Gap(10).AlignItems(ui.Center).Children(func() {
			kit.StatusErrorIcon.StandardView(c, p.Danger).Shrink(0)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, title).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…")
				ui.Text(c, tx.FilePreviewVideoError()).FontSize(11).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
			})
			openBtn := ui.ButtonBase(c.Key("md-video-err-split-"+cardKey)).Height(26).Padding(0, 9).Radius(6).Center().
				Background(p.SurfaceRaised).Border(0.5, tones.CardBorder).Label(tx.FilePreviewOpenSplit())
			if openBtn.Hovered() {
				openBtn.Background(p.Hover)
			}
			openBtn.OnClick(openInSplit)
			openBtn.Children(func() {
				ui.Text(c, tx.FilePreviewOpenSplit()).FontSize(11).TextColor(p.Text).SingleLine()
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
		a.media().OpenVideoPreview(mediaui.VideoPreviewOpenOpts{
			Title: title, Path: item.resolved, ModTime: item.modTime, Size: item.size,
			BlockID: blockID, BaseDir: baseDir, Borrowed: player, FromInline: true,
		})
	}
	inLightbox := a.media().IsVideoPlayerInLightbox(player)
	stage.OnClick(func() {
		if inLightbox {
			return
		}
		if !ready {
			return
		}
		if player.Playing() {
			player.Pause()
		} else {
			a.voice().StopAudioPlayback()
			a.explorer().PauseAllVideoPreviews()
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
				ui.Text(c, tx.MdVideoPreviewTitle()).FontSize(11.5).TextColor(ui.RGBA(255, 255, 255, 0.72)).SingleLine()
			})
		} else if !ready || buffering {
			ui.Column(c).Absolute().Fill().Center().Gap(8).IgnoreInput(true).Children(func() {
				kit.StatusWorkingIcon.StandardView(c, ui.RGBA(255, 255, 255, 0.85))
				lbl := tx.FilePreviewVideoLoading()
				if buffering {
					lbl = tx.FilePreviewVideoBuffering()
				}
				ui.Text(c, lbl).FontSize(11.5).TextColor(ui.RGBA(255, 255, 255, 0.78)).SingleLine()
			})
		} else if !playing {
			ui.Box(c).Absolute().Fill().Center().IgnoreInput(true).Children(func() {
				ui.Box(c).Size(44, 44).Radius(22).Center().
					Background(ui.RGBA(12, 14, 20, 0.62)).Border(1, ui.RGBA(255, 255, 255, 0.24)).Children(func() {
					agentPlayIcon.StandardView(c, ui.RGBA(255, 255, 255, 0.96)).Translate(1, 0)
				})
			})
		}
	})

	a.renderActiveMarkdownVideoControls(c, m, iv, openLightbox)
}

func (a *app) renderActiveMarkdownVideoControls(c *ui.Context, m inlineVideoCardMeta, iv *agentInlineVideoState, openLightbox func()) {
	p, tx, cardKey, disableMotion, openInSplit := m.p, m.tx, m.cardKey, m.disableMotion, m.openInSplit
	player := iv.player
	ready := player.Ready()
	playing := player.Playing()
	pos := player.Position()
	dur := player.Duration()
	muted := player.Muted()
	loop := player.Loop()
	controls := ui.Row(c.Key("md-video-controls-"+cardKey)).
		FillWidth().Padding(8, 12).Gap(8).AlignItems(ui.Center)
	controls.Children(func() {
		playLabel := tx.FilePreviewVideoPlay()
		playIcon := agentPlayIcon
		if playing {
			playLabel = tx.FilePreviewVideoPause()
			playIcon = agentPauseIcon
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
				if !disableMotion {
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
				a.voice().StopAudioPlayback()
				a.explorer().PauseAllVideoPreviews()
				player.Play()
			}
			c.Services().Invalidate()
		})

		ui.Text(c, kit.FormatMediaClock(pos)).Font(a.monoFontFamily()).FontSize(a.scaledCardMonoFont(10.5)).
			TextColor(p.Muted).FontFeatures("tnum").SingleLine().Shrink(0)

		scrub := ui.ButtonBase(c.Key("md-video-scrub-" + cardKey)).
			Grow(1).MinWidth(36).Height(20).Radius(6).
			Label(tx.FilePreviewVideoSeek()).Disabled(!ready || dur <= 0)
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
			if scrub.Hovered() || playing {
				kx := r.X + r.W*frac - 4.5
				ky := r.Y + r.H*0.5 - 4.5
				pt.Fill(ui.Rect{X: kx, Y: ky, W: 9, H: 9}, p.Accent, 4.5)
			}
		})
		seekAtPointer := func() {
			if !ready || dur <= 0 {
				return
			}
			b := scrub.LayoutBounds()
			px, _, ok := scrub.PointerPosition()
			if !ok || b.W <= 0 {
				return
			}
			frac := max(0.0, min(1.0, float64(px)/float64(b.W)))
			player.Seek(time.Duration(float64(dur) * frac))
		}
		if _, _, held := scrub.Dragged(); held {
			seekAtPointer()
		}
		scrub.OnClick(seekAtPointer)

		ui.Text(c, kit.FormatMediaClock(dur)).Font(a.monoFontFamily()).FontSize(a.scaledCardMonoFont(10.5)).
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
			iv.muted = !player.Muted()
			player.SetMuted(iv.muted)
		})

		loopBtn := ui.ButtonBase(c.Key("md-video-loop-"+cardKey)).
			Size(26, 26).Radius(6).Center().Shrink(0).Label(tx.FilePreviewVideoLoop()).Tooltip(tx.FilePreviewVideoLoop())
		kit.StyleMediaToggle(p, loopBtn, loop)
		loopBtn.Children(func() {
			kit.LoopIcon.StandardView(c, p.Muted)
		})
		loopBtn.OnClick(func() {
			iv.loop = !player.Loop()
			player.SetLoop(iv.loop)
		})

		fsBtn := ui.ButtonBase(c.Key("md-video-lightbox-"+cardKey)).
			Size(26, 26).Radius(6).Center().Shrink(0).Label(tx.MdVideoPreviewOpen()).Tooltip(tx.MdVideoPreviewOpen())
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
			Size(26, 26).Radius(6).Center().Shrink(0).Label(tx.FilePreviewOpenSplit()).Tooltip(tx.FilePreviewOpenSplit())
		if splitBtn.Pressed() {
			splitBtn.Background(p.Pressed)
		} else if splitBtn.Hovered() {
			splitBtn.Background(p.Hover)
		}
		splitBtn.Children(func() {
			kit.ExternalOpenIcon.StandardView(c, p.Muted)
		})
		splitBtn.OnClick(openInSplit)
	})
}

func (a *app) renderIdleMarkdownVideoCard(c *ui.Context, m inlineVideoCardMeta) {
	p, tones, tx := m.p, m.tones, m.tx
	cardKey, title, fileName, extBadge := m.cardKey, m.title, m.fileName, m.extBadge
	blockID, baseDir, stageH, stageBackdrop := m.blockID, m.baseDir, m.stageH, m.stageBackdrop
	item, hasErr, disableMotion, openInSplit := m.item, m.hasErr, m.disableMotion, m.openInSplit
	// Idle video card (0 AVPlayers allocated until user clicks Play).
	stage := ui.ButtonBase(c.Key("md-video-poster-" + cardKey)).
		FillWidth().Height(stageH).Clip().Background(stageBackdrop).
		Label(tx.FilePreviewVideoPlay() + ": " + title).Tooltip(tx.FilePreviewVideoPlay())
	stage.OnClick(func() {
		if a.winLifecycle.runtimeReady {
			a.toggleInlineMarkdownVideo(cardKey, item.resolved, item.modTime)
		} else {
			openInSplit()
		}
	})
	stage.Children(func() {
		// Format badge at top-left.
		ui.Row(c).Absolute().Left(10).Top(10).Padding(2, 7).Radius(6).Gap(4).AlignItems(ui.Center).
			Background(ui.RGBA(255, 255, 255, 0.10)).Border(0.5, ui.RGBA(255, 255, 255, 0.14)).
			IgnoreInput(true).Children(func() {
			kit.FileVideoIcon.StandardView(c, ui.RGBA(255, 255, 255, 0.84))
			ui.Text(c, extBadge).Font(a.monoFontFamily()).FontSize(10).FontWeight(600).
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
				agentPlayIcon.StandardView(c, ui.RGBA(255, 255, 255, 0.96)).Translate(1, 0)
			})
		})
	})

	footer := ui.Row(c.Key("md-video-footer-"+cardKey)).
		FillWidth().Padding(9, 12).Gap(8).AlignItems(ui.Center)
	footer.Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, title).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…")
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
				ui.Text(c, meta).FontSize(11).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
			}
		})

		if hasErr && a.winLifecycle.runtimeReady {
			extBtn := ui.ButtonBase(c.Key("md-video-ext-"+cardKey)).
				Height(26).Padding(0, 8).Radius(6).Center().Shrink(0).
				Background(p.SurfaceRaised).Border(0.5, tones.CardBorder).
				Label(tx.FilePreviewOpenExternal()).Tooltip(tx.FilePreviewOpenExternal())
			if extBtn.Hovered() {
				extBtn.Background(p.Hover)
			}
			extBtn.Children(func() {
				ui.Text(c, tx.FilePreviewOpenExternal()).FontSize(11).TextColor(p.Text).SingleLine()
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
			a.media().OpenVideoPreview(mediaui.VideoPreviewOpenOpts{
				Title: title, Path: item.resolved, ModTime: item.modTime, Size: item.size,
				BlockID: blockID, BaseDir: baseDir,
			})
		})

		splitBtn := ui.ButtonBase(c.Key("md-video-open-split-"+cardKey)).
			Size(28, 28).Radius(7).Center().Shrink(0).
			Label(tx.FilePreviewOpenSplit()).Tooltip(tx.FilePreviewOpenSplit())
		if splitBtn.Pressed() {
			splitBtn.Background(p.Pressed)
		} else if splitBtn.Hovered() {
			splitBtn.Background(p.Hover)
		}
		splitBtn.Children(func() {
			kit.ExternalOpenIcon.StandardView(c, tones.Secondary)
		})
		splitBtn.OnClick(openInSplit)
	})
}

type inlineMarkdownMediaCardArgs struct {
	t        *ui.Theme
	p        kit.Palette
	tones    agentTones
	tx       locales.Messages
	serverID string
	blockID  string
	baseDir  string
	remoteFS bool
	cardKey  string
	item     markdownMediaItem
}

func (a *app) renderInlineMarkdownVideoCard(c *ui.Context, args inlineMarkdownMediaCardArgs) {
	t, p, tones, tx, serverID, blockID, baseDir, remoteFS, cardKey, item :=
		args.t, args.p, args.tones, args.tx, args.serverID, args.blockID, args.baseDir, args.remoteFS, args.cardKey, args.item
	fileName := filepath.Base(item.resolved)
	title := item.alt
	if title == "" {
		title = fileName
	}
	extBadge := strings.ToUpper(strings.TrimPrefix(filepath.Ext(item.resolved), "."))
	if extBadge == "" {
		extBadge = "VIDEO"
	}
	openInSplit := func() {
		a.pauseInlineMarkdownVideo()
		a.explorer().OpenFilePreviewFromBlock(blockID, baseDir, kit.FilePreviewTarget{Path: item.resolved, ServerID: serverID})
		c.Services().Invalidate()
	}
	meta := inlineVideoCardMeta{
		t: t, p: p, tones: tones, tx: tx,
		serverID: serverID, blockID: blockID, baseDir: baseDir,
		cardKey: cardKey, title: title, fileName: fileName, extBadge: extBadge,
		item: item, openInSplit: openInSplit, remoteFS: remoteFS,
	}
	if a.renderMissingOrRemoteMarkdownVideoCard(c, meta) {
		return
	}

	iv := &a.agent.mediaModals.inlineVideo
	if iv.key == cardKey && iv.path == item.resolved && iv.player != nil && !iv.modTime.Equal(item.modTime) {
		a.closeInlineMarkdownVideo()
	}
	isActive := iv.key == cardKey && iv.path == item.resolved && iv.player != nil
	meta.hasErr = iv.key == cardKey && iv.path == item.resolved && iv.errMsg != ""
	meta.disableMotion = a.agentMotionDisabled(c)
	meta.stageBackdrop = ui.RGBA(12, 14, 20, 1)
	if !t.Dark {
		meta.stageBackdrop = ui.RGBA(18, 20, 27, 0.96)
	}
	maxVideoW, maxStageH := a.inlineMarkdownVideoBounds(c)
	cardW := min(maxVideoW, inlineMarkdownVideoIdleMaxWidth)
	meta.stageH = min(inlineMarkdownVideoIdleStageHeight, maxStageH)
	if isActive && iv.player.Err() == nil {
		vw, vh := iv.player.Size()
		cardW, meta.stageH = sizeInlineMarkdownVideoCard(vw, vh, maxVideoW, maxStageH)
	}

	card := ui.Column(c.Key("md-video-card-"+cardKey)).
		Width(cardW).MaxWidthPercent(100).Radius(12).Clip().
		Background(tones.CardBg).Border(0.5, tones.CardBorder)
	card.Children(func() {
		if isActive {
			a.renderActiveMarkdownVideoCard(c, meta, iv)
			return
		}
		a.renderIdleMarkdownVideoCard(c, meta)
	})
}

func (a *app) renderInlineMarkdownAudioCard(c *ui.Context, args inlineMarkdownMediaCardArgs) {
	p, tones, tx, serverID, blockID, baseDir, remoteFS, cardKey, item :=
		args.p, args.tones, args.tx, args.serverID, args.blockID, args.baseDir, args.remoteFS, args.cardKey, args.item
	isDataURI := len(item.resolved) >= 11 && strings.EqualFold(item.resolved[:11], "data:audio/")
	fileName := filepath.Base(item.resolved)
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
				ui.Text(c, title).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…")
				ui.Text(c, tx.FilePreviewNotFoundTitle()+" · "+fileName).FontSize(11).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
			})
		})
		return
	}

	resolvedSrc := a.voice().ResolvedAudioSource(serverID, item.resolved)
	loadingRemote := a.voice().RemoteAudioLoading(serverID, item.resolved)
	active, playing, pos, dur, _ := a.voice().AudioPlaybackState(resolvedSrc)
	if (!remoteFS || resolvedSrc != item.resolved || isDataURI) && dur <= 0 {
		if meta := a.voice().ProbeAudioMeta(resolvedSrc); meta.Duration > 0 {
			dur = meta.Duration
		}
	}
	canPlay := item.resolved != "" && !loadingRemote

	card := ui.Row(c.Key("md-audio-card-"+cardKey)).
		Width(360).MaxWidthPercent(100).Padding(8, 12).Radius(12).Gap(10).AlignItems(ui.Center).
		Background(tones.CardBg).Border(0.5, tones.CardBorder)
	card.Children(func() {
		playIcon := agentPlayIcon
		playLbl := tx.AgentAudioPlay()
		if loadingRemote {
			playIcon = kit.StatusWorkingIcon
			playLbl = tx.FilePreviewLoading()
		} else if playing {
			playIcon = agentPauseIcon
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
				a.voice().ToggleAudioPlaybackForServer(serverID, item.resolved)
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
				ui.Text(c, title).FontSize(12).FontWeight(500).TextColor(p.Text).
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
					ui.Text(c, clockText).Font(a.monoFontFamily()).FontSize(10.5).FontFeatures("tnum").
						TextColor(tones.Secondary).SingleLine().Shrink(0)
				}
			})

			scrub := ui.ButtonBase(c.Key("md-audio-scrub-" + cardKey)).
				FillWidth().Height(14).Radius(4).Label(tx.FilePreviewVideoSeek()).Disabled(!active || dur <= 0)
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
			scrub.OnClick(func() {
				if !active || dur <= 0 {
					return
				}
				b := scrub.LayoutBounds()
				px, _, ok := scrub.PointerPosition()
				if !ok || b.W <= 0 {
					return
				}
				a.voice().SeekAudioPlayback(float64(px) / float64(b.W))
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
				a.explorer().OpenFilePreviewFromBlock(blockID, baseDir, kit.FilePreviewTarget{Path: item.resolved, ServerID: serverID})
				c.Services().Invalidate()
			})
		}
	})
}
