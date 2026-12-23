package sidebar

import (
	"kong/internal/agentproto"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/locales"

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

type projectPickerCache struct {
	hostsValid bool
	idxRev     uint64
	idxMut     uint64
	gwRev      uint64
	localConn  bool
	isDesktop  bool
	hosts      []agentProjectPickerHost
	total      int

	widthValid bool
	widthScope string
	widthLoc   string
	railW      float32
	rightW     float32

	listScroll ui.ScrollState
	lastViewH  float32
}

type agentProjectPickerState struct {
	query            string
	scopeServerID    string
	highlightIdx     int
	shownKey         string
	wasOpen          bool
	pendingFocus     bool
	scrolledToActive bool
	cache            projectPickerCache
}

type projectPickerAction struct {
	key   string
	value string
	// offline marks a project on a device that cannot open it now.
	offline bool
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
	listViewH         float32
	listGap           float32
}

func (s *Controller) collectProjectPickerHostsCached(tx locales.Messages, st *agentProjectPickerState) ([]agentProjectPickerHost, int) {
	idxRev := s.h.IndexRevision()
	idxMut := s.h.IndexMutationSeq()
	gwRev := s.h.GatewayStateRev()
	localConn := s.h.LocalServerConnected()
	isDesktop := s.h.IsDesktopPlatform()
	pc := &st.cache
	if pc.hostsValid &&
		pc.idxRev == idxRev && pc.idxMut == idxMut && pc.gwRev == gwRev &&
		pc.localConn == localConn && pc.isDesktop == isDesktop {
		return pc.hosts, pc.total
	}
	hosts, total := s.collectProjectPickerHosts(tx)
	pc.hostsValid = true
	pc.idxRev = idxRev
	pc.idxMut = idxMut
	pc.gwRev = gwRev
	pc.localConn = localConn
	pc.isDesktop = isDesktop
	pc.hosts = hosts
	pc.total = total
	pc.widthValid = false
	return hosts, total
}

func (s *Controller) collectProjectPickerHosts(tx locales.Messages) ([]agentProjectPickerHost, int) {
	allProjs := s.h.FilteredProjects("")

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
		label := ""
		if rec, ok := remoteByID[sid]; ok && sid != kit.LocalServerID {
			label = kit.FirstDisplayHostLabel(rec.Label)
		}
		if label == "" {
			label = s.deviceName(tx, sid)
		}
		b := &agentProjectPickerHost{
			id:    sid,
			label: label,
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
			return tx.ChatOpenFolder(), "__add_project__", true, ""
		}
		for _, h := range hosts {
			if h.canOpenFolder {
				if h.id == kit.LocalServerID {
					return tx.ChatOpenFolder(), "__add_project__", true, h.label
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
		if !kit.PhoneSheetShown(c, props.KeyID) {
			return
		}
	} else if !st.wasOpen {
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
		hosts, total := s.collectProjectPickerHostsCached(tx, st)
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
					key:     "proj-" + proj.ID,
					value:   proj.ID,
					offline: !h.connected,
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
	loc := s.h.EffectiveLocale(c)
	pc := &fc.st.cache
	if pc.widthValid && pc.widthScope == fc.st.scopeServerID && pc.widthLoc == loc {
		return pc.railW, pc.rightW
	}
	tx := fc.tx
	railW = 136
	measureRail := func(lbl string) {
		if lbl == "" {
			return
		}
		w, _ := c.MeasureText(0, ui.Span{Text: lbl, Size: kit.FontLabel, Weight: kit.WeightStrong})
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
	pc.widthValid = true
	pc.widthScope = fc.st.scopeServerID
	pc.widthLoc = loc
	pc.railW = railW
	pc.rightW = rightW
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
		scrollMaxH := max(float32(96), panelMaxH-84-projectPickerFooterRowsH(c, fc))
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
	reservedH := 44 + projectPickerFooterRowsH(c, fc)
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
	sc := ui.Scroll(c.Key("proj-picker-sheet-scroll-"+fc.props.KeyID+"-"+fc.st.scopeServerID)).
		FillWidth().Grow(1).MinHeight(0).TrackScroll(&fc.st.cache.listScroll).ScrollbarAxes(false, true)
	if vh := sc.LayoutBounds().H; vh > 0 {
		fc.st.cache.lastViewH = vh
		fc.listViewH = vh
	} else if fc.st.cache.lastViewH > 0 {
		fc.listViewH = fc.st.cache.lastViewH
	} else if _, winH := c.Size(); winH > 0 {
		fc.listViewH = winH * 0.6
	}
	fc.listGap = 3
	sc.Children(func() {
		ui.Column(c).FillWidth().Gap(3).Padding(2, 0, 10, 0).Children(func() {
			s.renderProjectPickerListBody(c, fc, fc.multiHost)
		})
	})
	lbl, val, ok, hostLbl := projectPickerFooterAction(fc.tx, fc.hosts, fc.st.scopeServerID, s.h.IsDesktopPlatform())
	if !ok && hostLbl == "" && fc.props.OnRunElsewhere == nil {
		return
	}
	ui.Box(c).Height(0.5).FillWidth().Margin(4, 0, 6, 0).Background(surf.PopoverBorder).Shrink(0)
	switch {
	case ok:
		s.renderProjectPickerSheetAction(c, fc, "proj-picker-sheet-add-"+fc.props.KeyID, lbl, kit.AgentFolderPlusIcon, func() {
			s.selectProjectPickerValue(c, fc, val)
		})
	case hostLbl != "":
		ui.Row(c).FillWidth().Padding(8, 12).Shrink(0).Children(func() {
			ui.Text(c, fc.tx.RemoteHostNotConnected(hostLbl)).FontSize(kit.FontBody).TextColor(fc.tones.Tertiary).SingleLine().Ellipsis("…")
		})
	}
	if fc.props.OnRunElsewhere != nil {
		s.renderProjectPickerSheetAction(c, fc, "proj-picker-sheet-run-elsewhere-"+fc.props.KeyID, fc.tx.RunElsewhereMenu(), kit.SidebarMachineIcon, func() {
			s.runElsewhereFromPicker(c, fc)
		})
	}
}

func (s *Controller) renderProjectPickerSheetAction(c *ui.Context, fc *projectPickerRenderCtx, key, label string, icon kit.IconRef, onClick func()) {
	btn := ui.ButtonBase(c.Key(key)).
		FillWidth().Height(46).Padding(0, 12).Radius(10).Gap(10).Shrink(0).Margin(0, 0, 4, 0).
		AlignItems(ui.Center).Justify(ui.Start).Label(label)
	if btn.Pressed() {
		btn.Background(fc.p.Pressed)
	} else {
		btn.Background(fc.p.SurfaceSubtle)
	}
	kit.ApplyTouchPressScale(c, btn, 0.98, fc.disableMotion)
	btn.Children(func() {
		icon.StandardView(c, fc.p.Accent).Shrink(0)
		ui.Text(c, label).FontSize(kit.FontReading).FontWeight(kit.WeightMedium).TextColor(fc.p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
	})
	btn.OnClick(onClick)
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
			ui.Text(c, tx.SidebarDevices()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(tones.Tertiary).SingleLine()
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
						lbl := ui.Text(c, host.label).FontSize(kit.FontLabel).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).TextColor(txtCol)
						if selected {
							lbl.FontWeight(kit.WeightStrong)
						}
						if host.id == fc.activeSID {
							ui.Box(c).Size(5, 5).Radius(2.5).Background(p.Accent).Shrink(0)
						}
						ui.Text(c, strconv.Itoa(len(host.projects))).FontSize(kit.FontCaption).FontFeatures("tnum").TextColor(tones.Tertiary).SingleLine().Shrink(0)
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
		pillH, pillR, fontSz = 34, 17, kit.FontBody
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
						lbl.FontWeight(kit.WeightStrong)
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
		wrapPadTop, wrapPadBot, wrapPadX, rowH, fontSize = 0, 0, 0, 38, kit.FontReading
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
					actions = append(actions, projectPickerAction{key: "proj-" + proj.ID, value: proj.ID, offline: !h.connected})
				}
			}
			idx = -1
		}
		if idx < 0 && strings.TrimSpace(curQ) != "" && len(actions) > 0 {
			idx = 0
		}
		if idx >= 0 && idx < len(actions) {
			if !actions[idx].offline {
				s.selectProjectPickerValue(c, fc, actions[idx].value)
			}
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
