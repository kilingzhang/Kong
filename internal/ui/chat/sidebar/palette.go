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

func (ctl *Controller) OpenQuickPalette(preferCommands bool) {
	ctl.h.SessionSearchWarmUp()
	ctl.palette.PaletteOpen = true
	ctl.palette.PalettePreferCommands = preferCommands
	ctl.palette.PaletteHighlight = 0
	ctl.palette.PaletteQuery = ""
	ctl.palette.PalettePendingFocus = true
	ctl.palette.found.valid = false
}

func (ctl *Controller) ToggleQuickPalette(preferCommands bool) {
	if ctl.palette.PaletteOpen && ctl.palette.PalettePreferCommands == preferCommands {
		ctl.CloseQuickPalette()
		return
	}
	ctl.OpenQuickPalette(preferCommands)
}

func (ctl *Controller) CloseQuickPalette() {
	ctl.palette.PaletteOpen = false
	ctl.palette.PalettePendingFocus = false
	ctl.palette.PaletteQuery = ""
	if strings.TrimSpace(*ctl.searchQuery) == "" {
		ctl.h.SessionSearchQueryChanged("", false)
	}
}

// QuickPaletteEntries returns flat palette entries for query across current workspace state.
func (ctl *Controller) QuickPaletteEntries(tx locales.Messages, query string) []PaletteEntry {
	_, flat := ctl.buildQuickPaletteSections(tx, query)
	return flat
}

type paletteBuildCtx struct {
	tx            locales.Messages
	ws            PaletteWorkspaceState
	activeBlkID   string
	activeSess    agentproto.Session
	q             string
	ql            string
	hasActiveSess bool
	cmdOnly       bool
}

func (ctl *Controller) buildQuickPaletteSections(tx locales.Messages, query string) ([]PaletteSection, []PaletteEntry) {
	ws, raw := ctl.h.PaletteWorkspaceState(), strings.TrimSpace(query)
	cmdOnly := strings.HasPrefix(raw, ">")
	q := raw
	if cmdOnly {
		q = strings.TrimSpace(strings.TrimPrefix(raw, ">"))
	}
	pc := paletteBuildCtx{
		tx: tx, ws: ws, activeBlkID: ws.ActiveBlockID, activeSess: ws.ActiveSession,
		q: q, ql: strings.ToLower(q), hasActiveSess: ws.HasActiveSession, cmdOnly: cmdOnly,
	}
	cmds := ctl.collectQuickPaletteCommands(pc)
	var terminals, sessions, tasks, projects []PaletteEntry
	if !cmdOnly {
		terminals = ctl.collectQuickPaletteTerminals(pc)
		sessions = ctl.collectQuickPaletteSessions(pc)
		tasks = ctl.collectQuickPaletteTasks(pc)
		projects = ctl.collectQuickPaletteProjects(pc)
	}
	commands := PaletteSection{key: "commands", title: tx.PaletteSectionCommands(), entries: cmds}
	all := []PaletteSection{
		{key: "terminals", title: tx.PaletteSectionTerminals(), entries: terminals},
		{key: "sessions", title: tx.PaletteSectionSessions(), entries: sessions},
		{key: "tasks", title: tx.IssuesTitle(), entries: tasks},
		{key: "projects", title: tx.PaletteSectionProjects(), entries: projects},
	}
	if ctl.palette.PalettePreferCommands {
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

func (ctl *Controller) collectQuickPaletteCommands(pc paletteBuildCtx) []PaletteEntry {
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

	desktopPalette := ctl.h.IsDesktopPlatform() && !ctl.h.PhoneWorkspace()
	// Real multi-pane splits exist on desktop and tablet; the phone shows one
	// pane at a time, so its palette leaves these commands out.
	panePalette := !ctl.h.PhoneWorkspace()
	addCmd("cmd-new-chat", tx.PaletteCmdNewChat(), ctl.h.ShortcutDisplayFor("session.new"), func() {
		ctl.h.TriggerShortcutNewSession()
	})
	if ctl.h.IsDesktopPlatform() {
		addCmd("cmd-open-folder-workbench", tx.WorkbenchOpenFolder(), "", func() {
			ctl.h.OpenFolderForWorkbench(kit.LocalServerID)
		})
	}
	if desktopPalette {
		addCmd("cmd-new-terminal", tx.PaletteCmdNewTerminal(), ctl.h.ShortcutDisplayFor("client.tab.new"), func() {
			ctl.h.OpenTerminal("tab", "")
		})
	}
	if panePalette {
		addCmd("cmd-split-term-right", tx.PaletteCmdSplitTerminalRight(), "", func() {
			ctl.h.OpenTerminal("split", "horizontal")
		})
		addCmd("cmd-split-term-down", tx.PaletteCmdSplitTerminalDown(), "", func() {
			ctl.h.OpenTerminal("split", "vertical")
		})
		addCmd("cmd-new-floating-term", tx.PaletteCmdNewFloatingTerminal(), ctl.h.ShortcutDisplayFor("pane.new_floating"), func() {
			ctl.h.OpenTerminal("float", "")
		})
	}
	addCmd("cmd-open-explorer", tx.PaletteCmdNewExplorer(), "", func() {
		ctl.h.OpenExplorerPath("")
	})
	if ctl.h.IsDesktopPlatform() && kit.PreviewDemoRoot() != "" {
		addCmd("cmd-preview-gallery", tx.PaletteCmdPreviewGallery(), "", func() {
			ctl.h.OpenExplorerPath(kit.PreviewDemoRoot())
		})
	}
	if ws.ActiveTermBlkID != "" {
		bid := ws.ActiveTermBlkID
		tid := ws.ActiveTerminalID
		addCmd("cmd-term-find", tx.PaletteCmdTerminalFind(), ctl.h.ShortcutDisplayFor("client.find.open"), func() {
			ctl.h.TerminalFind(bid)
		})
		addCmd("cmd-term-clear", tx.PaletteCmdTerminalClear(), "", func() {
			ctl.h.TerminalClear(bid, tid)
		})
		addCmd("cmd-term-restart", tx.PaletteCmdTerminalRestart(), "", func() {
			ctl.h.TerminalRestart(bid)
		})
	}
	addCmd("cmd-open-usage", tx.PaletteCmdOpenUsage(), ctl.h.ShortcutDisplayFor("client.usage.open"), func() {
		ctl.h.OpenUsageModal()
	})
	addCmd("cmd-open-scheduled-tasks", tx.PaletteCmdScheduledTasks(), "", func() {
		ctl.h.OpenScheduledTasks()
	})
	if ctl.h.CreationModeEnabled() {
		addCmd("cmd-creation-open", tx.ShortcutActionClientCreationOpen(), ctl.h.ShortcutDisplayFor("client.creation.open"), func() {
			ctl.h.OpenCreationSession(false)
		})
		addCmd("cmd-creation-workshop", tx.ShortcutActionClientCreationWorkshop(), ctl.h.ShortcutDisplayFor("client.creation.workshop"), func() {
			ctl.h.OpenCreationWorkshop()
		})
	}
	if hasActiveSess {
		sessID := activeSess.ID
		if !activeSess.HasActiveWork() {
			if activeSess.HasUnread {
				addCmd("cmd-mark-read", tx.PaletteCmdMarkSessionRead(), "", func() {
					ctl.h.SetSessionUnread(sessID, false)
				})
			} else {
				addCmd("cmd-mark-unread", tx.PaletteCmdMarkSessionUnread(), "", func() {
					ctl.h.SetSessionUnread(sessID, true)
				})
			}
		}
		settleShortcut := ctl.h.ShortcutDisplayFor("session.settle")
		if activeSess.SettledAt != nil {
			addCmd("cmd-reopen", tx.PaletteCmdReopenSession(), settleShortcut, func() {
				ctl.h.SetSessionSettled(sessID, false)
			})
		} else if !activeSess.HasActiveWork() {
			addCmd("cmd-settle", tx.PaletteCmdSettleSession(), settleShortcut, func() {
				ctl.h.SetSessionSettled(sessID, true)
			})
		}
	}
	addCmd("cmd-tasks", tx.IssuesShow(), ctl.h.ShortcutDisplayFor("client.tasks.show"), func() { ctl.h.ExecuteShortcut("client.tasks.show") })
	addCmd("cmd-bot-apps", tx.BotsApps(), ctl.h.ShortcutDisplayFor("bots.apps"), ctl.h.OpenBotApps)
	if !ctl.h.UsesPhoneSessionRoot() {
		addCmd("cmd-toggle-sidebar", tx.PaletteCmdToggleSidebar(), ctl.h.ShortcutDisplayFor("client.sidebar.toggle"), func() {
			ctl.h.ToggleSidebar()
		})
		addCmd("cmd-toggle-sections", tx.PaletteCmdToggleSections(), ctl.h.ShortcutDisplayFor("client.sections.toggle"), func() {
			ctl.h.ExecuteShortcut("client.sections.toggle")
		})
		addCmd("cmd-decision-deck", tx.PaletteCmdDecisionDeck(), ctl.h.ShortcutDisplayFor("session.decision_deck"), func() {
			ctl.OpenDecisionDeck()
		})
		addCmd("cmd-next-attention", tx.PaletteCmdNextAttention(), ctl.h.ShortcutDisplayFor("session.next_attention"), func() {
			ctl.h.ExecuteShortcut("session.next_attention")
		})
		groupTitle := tx.SidebarGroupByProject()
		if ctl.shelves.Triage.GroupMode == SidebarGroupByProject {
			groupTitle = tx.SidebarGroupByStatus()
		}
		addCmd("cmd-toggle-group-mode", groupTitle, "", func() {
			ctl.toggleDesktopGroupMode()
		})
		densityTitle := tx.SidebarRowsCompact()
		if ctl.isCompactRows() {
			densityTitle = tx.SidebarRowsComfortable()
		}
		addCmd("cmd-toggle-compact-rows", densityTitle, "", func() {
			ctl.toggleCompactRows()
		})
		hideIdleTitle := tx.SidebarPulseOnly()
		if ctl.isHideIdle() {
			hideIdleTitle = tx.SidebarShowAllSessions()
		}
		addCmd("cmd-toggle-hide-idle", hideIdleTitle, "", func() {
			ctl.toggleHideIdle()
		})
		_, _, recents, _, _, _, _ := ctl.FamilyBuckets(ui.Current().Now())
		if ids := ctl.recentsSettleableIDs(recents); len(ids) > 0 {
			addCmd("cmd-settle-read", tx.PaletteCmdSettleRead(), "", func() {
				ctl.RequestBatchSettleRead(ids)
			})
		}
	}
	ctl.appendPaletteActiveBlockCommands(pc, addCmd, panePalette)
	ctl.appendPaletteAppAndLayoutCommands(pc, addCmd, panePalette)
	return cmds
}

func (ctl *Controller) appendPaletteAppAndLayoutCommands(
	pc paletteBuildCtx, addCmd func(string, string, string, func()), panePalette bool,
) {
	tx, dark := pc.tx, kit.IsDark()
	addCmd("cmd-appearance", tx.PaletteCmdToggleAppearance(), "", func() {
		if dark {
			ctl.h.SetPreferencesScheme(1)
		} else {
			ctl.h.SetPreferencesScheme(2)
		}
		ctl.h.PreferencesChanged()
	})
	if ctl.h.IsDesktopPlatform() {
		if ctl.h.Material() == 1 {
			addCmd("cmd-material", tx.PaletteCmdSwitchMaterialGlass(), "", func() {
				ctl.h.SetMaterial(0)
				ctl.h.PreferencesChanged()
			})
		} else {
			addCmd("cmd-material", tx.PaletteCmdSwitchMaterialClassic(), "", func() {
				ctl.h.SetMaterial(1)
				ctl.h.PreferencesChanged()
			})
		}
	}
	addCmd("cmd-settings", tx.PaletteCmdOpenSettings(), ctl.h.ShortcutDisplayFor("client.settings"), func() {
		ctl.h.OpenSettings()
	})
	addCmd("cmd-send-feedback", tx.SidebarSendFeedback(), "", func() {
		_, hasCrash := ctl.h.FeedbackState()
		ctl.h.OpenFeedbackDialog(hasCrash)
	})
	addCmd("cmd-typography", tx.PaletteCmdCustomizeTypography(), "", func() {
		ctl.h.OpenAppearanceTypographySettings()
	})
	addCmd("cmd-font-increase", tx.PaletteCmdIncreaseFont(), ctl.h.ShortcutDisplayFor("client.font.increase"), func() {
		ctl.h.ExecuteShortcut("client.font.increase")
	})
	addCmd("cmd-font-decrease", tx.PaletteCmdDecreaseFont(), ctl.h.ShortcutDisplayFor("client.font.decrease"), func() {
		ctl.h.ExecuteShortcut("client.font.decrease")
	})
	addCmd("cmd-font-reset", tx.PaletteCmdResetFont(), ctl.h.ShortcutDisplayFor("client.font.reset"), func() {
		ctl.h.ExecuteShortcut("client.font.reset")
	})
	if panePalette {
		addCmd("cmd-width-wider", tx.PaletteCmdWidenContent(), "", func() {
			ctl.h.StepContentWidth(40)
		})
		addCmd("cmd-width-narrower", tx.PaletteCmdNarrowContent(), "", func() {
			ctl.h.StepContentWidth(-40)
		})
	}
	addCmd("cmd-welcome-guide", tx.PaletteCmdWelcomeGuide(), "", func() {
		ctl.h.ReopenOnboarding()
	})
	addCmd("cmd-screensaver", tx.PaletteCmdScreensaver(), ctl.h.ShortcutDisplayFor("client.screensaver"), func() {
		ctl.h.StartScreensaver()
	})
}

func (ctl *Controller) appendPaletteActiveBlockCommands(
	pc paletteBuildCtx, addCmd func(string, string, string, func()), panePalette bool,
) {
	tx, activeBlkID, chat := pc.tx, pc.activeBlkID, pc.ws.ActiveChat
	if activeBlkID == "" {
		return
	}
	blkID := activeBlkID
	addCmd("cmd-toggle-terminal", tx.PaletteCmdToggleTerminal(), ctl.h.ShortcutDisplayFor("pane.toggle_terminal"), func() {
		ctl.h.ToggleWorkspaceTerminalSplit(blkID)
	})
	addCmd("cmd-toggle-changes", tx.WorkspaceToggleChangesTooltip(), ctl.h.ShortcutDisplayFor("pane.toggle_changes"), func() {
		ctl.h.ToggleWorkspaceRightPanel(blkID)
	})
	if chat != nil {
		chatID := chat.BlockID
		desktopTitle := tx.PaletteCmdRemoteDesktop()
		if lbl := strings.TrimSpace(chat.RemoteDesktopHost); lbl != "" {
			desktopTitle = tx.PaletteCmdRemoteDesktopHost(kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), lbl))
		}
		addCmd("cmd-remote-desktop", desktopTitle, "", func() {
			ctl.h.OpenRemoteDesktop(chatID)
		})
		if chat.HasProjectRoot {
			addCmd("cmd-switch-branch", tx.PaletteCmdSwitchBranch(), "", func() {
				ctl.h.OpenWorkspaceBranchPopover(chatID)
			})
			addCmd("cmd-git-commit-push", tx.PaletteCmdGitCommitPush(), "", func() {
				ctl.h.OpenWorkspaceGitAction(chatID, "commit_push")
			})
		}
		if chat.SessionID != "" {
			if chat.CanStartSideChat {
				addCmd("cmd-new-sidechat", tx.PaletteCmdNewSideChat(), "", func() {
					ctl.h.StartSideChat(chatID)
				})
			}
		}
	}
	if panePalette {
		addCmd("cmd-split-right", tx.PaletteCmdSplitRight(), ctl.h.ShortcutDisplayFor("pane.split.right"), func() {
			ctl.h.SplitFocusedBlock(blkID, "horizontal")
		})
		addCmd("cmd-split-down", tx.PaletteCmdSplitDown(), ctl.h.ShortcutDisplayFor("pane.split.down"), func() {
			ctl.h.SplitFocusedBlock(blkID, "vertical")
		})
		addCmd("cmd-float-pane", tx.PaletteCmdFloatPane(), ctl.h.ShortcutDisplayFor("pane.float"), func() {
			ctl.h.ExecuteShortcut("pane.float")
		})
		addCmd("cmd-swap-pane", tx.PaletteCmdSwapPane(), "", func() {
			ctl.h.SwapWithNextBlock(blkID)
		})
		addCmd("cmd-zoom-pane", tx.PaletteCmdZoomPane(), ctl.h.ShortcutDisplayFor("pane.zoom"), func() {
			ctl.h.ExecuteShortcut("pane.zoom")
		})
		addCmd("cmd-close-pane", tx.PaletteCmdClosePane(), ctl.h.ShortcutDisplayFor("pane.close"), func() {
			ctl.h.ExecuteShortcut("pane.close")
		})
	}
}

func (ctl *Controller) collectQuickPaletteTerminals(pc paletteBuildCtx) []PaletteEntry {
	tx, ql := pc.tx, pc.ql
	archived := ctl.h.IndexArchivedSessions()
	var terminals []PaletteEntry
	for _, te := range pc.ws.Terminals {
		cwd := pathfmt.ShortenHome(te.LiveCwd)
		projName := ""
		if te.ProjectID != "" {
			if proj, ok := ctl.h.FindProject(te.ProjectID); ok {
				projName = kit.ProjectDisplayName(tx, proj)
			}
		}
		if te.AgentSessionID != "" {
			if sess, ok := ctl.h.FindSession(te.AgentSessionID); ok {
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
				ctl.h.FocusTerminalBlock(entryCopy)
			},
		})
	}
	return terminals
}

func (ctl *Controller) collectQuickPaletteSessions(pc paletteBuildCtx) []PaletteEntry {
	tx, activeSess, hasActiveSess, q, ql := pc.tx, pc.activeSess, pc.hasActiveSess, pc.q, pc.ql
	scope, openedBy, now := ctl.h.SessionSearchScope(), ctl.h.SessionSearchOpenedBy(), ui.Current().Now()
	// The sidebar's cached buckets: rebuilding them per keystroke regrouped
	// every session the client knows. Recents and Older together are the
	// recent shelf in its own order.
	working, pinned, recents, scheduled, older, settled, _ := ctl.Buckets(now)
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
		if ctl.h.IsRemoteHostConfirmedOffline(kit.AgentSessionServerID(*sess)) {
			return
		}
		idMatch := ql != "" && (strings.Contains(strings.ToLower(sess.ID), ql) ||
			strings.Contains(strings.ToLower(sess.ActiveNativeThreadID()), ql))
		if ctl.h.IsUntouchedEmptySession(*sess) && !idMatch {
			return
		}
		hit, hasHit := ctl.h.SessionSearchHit(q, sess.ID)
		if !hasHit && ql != "" {
			proj, hasProj := ctl.h.FindProject(sess.ProjectID)
			if !hasProj || !ctl.h.SessionMatchesQuery(*sess, proj, ql) {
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
		for sess := range ctl.h.SearchedSessions(archived) {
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
	appendAll(ctl.h.SessionSearchSessions(q))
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
		proj, hasProj := ctl.h.FindProject(sess.ProjectID)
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
				badge = kit.FormatSidebarDuration(tx, max(0, now.Sub(time.UnixMilli(startMs))))
			}
		} else {
			badge = kit.FormatRelativeAge(tx, now, max(sess.UpdatedAt, sess.CreatedAt))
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
			owner:         ctl.h.SessionOwnerName(tx, sess),
			projectName:   projectName,
			sessionCopyID: ctl.h.SessionCopyID(sess),
			tag:           tag,
			badge:         badge,
			accent:        activeWork,
			active:        hasActiveSess && sess.ID == activeSess.ID,
			running:       activeWork,
			danger:        sess.Status == "error" && sess.HasUnread,
			Run: func() {
				ctl.h.OpenSessionFromSearch(sessID)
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

func (ctl *Controller) collectQuickPaletteTasks(pc paletteBuildCtx) []PaletteEntry {
	if pc.q == "" {
		return nil
	}
	var out []PaletteEntry
	for _, t := range ctl.h.PaletteTasks(pc.q, paletteTaskLimit) {
		out = append(out, PaletteEntry{
			Key: "task-" + t.ID, Kind: PaletteEntryTask, Title: t.Title, tag: t.Name, badge: t.Standing,
			Run: func() { ctl.h.OpenTask(t.ID) },
		})
	}
	return out
}

// paletteAddProject is the entry that opens a folder as a project.
const paletteAddProject = "proj-add"

func (ctl *Controller) collectQuickPaletteProjects(pc paletteBuildCtx) []PaletteEntry {
	tx, activeBlkID, hasActiveSess, q, ql := pc.tx, pc.activeBlkID, pc.hasActiveSess, pc.q, pc.ql
	var projects []PaletteEntry
	for _, proj := range ctl.h.FilteredProjects(q) {
		if !ctl.h.IsDesktopPlatform() && proj.IsCreation() {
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
			tag = kit.DisplayHostLabel(ctl.h.ServerLabel(projSID))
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
			active:   proj.ID == ctl.search.SelectedProjectID,
			Run: func() {
				if inDraft {
					ctl.h.SelectProjectForPane(blkID, projID)
					return
				}
				ctl.h.SetRememberedNewSessionProjectID(projID)
				ctl.h.CreateSession(projID, "")
			},
		})
	}
	addLabel := tx.AgentAddProject()
	if ql == "" || strings.Contains(strings.ToLower(addLabel), ql) {
		blkID := activeBlkID
		projects = append(projects, PaletteEntry{
			Key:   paletteAddProject,
			Kind:  PaletteEntryProject,
			Title: addLabel,
			Run: func() {
				ctl.h.OpenProjectPicker(blkID)
			},
		})
	}
	return projects
}
