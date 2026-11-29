package main

import (
	"context"
	"kong/internal/agentproto"
	"sort"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

func (a *app) resolveBootstrapAgentIndex(boot kongrpc.BootstrapOutput) agentproto.IndexSnapshot {
	if boot.AgentIndexUnchanged {
		a.gw.mu.RLock()
		cached := a.gw.localAgentIndex
		a.gw.mu.RUnlock()
		return cached
	}
	if len(boot.AgentIndexDeltas) > 0 {
		a.gw.mu.RLock()
		cur := a.gw.localAgentIndex
		a.gw.mu.RUnlock()
		appliedAll := cur.Revision > 0
		if appliedAll {
			for _, d := range boot.AgentIndexDeltas {
				next, ok := agentproto.ApplyIndexDelta(cur, d)
				if !ok {
					appliedAll = false
					break
				}
				cur = next
			}
		}
		if appliedAll {
			return cur
		}
		a.resyncAgentIndexAsync(localServerID)
		return cur
	}
	a.markArchivedSessionsStale(localServerID, len(boot.AgentIndex.ArchivedSessions) > 0)
	return boot.AgentIndex
}

func (a *app) markArchivedSessionsStale(serverID string, loaded bool) {
	if a == nil {
		return
	}
	sid := normalizeServerID(serverID)
	a.gw.mu.Lock()
	if a.gw.archivedLoaded == nil {
		a.gw.archivedLoaded = make(map[string]bool)
	}
	if a.gw.archivedLoading == nil {
		a.gw.archivedLoading = make(map[string]bool)
	}
	a.gw.archivedLoaded[sid] = loaded
	a.gw.archivedLoading[sid] = false
	a.gw.mu.Unlock()
}

func (a *app) ensureArchivedSessionsLoadedAsync(serverID string) {
	if a == nil {
		return
	}
	sid := normalizeServerID(serverID)
	if !a.hasControlBackendFor(sid) {
		return
	}
	a.gw.mu.Lock()
	if a.gw.archivedLoaded == nil {
		a.gw.archivedLoaded = make(map[string]bool)
	}
	if a.gw.archivedLoading == nil {
		a.gw.archivedLoading = make(map[string]bool)
	}
	if a.gw.archivedLoaded[sid] || a.gw.archivedLoading[sid] {
		a.gw.mu.Unlock()
		return
	}
	a.gw.archivedLoading[sid] = true
	a.gw.mu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var out struct {
			Revision         uint64               `json:"revision"`
			ArchivedSessions []agentproto.Session `json:"archived_sessions"`
		}
		_, err := a.callServerNode(ctx, sid, "agent.index.archived.list", nil, &out)
		a.postHubUIUpdate(func() {
			a.gw.mu.Lock()
			if a.gw.archivedLoading != nil {
				a.gw.archivedLoading[sid] = false
			}
			if err != nil {
				a.gw.mu.Unlock()
				return
			}
			if a.gw.archivedLoaded == nil {
				a.gw.archivedLoaded = make(map[string]bool)
			}
			a.gw.archivedLoaded[sid] = true
			if sid == localServerID {
				a.gw.localAgentIndex.ArchivedSessions = out.ArchivedSessions
			} else {
				st := a.ensureGatewayNodeLocked(sid)
				qualified := make([]agentproto.Session, len(out.ArchivedSessions))
				for i, s := range out.ArchivedSessions {
					qualified[i] = qualifyAgentSessionStruct(sid, s)
				}
				st.agentIndex.ArchivedSessions = qualified
			}
			a.gw.mu.Unlock()
			a.rebuildMergedAgentIndex()
			a.invalidateAllWindows()
		})
	}()
}

type archivedThreadGroup struct {
	key      string
	name     string
	sessions []agentproto.Session
}

type archiveSettingsCacheState struct {
	valid          bool
	indexRev       uint64
	archCount      int
	archFirstID    string
	archLastID     string
	projCount      int
	query          string
	locale         string
	targetServerID string
	all            []agentproto.Session
	filtered       []agentproto.Session
	groups         []archivedThreadGroup
}

// archiveSettingsSessions lists every archived thread the settings page can
// act on. Side chats and subagents stay inside their archived parent.
func (a *app) archiveSettingsSessions() []agentproto.Session {
	target := a.effectiveSettingsTarget()
	filterRemote := target != localServerID
	filterLocal := target == localServerID && a.hasRemoteHosts()
	out := make([]agentproto.Session, 0, len(a.agent.index.ArchivedSessions))
	for _, sess := range a.agent.index.ArchivedSessions {
		if sess.IsHiddenChild() {
			continue
		}
		if filterRemote || filterLocal {
			sid, _ := splitServerEntityID(sess.ID)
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

func (a *app) archiveSettingsFilteredSessions(
	sessions []agentproto.Session,
	query string,
	tx locales.Messages,
) []agentproto.Session {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return sessions
	}
	out := make([]agentproto.Session, 0, len(sessions))
	for _, sess := range sessions {
		projectName := ""
		projectRoot := ""
		if proj, ok := a.agentFindProject(sess.ProjectID); ok {
			projectName = a.projectDisplayName(tx, proj)
			projectRoot = proj.RootPath
		}
		serverName := ""
		if sid, _ := splitServerEntityID(sess.ID); sid != localServerID {
			serverName = a.serverLabel(sid)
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

func (a *app) archiveSettingsGroups(
	sessions []agentproto.Session,
	tx locales.Messages,
) []archivedThreadGroup {
	groups := make([]archivedThreadGroup, 0, 4)
	index := make(map[string]int, 4)
	for _, sess := range sessions {
		key := sess.ProjectID
		if key == "" {
			key = "__archive_no_project__"
		}
		groupIndex, ok := index[key]
		if !ok {
			name := tx.ArchiveNoProject()
			if proj, found := a.agentFindProject(sess.ProjectID); found {
				name = a.projectDisplayName(tx, proj)
			}
			groupIndex = len(groups)
			index[key] = groupIndex
			groups = append(groups, archivedThreadGroup{key: key, name: name})
		}
		groups[groupIndex].sessions = append(groups[groupIndex].sessions, sess)
	}
	return groups
}

func archiveSettingsSelectedIDs(
	sessions []agentproto.Session,
	selected map[string]bool,
) []string {
	out := make([]string, 0, len(selected))
	for _, sess := range sessions {
		if selected[sess.ID] {
			out = append(out, sess.ID)
		}
	}
	return out
}

func (a *app) archiveSettingsSubpage(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := a.tx(c)
	s := &a.settings
	if s.archiveFilter.archiveSelected == nil {
		s.archiveFilter.archiveSelected = map[string]bool{}
	}
	a.ensureArchivedSessionsLoadedAsync(a.effectiveSettingsTarget())
	all, filtered, groups := a.archiveSettingsCachedLists(c, tx, s.archiveFilter.archiveQuery)
	kit.SettingsHeading(c, p, tx.ArchiveHeading(), true)
	if len(all) == 0 {
		s.archiveFilter.archiveSelected = map[string]bool{}
		a.archiveSettingsEmptyCard(c, p, card, tx, tx.ArchiveNoThreads(), tx.ArchiveEmptyHint())
		return
	}

	ui.Row(c.Key("archive-settings-search-row")).FillWidth().Gap(8).AlignItems(ui.Center).
		Margin(0, 0, 10, 0).Children(func() {
		kit.SearchIcon.StandardView(c, p.Muted).Shrink(0)
		kit.SettingsTextField(c, "archive-settings-search", &s.archiveFilter.archiveQuery,
			tx.ArchiveSearchLabel(), tx.ArchiveSearchPlaceholder(), 0).Grow(1)
		if s.archiveFilter.archiveQuery != "" {
			clear := kit.SettingsIconButton(c, "archive-settings-search-clear", p, tx.ArchiveClearSearch(), kit.CloseIcon)
			clear.OnClick(func() {
				s.archiveFilter.archiveQuery = ""
				s.archiveFilter.archiveSelected = map[string]bool{}
				a.invalidateAllWindows()
			})
		}
	})

	if len(s.archiveFilter.archiveSelected) > 0 {
		visible := make(map[string]bool, len(filtered))
		for _, sess := range filtered {
			visible[sess.ID] = true
		}
		for id := range s.archiveFilter.archiveSelected {
			if !visible[id] {
				delete(s.archiveFilter.archiveSelected, id)
			}
		}
	}

	if len(filtered) > 0 {
		a.archiveSettingsActions(c, p, tx, filtered)
	}
	if len(filtered) == 0 {
		a.archiveSettingsEmptyCard(c, p, card, tx, tx.ArchiveNoMatches(), tx.ArchiveNoMatchesHint())
		return
	}

	scrollY := s.detailScroll.Y
	viewH := float32(680)
	if a.viewport.WindowH > 0 {
		viewH = a.viewport.WindowH
	}
	sectionY := float32(120)
	for _, group := range groups {
		sectionY = a.archiveSettingsGroupVirtual(c, archiveSettingsGroupArgs{
			p: p, card: card, tx: tx, group: group,
			scrollY: scrollY, viewH: viewH, sectionY: sectionY,
		})
	}
}

func (a *app) archiveSettingsCachedLists(c *ui.Context, tx locales.Messages, query string) (all, filtered []agentproto.Session, groups []archivedThreadGroup) {
	arch := a.agent.index.ArchivedSessions
	firstID, lastID := "", ""
	if len(arch) > 0 {
		firstID = arch[0].ID
		lastID = arch[len(arch)-1].ID
	}
	loc := a.effectiveLocale(c)
	target := a.effectiveSettingsTarget()
	cache := &a.settings.archiveCache
	if cache.valid &&
		cache.indexRev == a.agent.index.Revision &&
		cache.archCount == len(arch) &&
		cache.archFirstID == firstID &&
		cache.archLastID == lastID &&
		cache.projCount == len(a.agent.index.Projects) &&
		cache.query == query &&
		cache.locale == loc &&
		cache.targetServerID == target {
		return cache.all, cache.filtered, cache.groups
	}
	all = a.archiveSettingsSessions()
	filtered = a.archiveSettingsFilteredSessions(all, query, tx)
	groups = a.archiveSettingsGroups(filtered, tx)
	*cache = archiveSettingsCacheState{
		valid:          true,
		indexRev:       a.agent.index.Revision,
		archCount:      len(arch),
		archFirstID:    firstID,
		archLastID:     lastID,
		projCount:      len(a.agent.index.Projects),
		query:          query,
		locale:         loc,
		targetServerID: target,
		all:            all,
		filtered:       filtered,
		groups:         groups,
	}
	return all, filtered, groups
}

func (a *app) archiveAutoSettledRow(c *ui.Context, p kit.Palette, tx locales.Messages) {
	curVal := agentproto.NormalizeAutoArchiveSettledAfter(a.prefs.Archive.AutoArchiveSettledAfter)
	a.prefs.Archive.AutoArchiveSettledAfter = curVal
	options := []kit.SelectOption{
		{Value: agentproto.AutoArchiveSettled3d, Label: tx.ArchiveAutoSettled3d()},
		{Value: agentproto.AutoArchiveSettled7d, Label: tx.ArchiveAutoSettled7d()},
		{Value: agentproto.AutoArchiveSettled30d, Label: tx.ArchiveAutoSettled30d()},
		{Value: agentproto.AutoArchiveSettledOff, Label: tx.ArchiveAutoSettledOff()},
	}
	kit.SettingsRow(c, p, tx.ArchiveAutoSettledLabel(), tx.ArchiveAutoSettledDesc(), func() {
		kit.SettingsSelect(c.Key("archive-auto-settled-after"), &curVal, options).
			MinWidth(140).Label(tx.ArchiveAutoSettledLabel()).OnChange(func() {
			a.prefs.Archive.AutoArchiveSettledAfter = agentproto.NormalizeAutoArchiveSettledAfter(curVal)
			a.preferencesChanged()
			a.syncAgentArchivePolicySettings()
		})
	})
}

func (a *app) archiveSettingsActions(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	visible []agentproto.Session,
) {
	s := &a.settings
	selected := archiveSettingsSelectedIDs(visible, s.archiveFilter.archiveSelected)
	allSelected := len(visible) > 0 && len(selected) == len(visible)
	checked := allSelected
	ui.Row(c.Key("archive-settings-actions")).FillWidth().MinHeight(30).Gap(8).
		AlignItems(ui.Center).Margin(0, 0, 12, 0).Children(func() {
		selectAll := archiveSettingsCheckbox(c, "archive-settings-select-all", &checked,
			tx.ArchiveSelectAll(), p)
		if selectAll.Changed() {
			if checked {
				for _, sess := range visible {
					s.archiveFilter.archiveSelected[sess.ID] = true
				}
			} else {
				for _, sess := range visible {
					delete(s.archiveFilter.archiveSelected, sess.ID)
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
				s.archiveFilter.archiveSelected = map[string]bool{}
				a.invalidateAllWindows()
			})
		kit.SettingsButton(c, "archive-settings-restore-selected", p,
			tx.ArchiveRestoreSelected(len(selected))).
			OnClick(func() {
				a.archiveRestoreIDs(archiveSettingsSelectedIDs(visible, s.archiveFilter.archiveSelected))
			})
		kit.SettingsDangerButton(c, "archive-settings-delete-selected", p,
			tx.ArchiveDeleteSelected(len(selected))).
			OnClick(func() {
				a.archiveRequestDelete(archiveSettingsSelectedIDs(visible, s.archiveFilter.archiveSelected))
			})
	})
}

type archiveSettingsGroupArgs struct {
	p        kit.Palette
	card     ui.Color
	tx       locales.Messages
	group    archivedThreadGroup
	scrollY  float32
	viewH    float32
	sectionY float32
}

func (a *app) archiveSettingsGroupVirtual(c *ui.Context, args archiveSettingsGroupArgs) float32 {
	p, card, tx, group, scrollY, viewH, sectionY :=
		args.p, args.card, args.tx, args.group, args.scrollY, args.viewH, args.sectionY
	t := c.Theme()
	ui.Row(c.Key("archive-settings-project-"+group.key)).FillWidth().MinHeight(30).Gap(8).
		AlignItems(ui.Center).Padding(0, 0, 8, 0).Children(func() {
		renderProjectMonogram(c, projectMonogramOpts{dark: t.Dark, p: p, name: group.name, size: 20, radius: 5, fontSize: 9})
		ui.Text(c, group.name).FontSize(13).FontWeight(600).TextColor(p.Text).
			SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		ui.Text(c, tx.ArchiveThreadCount(len(group.sessions))).FontSize(11).TextColor(p.Muted).Shrink(0)
	})
	rowsTopY := sectionY + 38
	const rowH = float32(52)
	const ruleH = float32(1)
	first, last, topH, botH, virtual := kit.VirtualRowRange(scrollY, viewH, rowsTopY, rowH, ruleH, len(group.sessions), max(float32(280), viewH*0.5))
	kit.SettingsCard(c, card, func() {
		if !virtual {
			for i, sess := range group.sessions {
				if i > 0 {
					kit.SettingsRule(c, p)
				}
				a.archiveSettingsRow(c, p, tx, sess)
			}
			return
		}
		if first == last {
			if topH > 0 {
				ui.Box(c.Key("archive-vpad-all-" + group.key)).FillWidth().Height(topH).Shrink(0)
			}
			return
		}
		if topH > 0 {
			ui.Box(c.Key("archive-vpad-top-" + group.key)).FillWidth().Height(topH).Shrink(0)
		}
		for i := first; i < last; i++ {
			if i > first {
				kit.SettingsRule(c, p)
			}
			a.archiveSettingsRow(c, p, tx, group.sessions[i])
		}
		if botH > 0 {
			ui.Box(c.Key("archive-vpad-bot-" + group.key)).FillWidth().Height(botH).Shrink(0)
		}
	})
	ui.Box(c).Height(14)
	groupRowsH := float32(len(group.sessions))*rowH + float32(max(0, len(group.sessions)-1))*ruleH
	return rowsTopY + groupRowsH + 22
}

func (a *app) archiveSettingsRow(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	sess agentproto.Session,
) {
	s := &a.settings
	title := strings.TrimSpace(sess.Title)
	if title == "" {
		title = tx.AgentUntitledSession()
	}
	meta := a.archiveSettingsMeta(c, tx, sess)
	row := ui.Row(c.Key("archive-settings-row-"+sess.ID)).FillWidth().MinHeight(52).
		Padding(9, 0).Gap(10).AlignItems(ui.Center)
	sessCopy := sess
	a.attachAdaptiveContextMenuLazy(c, p, row, "archive-row-actions-"+sess.ID, title, func() []phoneActionSheetItem {
		openIc := kit.ForwardIcon
		restoreIc := agentUnarchiveIcon
		copyIc := kit.CopyIcon
		deleteIc := agentTrashIcon
		archiveItems := []phoneActionSheetItem{
			{
				label: tx.ArchiveOpenAction(),
				icon:  &openIc,
				run:   func() { a.archiveOpenThread(sessCopy.ID) },
			},
			{
				label: tx.AgentUnarchiveAction(),
				icon:  &restoreIc,
				run:   func() { a.archiveRestoreIDs([]string{sessCopy.ID}) },
			},
		}
		if copyID := agentSessionCopyID(sessCopy); copyID != "" {
			archiveItems = append(archiveItems, phoneActionSheetItem{
				label: tx.AgentCopySessionID(),
				icon:  &copyIc,
				run:   func() { c.Services().WriteClipboard(copyID) },
			})
		}
		archiveItems = append(archiveItems,
			phoneActionSheetItem{separator: true},
			phoneActionSheetItem{
				label:       tx.AgentDeleteSessionPermAction(),
				icon:        &deleteIc,
				destructive: true,
				run:         func() { a.archiveRequestDelete([]string{sessCopy.ID}) },
			},
		)
		return archiveItems
	})
	row.Children(func() {
		checked := s.archiveFilter.archiveSelected[sess.ID]
		box := archiveSettingsCheckbox(c, "archive-settings-check-"+sess.ID, &checked,
			tx.ArchiveSelectThread(title), p)
		if box.Changed() {
			if checked {
				s.archiveFilter.archiveSelected[sess.ID] = true
			} else {
				delete(s.archiveFilter.archiveSelected, sess.ID)
			}
		}
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, title).FontSize(13).TextColor(p.Text).SingleLine().
				Ellipsis("…").Grow(1).MinWidth(0)
			ui.Text(c, meta).FontSize(11.5).TextColor(p.Muted).SingleLine().
				Ellipsis("…").Grow(1).MinWidth(0)
		})
		ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			kit.SettingsIconButton(c, "archive-settings-open-"+sess.ID, p,
				tx.ArchiveOpenThread(title), kit.ForwardIcon).
				Tooltip(tx.ArchiveOpenAction()).
				OnClick(func() { a.archiveOpenThread(sess.ID) })
			kit.SettingsIconButton(c, "archive-settings-unarchive-"+sess.ID, p,
				tx.ArchiveRestoreThread(title), agentUnarchiveIcon).
				Tooltip(tx.AgentUnarchiveAction()).
				OnClick(func() { a.archiveRestoreIDs([]string{sess.ID}) })
			archiveSettingsDangerIconButton(c, "archive-settings-delete-"+sess.ID, p,
				tx.ArchiveDeleteThread(title), agentTrashIcon).
				Tooltip(tx.AgentDeleteSessionPermAction()).
				OnClick(func() { a.archiveRequestDelete([]string{sess.ID}) })
		})
	})
}

func (a *app) archiveSettingsMeta(c *ui.Context, tx locales.Messages, sess agentproto.Session) string {
	archived := kit.FormatRelativeAge(tx, c.Now(), archivedSessionTime(sess))
	meta := tx.ArchiveRowArchived(archived)
	if sess.CreatedAt > 0 {
		meta = tx.ArchiveRowMeta(archived, kit.FormatRelativeAge(tx, c.Now(), sess.CreatedAt))
	}
	if sid, _ := splitServerEntityID(sess.ID); sid != localServerID {
		if label := strings.TrimSpace(a.serverLabel(sid)); label != "" {
			meta = label + " · " + meta
		}
	}
	return meta
}

func (a *app) archiveSettingsEmptyCard(
	c *ui.Context,
	p kit.Palette,
	card ui.Color,
	tx locales.Messages,
	title string,
	detail string,
) {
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

func archiveSettingsCheckbox(
	c *ui.Context,
	key string,
	checked *bool,
	label string,
	p kit.Palette,
) ui.Element {
	t := c.Theme()
	box := ui.CheckboxBase(c.Key(key), checked).Label(label).Size(18, 18).
		Center().Shrink(0)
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

func archiveSettingsDangerIconButton(
	c *ui.Context,
	key string,
	p kit.Palette,
	label string,
	icon kit.IconRef,
) ui.Element {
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
	b.Children(func() {
		icon.StandardView(c, p.Danger)
	})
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

func (a *app) archiveRestoreIDs(sessionIDs []string) {
	ids := archiveSettingsUniqueIDs(sessionIDs)
	if len(ids) == 0 {
		return
	}
	for _, id := range ids {
		delete(a.settings.archiveFilter.archiveSelected, id)
	}
	a.agentUnarchiveSessions(ids)
}

func (a *app) archiveOpenThread(sessionID string) {
	if sessionID == "" {
		return
	}
	delete(a.settings.archiveFilter.archiveSelected, sessionID)
	a.agentOpenArchivedSession(sessionID)
}

func (a *app) agentOpenArchivedSession(sessionID string) {
	a.agentUnarchiveSessionWithDone(sessionID, func() {
		a.bindActivePaneToSession(sessionID)
		a.settings.inWindowOpen = false
		if a.winLifecycle.settingsWin != nil && !a.winLifecycle.settingsWin.IsDestroyed() {
			a.winLifecycle.settingsWin.Close()
		}
		if a.win != nil && !a.win.IsDestroyed() {
			a.win.Show()
			a.win.Focus()
		}
		a.invalidateAllWindows()
	})
}

func (a *app) archiveRequestDelete(sessionIDs []string) {
	ids := archiveSettingsUniqueIDs(sessionIDs)
	if len(ids) == 0 {
		return
	}
	if len(ids) == 1 && a.sessionNeedsOrphanWorktreeConfirm(ids[0]) {
		delete(a.settings.archiveFilter.archiveSelected, ids[0])
		a.requestDeleteSessionWithWorktreeCheck(ids[0])
		return
	}
	a.settings.archiveFilter.archiveDeleteIDs = ids
	a.settings.archiveFilter.archiveDeleteOpen = true
	a.invalidateAllWindows()
}

func (a *app) archiveDeleteConfirmation(c *ui.Context, p kit.Palette) {
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := kit.SettingsSurfacesFor(t)
	s := &a.settings
	if len(s.archiveFilter.archiveDeleteIDs) == 0 && s.archiveFilter.archiveDeleteOpen {
		s.archiveFilter.archiveDeleteOpen = false
	}
	cancel := func() {
		s.archiveFilter.archiveDeleteOpen = false
		s.archiveFilter.archiveDeleteIDs = nil
	}
	ui.DialogBase(c.Key("archive-delete-confirmation"), &s.archiveFilter.archiveDeleteOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.28)
		shadowAlpha := float32(.24)
		borderAlpha := float32(.12)
		if t.Dark {
			scrimAlpha = .56
			shadowAlpha = .52
			borderAlpha = .16
		}
		count := len(s.archiveFilter.archiveDeleteIDs)
		confirmTitle := tx.ArchiveDeleteConfirmTitle(count)
		if count == 1 {
			if sess, ok := a.agentFindSessionAny(s.archiveFilter.archiveDeleteIDs[0]); ok {
				title := strings.TrimSpace(sess.Title)
				if title == "" {
					title = tx.AgentUntitledSession()
				}
				confirmTitle = tx.ArchiveDeleteConfirmTitleNamed(title)
			}
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, _ := a.configureAdaptiveDialog(c, backdrop, panel, 360)
		panel.Background(popupColor).Shadow(0, 18, 48, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(16).Clip()
		a.styleAdaptiveDialogPanel(c, panel, adaptiveDialogPanelOpts{sheet: sheet, borderColor: t.Text.Alpha(borderAlpha), desktopRadius: 10, topPad: 18, horizPad: 18, bottomPad: 18})
		if a.bindAdaptiveSheetGesture(c, backdrop, panel, adaptiveSheetGestureArgs{key: "archive-delete-confirm", sheet: sheet, open: &s.archiveFilter.archiveDeleteOpen, onDismiss: cancel, baseAlpha: scrimAlpha, borderColor: t.Text.Alpha(borderAlpha)}) {
			return
		}
		btnH := a.touchControlSize(c, 30)
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, cancel)
			ui.Column(c).Gap(6).Children(func() {
				ui.Text(c, confirmTitle).FontSize(14).
					FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.ArchiveDeleteConfirmDetail(count)).FontSize(12.5).TextColor(p.Muted)
			})
			ui.Row(c).Gap(8).FillWidth().Children(func() {
				kit.SettingsButton(c, "archive-delete-cancel", p, tx.ArchiveDeleteCancelAction()).
					Grow(1).MinHeight(btnH).OnClick(cancel)
				kit.SettingsDangerButton(c, "archive-delete-confirm", p, tx.ArchiveDeleteConfirmAction()).
					Grow(1).MinHeight(btnH).OnClick(func() {
					ids := append([]string(nil), s.archiveFilter.archiveDeleteIDs...)
					cancel()
					for _, id := range ids {
						delete(s.archiveFilter.archiveSelected, id)
					}
					a.agentDeleteSessions(ids)
					a.invalidateAllWindows()
				})
			})
		})
	})
}
