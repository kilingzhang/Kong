package main

import (
	"sort"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/locales"
)

type archivedThreadGroup struct {
	key      string
	name     string
	sessions []agentsvc.Session
}

// archiveSettingsSessions lists every archived thread the settings page can
// act on. Side chats and subagents stay inside their archived parent.
func (a *app) archiveSettingsSessions() []agentsvc.Session {
	out := make([]agentsvc.Session, 0, len(a.agent.index.ArchivedSessions))
	for _, sess := range a.agent.index.ArchivedSessions {
		if sess.IsHiddenChild() {
			continue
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

func archivedSessionTime(sess agentsvc.Session) int64 {
	if sess.ArchivedAt != nil {
		return *sess.ArchivedAt
	}
	return sess.UpdatedAt
}

func (a *app) archiveSettingsFilteredSessions(
	sessions []agentsvc.Session,
	query string,
	tx locales.Messages,
) []agentsvc.Session {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return sessions
	}
	out := make([]agentsvc.Session, 0, len(sessions))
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
	sessions []agentsvc.Session,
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
	sessions []agentsvc.Session,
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

func (a *app) archiveSettings(c *ui.Context, p uiPalette, card ui.Color) {
	tx := a.tx(c)
	s := &a.settings
	if s.archiveSelected == nil {
		s.archiveSelected = map[string]bool{}
	}
	all := a.archiveSettingsSessions()
	settingsHeading(c, p, tx.ArchiveHeading(), true)
	if len(all) == 0 {
		s.archiveSelected = map[string]bool{}
		a.archiveSettingsEmptyCard(c, p, card, tx, tx.ArchiveNoThreads(), tx.ArchiveEmptyHint())
		return
	}

	ui.Row(c.Key("archive-settings-search-row")).FillWidth().Gap(8).AlignItems(ui.Center).
		Margin(0, 0, 10, 0).Children(func() {
		searchIcon.standardView(c, p.Muted).Shrink(0)
		settingsTextField(c, "archive-settings-search", &s.archiveQuery,
			tx.ArchiveSearchLabel(), tx.ArchiveSearchPlaceholder(), 0).Grow(1)
		if s.archiveQuery != "" {
			clear := settingsIconButton(c, "archive-settings-search-clear", p, tx.ArchiveClearSearch(), closeIcon)
			clear.OnClick(func() {
				s.archiveQuery = ""
				s.archiveSelected = map[string]bool{}
				a.invalidateAllWindows()
			})
		}
	})

	filtered := a.archiveSettingsFilteredSessions(all, s.archiveQuery, tx)
	visible := make(map[string]bool, len(filtered))
	for _, sess := range filtered {
		visible[sess.ID] = true
	}
	for id := range s.archiveSelected {
		if !visible[id] {
			delete(s.archiveSelected, id)
		}
	}

	if len(filtered) > 0 {
		a.archiveSettingsActions(c, p, tx, filtered)
	}
	if len(filtered) == 0 {
		a.archiveSettingsEmptyCard(c, p, card, tx, tx.ArchiveNoMatches(), tx.ArchiveNoMatchesHint())
		return
	}

	for _, group := range a.archiveSettingsGroups(filtered, tx) {
		a.archiveSettingsGroup(c, p, card, tx, group)
	}
}

func (a *app) archiveSettingsActions(
	c *ui.Context,
	p uiPalette,
	tx locales.Messages,
	visible []agentsvc.Session,
) {
	s := &a.settings
	selected := archiveSettingsSelectedIDs(visible, s.archiveSelected)
	allSelected := len(visible) > 0 && len(selected) == len(visible)
	checked := allSelected
	ui.Row(c.Key("archive-settings-actions")).FillWidth().MinHeight(30).Gap(8).
		AlignItems(ui.Center).Margin(0, 0, 12, 0).Children(func() {
		selectAll := archiveSettingsCheckbox(c, "archive-settings-select-all", &checked,
			tx.ArchiveSelectAll(), p)
		if selectAll.Changed() {
			if checked {
				for _, sess := range visible {
					s.archiveSelected[sess.ID] = true
				}
			} else {
				for _, sess := range visible {
					delete(s.archiveSelected, sess.ID)
				}
			}
		}
		ui.Text(c, tx.ArchiveSelectionSummary(len(selected), len(visible))).
			FontSize(11.5).TextColor(p.Muted).SingleLine()
		ui.Box(c).Grow(1)
		if len(selected) == 0 {
			return
		}
		settingsButton(c, "archive-settings-clear-selection", p, tx.ArchiveClearSelection()).
			OnClick(func() {
				s.archiveSelected = map[string]bool{}
				a.invalidateAllWindows()
			})
		settingsButton(c, "archive-settings-restore-selected", p,
			tx.ArchiveRestoreSelected(len(selected))).
			OnClick(func() {
				a.archiveRestoreIDs(archiveSettingsSelectedIDs(visible, s.archiveSelected))
			})
		settingsDangerButton(c, "archive-settings-delete-selected", p,
			tx.ArchiveDeleteSelected(len(selected))).
			OnClick(func() {
				a.archiveRequestDelete(archiveSettingsSelectedIDs(visible, s.archiveSelected))
			})
	})
}

func (a *app) archiveSettingsGroup(
	c *ui.Context,
	p uiPalette,
	card ui.Color,
	tx locales.Messages,
	group archivedThreadGroup,
) {
	t := c.Theme()
	ui.Row(c.Key("archive-settings-project-"+group.key)).FillWidth().MinHeight(30).Gap(8).
		AlignItems(ui.Center).Padding(0, 0, 8, 0).Children(func() {
		renderProjectMonogram(c, t.Dark, p, group.name, 20, 5, 9, false)
		ui.Text(c, group.name).FontSize(13).FontWeight(600).TextColor(p.Text).
			SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		ui.Text(c, tx.ArchiveThreadCount(len(group.sessions))).FontSize(11).TextColor(p.Muted).Shrink(0)
	})
	settingsCard(c, card, func() {
		for i, sess := range group.sessions {
			if i > 0 {
				settingsRule(c, p)
			}
			a.archiveSettingsRow(c, p, tx, sess)
		}
	})
	ui.Box(c).Height(14)
}

func (a *app) archiveSettingsRow(
	c *ui.Context,
	p uiPalette,
	tx locales.Messages,
	sess agentsvc.Session,
) {
	s := &a.settings
	title := strings.TrimSpace(sess.Title)
	if title == "" {
		title = tx.AgentUntitledSession()
	}
	meta := a.archiveSettingsMeta(c, tx, sess)
	row := ui.Row(c.Key("archive-settings-row-"+sess.ID)).FillWidth().MinHeight(52).
		Padding(9, 0).Gap(10).AlignItems(ui.Center)
	row.ContextMenu(func(menu *ui.Menu) {
		if menu.Item(tx.ArchiveOpenAction()).Chosen() {
			a.archiveOpenThread(sess.ID)
		}
		if menu.Item(tx.AgentUnarchiveAction()).Chosen() {
			a.archiveRestoreIDs([]string{sess.ID})
		}
		if copyID := agentSessionCopyID(sess); copyID != "" &&
			menu.Item(tx.AgentCopySessionID()).Chosen() {
			c.Services().WriteClipboard(copyID)
		}
		menu.Separator()
		if menu.Item(tx.AgentDeleteSessionPermAction()).Chosen() {
			a.archiveRequestDelete([]string{sess.ID})
		}
	})
	row.Children(func() {
		checked := s.archiveSelected[sess.ID]
		box := archiveSettingsCheckbox(c, "archive-settings-check-"+sess.ID, &checked,
			tx.ArchiveSelectThread(title), p)
		if box.Changed() {
			if checked {
				s.archiveSelected[sess.ID] = true
			} else {
				delete(s.archiveSelected, sess.ID)
			}
		}
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Text(c, title).FontSize(13).TextColor(p.Text).SingleLine().
				Ellipsis("…").Grow(1).MinWidth(0)
			ui.Text(c, meta).FontSize(11.5).TextColor(p.Muted).SingleLine().
				Ellipsis("…").Grow(1).MinWidth(0)
		})
		ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
			settingsIconButton(c, "archive-settings-open-"+sess.ID, p,
				tx.ArchiveOpenThread(title), forwardIcon).
				Tooltip(tx.ArchiveOpenAction()).
				OnClick(func() { a.archiveOpenThread(sess.ID) })
			settingsIconButton(c, "archive-settings-unarchive-"+sess.ID, p,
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

func (a *app) archiveSettingsMeta(c *ui.Context, tx locales.Messages, sess agentsvc.Session) string {
	archived := formatSidebarRelativeAge(tx, c.Now(), archivedSessionTime(sess))
	meta := tx.ArchiveRowArchived(archived)
	if sess.CreatedAt > 0 {
		meta = tx.ArchiveRowMeta(archived, formatSidebarRelativeAge(tx, c.Now(), sess.CreatedAt))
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
	p uiPalette,
	card ui.Color,
	tx locales.Messages,
	title string,
	detail string,
) {
	settingsCard(c, card, func() {
		ui.Row(c.Key("archive-settings-empty")).FillWidth().MinHeight(uiMetrics(false).SettingsRowHeight).
			Padding(9, 0).Gap(10).AlignItems(ui.Center).Children(func() {
			agentArchiveIcon.standardView(c, p.Muted).Shrink(0)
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
	p uiPalette,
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
					checkIcon.standardView(c, p.AccentOnSolid)
				}
			})
	})
	return box
}

func archiveSettingsDangerIconButton(
	c *ui.Context,
	key string,
	p uiPalette,
	label string,
	icon iconRef,
) ui.Element {
	b := ui.ButtonBase(c.Key(key)).Label(label).Size(26, 26).Radius(7).Center().Shrink(0)
	fill := p.Danger.Alpha(.08)
	border := p.Danger.Alpha(.20)
	if b.Pressed() {
		fill = p.Danger.Alpha(.24)
	} else if b.Hovered() {
		fill = p.Danger.Alpha(.16)
	}
	b.Background(fill).Border(1, border)
	b.Children(func() {
		icon.standardView(c, p.Danger)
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
		delete(a.settings.archiveSelected, id)
	}
	a.agentUnarchiveSessions(ids)
}

func (a *app) archiveOpenThread(sessionID string) {
	if sessionID == "" {
		return
	}
	delete(a.settings.archiveSelected, sessionID)
	a.agentOpenArchivedSession(sessionID)
}

func (a *app) agentOpenArchivedSession(sessionID string) {
	a.agentUnarchiveSessionWithDone(sessionID, func() {
		a.bindActivePaneToSession(sessionID)
		a.settings.inWindowOpen = false
		if a.settingsWin != nil && !a.settingsWin.IsDestroyed() {
			a.settingsWin.Close()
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
	a.settings.archiveDeleteIDs = ids
	a.settings.archiveDeleteOpen = true
	a.invalidateAllWindows()
}

func (a *app) archiveDeleteConfirmation(c *ui.Context, p uiPalette) {
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, _, _, popupColor := settingsSurfacesFor(t)
	s := &a.settings
	if len(s.archiveDeleteIDs) == 0 && s.archiveDeleteOpen {
		s.archiveDeleteOpen = false
	}
	cancel := func() {
		s.archiveDeleteOpen = false
		s.archiveDeleteIDs = nil
	}
	ui.DialogBase(c.Key("archive-delete-confirmation"), &s.archiveDeleteOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.28)
		shadowAlpha := float32(.24)
		borderAlpha := float32(.12)
		if t.Dark {
			scrimAlpha = .56
			shadowAlpha = .52
			borderAlpha = .16
		}
		count := len(s.archiveDeleteIDs)
		confirmTitle := tx.ArchiveDeleteConfirmTitle(count)
		if count == 1 {
			if sess, ok := a.agentFindSessionAny(s.archiveDeleteIDs[0]); ok {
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
		a.styleAdaptiveDialogPanel(c, panel, sheet, t.Text.Alpha(borderAlpha), 10, 18, 18, 18)
		if a.bindAdaptiveSheetGesture(c, "archive-delete-confirm", sheet, &s.archiveDeleteOpen, cancel, backdrop, panel, scrimAlpha, t.Text.Alpha(borderAlpha)) {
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
				settingsButton(c, "archive-delete-cancel", p, tx.ArchiveDeleteCancelAction()).
					Grow(1).MinHeight(btnH).OnClick(cancel)
				settingsDangerButton(c, "archive-delete-confirm", p, tx.ArchiveDeleteConfirmAction()).
					Grow(1).MinHeight(btnH).OnClick(func() {
					ids := append([]string(nil), s.archiveDeleteIDs...)
					cancel()
					for _, id := range ids {
						delete(s.archiveSelected, id)
					}
					a.agentDeleteSessions(ids)
					a.invalidateAllWindows()
				})
			})
		})
	})
}
