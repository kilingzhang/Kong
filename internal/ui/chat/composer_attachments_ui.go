package chat

import (
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	voiceui "kong/internal/ui/chat/voice"
	"kong/internal/ui/kit"
	"kong/locales"
	"math"
	"net/url"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

func renderAgentHighlightedFilePath(c *ui.Context, p kit.Palette, tones kit.AgentTones, path string, indices []int) {
	if len(indices) == 0 {
		ui.Text(c, path).FontSize(12.5).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		return
	}
	runes := []rune(path)
	if len(runes) == 0 {
		return
	}
	sorted := append([]int(nil), indices...)
	sort.Ints(sorted)
	hitPos := make(map[int]bool, len(sorted))
	for _, idx := range sorted {
		if idx >= 0 && idx < len(runes) {
			hitPos[idx] = true
		}
	}
	spans := make([]ui.Span, 0, 8)
	curStart := 0
	curHit := hitPos[0]
	for i := 1; i <= len(runes); i++ {
		if i < len(runes) && hitPos[i] == curHit {
			continue
		}
		seg := string(runes[curStart:i])
		if curHit {
			spans = append(spans, ui.Span{Text: seg, Size: 12.5, Weight: 600, Color: p.Accent})
		} else {
			spans = append(spans, ui.Span{Text: seg, Size: 12.5, Weight: 400, Color: tones.Secondary})
		}
		curStart = i
		if i < len(runes) {
			curHit = hitPos[i]
		}
	}
	ui.RichText(c, spans...).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
}

func (a *Controller) AgentScheduleAudioPlaybackRefresh(c *ui.Context, disableMotion bool) {
	if a == nil || c == nil || !a.Host.Voice().HasActiveAudioPlayback() {
		return
	}
	interval := 75 * time.Millisecond
	if disableMotion {
		interval = 250 * time.Millisecond
	}
	c.After(interval)
}

func AgentImageDetailShortLabel(tx locales.Messages, detail string) string {
	switch detail {
	case agentproto.ImageDetailLow:
		return tx.AgentImageDetailLow()
	case agentproto.ImageDetailHigh:
		return tx.AgentImageDetailHigh()
	case agentproto.ImageDetailOriginal:
		return tx.AgentImageDetailOriginal()
	default:
		return tx.AgentImageDetailAuto()
	}
}

func AgentMediaItemSource(m agentproto.MediaInput) string {
	return kit.FirstNonEmptyString(strings.TrimSpace(m.Path), strings.TrimSpace(m.URL))
}

func AgentMediaIsHTTPURL(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}

func AgentMediaDisplayName(tx locales.Messages, m agentproto.MediaInput) string {
	switch m.Kind {
	case agentproto.MediaKindLocalImage, agentproto.MediaKindImage:
		if m.Path != "" {
			base := filepath.Base(m.Path)
			if strings.HasPrefix(base, "paste-") || strings.HasPrefix(base, "pasted-") {
				return tx.AgentPastedImageLabel()
			}
			return kit.FirstNonEmptyString(strings.TrimSpace(m.Name), base)
		}
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(m.URL)), "data:") {
			return kit.FirstNonEmptyString(strings.TrimSpace(m.Name), tx.AgentPastedImageLabel())
		}
		if name := agentMediaURLDisplayName(m.URL); name != "" && name != "media" {
			return name
		}
		return kit.FirstNonEmptyString(strings.TrimSpace(m.Name), tx.AgentRemoteImageLabel())

	case agentproto.MediaKindLocalAudio, agentproto.MediaKindAudio:
		if m.Path != "" {
			base := filepath.Base(m.Path)
			if strings.HasPrefix(base, "voice-") {
				return tx.AgentVoiceNoteLabel()
			}
			if strings.HasPrefix(base, "pasted-") {
				return tx.AgentPastedAudioLabel()
			}
			return kit.FirstNonEmptyString(strings.TrimSpace(m.Name), base)
		}
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(m.URL)), "data:") {
			return kit.FirstNonEmptyString(strings.TrimSpace(m.Name), tx.AgentPastedAudioLabel())
		}
		if name := agentMediaURLDisplayName(m.URL); name != "" && name != "media" {
			return name
		}
		return kit.FirstNonEmptyString(strings.TrimSpace(m.Name), tx.AgentRemoteAudioLabel())

	default:
		src := AgentMediaItemSource(m)
		return kit.FirstNonEmptyString(strings.TrimSpace(m.Name), filepath.Base(src), src)
	}
}

type UserMessageLocation struct {
	BlockID     string
	ProjectRoot string
	ServerID    string
}

func (a *Controller) AgentMessageLocation(blockID, projectRoot string) UserMessageLocation {
	return UserMessageLocation{blockID, projectRoot, a.Host.BlockWorkspaceServerIDByID(blockID)}
}

func (a *Controller) AgentOpenMediaSource(location UserMessageLocation, m agentproto.MediaInput) {
	if m.Path != "" {
		a.Host.OpenFilePreviewFromBlock(location.BlockID, location.ProjectRoot, kit.FilePreviewTarget{Path: m.Path, ServerID: location.ServerID})
		return
	}
	if AgentMediaIsHTTPURL(m.URL) {
		a.AgentOpenInternalURL(location.BlockID, location.ServerID, m.URL)
	}
}

func (a *Controller) agentMediaDuration(m agentproto.MediaInput) time.Duration {
	if m.DurationMs > 0 {
		return time.Duration(m.DurationMs) * time.Millisecond
	}
	if m.Path != "" {
		if meta := a.Host.Voice().ProbeAudioMeta(m.Path); meta.Duration > 0 {
			return meta.Duration
		}
	}
	return 0
}

func (a *Controller) AgentAttachTransferData(blkID string, d transfer.Data) (attached bool, textURLs []string, urlSet map[string]bool) {
	hasFiles := false
	if files, err := d.Files(); err == nil && len(files) > 0 {
		hasFiles = true
		a.AgentAttachFiles(blkID, files...)
		attached = true
	}
	if urls, err := d.URLs(); err == nil && len(urls) > 0 {
		filtered := urls
		if hasFiles {
			filtered = make([]string, 0, len(urls))
			for _, raw := range urls {
				if parsed, perr := url.Parse(strings.TrimSpace(raw)); perr == nil && strings.EqualFold(parsed.Scheme, "file") {
					continue
				}
				filtered = append(filtered, raw)
			}
		}
		if len(filtered) > 0 {
			n, leftover := a.agentAttachDroppedURLs(blkID, filtered)
			if n > 0 {
				attached = true
				urlSet = make(map[string]bool, len(filtered))
				for _, u := range filtered {
					urlSet[strings.TrimSpace(u)] = true
				}
				for _, u := range leftover {
					delete(urlSet, strings.TrimSpace(u))
				}
			}
			textURLs = leftover
		}
	}
	return attached, textURLs, urlSet
}

func (a *Controller) handleAgentComposerPaste(c *ui.Context, blk *kit.UIBlock) func(text string) bool {
	return func(text string) bool {
		d := c.Services().ReadClipboardData(transfer.PNG, transfer.FileList, transfer.URIList, transfer.Text)
		if attached, textURLs, urlSet := a.AgentAttachTransferData(blk.ID, d); attached {
			if len(textURLs) > 0 {
				return false
			}
			trimmed := strings.TrimSpace(text)
			if trimmed == "" {
				return true
			}
			if len(urlSet) > 0 {
				allAttachedURLs := true
				for _, field := range strings.Fields(trimmed) {
					if !urlSet[field] {
						allAttachedURLs = false
						break
					}
				}
				if allAttachedURLs {
					return true
				}
			}
			return false
		}
		if pngBytes, err := d.Read(transfer.PNG); err == nil && len(pngBytes) > 0 {
			ownerKey := a.Host.VoiceHostOwnerKey(blk.ID)
			if savedPath, err := a.agentSavePastedImage(ownerKey, pngBytes); err == nil && savedPath != "" {
				a.AgentAttachFiles(blk.ID, savedPath)
				return true
			}
		}
		rawText := text
		if strings.TrimSpace(rawText) == "" {
			if tb, err := d.Read(transfer.Text); err == nil && len(tb) > 0 {
				rawText = string(tb)
			}
		}
		trimmedText := strings.TrimSpace(rawText)
		if len(trimmedText) >= 11 && (strings.EqualFold(trimmedText[:11], "data:image/") || strings.EqualFold(trimmedText[:11], "data:audio/")) {
			if a.agentAttachDataURI(blk.ID, trimmedText) {
				return true
			}
		}
		return false
	}
}

func (a *Controller) handleAgentComposerDrop(c *ui.Context, blkID string, card ui.Element) bool {
	if files := card.DroppedFiles(); len(files) > 0 {
		a.AgentAttachFiles(blkID, files...)
	}
	dropOpts := transfer.DropOptions{
		Formats:    []transfer.Format{transfer.URIList, transfer.FileList},
		Operations: transfer.Copy,
	}
	if drop, ok := ui.DropData(card, dropOpts); ok {
		_, _, _ = a.AgentAttachTransferData(blkID, drop.Data)
	}
	fileOver := card.FileDragOver()
	_, dataOver := ui.DataDragOver(card, dropOpts)
	return fileOver || dataOver
}

func renderAgentComposerDropOverlay(c *ui.Context, p kit.Palette, surf kit.AgentSurfaceSpec, tx locales.Messages, session bool) {
	// Absolute overlays keep the composer height invariant during drag-over.
	ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Radius(15).
		Background(p.Accent.Alpha(0.05)).IgnoreInput(true)
	ui.Row(c).Absolute().Right(12).Top(10).ZIndex(4).
		Padding(3, 9).Radius(99).Gap(5).AlignItems(ui.Center).
		Background(surf.PopoverBg).Border(1, p.Accent.Alpha(0.55)).
		IgnoreInput(true).Children(func() {
		hint := tx.AgentDropFilesHint()
		if session {
			hint = tx.AgentDropSessionHint()
			ui.Image(c, kit.CitationQuoteSVG).Size(14, 14).Shrink(0).TextColor(p.Accent)
		} else {
			kit.AgentPaperclipIcon.StandardView(c, p.Accent).Shrink(0)
		}
		ui.Text(c, hint).FontSize(11).FontWeight(500).TextColor(p.Accent).SingleLine()
	})
}

func renderAgentComposerSkillChips(c *ui.Context, args AgentComposerDeckArgs) {
	p, surf, tx, blk, pv := args.P, args.Surf, args.Tx, args.Blk, args.Pv
	for idx, sk := range pv.SelectedSkills {
		i := idx
		skillName := sk.Name
		ui.Row(c.Key("composer-skill-"+blk.ID+"-"+skillName+"-"+strconv.Itoa(i))).
			Height(26).Padding(0, 4, 0, 8).Radius(7).Gap(5).AlignItems(ui.Center).
			Background(p.Accent.Alpha(0.11)).Border(0.5, p.Accent.Alpha(0.32)).Children(func() {
			ui.Text(c, "$"+skillName).FontSize(11.5).FontWeight(500).TextColor(p.Accent).
				MaxWidth(160).SingleLine().Ellipsis("…")
			rm := ui.ButtonBase(c.Key("composer-skill-rm-"+blk.ID+"-"+strconv.Itoa(i))).
				Size(16, 16).Radius(4).Center().
				Label(tx.AgentRemoveChip() + " $" + skillName).Tooltip(tx.AgentRemoveChip())
			if rm.Pressed() {
				rm.Background(p.Pressed)
			} else if rm.Hovered() {
				rm.Background(surf.RowHover)
			}
			rm.Children(func() { kit.CloseIcon.StandardView(c, p.Accent) })
			rm.OnClick(func() {
				if i >= 0 && i < len(pv.SelectedSkills) {
					pv.SelectedSkills = append(pv.SelectedSkills[:i], pv.SelectedSkills[i+1:]...)
				}
			})
		})
	}
}

func (a *Controller) renderAgentComposerImageChip(c *ui.Context, args AgentComposerDeckArgs, i int, m agentproto.MediaInput, renderRemove func()) {
	p, tones, surf, tx, blk, projectRoot := args.P, args.Tones, args.Surf, args.Tx, args.Blk, args.ProjectRoot
	src := AgentMediaItemSource(m)
	displayName := AgentMediaDisplayName(tx, m)
	thumb := a.Host.ToolCards().LoadImageThumbForBlock(blk.ID, src)
	imageOpen := m.Path != "" || AgentMediaIsHTTPURL(m.URL) || (thumb != nil && thumb.OK && thumb.Src != nil)
	chipH, thumbSize, editBtnSize := float32(34), float32(24), float32(20)
	if a.Host.UseTouchUI(c) {
		chipH, thumbSize, editBtnSize = 42, 28, 30
	}
	ui.Row(c.Key("composer-att-"+blk.ID+"-"+strconv.Itoa(i))).
		Height(chipH).Padding(0, 5, 0, 4).Radius(8).Gap(6).AlignItems(ui.Center).
		Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder).Children(func() {
		openBtn := ui.ButtonBase(c.Key("chip-open-"+blk.ID+"-"+strconv.Itoa(i))).
			Height(chipH-8).Padding(0, 4, 0, 0).Radius(6).Gap(6).AlignItems(ui.Center).
			Grow(1).MinWidth(0).Label(displayName).Disabled(!imageOpen)
		if imageOpen {
			openBtn.Tooltip(tx.AgentPreviewFileTooltip(displayName))
			if openBtn.Pressed() {
				openBtn.Background(p.Pressed)
			} else if openBtn.Hovered() {
				openBtn.Background(surf.RowHover)
			}
			openBtn.OnClick(func() { a.Host.PreviewComposerMedia(blk.ID, projectRoot, i, m, displayName) })
		}
		openBtn.Children(func() {
			if thumb != nil && thumb.Src != nil {
				ui.Image(c, thumb.Src).Size(thumbSize, thumbSize).Radius(5).Fit(ui.Cover).Shrink(0)
			} else {
				ui.Box(c).Size(thumbSize, thumbSize).Radius(5).Center().Shrink(0).
					Background(tones.CardBg).Border(0.5, tones.CardBorder).Children(func() {
					kit.AgentVisionIcon.StandardView(c, tones.Secondary)
				})
			}
			ui.Text(c, displayName).FontSize(11.5).TextColor(p.Text).MaxWidth(150).SingleLine().Ellipsis("…")
		})
		if imageOpen {
			editBtn := ui.ButtonBase(c.Key("chip-edit-"+blk.ID+"-"+strconv.Itoa(i))).
				Size(editBtnSize, editBtnSize).Radius(6).Center().Shrink(0).
				Label(tx.AgentImageEdit() + " " + displayName).Tooltip(tx.AgentImageEdit())
			if editBtn.Pressed() {
				editBtn.Background(p.Pressed)
			} else if editBtn.Hovered() {
				editBtn.Background(surf.RowHover)
			}
			editBtn.Children(func() { kit.WSEditIcon.StandardView(c, tones.Secondary) })
			editBtn.OnClick(func() { a.Host.Media().OpenEditorForComposer(blk.ID, i, m, displayName) })
		}
		renderRemove()
	})
}

func (a *Controller) renderAgentComposerAudioChip(c *ui.Context, args AgentComposerDeckArgs, i int, m agentproto.MediaInput, renderRemove func()) {
	p, tones, surf, tx, blk, projectRoot := args.P, args.Tones, args.Surf, args.Tx, args.Blk, args.ProjectRoot
	src := AgentMediaItemSource(m)
	displayName := AgentMediaDisplayName(tx, m)
	sid := a.Host.BlockWorkspaceServerIDByID(blk.ID)
	resolvedSrc := a.Host.Voice().ResolvedAudioSource(sid, src)
	loadingRemote := a.Host.Voice().RemoteAudioLoading(sid, src)
	active, playing, pos, dur, _ := a.Host.Voice().AudioPlaybackState(resolvedSrc)
	if dur <= 0 {
		dur = a.agentMediaDuration(m)
	}
	canPlay := src != "" && !loadingRemote
	audioChipH, playBtnSz := float32(30), float32(20)
	if a.Host.UseTouchUI(c) {
		audioChipH, playBtnSz = 40, 28
	}
	ui.Row(c.Key("composer-att-"+blk.ID+"-"+strconv.Itoa(i))).
		Height(audioChipH).Padding(0, 5, 0, 5).Radius(8).Gap(6).AlignItems(ui.Center).
		Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder).Children(func() {
		playIcon, playLbl := kit.PlayIcon, tx.AgentAudioPlay()
		if loadingRemote {
			playIcon, playLbl = kit.StatusWorkingIcon, tx.FilePreviewLoading()
		} else if playing {
			playIcon, playLbl = kit.PauseIcon, tx.AgentAudioStop()
		}
		playBtn := ui.ButtonBase(c.Key("chip-play-"+blk.ID+"-"+strconv.Itoa(i))).
			Size(playBtnSz, playBtnSz).Radius(playBtnSz / 2).Center().Shrink(0).
			Background(p.Accent.Alpha(0.14)).Label(playLbl).Tooltip(playLbl).Disabled(!canPlay)
		if canPlay {
			if playBtn.Pressed() {
				playBtn.Background(p.Accent.Alpha(0.28))
			} else if playBtn.Hovered() {
				playBtn.Background(p.Accent.Alpha(0.22))
			}
			playBtn.OnClick(func() { a.Host.Voice().ToggleAudioPlaybackForServer(sid, src) })
		}
		playBtn.Children(func() { playIcon.StandardView(c, p.Accent) })
		kit.AudioWaveIcon.StandardView(c, tones.Secondary).Shrink(0)
		audioOpen := m.Path != "" || AgentMediaIsHTTPURL(m.URL) || strings.HasPrefix(strings.ToLower(strings.TrimSpace(m.URL)), "data:audio/")
		lblBtn := ui.ButtonBase(c.Key("chip-open-"+blk.ID+"-"+strconv.Itoa(i))).
			Height(22).Padding(0, 3).Radius(4).AlignItems(ui.Center).
			Grow(1).MinWidth(0).Label(displayName).Disabled(!audioOpen)
		if audioOpen {
			lblBtn.Tooltip(tx.AgentPreviewFileTooltip(displayName))
			if lblBtn.Hovered() {
				lblBtn.Background(surf.RowHover)
			}
			lblBtn.OnClick(func() { a.Host.PreviewMedia(blk.ID, projectRoot, m, displayName) })
		}
		lblBtn.Children(func() {
			ui.Text(c, displayName).FontSize(11.5).TextColor(p.Text).MaxWidth(150).SingleLine().Ellipsis("…")
		})
		if dur > 0 || active {
			shownClock := kit.FormatAudioClock(dur)
			if active && dur > 0 {
				shownClock = kit.FormatAudioClock(pos) + "/" + kit.FormatAudioClock(dur)
			}
			ui.Text(c, shownClock).FontSize(10.5).FontFeatures("tnum").TextColor(tones.Tertiary).SingleLine().Shrink(0)
		}
		renderRemove()
	})
}

func (a *Controller) renderAgentComposerFileChip(c *ui.Context, args AgentComposerDeckArgs, i int, m agentproto.MediaInput, renderRemove func()) {
	p, tones, surf, tx, blk, projectRoot := args.P, args.Tones, args.Surf, args.Tx, args.Blk, args.ProjectRoot
	displayName := AgentMediaDisplayName(tx, m)
	canOpen := m.Path != "" || AgentMediaIsHTTPURL(m.URL)
	ui.Row(c.Key("composer-att-"+blk.ID+"-"+strconv.Itoa(i))).
		Height(28).Padding(0, 5, 0, 6).Radius(8).Gap(5).AlignItems(ui.Center).
		Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder).Children(func() {
		openBtn := ui.ButtonBase(c.Key("chip-open-"+blk.ID+"-"+strconv.Itoa(i))).
			Height(22).Padding(0, 3).Radius(5).Gap(5).AlignItems(ui.Center).
			Grow(1).MinWidth(0).Label(displayName).Disabled(!canOpen)
		if canOpen {
			openBtn.Tooltip(tx.AgentPreviewFileTooltip(displayName))
			if openBtn.Pressed() {
				openBtn.Background(p.Pressed)
			} else if openBtn.Hovered() {
				openBtn.Background(surf.RowHover)
			}
			openBtn.OnClick(func() { a.Host.PreviewMedia(blk.ID, projectRoot, m, displayName) })
		}
		openBtn.Children(func() {
			kit.AgentPaperclipIcon.StandardView(c, tones.Secondary).Shrink(0)
			ui.Text(c, displayName).FontSize(11.5).TextColor(p.Text).MaxWidth(160).SingleLine().Ellipsis("…")
		})
		renderRemove()
	})
}

func (a *Controller) renderAgentComposerChips(c *ui.Context, args AgentComposerDeckArgs) {
	p, tones, surf, tx, blk, pv := args.P, args.Tones, args.Surf, args.Tx, args.Blk, args.Pv
	media, _ := AgentNormalizeMediaAndAttachments(pv.Media, pv.Attachments)
	if len(pv.SelectedSkills) == 0 && len(media) == 0 {
		return
	}
	ui.Row(c.Key("composer-attachments-" + blk.ID)).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
		renderAgentComposerSkillChips(c, args)
		for idx, item := range media {
			i := idx
			m := item
			displayName := AgentMediaDisplayName(tx, m)
			renderRemove := func() {
				rm := ui.ButtonBase(c.Key("chip-rm-"+blk.ID+"-"+strconv.Itoa(i))).
					Size(18, 18).Radius(4).Center().Shrink(0).
					Label(tx.AgentRemoveAttachment() + " " + displayName).Tooltip(tx.AgentRemoveAttachment())
				if rm.Pressed() {
					rm.Background(p.Pressed)
				} else if rm.Hovered() {
					rm.Background(surf.RowHover)
				}
				rm.Children(func() { kit.CloseIcon.StandardView(c, tones.Tertiary) })
				rm.OnClick(func() { a.agentRemoveMedia(blk.ID, i) })
			}
			switch m.Kind {
			case agentproto.MediaKindLocalImage, agentproto.MediaKindImage:
				a.renderAgentComposerImageChip(c, args, i, m, renderRemove)
			case agentproto.MediaKindLocalAudio, agentproto.MediaKindAudio:
				a.renderAgentComposerAudioChip(c, args, i, m, renderRemove)
			default:
				a.renderAgentComposerFileChip(c, args, i, m, renderRemove)
			}
		}
	})
}

func (a *Controller) renderAgentComposerVoiceAndModalityNotices(
	c *ui.Context, p kit.Palette, surf kit.AgentSurfaceSpec,
	tx locales.Messages, blk *kit.UIBlock, pv *PaneView, effModel string,
) {
	a.Host.Voice().RenderComposerDictationError(c, voiceui.DictationErrorArgs{Palette: p, Surf: surf, Tx: tx, BlockID: blk.ID})
	t := c.Theme()
	tones := a.Host.AgentChatTones(t, p)
	disableMotion := a.Host.AgentMotionDisabled(c)
	compactStack := kit.NoticeCompactStack(c, 0)
	if pv.TriggerUI.MicDenied || pv.TriggerUI.MicDeniedMsg != "" {
		msg := pv.TriggerUI.MicDeniedMsg
		if pv.TriggerUI.MicDenied {
			if msg != "" {
				msg = tx.AgentVoiceMicDenied() + " — " + msg
			} else {
				msg = tx.AgentVoiceMicDenied()
			}
		}
		var banner ui.Element
		if compactStack {
			banner = ui.Column(c.Key("voice-denied-"+blk.ID)).FillWidth().Padding(6, 7, 6, 10).Gap(6)
		} else {
			banner = ui.Row(c.Key("voice-denied-"+blk.ID)).FillWidth().Padding(5, 6, 5, 10).Gap(8).AlignItems(ui.Center)
		}
		style := kit.ApplyNoticeSurface(banner, c, kit.NoticeSurfaceOpts{
			Palette:    p,
			CardBorder: tones.CardBorder,
			BaseBg:     surf.PopoverBg,
			Tone:       kit.NoticeToneWarning,
			Radius:     12,
			Flat:       true,
		})
		renderSettings := func() {
			kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
				Palette:       p,
				CardBorder:    tones.CardBorder,
				Key:           "voice-open-settings-" + blk.ID,
				Label:         tx.AgentVoiceOpenSettings(),
				Tooltip:       tx.AgentVoiceOpenSettings(),
				Variant:       kit.NoticeActionWarningTint,
				DisableMotion: disableMotion,
				OnClick: func() {
					a.Host.Voice().OpenMicSettings()
				},
			})
		}
		renderDismiss := func() {
			dismissSize := float32(22)
			if kit.UsesTouchControls(c) {
				dismissSize = 28
			}
			dismissBtn := ui.ButtonBase(c.Key("voice-denied-dismiss-"+blk.ID)).
				Size(dismissSize, dismissSize).Radius(dismissSize / 2).Center().Shrink(0).
				Label(tx.AgentRemoveChip()).Tooltip(tx.AgentRemoveChip())
			if dismissBtn.Pressed() {
				dismissBtn.Background(p.Pressed)
			} else if kit.TouchHover(c, dismissBtn) {
				dismissBtn.Background(surf.RowHover)
			}
			kit.ApplyTouchPressScale(c, dismissBtn, 0.92, disableMotion)
			dismissBtn.Children(func() {
				kit.CloseIcon.StandardView(c, tones.Secondary)
			})
			dismissBtn.OnClick(func() {
				kit.PlayTouchHapticLight(c)
				pv.TriggerUI.MicDenied = false
				pv.TriggerUI.MicDeniedMsg = ""
			})
		}
		banner.Children(func() {
			if !compactStack {
				kit.MicIcon.StandardView(c, p.WarningOnContainer).Shrink(0)
				ui.Text(c, msg).FontSize(12).TextColor(style.Text).Grow(1).MinWidth(0).Selectable()
				renderSettings()
				renderDismiss()
				return
			}
			ui.Row(c).FillWidth().MinWidth(0).Gap(7).AlignItems(ui.Center).Children(func() {
				kit.MicIcon.StandardView(c, p.WarningOnContainer).Shrink(0)
				ui.Text(c, msg).FontSize(12).TextColor(style.Text).Grow(1).MinWidth(0).Selectable()
				renderDismiss()
			})
			ui.Row(c).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).Justify(ui.End).Wrap().Children(renderSettings)
		})
	}

	modEngine := a.effectivePaneEngine(blk, pv)
	modSID := a.Host.BlockWorkspaceServerID(blk)
	if modSID == gateway.LocalServerID {
		if proj, ok := a.AgentPaneProject(blk); ok && proj.ID != "" {
			modSID, _ = kit.SplitServerEntityID(proj.ID)
		}
	}
	if unsup := a.AgentDraftUnsupportedModalityForEngine(modSID, modEngine, pv, effModel); unsup != "" {
		modWord := tx.AgentModalityImageWord()
		warnIcon := kit.AgentVisionIcon
		if unsup == "audio" {
			modWord = tx.AgentModalityAudioWord()
			warnIcon = kit.AudioWaveIcon
		}
		modelLabel := a.Host.ModelDisplayLabelForEngine(tx, modSID, modEngine, effModel)
		best, hasBest := a.agentFindBestModelWithModalityForEngine(modSID, modEngine, effModel, unsup)
		stacked := hasBest && compactStack
		var banner ui.Element
		if stacked {
			banner = ui.Column(c.Key("modality-warn-" + blk.ID))
		} else {
			banner = ui.Row(c.Key("modality-warn-" + blk.ID))
		}
		dismiss := kit.NoticeDismissAction(banner, struct {
			server, engine, model, modality string
		}{modSID, modEngine, effModel, unsup})
		if dismiss == nil {
			return
		}
		style := kit.ApplyNoticeSurface(banner, c, kit.NoticeSurfaceOpts{
			Palette:    p,
			CardBorder: tones.CardBorder,
			BaseBg:     surf.PopoverBg,
			Tone:       kit.NoticeToneWarning,
			Radius:     12,
			Flat:       true,
		})
		renderSwitch := func() {
			kit.NoticeActionButton(c, kit.NoticeActionButtonOpts{
				Palette:       p,
				CardBorder:    tones.CardBorder,
				Key:           "modality-switch-" + blk.ID,
				Label:         tx.AgentModalitySwitchModel(),
				Tooltip:       tx.AgentModalitySwitchModel(),
				Variant:       kit.NoticeActionWarningTint,
				DisableMotion: disableMotion,
				OnClick: func() {
					a.agentApplyModelOverrideForEngine(tx, modSID, modEngine, pv, best.Model)
					a.AgentRememberComposerSelection(blk, pv)
					a.agentSyncSessionSelectionIfEligible(blk, pv)
				},
			})
		}
		if !stacked {
			banner.FillWidth().Padding(5, 6, 5, 10).Gap(8).AlignItems(ui.Center)
			banner.Children(func() {
				warnIcon.StandardView(c, p.WarningOnContainer).Shrink(0)
				ui.Text(c, tx.AgentModalityMismatch(modelLabel, modWord)).FontSize(12).TextColor(style.Text).Grow(1).MinWidth(0).Selectable()
				if hasBest {
					renderSwitch()
				}
				kit.NoticeCloseButton(c, p, tx.AgentDismissNotice(), tones.Secondary, dismiss)
			})
			return
		}
		banner.FillWidth().Padding(6, 7, 6, 10).Gap(6)
		banner.Children(func() {
			ui.Row(c).FillWidth().MinWidth(0).Gap(7).AlignItems(ui.Center).Children(func() {
				warnIcon.StandardView(c, p.WarningOnContainer).Shrink(0)
				ui.Text(c, tx.AgentModalityMismatch(modelLabel, modWord)).FontSize(12).TextColor(style.Text).Grow(1).MinWidth(0).Selectable()
				kit.NoticeCloseButton(c, p, tx.AgentDismissNotice(), tones.Secondary, dismiss)
			})
			ui.Row(c).FillWidth().MinWidth(0).Gap(6).AlignItems(ui.Center).Justify(ui.End).Wrap().Children(renderSwitch)
		})
	}
}

func (a *Controller) renderAgentVoiceRecordingBar(c *ui.Context, args AgentComposerDeckArgs) {
	p, surf, tones, tx, blk, barHeight, disableMotion :=
		args.P, args.Surf, args.Tones, args.Tx, args.Blk, args.barHeight, args.DisableMotion
	if disableMotion {
		c.After(250 * time.Millisecond)
	} else {
		c.After(voiceui.SampleInterval)
	}
	dark := c.Theme().Dark
	primary, _, tertiary := kit.PixelAccents(dark, p)
	elapsed := a.Host.Voice().VoiceElapsed(blk.ID, c.Now())
	levels := a.Host.Voice().VoiceLevels(blk.ID)

	ui.Box(c.Key("voice-dot-"+blk.ID)).Size(8, 8).Center().Shrink(0).Children(func() {
		kit.RenderPixelStateDot(c, 8, p.Danger, p.Danger.Mix(ui.Hex("#ffffff"), 0.35), true, disableMotion)
	})

	ui.Text(c, kit.FormatAudioClock(elapsed)).FontSize(12).FontWeight(500).
		FontFeatures("tnum").TextColor(p.Text).SingleLine().Shrink(0)

	waveTip := tx.AgentVoiceRecording()
	waveBox := ui.Box(c.Key("voice-wave-" + blk.ID)).Grow(1).MinWidth(24).Height(20).
		Label(waveTip).Tooltip(waveTip)
	waveBox.Draw(func(pt *ui.Painter, r ui.Rect) {
		const barCount = 18
		if r.W <= 2 || r.H <= 2 {
			return
		}
		gap := float32(2)
		barW := (r.W - float32(barCount-1)*gap) / float32(barCount)
		if barW > 3.5 {
			barW = 3.5
		}
		if barW < 1.5 {
			barW = 1.5
		}
		totalW := float32(barCount)*barW + float32(barCount-1)*gap
		startX := r.X + max(0, (r.W-totalW)*0.5)
		midY := r.Y + r.H*0.5
		staticHeights := [18]float32{0.28, 0.45, 0.36, 0.62, 0.50, 0.72, 0.40, 0.58, 0.48, 0.68, 0.38, 0.55, 0.44, 0.64, 0.42, 0.52, 0.34, 0.26}
		offset := len(levels) - barCount
		for i := range barCount {
			amp := levels[offset+i]
			if disableMotion {
				amp = staticHeights[i%len(staticHeights)]
			}
			if amp < 0.08 {
				amp = 0.08
			}
			if amp > 1 {
				amp = 1
			}
			steps := max(1, int(math.Round(float64((3+amp*(r.H-4))/2))))
			bh := float32(steps * 2)
			bx := float32(math.Round(float64(startX + float32(i)*(barW+gap))))
			if bx+barW > r.X+r.W {
				break
			}
			by := float32(math.Round(float64(midY - bh*0.5)))
			if !disableMotion && amp > 0.45 {
				kit.DrawHD2DGlow(pt, bx+barW*0.5, midY, max(float32(8), bh*0.72), primary.Mix(p.Danger, 0.55), kit.MapBoolFloat(dark, 0.28, 0.16))
			}
			col := p.Danger.Mix(primary, 0.32).Alpha(0.84)
			pt.Fill(ui.Rect{X: bx, Y: by, W: barW, H: bh}, col, 0)
			if amp > 0.35 && bh >= 6 {
				capCol := tertiary.Mix(ui.Hex("#ffffff"), 0.32)
				pt.Fill(ui.Rect{X: bx, Y: by, W: barW, H: 2}, capCol, 0)
				pt.Fill(ui.Rect{X: bx, Y: by + bh - 2, W: barW, H: 2}, capCol, 0)
			}
		}
	})

	recBtnH := float32(26)
	recBtnR := float32(7)
	recPadX := float32(10)
	if kit.UsesTouchControls(c) {
		if barHeight <= 0 {
			barHeight = 40
		}
		recBtnH = max(26, min(barHeight-4, float32(32)))
		recBtnR = recBtnH / 2
		recPadX = 12
	}

	cancelBtn := ui.ButtonBase(c.Key("voice-cancel-"+blk.ID)).
		Height(recBtnH).Padding(0, recPadX).Radius(recBtnR).Center().Shrink(0).KeepFocus().
		Background(p.SurfaceRaised).Border(0.5, tones.CardBorder).
		Label(tx.AgentVoiceCancel()).Tooltip(tx.AgentVoiceCancel())
	if cancelBtn.Pressed() {
		cancelBtn.Background(p.Pressed)
	} else if kit.TouchHover(c, cancelBtn) {
		cancelBtn.Background(surf.RowHover)
	}
	kit.ApplyTouchPressScale(c, cancelBtn, 0.95, disableMotion)
	cancelBtn.Children(func() {
		ui.Text(c, tx.AgentVoiceCancel()).FontSize(11.5).FontWeight(500).TextColor(tones.Secondary).SingleLine()
	})
	kit.BindTouchClick(c, cancelBtn, func() {
		a.Host.TouchHapticLight(c)
		a.Host.Voice().CancelVoiceRecord(blk.ID)
	})

	doneBtn := ui.ButtonBase(c.Key("voice-done-"+blk.ID)).
		Height(recBtnH).Padding(0, recPadX).Radius(recBtnR).Center().Shrink(0).KeepFocus().
		Background(p.Accent).Label(tx.AgentVoiceDone()).Tooltip(tx.AgentVoiceDone())
	if doneBtn.Pressed() {
		doneBtn.Background(p.Accent.Alpha(0.85))
	} else if kit.TouchHover(c, doneBtn) {
		doneBtn.Background(p.Accent.Alpha(0.92))
	}
	kit.ApplyTouchPressScale(c, doneBtn, 0.95, disableMotion)
	doneBtn.Children(func() {
		ui.Text(c, tx.AgentVoiceDone()).FontSize(11.5).FontWeight(500).TextColor(p.AccentOnSolid).SingleLine()
	})
	kit.BindTouchClick(c, doneBtn, func() {
		a.Host.TouchHapticMedium(c)
		a.Host.Voice().FinishVoiceRecord(blk.ID)
	})
}

func agentMentionChipDisplay(projectRoot string, m agentproto.MentionInput) (label, tooltip string, target kit.FilePreviewTarget, canOpen bool) {
	name := strings.TrimSpace(m.Name)
	rawPath := strings.TrimSpace(m.Path)
	if name == "" && rawPath != "" {
		if idx := strings.Index(rawPath, "://"); idx > 0 {
			rest := strings.Trim(rawPath[idx+3:], "/")
			if slash := strings.LastIndexByte(rest, '/'); slash >= 0 && slash+1 < len(rest) {
				name = rest[slash+1:]
			} else if rest != "" {
				name = rest
			} else {
				name = rawPath
			}
		} else {
			name = filepath.Base(rawPath)
		}
	}
	if name == "" {
		return "", "", kit.FilePreviewTarget{}, false
	}
	label = "@" + strings.TrimPrefix(name, "@")
	tooltip = rawPath
	if rawPath != "" && !strings.Contains(rawPath, "://") {
		if tgt, ok := kit.ParseFilePreviewTarget(rawPath, projectRoot); ok {
			target = tgt
			canOpen = true
		}
		if rel := kit.RelPath(projectRoot, rawPath); rel != "" {
			tooltip = rel
		}
	}
	return label, tooltip, target, canOpen
}

func (a *Controller) renderAgentUserBubbleBox(c *ui.Context, args agentUserBubbleBoxArgs) {
	tones, p, tx, sv, blockID, projectRoot, item, paneW :=
		args.Tones, args.P, args.Tx, args.Sv, args.BlockID, args.ProjectRoot, args.Item, args.PaneW
	dark := c.Theme().Dark
	bubbleBg := tones.UserBubbleBg
	bubbleBorder := p.Text.Alpha(0.08)
	shadowCol := ui.RGBA(0, 0, 0, 0.045)
	if dark {
		bubbleBorder = p.Text.Alpha(0.11)
		shadowCol = ui.RGBA(0, 0, 0, 0.16)
	} else if a.Host.Material() == 0 {
		bubbleBg = ui.RGBA(255, 255, 255, 0.78)
	} else if p.SurfaceRaised.A > 0 {
		bubbleBg = p.SurfaceRaised
	}
	bubble := ui.Box(c.Key("user-msg-"+agentchat.ItemKey(item))).MaxWidthPercent(80).MaxWidth(a.Host.AgentUserBubbleMaxWidth(paneW)).
		MinWidth(0).Shrink(1).Padding(10, 16).Radius(16).
		Background(bubbleBg).Border(0.75, bubbleBorder)
	if !a.Host.UseTouchUI(c) {
		bubble.Shadow(0, 1, 3, 0, shadowCol)
	}
	a.renderAgentUserMessageBody(c, bubble, agentUserMsgBodyArgs{
		Tones: tones, P: p, Tx: tx, Sv: sv,
		Pv:       args.Pv,
		location: a.AgentMessageLocation(blockID, projectRoot), Item: item,
	})
}
