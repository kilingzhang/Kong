package sidebar

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/locales"
)

// projectPickerDeviceMaxW is the most room a device's name gets in a row.
const projectPickerDeviceMaxW = 120

// projectPickerPinW is the room at the end of a row for its pin.
const projectPickerPinW = 14

func (s *Controller) renderProjectPickerScrollList(c *ui.Context, fc *projectPickerRenderCtx, scrollMaxH float32) {
	s.renderProjectPickerListHeader(c, fc)
	scrollKey := "proj-picker-scroll-" + fc.props.KeyID + "-" + fc.st.scopeServerID
	padEnd := float32(12)
	if (!fc.multiHost && len(fc.rows) <= 6) || len(fc.rows) <= 5 {
		padEnd = 6
	}
	sc := ui.Scroll(c.Key(scrollKey)).FillWidth().Grow(1).Shrink(1).MinHeight(0).MaxHeight(scrollMaxH).
		TrackScroll(&fc.st.cache.listScroll).ScrollbarAxes(false, true)
	if vh := sc.LayoutBounds().H; vh > 0 {
		fc.listViewH = vh
	} else {
		fc.listViewH = scrollMaxH
	}
	fc.listGap = 2
	sc.Children(func() {
		ui.Column(c).FillWidth().Padding(5, padEnd, 5, 6).Gap(2).Role(ui.RoleListBox).Children(func() {
			s.renderProjectPickerListBody(c, fc)
		})
	})
}

func (s *Controller) renderProjectPickerListBody(c *ui.Context, fc *projectPickerRenderCtx) {
	t, p, tones, surf, tx, st := fc.t, fc.p, fc.tones, fc.surf, fc.tx, fc.st
	q := strings.TrimSpace(st.query)
	if len(fc.rows) == 0 {
		msg := tx.SidebarNoMatchingProjects()
		if q == "" && st.scopeServerID != "" {
			for _, h := range fc.hosts {
				if h.id == st.scopeServerID {
					msg = tx.ProjectPickerEmptyHost(h.label)
					break
				}
			}
		}
		ui.Row(c.Key("proj-picker-empty-"+fc.props.KeyID)).FillWidth().Padding(14, 8).Children(func() {
			ui.Text(c, msg).FontSize(kit.FontLabel).TextColor(tones.Tertiary).SingleLine().Ellipsis("…")
		})
		return
	}

	// One device's list needs no device names.
	showDevice := fc.multiHost && (st.scopeServerID == "" || q != "")
	rowH := kit.WorkspaceControlSize(c, 30)
	monogramSz := float32(18)
	monogramRad := float32(4.5)
	labelFont := kit.FontBody
	deviceFont := kit.FontCaption
	radius := float32(7)
	padX := float32(8)
	if fc.sheet {
		rowH = 44
		monogramSz = 22
		monogramRad = 6
		labelFont = kit.FontReading
		deviceFont = kit.FontLabel
		radius = 10
		padX = 12
	}

	// A project on an offline device shows, dimmed, and cannot be picked.
	renderProjRow := func(r projectPickerRow, idx int) {
		proj, offline := r.proj, r.offline()
		isActive := proj.ID == fc.props.CurrentProjID
		isHighlighted := st.highlightIdx == idx
		projLabel := kit.ProjectDisplayName(tx, proj)
		tip := pathfmt.ShortenHome(proj.RootPath)
		if proj.ID == agentproto.CreationVirtualProjectID {
			tip = tx.CreationSidebarTooltip()
		}
		rowRole := ui.RoleOption
		if fc.sheet {
			rowRole = ui.RoleButton
		}
		rowKey := "proj-picker-opt-" + fc.props.KeyID + "-" + proj.ID
		canPin := !offline && proj.ID != agentproto.CreationVirtualProjectID
		line := ui.Row(c.Key(rowKey + "-line")).FillWidth().Height(rowH).AlignItems(ui.Center).MinWidth(0)
		hovered := kit.TouchHover(c, line)
		showPin := canPin && hovered && !fc.sheet
		if canPin {
			s.h.AttachAdaptiveContextMenuLazy(c, p, line, rowKey+"-actions", projLabel, func() []kit.ActionSheetItem {
				return []kit.ActionSheetItem{s.projectPickerPinAction(fc, proj)}
			})
		}
		line.Children(func() {
			row := ui.ButtonBase(c.Key(rowKey)).FillHeight().Grow(1).MinWidth(0).Radius(radius).
				Padding(0, padX).Gap(8).AlignItems(ui.Center).Justify(ui.Start).
				Role(rowRole).Label(projLabel).Tooltip(tip).AccessSelected(isActive).Disabled(offline)
			if offline {
				row.Opacity(0.5)
			}
			if isHighlighted && st.shownKey != rowKey {
				st.shownKey = rowKey
				row.ScrollIntoView()
			} else if !st.scrolledToActive && isActive && q == "" {
				st.scrolledToActive = true
				row.ScrollIntoView()
			}
			switch {
			case row.Pressed():
				row.Background(p.Pressed)
			case isActive:
				row.Background(surf.RowSelected)
				if fc.sheet {
					row.Border(0.5, p.Accent.Alpha(0.28))
				}
			case !offline && (hovered || isHighlighted):
				row.Background(surf.RowHover)
			}
			kit.ApplyTouchPressScale(c, row, 0.985, fc.disableMotion)
			row.Children(func() {
				kit.RenderProjectMonogram(c, kit.ProjectMonogramOpts{Dark: t.Dark, P: p, Name: proj.Name, Size: monogramSz, Radius: monogramRad})
				lbl := ui.Text(c, projLabel).FontSize(labelFont).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).TextColor(p.Text)
				if isActive {
					lbl.FontWeight(kit.WeightStrong)
				}
				if showDevice {
					device := r.host.label
					if offline {
						device += " · " + tx.DevicesStatusOffline()
					}
					ui.Text(c, device).FontSize(deviceFont).TextColor(tones.Tertiary).SingleLine().Ellipsis("…").MaxWidth(projectPickerDeviceMaxW).Shrink(0)
				}
				// The pin keeps its room in every row, so device names line up.
				// The pin button lies over it while the pointer is on the row.
				ui.Row(c).Width(projectPickerPinW).Shrink(0).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
					if proj.PinnedAt != nil && !showPin {
						kit.AgentPinFillIcon.StandardView(c, tones.Tertiary).Shrink(0)
					}
				})
			})
			row.OnClick(func() { s.selectProjectPickerValue(c, fc, proj.ID) })
			if showPin {
				s.renderProjectPickerPinButton(c, fc, rowKey+"-pin", proj, rowH, padX)
			}
		})
	}

	n := len(fc.rows)
	if n > 15 && fc.listViewH > 0 {
		overscan := max(float32(140), fc.listViewH*0.35)
		first, last, topH, botH, virtual := kit.VirtualRowRange(st.cache.listScroll.Y, fc.listViewH, 0, rowH, fc.listGap, n, overscan)
		if virtual && ((st.highlightIdx >= 0 && (st.highlightIdx < first || st.highlightIdx >= last)) || (!st.scrolledToActive && q == "" && fc.props.CurrentProjID != "")) {
			virtual = false
		}
		if virtual {
			if topH > 0 {
				ui.Box(c.Key("proj-picker-vpad-top")).FillWidth().Height(topH).Shrink(0)
			}
			for i := first; i < last; i++ {
				renderProjRow(fc.rows[i], i)
			}
			if botH > 0 {
				ui.Box(c.Key("proj-picker-vpad-bot")).FillWidth().Height(botH).Shrink(0)
			}
			return
		}
	}
	for i, r := range fc.rows {
		renderProjRow(r, i)
	}
}

// projectPickerPinAction pins the project, or unpins a pinned one, which
// stays listed until the picker closes.
func (s *Controller) projectPickerPinAction(fc *projectPickerRenderCtx, proj agentproto.Project) kit.ActionSheetItem {
	label, icon := fc.tx.AgentPinProject(), kit.AgentPinIcon
	if proj.PinnedAt != nil {
		label, icon = fc.tx.AgentUnpinProject(), kit.AgentPinSlashIcon
	}
	return kit.ActionSheetItem{Label: label, Icon: &icon, Run: func() {
		if fc.st.kept == nil {
			fc.st.kept = make(map[string]bool)
		}
		fc.st.kept[proj.ID] = true
		s.h.ToggleProjectPin(proj.ID)
	}}
}

// renderProjectPickerPinButton is the pin button at the end of the row under
// the pointer, centered where a pinned row has its pin.
func (s *Controller) renderProjectPickerPinButton(c *ui.Context, fc *projectPickerRenderCtx, key string, proj agentproto.Project, rowH, padX float32) {
	const size = float32(22)
	action := s.projectPickerPinAction(fc, proj)
	btn := ui.ButtonBase(c.Key(key)).Absolute().Right(padX+projectPickerPinW/2-size/2).Top((rowH-size)/2).
		Size(size, size).Radius(6).Center().KeepFocus().Label(action.Label).Tooltip(action.Label)
	tone := fc.tones.Tertiary
	if btn.Pressed() {
		btn.Background(fc.p.Pressed)
		tone = fc.p.Text
	} else if kit.TouchHover(c, btn) {
		btn.Background(fc.p.Hover)
		tone = fc.p.Text
	}
	btn.Children(func() { action.Icon.StandardView(c, tone) })
	btn.OnClick(func() {
		s.h.TouchHapticLight(c)
		action.Run()
	})
}

// renderProjectPickerListHeader names what the list shows: the recent
// projects, one device's, or a search on all devices. A single device has
// only one list, which needs no name.
func (s *Controller) renderProjectPickerListHeader(c *ui.Context, fc *projectPickerRenderCtx) {
	// On a phone the pills above the list say it already.
	if !fc.multiHost || fc.sheet {
		return
	}
	title, status := fc.tx.ProjectPickerRecent(), ""
	if strings.TrimSpace(fc.st.query) != "" {
		title = fc.tx.SidebarAllDevices()
	} else if fc.st.scopeServerID != "" {
		for _, h := range fc.hosts {
			if h.id == fc.st.scopeServerID {
				title, status = h.label, s.projectPickerOfflineStatus(fc.tx, fc.p, h)
			}
		}
	}
	ui.Row(c.Key("proj-picker-hdr-"+fc.props.KeyID)).FillWidth().Shrink(0).
		Padding(8, 14, 2, 14).Gap(6).AlignItems(ui.Center).Children(func() {
		ui.Text(c, title).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(fc.tones.Tertiary).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
		if status != "" {
			ui.Text(c, status).FontSize(kit.FontCaption).TextColor(fc.tones.Tertiary.Alpha(0.8)).SingleLine().Ellipsis("…").Shrink(2).MinWidth(0)
		}
	})
}

// renderProjectPickerFooter is the picker's last rows: Open a Folder… on
// the device in view, and Run on Another Device… for a new chat.
func (s *Controller) renderProjectPickerFooter(c *ui.Context, fc *projectPickerRenderCtx) {
	tones, surf, tx, st := fc.tones, fc.surf, fc.tx, fc.st
	lbl, val, ok, hostLbl := projectPickerFooterAction(tx, fc.hosts, st.scopeServerID, s.h.IsDesktopPlatform())
	runElsewhere := fc.props.OnRunElsewhere
	if !ok && hostLbl == "" && runElsewhere == nil {
		return
	}
	ui.Box(c).Height(1).FillWidth().Background(surf.PopoverBorder).Shrink(0)
	ui.Column(c).FillWidth().Padding(5, 6).Gap(1).Shrink(0).Children(func() {
		rowH := kit.WorkspaceControlSize(c, 30)
		switch {
		case ok:
			s.renderProjectPickerFooterRow(c, fc, "proj-picker-footer-add-"+fc.props.KeyID, lbl, kit.AgentFolderPlusIcon, func() {
				s.selectProjectPickerValue(c, fc, val)
			})
		case hostLbl != "":
			ui.Row(c.Key("proj-picker-footer-offline-"+fc.props.KeyID)).FillWidth().Height(rowH).Padding(0, 8).
				AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.RemoteHostNotConnected(hostLbl)).FontSize(kit.FontLabel).TextColor(tones.Tertiary).SingleLine().Ellipsis("…")
			})
		}
		if runElsewhere != nil {
			s.renderProjectPickerFooterRow(c, fc, "proj-picker-footer-run-elsewhere-"+fc.props.KeyID, tx.RunElsewhereMenu(), kit.SidebarMachineIcon, func() {
				s.runElsewhereFromPicker(c, fc)
			})
		}
	})
}

// projectPickerFooterRowsH is the height of the footer rows under the
// projects, for the room the list leaves them.
func projectPickerFooterRowsH(c *ui.Context, fc *projectPickerRenderCtx) float32 {
	if fc.props.OnRunElsewhere == nil {
		return 0
	}
	return kit.WorkspaceControlSize(c, 30) + 1
}

func (s *Controller) renderProjectPickerFooterRow(c *ui.Context, fc *projectPickerRenderCtx, key, label string, icon kit.IconRef, onClick func()) {
	p, tones, surf := fc.p, fc.tones, fc.surf
	btn := ui.ButtonBase(c.Key(key)).
		FillWidth().Height(kit.WorkspaceControlSize(c, 30)).Radius(7).Padding(0, 8).Gap(8).
		AlignItems(ui.Center).Justify(ui.Start).Label(label)
	txtCol := tones.Secondary
	switch {
	case btn.Pressed():
		btn.Background(p.Pressed)
		txtCol = p.Text
	case kit.TouchHover(c, btn):
		btn.Background(surf.RowHover)
		txtCol = p.Text
	}
	kit.ApplyTouchPressScale(c, btn, 0.985, fc.disableMotion)
	btn.Children(func() {
		icon.StandardView(c, p.Accent).Shrink(0)
		ui.Text(c, label).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(txtCol).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
	})
	btn.OnClick(onClick)
}

// runElsewhereFromPicker closes the picker and opens Run on Another Device.
func (s *Controller) runElsewhereFromPicker(c *ui.Context, fc *projectPickerRenderCtx) {
	s.h.TouchHapticSelection(c)
	*fc.props.Open = false
	fc.props.OnRunElsewhere()
	c.Invalidate()
}

// projectPickerOfflineStatus is what a device's list header says when the
// device is offline: "Offline · 2 h ago"; empty while it is online.
func (s *Controller) projectPickerOfflineStatus(tx locales.Messages, p kit.Palette, host agentProjectPickerHost) string {
	if host.connected {
		return ""
	}
	if sum, ok := s.h.DeviceSummary(tx, p, host.id); ok && !sum.Online {
		return sum.Status
	}
	return tx.DevicesStatusOffline()
}
