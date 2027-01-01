package sidebar

import (
	"cmp"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/locales"
)

func (s *Controller) OpenQuickPalette(preferCommands bool) {
	s.h.SessionSearchWarmUp()
	s.palette.PaletteOpen = true
	s.palette.PalettePreferCommands = preferCommands
	s.palette.PaletteHighlight = 0
	s.palette.PaletteQuery = ""
	s.palette.PaletteCache.valid = false
	s.palette.PalettePendingFocus = true
	s.palette.PaletteShown = ""
	s.palette.PaletteShownQuery = ""
	s.palette.PaletteScroll = ui.ScrollState{}
}

func (s *Controller) ToggleQuickPalette(preferCommands bool) {
	if s.palette.PaletteOpen && s.palette.PalettePreferCommands == preferCommands {
		s.CloseQuickPalette()
		return
	}
	s.OpenQuickPalette(preferCommands)
}

func (s *Controller) CloseQuickPalette() {
	s.palette.PaletteOpen = false
	s.palette.PalettePendingFocus = false
	s.palette.PaletteQuery = ""
	if strings.TrimSpace(*s.searchQuery) == "" {
		s.h.SessionSearchQueryChanged("", false)
	}
}

// QuickPaletteEntries returns flat palette entries for query across current workspace state.
func (s *Controller) QuickPaletteEntries(c *ui.Context, t *ui.Theme, tx locales.Messages, query string) []PaletteEntry {
	_, flat := s.buildQuickPaletteSections(c, t, tx, query)
	return flat
}

type paletteBuildCtx struct {
	t             *ui.Theme
	tx            locales.Messages
	ws            PaletteWorkspaceState
	activeBlkID   string
	activeSess    agentproto.Session
	q             string
	ql            string
	hasActiveSess bool
	cmdOnly       bool
}

func (s *Controller) buildQuickPaletteSections(c *ui.Context, t *ui.Theme, tx locales.Messages, query string) ([]PaletteSection, []PaletteEntry) {
	return s.buildQuickPaletteSectionsWithState(c, t, tx, s.h.PaletteWorkspaceState(), query)
}

func (s *Controller) buildQuickPaletteSectionsWithState(c *ui.Context, t *ui.Theme, tx locales.Messages, ws PaletteWorkspaceState, query string) ([]PaletteSection, []PaletteEntry) {
	raw := strings.TrimSpace(query)
	cmdOnly := strings.HasPrefix(raw, ">")
	q := raw
	if cmdOnly {
		q = strings.TrimSpace(strings.TrimPrefix(raw, ">"))
	}
	pc := paletteBuildCtx{
		t: t, tx: tx, ws: ws, activeBlkID: ws.ActiveBlockID, activeSess: ws.ActiveSession,
		q: q, ql: strings.ToLower(q), hasActiveSess: ws.HasActiveSession, cmdOnly: cmdOnly,
	}
	cmds := s.collectQuickPaletteCommands(c, pc)
	var terminals, sessions, tasks, projects []PaletteEntry
	if !cmdOnly {
		terminals = s.collectQuickPaletteTerminals(pc)
		sessions = s.collectQuickPaletteSessions(c, pc)
		tasks = s.collectQuickPaletteTasks(pc)
		projects = s.collectQuickPaletteProjects(pc)
	}
	commands := PaletteSection{key: "commands", title: tx.PaletteSectionCommands(), entries: cmds}
	all := []PaletteSection{
		{key: "terminals", title: tx.PaletteSectionTerminals(), entries: terminals},
		{key: "sessions", title: tx.PaletteSectionSessions(), entries: sessions},
		{key: "tasks", title: tx.IssuesTitle(), entries: tasks},
		{key: "projects", title: tx.PaletteSectionProjects(), entries: projects},
	}
	if s.palette.PalettePreferCommands {
		all = append([]PaletteSection{commands}, all...)
	} else {
		all = append(all, commands)
	}
	sections := slices.DeleteFunc(all, func(sec PaletteSection) bool { return len(sec.entries) == 0 })

	var flat []PaletteEntry
	for _, sec := range sections {
		flat = append(flat, sec.entries...)
	}
	return sections, flat
}

func (s *Controller) collectQuickPaletteCommands(c *ui.Context, pc paletteBuildCtx) []PaletteEntry {
	tx, ws := pc.tx, pc.ws
	activeSess, hasActiveSess, ql := pc.activeSess, pc.hasActiveSess, pc.ql
	var cmds []PaletteEntry
	addCmd := func(key, title, badge string, fn func()) {
		if ql != "" && !strings.Contains(strings.ToLower(title), ql) && !strings.Contains(strings.ToLower(badge), ql) {
			return
		}
		cmds = append(cmds, PaletteEntry{
			Key:   key,
			Kind:  PaletteEntryCommand,
			Title: title,
			badge: badge,
			Run:   fn,
		})
	}

	desktopPalette := s.h.IsDesktopPlatform() && !s.h.PhoneWorkspace()
	// Real multi-pane splits exist on desktop and tablet; the phone shows one
	// pane at a time, so its palette leaves these commands out.
	panePalette := !s.h.PhoneWorkspace()
	addCmd("cmd-new-chat", tx.PaletteCmdNewChat(), s.h.ShortcutDisplayFor("session.new"), func() {
		s.h.TriggerShortcutNewSession()
	})
	if s.h.IsDesktopPlatform() {
		addCmd("cmd-open-folder-workbench", tx.WorkbenchOpenFolder(), "", func() {
			s.h.OpenFolderForWorkbench(kit.LocalServerID)
		})
	}
	if desktopPalette {
		addCmd("cmd-new-terminal", tx.PaletteCmdNewTerminal(), s.h.ShortcutDisplayFor("client.tab.new"), func() {
			s.h.OpenTerminal("tab", "")
		})
	}
	if panePalette {
		addCmd("cmd-split-term-right", tx.PaletteCmdSplitTerminalRight(), "", func() {
			s.h.OpenTerminal("split", "horizontal")
		})
		addCmd("cmd-split-term-down", tx.PaletteCmdSplitTerminalDown(), "", func() {
			s.h.OpenTerminal("split", "vertical")
		})
		addCmd("cmd-new-floating-term", tx.PaletteCmdNewFloatingTerminal(), s.h.ShortcutDisplayFor("pane.new_floating"), func() {
			s.h.OpenTerminal("float", "")
		})
	}
	addCmd("cmd-open-explorer", tx.PaletteCmdNewExplorer(), "", func() {
		s.h.OpenExplorerPath("")
	})
	if s.h.IsDesktopPlatform() && kit.PreviewDemoRoot() != "" {
		addCmd("cmd-preview-gallery", tx.PaletteCmdPreviewGallery(), "", func() {
			s.h.OpenExplorerPath(kit.PreviewDemoRoot())
		})
	}
	if ws.ActiveTermBlkID != "" {
		bid := ws.ActiveTermBlkID
		tid := ws.ActiveTerminalID
		addCmd("cmd-term-find", tx.PaletteCmdTerminalFind(), s.h.ShortcutDisplayFor("client.find.open"), func() {
			s.h.TerminalFind(bid)
		})
		addCmd("cmd-term-clear", tx.PaletteCmdTerminalClear(), "", func() {
			s.h.TerminalClear(bid, tid)
		})
		addCmd("cmd-term-restart", tx.PaletteCmdTerminalRestart(), "", func() {
			s.h.TerminalRestart(bid)
		})
	}
	addCmd("cmd-open-usage", tx.PaletteCmdOpenUsage(), s.h.ShortcutDisplayFor("client.usage.open"), func() {
		s.h.OpenUsageModal()
	})
	addCmd("cmd-open-scheduled-tasks", tx.PaletteCmdScheduledTasks(), "", func() {
		s.h.OpenScheduledTasks()
	})
	if s.h.CreationModeEnabled() {
		addCmd("cmd-creation-open", tx.ShortcutActionClientCreationOpen(), s.h.ShortcutDisplayFor("client.creation.open"), func() {
			s.h.OpenCreationSession(false)
		})
		addCmd("cmd-creation-workshop", tx.ShortcutActionClientCreationWorkshop(), s.h.ShortcutDisplayFor("client.creation.workshop"), func() {
			s.h.OpenCreationWorkshop()
		})
	}
	if hasActiveSess {
		sessID := activeSess.ID
		if !activeSess.HasActiveWork() {
			if activeSess.HasUnread {
				addCmd("cmd-mark-read", tx.PaletteCmdMarkSessionRead(), "", func() {
					s.h.SetSessionUnread(sessID, false)
				})
			} else {
				addCmd("cmd-mark-unread", tx.PaletteCmdMarkSessionUnread(), "", func() {
					s.h.SetSessionUnread(sessID, true)
				})
			}
		}
		settleShortcut := s.h.ShortcutDisplayFor("session.settle")
		if activeSess.SettledAt != nil {
			addCmd("cmd-reopen", tx.PaletteCmdReopenSession(), settleShortcut, func() {
				s.h.SetSessionSettled(sessID, false)
			})
		} else if !activeSess.HasActiveWork() {
			addCmd("cmd-settle", tx.PaletteCmdSettleSession(), settleShortcut, func() {
				s.h.SetSessionSettled(sessID, true)
			})
		}
	}
	addCmd("cmd-tasks", tx.IssuesShow(), s.h.ShortcutDisplayFor("client.tasks.show"), func() { s.h.ExecuteShortcut("client.tasks.show") })
	addCmd("cmd-bot-apps", tx.BotsApps(), s.h.ShortcutDisplayFor("bots.apps"), s.h.OpenBotApps)
	if !s.h.UsesPhoneSessionRoot() {
		addCmd("cmd-toggle-sidebar", tx.PaletteCmdToggleSidebar(), s.h.ShortcutDisplayFor("client.sidebar.toggle"), func() {
			s.h.ToggleSidebar()
		})
		addCmd("cmd-toggle-sections", tx.PaletteCmdToggleSections(), s.h.ShortcutDisplayFor("client.sections.toggle"), func() {
			s.h.ExecuteShortcut("client.sections.toggle")
		})
		addCmd("cmd-decision-deck", tx.PaletteCmdDecisionDeck(), s.h.ShortcutDisplayFor("session.decision_deck"), func() {
			s.OpenDecisionDeck()
		})
		addCmd("cmd-next-attention", tx.PaletteCmdNextAttention(), s.h.ShortcutDisplayFor("session.next_attention"), func() {
			s.h.ExecuteShortcut("session.next_attention")
		})
		groupTitle := tx.SidebarGroupByProject()
		if s.shelves.Triage.GroupMode == SidebarGroupByProject {
			groupTitle = tx.SidebarGroupByStatus()
		}
		addCmd("cmd-toggle-group-mode", groupTitle, "", func() {
			s.toggleDesktopGroupMode()
		})
		densityTitle := tx.SidebarRowsCompact()
		if s.isCompactRows() {
			densityTitle = tx.SidebarRowsComfortable()
		}
		addCmd("cmd-toggle-compact-rows", densityTitle, "", func() {
			s.toggleCompactRows()
		})
		hideIdleTitle := tx.SidebarPulseOnly()
		if s.isHideIdle() {
			hideIdleTitle = tx.SidebarShowAllSessions()
		}
		addCmd("cmd-toggle-hide-idle", hideIdleTitle, "", func() {
			s.toggleHideIdle()
		})
		_, _, recents, _, _, _, _ := s.FamilyBuckets(c.Now())
		if ids := s.recentsSettleableIDs(recents); len(ids) > 0 {
			addCmd("cmd-settle-read", tx.PaletteCmdSettleRead(), "", func() {
				s.RequestBatchSettleRead(ids)
			})
		}
	}
	s.appendPaletteActiveBlockCommands(c, pc, addCmd, panePalette)
	s.appendPaletteAppAndLayoutCommands(pc, addCmd, panePalette)
	return cmds
}

func (s *Controller) appendPaletteAppAndLayoutCommands(
	pc paletteBuildCtx, addCmd func(string, string, string, func()), panePalette bool,
) {
	t, tx := pc.t, pc.tx
	isDark := t.Dark
	addCmd("cmd-appearance", tx.PaletteCmdToggleAppearance(), "", func() {
		if isDark {
			s.h.SetPreferencesScheme(1)
		} else {
			s.h.SetPreferencesScheme(2)
		}
		s.h.PreferencesChanged()
	})
	if s.h.IsDesktopPlatform() {
		if s.h.Material() == 1 {
			addCmd("cmd-material", tx.PaletteCmdSwitchMaterialGlass(), "", func() {
				s.h.SetMaterial(0)
				s.h.PreferencesChanged()
			})
		} else {
			addCmd("cmd-material", tx.PaletteCmdSwitchMaterialClassic(), "", func() {
				s.h.SetMaterial(1)
				s.h.PreferencesChanged()
			})
		}
	}
	addCmd("cmd-settings", tx.PaletteCmdOpenSettings(), s.h.ShortcutDisplayFor("client.settings"), func() {
		s.h.OpenSettings()
	})
	addCmd("cmd-send-feedback", tx.SidebarSendFeedback(), "", func() {
		_, hasCrash := s.h.FeedbackState()
		s.h.OpenFeedbackDialog(hasCrash)
	})
	addCmd("cmd-typography", tx.PaletteCmdCustomizeTypography(), "", func() {
		s.h.OpenAppearanceTypographySettings()
	})
	addCmd("cmd-font-increase", tx.PaletteCmdIncreaseFont(), s.h.ShortcutDisplayFor("client.font.increase"), func() {
		s.h.ExecuteShortcut("client.font.increase")
	})
	addCmd("cmd-font-decrease", tx.PaletteCmdDecreaseFont(), s.h.ShortcutDisplayFor("client.font.decrease"), func() {
		s.h.ExecuteShortcut("client.font.decrease")
	})
	addCmd("cmd-font-reset", tx.PaletteCmdResetFont(), s.h.ShortcutDisplayFor("client.font.reset"), func() {
		s.h.ExecuteShortcut("client.font.reset")
	})
	if panePalette {
		addCmd("cmd-width-wider", tx.PaletteCmdWidenContent(), "", func() {
			s.h.StepContentWidth(40)
		})
		addCmd("cmd-width-narrower", tx.PaletteCmdNarrowContent(), "", func() {
			s.h.StepContentWidth(-40)
		})
	}
	addCmd("cmd-welcome-guide", tx.PaletteCmdWelcomeGuide(), "", func() {
		s.h.ReopenOnboarding()
	})
	addCmd("cmd-screensaver", tx.PaletteCmdScreensaver(), s.h.ShortcutDisplayFor("client.screensaver"), func() {
		s.h.StartScreensaver()
	})
}

func (s *Controller) appendPaletteActiveBlockCommands(
	c *ui.Context, pc paletteBuildCtx, addCmd func(string, string, string, func()), panePalette bool,
) {
	tx, activeBlkID, chat := pc.tx, pc.activeBlkID, pc.ws.ActiveChat
	if activeBlkID == "" {
		return
	}
	blkID := activeBlkID
	addCmd("cmd-toggle-terminal", tx.PaletteCmdToggleTerminal(), s.h.ShortcutDisplayFor("pane.toggle_terminal"), func() {
		s.h.ToggleWorkspaceTerminalSplit(blkID)
	})
	addCmd("cmd-toggle-changes", tx.WorkspaceToggleChangesTooltip(), s.h.ShortcutDisplayFor("pane.toggle_changes"), func() {
		s.h.ToggleWorkspaceRightPanel(blkID)
	})
	if chat != nil {
		chatID := chat.BlockID
		desktopTitle := tx.PaletteCmdRemoteDesktop()
		if lbl := strings.TrimSpace(chat.RemoteDesktopHost); lbl != "" {
			desktopTitle = tx.PaletteCmdRemoteDesktopHost(kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), lbl))
		}
		addCmd("cmd-remote-desktop", desktopTitle, "", func() {
			s.h.OpenRemoteDesktop(chatID)
		})
		if chat.HasProjectRoot {
			addCmd("cmd-switch-branch", tx.PaletteCmdSwitchBranch(), "", func() {
				s.h.OpenWorkspaceBranchPopover(c, chatID)
			})
			addCmd("cmd-git-commit-push", tx.PaletteCmdGitCommitPush(), "", func() {
				s.h.OpenWorkspaceGitAction(c, chatID, "commit_push")
			})
		}
		if chat.SessionID != "" {
			if chat.CanStartSideChat {
				addCmd("cmd-new-sidechat", tx.PaletteCmdNewSideChat(), "", func() {
					s.h.StartSideChat(chatID)
				})
			}
		}
	}
	if panePalette {
		addCmd("cmd-split-right", tx.PaletteCmdSplitRight(), s.h.ShortcutDisplayFor("pane.split.right"), func() {
			s.h.SplitFocusedBlock(blkID, "horizontal")
		})
		addCmd("cmd-split-down", tx.PaletteCmdSplitDown(), s.h.ShortcutDisplayFor("pane.split.down"), func() {
			s.h.SplitFocusedBlock(blkID, "vertical")
		})
		addCmd("cmd-float-pane", tx.PaletteCmdFloatPane(), s.h.ShortcutDisplayFor("pane.float"), func() {
			s.h.ExecuteShortcut("pane.float")
		})
		addCmd("cmd-swap-pane", tx.PaletteCmdSwapPane(), "", func() {
			s.h.SwapWithNextBlock(blkID)
		})
		addCmd("cmd-zoom-pane", tx.PaletteCmdZoomPane(), s.h.ShortcutDisplayFor("pane.zoom"), func() {
			s.h.ExecuteShortcut("pane.zoom")
		})
		addCmd("cmd-close-pane", tx.PaletteCmdClosePane(), s.h.ShortcutDisplayFor("pane.close"), func() {
			s.h.ExecuteShortcut("pane.close")
		})
	}
}

func (s *Controller) collectQuickPaletteTerminals(pc paletteBuildCtx) []PaletteEntry {
	tx, ql := pc.tx, pc.ql
	archived := s.h.IndexArchivedSessions()
	var terminals []PaletteEntry
	for _, te := range pc.ws.Terminals {
		cwd := pathfmt.ShortenHome(te.LiveCwd)
		projName := ""
		if te.ProjectID != "" {
			if proj, ok := s.h.FindProject(te.ProjectID); ok {
				projName = kit.ProjectDisplayName(tx, proj)
			}
		}
		if te.AgentSessionID != "" {
			if sess, ok := s.h.FindSession(te.AgentSessionID); ok {
				if sess.SettledAt != nil || sess.ArchivedAt != nil {
					continue
				}
				sessTitle := strings.TrimSpace(sess.Title)
				if sessTitle == "" {
					sessTitle = tx.AgentUntitledSession()
				} else {
					sessTitle = cleanAgentLabel(sessTitle)
				}
				if projName != "" {
					projName += " / " + sessTitle
				} else {
					projName = sessTitle
				}
			} else if slices.ContainsFunc(archived, func(sess agentproto.Session) bool {
				return sess.ID == te.AgentSessionID
			}) {
				continue
			}
		}
		if ql != "" && !strings.Contains(strings.ToLower(te.Title), ql) && !strings.Contains(strings.ToLower(cwd), ql) && !strings.Contains(strings.ToLower(projName), ql) {
			continue
		}
		badge := cwd
		if te.Exited {
			badge = tx.TerminalExitedBadge()
		} else if pathfmt.TitleShowsCwd(te.Title, te.LiveCwd) {
			badge = ""
		}
		entryCopy := te
		terminals = append(terminals, PaletteEntry{
			Key:         "term-" + te.BlockID,
			Kind:        PaletteEntryTerminal,
			Title:       te.Title,
			projectName: projName,
			badge:       badge,
			tooltip:     cwd,
			active:      te.Active,
			Run: func() {
				s.h.FocusTerminalBlock(entryCopy)
			},
		})
	}
	return terminals
}

func (s *Controller) collectQuickPaletteSessions(c *ui.Context, pc paletteBuildCtx) []PaletteEntry {
	tx, activeSess, hasActiveSess, q, ql := pc.tx, pc.activeSess, pc.hasActiveSess, pc.q, pc.ql
	scope, openedBy := s.h.SessionSearchScope(), s.h.SessionSearchOpenedBy()
	// The sidebar's cached buckets: rebuilding them per keystroke regrouped
	// every session the client knows. Recents and Older together are the
	// recent shelf in its own order.
	working, pinned, recents, scheduled, older, settled, _ := s.Buckets(c.Now())
	// Candidates point into the source lists: a session is a large record,
	// and a keystroke can scan every session the client knows.
	type candidate struct {
		sess   *agentproto.Session
		hit    agentproto.SessionSearchHit
		hasHit bool
		score  float64
	}
	ordered := make([]candidate, 0, len(working)+len(pinned)+len(recents)+len(older)+len(scheduled)+len(settled))
	seen := make(map[string]bool, cap(ordered))
	appendSession := func(sess *agentproto.Session) {
		if sess.ID == "" || sess.IsHiddenChild() || seen[sess.ID] {
			return
		}
		if !agentproto.SessionInSearchScope(*sess, scope) || ql != "" && !agentproto.WasOpenedBy(sess, openedBy) {
			return
		}
		if s.h.IsRemoteHostConfirmedOffline(kit.AgentSessionServerID(*sess)) {
			return
		}
		idMatch := ql != "" && (strings.Contains(strings.ToLower(sess.ID), ql) ||
			strings.Contains(strings.ToLower(sess.ActiveNativeThreadID()), ql))
		if s.h.IsUntouchedEmptySession(*sess) && !idMatch {
			return
		}
		hit, hasHit := s.h.SessionSearchHit(q, sess.ID)
		if !hasHit && ql != "" {
			proj, hasProj := s.h.FindProject(sess.ProjectID)
			if !hasProj || !s.h.SessionMatchesQuery(*sess, proj, ql) {
				return
			}
		}
		seen[sess.ID] = true
		ordered = append(ordered, candidate{sess: sess, hit: hit, hasHit: hasHit})
	}
	appendAll := func(list []agentproto.Session) {
		for i := range list {
			appendSession(&list[i])
		}
	}
	for _, bucket := range [][]agentproto.Session{working, pinned, recents, older, scheduled, settled} {
		appendAll(bucket)
	}
	// Ensure sessions hidden behind an active sidebar project filter stay
	// reachable in Cmd+K, and with words to look for the helpers too.
	appendSearched := func(archived bool) {
		for sess := range s.h.SearchedSessions(archived) {
			if ql != "" || agentproto.InUserList(sess) {
				appendSession(sess)
			}
		}
	}
	appendSearched(false)
	if scope == agentproto.SessionSearchScopeAll {
		appendSearched(true)
	}
	// Archived hits can be absent from the client index; the search RPC carries
	// the sessions needed to open them.
	appendAll(s.h.SessionSearchSessions(q))
	if ql != "" {
		for i := range ordered {
			ordered[i].score = 0.5
			if ordered[i].hasHit {
				ordered[i].score = ordered[i].hit.Score
			}
		}
		slices.SortStableFunc(ordered, func(x, y candidate) int {
			return cmp.Or(agentproto.CompareInList(x.sess, y.sess), cmp.Compare(y.score, x.score),
				cmp.Compare(max(y.sess.UpdatedAt, y.sess.CreatedAt), max(x.sess.UpdatedAt, x.sess.CreatedAt)))
		})
	}

	sessions := make([]PaletteEntry, 0, len(ordered))
	for _, cand := range ordered {
		sess, hit, hasHit := *cand.sess, cand.hit, cand.hasHit
		proj, hasProj := s.h.FindProject(sess.ProjectID)
		projectName := ""
		if hasProj {
			projectName = kit.ProjectDisplayName(tx, proj)
		}
		title := citation.PromptDisplayText(sess.Title)
		if title == "" {
			title = tx.AgentUntitledSession()
		}
		badge := ""
		activeWork := kit.SessionHasActiveWork(sess)
		if activeWork {
			startMs := max(sess.UpdatedAt, sess.CreatedAt)
			if sess.TurnStartedAt != nil && *sess.TurnStartedAt > 0 {
				startMs = *sess.TurnStartedAt
			}
			if startMs > 0 {
				badge = kit.FormatSidebarDuration(tx, max(0, c.Now().Sub(time.UnixMilli(startMs))))
			}
		} else {
			badge = kit.FormatRelativeAge(tx, c.Now(), max(sess.UpdatedAt, sess.CreatedAt))
		}
		subtitle, tag := "", ""
		if hasHit {
			subtitle = hit.Subtitle
			if hit.Source == "semantic" {
				tag = tx.SidebarSearchSemanticTag()
			}
		}
		sessID := sess.ID
		sessCopy := sess
		sessions = append(sessions, PaletteEntry{
			Key:           "sess-" + sess.ID,
			Kind:          PaletteEntrySession,
			Title:         title,
			sess:          &sessCopy,
			subtitle:      subtitle,
			owner:         s.h.SessionOwnerName(tx, sess),
			projectName:   projectName,
			sessionCopyID: s.h.SessionCopyID(sess),
			tag:           tag,
			badge:         badge,
			accent:        activeWork,
			active:        hasActiveSess && sess.ID == activeSess.ID,
			running:       activeWork,
			danger:        sess.Status == "error" && sess.HasUnread,
			Run: func() {
				s.h.OpenSessionFromSearch(sessID)
			},
		})
	}
	return sessions
}

// PaletteTask is a task that the quick palette found.
type PaletteTask struct {
	ID, Name, Title string
	// Standing is its stage, or how it ended.
	Standing string
}

// paletteTaskLimit keeps a common word from filling the palette with tasks.
const paletteTaskLimit = 20

func (s *Controller) collectQuickPaletteTasks(pc paletteBuildCtx) []PaletteEntry {
	if pc.q == "" {
		return nil
	}
	var out []PaletteEntry
	for _, t := range s.h.PaletteTasks(pc.q, paletteTaskLimit) {
		out = append(out, PaletteEntry{
			Key: "task-" + t.ID, Kind: PaletteEntryTask, Title: t.Title, tag: t.Name, badge: t.Standing,
			Run: func() { s.h.OpenTask(t.ID) },
		})
	}
	return out
}

func (s *Controller) collectQuickPaletteProjects(pc paletteBuildCtx) []PaletteEntry {
	tx, activeBlkID, hasActiveSess, q, ql := pc.tx, pc.activeBlkID, pc.hasActiveSess, pc.q, pc.ql
	var projects []PaletteEntry
	for _, proj := range s.h.FilteredProjects(q) {
		if !s.h.IsDesktopPlatform() && proj.IsCreation() {
			continue
		}
		projID := proj.ID
		sub := pathfmt.ShortenHome(proj.RootPath)
		if sub == "" {
			sub = kit.RemotePathBase(proj.RootPath)
		}
		projTitle := kit.ProjectDisplayName(tx, proj)
		// A project on another device is tagged with that device's name;
		// one on this device needs no tag.
		tag := ""
		if projSID, _ := kit.SplitServerEntityID(proj.ID); projSID != kit.LocalServerID {
			tag = kit.DisplayHostLabel(s.h.ServerLabel(projSID))
		}
		shownSub := ""
		if ql != "" && !strings.Contains(strings.ToLower(projTitle), ql) {
			shownSub = sub
		}
		blkID := activeBlkID
		inDraft := blkID != "" && !hasActiveSess
		projects = append(projects, PaletteEntry{
			Key:      "proj-" + proj.ID,
			Kind:     PaletteEntryProject,
			Title:    projTitle,
			subtitle: shownSub,
			tag:      tag,
			tooltip:  sub,
			active:   proj.ID == s.search.SelectedProjectID,
			Run: func() {
				if inDraft {
					s.h.SelectProjectForPane(blkID, projID)
					return
				}
				s.h.SetRememberedNewSessionProjectID(projID)
				s.h.CreateSession(projID, "")
			},
		})
	}
	addLabel := tx.AgentAddProject()
	if ql == "" || strings.Contains(strings.ToLower(addLabel), ql) {
		blkID := activeBlkID
		projects = append(projects, PaletteEntry{
			Key:   "proj-add",
			Kind:  PaletteEntryProject,
			Title: addLabel,
			Run: func() {
				s.h.OpenProjectPicker(blkID)
			},
		})
	}
	return projects
}
