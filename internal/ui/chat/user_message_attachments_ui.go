package chat

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/workbench"
	"kong/locales"
	"strconv"
	"strings"
)

type userMessageBodyRenderCtx struct {
	Tones          kit.AgentTones
	P              kit.Palette
	Tx             locales.Messages
	Sv             *SessionView
	pv             *PaneView
	location       UserMessageLocation
	Item           *AgentRenderItem
	itemKey        string
	sidebarPreview bool
	hideSteerBadge bool
	toBot          bool
	pictures       *messagePictures
}

func (a *Controller) renderUserMessagePhaseBadges(c *ui.Context, mc userMessageBodyRenderCtx) {
	p, tx, item := mc.P, mc.Tx, mc.Item
	if item != nil && item.Phase == "steer" && !mc.hideSteerBadge {
		ui.Row(c).Wrap().Gap(5).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Padding(2, 7).Radius(99).Background(p.Accent.Alpha(0.12)).Children(func() {
				ui.Text(c, tx.AgentSteeredBadge()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Accent).SingleLine()
			})
		})
	}
	a.renderUnmatchedUserMessageChips(c, mc)
}

// renderUserMessagePictures shows the pictures of a message: one in its own
// shape, several as tiles of one size.
func (a *Controller) renderUserMessagePictures(c *ui.Context, mc userMessageBodyRenderCtx) {
	tones, p, tx, itemKey, sidebarPreview, pics := mc.Tones, mc.P, mc.Tx, mc.itemKey, mc.sidebarPreview, mc.pictures
	if len(pics.items) == 0 {
		return
	}
	width := messagePictureRoom(c, mc.pv)
	tileW, tileH, columns := pictureTiles(len(pics.items), width)
	gallery := ui.Row(c.Key("user-img-gallery-" + itemKey)).Wrap().Gap(pictureGap).AlignItems(ui.Center)
	if !sidebarPreview && len(pics.items) > 1 {
		gallery.MaxWidth(float32(columns)*tileW + float32(columns-1)*pictureGap)
	}
	gallery.Children(func() {
		for idx, m := range pics.items {
			label := pics.label(tx, idx)
			thumb := a.Host.ToolCards().LoadImageThumbForServer(a.pictureServer(mc.location, m), AgentMediaItemSource(m))
			hasThumb := thumb != nil && thumb.OK && thumb.Src != nil
			canOpen := m.Path != "" || AgentMediaIsHTTPURL(m.URL) || hasThumb
			key := itemKey + "-" + strconv.Itoa(idx)

			w, h := tileW, tileH
			switch {
			case sidebarPreview:
				w, h = 44, kit.AgentSidebarPreviewControlHeight
			case len(pics.items) == 1 && hasThumb:
				w, h = singlePictureTile(thumb.W, thumb.H, width)
			case len(pics.items) == 1:
				w, h = singlePictureTile(0, 0, width)
			}
			tile := ui.ButtonBase(c.Key("user-att-img-"+key)).
				Size(w, h).MaxWidthPercent(100).MinWidth(0).Radius(10).Clip().Center().
				Background(tones.CardBg).Border(0.5, tones.CardBorder).
				Label(label).Disabled(!canOpen)
			kit.KeepPreviewControlInView(tile, sidebarPreview)
			if canOpen {
				tile.Tooltip(tx.AgentPreviewFileTooltip(label))
				if tile.Pressed() {
					tile.Opacity(0.88)
				}
				tile.OnClick(func() { a.openMessagePicture(mc.location, pics, tx, idx) })
			}
			tile.Children(func() {
				a.renderUserPictureTile(c, mc, tile, userPictureTile{m: m, thumb: thumb, label: label, key: key, width: w})
				if pics.numbered() && !sidebarPreview {
					ui.Box(c).Absolute().Left(5).Top(5).Height(18).MinWidth(18).Padding(0, 5).Radius(9).Center().
						Background(ui.RGBA(0, 0, 0, 0.55)).Children(func() {
						ui.Text(c, strconv.Itoa(idx+1)).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).
							FontFeatures("tnum").TextColor(ui.RGBA(255, 255, 255, 0.95)).SingleLine()
					})
				}
				if !sidebarPreview && m.Detail != "" && m.Detail != agentproto.ImageDetailAuto {
					ui.Box(c).Absolute().Right(5).Bottom(5).Padding(1, 5).Radius(4).
						Background(p.SurfaceRaised.Alpha(0.90)).Border(0.5, p.Border).Children(func() {
						ui.Text(c, AgentImageDetailShortLabel(tx, m.Detail)).FontSize(kit.FontMicro).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
					})
				}
			})
		}
	})
	if pics.comment != "" && !sidebarPreview {
		a.renderUserFileComment(c, p, tones, itemKey+"-picture", pics.comment)
	}
}

type userPictureTile struct {
	m     agentproto.MediaInput
	thumb *AgentThumbEntry
	label string
	key   string
	width float32
}

// renderUserPictureTile fills a tile with its picture, or says what is to come
// or why nothing did.
func (a *Controller) renderUserPictureTile(c *ui.Context, mc userMessageBodyRenderCtx, tile ui.Element, t userPictureTile) {
	tones := mc.Tones
	if t.thumb != nil && t.thumb.Src != nil {
		ui.Image(c, t.thumb.Src).Fill().Fit(ui.Cover)
		if mc.sidebarPreview || !t.thumb.OK {
			return
		}
		if hint := a.Host.AgentProgress(tile, "img-open-hint-"+t.key, tile.Hovered(), c); hint > 0.01 {
			ui.Box(c).Absolute().Right(6).Top(6).Size(22, 22).Radius(11).Center().
				Background(ui.RGBA(0, 0, 0, 0.42)).Opacity(hint).Children(func() {
				kit.ZoomIcon.StandardView(c, ui.RGBA(255, 255, 255, 0.92))
			})
		}
		return
	}
	if mc.sidebarPreview {
		kit.AgentVisionIcon.StandardView(c, tones.Secondary)
		return
	}
	caption := t.label
	if t.thumb != nil && !t.thumb.Loading && t.thumb.Failure != kit.ImageFailureNone {
		caption = t.thumb.Failure.Text(mc.Tx)
	}
	ui.Column(c).Fill().Center().Padding(8).Gap(4).Children(func() {
		kit.AgentVisionIcon.StandardView(c, tones.Secondary)
		ui.Text(c, caption).FontSize(kit.FontCaption).TextColor(tones.Secondary).TextAlign(ui.Center).
			MaxWidth(t.width - 14).MaxLines(2).Ellipsis("…")
	})
}

func (a *Controller) renderUserMessageAudioList(c *ui.Context, mc userMessageBodyRenderCtx, audioItems []agentproto.MediaInput) {
	tones, p, tx, location, itemKey, sidebarPreview := mc.Tones, mc.P, mc.Tx, mc.location, mc.itemKey, mc.sidebarPreview
	if len(audioItems) > 0 {
		ui.Column(c.Key("user-audio-list-" + itemKey)).Gap(6).MinWidth(0).Children(func() {
			waveProfile := [12]float32{0.35, 0.72, 0.50, 0.94, 0.62, 0.85, 0.42, 0.90, 0.58, 0.78, 0.48, 0.36}
			for idx, audItem := range audioItems {
				m := audItem
				src := AgentMediaItemSource(m)
				resolvedSrc := a.Host.Voice().ResolvedAudioSource(location.ServerID, src)
				loadingRemote := a.Host.Voice().RemoteAudioLoading(location.ServerID, src)
				label := AgentMediaDisplayName(tx, m)
				active, playing, pos, dur, _ := a.Host.Voice().AudioPlaybackState(resolvedSrc)
				if dur <= 0 {
					dur = a.agentMediaDuration(m)
				}
				if dur <= 0 && resolvedSrc != "" && resolvedSrc != src {
					if meta := a.Host.Voice().ProbeAudioMeta(resolvedSrc); meta.Duration > 0 {
						dur = meta.Duration
					}
				}
				canPlay := src != "" && !loadingRemote
				canOpen := m.Path != "" || AgentMediaIsHTTPURL(m.URL) ||
					strings.HasPrefix(strings.ToLower(strings.TrimSpace(m.URL)), "data:audio/")

				player := ui.Row(c.Key("user-audio-pill-"+itemKey+"-"+strconv.Itoa(idx))).
					Width(260).MaxWidthPercent(100).Padding(7, 10).Radius(10).Gap(8).AlignItems(ui.Center).
					Background(tones.CardBg).Border(0.5, tones.CardBorder)
				playSize := float32(26)
				if sidebarPreview {
					player.Height(kit.AgentSidebarPreviewControlHeight).Padding(0, 6).Radius(6).Gap(5)
					playSize = 20
				}
				player.Children(func() {
					playIcon := kit.PlayIcon
					playLbl := tx.AgentAudioPlay()
					if loadingRemote {
						playIcon = kit.StatusWorkingIcon
						playLbl = tx.FilePreviewLoading()
					} else if playing {
						playIcon = kit.PauseIcon
						playLbl = tx.AgentAudioStop()
					}
					playBtn := ui.ButtonBase(c.Key("user-audio-play-"+itemKey+"-"+strconv.Itoa(idx))).
						Size(playSize, playSize).Radius(playSize / 2).Center().Shrink(0).
						Background(p.Accent).Label(playLbl).Tooltip(playLbl).Disabled(!canPlay)
					kit.KeepPreviewControlInView(playBtn, sidebarPreview)
					if canPlay {
						if playBtn.Pressed() {
							playBtn.Background(p.Accent.Alpha(0.84))
						} else if playBtn.Hovered() {
							playBtn.Background(p.Accent.Alpha(0.92))
						}
						playBtn.OnClick(func() {
							a.Host.Voice().ToggleAudioPlaybackForServer(location.ServerID, src)
						})
					}
					playBtn.Children(func() {
						playIcon.StandardView(c, p.AccentOnSolid)
					})

					ui.Column(c).Grow(1).MinWidth(0).Gap(4).Children(func() {
						ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
							nameBtn := ui.ButtonBase(c.Key("user-audio-name-" + itemKey + "-" + strconv.Itoa(idx))).
								Grow(1).MinWidth(0).AlignItems(ui.Center).Justify(ui.Start).Radius(4).
								Label(label).Disabled(!canOpen)
							kit.KeepPreviewControlInView(nameBtn, sidebarPreview)
							if canOpen {
								nameBtn.Tooltip(tx.AgentPreviewFileTooltip(label))
								if nameBtn.Hovered() {
									nameBtn.Background(p.Hover)
								}
								nameBtn.OnClick(func() {
									a.Host.PreviewMediaAt(location, m, label)
								})
							}
							nameBtn.Children(func() {
								ui.Text(c, label).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…")
							})

							clockText := ""
							if active && dur > 0 {
								clockText = kit.FormatAudioClock(pos) + " / " + kit.FormatAudioClock(dur)
							} else if dur > 0 {
								clockText = kit.FormatAudioClock(dur)
							} else if active {
								clockText = kit.FormatAudioClock(pos)
							}
							if clockText != "" {
								ui.Text(c, clockText).FontSize(kit.FontCaption).FontFeatures("tnum").TextColor(tones.Secondary).SingleLine().Shrink(0)
							}
						})

						if sidebarPreview {
							return
						}
						var frac float32
						if active && dur > 0 {
							frac = float32(max(0.0, min(1.0, pos.Seconds()/dur.Seconds())))
						}
						waveBtn := ui.ButtonBase(c.Key("user-audio-wave-" + itemKey + "-" + strconv.Itoa(idx))).
							FillWidth().Height(12).Radius(3).Label(label).
							Tooltip(tx.AgentPreviewFileTooltip(label)).Disabled(!canOpen)
						kit.KeepPreviewControlInView(waveBtn, sidebarPreview)
						if canOpen {
							waveBtn.OnClick(func() {
								a.Host.PreviewMediaAt(location, m, label)
							})
						}
						waveBtn.Children(func() {
							ui.Box(c).Fill().Draw(func(pt *ui.Painter, r ui.Rect) {
								n := len(waveProfile)
								gap := float32(2.5)
								barW := (r.W - float32(n-1)*gap) / float32(n)
								if barW > 3.5 {
									barW = 3.5
								}
								if barW < 1.5 {
									barW = 1.5
								}
								midY := r.Y + r.H*0.5
								for b := range n {
									bx := r.X + float32(b)*(barW+gap)
									if bx+barW > r.X+r.W {
										break
									}
									bh := max(float32(3), waveProfile[b]*r.H)
									col := tones.CardBorder
									if active && float32(b)/float32(n) <= frac {
										col = p.Accent
									} else if !active {
										col = tones.Secondary.Alpha(0.38)
									}
									pt.Fill(ui.Rect{X: bx, Y: midY - bh*0.5, W: barW, H: bh}, col, barW*0.5)
								}
							})
						})
					})
				})
			}
		})
	}

}

func (a *Controller) renderUserMessageFileChips(c *ui.Context, mc userMessageBodyRenderCtx, fileItems []agentproto.MediaInput) {
	tones, p, tx, location, itemKey, sidebarPreview := mc.Tones, mc.P, mc.Tx, mc.location, mc.itemKey, mc.sidebarPreview
	if len(fileItems) > 0 {
		ui.Row(c).Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
			for idx, fItem := range fileItems {
				m := fItem
				src := AgentMediaItemSource(m)
				displayName := AgentMediaDisplayName(tx, m)
				canOpen := m.Path != "" || AgentMediaIsHTTPURL(m.URL)
				chipBtn := ui.ButtonBase(c.Key("user-att-chip-"+itemKey+"-"+strconv.Itoa(idx))).
					Height(24).MaxWidthPercent(100).MinWidth(0).Padding(0, 8).Radius(6).Gap(5).AlignItems(ui.Center).
					Background(tones.CardBg).Border(0.5, tones.CardBorder).
					Label(displayName).Disabled(!canOpen)
				kit.KeepPreviewControlInView(chipBtn, sidebarPreview)
				if canOpen {
					chipBtn.Tooltip(tx.AgentPreviewFileTooltip(displayName))
					if chipBtn.Pressed() {
						chipBtn.Background(p.Pressed)
					} else if chipBtn.Hovered() {
						chipBtn.Background(p.Hover)
					}
					chipBtn.OnClick(func() {
						a.AgentOpenMediaSource(location, m)
					})
				}
				chipBtn.Children(func() {
					AgentComposerFileIcon(src).StandardView(c, tones.Secondary).Shrink(0)
					ui.Text(c, displayName).FontSize(kit.FontCaption).TextColor(tones.Secondary).MaxWidth(170).MinWidth(0).SingleLine().Ellipsis("…")
				})
			}
		})
	}

}

func (a *Controller) renderUserMessageTextAndClamp(c *ui.Context, mc userMessageBodyRenderCtx) (ui.Element, bool, func(float32)) {
	tones, p, tx, sv, location, item, itemKey, sidebarPreview := mc.Tones, mc.P, mc.Tx, mc.Sv, mc.location, mc.Item, mc.itemKey, mc.sidebarPreview
	var measureEl ui.Element
	var hasMeasure bool
	var recordOverflow func(float32)
	displayText := mc.pictures.words
	if refs := CollectAgentPromptReferences(displayText); len(refs) > 0 {
		a.renderAgentUserCitationBody(c, agentCitationCardArgs{
			P: p, Tones: tones, Tx: tx,
			BlockID: location.BlockID, ProjectRoot: location.ProjectRoot, Key: itemKey, Text: displayText,
			Pv: mc.pv, refs: refs, Item: item, sidebarPreview: sidebarPreview, pictures: mc.pictures,
		})
		a.Host.Translation().RenderUserSubtext(c, tones.Tertiary, tx.ChatTransEnglishPrefix(), a.TranslationSnapshotForBlock(location.BlockID, item), sidebarPreview)
		return ui.Element{}, false, nil
	}
	fontSize := a.Host.ContentFontSize()
	lineHeight := a.Host.ProseLineHeight()
	if sv == nil {
		if sidebarPreview {
			text := strings.Join(strings.Fields(displayText), " ")
			ui.Text(c, text).FontSize(fontSize).LineHeight(lineHeight).TextColor(p.Text).SingleLine().Ellipsis("…")
		} else {
			a.renderUserMessageMarkdown(c, mc, displayText)
		}
		a.Host.Translation().RenderUserSubtext(c, tones.Tertiary, tx.ChatTransEnglishPrefix(), a.TranslationSnapshotForBlock(location.BlockID, item), sidebarPreview)
		return ui.Element{}, false, nil
	}
	maxLines := agentUserBubbleMaxLines(fontSize, lineHeight)
	clampH := float32(maxLines) * fontSize * lineHeight
	expanded := sv.Disclosures.ExpandedUserMsgs[itemKey] || (item.ID != "" && sv.Disclosures.ExpandedUserMsgs[item.ID])
	candidate := agentUserMessageMeasureCandidate(displayText)
	measured := sv.Disclosures.UserMsgMeasured[itemKey] || (item.ID != "" && sv.Disclosures.UserMsgMeasured[item.ID])
	overflow := sv.Disclosures.UserMsgOverflow[itemKey] || (item.ID != "" && sv.Disclosures.UserMsgOverflow[item.ID])
	clamp := candidate && !expanded && (!measured || overflow)

	record := func(fullH float32) {
		over := fullH > clampH+0.5
		if sv.Disclosures.UserMsgMeasured == nil {
			sv.Disclosures.UserMsgMeasured = make(map[string]bool)
		}
		if sv.Disclosures.UserMsgOverflow == nil {
			sv.Disclosures.UserMsgOverflow = make(map[string]bool)
		}
		if !sv.Disclosures.UserMsgMeasured[itemKey] || sv.Disclosures.UserMsgOverflow[itemKey] != over {
			sv.Disclosures.UserMsgMeasured[itemKey] = true
			sv.Disclosures.UserMsgOverflow[itemKey] = over
			c.Invalidate() // from Draw: shows the message once it has its height
		}
	}
	toggle := func(exp bool) {
		if sv.Disclosures.ExpandedUserMsgs == nil {
			sv.Disclosures.ExpandedUserMsgs = make(map[string]bool)
		}
		next := !exp
		sv.Disclosures.ExpandedUserMsgs[itemKey] = next
		if item.ID != "" && item.ID != itemKey {
			delete(sv.Disclosures.ExpandedUserMsgs, item.ID)
		}
	}

	recordOverflow = record
	if !clamp {
		full := a.renderUserMessageMarkdown(c, mc, displayText)
		if candidate && !expanded {
			measureEl, hasMeasure = full, true
		}
		if expanded && measured && overflow {
			a.renderAgentUserMessageToggle(c, tones, p, tx, sv, item, true)
		}
	} else {
		if !measured {
			// Invisible full copy, laid out at the same width, tells whether
			// the clamp actually cuts anything. A resize clears UserMsgMeasured.
			hidden := a.renderUserMessageMarkdown(c, mc, displayText).
				Absolute().Left(0).Right(0).Top(0).Opacity(0).IgnoreInput(true).AccessHidden(true)
			measureEl, hasMeasure = hidden, true
		}

		expandBtn := ui.ButtonBase(c.Key("user-msg-expand-" + itemKey)).FillWidth().MinWidth(0).
			Padding(0).Label(tx.AgentMessageShowMore())
		expandBtn.Children(func() {
			clamped := ui.Box(c.Key("user-msg-clamp-" + itemKey)).FillWidth().MinWidth(0)
			clamped.Children(func() {
				a.renderUserMessageMarkdown(c, mc, displayText).IgnoreInput(true)
			})
			clamped.Height(clampH).Clip()
		})
		expandBtn.OnClick(func() { toggle(false) })
		if measured && overflow {
			a.renderAgentUserMessageToggle(c, tones, p, tx, sv, item, false)
		}
	}
	a.Host.Translation().RenderUserSubtext(c, tones.Tertiary, tx.ChatTransEnglishPrefix(), a.TranslationSnapshotForBlock(location.BlockID, item), sidebarPreview)
	return measureEl, hasMeasure, recordOverflow
}

// renderUserMessageMarkdown renders a user's own text with the same Markdown
// view the transcript uses for replies, so lists, emphasis, code and links
// read as they were written.
func (a *Controller) renderUserMessageMarkdown(c *ui.Context, mc userMessageBodyRenderCtx, text string) ui.Element {
	return a.renderUserMessageMarkdownSegment(c, mc, text, mc.pictures == nil || !mc.pictures.first)
}

func (a *Controller) renderUserMessageMarkdownSegment(c *ui.Context, mc userMessageBodyRenderCtx, text string, allowLeadingCommand bool) ui.Element {
	opts := a.AgentMarkdownOptions(c, c.Theme(), mc.pv, mc.location.BlockID, mc.location.ProjectRoot, mc.Tx, agentMarkdownUserStyle)
	var mentions []agentproto.MentionInput
	var skills []agentproto.SkillInput
	if mc.Item != nil {
		mentions = mc.Item.Mentions
		skills = mc.Item.Skills
	}
	leadingCmd := ""
	if allowLeadingCommand {
		leadingCmd = a.agentUserMessageLeadingCommand(mc.location.BlockID, mc.pv, text, skills...)
	}
	if mc.pv != nil {
		prevMentions := mc.pv.MdLayout.userChipMentions
		prevSkills := mc.pv.MdLayout.userChipSkills
		prevCmd := mc.pv.MdLayout.userChipCommand
		prevFull := mc.pv.MdLayout.userChipFullText
		mc.pv.MdLayout.userChipMentions = mentions
		mc.pv.MdLayout.userChipSkills = skills
		mc.pv.MdLayout.userChipCommand = leadingCmd
		mc.pv.MdLayout.userChipFullText = strings.TrimLeft(text, " \t\r\n")
		el := workbench.RenderMarkdown(c, text, opts, false)
		mc.pv.MdLayout.userChipMentions = prevMentions
		mc.pv.MdLayout.userChipSkills = prevSkills
		mc.pv.MdLayout.userChipCommand = prevCmd
		mc.pv.MdLayout.userChipFullText = prevFull
		return el
	}
	a.setUserMessageInlineChipFunc(userMessageInlineChipArgs{
		Opts:           opts,
		BlockID:        mc.location.BlockID,
		ProjectRoot:    mc.location.ProjectRoot,
		P:              mc.P,
		Tones:          mc.Tones,
		Dark:           c.Theme().Dark,
		StaticMentions: mentions,
		StaticSkills:   skills,
		StaticText:     text,
		NoCommand:      !allowLeadingCommand,
	})
	return workbench.RenderMarkdown(c, text, opts, false)
}
