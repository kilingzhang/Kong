package orchestrator

import (
	"fmt"
	"math"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
)

func (ctrl *Controller) renderSwarmRosterBar(c *ui.Context, args swarmBoardPanelArgs) {
	t, p, tones, tx, blockID, sessID, vb, disableMotion :=
		args.t, args.p, args.tones, args.tx, args.blockID, args.sessID, args.vb, args.disableMotion
	profiles := ctrl.host.ExecutionProfiles()
	ui.Column(c.Key("swarm-roster-"+blockID)).FillWidth().Padding(6, 12, 8, 12).Gap(5).Children(func() {
		for _, member := range vb.Members {
			m := member
			statusFg, statusBg := SwarmStatusColors(p, tones, m.DerivedStatus)
			card := ui.Row(c.Key("swarm-member-"+m.Name+"-"+blockID)).
				FillWidth().Padding(6, 9).Radius(8).Gap(8).AlignItems(ui.Center).
				Background(p.Text.Alpha(0.03)).Border(1, p.Border)
			card.Children(func() {
				renderSwarmMemberPixelSprite(c, swarmMemberSpriteOpts{
					size: 22, dark: t.Dark, p: p,
					role: m.Role, archetype: m.Archetype, status: m.DerivedStatus, disableMotion: disableMotion,
				})
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Row(c).Gap(6).AlignItems(ui.Center).MinWidth(0).Children(func() {
						ui.Text(c, "@"+m.Name).FontSize(12).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…")
						ui.Box(c).Padding(1, 6).Radius(99).Background(statusBg).Shrink(0).Children(func() {
							ui.Text(c, SwarmMemberStatusLabel(tx, m.DerivedStatus)).FontSize(10).FontWeight(500).TextColor(statusFg).SingleLine()
						})
					})
					meta := m.Profile.Model
					if meta == "" {
						meta = m.Profile.ID
					}
					if arch := SwarmArchetypeLabel(tx, m.Archetype); arch != "" {
						if meta != "" {
							meta = arch + " · " + meta
						} else {
							meta = arch
						}
					}
					if meta != "" {
						ui.Text(c, meta).FontSize(10.5).TextColor(tones.Tertiary).SingleLine().Ellipsis("…")
					}
				})

				if !strings.EqualFold(m.Role, "coordinator") && !strings.EqualFold(m.DerivedStatus, "killed") {
					ui.Row(c).Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
						switchBtn := ui.ButtonBase(c.Key("swarm-member-model-"+m.Name+"-"+blockID)).
							Height(22).Padding(0, 7).Radius(5).Center().
							Background(p.Text.Alpha(0.05)).Border(1, p.Border).
							Label(tx.SwarmBoardMemberSwitchModel()).Tooltip(tx.SwarmBoardMemberSwitchModel())
						switchBtn.Children(func() {
							ui.Text(c, tx.SwarmBoardMemberSwitchModel()).FontSize(10.5).FontWeight(500).TextColor(tones.Secondary).SingleLine()
						})
						switchBtn.OnClick(func() {
							if len(profiles) > 0 {
								nextIdx := 0
								for i, pr := range profiles {
									if pr.ID == m.Profile.ID {
										nextIdx = (i + 1) % len(profiles)
										break
									}
								}
								ctrl.host.TriggerSwarmMemberModel(sessID, m.Name, profiles[nextIdx].ID)
							}
						})

						killBtn := ui.ButtonBase(c.Key("swarm-member-kill-"+m.Name+"-"+blockID)).
							Height(22).Padding(0, 7).Radius(5).Center().
							Background(p.Danger.Alpha(0.10)).Border(1, p.Danger.Alpha(0.28)).
							Label(tx.SwarmBoardMemberKill()).Tooltip(tx.SwarmBoardMemberKill())
						killBtn.Children(func() {
							ui.Text(c, tx.SwarmBoardMemberKill()).FontSize(10.5).FontWeight(500).TextColor(p.Danger).SingleLine()
						})
						killBtn.OnClick(func() {
							ctrl.host.TriggerSwarmMemberKill(sessID, m.Name)
						})
					})
				}
			})
		}
	})
}

func (ctrl *Controller) loadSwarmScreenshotImage(st *SwarmBoardUIState, path string) ui.ImageSource {
	if st == nil || path == "" {
		return nil
	}
	return ctrl.host.LoadScreenshotImage(path)
}

// renderSwarmCaptionMarkdown renders an agent-authored screenshot caption as
// one bounded Markdown line so inline emphasis and code spans match the
// transcript instead of exposing their source markers.
func (ctrl *Controller) renderSwarmCaptionMarkdown(c *ui.Context, blockID, src string, tone ui.Color) ui.Element {
	src = strings.TrimSpace(src)
	if src == "" {
		return ui.Element{}
	}
	if ctrl.host == nil {
		return ui.Text(c, agentproto.CleanSubagentResultPreview(src, 0)).
			FontSize(11).TextColor(tone).SingleLine().Ellipsis("…")
	}
	return ctrl.host.RenderAgentMarkdown(c, AgentMarkdownOpts{
		BlockID: blockID, Source: src, Tone: tone,
		ToneOverride: true, MaxLines: 1, Preview: true,
	})
}

func (ctrl *Controller) renderSwarmScreenshotsPanel(c *ui.Context, args swarmBoardPanelArgs) {
	t, p, tones, tx, blockID, st, shots := args.t, args.p, args.tones, args.tx, args.blockID, args.st, args.shots
	if st.SliderPos < 0.05 || st.SliderPos > 0.95 {
		st.SliderPos = 0.5
	}
	ui.Column(c.Key("swarm-screenshots-"+blockID)).FillWidth().Padding(8, 12).Gap(6).Children(func() {
		ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.SwarmBoardScreenshotsTitle()).FontSize(11.5).FontWeight(600).TextColor(p.Text)
			if len(shots) >= 2 {
				ui.Text(c, tx.SwarmBoardSliderBefore()+" / "+tx.SwarmBoardSliderAfter()).FontSize(10.5).TextColor(tones.Tertiary)
			}
		})

		if len(shots) == 1 {
			shot := shots[0]
			src := ctrl.loadSwarmScreenshotImage(st, shot.Path)
			box := ui.Box(c.Key("swarm-shot-single-"+blockID)).FillWidth().Height(92).Radius(6).
				Background(p.SurfaceSubtle.Mix(p.Text, 0.05)).Border(1, p.Border).Clip()
			box.Children(func() {
				if src != nil {
					ui.Image(c, src).Fill().Fit(ui.Cover)
				}
			})
			ui.Row(c).FillWidth().Justify(ui.SpaceBetween).Gap(8).AlignItems(ui.Center).Children(func() {
				ctrl.renderSwarmCaptionMarkdown(c, blockID, shot.Caption, tones.Secondary).Grow(1).MinWidth(0)
				ui.Text(c, fmt.Sprintf("#%d", shot.Seq)).FontSize(10.5).TextColor(tones.Tertiary).SingleLine()
			})
			return
		}

		// 2+ screenshots: interactive before/after drag comparison slider.
		before := shots[len(shots)-2]
		after := shots[len(shots)-1]
		beforeSrc := ctrl.loadSwarmScreenshotImage(st, before.Path)
		afterSrc := ctrl.loadSwarmScreenshotImage(st, after.Path)

		if st.SliderVal < 0.05 || st.SliderVal > 0.95 {
			st.SliderVal = 0.5
		}
		slider := ui.SliderBase(c.Key("swarm-screenshot-slider-"+blockID), &st.SliderVal, 0.05, 0.95).
			Step(0.01).FocusRing(false).FillWidth().Height(112).Radius(8).
			Background(p.SurfaceSubtle.Mix(p.Text, 0.05)).Border(1, p.Border).Clip().
			Bind(&st.SliderHandle).Label(tx.SwarmBoardSliderCompare())

		// Rely solely on ui.SliderBase's native pointer tracking so drag stays 1:1.
		st.SliderPos = float32(st.SliderVal)

		beforeTint := p.SurfaceSubtle.Mix(p.Warning, 0.14)
		afterTint := p.SurfaceSubtle.Mix(p.Accent, 0.16)
		dividerColor := ui.RGB(255, 255, 255)
		if !t.Dark {
			dividerColor = p.Accent
		}

		slider.Children(func() {
			ui.Box(c).Absolute().Left(0).Top(0).Fill().Background(afterTint).IgnoreInput(true).Children(func() {
				if afterSrc != nil {
					ui.Image(c, afterSrc).Fill().Fit(ui.Cover).IgnoreInput(true)
				}
			})
			ui.Box(c).Absolute().Left(0).Top(0).WidthPercent(st.SliderPos * 100).FillHeight().
				Background(beforeTint).Clip().IgnoreInput(true).Children(func() {
				if beforeSrc != nil {
					ui.Image(c, beforeSrc).Fill().Fit(ui.Cover).IgnoreInput(true)
				}
			})
			ui.Box(c).Absolute().LeftPercent(st.SliderPos*100).Top(0).FillHeight().Width(2).
				Translate(-1, 0).Background(dividerColor).IgnoreInput(true)
			ui.Box(c).Absolute().LeftPercent(st.SliderPos*100).TopPercent(50).Size(16, 22).
				Translate(-8, -11).Radius(8).Background(dividerColor).
				Border(1, ui.RGBA(0, 0, 0, 0.25)).Center().IgnoreInput(true).Children(func() {
				ui.Text(c, "↔").FontSize(10).FontWeight(700).TextColor(ui.RGB(20, 24, 34)).SingleLine()
			})
		})

		ui.Row(c).FillWidth().Justify(ui.SpaceBetween).Gap(8).Children(func() {
			ui.Row(c).Grow(1).MinWidth(0).Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.SwarmBoardSliderBefore()+":").
					FontSize(10.5).TextColor(tones.Secondary).SingleLine().Shrink(0)
				ctrl.renderSwarmCaptionMarkdown(c, blockID, before.Caption, tones.Secondary).Grow(1).MinWidth(0)
			})
			ui.Row(c).Grow(1).MinWidth(0).Gap(4).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.SwarmBoardSliderAfter()+":").
					FontSize(10.5).TextColor(p.Accent).SingleLine().Shrink(0)
				ctrl.renderSwarmCaptionMarkdown(c, blockID, after.Caption, p.Accent).Grow(1).MinWidth(0)
			})
		})
	})
}

func (ctrl *Controller) renderSwarmMessageLog(c *ui.Context, args swarmBoardPanelArgs) {
	p, tones, tx, blockID, sessID, contentSeq, vb, st :=
		args.p, args.tones, args.tx, args.blockID, args.sessID, args.contentSeq, args.vb, args.st
	// TrackScroll frame-zero unpinning contract:
	// - Unpin immediately on any upward scroll (> 1pt) from mouse wheel, small trackpad swipe, or scrollbar drag.
	// - Only write math.MaxFloat32 when PinnedBottom && !st.Scroll.Active() && followBottom.
	prevMaxY := st.LastMaxY
	maxYGrewWhilePinned := st.PinnedBottom && st.Scroll.MaxY > prevMaxY && st.Scroll.Y >= prevMaxY-1 && st.Scroll.Y < st.Scroll.MaxY-1
	if st.Scroll.MaxY > 0 && !maxYGrewWhilePinned {
		distFromBottom := st.Scroll.MaxY - st.Scroll.Y
		if st.PinnedBottom && distFromBottom > 1 {
			st.PinnedBottom = false
		} else if !st.PinnedBottom && !st.Scroll.Active() && distFromBottom <= 1 {
			st.PinnedBottom = true
		}
	}
	followBottom := st.LastContentSeq != contentSeq || maxYGrewWhilePinned
	if st.PendingJumpSeq > 0 {
		st.PinnedBottom = false
		followBottom = false
	}
	if st.PinnedBottom && !st.Scroll.Active() && followBottom {
		st.Scroll.Y = math.MaxFloat32
	}

	wrap := ui.Box(c.Key("swarm-log-wrap-" + blockID)).Grow(1).FillWidth().MinHeight(0).Clip()
	wrap.Children(func() {
		scroll := ui.Scroll(c.Key("swarm-board-scroll-" + blockID)).Fill().TrackScroll(&st.Scroll)
		scroll.Draw(func(_ *ui.Painter, _ ui.Rect) {
			if st.PinnedBottom && !st.Scroll.Active() && followBottom && st.Scroll.MaxY > st.Scroll.Y+0.5 {
				st.Scroll.Y = st.Scroll.MaxY
				c.Invalidate()
			}
		})
		scroll.Children(func() {
			content := ui.Column(c.Key("swarm-log-content-"+blockID)).FillWidth().Padding(8, 10).Gap(6).Bind(&st.ContentHandle)
			content.Children(func() {
				if len(vb.Messages) == 0 {
					ui.Text(c, tx.SwarmBoardEmptyMessages()).FontSize(12).TextColor(tones.Tertiary).Padding(8, 4)
					return
				}
				for _, msg := range vb.Messages {
					m := msg
					isHighlighted := st.HighlightSeq == m.Seq
					rowBg := p.SurfaceSubtle.Mix(p.Text, 0.025)
					rowBorder := p.Border
					if isHighlighted {
						rowBg = p.Accent.Alpha(0.14)
						rowBorder = p.Accent.Alpha(0.45)
					} else if m.Done {
						rowBg = p.Success.Alpha(0.08)
						rowBorder = p.Success.Alpha(0.28)
					}
					h := st.SeqHandles[m.Seq]
					row := ui.Column(c.Key(fmt.Sprintf("swarm-msg-%s-%d", blockID, m.Seq))).
						FillWidth().Padding(7, 9).Radius(7).Gap(3).
						Background(rowBg).Border(1, rowBorder).Bind(&h)
					if st.PendingJumpSeq == m.Seq {
						row.ScrollIntoView(ui.ScrollIntoViewOptions{Block: ui.ScrollStart})
						st.PendingJumpSeq = 0
					}
					st.SeqHandles[m.Seq] = h
					row.Children(func() {
						ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
							ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
								seqBtn := ui.ButtonBase(c.Key(fmt.Sprintf("swarm-msg-seq-%s-%d", blockID, m.Seq))).
									Height(18).Padding(0, 5).Radius(4).Background(p.Text.Alpha(0.07)).
									Label(fmt.Sprintf("#%d", m.Seq))
								seqBtn.Children(func() {
									ui.Text(c, fmt.Sprintf("#%d", m.Seq)).FontSize(10.5).FontWeight(600).TextColor(tones.Secondary).SingleLine()
								})
								seqVal := m.Seq
								seqBtn.OnClick(func() {
									st.HighlightSeq = seqVal
								})
								ui.Text(c, "@"+m.Sender).FontSize(11.5).FontWeight(600).TextColor(p.Text).SingleLine()
								if m.Done {
									ui.Box(c).Padding(1, 5).Radius(4).Background(p.Success.Alpha(0.16)).Children(func() {
										ui.Text(c, "[done]").FontSize(10).FontWeight(600).TextColor(p.Success).SingleLine()
									})
								}
							})
						})
						bodyText, shotCaps := StripSwarmScreenshotLines(m.Text)
						if bodyText != "" {
							if ctrl.host == nil {
								ui.Text(c, agentproto.CleanSubagentResultPreview(bodyText, 0)).
									FontSize(12).TextColor(p.Text).FillWidth().MinWidth(0)
							} else {
								ctrl.host.RenderAgentMarkdown(c, AgentMarkdownOpts{
									BlockID: blockID, Source: bodyText, Tone: p.Text,
								})
							}
						}
						if len(shotCaps) > 0 {
							ui.Row(c).FillWidth().Gap(5).Wrap().Padding(2, 0, 0, 0).Children(func() {
								for i, capText := range shotCaps {
									ui.Box(c.Key(fmt.Sprintf("swarm-msg-shot-%d-%d", m.Seq, i))).
										Padding(2, 7).Radius(5).Background(p.Accent.Alpha(0.12)).Border(1, p.Accent.Alpha(0.25)).Children(func() {
										ui.Row(c).Gap(3).AlignItems(ui.Center).Children(func() {
											ui.Text(c, tx.SwarmBoardScreenshotsTitle()+":").
												FontSize(10.5).FontWeight(500).TextColor(p.Accent).SingleLine().Shrink(0)
											ctrl.renderSwarmCaptionMarkdown(c, blockID, capText, p.Accent).
												Shrink(1).MaxWidth(220)
										})
									})
								}
							})
						}
					})
				}
				if st.PendingJumpSeq > 0 {
					st.PendingJumpSeq = 0
				}
				if vb.HasMore {
					moreBtn := kit.SettingsButton(c, "swarm-load-more-"+blockID, p, tx.SwarmBoardLoadMore())
					moreBtn.OnClick(func() {
						ctrl.host.RequestSwarmBoardDeltaOnce(sessID, vb.SwarmID, vb.LastSeq)
					})
				}
			})
		})

		if !st.PinnedBottom && st.Scroll.MaxY > 24 && (st.Scroll.MaxY-st.Scroll.Y) > 36 {
			jp := ui.ButtonBase(c.Key("swarm-jump-latest-"+blockID)).
				Absolute().Right(12).Bottom(10).ZIndex(10).
				Height(24).Padding(0, 10).Radius(12).Center().
				Background(p.Accent).Label(tx.SwarmBoardJumpLatest())
			jp.Children(func() {
				ui.Text(c, tx.SwarmBoardJumpLatest()).FontSize(11).FontWeight(600).TextColor(ui.RGB(255, 255, 255)).SingleLine()
			})
			jp.OnClick(func() {
				st.PendingJumpSeq = 0
				st.PinnedBottom = true
				st.HighlightSeq = 0
				st.Scroll.Y = math.MaxFloat32
			})
		}
	})

	st.LastMaxY = st.Scroll.MaxY
	st.LastRenderedScrollY = st.Scroll.Y
	st.LastContentSeq = contentSeq
}
