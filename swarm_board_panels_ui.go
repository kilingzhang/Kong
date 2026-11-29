package main

import (
	"fmt"
	"math"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func (a *app) renderSwarmRosterBar(c *ui.Context, args swarmBoardPanelArgs) {
	t, p, tones, tx, blk, sessID, vb, disableMotion :=
		args.t, args.p, args.tones, args.tx, args.blk, args.sessID, args.vb, args.disableMotion
	profiles := a.settings.ExecutionProfilesList()
	ui.Column(c.Key("swarm-roster-"+blk.ID)).FillWidth().Padding(6, 12, 8, 12).Gap(5).Children(func() {
		for _, member := range vb.Members {
			m := member
			statusFg, statusBg := swarmStatusColors(p, tones, m.DerivedStatus)
			card := ui.Row(c.Key("swarm-member-"+m.Name+"-"+blk.ID)).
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
							ui.Text(c, swarmMemberStatusLabel(tx, m.DerivedStatus)).FontSize(10).FontWeight(500).TextColor(statusFg).SingleLine()
						})
					})
					meta := m.Profile.Model
					if meta == "" {
						meta = m.Profile.ID
					}
					if arch := swarmArchetypeLabel(tx, m.Archetype); arch != "" {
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
						switchBtn := ui.ButtonBase(c.Key("swarm-member-model-"+m.Name+"-"+blk.ID)).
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
								a.triggerSwarmMemberModel(sessID, m.Name, profiles[nextIdx].ID)
							}
						})

						killBtn := ui.ButtonBase(c.Key("swarm-member-kill-"+m.Name+"-"+blk.ID)).
							Height(22).Padding(0, 7).Radius(5).Center().
							Background(p.Danger.Alpha(0.10)).Border(1, p.Danger.Alpha(0.28)).
							Label(tx.SwarmBoardMemberKill()).Tooltip(tx.SwarmBoardMemberKill())
						killBtn.Children(func() {
							ui.Text(c, tx.SwarmBoardMemberKill()).FontSize(10.5).FontWeight(500).TextColor(p.Danger).SingleLine()
						})
						killBtn.OnClick(func() {
							a.triggerSwarmMemberKill(sessID, m.Name)
						})
					})
				}
			})
		}
	})
}

func (a *app) loadSwarmScreenshotImage(st *swarmBoardUIState, path string) ui.ImageSource {
	if st == nil || path == "" {
		return nil
	}
	if thumb := a.agentLoadImageThumb(path); thumb != nil && thumb.ok {
		return thumb.src
	}
	return nil
}

func (a *app) renderSwarmScreenshotsPanel(c *ui.Context, args swarmBoardPanelArgs) {
	t, p, tones, tx, blk, st, shots := args.t, args.p, args.tones, args.tx, args.blk, args.st, args.shots
	if st.sliderPos < 0.05 || st.sliderPos > 0.95 {
		st.sliderPos = 0.5
	}
	ui.Column(c.Key("swarm-screenshots-"+blk.ID)).FillWidth().Padding(8, 12).Gap(6).Children(func() {
		ui.Row(c).FillWidth().Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.SwarmBoardScreenshotsTitle()).FontSize(11.5).FontWeight(600).TextColor(p.Text)
			if len(shots) >= 2 {
				ui.Text(c, tx.SwarmBoardSliderBefore()+" / "+tx.SwarmBoardSliderAfter()).FontSize(10.5).TextColor(tones.Tertiary)
			}
		})

		if len(shots) == 1 {
			shot := shots[0]
			src := a.loadSwarmScreenshotImage(st, shot.Path)
			box := ui.Box(c.Key("swarm-shot-single-"+blk.ID)).FillWidth().Height(92).Radius(6).
				Background(p.SurfaceSubtle.Mix(p.Text, 0.05)).Border(1, p.Border).Clip()
			box.Children(func() {
				if src != nil {
					ui.Image(c, src).Fill().Fit(ui.Cover)
				}
			})
			ui.Row(c).FillWidth().Justify(ui.SpaceBetween).Children(func() {
				ui.Text(c, shot.Caption).FontSize(11).TextColor(tones.Secondary).SingleLine().Ellipsis("…")
				ui.Text(c, fmt.Sprintf("#%d", shot.Seq)).FontSize(10.5).TextColor(tones.Tertiary).SingleLine()
			})
			return
		}

		// 2+ screenshots: interactive before/after drag comparison slider.
		before := shots[len(shots)-2]
		after := shots[len(shots)-1]
		beforeSrc := a.loadSwarmScreenshotImage(st, before.Path)
		afterSrc := a.loadSwarmScreenshotImage(st, after.Path)

		if st.sliderVal < 0.05 || st.sliderVal > 0.95 {
			st.sliderVal = 0.5
		}
		slider := ui.SliderBase(c.Key("swarm-screenshot-slider-"+blk.ID), &st.sliderVal, 0.05, 0.95).
			Step(0.01).FocusRing(false).FillWidth().Height(112).Radius(8).
			Background(p.SurfaceSubtle.Mix(p.Text, 0.05)).Border(1, p.Border).Clip().
			Bind(&st.sliderHandle).Label(tx.SwarmBoardSliderCompare())

		// Rely solely on ui.SliderBase's native pointer tracking so drag stays 1:1.
		st.sliderPos = float32(st.sliderVal)

		beforeTint := p.SurfaceSubtle.Mix(p.Warning, 0.14)
		afterTint := p.SurfaceSubtle.Mix(p.Accent, 0.16)
		dividerColor := ui.RGB(255, 255, 255)
		if !t.Dark {
			dividerColor = p.Accent
		}

		slider.Children(func() {
			// Full-bleed After layer underneath.
			ui.Box(c).Absolute().Left(0).Top(0).Fill().Background(afterTint).IgnoreInput(true).Children(func() {
				if afterSrc != nil {
					ui.Image(c, afterSrc).Fill().Fit(ui.Cover).IgnoreInput(true)
				}
			})
			// Clipped Before layer on the left up to sliderPos%.
			ui.Box(c).Absolute().Left(0).Top(0).WidthPercent(st.sliderPos * 100).FillHeight().
				Background(beforeTint).Clip().IgnoreInput(true).Children(func() {
				if beforeSrc != nil {
					ui.Image(c, beforeSrc).Fill().Fit(ui.Cover).IgnoreInput(true)
				}
			})
			// Vertical wipe divider line + center handle knob rendered on top.
			ui.Box(c).Absolute().LeftPercent(st.sliderPos*100).Top(0).FillHeight().Width(2).
				Translate(-1, 0).Background(dividerColor).IgnoreInput(true)
			ui.Box(c).Absolute().LeftPercent(st.sliderPos*100).TopPercent(50).Size(16, 22).
				Translate(-8, -11).Radius(8).Background(dividerColor).
				Border(1, ui.RGBA(0, 0, 0, 0.25)).Center().IgnoreInput(true).Children(func() {
				ui.Text(c, "↔").FontSize(10).FontWeight(700).TextColor(ui.RGB(20, 24, 34)).SingleLine()
			})
		})

		ui.Row(c).FillWidth().Justify(ui.SpaceBetween).Gap(8).Children(func() {
			ui.Text(c, tx.SwarmBoardSliderBefore()+": "+before.Caption).FontSize(10.5).TextColor(tones.Secondary).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			ui.Text(c, tx.SwarmBoardSliderAfter()+": "+after.Caption).FontSize(10.5).TextColor(p.Accent).SingleLine().Ellipsis("…")
		})
	})
}

func (a *app) renderSwarmMessageLog(c *ui.Context, args swarmBoardPanelArgs) {
	p, tones, tx, blk, sv, vb, st := args.p, args.tones, args.tx, args.blk, args.sv, args.vb, args.st
	// TrackScroll frame-zero unpinning contract:
	// - Unpin immediately on any upward scroll (> 1pt) from mouse wheel, small trackpad swipe, or scrollbar drag.
	// - Only write math.MaxFloat32 when pinnedBottom && !st.scroll.Active() && followBottom.
	prevMaxY := st.lastMaxY
	maxYGrewWhilePinned := st.pinnedBottom && st.scroll.MaxY > prevMaxY && st.scroll.Y >= prevMaxY-1 && st.scroll.Y < st.scroll.MaxY-1
	if st.scroll.MaxY > 0 && !maxYGrewWhilePinned {
		distFromBottom := st.scroll.MaxY - st.scroll.Y
		if st.pinnedBottom && distFromBottom > 1 {
			st.pinnedBottom = false
		} else if !st.pinnedBottom && !st.scroll.Active() && distFromBottom <= 1 {
			st.pinnedBottom = true
		}
	}
	followBottom := st.lastContentSeq != sv.contentSeq || maxYGrewWhilePinned
	if st.pendingJumpSeq > 0 {
		st.pinnedBottom = false
		followBottom = false
	}
	if st.pinnedBottom && !st.scroll.Active() && followBottom {
		st.scroll.Y = math.MaxFloat32
	}

	wrap := ui.Box(c.Key("swarm-log-wrap-" + blk.ID)).Grow(1).FillWidth().MinHeight(0).Clip()
	wrap.Children(func() {
		scroll := ui.Scroll(c.Key("swarm-board-scroll-" + blk.ID)).Fill().TrackScroll(&st.scroll)
		scroll.Draw(func(_ *ui.Painter, _ ui.Rect) {
			if st.pinnedBottom && !st.scroll.Active() && followBottom && st.scroll.MaxY > st.scroll.Y+0.5 {
				st.scroll.Y = st.scroll.MaxY
				c.Invalidate()
			}
		})
		scroll.Children(func() {
			content := ui.Column(c.Key("swarm-log-content-"+blk.ID)).FillWidth().Padding(8, 10).Gap(6).Bind(&st.contentHandle)
			content.Children(func() {
				if len(vb.Messages) == 0 {
					ui.Text(c, tx.SwarmBoardEmptyMessages()).FontSize(12).TextColor(tones.Tertiary).Padding(8, 4)
					return
				}
				for _, msg := range vb.Messages {
					m := msg
					isHighlighted := st.highlightSeq == m.Seq
					rowBg := p.SurfaceSubtle.Mix(p.Text, 0.025)
					rowBorder := p.Border
					if isHighlighted {
						rowBg = p.Accent.Alpha(0.14)
						rowBorder = p.Accent.Alpha(0.45)
					} else if m.Done {
						rowBg = p.Success.Alpha(0.08)
						rowBorder = p.Success.Alpha(0.28)
					}
					h := st.seqHandles[m.Seq]
					row := ui.Column(c.Key(fmt.Sprintf("swarm-msg-%s-%d", blk.ID, m.Seq))).
						FillWidth().Padding(7, 9).Radius(7).Gap(3).
						Background(rowBg).Border(1, rowBorder).Bind(&h)
					if st.pendingJumpSeq == m.Seq {
						row.ScrollIntoView(ui.ScrollIntoViewOptions{Block: ui.ScrollStart})
						st.pendingJumpSeq = 0
					}
					st.seqHandles[m.Seq] = h
					row.Children(func() {
						ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
							ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
								seqBtn := ui.ButtonBase(c.Key(fmt.Sprintf("swarm-msg-seq-%s-%d", blk.ID, m.Seq))).
									Height(18).Padding(0, 5).Radius(4).Background(p.Text.Alpha(0.07)).
									Label(fmt.Sprintf("#%d", m.Seq))
								seqBtn.Children(func() {
									ui.Text(c, fmt.Sprintf("#%d", m.Seq)).FontSize(10.5).FontWeight(600).TextColor(tones.Secondary).SingleLine()
								})
								seqVal := m.Seq
								seqBtn.OnClick(func() {
									st.highlightSeq = seqVal
								})
								ui.Text(c, "@"+m.Sender).FontSize(11.5).FontWeight(600).TextColor(p.Text).SingleLine()
								if m.Done {
									ui.Box(c).Padding(1, 5).Radius(4).Background(p.Success.Alpha(0.16)).Children(func() {
										ui.Text(c, "[done]").FontSize(10).FontWeight(600).TextColor(p.Success).SingleLine()
									})
								}
							})
						})
						bodyText, shotCaps := stripSwarmScreenshotLines(m.Text)
						if bodyText != "" {
							ui.Text(c, bodyText).FontSize(12).TextColor(p.Text).FillWidth().MinWidth(0)
						}
						if len(shotCaps) > 0 {
							ui.Row(c).FillWidth().Gap(5).Wrap().Padding(2, 0, 0, 0).Children(func() {
								for i, capText := range shotCaps {
									ui.Box(c.Key(fmt.Sprintf("swarm-msg-shot-%d-%d", m.Seq, i))).
										Padding(2, 7).Radius(5).Background(p.Accent.Alpha(0.12)).Border(1, p.Accent.Alpha(0.25)).Children(func() {
										ui.Text(c, tx.SwarmBoardScreenshotsTitle()+": "+capText).FontSize(10.5).FontWeight(500).TextColor(p.Accent).SingleLine().Ellipsis("…")
									})
								}
							})
						}
					})
				}
				if vb.HasMore {
					sessID := blk.OwnerSessionID
					if sessID == "" {
						sessID = blk.SessionID
					}
					moreBtn := kit.SettingsButton(c, "swarm-load-more-"+blk.ID, p, tx.SwarmBoardLoadMore())
					moreBtn.OnClick(func() {
						a.requestSwarmBoardDeltaOnce(sessID, vb.SwarmID, vb.LastSeq)
					})
				}
			})
		})

		// Jump to latest pill when unpinned.
		if !st.pinnedBottom && st.scroll.MaxY > 24 && (st.scroll.MaxY-st.scroll.Y) > 36 {
			jp := ui.ButtonBase(c.Key("swarm-jump-latest-"+blk.ID)).
				Absolute().Right(12).Bottom(10).ZIndex(10).
				Height(24).Padding(0, 10).Radius(12).Center().
				Background(p.Accent).Label(tx.SwarmBoardJumpLatest())
			jp.Children(func() {
				ui.Text(c, tx.SwarmBoardJumpLatest()).FontSize(11).FontWeight(600).TextColor(ui.RGB(255, 255, 255)).SingleLine()
			})
			jp.OnClick(func() {
				st.pinnedBottom = true
				st.highlightSeq = 0
				st.scroll.Y = math.MaxFloat32
			})
		}
	})

	st.lastMaxY = st.scroll.MaxY
	st.lastRenderedScrollY = st.scroll.Y
	st.lastContentSeq = sv.contentSeq
}
