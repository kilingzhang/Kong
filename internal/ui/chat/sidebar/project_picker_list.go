package sidebar

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/locales"
)

func (s *Controller) renderProjectPickerScrollList(c *ui.Context, fc *projectPickerRenderCtx, scrollMaxH float32, groupByHost bool) {
	scrollKey := "proj-picker-scroll-" + fc.props.KeyID + "-" + fc.st.scopeServerID
	padEnd := float32(12)
	if (!fc.multiHost && fc.allVisibleMatched <= 6) || fc.allVisibleMatched <= 5 {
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
			s.renderProjectPickerListBody(c, fc, groupByHost)
		})
	})
}

func (s *Controller) renderProjectPickerListBody(c *ui.Context, fc *projectPickerRenderCtx, groupByHost bool) {
	t, p, tones, surf, tx, st := fc.t, fc.p, fc.tones, fc.surf, fc.tx, fc.st
	q := strings.TrimSpace(st.query)
	if fc.allVisibleMatched == 0 {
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

	showGroupHeaders := groupByHost && (st.scopeServerID == "" || q != "")
	rowH := kit.WorkspaceControlSize(c, 30)
	monogramSz := float32(18)
	monogramRad := float32(4.5)
	monogramFont := float32(9.5)
	labelFont := float32(12.5)
	radius := float32(7)
	padX := float32(8)
	if fc.sheet {
		rowH = 44
		monogramSz = 22
		monogramRad = 6
		monogramFont = 10.5
		labelFont = 14
		radius = 10
		padX = 12
	}

	// A project on an offline device shows, dimmed, and cannot be picked.
	renderProjRow := func(proj agentproto.Project, idx int, offline bool) {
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
		row := ui.ButtonBase(c.Key(rowKey)).FillWidth().Height(rowH).Radius(radius).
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
		case !offline && (kit.TouchHover(c, row) || isHighlighted):
			row.Background(surf.RowHover)
		}
		kit.ApplyTouchPressScale(c, row, 0.985, fc.disableMotion)
		row.Children(func() {
			kit.RenderProjectMonogram(c, kit.ProjectMonogramOpts{Dark: t.Dark, P: p, Name: proj.Name, Size: monogramSz, Radius: monogramRad, FontSize: monogramFont})
			lbl := ui.Text(c, projLabel).FontSize(labelFont).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).TextColor(p.Text)
			if isActive {
				lbl.FontWeight(600)
			}
			if proj.PinnedAt != nil {
				kit.AgentPinFillIcon.StandardView(c, tones.Tertiary).Shrink(0)
			}
			if isActive {
				kit.AgentCheckIcon.StandardView(c, p.Accent).Shrink(0)
			}
		})
		row.OnClick(func() { s.selectProjectPickerValue(c, fc, proj.ID) })
	}

	if !showGroupHeaders && fc.allVisibleMatched > 15 && fc.listViewH > 0 {
		var projs []agentproto.Project
		offline := false
		for _, h := range fc.visibleHosts {
			if len(h.projects) > 0 {
				projs, offline = h.projects, !h.connected
				break
			}
		}
		if len(projs) == fc.allVisibleMatched {
			overscan := max(float32(140), fc.listViewH*0.35)
			first, last, topH, botH, virtual := kit.VirtualRowRange(st.cache.listScroll.Y, fc.listViewH, 0, rowH, fc.listGap, len(projs), overscan)
			if virtual && ((st.highlightIdx >= 0 && (st.highlightIdx < first || st.highlightIdx >= last)) || (!st.scrolledToActive && q == "" && fc.props.CurrentProjID != "")) {
				virtual = false
			}
			if virtual {
				if topH > 0 {
					ui.Box(c.Key("proj-picker-vpad-top")).FillWidth().Height(topH).Shrink(0)
				}
				for i := first; i < last; i++ {
					renderProjRow(projs[i], i, offline)
				}
				if botH > 0 {
					ui.Box(c.Key("proj-picker-vpad-bot")).FillWidth().Height(botH).Shrink(0)
				}
				return
			}
		}
	}

	flatIdx := 0
	for hi, h := range fc.visibleHosts {
		if len(h.projects) == 0 {
			continue
		}
		if showGroupHeaders {
			host := h
			topPad := float32(2)
			if hi > 0 {
				topPad = 6
			}
			ui.Row(c.Key("proj-picker-hdr-"+fc.props.KeyID+"-"+host.id)).
				FillWidth().Padding(topPad, 4, 2, 8).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				ui.Row(c).Grow(1).MinWidth(0).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, host.label).FontSize(11).FontWeight(600).TextColor(tones.Tertiary).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
					if status := s.projectPickerOfflineStatus(tx, p, host); status != "" {
						ui.Text(c, status).FontSize(11).TextColor(tones.Tertiary.Alpha(0.8)).SingleLine().Ellipsis("…").Shrink(2).MinWidth(0)
					}
				})
				if host.canOpenFolder {
					tip := tx.ChatOpenFolder()
					val := "__add_project__"
					if host.id != kit.LocalServerID {
						tip = tx.RemoteOpenFolderOnHost(host.label)
						val = "__add_remote_project__:" + host.id
					}
					quickSz := float32(22)
					if fc.sheet {
						quickSz = 28
					}
					quickBtn := ui.ButtonBase(c.Key("proj-picker-host-add-"+fc.props.KeyID+"-"+host.id)).
						Size(quickSz, quickSz).Radius(6).Center().Shrink(0).
						Label(tip).Tooltip(tip)
					iconCol := tones.Tertiary
					if quickBtn.Pressed() {
						quickBtn.Background(p.Pressed)
						iconCol = p.Accent
					} else if kit.TouchHover(c, quickBtn) {
						quickBtn.Background(surf.RowHover)
						iconCol = p.Accent
					}
					kit.ApplyTouchPressScale(c, quickBtn, 0.92, fc.disableMotion)
					quickBtn.Children(func() { kit.AgentFolderPlusIcon.StandardView(c, iconCol) })
					quickBtn.OnClick(func() { s.selectProjectPickerValue(c, fc, val) })
				}
			})
		}
		for _, pItem := range h.projects {
			renderProjRow(pItem, flatIdx, !h.connected)
			flatIdx++
		}
	}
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

// projectPickerOfflineStatus is what a device group's header says when the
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
