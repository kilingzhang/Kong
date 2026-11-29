package sidebar

import (
	"kong/internal/agentproto"
	"runtime"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/locales"

	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
)


type agentProjectPickerHost struct {
	id            string
	label         string
	connected     bool
	canOpenFolder bool
	projects      []agentproto.Project
}

type agentProjectPickerStateKey struct {
	keyID string
}

type agentProjectPickerState struct {
	query            string
	scopeServerID    string
	highlightIdx     int
	shownKey         string
	wasOpen          bool
	pendingFocus     bool
	scrolledToActive bool
}

type projectPickerAction struct {
	key   string
	value string
}

type projectPickerRenderCtx struct {
	t                 *ui.Theme
	p                 kit.Palette
	tones             kit.AgentTones
	surf              kit.AgentSurfaceSpec
	tx                locales.Messages
	props             ProjectPickerProps
	st                *agentProjectPickerState
	hosts             []agentProjectPickerHost
	visibleHosts      []agentProjectPickerHost
	totalProjects     int
	multiHost         bool
	activeSID         string
	disableMotion     bool
	sheet             bool
	flatProjectKeys   []projectPickerAction
	allVisibleMatched int
}

func (s *Controller) collectProjectPickerHosts() ([]agentProjectPickerHost, int) {
	allProjs := s.h.UserProjects()
	if s.h.IsDesktopPlatform() && runtime.GOOS == "darwin" && !s.h.HasCreationProject() {
		allProjs = append(allProjs, agentproto.Project{
			ID:   agentproto.CreationVirtualProjectID,
			Name: agentproto.CreationProjectName,
			Meta: map[string]string{agentproto.ProjectMetaSystemKey: agentproto.SessionRoleCreation},
		})
	}

	buckets := make(map[string]*agentProjectPickerHost)
	remotes := s.h.RemoteHosts()
	remoteByID := make(map[string]RemoteHostInfo, len(remotes))
	for _, r := range remotes {
		remoteByID[r.ID] = r
	}
	order := make([]string, 0, 8)
	ensureBucket := func(sid string) *agentProjectPickerHost {
		if b, ok := buckets[sid]; ok {
			return b
		}
		b := &agentProjectPickerHost{
			id:    sid,
			label: s.h.ServerLabel(sid),
		}
		if sid == kit.LocalServerID {
			b.connected = s.h.IsDesktopPlatform() || s.h.LocalServerConnected()
			b.canOpenFolder = s.h.IsDesktopPlatform()
		} else if rc, ok := remoteByID[sid]; ok {
			b.connected = rc.Connected
			b.canOpenFolder = rc.Connected
		}
		buckets[sid] = b
		order = append(order, sid)
		return b
	}

	ensureBucket(kit.LocalServerID)
	for _, rec := range remotes {
		if rec.Disabled {
			continue
		}
		ensureBucket(rec.ID)
	}
	for _, proj := range allProjs {
		sid := kit.LocalServerID
		if proj.ID != agentproto.CreationVirtualProjectID {
			sid, _ = kit.SplitServerEntityID(proj.ID)
		}
		b := ensureBucket(sid)
		b.projects = append(b.projects, proj)
	}

	hosts := make([]agentProjectPickerHost, 0, len(order))
	total := 0
	for _, sid := range order {
		b := buckets[sid]
		if len(b.projects) == 0 && !b.connected && sid != kit.LocalServerID {
			continue
		}
		if sid == kit.LocalServerID && len(b.projects) == 0 && !s.h.IsDesktopPlatform() && !b.connected {
			continue
		}
		hosts = append(hosts, *b)
		total += len(b.projects)
	}
	return hosts, total
}

func (s *Controller) filterProjectPickerHosts(tx locales.Messages, hosts []agentProjectPickerHost, scopeSID, query string) ([]agentProjectPickerHost, int) {
	q := strings.ToLower(strings.TrimSpace(query))
	out := make([]agentProjectPickerHost, 0, len(hosts))
	count := 0
	for _, h := range hosts {
		if q == "" && scopeSID != "" && h.id != scopeSID {
			continue
		}
		if q == "" {
			out = append(out, h)
			count += len(h.projects)
			continue
		}
		hostMatch := strings.Contains(strings.ToLower(h.label), q)
		matched := make([]agentproto.Project, 0, len(h.projects))
		for _, proj := range h.projects {
			disp := kit.ProjectDisplayName(tx, proj)
			if hostMatch ||
				strings.Contains(strings.ToLower(disp), q) ||
				strings.Contains(strings.ToLower(proj.Name), q) ||
				strings.Contains(strings.ToLower(proj.RootPath), q) {
				matched = append(matched, proj)
			}
		}
		if len(matched) > 0 {
			hCopy := h
			hCopy.projects = matched
			out = append(out, hCopy)
			count += len(matched)
		}
	}
	return out, count
}

func projectPickerFooterAction(tx locales.Messages, hosts []agentProjectPickerHost, scopeSID string, isDesktop bool) (label, value string, connected bool, hostLabel string) {
	if scopeSID == "" || scopeSID == kit.LocalServerID {
		if isDesktop {
			return tx.AgentAddProject(), "__add_project__", true, ""
		}
		for _, h := range hosts {
			if h.canOpenFolder {
				if h.id == kit.LocalServerID {
					return tx.AgentAddProject(), "__add_project__", true, h.label
				}
				return tx.RemoteOpenFolderOnHost(h.label), "__add_remote_project__:" + h.id, true, h.label
			}
		}
		return "", "", false, ""
	}
	for _, h := range hosts {
		if h.id == scopeSID {
			if h.canOpenFolder {
				return tx.RemoteOpenFolderOnHost(h.label), "__add_remote_project__:" + h.id, true, h.label
			}
			return "", "", false, h.label
		}
	}
	return "", "", false, ""
}

func (s *Controller) RenderProjectPickerPopover(
	c *ui.Context, t *ui.Theme, p kit.Palette, tones kit.AgentTones, tx locales.Messages,
	anchor ui.Element, props ProjectPickerProps,
) {
	if props.Open == nil {
		return
	}
	st := ui.Local(c.Root(), agentProjectPickerStateKey{props.KeyID}, func() agentProjectPickerState {
		return agentProjectPickerState{highlightIdx: -1}
	})
	if !*props.Open {
		st.wasOpen = false
		st.scrolledToActive = false
		return
	}
	if !st.wasOpen {
		st.wasOpen = true
		st.query = ""
		st.scopeServerID = ""
		st.highlightIdx = -1
		st.shownKey = ""
		st.pendingFocus = true
		st.scrolledToActive = false
	}

	surf := s.h.AgentSurfaces(t, p)
	kit.PhonePopoverOrSheet(c, anchor, kit.PhonePopoverSheetOpts{Key: props.KeyID, Open: props.Open, Title: props.SheetTitle, SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder, OnOpenSheet: props.OnOpenSheet}, func(panel ui.Element, sheet bool) {
		c.OnWindowShortcut(0, ui.KeyEscape, func() { *props.Open = false })
		hosts, total := s.collectProjectPickerHosts()
		if st.scopeServerID != "" {
			validScope := false
			for _, h := range hosts {
				if h.id == st.scopeServerID {
					validScope = true
					break
				}
			}
			if !validScope {
				st.scopeServerID = ""
			}
		}
		visibleHosts, visibleCount := s.filterProjectPickerHosts(tx, hosts, st.scopeServerID, st.query)
		activeSID := ""
		if props.CurrentProjID != "" {
			if props.CurrentProjID == agentproto.CreationVirtualProjectID {
				activeSID = kit.LocalServerID
			} else {
				activeSID, _ = kit.SplitServerEntityID(props.CurrentProjID)
			}
		}

		fc := &projectPickerRenderCtx{
			t:                 t,
			p:                 p,
			tones:             tones,
			surf:              surf,
			tx:                tx,
			props:             props,
			st:                st,
			hosts:             hosts,
			visibleHosts:      visibleHosts,
			totalProjects:     total,
			multiHost:         s.h.HasRemoteHosts() && len(hosts) > 1,
			activeSID:         activeSID,
			disableMotion:     kit.MotionDisabled(s.h.Motion(), c),
			sheet:             sheet,
			allVisibleMatched: visibleCount,
		}
		for _, h := range visibleHosts {
			for _, proj := range h.projects {
				fc.flatProjectKeys = append(fc.flatProjectKeys, projectPickerAction{
					key:   "proj-" + proj.ID,
					value: proj.ID,
				})
			}
		}
		if st.highlightIdx >= len(fc.flatProjectKeys) {
			st.highlightIdx = len(fc.flatProjectKeys) - 1
		}

		if sheet {
			s.renderProjectPickerMobileSheet(c, fc)
			return
		}
		winW, _ := c.Size()
		if fc.multiHost && winW >= 460 {
			s.renderProjectPickerDesktopSplit(c, fc, anchor, panel)
			return
		}
		s.renderProjectPickerDesktopSingle(c, fc, anchor, panel)
	})
}

func (s *Controller) selectProjectPickerValue(c *ui.Context, fc *projectPickerRenderCtx, value string) {
	s.h.TouchHapticSelection(c)
	if fc.props.Selected != nil {
		*fc.props.Selected = value
	}
	*fc.props.Open = false
	c.Invalidate()
}

func (s *Controller) configureProjectPickerDesktopPanel(fc *projectPickerRenderCtx, anchor, panel ui.Element, width, maxH, radius float32, rowLayout bool) {
	attachFrom, attachTo := fc.props.AttachFrom, fc.props.AttachTo
	if attachFrom == 0 && attachTo == 0 {
		attachFrom, attachTo = ui.AnchorBottomStart, ui.AnchorTopStart
	}
	if rowLayout {
		panel.Row().AlignItems(ui.Stretch).Clip()
	} else {
		panel.Column().Clip()
	}
	if attachFrom == ui.AnchorTopStart {
		panel.Margin(0, 0, 6, 0)
	} else {
		panel.Margin(6, 0, 0, 0)
	}
	panel.Width(width).MaxWidthPercent(95).MaxHeight(maxH).Padding(0).Gap(0).Radius(radius).
		Background(fc.surf.PopoverBg).Border(1, fc.surf.PopoverBorder).AttachEdgeMargin(10).
		AttachTo(anchor, attachFrom, attachTo).
		Label(fc.tx.PaletteSectionProjects())
	if fc.t.Dark {
		panel.Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.44))
	} else {
		panel.Shadow(0, 10, 28, -2, ui.RGBA(15, 15, 22, 0.14))
	}
}

func (s *Controller) measureProjectPickerWidths(c *ui.Context, fc *projectPickerRenderCtx) (railW, rightW float32) {
	tx := fc.tx
	railW = 136
	measureRail := func(lbl string) {
		if lbl == "" {
			return
		}
		w, _ := c.MeasureText(0, ui.Span{Text: lbl, Size: 12, Weight: 600})
		if need := w + 76; need > railW {
			railW = need
		}
	}
	measureRail(tx.ProjectPickerAll())
	for _, h := range fc.hosts {
		measureRail(h.label)
	}
	if railW > 174 {
		railW = 174
	}

	rightW = 248
	measureRight := func(lbl string) {
		if lbl == "" {
			return
		}
		w, _ := c.MeasureText(0, ui.Span{Text: lbl, Size: 12.5, Weight: 500})
		if need := w + 88; need > rightW {
			rightW = need
		}
	}
	for _, h := range fc.hosts {
		for _, proj := range h.projects {
			measureRight(kit.ProjectDisplayName(tx, proj))
		}
	}
	if lbl, _, ok, _ := projectPickerFooterAction(tx, fc.hosts, fc.st.scopeServerID, s.h.IsDesktopPlatform()); ok {
		w, _ := c.MeasureText(0, ui.Span{Text: lbl, Size: 12.5, Weight: 500})
		if need := w + 68; need > rightW {
			rightW = need
		}
	}
	if rightW > 332 {
		rightW = 332
	}
	return railW, rightW
}

func (s *Controller) renderProjectPickerDesktopSplit(c *ui.Context, fc *projectPickerRenderCtx, anchor, panel ui.Element) {
	winW, winH := c.Size()
	panelMaxH := min(float32(368), max(float32(236), winH*0.54))
	railW, rightW := s.measureProjectPickerWidths(c, fc)
	maxPanelW := max(float32(380), min(float32(496), winW-24))
	panelW := min(railW+rightW, maxPanelW)
	s.configureProjectPickerDesktopPanel(fc, anchor, panel, panelW, panelMaxH, 12, true)

	s.renderProjectPickerMachineRail(c, fc, railW, panelMaxH)

	rightCol := ui.Column(c.Key("proj-picker-right-" + fc.props.KeyID)).
		Grow(1).MinWidth(0).MinHeight(0).Gap(0)
	rightCol.Children(func() {
		s.renderProjectPickerSearchBar(c, fc, false)
		scrollMaxH := max(float32(96), panelMaxH-84)
		s.renderProjectPickerScrollList(c, fc, scrollMaxH, true)
		s.renderProjectPickerFooter(c, fc)
	})
}

func (s *Controller) renderProjectPickerDesktopSingle(c *ui.Context, fc *projectPickerRenderCtx, anchor, panel ui.Element) {
	winW, winH := c.Size()
	panelMaxH := min(float32(360), max(float32(220), winH*0.54))
	_, rightW := s.measureProjectPickerWidths(c, fc)
	maxPanelW := max(float32(232), min(float32(328), winW-24))
	panelW := min(max(float32(236), rightW), maxPanelW)
	s.configureProjectPickerDesktopPanel(fc, anchor, panel, panelW, panelMaxH, 10, false)

	showSearch := fc.totalProjects > 6 || fc.multiHost
	if showSearch {
		s.renderProjectPickerSearchBar(c, fc, false)
	}
	if fc.multiHost {
		ui.Box(c).Padding(5, 8, 2, 8).FillWidth().Shrink(0).Children(func() {
			s.renderProjectPickerMachinePills(c, fc, false)
		})
	}
	reservedH := float32(44)
	if showSearch {
		reservedH += 36
	}
	if fc.multiHost {
		reservedH += 34
	}
	scrollMaxH := max(float32(96), panelMaxH-reservedH)
	s.renderProjectPickerScrollList(c, fc, scrollMaxH, fc.multiHost)
	s.renderProjectPickerFooter(c, fc)
}

func (s *Controller) renderProjectPickerMobileSheet(c *ui.Context, fc *projectPickerRenderCtx) {
	surf := fc.surf
	showSearch := fc.totalProjects > 6 || fc.multiHost
	ui.Column(c.Key("proj-picker-sheet-top-"+fc.props.KeyID)).FillWidth().Shrink(0).Gap(8).Padding(0, 0, 4, 0).Children(func() {
		if fc.multiHost {
			s.renderProjectPickerMachinePills(c, fc, true)
		}
		if showSearch {
			s.renderProjectPickerSearchBar(c, fc, true)
		}
	})
	ui.Scroll(c.Key("proj-picker-sheet-scroll-"+fc.props.KeyID+"-"+fc.st.scopeServerID)).
		FillWidth().Grow(1).MinHeight(0).ScrollbarAxes(false, true).Children(func() {
		ui.Column(c).FillWidth().Gap(3).Padding(2, 0, 10, 0).Children(func() {
			s.renderProjectPickerListBody(c, fc, fc.multiHost)
		})
	})
	if lbl, val, ok, hostLbl := projectPickerFooterAction(fc.tx, fc.hosts, fc.st.scopeServerID, s.h.IsDesktopPlatform()); ok || hostLbl != "" {
		ui.Box(c).Height(0.5).FillWidth().Margin(4, 0, 6, 0).Background(surf.PopoverBorder).Shrink(0)
		if ok {
			btn := ui.ButtonBase(c.Key("proj-picker-sheet-add-"+fc.props.KeyID)).
				FillWidth().Height(46).Padding(0, 12).Radius(10).Gap(10).Shrink(0).
				AlignItems(ui.Center).Justify(ui.Start).Label(lbl)
			if btn.Pressed() {
				btn.Background(fc.p.Pressed)
			} else {
				btn.Background(fc.p.SurfaceSubtle)
			}
			kit.ApplyTouchPressScale(c, btn, 0.98, fc.disableMotion)
			btn.Children(func() {
				kit.AgentFolderPlusIcon.StandardView(c, fc.p.Accent).Shrink(0)
				ui.Text(c, lbl).FontSize(13.5).FontWeight(500).TextColor(fc.p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			})
			btn.OnClick(func() { s.selectProjectPickerValue(c, fc, val) })
		} else {
			ui.Row(c).FillWidth().Padding(8, 12).Shrink(0).Children(func() {
				ui.Text(c, fc.tx.RemoteHostNotConnected(hostLbl)).FontSize(12.5).TextColor(fc.tones.Tertiary).SingleLine().Ellipsis("…")
			})
		}
	}
}

func (s *Controller) renderProjectPickerMachineRail(c *ui.Context, fc *projectPickerRenderCtx, railW, panelMaxH float32) {
	p, tones, surf, tx, st := fc.p, fc.tones, fc.surf, fc.tx, fc.st
	keyID := fc.props.KeyID
	q := strings.TrimSpace(st.query)
	ui.Column(c.Key("proj-picker-rail-"+keyID)).Width(railW).Shrink(0).MinHeight(0).
		Padding(7, 6).Gap(3).
		Background(p.SurfaceSubtle.Alpha(0.48)).
		BorderWidth(0, 1, 0, 0).BorderColor(surf.PopoverBorder).Children(func() {
		allActive := st.scopeServerID == "" && q == ""
		allBtn := ui.ButtonBase(c.Key("proj-picker-rail-all-"+keyID)).
			FillWidth().Height(28).Padding(0, 8).Radius(7).Gap(6).Shrink(0).
			AlignItems(ui.Center).Justify(ui.Start).
			Label(tx.ProjectPickerAll()).AccessSelected(allActive)
		allIconCol, allTxtCol := tones.Secondary, tones.Secondary
		if allActive {
			allBtn.Background(surf.SegmentActiveBg)
			allIconCol, allTxtCol = p.Accent, p.Text
		} else if allBtn.Pressed() {
			allBtn.Background(p.Pressed)
		} else if kit.TouchHover(c, allBtn) {
			allBtn.Background(surf.RowHover)
		}
		allBtn.Children(func() {
			kit.AgentFolderIcon.StandardView(c, allIconCol).Shrink(0)
			lbl := ui.Text(c, tx.ProjectPickerAll()).FontSize(12).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).TextColor(allTxtCol)
			if allActive {
				lbl.FontWeight(600)
			}
			ui.Text(c, strconv.Itoa(fc.totalProjects)).FontSize(10.5).FontFeatures("tnum").TextColor(tones.Tertiary).SingleLine().Shrink(0)
		})
		allBtn.OnClick(func() {
			s.h.TouchHapticSelection(c)
			st.scopeServerID = ""
			st.query = ""
			st.highlightIdx = -1
			st.shownKey = ""
			st.pendingFocus = true
		})

		ui.Box(c).Height(1).FillWidth().Margin(2, 2).Background(surf.PopoverBorder).Shrink(0)
		ui.Row(c).FillWidth().Padding(3, 8, 1, 8).Shrink(0).Children(func() {
			ui.Text(c, tx.SidebarMachines()).FontSize(10.5).FontWeight(600).TextColor(tones.Tertiary).SingleLine()
		})

		railScrollMaxH := max(float32(72), panelMaxH-78)
		ui.Scroll(c.Key("proj-picker-rail-scroll-"+keyID)).FillWidth().Grow(1).Shrink(1).MinHeight(0).MaxHeight(railScrollMaxH).
			ScrollbarAxes(false, true).Children(func() {
			ui.Column(c).FillWidth().Gap(2).Children(func() {
				for _, h := range fc.hosts {
					host := h
					selected := st.scopeServerID == host.id && q == ""
					hostBtn := ui.ButtonBase(c.Key("proj-picker-rail-host-"+keyID+"-"+host.id)).
						FillWidth().Height(28).Padding(0, 8).Radius(7).Gap(6).
						AlignItems(ui.Center).Justify(ui.Start).
						Label(host.label).AccessSelected(selected)
					iconCol, txtCol := tones.Secondary, tones.Secondary
					if selected {
						hostBtn.Background(surf.SegmentActiveBg)
						iconCol, txtCol = p.Accent, p.Text
					} else if hostBtn.Pressed() {
						hostBtn.Background(p.Pressed)
					} else if kit.TouchHover(c, hostBtn) {
						hostBtn.Background(surf.RowHover)
					}
					if !host.connected {
						hostBtn.Opacity(0.55)
					}
					hostBtn.Children(func() {
						kit.SidebarMachineIcon.StandardView(c, iconCol).Shrink(0)
						lbl := ui.Text(c, host.label).FontSize(12).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).TextColor(txtCol)
						if selected {
							lbl.FontWeight(600)
						}
						if host.id == fc.activeSID {
							ui.Box(c).Size(5, 5).Radius(2.5).Background(p.Accent).Shrink(0)
						}
						ui.Text(c, strconv.Itoa(len(host.projects))).FontSize(10.5).FontFeatures("tnum").TextColor(tones.Tertiary).SingleLine().Shrink(0)
					})
					hostBtn.OnClick(func() {
						s.h.TouchHapticSelection(c)
						st.scopeServerID = host.id
						st.query = ""
						st.highlightIdx = -1
						st.shownKey = ""
						st.pendingFocus = true
					})
				}
			})
		})
	})
}

func (s *Controller) renderProjectPickerMachinePills(c *ui.Context, fc *projectPickerRenderCtx, touch bool) {
	p, tones, surf, tx, st := fc.p, fc.tones, fc.surf, fc.tx, fc.st
	keyID := fc.props.KeyID
	q := strings.TrimSpace(st.query)
	scrollSt := ui.Local(c.Root(), "proj-picker-pills-st-"+keyID, func() ui.ScrollState { return ui.ScrollState{} })
	sc := ui.ScrollHorizontal(c.Key("proj-picker-pills-"+keyID)).FillWidth().TrackScroll(scrollSt).ScrollbarAxes(false, false)
	kit.ApplyHorizontalScrollFadeMask(sc, scrollSt)
	pillH := float32(26)
	pillR := float32(13)
	fontSz := float32(11.5)
	if touch {
		pillH, pillR, fontSz = 34, 17, 12.5
	}
	sc.Children(func() {
		ui.Row(c).Gap(6).Padding(1, 2).AlignItems(ui.Center).Children(func() {
			renderPill := func(pillKey, scopeID, label string, count int, connected, activeHost bool) {
				active := st.scopeServerID == scopeID && q == ""
				pill := ui.ButtonBase(c.Key(pillKey)).Height(pillH).Padding(0, 10).Radius(pillR).Gap(5).
					Shrink(0).AlignItems(ui.Center).Justify(ui.Center).
					Label(label).AccessSelected(active)
				txtCol := tones.Secondary
				if active {
					pill.Background(surf.SegmentActiveBg).Border(1, p.Accent.Alpha(0.35))
					txtCol = p.Text
				} else if pill.Pressed() {
					pill.Background(p.Pressed)
					txtCol = p.Text
				} else {
					pill.Background(surf.SegmentTrackBg)
				}
				if !connected {
					pill.Opacity(0.55)
				}
				kit.ApplyTouchPressScale(c, pill, 0.96, fc.disableMotion)
				pill.Children(func() {
					if activeHost && !active {
						ui.Box(c).Size(5, 5).Radius(2.5).Background(p.Accent).Shrink(0)
					}
					lbl := ui.Text(c, label).FontSize(fontSz).SingleLine().TextColor(txtCol)
					if active {
						lbl.FontWeight(600)
					}
					ui.Text(c, strconv.Itoa(count)).FontSize(10.5).FontFeatures("tnum").TextColor(tones.Tertiary).SingleLine()
				})
				pill.OnClick(func() {
					s.h.TouchHapticSelection(c)
					st.scopeServerID = scopeID
					st.query = ""
					st.highlightIdx = -1
					st.shownKey = ""
				})
			}
			renderPill("proj-pill-all-"+keyID, "", tx.ProjectPickerAll(), fc.totalProjects, true, false)
			for _, h := range fc.hosts {
				renderPill("proj-pill-"+keyID+"-"+h.id, h.id, h.label, len(h.projects), h.connected, h.id == fc.activeSID)
			}
		})
	})
}

func (s *Controller) renderProjectPickerSearchBar(c *ui.Context, fc *projectPickerRenderCtx, touch bool) {
	p, tones, surf, tx, st := fc.p, fc.tones, fc.surf, fc.tx, fc.st
	keyID := fc.props.KeyID
	wrapPadTop, wrapPadBot, wrapPadX := float32(7), float32(3), float32(8)
	rowH := float32(28)
	fontSize := float32(12.5)
	if touch {
		wrapPadTop, wrapPadBot, wrapPadX, rowH, fontSize = 0, 0, 0, 38, 14
	}
	ui.Box(c).Padding(wrapPadTop, wrapPadX, wrapPadBot, wrapPadX).FillWidth().Shrink(0).Children(func() {
		searchRow := ui.Row(c.Key("proj-picker-search-box-"+keyID)).FillWidth().Height(rowH).
			Padding(0, 6).Gap(6).AlignItems(ui.Center)
		if touch {
			searchRow.Padding(0, 10).Radius(10).Background(surf.SegmentTrackBg).Border(1, surf.PopoverBorder.Alpha(0.65))
		} else {
			searchRow.BorderWidth(0, 0, 1, 0).BorderColor(surf.PopoverBorder)
		}
		searchRow.Children(func() {
			kit.AgentSearchIcon.StandardView(c, tones.Tertiary).Shrink(0)
			in := ui.TextInputBase(c.Key("proj-picker-search-"+keyID), &st.query).
				Grow(1).MinWidth(0).Height(rowH - 4).
				FontSize(fontSize).TextColor(p.Text).PlaceholderColor(tones.Tertiary).
				Placeholder(tx.SidebarProjectSearchPlaceholder()).Label(tx.SidebarProjectSearchPlaceholder())
			if !touch && st.pendingFocus {
				st.pendingFocus = false
				in.Focus()
			}
			if in.Focused() {
				if touch {
					searchRow.Border(1, p.Accent.Alpha(0.75))
				} else {
					searchRow.BorderColor(p.Accent)
				}
			}
			in.OnChange(func() {
				if q := strings.TrimSpace(st.query); q != "" {
					_, cnt := s.filterProjectPickerHosts(tx, fc.hosts, st.scopeServerID, q)
					if cnt > 0 {
						st.highlightIdx = 0
					} else {
						st.highlightIdx = -1
					}
				} else {
					st.highlightIdx = -1
				}
				st.shownKey = ""
			})
			in.OnTextKey(func(k ui.TextKey) bool {
				return s.handleProjectPickerSearchKey(c, fc, k)
			})
			if st.query != "" {
				clrSz := float32(18)
				if touch {
					clrSz = 28
				}
				clr := ui.ButtonBase(c.Key("proj-picker-search-clear-"+keyID)).
					Size(clrSz, clrSz).Radius(clrSz / 2).Center().Shrink(0).KeepFocus().
					Label(tx.SidebarSearchClear()).Tooltip(tx.SidebarSearchClear())
				if clr.Pressed() {
					clr.Background(p.Pressed)
				} else if !touch && kit.TouchHover(c, clr) {
					clr.Background(surf.RowHover)
				}
				clr.Children(func() { kit.CloseIcon.StandardView(c, tones.Tertiary) })
				clr.OnClick(func() {
					s.h.TouchHapticLight(c)
					st.query = ""
					st.highlightIdx = -1
					st.shownKey = ""
					if !touch {
						in.Focus()
					}
				})
			}
		})
	})
}

func (s *Controller) handleProjectPickerSearchKey(c *ui.Context, fc *projectPickerRenderCtx, k ui.TextKey) bool {
	st := fc.st
	n := len(fc.flatProjectKeys)
	switch k.Key {
	case ui.KeyDown:
		if n == 0 {
			return false
		}
		if st.highlightIdx < 0 {
			st.highlightIdx = 0
		} else {
			st.highlightIdx = (st.highlightIdx + 1) % n
		}
		return true
	case ui.KeyUp:
		if n == 0 {
			return false
		}
		if st.highlightIdx < 0 {
			st.highlightIdx = n - 1
		} else {
			st.highlightIdx = (st.highlightIdx - 1 + n) % n
		}
		return true
	case ui.KeyEnter:
		curQ := k.Text()
		actions := fc.flatProjectKeys
		idx := st.highlightIdx
		if curQ != st.query {
			hostsMatched, _ := s.filterProjectPickerHosts(fc.tx, fc.hosts, st.scopeServerID, curQ)
			actions = actions[:0]
			for _, h := range hostsMatched {
				for _, proj := range h.projects {
					actions = append(actions, projectPickerAction{key: "proj-" + proj.ID, value: proj.ID})
				}
			}
			idx = -1
		}
		if idx < 0 && strings.TrimSpace(curQ) != "" && len(actions) > 0 {
			idx = 0
		}
		if idx >= 0 && idx < len(actions) {
			s.selectProjectPickerValue(c, fc, actions[idx].value)
			return true
		}
		return false
	case ui.KeyEscape:
		if fc.sheet && st.query != "" {
			st.query = ""
			st.highlightIdx = -1
			st.shownKey = ""
			k.SetText("")
			return true
		}
		st.query = ""
		st.highlightIdx = -1
		st.shownKey = ""
		*fc.props.Open = false
		return true
	}
	return false
}

func (s *Controller) renderProjectPickerScrollList(c *ui.Context, fc *projectPickerRenderCtx, scrollMaxH float32, groupByHost bool) {
	scrollKey := "proj-picker-scroll-" + fc.props.KeyID + "-" + fc.st.scopeServerID
	padEnd := float32(12)
	if (!fc.multiHost && fc.allVisibleMatched <= 6) || fc.allVisibleMatched <= 5 {
		padEnd = 6
	}
	ui.Scroll(c.Key(scrollKey)).FillWidth().Grow(1).Shrink(1).MinHeight(0).MaxHeight(scrollMaxH).
		ScrollbarAxes(false, true).Children(func() {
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
			ui.Text(c, msg).FontSize(12).TextColor(tones.Tertiary).SingleLine().Ellipsis("…")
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
				ui.Text(c, host.label).FontSize(11).FontWeight(600).TextColor(tones.Tertiary).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				if host.canOpenFolder {
					tip := tx.AgentAddProject()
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
			proj := pItem
			isActive := proj.ID == fc.props.CurrentProjID
			isHighlighted := st.highlightIdx == flatIdx
			flatIdx++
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
				Role(rowRole).Label(projLabel).Tooltip(tip).AccessSelected(isActive)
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
			case kit.TouchHover(c, row) || isHighlighted:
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
	}
}

func (s *Controller) renderProjectPickerFooter(c *ui.Context, fc *projectPickerRenderCtx) {
	p, tones, surf, tx, st := fc.p, fc.tones, fc.surf, fc.tx, fc.st
	lbl, val, ok, hostLbl := projectPickerFooterAction(tx, fc.hosts, st.scopeServerID, s.h.IsDesktopPlatform())
	if !ok && hostLbl == "" {
		return
	}
	ui.Box(c).Height(1).FillWidth().Background(surf.PopoverBorder).Shrink(0)
	ui.Box(c).FillWidth().Padding(5, 6).Shrink(0).Children(func() {
		rowH := kit.WorkspaceControlSize(c, 30)
		if !ok {
			ui.Row(c.Key("proj-picker-footer-offline-"+fc.props.KeyID)).FillWidth().Height(rowH).Padding(0, 8).
				AlignItems(ui.Center).Children(func() {
				ui.Text(c, tx.RemoteHostNotConnected(hostLbl)).FontSize(11.5).TextColor(tones.Tertiary).SingleLine().Ellipsis("…")
			})
			return
		}
		btn := ui.ButtonBase(c.Key("proj-picker-footer-add-"+fc.props.KeyID)).
			FillWidth().Height(rowH).Radius(7).Padding(0, 8).Gap(8).
			AlignItems(ui.Center).Justify(ui.Start).Label(lbl)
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
			kit.AgentFolderPlusIcon.StandardView(c, p.Accent).Shrink(0)
			ui.Text(c, lbl).FontSize(12.5).FontWeight(500).TextColor(txtCol).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		})
		btn.OnClick(func() { s.selectProjectPickerValue(c, fc, val) })
	})
}
