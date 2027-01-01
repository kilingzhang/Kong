package settings

import (
	"cmp"
	"slices"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

type ArchivedThreadGroup struct {
	Key      string
	Name     string
	Sessions []agentproto.Session
}

// archiveLists are the archived chats of a computer as the page shows them,
// made anew when what they are made of changes.
type archiveLists struct {
	of            archiveSource
	all, filtered []agentproto.Session
	ids           []string // of the filtered ones
	groups        []ArchivedThreadGroup
}

type archiveSource struct {
	revision, changes     uint64
	threads, projects     int
	firstID, lastID       string
	query, locale, target string
}

func (s *Controller) archive(target string) *archiveLists {
	revision, archived, projects := s.host.ArchivedSessionsIndex()
	of := archiveSource{
		revision: revision, changes: s.archiveChanges, threads: len(archived), projects: projects,
		query: s.ArchiveFilter.Query, locale: s.host.EffectiveLocale(), target: target,
	}
	if len(archived) > 0 {
		of.firstID, of.lastID = archived[0].ID, archived[len(archived)-1].ID
	}
	if s.archived == nil || s.archived.of != of {
		l := &archiveLists{of: of, all: s.archivedThreads(target)}
		l.filtered = s.archiveMatching(l.all, of.query)
		l.groups = s.archiveGroups(l.filtered)
		l.ids = make([]string, len(l.filtered))
		for i := range l.filtered {
			l.ids[i] = l.filtered[i].ID
		}
		s.archived = l
	}
	return s.archived
}

func (s *Controller) archivedThreads(target string) []agentproto.Session {
	everywhere := target == kit.LocalServerID && !s.host.HasRemoteHosts()
	active, archived := s.host.AllSessionsIndex()
	hasRow := agentproto.ArchiveRows(active, archived)
	out := make([]agentproto.Session, 0, len(archived))
	for i := range archived {
		if !hasRow(&archived[i]) {
			continue
		}
		if sid, _ := kit.SplitServerEntityID(archived[i].ID); everywhere || sid == target {
			out = append(out, archived[i])
		}
	}
	slices.SortStableFunc(out, func(a, b agentproto.Session) int {
		return cmp.Or(cmp.Compare(archivedSessionTime(b), archivedSessionTime(a)), cmp.Compare(b.UpdatedAt, a.UpdatedAt), strings.Compare(a.ID, b.ID))
	})
	return out
}

func archivedSessionTime(sess agentproto.Session) int64 {
	if sess.ArchivedAt != nil {
		return *sess.ArchivedAt
	}
	return sess.UpdatedAt
}

func (s *Controller) archiveMatching(sessions []agentproto.Session, query string) []agentproto.Session {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return sessions
	}
	tx := s.host.Tx()
	out := make([]agentproto.Session, 0, len(sessions))
	for _, sess := range sessions {
		projectName := ""
		projectRoot := ""
		if proj, ok := s.host.FindProject(sess.ProjectID); ok {
			projectName = kit.ProjectDisplayName(tx, proj)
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

func (s *Controller) archiveGroups(sessions []agentproto.Session) []ArchivedThreadGroup {
	tx := s.host.Tx()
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
				name = kit.ProjectDisplayName(tx, proj)
			}
			groupIndex = len(groups)
			index[key] = groupIndex
			groups = append(groups, ArchivedThreadGroup{Key: key, Name: name})
		}
		groups[groupIndex].Sessions = append(groups[groupIndex].Sessions, sess)
	}
	return groups
}

// archiveSettingsSubpage lists the archived chats, by project.
func (s *page) archiveSettingsSubpage(p kit.Palette, card style.Color) {
	tx := s.host.Tx()
	st := &s.ArchiveFilter
	live.Ask(func() string {
		if s.host.HasControlBackendFor(s.target) {
			return s.target
		}
		return ""
	}, s.host.EnsureArchivedSessionsLoadedAsync)
	kit.SettingsHeading(p, tx.ArchiveHeading(), true)
	live.Show(func() bool { return len(s.archive(s.target).all) == 0 }, func() {
		archiveSettingsEmptyCard(p, card, tx.ArchiveNoThreads(), tx.ArchiveEmptyHint(), true)
	}, func() {
		threadSearch{
			key: "archive-settings-search", label: tx.ArchiveSearchLabel(), hint: tx.ArchiveSearchPlaceholder(), clear: tx.ArchiveClearSearch(),
			query: &st.Query, changed: func() { st.Selected.keep(s.archive(s.target).ids) },
		}.show(p)
		live.Show(func() bool { return len(s.archive(s.target).filtered) == 0 }, func() {
			archiveSettingsEmptyCard(p, card, tx.ArchiveNoMatches(), tx.ArchiveNoMatchesHint(), false)
		}, func() {
			s.archiveActions(p)
			live.Each(func() []ArchivedThreadGroup { return s.archive(s.target).groups }, func(g ArchivedThreadGroup) string { return g.Key }, func(key string, group func() ArchivedThreadGroup) {
				s.archiveGroup(p, card, key, group)
			})
		})
	})
}

func (s *page) archiveAutoSettledRow(p kit.Palette, tx locales.Messages) {
	after := &s.host.Prefs().Archive.AutoArchiveSettledAfter
	kit.SettingsRow(p, tx.ArchiveAutoSettledLabel(), tx.ArchiveAutoSettledDesc(), func() {
		pick("archive-auto-settled-after", tx.ArchiveAutoSettledLabel(), func() string { return agentproto.NormalizeAutoArchiveSettledAfter(*after) }, func() []kit.SelectOption {
			return []kit.SelectOption{
				{Value: agentproto.AutoArchiveSettled3d, Label: tx.ArchiveAutoSettled3d()},
				{Value: agentproto.AutoArchiveSettled7d, Label: tx.ArchiveAutoSettled7d()},
				{Value: agentproto.AutoArchiveSettled30d, Label: tx.ArchiveAutoSettled30d()},
				{Value: agentproto.AutoArchiveSettledOff, Label: tx.ArchiveAutoSettledOff()},
			}
		}, func(chosen string) {
			*after = chosen
			s.host.PreferencesChanged()
			s.host.SyncAgentArchivePolicySettings()
		}).Style(style.MinWidth(140))
	})
}

// archiveActions are what the ticked chats can be told to do, all at once.
func (s *page) archiveActions(p kit.Palette) {
	tx := s.host.Tx()
	st := &s.ArchiveFilter
	ids := func() []string { return s.archive(s.target).ids }
	picked := func() []string { return st.Selected.of(ids()) }
	count := live.Memo(func() int { return len(picked()) })
	ui.Row().Key("archive-settings-actions").Style(style.Width(style.Fill), style.MinHeight(30), style.Gap(8), style.Margin(0, 0, 12, 0)).Children(func() {
		st.Selected.all("archive-settings-select-all", tx.ArchiveSelectAll(), p, ids)
		ui.Text(live.Of(func() string { return tx.ArchiveSelectionSummary(count(), len(ids())) })).
			Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted), style.SingleLine(true))
		ui.Box().Style(style.Grow(1))
		ui.Show(func() bool { return count() > 0 }, func() {
			kit.SettingsButton("archive-settings-clear-selection", p, tx.ArchiveClearSelection()).OnClick(func() { st.Selected = nil })
			kit.SettingsButton("archive-settings-restore-selected", p, func() string { return tx.ArchiveRestoreSelected(count()) }).
				OnClick(func() { s.archiveRestoreIDs(picked()) })
			kit.SettingsDangerButton("archive-settings-delete-selected", p, func() string { return tx.ArchiveDeleteSelected(count()) }).
				OnClick(func() { s.archiveRequestDelete(picked()) })
		})
	})
}

func (s *page) archiveGroup(p kit.Palette, card style.Color, key string, group func() ArchivedThreadGroup) {
	tx := s.host.Tx()
	ui.Row().Key("archive-settings-project-"+key).Style(style.Width(style.Fill), style.MinHeight(30), style.Gap(8), style.Padding(0, 0, 8, 0)).Children(func() {
		live.From(func() string { return group().Name }, func(name string) {
			kit.RenderProjectMonogram(kit.ProjectMonogramOpts{Dark: kit.IsDark(), P: p, Name: name, Size: 20, Radius: 5})
			ui.Text(name).Style(style.FontSize(kit.FontBody), style.FontWeight(kit.WeightStrong), style.TextColor(p.Text), style.SingleLine(true), style.Grow(1), style.MinWidth(0))
		})
		ui.Text(live.Of(func() string { return tx.ArchiveThreadCount(len(group().Sessions)) })).
			Style(style.FontSize(kit.FontCaption), style.TextColor(p.Muted), style.NoShrink(true))
	})
	kit.SettingsCard(card, func() {
		threadRows(p, func() []agentproto.Session { return group().Sessions }, func(sess agentproto.Session) string { return sess.ID }, func(id string, sess func() agentproto.Session) {
			s.archiveRow(p, id, sess)
		})
	})
	ui.Box().Style(style.Height(14))
}

func (s *page) archiveRow(p kit.Palette, id string, sess func() agentproto.Session) {
	tx, c := s.host.Tx(), ui.Current()
	live.From(func() string { return sess().Title }, func(title string) {
		name := s.threadName(title)
		row := ui.Row().Key("archive-settings-row-"+id).Style(style.Width(style.Fill), style.MinHeight(52), style.Padding(9, 0), style.Gap(10))
		s.host.AttachAdaptiveContextMenuLazy(p, row, "archive-row-actions-"+id, name, func() []kit.ActionSheetItem {
			items := []kit.ActionSheetItem{
				{Label: tx.ArchiveOpenAction(), Icon: &kit.ForwardIcon, Run: func() { s.archiveOpenThread(id) }},
				{Label: tx.AgentUnarchiveAction(), Icon: &kit.AgentUnarchiveIcon, Run: func() { s.archiveRestoreIDs([]string{id}) }},
			}
			if copied := s.host.SessionCopyID(sess()); copied != "" {
				items = append(items, kit.ActionSheetItem{Label: tx.AgentCopySessionID(), Icon: &kit.CopyIcon, Run: func() { c.WriteClipboard(copied) }})
			}
			return append(items, kit.ActionSheetItem{Separator: true},
				kit.ActionSheetItem{Label: tx.AgentDeleteSessionPermAction(), Icon: &kit.WSTrashIcon, Destructive: true, Run: func() { s.archiveRequestDelete([]string{id}) }})
		})
		row.Children(func() {
			s.ArchiveFilter.Selected.tick("archive-settings-check-"+id, tx.ArchiveSelectThread(name), p, id)
			s.threadLines(p, title, func() string { return s.archivedWhen(tx, c, sess()) }).Style(style.Grow(1))
			ui.Row().Style(style.Gap(6), style.NoShrink(true)).Children(func() {
				kit.SettingsIconButton("archive-settings-open-"+id, p, tx.ArchiveOpenThread(name), kit.ForwardIcon).
					Tooltip(tx.ArchiveOpenAction()).OnClick(func() { s.archiveOpenThread(id) })
				kit.SettingsIconButton("archive-settings-unarchive-"+id, p, tx.ArchiveRestoreThread(name), kit.AgentUnarchiveIcon).
					Tooltip(tx.AgentUnarchiveAction()).OnClick(func() { s.archiveRestoreIDs([]string{id}) })
				archiveDeleteButton("archive-settings-delete-"+id, p, tx.ArchiveDeleteThread(name)).
					Tooltip(tx.AgentDeleteSessionPermAction()).OnClick(func() { s.archiveRequestDelete([]string{id}) })
			})
		})
	})
}

// archivedWhen says when a chat was archived and begun, and on which computer.
func (s *Controller) archivedWhen(tx locales.Messages, c *ui.Context, sess agentproto.Session) string {
	said := kit.FormatRelativeAge(tx, c.Now(), archivedSessionTime(sess))
	if sess.CreatedAt > 0 {
		said = tx.ArchiveRowMeta(said, kit.FormatRelativeAge(tx, c.Now(), sess.CreatedAt))
	} else {
		said = tx.ArchiveRowArchived(said)
	}
	if sid, _ := kit.SplitServerEntityID(sess.ID); sid != kit.LocalServerID {
		if label := strings.TrimSpace(s.host.ServerLabel(sid)); label != "" {
			return label + " · " + said
		}
	}
	return said
}

// archiveSettingsEmptyCard stands in place of the list. An archive without a
// chat has the planet; a search that finds nothing says so in words alone.
func archiveSettingsEmptyCard(p kit.Palette, card style.Color, title, detail string, planet bool) {
	kit.SettingsCard(card, func() {
		ui.Column().Style(style.Width(style.Fill), style.Padding(22, 8), style.Gap(4), style.Align(style.Center)).Children(func() {
			if planet {
				kit.RenderEmptyMark(p).Style(style.Margin(0, 0, 6, 0))
			}
			ui.Text(title).Style(style.FontSize(kit.FontReading), style.FontWeight(kit.WeightStrong), style.TextColor(p.Text), style.TextAlign(style.Center))
			ui.Text(detail).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted), style.TextAlign(style.Center), style.MaxWidth(400))
		})
	})
}

func archiveDeleteButton(key string, p kit.Palette, label string) ui.Element {
	size, radius := kit.WorkspaceControlSize(26), float32(7)
	if kit.UsesTouchControls() {
		size, radius = max(size, 38), 9
	}
	b := ui.ButtonBase().Key(key).Label(label).Style(style.Width(size), style.Height(size), style.Radius(radius), style.NoShrink(true),
		style.TextColor(p.Danger), style.BorderWidth(1), style.BorderColor(p.Danger.Alpha(.20)), style.Background(p.Danger.Alpha(.08)),
		kit.Hovered(style.Background(p.Danger.Alpha(.16))), style.Pressed(style.Background(p.Danger.Alpha(.24))))
	kit.ApplyTouchPressScale(b, .93, kit.MotionContextDisabled())
	return b.Children(func() { kit.WSTrashIcon.StandardView(style.Color{}) })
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
	s.ArchiveFilter.Selected.drop(ids...)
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

// archiveRestoreConfirmation asks whether the chats that belong to the one that
// comes back come with it.
func (s *Controller) archiveRestoreConfirmation(p kit.Palette) {
	tx := s.host.Tx()
	restore := &s.ArchiveFilter.Restore
	cancel := func() { *restore = ArchiveRestorePrompt{} }
	question{
		key: "archive-restore-family-confirm", width: 440, open: live.Field(func() *bool { return &restore.Open }), shut: cancel,
		words: func() (string, string) {
			title, others := restore.ParentID, max(1, len(restore.FamilyIDs)-1)
			_, archived, _ := s.host.ArchivedSessionsIndex()
			if i := slices.IndexFunc(archived, func(sess agentproto.Session) bool { return sess.ID == restore.ParentID }); i >= 0 {
				if named := cleanAgentLabel(archived[i].Title); named != "" {
					title = named
				}
			}
			return tx.ArchiveRestoreFamilyTitleNamed(title, others), tx.ArchiveRestoreFamilyDetail(others)
		},
		answers: func(size style.Attr) {
			restoring := func(all bool) func() {
				return func() {
					ids := restore.FamilyIDs
					if !all {
						ids = []string{restore.ParentID}
					}
					cancel()
					s.archiveRestoreCommit(ids)
				}
			}
			kit.SettingsButton("archive-restore-cancel", p, tx.ArchiveDeleteCancelAction()).Style(size, style.Grow(0)).OnClick(cancel)
			kit.SettingsButton("archive-restore-only-this", p, tx.ArchiveRestoreOnlyThisAction()).Style(size).OnClick(restoring(false))
			kit.SettingsPrimaryButton("archive-restore-family", p, tx.ArchiveRestoreFamilyAction()).Style(size).OnClick(restoring(true))
		},
	}.show(p)
}

func (s *Controller) archiveOpenThread(sessionID string) {
	if sessionID == "" {
		return
	}
	s.ArchiveFilter.Selected.drop(sessionID)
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
		s.ArchiveFilter.Selected.drop(ids[0])
		s.host.RequestDeleteSessionWithWorktreeCheck(ids[0])
		return
	}
	s.ArchiveFilter.DeleteIDs = ids
	s.ArchiveFilter.DeleteOpen = true
}

func (s *Controller) archiveDeleteConfirmation(p kit.Palette) {
	tx := s.host.Tx()
	st := &s.ArchiveFilter
	cancel := func() { st.DeleteOpen, st.DeleteIDs = false, nil }
	question{
		key: "archive-delete-confirmation", open: live.Field(func() *bool { return &st.DeleteOpen }), shut: cancel,
		words: func() (string, string) {
			count := len(st.DeleteIDs)
			title := tx.ArchiveDeleteConfirmTitle(count)
			if count == 1 {
				if sess, ok := s.host.FindSessionAny(st.DeleteIDs[0]); ok {
					title = tx.ArchiveDeleteConfirmTitleNamed(s.threadName(sess.Title))
				}
			}
			return title, tx.ArchiveDeleteConfirmDetail(count)
		},
		answers: func(size style.Attr) {
			kit.SettingsButton("archive-delete-cancel", p, tx.ArchiveDeleteCancelAction()).Style(size).OnClick(cancel)
			kit.SettingsDangerButton("archive-delete-confirm", p, tx.ArchiveDeleteConfirmAction()).Style(size).OnClick(func() {
				ids := st.DeleteIDs
				cancel()
				st.Selected.drop(ids...)
				s.host.DeleteSessions(ids)
			})
		},
	}.show(p)
}
