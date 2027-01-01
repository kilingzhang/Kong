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
	engineLabel := s.h.EngineDisplayLabel(rc.tx, s.effectiveSessionEngine(sess))
	btn := ui.ButtonBase(c.Key(rc.keyPrefix + "btn-" + sess.ID)).
		Label(cleanAgentLabel(rc.title)).Description(engineLabel).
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
	t, p, tx := rc.t, rc.p, rc.tx
	sess := rc.sess
	keyPrefix, title, projLabel := rc.keyPrefix, rc.title, rc.projLabel
	statusTip, statusTone := rc.statusTip, rc.statusTone
	sessRowH, monogramSize, monogramRadius, pinW, pinH, reopenSize := rc.sessRowH, rc.monogramSize, rc.monogramRadius, rc.pinW, rc.pinH, rc.reopenSize
	sideTones, labelColor, titleWeight := rc.sideTones, rc.labelColor, rc.titleWeight
	active, glass := rc.flags.active, rc.flags.glass
	hasFork := rc.work.hasFork
	rowHovered := rc.frame.rowHovered

	btn := s.compactRowButtonBase(c, row, rc, openSession)
	btn.FillWidth().Shrink(0).MinWidth(0).Padding(0, 8, 0, 8).
		Gap(6).AlignItems(ui.Center).Justify(ui.Start).Tooltip(compactRowTooltip(rc))
	showReopen := rowHovered || btn.Focused() || s.h.UseTouchUI(c)
	metaFontSize := kit.FontCaption
	// With one machine picked as the filter, only a session sent elsewhere has
	// something to add.
	showDevices := rc.devices.Files != "" && (rc.devices.Sent() || len(s.search.MachineFilterIDs) != 1)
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
			kit.RenderProjectMonogram(c, kit.ProjectMonogramOpts{Dark: t.Dark, P: p, Name: projLabel, Size: monogramSize, Radius: monogramRadius})
		} else {
			kit.RenderMutedProjectMonogram(c, p, projLabel, monogramSize, monogramRadius)
		}
		ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Gap(6).Children(func() {
			if statusTip != "" {
				ui.Box(c.Key(keyPrefix+"unread-"+sess.ID)).Size(5, 5).Radius(1.5).
					Background(statusTone).Label(statusTip).Tooltip(statusTip).Shrink(0)
			}
			if rc.work.botSource != nil {
				ui.Box(c.Key(keyPrefix + "bot-src-" + sess.ID)).Shrink(0).Tooltip(tx.SidebarFromBot(rc.work.botSource.Name)).Children(func() {
					kit.RenderBotPicture(c, rc.work.botSource.Face, 14)
				})
			}
			ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Children(func() {
				s.h.RenderSessionTitleMarkdown(c, SessionTitleMarkdownOpts{
					Theme: t, Session: sess, Source: title,
					FontSize: kit.FontBody, FontWeight: titleWeight, MaxLines: 1, TextColor: labelColor,
				}).
					Shrink(1).MinWidth(0)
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
				if showDevices {
					renderCompactRowAgentDevice(c, rc, metaFontSize)
					if age != "" {
						sepEl = ui.Text(c, "·").FontSize(metaFontSize).FontWeight(kit.WeightRegular).
							TextColor(sideTones.Meta.Alpha(0.55)).SingleLine().Shrink(0)
						hasSep = true
					}
				}
				ageSlot = ui.Row(c).MinWidth(ageSlotMinW).Shrink(0).
					AlignItems(ui.Center).Justify(ui.End)
				ageSlot.Children(func() {
					if age != "" {
						ui.Text(c, age).FontSize(metaFontSize).FontWeight(kit.WeightRegular).FontFeatures("tnum").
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

func (s *Controller) renderCompactActiveSidebarSessionRow(c *ui.Context, row ui.Element, rc *sidebarRowRenderCtx, openSession func()) ui.Element {
	t, p := rc.t, rc.p
	sess := rc.sess
	keyPrefix, title, projLabel := rc.keyPrefix, rc.title, rc.projLabel
	statusTip, statusTone := rc.statusTip, rc.statusTone
	monogramSize, monogramRadius, pinW := rc.monogramSize, rc.monogramRadius, rc.pinW
	labelColor, titleWeight, glass := rc.labelColor, rc.titleWeight, rc.flags.glass
	hasPin, showAction := rc.work.hasPin, rc.frame.showAction

	rowPadV, rowPadH := float32(3), float32(8)
	rc.titleLineH = max(float32(18), rc.sessRowH-2*rowPadV)
	padRight := rowPadH
	if showAction {
		padRight += 68
		if hasPin {
			padRight += pinW + 4
		}
	}
	metaFontSize := kit.FontCaption

	btn := s.compactRowButtonBase(c, row, rc, openSession)
	btn.FillWidth().Shrink(0).MinWidth(0).Padding(rowPadV, padRight, rowPadV, rowPadH).
		Gap(6).AlignItems(ui.Center).Justify(ui.Start).Tooltip(compactRowTooltip(rc))

	var pinSlot ui.Element
	btn.Children(func() {
		if rc.flags.meta == rowMetaProject {
			kit.RenderProjectMonogram(c, kit.ProjectMonogramOpts{
				Dark: t.Dark, P: p, Name: projLabel,
				Size: monogramSize, Radius: monogramRadius,
			})
		}
		if statusTip != "" {
			kit.RenderStatusDot(c.Key(keyPrefix+"unread-"+sess.ID), 6, statusTone).Label(statusTip).Tooltip(statusTip)
		}
		if rc.work.botSource != nil && rc.works.owner == "" {
			ui.Box(c.Key(keyPrefix + "bot-src-" + sess.ID)).Shrink(0).Tooltip(rc.tx.SidebarFromBot(rc.work.botSource.Name)).Children(func() {
				kit.RenderBotPicture(c, rc.work.botSource.Face, 14)
			})
		}
		ui.Row(c).Grow(1).MinWidth(0).AlignItems(ui.Center).Children(func() {
			lbl := s.h.RenderSessionTitleMarkdown(c, SessionTitleMarkdownOpts{
				Theme: t, Session: sess, Source: title,
				FontSize: kit.FontBody, FontWeight: titleWeight, MaxLines: 1, TextColor: labelColor,
			}).
				Shrink(1).MinWidth(0)
			if sess.TitlePending {
				lbl.Opacity(0.55)
			}
			if rc.works.owner != "" {
				in := rc.tx.HelperInOwner(rc.works.owner)
				ui.Text(c, in).FontSize(metaFontSize).TextColor(rc.sideTones.Meta).SingleLine().Ellipsis("…").
					Margin(0, 0, 0, 6).Shrink(3).MinWidth(0).Tooltip(in)
			}
		})
		if showAction {
			return
		}
		pinSlot = s.renderCompactRowEnd(c, rc, metaFontSize)
	})
	if glass {
		row.Border(kit.SelectionRimWidth(t.Dark), ui.Color{})
	}
	s.styleSidebarRowSurface(c, row, rc, btn.Pressed())
	s.renderSidebarRowPinAndSettle(c, pinSlot, rc, rowPadV, rowPadH)
	return btn
}

// renderCompactRowEnd draws the right end of a one-line row: what waits on the
// person or the computer, the time and state, and the pin. It returns the
// place of the pin.
func (s *Controller) renderCompactRowEnd(c *ui.Context, rc *sidebarRowRenderCtx, metaFontSize float32) (pinSlot ui.Element) {
	sess, sideTones, activelyRunning := rc.sess, rc.sideTones, rc.work.activelyRunning
	ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(4).Children(func() {
		if rc.pendingCount > 0 {
			s.renderSidebarPendingBadge(c, rc, 4, 2.5, 8)
		} else if rc.devices.Sent() {
			renderCompactRowAgentDevice(c, rc, metaFontSize)
		}
		if !activelyRunning {
			s.renderSidebarRowStatusBadge(c, rc, metaFontSize)
		}
		if help := s.rowHelpShort(sess); help != "" && !rc.room && rc.pendingCount == 0 {
			ui.Text(c, help).FontSize(metaFontSize).FontFeatures("tnum").TextColor(sideTones.Meta).SingleLine().Shrink(0)
		}
		if rc.work.hasFork {
			forkTone := sideTones.Section
			if rc.flags.active || rc.frame.rowHovered {
				forkTone = sideTones.TitleRecede
			}
			ui.Box(c.Key(rc.keyPrefix+"fork-"+sess.ID)).Size(rc.pinW, rc.pinH).Center().Shrink(0).Children(func() {
				kit.AgentForkIcon.StandardView(c, forkTone)
			})
		}
		if rc.work.hasPin {
			pinSlot = ui.Box(c).Size(rc.pinW, rc.pinH).Shrink(0)
		}
		if activelyRunning {
			s.renderSidebarRowStatusBadge(c, rc, metaFontSize)
		}
	})
	return pinSlot
}

func compactRowTooltip(rc *sidebarRowRenderCtx) string {
	if subtitle := strings.TrimSpace(rc.searchSubtitle); subtitle != "" {
		return subtitle
	}
	base := rc.projText
	if rc.works.help != "" {
		base += " · " + rc.works.help
	}
	if rc.work.botSource != nil && rc.work.botSource.Name != "" {
		base += " · " + rc.tx.SidebarFromBot(rc.work.botSource.Name)
	}
	if rc.devices.Sent() {
		return base + " · " + rc.devices.Tooltip(rc.tx)
	}
	if rc.devices.Files != "" {
		return base + " · " + rc.devices.Files
	}
	return base
}

// renderCompactRowAgentDevice names the computer a session's agent runs on. One
// line has no room for another computer with the files, which the tooltip adds.
func renderCompactRowAgentDevice(c *ui.Context, rc *sidebarRowRenderCtx, fontSize float32) {
	kit.RenderSessionDevices(c, rc.tx, kit.SessionDevicesOpts{
		Devices: rc.devices, Dark: rc.t.Dark, FontSize: fontSize, Color: rc.sideTones.Meta,
		NameMaxWidth: 64, AgentOnly: true,
	}).Shrink(0)
}
