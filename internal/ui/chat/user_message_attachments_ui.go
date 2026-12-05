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
	trimmedText    string
	sidebarPreview bool
}

func (a *Controller) renderUserMessageSkillMentionChips(c *ui.Context, mc userMessageBodyRenderCtx) {
	tones, p, tx, location, item, itemKey, sidebarPreview := mc.Tones, mc.P, mc.Tx, mc.location, mc.Item, mc.itemKey, mc.sidebarPreview
	if item.Phase == "steer" || len(item.Skills) > 0 || len(item.Mentions) > 0 {
		ui.Row(c).Wrap().Gap(5).AlignItems(ui.Center).Children(func() {
			if item.Phase == "steer" {
				ui.Box(c).Padding(2, 7).Radius(99).Background(p.Accent.Alpha(0.12)).Children(func() {
					ui.Text(c, tx.AgentSteeredBadge()).FontSize(10.5).FontWeight(600).TextColor(p.Accent).SingleLine()
				})
			}
			for idx, sk := range item.Skills {
				ui.Box(c.Key("user-skill-"+itemKey+"-"+strconv.Itoa(idx))).
					Padding(2, 7).Radius(99).
					Background(p.Accent.Alpha(0.10)).Border(0.5, p.Accent.Alpha(0.28)).Children(func() {
					ui.Text(c, "$"+sk.Name).FontSize(10.5).FontWeight(500).TextColor(p.Accent).SingleLine()
				})
			}
			for idx, mn := range item.Mentions {
				lbl, tip, tgt, canOpen := agentMentionChipDisplay(location.ProjectRoot, mn)
				if lbl == "" {
					continue
				}
				if canOpen {
					mBtn := ui.ButtonBase(c.Key("user-mention-"+itemKey+"-"+strconv.Itoa(idx))).
						Padding(2, 7).Radius(99).Center().
						Background(tones.CardBg).Border(0.5, tones.CardBorder).Label(lbl)
					kit.KeepPreviewControlInView(mBtn, sidebarPreview)
					if tip != "" {
						mBtn.Tooltip(tip)
					}
					if mBtn.Hovered() {
						mBtn.Background(p.Hover)
					}
					mBtn.Children(func() {
						ui.Text(c, lbl).FontSize(10.5).FontWeight(500).TextColor(tones.Secondary).SingleLine()
					})
					mBtn.OnClick(func() {
						tgt.ServerID = location.ServerID
						a.Host.OpenFilePreviewFromBlock(location.BlockID, location.ProjectRoot, tgt)
						c.Services().Invalidate()
					})
				} else {
					chip := ui.Box(c.Key("user-mention-"+itemKey+"-"+strconv.Itoa(idx))).
						Padding(2, 7).Radius(99).
						Background(tones.CardBg).Border(0.5, tones.CardBorder)
					if tip != "" {
						chip.Tooltip(tip)
					}
					chip.Children(func() {
						ui.Text(c, lbl).FontSize(10.5).FontWeight(500).TextColor(tones.Secondary).SingleLine()
					})
				}
			}
		})
	}

}

func (a *Controller) renderUserMessageImageGallery(c *ui.Context, mc userMessageBodyRenderCtx, imageItems []agentproto.MediaInput) {
	tones, p, tx, location, itemKey, sidebarPreview := mc.Tones, mc.P, mc.Tx, mc.location, mc.itemKey, mc.sidebarPreview
	if len(imageItems) > 0 {
		ui.Row(c.Key("user-img-gallery-" + itemKey)).Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
			single := len(imageItems) == 1
			for idx, imgItem := range imageItems {
				m := imgItem
				src := AgentMediaItemSource(m)
				label := AgentMediaDisplayName(tx, m)
				thumb := a.Host.ToolCards().LoadImageThumbForServer(location.ServerID, src)
				hasThumb := thumb != nil && thumb.OK && thumb.Src != nil
				canOpen := m.Path != "" || AgentMediaIsHTTPURL(m.URL) || hasThumb

				tileW, tileH := float32(116), float32(88)
				if single {
					tileW, tileH = 200, 140
					if thumb != nil && thumb.W > 0 && thumb.H > 0 {
						tw := float32(thumb.W)
						th := float32(thumb.H)
						scale := min(float32(220)/tw, float32(168)/th)
						if scale > 1 {
							scale = 1
						}
						tileW = max(96, tw*scale)
						tileH = max(72, th*scale)
					}
				}
				if sidebarPreview {
					tileW, tileH = 44, kit.AgentSidebarPreviewControlHeight
				}

				tile := ui.ButtonBase(c.Key("user-att-img-"+itemKey+"-"+strconv.Itoa(idx))).
					Size(tileW, tileH).MaxWidthPercent(100).MinWidth(0).Radius(10).Clip().Center().
					Background(tones.CardBg).Border(0.5, tones.CardBorder).
					Label(label).Disabled(!canOpen)
				kit.KeepPreviewControlInView(tile, sidebarPreview)
				if canOpen {
					tile.Tooltip(tx.AgentPreviewFileTooltip(label))
					if tile.Pressed() {
						tile.Opacity(0.88)
					}
					tile.OnClick(func() {
						a.Host.PreviewMediaAt(location, m, label)
					})
				}
				tile.Children(func() {
					if thumb != nil && thumb.Src != nil {
						ui.Image(c, thumb.Src).Fill().Fit(ui.Cover)
					} else if sidebarPreview {
						kit.AgentVisionIcon.StandardView(c, tones.Secondary)
					} else {
						ui.Column(c).Fill().Center().Padding(8).Gap(4).Children(func() {
							kit.AgentVisionIcon.StandardView(c, tones.Secondary)
							ui.Text(c, label).FontSize(10.5).TextColor(tones.Secondary).MaxWidth(tileW - 14).SingleLine().Ellipsis("…")
						})
					}
					if hasThumb && !sidebarPreview {
						if hint := a.Host.AgentProgress(tile, "img-open-hint-"+itemKey+"-"+strconv.Itoa(idx), tile.Hovered(), c); hint > 0.01 {
							ui.Box(c).Absolute().Right(6).Top(6).Size(22, 22).Radius(11).Center().
								Background(ui.RGBA(0, 0, 0, 0.42)).Opacity(hint).Children(func() {
								kit.ZoomIcon.StandardView(c, ui.RGBA(255, 255, 255, 0.92))
							})
						}
					}
					if !sidebarPreview && m.Detail != "" && m.Detail != agentproto.ImageDetailAuto {
						detailTxt := AgentImageDetailShortLabel(tx, m.Detail)
						ui.Box(c).Absolute().Right(5).Bottom(5).Padding(1, 5).Radius(4).
							Background(p.SurfaceRaised.Alpha(0.90)).Border(0.5, p.Border).Children(func() {
							ui.Text(c, detailTxt).FontSize(9.5).FontWeight(500).TextColor(p.Text).SingleLine()
						})
					}
				})
			}
		})
	}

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
								ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(p.Text).SingleLine().Ellipsis("…")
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
								ui.Text(c, clockText).FontSize(10.5).FontFeatures("tnum").TextColor(tones.Secondary).SingleLine().Shrink(0)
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
					ui.Text(c, displayName).FontSize(11).TextColor(tones.Secondary).MaxWidth(170).MinWidth(0).SingleLine().Ellipsis("…")
				})
			}
		})
	}

}

func (a *Controller) renderUserMessageTextAndClamp(c *ui.Context, mc userMessageBodyRenderCtx) (ui.Element, bool, func(float32)) {
	tones, p, tx, sv, location, item, itemKey, trimmedText, sidebarPreview := mc.Tones, mc.P, mc.Tx, mc.Sv, mc.location, mc.Item, mc.itemKey, mc.trimmedText, mc.sidebarPreview
	var measureEl ui.Element
	var hasMeasure bool
	var recordOverflow func(float32)
	if fb, ok := kit.ParseExtensionEventMessage(trimmedText); ok {
		badge, heading, summary := kit.FormatFeedbackBubble(fb, tx)
		fontSize := a.Host.ContentFontSize()
		lineHeight := a.Host.ProseLineHeight()
		if sidebarPreview {
			previewText := heading
			if summary != "" {
				previewText = heading + " · " + strings.Join(strings.Fields(summary), " ")
			}
			ui.Text(c, previewText).FontSize(fontSize).LineHeight(lineHeight).TextColor(p.Text).SingleLine().Ellipsis("…")
			return ui.Element{}, false, nil
		}
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Padding(2, 6).Radius(5).Background(p.Accent.Alpha(0.14)).Shrink(0).Children(func() {
				ui.Text(c, badge).FontSize(10.5).FontWeight(600).TextColor(p.Accent).SingleLine()
			})
			ui.Text(c, heading).FontSize(12.5).FontWeight(600).TextColor(p.Text).Grow(1).MinWidth(0).SingleLine().Ellipsis("…")
		})
		if summary != "" {
			ui.Text(c, summary).FontSize(fontSize).LineHeight(lineHeight).TextColor(p.Text)
		}
		return ui.Element{}, false, nil
	}
	displayText := a.Host.Translation().UserBubbleDisplayText(a.TranslationSnapshotForBlock(location.BlockID, item))
	if refs := CollectAgentPromptReferences(displayText); len(refs) > 0 {
		a.renderAgentUserCitationBody(c, agentCitationCardArgs{
			P: p, Tones: tones, Tx: tx,
			BlockID: location.BlockID, Key: itemKey, Text: displayText,
			refs: refs, Item: item, sidebarPreview: sidebarPreview,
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
			c.AnimationFrame()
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
	opts := a.AgentMarkdownOptions(c, c.Theme(), mc.pv, mc.location.BlockID, mc.location.ProjectRoot, mc.Tx, agentMarkdownUserStyle)
	return workbench.RenderMarkdown(c, text, opts, false)
}
