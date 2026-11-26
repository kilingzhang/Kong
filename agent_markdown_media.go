package main

import (
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"
	"github.com/egoist/mygo/ui/video"

	"kong/locales"
)

const (
	inlineMediaStatTTL = 2 * time.Second

	// Inline Markdown image preview bounds. Keeps tall mobile screenshots and
	// high-DPI captures scannable inside the reading flow; clicking opens the
	// full-resolution zoomable lightbox.
	inlineMarkdownImageMaxWidth         float32 = 480
	inlineMarkdownImageMaxHeight        float32 = 340
	inlineMarkdownImageCompactMaxWidth  float32 = 320
	inlineMarkdownImageCompactMaxHeight float32 = 260

	// Inline Markdown video preview bounds. Balanced with inline image height
	// while keeping the active playback control bar uncrushed.
	inlineMarkdownVideoMaxWidth         float32 = 480
	inlineMarkdownVideoIdleMaxWidth     float32 = 440
	inlineMarkdownVideoMinActiveWidth   float32 = 320
	inlineMarkdownVideoMaxStageHeight   float32 = 300
	inlineMarkdownVideoMinStageHeight   float32 = 160
	inlineMarkdownVideoIdleStageHeight  float32 = 156
	inlineMarkdownVideoCompactMaxWidth  float32 = 320
	inlineMarkdownVideoCompactMaxHeight float32 = 220
)

// fitMediaBoxSize fits naturalW×naturalH inside maxW×maxH while preserving
// aspect ratio and never upscaling beyond natural dimensions.
func fitMediaBoxSize(naturalW, naturalH, maxW, maxH float32) (float32, float32) {
	if naturalW <= 0 || naturalH <= 0 || maxW <= 0 || maxH <= 0 {
		return 0, 0
	}
	scale := min(float32(1), maxW/naturalW, maxH/naturalH)
	w := max(float32(1), float32(math.Round(float64(naturalW*scale))))
	h := max(float32(1), float32(math.Round(float64(naturalH*scale))))
	return w, h
}

func (a *app) inlineMarkdownImageBounds(c *ui.Context) (maxW, maxH float32) {
	_, winH := c.Size()
	if a != nil && a.viewport.WindowH > 0 {
		winH = a.viewport.WindowH
	}
	if a != nil && a.viewport.IsCompact() {
		maxW = inlineMarkdownImageCompactMaxWidth
		maxH = inlineMarkdownImageCompactMaxHeight
		if winH > 0 {
			maxH = min(maxH, max(float32(160), float32(math.Floor(float64(winH*0.34)))))
		}
		return maxW, maxH
	}
	maxW = inlineMarkdownImageMaxWidth
	maxH = inlineMarkdownImageMaxHeight
	if winH > 0 {
		maxH = min(maxH, max(float32(180), float32(math.Floor(float64(winH*0.44)))))
	}
	return maxW, maxH
}

func (a *app) inlineMarkdownVideoBounds(c *ui.Context) (maxW, maxStageH float32) {
	_, winH := c.Size()
	if a != nil && a.viewport.WindowH > 0 {
		winH = a.viewport.WindowH
	}
	if a != nil && a.viewport.IsCompact() {
		maxW = inlineMarkdownVideoCompactMaxWidth
		maxStageH = inlineMarkdownVideoCompactMaxHeight
		if winH > 0 {
			maxStageH = min(maxStageH, max(float32(140), float32(math.Floor(float64(winH*0.30)))))
		}
		return maxW, maxStageH
	}
	maxW = inlineMarkdownVideoMaxWidth
	maxStageH = inlineMarkdownVideoMaxStageHeight
	if winH > 0 {
		maxStageH = min(maxStageH, max(inlineMarkdownVideoMinStageHeight, float32(math.Floor(float64(winH*0.38)))))
	}
	return maxW, maxStageH
}

func sizeInlineMarkdownVideoCard(vw, vh int, maxW, maxStageH float32) (cardW, stageH float32) {
	if maxW <= 0 {
		maxW = inlineMarkdownVideoMaxWidth
	}
	if maxStageH <= 0 {
		maxStageH = inlineMarkdownVideoMaxStageHeight
	}
	minCardW := min(maxW, inlineMarkdownVideoMinActiveWidth)
	minStageH := min(maxStageH, inlineMarkdownVideoMinStageHeight)
	if vw <= 0 || vh <= 0 {
		cardW = min(maxW, inlineMarkdownVideoIdleMaxWidth)
		stageH = min(maxStageH, max(minStageH, float32(math.Round(float64(cardW*9/16)))))
		return cardW, stageH
	}
	w, h := float32(vw), float32(vh)
	scale := min(maxW/w, maxStageH/h)
	fitW := float32(math.Round(float64(w * scale)))
	fitH := float32(math.Round(float64(h * scale)))
	cardW = min(maxW, max(minCardW, fitW))
	stageH = min(maxStageH, max(minStageH, fitH))
	return cardW, stageH
}

type agentInlineVideoState struct {
	key     string
	path    string
	modTime time.Time
	player  *ui.VideoPlayer
	muted   bool
	loop    bool
	errMsg  string
}

type agentInlineMediaStat struct {
	exists    bool
	size      int64
	modTime   time.Time
	checkedAt time.Time
}

type markdownMediaKind uint8

const (
	markdownMediaNone markdownMediaKind = iota
	markdownMediaVideo
	markdownMediaAudio
	markdownMediaImage
)

type markdownMediaItem struct {
	kind     markdownMediaKind
	alt      string
	title    string
	rawDest  string
	resolved string
	exists   bool
	size     int64
	modTime  time.Time
}

// resolveMarkdownMediaCandidates resolves a Markdown image/media destination
// (raw path with spaces, percent-encoded path, file:// URL, ~/path, or
// project-relative path) into clean local filesystem candidates filtered by
// matchExt.
func resolveMarkdownMediaCandidates(rawURL, baseDir string, remoteFS bool, matchExt func(string) bool) []string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil
	}
	resolveOne := func(rawPath string) string {
		p := filepath.FromSlash(strings.TrimSpace(rawPath))
		if p == "" {
			return ""
		}
		if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
			if remoteFS {
				suffix := strings.TrimLeft(p[2:], `/\`)
				if suffix == "" {
					return ""
				}
				return "~/" + filepath.ToSlash(filepath.Clean(suffix))
			}
			p = expandHomePath(p)
		} else if !remoteFS {
			p = expandHomePath(p)
		}
		if p == "" {
			return ""
		}
		if filepath.IsAbs(p) {
			return filepath.Clean(p)
		}
		if strings.TrimSpace(baseDir) != "" {
			return filepath.Clean(filepath.Join(baseDir, p))
		}
		return ""
	}

	var rawCandidates []string
	if len(trimmed) >= 5 && strings.EqualFold(trimmed[:5], "file:") {
		u, err := url.Parse(trimmed)
		if err != nil {
			return nil
		}
		if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
			return nil
		}
		p := u.Path
		if p == "" {
			p = u.Opaque
			if strings.Contains(p, "%") {
				if unescaped, uerr := url.PathUnescape(p); uerr == nil && unescaped != "" {
					p = unescaped
				}
			}
		}
		if p != "" {
			rawCandidates = append(rawCandidates, p)
		}
	} else {
		if hasNonFileURLScheme(trimmed) || strings.HasPrefix(trimmed, "//") {
			return nil
		}
		rawCandidates = append(rawCandidates, trimmed)
		if strings.Contains(trimmed, "%") {
			if unescaped, err := url.PathUnescape(trimmed); err == nil && unescaped != trimmed {
				rawCandidates = append(rawCandidates, unescaped)
			}
		}
	}

	out := make([]string, 0, len(rawCandidates))
	for _, rc := range rawCandidates {
		resolved := resolveOne(rc)
		if resolved == "" || (matchExt != nil && !matchExt(resolved)) {
			continue
		}
		dup := false
		for _, prev := range out {
			if prev == resolved {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, resolved)
		}
	}
	return out
}

func (a *app) statInlineMarkdownMedia(path string) agentInlineMediaStat {
	if path == "" || !filepath.IsAbs(path) || strings.HasPrefix(path, "/Volumes/") {
		return agentInlineMediaStat{}
	}
	now := time.Now()
	if a != nil && a.agent.inlineMediaStats != nil {
		if entry, ok := a.agent.inlineMediaStats[path]; ok && now.Sub(entry.checkedAt) < inlineMediaStatTTL {
			return entry
		}
	}
	var entry agentInlineMediaStat
	entry.checkedAt = now
	if info, err := os.Stat(path); err == nil && !info.IsDir() {
		entry.exists = true
		entry.size = info.Size()
		entry.modTime = info.ModTime()
	}
	if a != nil {
		if a.agent.inlineMediaStats == nil {
			a.agent.inlineMediaStats = make(map[string]agentInlineMediaStat, 16)
		} else if len(a.agent.inlineMediaStats) >= 256 {
			clear(a.agent.inlineMediaStats)
		}
		a.agent.inlineMediaStats[path] = entry
	}
	return entry
}

func (a *app) classifyMarkdownMediaDest(rawDest, baseDir string, remoteFS bool) (markdownMediaItem, bool) {
	trimmed := strings.TrimSpace(rawDest)
	if trimmed == "" {
		return markdownMediaItem{}, false
	}
	if len(trimmed) >= 11 && strings.EqualFold(trimmed[:11], "data:audio/") {
		return markdownMediaItem{
			kind:     markdownMediaAudio,
			rawDest:  trimmed,
			resolved: trimmed,
			exists:   true,
		}, true
	}
	if candidates := resolveMarkdownMediaCandidates(trimmed, baseDir, remoteFS, isVideoPreviewExt); len(candidates) > 0 {
		chosen := candidates[0]
		var st agentInlineMediaStat
		if !remoteFS {
			for _, cand := range candidates {
				if cur := a.statInlineMarkdownMedia(cand); cur.exists {
					chosen = cand
					st = cur
					break
				}
			}
		}
		return markdownMediaItem{
			kind:     markdownMediaVideo,
			rawDest:  trimmed,
			resolved: chosen,
			exists:   st.exists,
			size:     st.size,
			modTime:  st.modTime,
		}, true
	}
	if candidates := resolveMarkdownMediaCandidates(trimmed, baseDir, remoteFS, isAudioPreviewExt); len(candidates) > 0 {
		chosen := candidates[0]
		var st agentInlineMediaStat
		if !remoteFS {
			for _, cand := range candidates {
				if cur := a.statInlineMarkdownMedia(cand); cur.exists {
					chosen = cand
					st = cur
					break
				}
			}
		}
		return markdownMediaItem{
			kind:     markdownMediaAudio,
			rawDest:  trimmed,
			resolved: chosen,
			exists:   st.exists,
			size:     st.size,
			modTime:  st.modTime,
		}, true
	}
	return markdownMediaItem{
		kind:    markdownMediaImage,
		rawDest: trimmed,
	}, false
}

func (a *app) extractMarkdownMediaParagraph(d *parser.Document, blockIdx int, baseDir string, remoteFS bool) ([]markdownMediaItem, bool) {
	if d == nil || d.Block(blockIdx).Kind != parser.Paragraph {
		return nil, false
	}
	in := d.Inlines(blockIdx)
	if len(in) == 0 {
		return nil, false
	}
	var items []markdownMediaItem
	for k := 0; k < len(in); k = in[k].Next {
		n := &in[k]
		switch n.Kind {
		case parser.Image:
			if n.Pending {
				return nil, false
			}
			alt := strings.TrimSpace(parser.PlainText(in[k+1 : n.Next]))
			item, _ := a.classifyMarkdownMediaDest(n.Dest, baseDir, remoteFS)
			item.alt = alt
			item.title = n.Title
			items = append(items, item)
		case parser.SoftBreak, parser.LineBreak:
		case parser.Text:
			if strings.TrimSpace(n.Text) != "" {
				return nil, false
			}
		default:
			return nil, false
		}
	}
	if len(items) == 0 {
		return nil, false
	}
	return items, true
}

func (a *app) closeInlineMarkdownVideo() {
	if a == nil {
		return
	}
	iv := &a.agent.inlineVideo
	if a.agent.videoPreview.open && a.agent.videoPreview.borrowedInline && a.agent.videoPreview.player == iv.player {
		a.agent.videoPreview.borrowedInline = false
		a.closeVideoPreview()
	}
	if iv.player != nil {
		iv.player.Close()
		iv.player = nil
	}
	iv.key = ""
	iv.path = ""
	iv.modTime = time.Time{}
	iv.errMsg = ""
}

func (a *app) pauseInlineMarkdownVideo() {
	if a == nil {
		return
	}
	if a.agent.inlineVideo.player != nil && a.agent.inlineVideo.player.Playing() {
		a.agent.inlineVideo.player.Pause()
	}
}

func (a *app) toggleInlineMarkdownVideo(cardKey, path string, modTime time.Time) {
	if a == nil || path == "" {
		return
	}
	iv := &a.agent.inlineVideo
	if iv.key == cardKey && iv.path == path && iv.player != nil && iv.modTime.Equal(modTime) {
		if iv.player.Playing() {
			iv.player.Pause()
		} else {
			a.agentStopAudioPlayback()
			a.pauseAllVideoPreviews()
			iv.player.Play()
		}
		a.invalidateAllWindows()
		return
	}

	a.agentStopAudioPlayback()
	a.pauseAllVideoPreviews()
	a.closeInlineMarkdownVideo()

	iv.key = cardKey
	iv.path = path
	iv.modTime = modTime
	if !a.runtimeReady {
		iv.errMsg = ""
		return
	}
	var (
		player *ui.VideoPlayer
		err    error
	)
	if strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
		player, err = video.OpenURL(path)
	} else {
		player, err = video.Open(path)
	}
	if err != nil {
		iv.errMsg = err.Error()
		a.invalidateAllWindows()
		return
	}
	player.SetMuted(iv.muted)
	player.SetLoop(iv.loop)
	iv.player = player
	iv.errMsg = ""
	player.Play()
	a.invalidateAllWindows()
}

func (a *app) configureMarkdownMediaBlock(opts *markdown.Options, serverID, sourceBlockID, baseDir string, remoteFS bool) {
	if opts == nil {
		return
	}
	sid := normalizeServerID(serverID)
	remoteMedia := remoteFS && !a.canOpenInLocalHostShell(sid)
	opts.Block = func(mc *ui.Context, d *parser.Document, i int) bool {
		items, ok := a.extractMarkdownMediaParagraph(d, i, baseDir, remoteMedia)
		if !ok {
			return false
		}
		t := mc.Theme()
		p := a.themePalette(t.Dark, uiColors(t.Dark))
		tones := a.agentChatTones(t, p)
		tx := a.tx(mc)
		hasRichMedia := false
		for _, item := range items {
			if item.kind != markdownMediaImage {
				hasRichMedia = true
				break
			}
		}
		renderItems := func() {
			for idx, item := range items {
				keyDest := item.resolved
				if keyDest == "" {
					keyDest = item.rawDest
				}
				cardKey := sourceBlockID + "|" + strconv.Itoa(i) + "|" + strconv.Itoa(idx) + "|" + keyDest
				switch item.kind {
				case markdownMediaVideo:
					a.renderInlineMarkdownVideoCard(mc, t, p, tones, tx, sid, sourceBlockID, baseDir, remoteMedia, cardKey, item)
				case markdownMediaAudio:
					a.renderInlineMarkdownAudioCard(mc, t, p, tones, tx, sid, sourceBlockID, baseDir, remoteMedia, cardKey, item)
				case markdownMediaImage:
					thumb := a.agentLoadMarkdownImage(sid, baseDir, item.rawDest)
					if thumb != nil && thumb.ok && thumb.src != nil {
						label := item.alt
						if label == "" {
							label = filepath.Base(item.rawDest)
						}
						w, h := ui.ImageSize(thumb.src)
						maxW, maxH := a.inlineMarkdownImageBounds(mc)
						dispW, dispH := fitMediaBoxSize(w, h, maxW, maxH)
						radius := float32(8)
						if dispW > 0 && dispH > 0 {
							radius = min(float32(8), max(float32(3), min(dispW, dispH)*0.2))
						}
						img := ui.Image(mc.Key("md-img-open-"+cardKey), thumb.src).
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
							a.openImagePreviewFromThumb(label, thumb, nil)
						}
						continue
					}
					label := item.alt
					if label == "" {
						label = filepath.Base(item.rawDest)
					}
					isLoading := thumb != nil && thumb.loading
					ph := ui.Row(mc.Key("md-img-ph-"+cardKey)).Padding(6, 10).Radius(6).Gap(6).AlignItems(ui.Center).
						Background(tones.CardBg).Border(0.5, tones.CardBorder)
					ph.Role(ui.RoleImage).Label(item.alt)
					if !isLoading {
						ph.Cursor(ui.CursorPointer)
						if ph.Hovered() {
							ph.Background(p.Hover)
						}
						if ph.Clicked() {
							a.agentRetryMarkdownImage(sid, baseDir, item.rawDest)
							mc.Services().Invalidate()
						}
					}
					ph.Children(func() {
						if isLoading {
							statusWorkingIcon.standardView(mc, tones.Secondary).Shrink(0)
						}
						ui.Text(mc, label).FontSize(12).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
					})
				}
			}
		}
		if hasRichMedia {
			ui.Column(mc.Key("md-media-block-" + sourceBlockID + "-" + strconv.Itoa(i))).
				FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Children(renderItems)
		} else {
			ui.Row(mc.Key("md-media-block-" + sourceBlockID + "-" + strconv.Itoa(i))).
				Wrap().Gap(8).AlignSelf(ui.Stretch).AlignItems(ui.Center).Justify(ui.Center).Children(renderItems)
		}
		return true
	}
}

func (a *app) renderInlineMarkdownVideoCard(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages,
	serverID, blockID, baseDir string, remoteFS bool, cardKey string, item markdownMediaItem,
) {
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
		a.openFilePreviewFromBlock(blockID, baseDir, filePreviewTarget{Path: item.resolved, ServerID: serverID})
		c.Services().Invalidate()
	}

	// Missing local file: show a clear compact card instead of a broken placeholder chip.
	if !remoteFS && !item.exists {
		card := ui.Row(c.Key("md-video-missing-"+cardKey)).
			Width(440).MaxWidthPercent(100).Padding(10, 12).Radius(12).Gap(10).AlignItems(ui.Center).
			Background(tones.CardBg).Border(0.5, tones.CardBorder)
		card.Children(func() {
			ui.Box(c).Size(32, 32).Radius(8).Center().Shrink(0).
				Background(p.SurfaceRaised).Border(0.5, tones.CardBorder).Children(func() {
				fileVideoIcon.standardView(c, tones.Secondary)
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, title).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…")
				ui.Text(c, tx.FilePreviewNotFoundTitle()+" · "+fileName).FontSize(11).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
			})
		})
		return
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
				fileVideoIcon.standardView(c, p.Accent)
			})
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, title).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…")
				ui.Text(c, fileName).FontSize(11).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
			})
			externalOpenIcon.standardView(c, tones.Secondary).Shrink(0)
		})
		return
	}

	iv := &a.agent.inlineVideo
	if iv.key == cardKey && iv.path == item.resolved && iv.player != nil && !iv.modTime.Equal(item.modTime) {
		a.closeInlineMarkdownVideo()
	}
	isActive := iv.key == cardKey && iv.path == item.resolved && iv.player != nil
	hasErr := iv.key == cardKey && iv.path == item.resolved && iv.errMsg != ""
	disableMotion := a.agentMotionDisabled(c)

	stageBackdrop := ui.RGBA(12, 14, 20, 1)
	if !t.Dark {
		stageBackdrop = ui.RGBA(18, 20, 27, 0.96)
	}

	maxVideoW, maxStageH := a.inlineMarkdownVideoBounds(c)
	cardW := min(maxVideoW, inlineMarkdownVideoIdleMaxWidth)
	stageH := min(inlineMarkdownVideoIdleStageHeight, maxStageH)
	if isActive && iv.player.Err() == nil {
		vw, vh := iv.player.Size()
		cardW, stageH = sizeInlineMarkdownVideoCard(vw, vh, maxVideoW, maxStageH)
	}

	card := ui.Column(c.Key("md-video-card-"+cardKey)).
		Width(cardW).MaxWidthPercent(100).Radius(12).Clip().
		Background(tones.CardBg).Border(0.5, tones.CardBorder)

	card.Children(func() {
		if isActive {
			player := iv.player
			playErr := player.Err()
			if playErr != nil {
				ui.Row(c).FillWidth().Padding(12, 14).Gap(10).AlignItems(ui.Center).Children(func() {
					statusErrorIcon.standardView(c, p.Danger).Shrink(0)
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
			pos := player.Position()
			dur := player.Duration()
			muted := player.Muted()
			loop := player.Loop()
			if !ready || buffering {
				c.After(filePreviewVideoPollDelay)
			}

			stage := ui.ButtonBase(c.Key("md-video-stage-"+cardKey)).
				FillWidth().Height(stageH).Clip().Background(stageBackdrop).
				Label(title)
			openLightbox := func() {
				a.openVideoPreview(title, item.resolved, item.modTime, item.size, blockID, baseDir, player, true, nil)
			}
			inLightbox := a.agent.videoPreview.open && a.agent.videoPreview.player == player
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
					a.agentStopAudioPlayback()
					a.pauseAllVideoPreviews()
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
						rdFullScreenIcon.standardView(c, ui.RGBA(255, 255, 255, 0.72))
						ui.Text(c, tx.MdVideoPreviewTitle()).FontSize(11.5).TextColor(ui.RGBA(255, 255, 255, 0.72)).SingleLine()
					})
				} else if !ready || buffering {
					ui.Column(c).Absolute().Fill().Center().Gap(8).IgnoreInput(true).Children(func() {
						statusWorkingIcon.standardView(c, ui.RGBA(255, 255, 255, 0.85))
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
							agentPlayIcon.standardView(c, ui.RGBA(255, 255, 255, 0.96)).Translate(1, 0)
						})
					})
				}
			})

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
					iconEl := playIcon.standardView(c, playFg)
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
						a.agentStopAudioPlayback()
						a.pauseAllVideoPreviews()
						player.Play()
					}
					c.Services().Invalidate()
				})

				ui.Text(c, formatMediaClock(pos)).Font(a.monoFontFamily()).FontSize(a.scaledCardMonoFont(10.5)).
					TextColor(p.Muted).FontFeatures("tnum").SingleLine().Shrink(0)

				scrub := ui.ButtonBase(c.Key("md-video-scrub-"+cardKey)).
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

				ui.Text(c, formatMediaClock(dur)).Font(a.monoFontFamily()).FontSize(a.scaledCardMonoFont(10.5)).
					TextColor(p.Muted).FontFeatures("tnum").SingleLine().Shrink(0)

				muteLabel := tx.FilePreviewVideoMute()
				if muted {
					muteLabel = tx.FilePreviewVideoUnmute()
				}
				muteBtn := ui.ButtonBase(c.Key("md-video-mute-"+cardKey)).
					Size(26, 26).Radius(6).Center().Shrink(0).Label(muteLabel).Tooltip(muteLabel)
				styleMediaToggle(p, muteBtn, muted)
				muteBtn.Children(func() {
					icon := speakerLoudIcon
					if muted {
						icon = speakerMutedIcon
					}
					icon.standardView(c, p.Muted)
				})
				muteBtn.OnClick(func() {
					iv.muted = !player.Muted()
					player.SetMuted(iv.muted)
				})

				loopBtn := ui.ButtonBase(c.Key("md-video-loop-"+cardKey)).
					Size(26, 26).Radius(6).Center().Shrink(0).Label(tx.FilePreviewVideoLoop()).Tooltip(tx.FilePreviewVideoLoop())
				styleMediaToggle(p, loopBtn, loop)
				loopBtn.Children(func() {
					loopIcon.standardView(c, p.Muted)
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
					rdFullScreenIcon.standardView(c, p.Muted)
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
					externalOpenIcon.standardView(c, p.Muted)
				})
				splitBtn.OnClick(openInSplit)
			})
			return
		}

		// Idle video card (0 AVPlayers allocated until user clicks Play).
		stage := ui.ButtonBase(c.Key("md-video-poster-"+cardKey)).
			FillWidth().Height(stageH).Clip().Background(stageBackdrop).
			Label(tx.FilePreviewVideoPlay() + ": " + title).Tooltip(tx.FilePreviewVideoPlay())
		stage.OnClick(func() {
			if a.runtimeReady {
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
				fileVideoIcon.standardView(c, ui.RGBA(255, 255, 255, 0.84))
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
					agentPlayIcon.standardView(c, ui.RGBA(255, 255, 255, 0.96)).Translate(1, 0)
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
						meta = fmt.Sprintf("%s · %s", fileName, formatByteSize(item.size))
					} else {
						meta = formatByteSize(item.size)
					}
				}
				if hasErr {
					meta = tx.FilePreviewVideoError()
				}
				if meta != "" {
					ui.Text(c, meta).FontSize(11).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
				}
			})

			if hasErr && a.runtimeReady {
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
				rdFullScreenIcon.standardView(c, tones.Secondary)
			})
			fsBtn.OnClick(func() {
				a.openVideoPreview(title, item.resolved, item.modTime, item.size, blockID, baseDir, nil, false, nil)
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
				externalOpenIcon.standardView(c, tones.Secondary)
			})
			splitBtn.OnClick(openInSplit)
		})
	})
}

func (a *app) renderInlineMarkdownAudioCard(
	c *ui.Context, t *ui.Theme, p uiPalette, tones agentTones, tx locales.Messages,
	serverID, blockID, baseDir string, remoteFS bool, cardKey string, item markdownMediaItem,
) {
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
			speakerLoudIcon.standardView(c, tones.Secondary).Shrink(0)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, title).FontSize(12.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…")
				ui.Text(c, tx.FilePreviewNotFoundTitle()+" · "+fileName).FontSize(11).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
			})
		})
		return
	}

	resolvedSrc := a.agentResolvedAudioSource(serverID, item.resolved)
	loadingRemote := a.agentRemoteAudioLoading(serverID, item.resolved)
	active, playing, pos, dur, _ := a.agentAudioPlaybackState(resolvedSrc)
	if (!remoteFS || resolvedSrc != item.resolved || isDataURI) && dur <= 0 {
		if meta := a.agentProbeAudioMeta(resolvedSrc); meta.Duration > 0 {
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
			playIcon = statusWorkingIcon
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
				a.agentToggleAudioPlaybackForServer(serverID, item.resolved)
			})
		}
		playBtn.Children(func() {
			iconEl := playIcon.standardView(c, p.AccentOnSolid)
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
					clockText = agentFormatAudioClock(pos) + " / " + agentFormatAudioClock(dur)
				} else if dur > 0 {
					clockText = agentFormatAudioClock(dur)
				} else if active {
					clockText = agentFormatAudioClock(pos)
				}
				if clockText != "" {
					ui.Text(c, clockText).Font(a.monoFontFamily()).FontSize(10.5).FontFeatures("tnum").
						TextColor(tones.Secondary).SingleLine().Shrink(0)
				}
			})

			scrub := ui.ButtonBase(c.Key("md-audio-scrub-"+cardKey)).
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
				a.agentSeekAudioPlayback(float64(px) / float64(b.W))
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
				externalOpenIcon.standardView(c, tones.Secondary)
			})
			splitBtn.OnClick(func() {
				a.openFilePreviewFromBlock(blockID, baseDir, filePreviewTarget{Path: item.resolved, ServerID: serverID})
				c.Services().Invalidate()
			})
		}
	})
}
