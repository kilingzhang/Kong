package workspace

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func (w *Controller) renderRightPanelEmptyLauncher(c *ui.Context, rc *rightPanelRenderCtx) {
	p, tx, tones, surf := rc.p, rc.tx, rc.tones, rc.surf
	blk, rp, options := rc.blk, rc.rp, rc.options
	hdrHeight := rc.hdrHeight
	touch := rc.flags.touch
	launchRowH := float32(32)
	launchGap := float32(2)
	if touch {
		launchRowH = 48
		launchGap = 7
	}
	launcherBotPad := max(float32(20), hdrHeight*0.5)
	disableLauncherMotion := kit.MotionDisabled(w.host.Motion(), c)
	phone := kit.IsPhoneWorkspace(c)
	hasAnyAvailable := false
	for _, opt := range options {
		if opt.available {
			hasAnyAvailable = true
			break
		}
	}
	ui.Scroll(c.Key("rp-empty-launcher-" + blk.ID)).Grow(1).FillWidth().MinHeight(0).Children(func() {
		col := ui.Column(c).FillWidth().Padding(20, 20, launcherBotPad, 20).AlignItems(ui.Center)
		if rc.flags.barLow {
			// A short list hangs over the thumb.
			col.MinHeight(w.host.Viewport().UsableH - hdrHeight).Justify(ui.End)
		}
		col.Children(func() {
			ui.Column(c).FillWidth().MaxWidth(348).Gap(launchGap).Children(func() {
				if rc.flags.fullScreenPhonePage {
					ui.Text(c, tx.RpOpenASurface()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(tones.Tertiary).
						Padding(0, 6, 4, 6).SingleLine()
				} else {
					ui.Box(c).FillWidth().Padding(0, 0, 10, 0).Center().Children(func() {
						ui.Text(c, tx.RpOpenASurface()).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine()
					})
				}

				availRank := 0
				for _, opt := range options {
					if phone && hasAnyAvailable && !opt.available {
						continue
					}
					item := opt
					myRank := -1
					if item.available {
						myRank = availRank
						availRank++
					}
					isHighlighted := item.available && rp.HighlightIdx == myRank
					ui.Row(c.Key("rp-launch-wrap-" + blk.ID + "-" + item.kind)).FillWidth().AlignItems(ui.Center).Children(func() {
						btn := ui.ButtonBase(c.Key("rp-launch-"+blk.ID+"-"+item.kind)).
							Grow(1).MinWidth(0).Height(launchRowH).Padding(0, 14).Radius(12).Gap(12).AlignItems(ui.Center).
							Label(item.label).Disabled(!item.available)
						if touch && item.available {
							btn.Background(p.SurfaceSubtle).Border(0.5, p.Border)
						}
						if !item.available && item.disabledReason != "" {
							btn.Tooltip(item.disabledReason)
						} else if item.tooltip != "" {
							btn.Tooltip(item.tooltip)
						}
						if item.available {
							if btn.Pressed() {
								btn.Background(p.Pressed)
							} else if kit.TouchHover(c, btn) || isHighlighted {
								btn.Background(surf.RowHover)
							}
							kit.ApplyTouchPressScale(c, btn, 0.97, disableLauncherMotion)
						}
						fg := p.Text
						icTone := tones.Secondary
						if !item.available {
							fg = tones.Tertiary.Alpha(0.52)
							icTone = tones.Tertiary.Alpha(0.45)
						}
						var targetSlot ui.Element
						btn.Children(func() {
							if touch && item.available {
								ui.Box(c).Size(28, 28).Radius(8).Center().Shrink(0).
									Background(p.Accent.Alpha(0.11)).Children(func() {
									item.icon.StandardView(c, p.Accent)
								})
								ui.Text(c, item.label).FontSize(kit.FontReading).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
							} else {
								// A fixed icon box keeps every label on one edge,
								// whatever each glyph's own width.
								ui.Box(c).Size(16, 16).Center().Shrink(0).Children(func() {
									item.icon.StandardView(c, icTone)
								})
								ui.Text(c, item.label).FontSize(kit.FontReading).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
							}
							targetSlot = w.launcherTargetSlot(c, rc, item)
							if touch || rc.flags.fullScreenPhonePage {
								w.renderRightPanelOptionTrailing(c, rc, item, false)
							} else if item.shortcut != "" {
								renderRightPanelKbdBadge(c, surf, tones, item.shortcut, item.available)
							}
						})
						btn.OnClick(func() {
							if item.available {
								w.TouchHapticSelection(c)
								item.run()
							}
						})
						w.renderLauncherTarget(c, rc, item, targetSlot, nil)
					})
				}
				w.renderRightPanelExistingSideChatsSection(c, rc, false)
				w.renderRightPanelReopenClosedButton(c, rc, false)
			})
		})
	})
}
