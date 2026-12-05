package sidebar

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func (s *Controller) compactRowButtonBase(
	c *ui.Context, row ui.Element, rc *sidebarRowRenderCtx, openSession func(),
) ui.Element {
	sess, proj := rc.sess, rc.proj
	engineLabel := s.h.EngineDisplayLabel(rc.tx, sess.EffectiveEngine())
	btn := ui.ButtonBase(c.Key(rc.keyPrefix + "btn-" + sess.ID)).
		Label(rc.title).Description(engineLabel).
		AccessSelected(rc.flags.active).OnClick(openSession)
	kit.ApplyTouchPressScale(c, btn, 0.985, kit.MotionDisabled(s.h.Motion(), c))
	btn.Height(rc.sessRowH).Radius(rc.sessRadius)
	if !s.h.UseTouchUI(c) {
		ref := s.h.BuildSessionReference(sess, strings.TrimSpace(proj.Name))
		btn.Drag(ref)
		s.trackDraggingRow(row, btn, rc)
	}
	return btn
}

func (s *Controller) renderCompactSidebarSessionRow(c *ui.Context, row ui.Element, rc *sidebarRowRenderCtx, openSession func()) ui.Element {
	t, p, m, tx := rc.t, rc.p, rc.m, rc.tx
	sess := rc.sess
	keyPrefix, title, projLabel, projText, hostLabel := rc.keyPrefix, rc.title, rc.projLabel, rc.projText, rc.hostLabel
	statusTip, statusTone := rc.statusTip, rc.statusTone
	sessRowH, monogramSize, monogramRadius, pinW, pinH, reopenSize := rc.sessRowH, rc.monogramSize, rc.monogramRadius, rc.pinW, rc.pinH, rc.reopenSize
	sideTones, labelColor, titleWeight := rc.sideTones, rc.labelColor, rc.titleWeight
	active, glass := rc.flags.active, rc.flags.glass
	hasFork := rc.work.hasFork
	rowHovered := rc.frame.rowHovered

	btn := s.compactRowButtonBase(c, row, rc, openSession)
	btn.FillWidth().Shrink(0).MinWidth(0).Padding(0, 8, 0, 8).
		Gap(6).AlignItems(ui.Center).Justify(ui.Start).Tooltip(projText)
	showReopen := rowHovered || btn.Focused() || s.h.UseTouchUI(c)
	metaFontSize := max(float32(11), m.FontSize-2)
	compactHostLabel := ""
	if hostLabel != "" && len(s.search.MachineFilterIDs) != 1 {
		compactHostLabel = hostLabel
	}
	tsMs := max(sess.UpdatedAt, sess.CreatedAt)
	age := ""
	if !s.h.UseTouchUI(c) {
		age = kit.FormatRelativeAge(tx, c.Now(), tsMs)
	}
	ageSlotMinW := max(reopenSize-4, metaFontSize*2.1)
	var sepEl, ageSlot ui.Element
	hasSep := false
	btn.Children(func() {
		if active || rowHovered {
			kit.RenderProjectMonogram(c, kit.ProjectMonogramOpts{Dark: t.Dark, P: p, Name: projLabel, Size: monogramSize, Radius: monogramRadius, FontSize: 7.5})
		} else {
			kit.RenderMutedProjectMonogram(c, p, projLabel, monogramSize, monogramRadius, 7.5)
		}
		ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(6).Children(func() {
			if statusTip != "" {
				ui.Box(c.Key(keyPrefix+"unread-"+sess.ID)).Size(5, 5).Radius(1.5).
					Background(statusTone).Label(statusTip).Tooltip(statusTip).Shrink(0)
			}
			ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Children(func() {
				ui.Text(c, title).FontSize(max(12, m.FontSize-0.5)).FontWeight(titleWeight).
					SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).TextColor(labelColor)
			})
			ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(4).Children(func() {
				if hasFork {
					forkTone := sideTones.Section
					if active || rowHovered {
						forkTone = sideTones.TitleRecede
					}
					ui.Box(c.Key(keyPrefix+"fork-"+sess.ID)).Size(pinW, pinH).Center().Shrink(0).Children(func() {
						kit.AgentForkIcon.StandardView(c, forkTone)
					})
				}
				if displayHost := kit.DisplayHostLabel(compactHostLabel); displayHost != "" {
					ui.Row(c).MaxWidth(84).MinWidth(0).Shrink(0).
						AlignItems(ui.Center).Tooltip(tx.SidebarMachineScope(displayHost)).Children(func() {
						ui.Text(c, displayHost).FontSize(metaFontSize).FontWeight(400).
							TextColor(sideTones.Meta).SingleLine().Ellipsis("…").MinWidth(0)
					})
					if age != "" {
						sepEl = ui.Text(c, "·").FontSize(metaFontSize).FontWeight(400).
							TextColor(sideTones.Meta.Alpha(0.55)).SingleLine().Shrink(0)
						hasSep = true
					}
				}
				ageSlot = ui.Row(c).MinWidth(ageSlotMinW).Shrink(0).
					AlignItems(ui.Center).Justify(ui.End)
				ageSlot.Children(func() {
					if age != "" {
						ui.Text(c, age).FontSize(metaFontSize).FontWeight(400).FontFeatures("tnum").
							TextColor(sideTones.Meta).SingleLine().Shrink(0)
					}
				})
			})
		})
	})
	if glass {
		row.Border(kit.SelectionRimWidth(t.Dark), ui.Color{})
	}
	s.styleSidebarRowSurface(c, row, rc, btn.Pressed())
	reopen := ui.ButtonBase(c.Key(keyPrefix+"reopen-"+sess.ID)).
		Absolute().Right(4).Top((sessRowH-reopenSize)/2).Size(reopenSize, reopenSize).
		Radius(5).Center().Label(tx.AgentReopenSession()).Tooltip(tx.AgentReopenSession())
	if reopen.Pressed() {
		reopen.Background(p.Pressed)
	} else if reopen.Hovered() {
		reopen.Background(p.Hover)
	}
	reopenVisible := showReopen || reopen.Focused()
	if reopenVisible {
		if hasSep {
			sepEl.Opacity(0).AccessHidden(true)
		}
		ageSlot.Opacity(0).AccessHidden(true)
	} else {
		reopen.Opacity(0)
	}
	reopen.Children(func() { kit.AgentResetIcon.StandardView(c, sideTones.Section) })
	reopen.OnClick(func() { s.h.SetSessionSettled(sess.ID, false) })
	return btn
}

func (s *Controller) renderCompactPinnedSidebarSessionRow(c *ui.Context, row ui.Element, rc *sidebarRowRenderCtx, openSession func()) ui.Element {
	t, p, m, tx := rc.t, rc.p, rc.m, rc.tx
	sess := rc.sess
	keyPrefix, title, projLabel, projText := rc.keyPrefix, rc.title, rc.projLabel, rc.projText
	statusTip, statusTone := rc.statusTip, rc.statusTone
	monogramSize, monogramRadius, pinW, pinH := rc.monogramSize, rc.monogramRadius, rc.pinW, rc.pinH
	sideTones, labelColor, titleWeight := rc.sideTones, rc.labelColor, rc.titleWeight
	active, glass := rc.flags.active, rc.flags.glass
	activelyRunning, hasPin, hasFork := rc.work.activelyRunning, rc.work.hasPin, rc.work.hasFork
	rowHovered, showAction := rc.frame.rowHovered, rc.frame.showAction

	rowPadV, rowPadH := float32(3), float32(8)
	rc.titleLineH = max(float32(18), rc.sessRowH-2*rowPadV)
	padRight := rowPadH
	if showAction {
		padRight += 68
		if hasPin {
			padRight += pinW + 4
		}
	}
	metaFontSize := max(float32(11), m.FontSize-2)

	btn := s.compactRowButtonBase(c, row, rc, openSession)
	btn.FillWidth().Shrink(0).MinWidth(0).Padding(rowPadV, padRight, rowPadV, rowPadH).
		Gap(6).AlignItems(ui.Center).Justify(ui.Start).Tooltip(projText)

	var pinSlot ui.Element
	btn.Children(func() {
		if !rc.flags.hideProjectMeta {
			kit.RenderProjectMonogram(c, kit.ProjectMonogramOpts{
				Dark: t.Dark, P: p, Name: projLabel,
				Size: monogramSize, Radius: monogramRadius, FontSize: 7.5,
			})
		}
		if statusTip != "" {
			ui.Box(c.Key(keyPrefix+"unread-"+sess.ID)).Size(5.5, 5.5).Radius(2.75).
				Background(statusTone).Label(statusTip).Tooltip(statusTip).Shrink(0)
		}
		ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Children(func() {
			lbl := ui.Text(c, title).FontSize(max(12, m.FontSize-0.5)).FontWeight(titleWeight).
				SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).TextColor(labelColor)
			if sess.TitlePending {
				lbl.Opacity(0.55)
			}
		})
		if showAction {
			return
		}
		ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(4).Children(func() {
			if rc.pendingCount > 0 {
				badge := tx.AgentSidebarPendingBadge(rc.pendingCount)
				ui.Row(c.Key(keyPrefix+"pending-"+sess.ID)).
					Padding(1, 4).Radius(99).Gap(2.5).AlignItems(ui.Center).Shrink(0).
					Background(rc.statusColors.PendingBackground).
					Border(0.5, rc.statusColors.Pending.Alpha(0.26)).
					Tooltip(badge).Children(func() {
					kit.RenderPixelPendingBeacon(c, 8, t.Dark, kit.SidebarStatusSpritePalette(rc.statusColors.Pending))
					ui.Text(c, badge).FontSize(max(10, m.FontSize-3)).FontWeight(500).
						FontFeatures("tnum").TextColor(rc.statusColors.Pending).SingleLine()
				})
			}
			if !activelyRunning {
				s.renderSidebarRowStatusBadge(c, rc, metaFontSize)
			}
			if hasFork {
				forkTone := sideTones.Section
				if active || rowHovered {
					forkTone = sideTones.TitleRecede
				}
				ui.Box(c.Key(keyPrefix+"fork-"+sess.ID)).Size(pinW, pinH).Center().Shrink(0).Children(func() {
					kit.AgentForkIcon.StandardView(c, forkTone)
				})
			}
			if hasPin {
				pinSlot = ui.Box(c).Size(pinW, pinH).Shrink(0)
			}
			if activelyRunning {
				s.renderSidebarRowStatusBadge(c, rc, metaFontSize)
			}
		})
	})
	if glass {
		row.Border(kit.SelectionRimWidth(t.Dark), ui.Color{})
	}
	s.styleSidebarRowSurface(c, row, rc, btn.Pressed())
	s.renderSidebarRowPinAndSettle(c, pinSlot, rc, rowPadV, rowPadH)
	return btn
}
