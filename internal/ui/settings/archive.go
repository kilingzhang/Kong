package settings

import (
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/ui/kit"
	"kong/locales"
)

type ArchivedThreadGroup struct {
	Key      string
	Name     string
	Sessions []agentproto.Session
}

type ArchiveCacheState struct {
	Valid          bool
	IndexRev       uint64
	ArchCount      int
	ArchFirstID    string
	ArchLastID     string
	ProjCount      int
	Query          string
	Locale         string
	TargetServerID string
	All            []agentproto.Session
	Filtered       []agentproto.Session
	Groups         []ArchivedThreadGroup
}

func (s *Controller) archiveSettingsSessions() []agentproto.Session {
	target := s.EffectiveSettingsTarget()
	filterRemote := target != kit.LocalServerID
	filterLocal := target == kit.LocalServerID && s.host.HasRemoteHosts()
	_, archived, _ := s.host.ArchivedSessionsIndex()
	out := make([]agentproto.Session, 0, len(archived))
	for _, sess := range archived {
		if sess.IsHiddenChild() {
			continue
		}
		if filterRemote || filterLocal {
			sid, _ := kit.SplitServerEntityID(sess.ID)
			if sid != target {
				continue
			}
		}
		out = append(out, sess)
	}
	sort.SliceStable(out, func(i, j int) bool {
		left, right := archivedSessionTime(out[i]), archivedSessionTime(out[j])
		if left != right {
			return left > right
		}
		if out[i].UpdatedAt != out[j].UpdatedAt {
			return out[i].UpdatedAt > out[j].UpdatedAt
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func archivedSessionTime(sess agentproto.Session) int64 {
	if sess.ArchivedAt != nil {
		return *sess.ArchivedAt
	}
	return sess.UpdatedAt
}

func (s *Controller) archiveSettingsFilteredSessions(sessions []agentproto.Session, query string, tx locales.Messages) []agentproto.Session {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return sessions
	}
	out := make([]agentproto.Session, 0, len(sessions))
	for _, sess := range sessions {
		projectName := ""
		projectRoot := ""
		if proj, ok := s.host.FindProject(sess.ProjectID); ok {
			projectName = s.host.ProjectDisplayName(tx, proj)
			projectRoot = proj.RootPath
		}
		serverName := ""
		if sid, _ := kit.SplitServerEntityID(sess.ID); sid != kit.LocalServerID {
			serverName = s.host.ServerLabel(sid)
		}
		remoteEnv := ""
		if sess.ProviderSubagent != nil {
			remoteEnv = sess.ProviderSubagent.RemoteEnvironmentLabel
		}
		haystack := strings.Join([]string{
			sess.Title,
			sess.ID,
			sess.ActiveNativeThreadID(),
			projectName,
			projectRoot,
			serverName,
			remoteEnv,
		}, " ")
		if strings.Contains(strings.ToLower(haystack), q) {
			out = append(out, sess)
		}
	}
	return out
}

func (s *Controller) archiveSettingsGroups(sessions []agentproto.Session, tx locales.Messages) []ArchivedThreadGroup {
	groups := make([]ArchivedThreadGroup, 0, 4)
	index := make(map[string]int, 4)
	for _, sess := range sessions {
		key := sess.ProjectID
		if key == "" {
			key = "__archive_no_project__"
		}
		groupIndex, ok := index[key]
		if !ok {
			name := tx.ArchiveNoProject()
			if proj, found := s.host.FindProject(sess.ProjectID); found {
				name = s.host.ProjectDisplayName(tx, proj)
			}
			groupIndex = len(groups)
			index[key] = groupIndex
			groups = append(groups, ArchivedThreadGroup{Key: key, Name: name})
		}
		groups[groupIndex].Sessions = append(groups[groupIndex].Sessions, sess)
	}
	return groups
}

func archiveSettingsSelectedIDs(sessions []agentproto.Session, selected map[string]bool) []string {
	out := make([]string, 0, len(selected))
	for _, sess := range sessions {
		if selected[sess.ID] {
			out = append(out, sess.ID)
		}
	}
	return out
}

func (s *Controller) archiveSettingsSubpage(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	if s.ArchiveFilter.Selected == nil {
		s.ArchiveFilter.Selected = map[string]bool{}
	}
	s.host.EnsureArchivedSessionsLoadedAsync(s.EffectiveSettingsTarget())
	all, filtered, groups := s.archiveSettingsCachedLists(c, tx, s.ArchiveFilter.Query)
	kit.SettingsHeading(c, p, tx.ArchiveHeading(), true)
	if len(all) == 0 {
		s.ArchiveFilter.Selected = map[string]bool{}
		archiveSettingsEmptyCard(c, p, card, tx.ArchiveNoThreads(), tx.ArchiveEmptyHint())
		return
	}

	ui.Row(c.Key("archive-settings-search-row")).FillWidth().Gap(8).AlignItems(ui.Center).
		Margin(0, 0, 10, 0).Children(func() {
		kit.SearchIcon.StandardView(c, p.Muted).Shrink(0)
		kit.SettingsTextField(c, "archive-settings-search", &s.ArchiveFilter.Query,
			tx.ArchiveSearchLabel(), tx.ArchiveSearchPlaceholder(), 0).Grow(1)
		if s.ArchiveFilter.Query != "" {
			clear := kit.SettingsIconButton(c, "archive-settings-search-clear", p, tx.ArchiveClearSearch(), kit.CloseIcon)
			clear.OnClick(func() {
				s.ArchiveFilter.Query = ""
				s.ArchiveFilter.Selected = map[string]bool{}
				s.host.InvalidateAllWindows()
			})
		}
	})

	if len(s.ArchiveFilter.Selected) > 0 {
		visible := make(map[string]bool, len(filtered))
		for _, sess := range filtered {
			visible[sess.ID] = true
		}
		for id := range s.ArchiveFilter.Selected {
			if !visible[id] {
				delete(s.ArchiveFilter.Selected, id)
			}
		}
	}

	if len(filtered) > 0 {
		s.archiveSettingsActions(c, p, tx, filtered)
	}
	if len(filtered) == 0 {
		archiveSettingsEmptyCard(c, p, card, tx.ArchiveNoMatches(), tx.ArchiveNoMatchesHint())
		return
	}

	scrollY := s.Nav.DetailScroll.Y
	viewH := float32(680)
	if wh := s.host.Viewport().WindowH; wh > 0 {
		viewH = wh
	}
	sectionY := float32(120)
	for _, group := range groups {
		sectionY = s.archiveSettingsGroupVirtual(c, archiveSettingsGroupArgs{
			p: p, card: card, tx: tx, group: group,
			scrollY: scrollY, viewH: viewH, sectionY: sectionY,
		})
	}
}

func (s *Controller) archiveSettingsCachedLists(c *ui.Context, tx locales.Messages, query string) (all, filtered []agentproto.Session, groups []ArchivedThreadGroup) {
	rev, arch, projCount := s.host.ArchivedSessionsIndex()
	firstID, lastID := "", ""
	if len(arch) > 0 {
		firstID = arch[0].ID
		lastID = arch[len(arch)-1].ID
	}
	loc := s.host.EffectiveLocale(c)
	target := s.EffectiveSettingsTarget()
	cache := &s.ArchiveCache
	if cache.Valid &&
		cache.IndexRev == rev &&
		cache.ArchCount == len(arch) &&
		cache.ArchFirstID == firstID &&
		cache.ArchLastID == lastID &&
		cache.ProjCount == projCount &&
		cache.Query == query &&
		cache.Locale == loc &&
		cache.TargetServerID == target {
		return cache.All, cache.Filtered, cache.Groups
	}
	all = s.archiveSettingsSessions()
	filtered = s.archiveSettingsFilteredSessions(all, query, tx)
	groups = s.archiveSettingsGroups(filtered, tx)
	*cache = ArchiveCacheState{
		Valid:          true,
		IndexRev:       rev,
		ArchCount:      len(arch),
		ArchFirstID:    firstID,
		ArchLastID:     lastID,
		ProjCount:      projCount,
		Query:          query,
		Locale:         loc,
		TargetServerID: target,
		All:            all,
		Filtered:       filtered,
		Groups:         groups,
	}
	return all, filtered, groups
}

func (s *Controller) archiveAutoSettledRow(c *ui.Context, p kit.Palette, tx locales.Messages) {
	prefDoc := s.host.Prefs()
	curVal := agentproto.NormalizeAutoArchiveSettledAfter(prefDoc.Archive.AutoArchiveSettledAfter)
	prefDoc.Archive.AutoArchiveSettledAfter = curVal
	options := []kit.SelectOption{
		{Value: agentproto.AutoArchiveSettled3d, Label: tx.ArchiveAutoSettled3d()},
		{Value: agentproto.AutoArchiveSettled7d, Label: tx.ArchiveAutoSettled7d()},
		{Value: agentproto.AutoArchiveSettled30d, Label: tx.ArchiveAutoSettled30d()},
		{Value: agentproto.AutoArchiveSettledOff, Label: tx.ArchiveAutoSettledOff()},
	}
	kit.SettingsRow(c, p, tx.ArchiveAutoSettledLabel(), tx.ArchiveAutoSettledDesc(), func() {
		kit.SettingsSelect(c.Key("archive-auto-settled-after"), &curVal, options).
			MinWidth(140).Label(tx.ArchiveAutoSettledLabel()).OnChange(func() {
			prefDoc.Archive.AutoArchiveSettledAfter = agentproto.NormalizeAutoArchiveSettledAfter(curVal)
			s.host.PreferencesChanged()
			s.host.SyncAgentArchivePolicySettings()
		})
	})
}

func (s *Controller) archiveSettingsActions(c *ui.Context, p kit.Palette, tx locales.Messages, visible []agentproto.Session) {
	selected := archiveSettingsSelectedIDs(visible, s.ArchiveFilter.Selected)
	allSelected := len(visible) > 0 && len(selected) == len(visible)
	checked := allSelected
	ui.Row(c.Key("archive-settings-actions")).FillWidth().MinHeight(30).Gap(8).
		AlignItems(ui.Center).Margin(0, 0, 12, 0).Children(func() {
		selectAll := archiveSettingsCheckbox(c, "archive-settings-select-all", &checked, tx.ArchiveSelectAll(), p)
		if selectAll.Changed() {
			if checked {
				for _, sess := range visible {
					s.ArchiveFilter.Selected[sess.ID] = true
				}
			} else {
				for _, sess := range visible {
					delete(s.ArchiveFilter.Selected, sess.ID)
				}
			}
		}
		ui.Text(c, tx.ArchiveSelectionSummary(len(selected), len(visible))).
			FontSize(11.5).TextColor(p.Muted).SingleLine()
		ui.Box(c).Grow(1)
		if len(selected) == 0 {
			return
		}
		kit.SettingsButton(c, "archive-settings-clear-selection", p, tx.ArchiveClearSelection()).
			OnClick(func() {
				s.ArchiveFilter.Selected = map[string]bool{}
				s.host.InvalidateAllWindows()
			})
		kit.SettingsButton(c, "archive-settings-restore-selected", p, tx.ArchiveRestoreSelected(len(selected))).
			OnClick(func() {
				s.archiveRestoreIDs(archiveSettingsSelectedIDs(visible, s.ArchiveFilter.Selected))
			})
		kit.SettingsDangerButton(c, "archive-settings-delete-selected", p, tx.ArchiveDeleteSelected(len(selected))).
			OnClick(func() {
				s.archiveRequestDelete(archiveSettingsSelectedIDs(visible, s.ArchiveFilter.Selected))
			})
	})
}

type archiveSettingsGroupArgs struct {
	p        kit.Palette
	card     ui.Color
	tx       locales.Messages
	group    ArchivedThreadGroup
	scrollY  float32
	viewH    float32
	sectionY float32
}

func (s *Controller) archiveSettingsGroupVirtual(c *ui.Context, args archiveSettingsGroupArgs) float32 {
	p, card, tx, group, scrollY, viewH, sectionY :=
		args.p, args.card, args.tx, args.group, args.scrollY, args.viewH, args.sectionY
	t := c.Theme()
	ui.Row(c.Key("archive-settings-project-"+group.Key)).FillWidth().MinHeight(30).Gap(8).
		AlignItems(ui.Center).Padding(0, 0, 8, 0).Children(func() {
		s.host.RenderProjectMonogram(c, ProjectMonogramOpts{Dark: t.Dark, Palette: p, Name: group.Name, Size: 20, Radius: 5, FontSize: 9})
		ui.Text(c, group.Name).FontSize(13).FontWeight(600).TextColor(p.Text).
			SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		ui.Text(c, tx.ArchiveThreadCount(len(group.Sessions))).FontSize(11).TextColor(p.Muted).Shrink(0)
	})
	rowsTopY := sectionY + 38
	const rowH = float32(52)
	const ruleH = float32(1)
	first, last, topH, botH, virtual := kit.VirtualRowRange(scrollY, viewH, rowsTopY, rowH, ruleH, len(group.Sessions), max(float32(280), viewH*0.5))
	kit.SettingsCard(c, card, func() {
		if !virtual {
			for i, sess := range group.Sessions {
				if i > 0 {
					kit.SettingsRule(c, p)
				}
				s.archiveSettingsRow(c, p, tx, sess)
			}
			return
		}
		if first == last {
			if topH > 0 {
				ui.Box(c.Key("archive-vpad-all-" + group.Key)).FillWidth().Height(topH).Shrink(0)
			}
			return
		}
		if topH > 0 {
			ui.Box(c.Key("archive-vpad-top-" + group.Key)).FillWidth().Height(topH).Shrink(0)
		}
		for i := first; i < last; i++ {
			if i > first {
				kit.SettingsRule(c, p)
			}
			s.archiveSettingsRow(c, p, tx, group.Sessions[i])
		}
		if botH > 0 {
			ui.Box(c.Key("archive-vpad-bot-" + group.Key)).FillWidth().Height(botH).Shrink(0)
		}
	})
	ui.Box(c).Height(14)
	groupRowsH := float32(len(group.Sessions))*rowH + float32(max(0, len(group.Sessions)-1))*ruleH
	return rowsTopY + groupRowsH + 22
}

func (s *Controller) archiveSettingsRow(c *ui.Context, p kit.Palette, tx locales.Messages, sess agentproto.Session) {
	title := citation.PromptDisplayText(sess.Title)
	agentTitle := title != ""
	if title == "" {
		title = tx.AgentUntitledSession()
	}
	titleLabel := cleanAgentLabel(title)
	meta := s.archiveSettingsMeta(c, tx, sess)
	row := ui.Row(c.Key("archive-settings-row-"+sess.ID)).FillWidth().MinHeight(52).
		Padding(9, 0).Gap(10).AlignItems(ui.Center)
	sessCopy := sess
	s.host.AttachContextMenuLazy(c, p, row, "archive-row-actions-"+sess.ID, titleLabel, func() []ContextActionItem {
		openIc := kit.ForwardIcon
		restoreIc := kit.AgentUnarchiveIcon
		copyIc := kit.CopyIcon
		deleteIc := kit.WSTrashIcon
		archiveItems := []ContextActionItem{
			{Label: tx.ArchiveOpenAction(), Icon: &openIc, Run: func() { s.archiveOpenThread(sessCopy.ID) }},
			{Label: tx.AgentUnarchiveAction(), Icon: &restoreIc, Run: func() { s.archiveRestoreIDs([]string{sessCopy.ID}) }},
		}
		if copyID := s.host.SessionCopyID(sessCopy); copyID != "" {
			archiveItems = append(archiveItems, ContextActionItem{
				Label: tx.AgentCopySessionID(), Icon: &copyIc, Run: func() { c.Services().WriteClipboard(copyID) },
			})
		}
		archiveItems = append(archiveItems,
			ContextActionItem{Separator: true},
			ContextActionItem{Label: tx.AgentDeleteSessionPermAction(), Icon: &deleteIc, Destructive: true, Run: func() { s.archiveRequestDelete([]string{sessCopy.ID}) }},
		)
		return archiveItems
	})
	row.Children(func() {
		checked := s.ArchiveFilter.Selected[sess.ID]
		box := archiveSettingsCheckbox(c, "archive-settings-check-"+sess.ID, &checked, tx.ArchiveSelectThread(titleLabel), p)
		if box.Changed() {
			if checked {
				s.ArchiveFilter.Selected[sess.ID] = true
			} else {
				delete(s.ArchiveFilter.Selected, sess.ID)
			}
		}
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			if agentTitle {
				if md, ok := s.renderAgentMarkdown(c, AgentMarkdownOpts{
					Source: title, Title: true, FontSize: 13, FontWeight: 400,
					MaxLines: 1, Tone: p.Text, ToneOverride: true,
				}); ok {
					md.Shrink(1).MinWidth(0)
				} else {
					ui.Text(c, titleLabel).FontSize(13).TextColor(p.Text).SingleLine().
						Ellipsis("…").Grow(1).MinWidth(0)
				}
			} else {
				ui.Text(c, title).FontSize(13).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			}
			ui.Text(c, meta).FontSize(11.5).TextColor(p.Muted).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		})
		ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			kit.SettingsIconButton(c, "archive-settings-open-"+sess.ID, p, tx.ArchiveOpenThread(titleLabel), kit.ForwardIcon).
				Tooltip(tx.ArchiveOpenAction()).OnClick(func() { s.archiveOpenThread(sess.ID) })
			kit.SettingsIconButton(c, "archive-settings-unarchive-"+sess.ID, p, tx.ArchiveRestoreThread(titleLabel), kit.AgentUnarchiveIcon).
				Tooltip(tx.AgentUnarchiveAction()).OnClick(func() { s.archiveRestoreIDs([]string{sess.ID}) })
			archiveSettingsDangerIconButton(c, "archive-settings-delete-"+sess.ID, p, tx.ArchiveDeleteThread(titleLabel), kit.WSTrashIcon).
				Tooltip(tx.AgentDeleteSessionPermAction()).OnClick(func() { s.archiveRequestDelete([]string{sess.ID}) })
		})
	})
}

func (s *Controller) archiveSettingsMeta(c *ui.Context, tx locales.Messages, sess agentproto.Session) string {
	archived := kit.FormatRelativeAge(tx, c.Now(), archivedSessionTime(sess))
	meta := tx.ArchiveRowArchived(archived)
	if sess.CreatedAt > 0 {
		meta = tx.ArchiveRowMeta(archived, kit.FormatRelativeAge(tx, c.Now(), sess.CreatedAt))
	}
	if sid, _ := kit.SplitServerEntityID(sess.ID); sid != kit.LocalServerID {
		if label := strings.TrimSpace(s.host.ServerLabel(sid)); label != "" {
			meta = label + " · " + meta
		}
	}
	return meta
}

func archiveSettingsEmptyCard(c *ui.Context, p kit.Palette, card ui.Color, title, detail string) {
	kit.SettingsCard(c, card, func() {
		ui.Row(c.Key("archive-settings-empty")).FillWidth().MinHeight(kit.Metrics(false).SettingsRowHeight).
			Padding(9, 0).Gap(10).AlignItems(ui.Center).Children(func() {
			kit.AgentArchiveIcon.StandardView(c, p.Muted).Shrink(0)
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, title).FontSize(13).TextColor(p.Text)
				ui.Text(c, detail).FontSize(11.5).TextColor(p.Muted)
			})
		})
	})
}

func archiveSettingsCheckbox(c *ui.Context, key string, checked *bool, label string, p kit.Palette) ui.Element {
	t := c.Theme()
	box := ui.CheckboxBase(c.Key(key), checked).Label(label).Size(18, 18).Center().Shrink(0)
	box.Children(func() {
		fill := t.Text.Alpha(.045)
		border := t.Text.Alpha(.22)
		if *checked {
			fill = p.Accent
			border = p.Accent
		} else if box.Hovered() {
			fill = t.Text.Alpha(.075)
			border = t.Text.Alpha(.42)
		}
		ui.Box(c).Size(16, 16).Radius(4).Center().Background(fill).Border(1, border).
			Children(func() {
				if *checked {
					kit.CheckIcon.StandardView(c, p.AccentOnSolid)
				}
			})
	})
	return box
}

func archiveSettingsDangerIconButton(c *ui.Context, key string, p kit.Palette, label string, icon kit.IconRef) ui.Element {
	sz := kit.WorkspaceControlSize(c, 26)
	r := float32(7)
	if kit.UsesTouchControls(c) {
		sz = max(sz, 38)
		r = 9
	}
	b := ui.ButtonBase(c.Key(key)).Label(label).Size(sz, sz).Radius(r).Center().Shrink(0)
	fill := p.Danger.Alpha(.08)
	border := p.Danger.Alpha(.20)
	if b.Pressed() {
		fill = p.Danger.Alpha(.24)
	} else if kit.TouchHover(c, b) {
		fill = p.Danger.Alpha(.16)
	}
	b.Background(fill).Border(1, border)
	kit.ApplyTouchPressScale(c, b, 0.93, kit.MotionContextDisabled(c))
	b.Children(func() { icon.StandardView(c, p.Danger) })
	return b
}

func archiveSettingsUniqueIDs(sessionIDs []string) []string {
	seen := make(map[string]bool, len(sessionIDs))
	out := make([]string, 0, len(sessionIDs))
	for _, id := range sessionIDs {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

func (s *Controller) archiveRestoreCommit(sessionIDs []string) {
	ids := archiveSettingsUniqueIDs(sessionIDs)
	if len(ids) == 0 {
		return
	}
	for _, id := range ids {
		delete(s.ArchiveFilter.Selected, id)
	}
	s.host.UnarchiveSessions(ids)
}

func (s *Controller) archiveRestoreIDs(sessionIDs []string) {
	ids := archiveSettingsUniqueIDs(sessionIDs)
	if len(ids) == 0 {
		return
	}
	if len(ids) == 1 {
		_, archived, _ := s.host.ArchivedSessionsIndex()
		active, groups := s.host.ActiveSessionsAndGroups()
		if familyIDs := agentproto.ResolveArchivedSessionFamilyUnarchiveIDs(archived, active, groups, ids[0]); len(familyIDs) > 1 {
			s.ArchiveFilter.Restore = ArchiveRestorePrompt{
				Open:      true,
				ParentID:  ids[0],
				FamilyIDs: familyIDs,
			}
			return
		}
	}
	s.archiveRestoreCommit(ids)
}

func (s *Controller) archiveRestoreConfirmation(c *ui.Context, p kit.Palette) {
	tx := s.host.Tx(c)
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	cancel := func() {
		s.ArchiveFilter.Restore = ArchiveRestorePrompt{}
	}
	ui.DialogBase(c.Key("archive-restore-family-confirm"), &s.ArchiveFilter.Restore.Open, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.28)
		shadowAlpha := float32(.24)
		borderAlpha := float32(.12)
		if t.Dark {
			scrimAlpha = .56
			shadowAlpha = .52
			borderAlpha = .16
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := s.host.ConfigureAdaptiveDialog(c, backdrop, panel, 440)
		panel.Background(popupColor).Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(16).Clip()
		s.host.StyleAdaptiveDialogPanel(c, panel, AdaptiveDialogPanelOpts{
			Sheet: sheet, BorderColor: t.Text.Alpha(borderAlpha), DesktopRadius: 10, TopPad: 18, HorizPad: 18, BottomPad: 18,
		})
		if s.host.BindAdaptiveSheetGesture(c, backdrop, panel, AdaptiveSheetGestureOpts{
			Key: "archive-restore-family-confirm", Sheet: sheet, Open: &s.ArchiveFilter.Restore.Open, OnDismiss: cancel, BaseAlpha: scrimAlpha, BorderColor: t.Text.Alpha(borderAlpha),
		}) {
			return
		}
		parentID := s.ArchiveFilter.Restore.ParentID
		familyIDs := append([]string(nil), s.ArchiveFilter.Restore.FamilyIDs...)
		childCount := max(1, len(familyIDs)-1)
		title := parentID
		_, archived, _ := s.host.ArchivedSessionsIndex()
		for _, sess := range archived {
			if sess.ID == parentID {
				if trimmed := strings.TrimSpace(sess.Title); trimmed != "" {
					title = cleanAgentLabel(trimmed)
				}
				break
			}
		}
		btnH := s.host.TouchControlSize(c, 30)
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, cancel)
			ui.Column(c).Gap(6).Children(func() {
				ui.Text(c, tx.ArchiveRestoreFamilyTitleNamed(title, childCount)).FontSize(14).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.ArchiveRestoreFamilyDetail(childCount)).FontSize(12.5).TextColor(p.Muted)
			})
			ui.Row(c).Gap(8).FillWidth().Children(func() {
				kit.SettingsButton(c, "archive-restore-cancel", p, tx.ArchiveDeleteCancelAction()).
					MinHeight(btnH).OnClick(cancel)
				kit.SettingsButton(c, "archive-restore-only-this", p, tx.ArchiveRestoreOnlyThisAction()).
					Grow(1).MinHeight(btnH).OnClick(func() {
					cancel()
					if parentID != "" {
						s.archiveRestoreCommit([]string{parentID})
					}
				})
				kit.SettingsPrimaryButton(c, "archive-restore-family", p, tx.ArchiveRestoreFamilyAction()).
					Grow(1).MinHeight(btnH).OnClick(func() {
					cancel()
					s.archiveRestoreCommit(familyIDs)
				})
			})
		})
	})
}

func (s *Controller) archiveOpenThread(sessionID string) {
	if sessionID == "" {
		return
	}
	delete(s.ArchiveFilter.Selected, sessionID)
	s.host.OpenArchivedSession(sessionID, func() {
		s.host.BindActivePaneToSession(sessionID)
		s.Window.InWindowOpen = false
		s.host.CloseSettingsWindow()
		s.host.ShowMainWindow()
		s.host.InvalidateAllWindows()
	})
}

func (s *Controller) archiveRequestDelete(sessionIDs []string) {
	ids := archiveSettingsUniqueIDs(sessionIDs)
	if len(ids) == 0 {
		return
	}
	if len(ids) == 1 && s.host.SessionNeedsOrphanWorktreeConfirm(ids[0]) {
		delete(s.ArchiveFilter.Selected, ids[0])
		s.host.RequestDeleteSessionWithWorktreeCheck(ids[0])
		return
	}
	s.ArchiveFilter.DeleteIDs = ids
	s.ArchiveFilter.DeleteOpen = true
	s.host.InvalidateAllWindows()
}

func (s *Controller) archiveDeleteConfirmation(c *ui.Context, p kit.Palette) {
	tx := s.host.Tx(c)
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	if len(s.ArchiveFilter.DeleteIDs) == 0 && s.ArchiveFilter.DeleteOpen {
		s.ArchiveFilter.DeleteOpen = false
	}
	cancel := func() {
		s.ArchiveFilter.DeleteOpen = false
		s.ArchiveFilter.DeleteIDs = nil
	}
	ui.DialogBase(c.Key("archive-delete-confirmation"), &s.ArchiveFilter.DeleteOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.28)
		shadowAlpha := float32(.24)
		borderAlpha := float32(.12)
		if t.Dark {
			scrimAlpha = .56
			shadowAlpha = .52
			borderAlpha = .16
		}
		count := len(s.ArchiveFilter.DeleteIDs)
		confirmTitle := tx.ArchiveDeleteConfirmTitle(count)
		if count == 1 {
			if sess, ok := s.host.FindSessionAny(s.ArchiveFilter.DeleteIDs[0]); ok {
				title := strings.TrimSpace(sess.Title)
				if title == "" {
					title = tx.AgentUntitledSession()
				}
				confirmTitle = tx.ArchiveDeleteConfirmTitleNamed(cleanAgentLabel(title))
			}
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := s.host.ConfigureAdaptiveDialog(c, backdrop, panel, 360)
		panel.Background(popupColor).Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(16).Clip()
		s.host.StyleAdaptiveDialogPanel(c, panel, AdaptiveDialogPanelOpts{
			Sheet: sheet, BorderColor: t.Text.Alpha(borderAlpha), DesktopRadius: 10, TopPad: 18, HorizPad: 18, BottomPad: 18,
		})
		if s.host.BindAdaptiveSheetGesture(c, backdrop, panel, AdaptiveSheetGestureOpts{
			Key: "archive-delete-confirm", Sheet: sheet, Open: &s.ArchiveFilter.DeleteOpen, OnDismiss: cancel, BaseAlpha: scrimAlpha, BorderColor: t.Text.Alpha(borderAlpha),
		}) {
			return
		}
		btnH := s.host.TouchControlSize(c, 30)
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, cancel)
			ui.Column(c).Gap(6).Children(func() {
				ui.Text(c, confirmTitle).FontSize(14).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.ArchiveDeleteConfirmDetail(count)).FontSize(12.5).TextColor(p.Muted)
			})
			ui.Row(c).Gap(8).FillWidth().Children(func() {
				kit.SettingsButton(c, "archive-delete-cancel", p, tx.ArchiveDeleteCancelAction()).
					Grow(1).MinHeight(btnH).OnClick(cancel)
				kit.SettingsDangerButton(c, "archive-delete-confirm", p, tx.ArchiveDeleteConfirmAction()).
					Grow(1).MinHeight(btnH).OnClick(func() {
					ids := append([]string(nil), s.ArchiveFilter.DeleteIDs...)
					cancel()
					for _, id := range ids {
						delete(s.ArchiveFilter.Selected, id)
					}
					s.host.DeleteSessions(ids)
					s.host.InvalidateAllWindows()
				})
			})
		})
	})
}
