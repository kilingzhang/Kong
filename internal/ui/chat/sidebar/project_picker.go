package sidebar

import (
	"kong/internal/agentproto"
	"slices"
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
	// used is when each project was last used, taken when the picker opens so
	// that no row moves under the pointer.
	used      map[string]int64
	usedTotal int
	// kept are the projects pinned or unpinned since the picker opened. They
	// stay listed until it closes, so an unpinned one can be pinned again.
	kept  map[string]bool
	cache projectPickerCache
}

// showDevice lists the projects of one device, or with no device the recent
// ones, as the picker opens.
func (st *agentProjectPickerState) showDevice(serverID string) {
	st.scopeServerID = serverID
	st.query = ""
	st.highlightIdx = -1
	st.shownKey = ""
}

type projectPickerRenderCtx struct {
	t             *ui.Theme
	p             kit.Palette
	tones         kit.AgentTones
	surf          kit.AgentSurfaceSpec
	tx            locales.Messages
	props         ProjectPickerProps
	st            *agentProjectPickerState
	hosts         []agentProjectPickerHost
	rows          []projectPickerRow
	totalProjects int
	multiHost     bool
	activeSID     string
	disableMotion bool
	sheet         bool
	listViewH     float32
	listGap       float32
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
		st.showDevice("")
		st.used, st.kept = nil, nil
		st.pendingFocus = true
		st.scrolledToActive = false
	}

	surf := s.h.AgentSurfaces(t, p)
	kit.PhonePopoverOrSheet(c, anchor, kit.PhonePopoverSheetOpts{Key: props.KeyID, Open: props.Open, Title: props.SheetTitle, SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder, OnOpenSheet: props.OnOpenSheet}, func(panel ui.Element, sheet bool) {
		c.OnWindowShortcut(0, ui.KeyEscape, func() { *props.Open = false })
		hosts, total := s.collectProjectPickerHostsCached(tx, st)
		if st.used == nil || st.usedTotal != total {
			st.used = projectPickerUse(s.h.ProjectUsedAt(), s.h.IndexSessions(), s.h.IndexArchivedSessions())
			st.usedTotal = total
		}
		multiHost := s.h.HasRemoteHosts() && len(hosts) > 1
		if st.scopeServerID != "" && (!multiHost || !slices.ContainsFunc(hosts, func(h agentProjectPickerHost) bool { return h.id == st.scopeServerID })) {
			st.scopeServerID = ""
		}
		rows := projectPickerRows(tx, hosts, st, multiHost, props.CurrentProjID, st.query)
		st.highlightIdx = min(st.highlightIdx, len(rows)-1)
		activeSID := ""
		if props.CurrentProjID != "" {
			if props.CurrentProjID == agentproto.CreationVirtualProjectID {
				activeSID = kit.LocalServerID
			} else {
				activeSID, _ = kit.SplitServerEntityID(props.CurrentProjID)
			}
		}

		fc := &projectPickerRenderCtx{
			t:             t,
			p:             p,
			tones:         tones,
			surf:          surf,
			tx:            tx,
			props:         props,
			st:            st,
			hosts:         hosts,
			rows:          rows,
			totalProjects: total,
			multiHost:     multiHost,
			activeSID:     activeSID,
			disableMotion: kit.MotionDisabled(s.h.Motion(), c),
			sheet:         sheet,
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
	if pc.widthValid && pc.widthLoc == loc {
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
	measureRail(tx.ProjectPickerRecent())
	for _, h := range fc.hosts {
		measureRail(h.label)
	}
	if railW > 174 {
		railW = 174
	}

	rightW = 248
	for _, h := range fc.hosts {
		deviceW := float32(0)
		if fc.multiHost {
			w, _ := c.MeasureText(0, ui.Span{Text: h.label, Size: kit.FontCaption})
			deviceW = min(w, projectPickerDeviceMaxW) + 8
		}
		for _, proj := range h.projects {
			w, _ := c.MeasureText(0, ui.Span{Text: kit.ProjectDisplayName(tx, proj), Size: kit.FontBody, Weight: kit.WeightStrong})
			rightW = max(rightW, w+deviceW+88)
		}
		// Every device's footer counts, so the picker keeps its width when
		// one is picked.
		if lbl, _, ok, _ := projectPickerFooterAction(tx, fc.hosts, h.id, s.h.IsDesktopPlatform()); ok {
			w, _ := c.MeasureText(0, ui.Span{Text: lbl, Size: kit.FontBody, Weight: kit.WeightMedium})
			rightW = max(rightW, w+68)
		}
	}
	if rightW > 332 {
		rightW = 332
	}
	pc.widthValid = true
	pc.widthLoc = loc
	pc.railW = railW
	pc.rightW = rightW
	return railW, rightW
}

// projectPickerSplitH is the height of the two-column picker: enough for the
// recent projects and for every device, and the same whichever device is
// picked, so nothing moves while the user looks around.
func (s *Controller) projectPickerSplitH(c *ui.Context, fc *projectPickerRenderCtx) float32 {
	n := len(recentProjectPickerRows(fc.hosts, fc.st.used, fc.st.kept, fc.props.CurrentProjID))
	for _, h := range fc.hosts {
		n = max(n, len(h.projects))
	}
	n = min(max(n, 3), projectPickerRecentLimit)
	rowH := kit.WorkspaceControlSize(c, 30)
	listH := 38 + 34 + float32(n)*(rowH+2) + 12 + rowH + projectPickerFooterRowsH(c, fc)
	railH := 74 + float32(len(fc.hosts))*30
	return min(max(listH, railH), 420)
}

func (s *Controller) renderProjectPickerDesktopSplit(c *ui.Context, fc *projectPickerRenderCtx, anchor, panel ui.Element) {
	winW, winH := c.Size()
	panelMaxH := min(s.projectPickerSplitH(c, fc), max(float32(236), winH*0.54))
	railW, rightW := s.measureProjectPickerWidths(c, fc)
	maxPanelW := max(float32(380), min(float32(496), winW-24))
	panelW := min(railW+rightW, maxPanelW)
	s.configureProjectPickerDesktopPanel(fc, anchor, panel, panelW, panelMaxH, 12, true)
	panel.Height(panelMaxH)

	s.renderProjectPickerMachineRail(c, fc, railW, panelMaxH)

	rightCol := ui.Column(c.Key("proj-picker-right-" + fc.props.KeyID)).
		Grow(1).MinWidth(0).MinHeight(0).Gap(0)
	rightCol.Children(func() {
		s.renderProjectPickerSearchBar(c, fc, false)
		scrollMaxH := max(float32(96), panelMaxH-84-projectPickerFooterRowsH(c, fc))
		s.renderProjectPickerScrollList(c, fc, scrollMaxH)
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
	s.renderProjectPickerScrollList(c, fc, scrollMaxH)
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
			s.renderProjectPickerListBody(c, fc)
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
		recentActive := st.scopeServerID == "" && q == ""
		recentBtn := ui.ButtonBase(c.Key("proj-picker-rail-recent-"+keyID)).
			FillWidth().Height(28).Padding(0, 8).Radius(7).Gap(6).Shrink(0).
			AlignItems(ui.Center).Justify(ui.Start).
			Label(tx.ProjectPickerRecent()).AccessSelected(recentActive)
		iconCol, txtCol := tones.Secondary, tones.Secondary
		if recentActive {
			recentBtn.Background(surf.SegmentActiveBg)
			iconCol, txtCol = p.Accent, p.Text
		} else if recentBtn.Pressed() {
			recentBtn.Background(p.Pressed)
		} else if kit.TouchHover(c, recentBtn) {
			recentBtn.Background(surf.RowHover)
		}
		recentBtn.Children(func() {
			kit.ClockIcon.StandardView(c, iconCol).Shrink(0)
			lbl := ui.Text(c, tx.ProjectPickerRecent()).FontSize(kit.FontLabel).SingleLine().Ellipsis("…").Grow(1).MinWidth(0).TextColor(txtCol)
			if recentActive {
				lbl.FontWeight(kit.WeightStrong)
			}
		})
		recentBtn.OnClick(func() {
			s.h.TouchHapticSelection(c)
			st.showDevice("")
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
						st.showDevice(host.id)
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
	fontSz := kit.FontLabel
	if touch {
		pillH, pillR, fontSz = 34, 17, kit.FontBody
	}
	sc.Children(func() {
		ui.Row(c).Gap(6).Padding(1, 2).AlignItems(ui.Center).Children(func() {
			renderPill := func(pillKey, scopeID, label, count string, connected, activeHost bool) {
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
					if count != "" {
						ui.Text(c, count).FontSize(kit.FontCaption).FontFeatures("tnum").TextColor(tones.Tertiary).SingleLine()
					}
				})
				pill.OnClick(func() {
					s.h.TouchHapticSelection(c)
					st.showDevice(scopeID)
				})
			}
			renderPill("proj-pill-recent-"+keyID, "", tx.ProjectPickerRecent(), "", true, false)
			for _, h := range fc.hosts {
				renderPill("proj-pill-"+keyID+"-"+h.id, h.id, h.label, strconv.Itoa(len(h.projects)), h.connected, h.id == fc.activeSID)
			}
		})
	})
}

func (s *Controller) renderProjectPickerSearchBar(c *ui.Context, fc *projectPickerRenderCtx, touch bool) {
	p, tones, surf, tx, st := fc.p, fc.tones, fc.surf, fc.tx, fc.st
	keyID := fc.props.KeyID
	wrapPadTop, wrapPadBot, wrapPadX := float32(7), float32(3), float32(8)
	rowH := float32(28)
	fontSize := kit.FontBody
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
			placeholder := tx.SidebarProjectSearchPlaceholder()
			if fc.multiHost {
				placeholder = tx.ProjectPickerSearchAllDevices()
			}
			in := ui.TextInputBase(c.Key("proj-picker-search-"+keyID), &st.query).
				Grow(1).MinWidth(0).Height(rowH - 4).
				FontSize(fontSize).TextColor(p.Text).PlaceholderColor(tones.Tertiary).
				Placeholder(placeholder).Label(placeholder)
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
				st.shownKey = ""
				if strings.TrimSpace(st.query) != "" {
					st.highlightIdx = 0
				} else {
					st.highlightIdx = -1
				}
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
	n := len(fc.rows)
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
		rows := fc.rows
		idx := st.highlightIdx
		if curQ != st.query {
			rows = projectPickerRows(fc.tx, fc.hosts, st, fc.multiHost, fc.props.CurrentProjID, curQ)
			idx = -1
		}
		if idx < 0 && strings.TrimSpace(curQ) != "" && len(rows) > 0 {
			idx = 0
		}
		if idx >= 0 && idx < len(rows) {
			if !rows[idx].offline() {
				s.selectProjectPickerValue(c, fc, rows[idx].proj.ID)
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
