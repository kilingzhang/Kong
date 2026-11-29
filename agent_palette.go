package main

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	settingsui "kong/internal/ui/settings"
	"kong/locales"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"kong/internal/pathfmt"
)

type paletteEntryKind int

const (
	paletteEntryCommand paletteEntryKind = iota
	paletteEntrySession
	paletteEntryProject
	paletteEntryTerminal
)

type paletteEntry struct {
	key           string
	kind          paletteEntryKind
	title         string
	subtitle      string
	projectName   string
	sessionCopyID string
	tag           string
	tooltip       string
	badge         string
	accent        bool
	active        bool
	running       bool
	danger        bool
	run           func()
}

type paletteSection struct {
	key     string
	title   string
	entries []paletteEntry
}

type quickPaletteCacheState struct {
	valid          bool
	query          string
	preferCommands bool
	dark           bool
	locale         string
	indexRev       uint64
	sessionCount   int
	projectCount   int
	windowCount    int
	blockCount     int
	activeBlkID    string
	activeSessID   string
	ageMinute      int64
	sections       []paletteSection
	flat           []paletteEntry
}

func (a *app) openQuickPalette(preferCommands bool) {
	a.agent.paletteNav.paletteOpen = true
	a.agent.paletteNav.palettePreferCommands = preferCommands
	a.agent.paletteNav.paletteHighlight = 0
	a.agent.paletteNav.paletteQuery = ""
	a.agent.paletteNav.paletteCache.valid = false
	a.agent.paletteNav.palettePendingFocus = true
	a.agent.paletteNav.paletteShown = ""
	a.agent.paletteNav.paletteShownQuery = ""
	a.agent.paletteNav.paletteScroll = ui.ScrollState{}
	a.agent.paletteNav.paletteCache.valid = false
}

func (a *app) toggleQuickPalette(preferCommands bool) {
	if a.agent.paletteNav.paletteOpen && a.agent.paletteNav.palettePreferCommands == preferCommands {
		a.closeQuickPalette()
		return
	}
	a.openQuickPalette(preferCommands)
}

func (a *app) closeQuickPalette() {
	a.agent.paletteNav.paletteOpen = false
	a.agent.paletteNav.palettePendingFocus = false
	a.agent.paletteNav.paletteQuery = ""
}

type paletteBuildCtx struct {
	t             *ui.Theme
	tx            locales.Messages
	wl            *workspaceLayout
	activeBlkID   string
	activeSess    agentproto.Session
	q             string
	ql            string
	hasActiveSess bool
	cmdOnly       bool
}

func (a *app) buildQuickPaletteSections(c *ui.Context, t *ui.Theme, tx locales.Messages, query string) ([]paletteSection, []paletteEntry) {
	wl := a.ensureLayout()
	activeBlkID := ""
	var activeSess agentproto.Session
	hasActiveSess := false
	if win := wl.activeWindow(); win != nil {
		activeBlkID = win.FocusedBlockID
		if blk := wl.Blocks[activeBlkID]; blk != nil {
			if blk.Kind == blockKindAgentChat && blk.SessionID != "" {
				activeSess, hasActiveSess = a.agentFindSession(blk.SessionID)
			} else if blk.AgentSessionID != "" {
				activeSess, hasActiveSess = a.agentFindSession(blk.AgentSessionID)
			} else if chatBlk := a.primaryChatBlockInWindow(win); chatBlk != nil && chatBlk.SessionID != "" {
				activeSess, hasActiveSess = a.agentFindSession(chatBlk.SessionID)
			}
		}
	}
	raw := strings.TrimSpace(query)
	cmdOnly := strings.HasPrefix(raw, ">")
	q := raw
	if cmdOnly {
		q = strings.TrimSpace(strings.TrimPrefix(raw, ">"))
	}
	pc := paletteBuildCtx{
		t: t, tx: tx, wl: wl, activeBlkID: activeBlkID, activeSess: activeSess,
		q: q, ql: strings.ToLower(q), hasActiveSess: hasActiveSess, cmdOnly: cmdOnly,
	}
	cmds := a.collectQuickPaletteCommands(c, pc)
	var terminals, sessions, projects []paletteEntry
	if !cmdOnly {
		terminals = a.collectQuickPaletteTerminals(pc)
		sessions = a.collectQuickPaletteSessions(c, pc)
		projects = a.collectQuickPaletteProjects(pc)
	}
	var sections []paletteSection
	if cmdOnly {
		if len(cmds) > 0 {
			sections = append(sections, paletteSection{key: "commands", title: tx.PaletteSectionCommands(), entries: cmds})
		}
	} else if a.agent.paletteNav.palettePreferCommands {
		if len(cmds) > 0 {
			sections = append(sections, paletteSection{key: "commands", title: tx.PaletteSectionCommands(), entries: cmds})
		}
		if len(terminals) > 0 {
			sections = append(sections, paletteSection{key: "terminals", title: tx.PaletteSectionTerminals(), entries: terminals})
		}
		if len(sessions) > 0 {
			sections = append(sections, paletteSection{key: "sessions", title: tx.PaletteSectionSessions(), entries: sessions})
		}
		if len(projects) > 0 {
			sections = append(sections, paletteSection{key: "projects", title: tx.PaletteSectionProjects(), entries: projects})
		}
	} else {
		if len(terminals) > 0 {
			sections = append(sections, paletteSection{key: "terminals", title: tx.PaletteSectionTerminals(), entries: terminals})
		}
		if len(sessions) > 0 {
			sections = append(sections, paletteSection{key: "sessions", title: tx.PaletteSectionSessions(), entries: sessions})
		}
		if len(projects) > 0 {
			sections = append(sections, paletteSection{key: "projects", title: tx.PaletteSectionProjects(), entries: projects})
		}
		if len(cmds) > 0 {
			sections = append(sections, paletteSection{key: "commands", title: tx.PaletteSectionCommands(), entries: cmds})
		}
	}

	var flat []paletteEntry
	for _, sec := range sections {
		flat = append(flat, sec.entries...)
	}
	return sections, flat
}

func (a *app) collectQuickPaletteCommands(c *ui.Context, pc paletteBuildCtx) []paletteEntry {
	t, tx := pc.t, pc.tx
	activeSess, hasActiveSess, ql := pc.activeSess, pc.hasActiveSess, pc.ql
	var cmds []paletteEntry
	addCmd := func(key, title, badge string, fn func()) {
		if ql != "" && !strings.Contains(strings.ToLower(title), ql) && !strings.Contains(strings.ToLower(badge), ql) {
			return
		}
		cmds = append(cmds, paletteEntry{
			key:   key,
			kind:  paletteEntryCommand,
			title: title,
			badge: badge,
			run:   fn,
		})
	}

	desktopPalette := a.isDesktopPlatform() && !a.compactNavA.phoneWorkspace
	addCmd("cmd-new-chat", tx.PaletteCmdNewChat(), a.shortcutDisplayFor("session.new"), func() {
		a.triggerShortcutNewSession()
	})
	if desktopPalette {
		addCmd("cmd-new-terminal", tx.PaletteCmdNewTerminal(), a.shortcutDisplayFor("client.tab.new"), func() {
			a.openNewTerminalInWorkspace("tab", "")
		})
		addCmd("cmd-split-term-right", tx.PaletteCmdSplitTerminalRight(), "", func() {
			a.openNewTerminalInWorkspace("split", "horizontal")
		})
		addCmd("cmd-split-term-down", tx.PaletteCmdSplitTerminalDown(), "", func() {
			a.openNewTerminalInWorkspace("split", "vertical")
		})
		addCmd("cmd-new-floating-term", tx.PaletteCmdNewFloatingTerminal(), a.shortcutDisplayFor("pane.new_floating"), func() {
			a.openNewTerminalInWorkspace("float", "")
		})
	}
	addCmd("cmd-open-explorer", tx.PaletteCmdNewExplorer(), "", func() {
		a.explorer().OpenExplorerInWorkspace("", "")
	})
	if a.isDesktopPlatform() && kit.PreviewDemoRoot() != "" {
		addCmd("cmd-preview-gallery", tx.PaletteCmdPreviewGallery(), "", func() {
			a.explorer().OpenExplorerInWorkspace("", kit.PreviewDemoRoot())
		})
	}
	if activeTermBlk, activeTermView := a.activeTerminalBlock(); activeTermBlk != nil {
		bid := activeTermBlk.ID
		tid := activeTermBlk.TerminalID
		isRemote := activeTermView != nil && activeTermView.chrome.attachedRemote
		addCmd("cmd-term-find", tx.PaletteCmdTerminalFind(), a.shortcutDisplayFor("client.find.open"), func() {
			a.openTerminalFind(bid)
		})
		addCmd("cmd-term-clear", tx.PaletteCmdTerminalClear(), "", func() {
			a.clearTerminalBlock(bid, tid, isRemote)
		})
		addCmd("cmd-term-restart", tx.PaletteCmdTerminalRestart(), "", func() {
			a.restartTerminalBlock(bid)
		})
	}
	addCmd("cmd-open-usage", tx.PaletteCmdOpenUsage(), a.shortcutDisplayFor("client.usage.open"), func() {
		a.usage.OpenModal()
	})
	addCmd("cmd-open-scheduled-tasks", tx.PaletteCmdScheduledTasks(), "", func() {
		a.openScheduledTasksSettings(localServerID, "")
	})
	if a.isDesktopPlatform() && runtime.GOOS == "darwin" {
		addCmd("cmd-creation-open", tx.ShortcutActionClientCreationOpen(), a.shortcutDisplayFor("client.creation.open"), func() {
			a.creation.OpenSession(false)
		})
		addCmd("cmd-creation-workshop", tx.ShortcutActionClientCreationWorkshop(), a.shortcutDisplayFor("client.creation.workshop"), func() {
			a.creation.OpenWorkshop()
		})
	}
	if hasActiveSess {
		sessID := activeSess.ID
		if !activeSess.HasActiveWork() {
			if activeSess.HasUnread {
				addCmd("cmd-mark-read", tx.PaletteCmdMarkSessionRead(), "", func() {
					a.agentSetSessionUnread(sessID, false)
				})
			} else {
				addCmd("cmd-mark-unread", tx.PaletteCmdMarkSessionUnread(), "", func() {
					a.agentSetSessionUnread(sessID, true)
				})
			}
		}
		if activeSess.SettledAt != nil {
			addCmd("cmd-reopen", tx.PaletteCmdReopenSession(), "", func() {
				a.agentSetSessionSettled(sessID, false)
			})
		} else if !activeSess.HasActiveWork() {
			addCmd("cmd-settle", tx.PaletteCmdSettleSession(), "", func() {
				a.agentSetSessionSettled(sessID, true)
			})
		}
	}
	addCmd("cmd-toggle-sidebar", tx.PaletteCmdToggleSidebar(), a.shortcutDisplayFor("client.sidebar.toggle"), func() {
		a.toggleSidebar()
	})
	a.appendPaletteActiveBlockCommands(c, pc, addCmd, desktopPalette)
	isDark := t.Dark
	addCmd("cmd-appearance", tx.PaletteCmdToggleAppearance(), "", func() {
		if isDark {
			a.prefs.Interface.Scheme = 1
		} else {
			a.prefs.Interface.Scheme = 2
		}
		a.preferencesChanged()
	})
	if a.isDesktopPlatform() {
		if a.material == 1 {
			addCmd("cmd-material", tx.PaletteCmdSwitchMaterialGlass(), "", func() {
				a.material = 0
				a.preferencesChanged()
			})
		} else {
			addCmd("cmd-material", tx.PaletteCmdSwitchMaterialClassic(), "", func() {
				a.material = 1
				a.preferencesChanged()
			})
		}
	}
	addCmd("cmd-settings", tx.PaletteCmdOpenSettings(), a.shortcutDisplayFor("client.settings"), func() {
		a.openSettings()
	})
	addCmd("cmd-typography", tx.PaletteCmdCustomizeTypography(), "", func() {
		a.settings.Navigate(settingsui.CategoryIndex("appearance"))
		a.settings.NavigateSubpage("appearance_advanced")
		a.openSettings()
	})
	addCmd("cmd-font-increase", tx.PaletteCmdIncreaseFont(), a.shortcutDisplayFor("client.font.increase"), func() {
		a.executeShortcut("client.font.increase")
	})
	addCmd("cmd-font-decrease", tx.PaletteCmdDecreaseFont(), a.shortcutDisplayFor("client.font.decrease"), func() {
		a.executeShortcut("client.font.decrease")
	})
	addCmd("cmd-font-reset", tx.PaletteCmdResetFont(), a.shortcutDisplayFor("client.font.reset"), func() {
		a.executeShortcut("client.font.reset")
	})
	addCmd("cmd-width-wider", tx.PaletteCmdWidenContent(), "", func() {
		a.stepContentWidth(40)
	})
	addCmd("cmd-width-narrower", tx.PaletteCmdNarrowContent(), "", func() {
		a.stepContentWidth(-40)
	})
	addCmd("cmd-welcome-guide", tx.PaletteCmdWelcomeGuide(), "", func() {
		a.reopenOnboarding()
	})
	addCmd("cmd-screensaver", tx.PaletteCmdScreensaver(), a.shortcutDisplayFor("client.screensaver"), func() {
		a.startScreensaver()
	})

	return cmds
}

func (a *app) appendPaletteActiveBlockCommands(
	c *ui.Context, pc paletteBuildCtx, addCmd func(string, string, string, func()), desktopPalette bool,
) {
	tx, wl, activeBlkID := pc.tx, pc.wl, pc.activeBlkID
	if activeBlkID != "" {
		blkID := activeBlkID
		addCmd("cmd-toggle-terminal", tx.PaletteCmdToggleTerminal(), a.shortcutDisplayFor("pane.toggle_terminal"), func() {
			a.toggleWorkspaceTerminalSplit(blkID)
		})
		addCmd("cmd-toggle-changes", tx.WorkspaceToggleChangesTooltip(), a.shortcutDisplayFor("pane.toggle_changes"), func() {
			a.toggleWorkspaceRightPanel(blkID)
		})
		if chatBlk := a.resolveWorkspaceChatBlock(wl.activeWindow(), blkID); chatBlk != nil {
			chatID := chatBlk.ID
			desktopTitle := tx.PaletteCmdRemoteDesktop()
			if hostRec, ok := a.remoteDesktop().SessionHost(chatID); ok && strings.TrimSpace(hostRec.Label) != "" {
				desktopTitle = tx.PaletteCmdRemoteDesktopHost(displayHostLabel(hostRec.Label))
			}
			addCmd("cmd-remote-desktop", desktopTitle, "", func() {
				a.remoteDesktop().OpenForBlock(chatID)
			})
			if _, root, _, hasProj := a.agentBlockEffectiveServerAndRoot(chatBlk); hasProj && root != "" {
				addCmd("cmd-switch-branch", tx.PaletteCmdSwitchBranch(), "", func() {
					a.openAgentWorkspacePopover(c, chatID, "branches")
				})
				addCmd("cmd-git-commit-push", tx.PaletteCmdGitCommitPush(), "", func() {
					a.openAgentWorkspaceGitAction(c, chatID, "commit_push")
				})
			}
			if chatBlk.SessionID != "" {
				if a.agentSideChatDisabledReason(tx, chatBlk) == "" {
					addCmd("cmd-new-sidechat", tx.PaletteCmdNewSideChat(), "", func() {
						a.agentStartSideChat(chatID, "")
					})
				}
				if sv := a.agent.sessions[chatBlk.SessionID]; sv != nil && sv.schedUI.swarmBoard != nil {
					addCmd("cmd-open-swarm-board", tx.PaletteCmdOpenSwarmBoard(), "", func() {
						a.ensureSwarmBoardSplitOpen(chatID, chatBlk.SessionID)
					})
				}
			}
		}
		if desktopPalette {
			addCmd("cmd-split-right", tx.PaletteCmdSplitRight(), a.shortcutDisplayFor("pane.split.right"), func() {
				newID := wl.splitBlock(blkID, "horizontal", blockKindAgentChat)
				if newID != "" {
					if win := wl.activeWindow(); win != nil {
						win.FocusedBlockID = newID
					}
					a.recordWorkspaceNav()
				}
			})
			addCmd("cmd-split-down", tx.PaletteCmdSplitDown(), a.shortcutDisplayFor("pane.split.down"), func() {
				newID := wl.splitBlock(blkID, "vertical", blockKindAgentChat)
				if newID != "" {
					if win := wl.activeWindow(); win != nil {
						win.FocusedBlockID = newID
					}
					a.recordWorkspaceNav()
				}
			})
			addCmd("cmd-float-pane", tx.PaletteCmdFloatPane(), a.shortcutDisplayFor("pane.float"), func() {
				a.executeShortcut("pane.float")
			})
			addCmd("cmd-swap-pane", tx.PaletteCmdSwapPane(), "", func() {
				wl.swapWithNext(blkID)
			})
			addCmd("cmd-zoom-pane", tx.PaletteCmdZoomPane(), a.shortcutDisplayFor("pane.zoom"), func() {
				a.executeShortcut("pane.zoom")
			})
			addCmd("cmd-close-pane", tx.PaletteCmdClosePane(), a.shortcutDisplayFor("pane.close"), func() {
				a.executeShortcut("pane.close")
			})
		}
	}
}

func (a *app) collectQuickPaletteTerminals(pc paletteBuildCtx) []paletteEntry {
	tx, wl, activeBlkID, ql := pc.tx, pc.wl, pc.activeBlkID, pc.ql
	var terminals []paletteEntry
	seenTerm := make(map[string]bool)
	addTermEntry := func(bid string, blk *UIBlock, win *WorkspaceWindow, layerRef *WindowLayer, stashKey string) {
		if blk == nil || blk.Kind != blockKindTerminal || seenTerm[bid] {
			return
		}
		seenTerm[bid] = true
		v := a.term.views[bid]
		title := a.terminalBlockTitle(tx, blk)
		cwd := formatTerminalShortCwd(a.terminalLiveCwd(v, blk))
		projName := ""
		if blk.ProjectID != "" {
			if proj, ok := a.agentFindProject(blk.ProjectID); ok {
				projName = a.projectDisplayName(tx, proj)
			}
		}
		if blk.AgentSessionID != "" {
			if sess, ok := a.agentFindSession(blk.AgentSessionID); ok {
				if sess.SettledAt != nil || sess.ArchivedAt != nil {
					return
				}
				sessTitle := strings.TrimSpace(sess.Title)
				if sessTitle == "" {
					sessTitle = tx.AgentUntitledSession()
				}
				if projName != "" {
					projName += " / " + sessTitle
				} else {
					projName = sessTitle
				}
			} else if slices.ContainsFunc(a.agent.index.ArchivedSessions, func(sess agentproto.Session) bool {
				return sess.ID == blk.AgentSessionID
			}) {
				return
			}
		}
		if ql != "" && !strings.Contains(strings.ToLower(title), ql) && !strings.Contains(strings.ToLower(cwd), ql) && !strings.Contains(strings.ToLower(projName), ql) {
			return
		}
		badge := cwd
		if v != nil && v.hasInfo && v.info.Exited {
			badge = tx.TerminalExitedBadge()
		}
		targetBid := bid
		agentSessID := blk.AgentSessionID
		termID := blk.TerminalID
		draftChatID := blk.DraftChatBlockID
		terminals = append(terminals, paletteEntry{
			key:         "term-" + bid,
			kind:        paletteEntryTerminal,
			title:       title,
			projectName: projName,
			badge:       badge,
			tooltip:     pathfmt.ShortenHome(a.terminalLiveCwd(v, blk)),
			active:      win != nil && win.ID == wl.ActiveWindowID && targetBid == activeBlkID,
			run: func() {
				if win != nil {
					wl.ActiveWindowID = win.ID
					if layerRef != nil {
						layerRef.Minimized = false
					}
					win.FocusedBlockID = targetBid
					if tv := a.term.views[targetBid]; tv != nil {
						tv.unreadBell = false
						tv.pendingFocus = true
					}
					a.recordWorkspaceNav()
					return
				}
				if termID != "" {
					a.focusTerminalBySessionID(termID)
					return
				}
				if agentSessID != "" {
					a.bindActivePaneToSession(agentSessID)
				} else if rest, ok := strings.CutPrefix(stashKey, "draft:"); ok {
					if parts := strings.SplitN(rest, ":", 2); len(parts) == 2 {
						cid := draftChatID
						if cid == "" {
							cid = parts[0]
						}
						if chatBlk := wl.Blocks[cid]; chatBlk != nil && chatBlk.Kind == blockKindAgentChat {
							if cw := wl.windowContainingBlock(cid); cw != nil {
								wl.ActiveWindowID = cw.ID
							}
							a.switchChatBlockToDraft(chatBlk, parts[1])
						}
					}
				}
				if w := wl.windowContainingBlock(targetBid); w != nil {
					wl.ActiveWindowID = w.ID
					for _, l := range w.Layers {
						var lids []string
						collectLeafBlockIDs(l.Layout, &lids)
						if slices.Contains(lids, targetBid) {
							l.Minimized = false
							break
						}
					}
					w.FocusedBlockID = targetBid
					if tv := a.term.views[targetBid]; tv != nil {
						tv.unreadBell = false
						tv.pendingFocus = true
					}
				}
				a.recordWorkspaceNav()
			},
		})
	}
	for _, w := range wl.Windows {
		for _, layer := range w.Layers {
			var ids []string
			collectLeafBlockIDs(layer.Layout, &ids)
			for _, bid := range ids {
				addTermEntry(bid, wl.Blocks[bid], w, layer, "")
			}
		}
	}
	for sKey, st := range a.term.sessionLayouts {
		if st == nil {
			continue
		}
		for bid, blk := range st.Blocks {
			addTermEntry(bid, blk, nil, nil, sKey)
		}
	}
	return terminals
}

func (a *app) collectQuickPaletteSessions(c *ui.Context, pc paletteBuildCtx) []paletteEntry {
	tx, activeSess, hasActiveSess, ql := pc.tx, pc.activeSess, pc.hasActiveSess, pc.ql
	var sessions []paletteEntry
	working, pinned, recents, scheduled, _, _ := a.agentSidebarShelfBucketsFull()
	seenSess := make(map[string]bool, len(working)+len(pinned)+len(recents)+len(scheduled))
	appendSession := func(sess agentproto.Session) {
		if sess.SettledAt != nil || sess.ArchivedAt != nil || isUntouchedEmptySession(sess) || seenSess[sess.ID] {
			return
		}
		seenSess[sess.ID] = true
		proj, _ := a.agentFindProject(sess.ProjectID)
		if !a.agentSessionMatchesQuery(sess, proj, ql) {
			return
		}
		title := strings.TrimSpace(sess.Title)
		if title == "" {
			title = tx.AgentUntitledSession()
		}
		badge := ""
		activeWork := agentSessionHasActiveWork(sess)
		if activeWork {
			startMs := max(sess.UpdatedAt, sess.CreatedAt)
			if sess.TurnStartedAt != nil && *sess.TurnStartedAt > 0 {
				startMs = *sess.TurnStartedAt
			}
			if startMs > 0 {
				badge = formatSidebarDuration(tx, max(0, c.Now().Sub(time.UnixMilli(startMs))))
			}
		} else {
			badge = kit.FormatRelativeAge(tx, c.Now(), max(sess.UpdatedAt, sess.CreatedAt))
		}
		sessID := sess.ID
		copyID := agentSessionCopyID(sess)
		sessions = append(sessions, paletteEntry{
			key:           "sess-" + sess.ID,
			kind:          paletteEntrySession,
			title:         title,
			projectName:   a.projectDisplayName(tx, proj),
			sessionCopyID: copyID,
			badge:         badge,
			accent:        activeWork,
			active:        hasActiveSess && sess.ID == activeSess.ID,
			running:       activeWork,
			danger:        sess.Status == "error" && sess.HasUnread,
			run: func() {
				a.bindActivePaneToSession(sessID)
			},
		})
	}
	for _, bucket := range [][]agentproto.Session{working, pinned, recents, scheduled} {
		for _, sess := range bucket {
			appendSession(sess)
		}
	}
	// Ensure sessions hidden behind an active sidebar project filter stay reachable in Cmd+K.
	for _, sess := range a.agent.index.Sessions {
		if sess.IsHiddenChild() || a.isRemoteHostConfirmedOffline(agentSessionServerID(sess)) {
			continue
		}
		appendSession(sess)
	}

	return sessions
}

func (a *app) collectQuickPaletteProjects(pc paletteBuildCtx) []paletteEntry {
	tx, activeBlkID, hasActiveSess, q, ql := pc.tx, pc.activeBlkID, pc.hasActiveSess, pc.q, pc.ql
	var projects []paletteEntry
	for _, proj := range a.agentFilteredProjects(q) {
		if !a.isDesktopPlatform() && proj.IsCreation() {
			continue
		}
		projID := proj.ID
		sub := pathfmt.ShortenHome(proj.RootPath)
		if sub == "" {
			sub = filepath.Base(proj.RootPath)
		}
		projTitle := a.projectDisplayName(tx, proj)
		shownSub := ""
		if ql != "" && !strings.Contains(strings.ToLower(projTitle), ql) {
			shownSub = sub
		}
		blkID := activeBlkID
		inDraft := blkID != "" && !hasActiveSess
		projects = append(projects, paletteEntry{
			key:      "proj-" + proj.ID,
			kind:     paletteEntryProject,
			title:    projTitle,
			subtitle: shownSub,
			tag:      tx.PaletteTagLocal(),
			tooltip:  sub,
			active:   proj.ID == a.agent.sidebarSearch.selectedProjectID,
			run: func() {
				if inDraft {
					a.agentSelectProjectForPane(blkID, projID)
					return
				}
				a.setRememberedNewSessionProjectID(projID)
				a.agentCreateSession(projID, "")
			},
		})
	}
	addLabel := tx.AgentAddProject()
	if ql == "" || strings.Contains(strings.ToLower(addLabel), ql) {
		blkID := activeBlkID
		projects = append(projects, paletteEntry{
			key:   "proj-add",
			kind:  paletteEntryProject,
			title: addLabel,
			run: func() {
				a.agentOpenProjectPicker(blkID)
			},
		})
	}
	return projects
}
