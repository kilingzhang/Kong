package main

import (
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentsvc"
	"kong/locales"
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
	a.agent.paletteOpen = true
	a.agent.palettePreferCommands = preferCommands
	a.agent.paletteHighlight = 0
	a.agent.paletteQuery = ""
	a.agent.paletteCache.valid = false
	a.agent.palettePendingFocus = true
	a.agent.paletteShown = ""
	a.agent.paletteShownQuery = ""
	a.agent.paletteScroll = ui.ScrollState{}
	a.agent.paletteCache.valid = false
}

func (a *app) toggleQuickPalette(preferCommands bool) {
	if a.agent.paletteOpen && a.agent.palettePreferCommands == preferCommands {
		a.closeQuickPalette()
		return
	}
	a.openQuickPalette(preferCommands)
}

func (a *app) closeQuickPalette() {
	a.agent.paletteOpen = false
	a.agent.palettePendingFocus = false
	a.agent.paletteQuery = ""
}

func (a *app) buildQuickPaletteSections(c *ui.Context, t *ui.Theme, tx locales.Messages, query string) ([]paletteSection, []paletteEntry) {
	wl := a.ensureLayout()
	activeBlkID := ""
	var activeSess agentsvc.Session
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
	ql := strings.ToLower(q)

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

	desktopPalette := a.isDesktopPlatform() && !a.phoneWorkspace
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
		a.openExplorerInWorkspace("", "")
	})
	if a.isDesktopPlatform() && previewDemoRoot() != "" {
		addCmd("cmd-preview-gallery", tx.PaletteCmdPreviewGallery(), "", func() {
			a.openExplorerInWorkspace("", previewDemoRoot())
		})
	}
	if activeTermBlk, activeTermView := a.activeTerminalBlock(); activeTermBlk != nil {
		bid := activeTermBlk.ID
		tid := activeTermBlk.TerminalID
		isRemote := activeTermView != nil && activeTermView.attachedRemote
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
		a.openUsage()
	})
	addCmd("cmd-open-scheduled-tasks", tx.PaletteCmdScheduledTasks(), "", func() {
		a.openScheduledTasksSettings(localServerID, "")
	})
	if a.isDesktopPlatform() && runtime.GOOS == "darwin" {
		addCmd("cmd-creation-open", tx.ShortcutActionClientCreationOpen(), a.shortcutDisplayFor("client.creation.open"), func() {
			a.openCreationSession(false)
		})
		addCmd("cmd-creation-workshop", tx.ShortcutActionClientCreationWorkshop(), a.shortcutDisplayFor("client.creation.workshop"), func() {
			a.openCreativeWorkshop()
		})
	}
	if hasActiveSess {
		sessID := activeSess.ID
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
			if hostRec, ok := a.sessionRemoteDesktopHost(chatBlk); ok && strings.TrimSpace(hostRec.Label) != "" {
				desktopTitle = tx.PaletteCmdRemoteDesktopHost(displayHostLabel(hostRec.Label))
			}
			addCmd("cmd-remote-desktop", desktopTitle, "", func() {
				a.openRemoteDesktopForBlock(chatBlk)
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
				if sv := a.agent.sessions[chatBlk.SessionID]; sv != nil && sv.swarmBoard != nil {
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
		a.settings.navigate(settingsCategoryIndex("appearance"))
		a.settings.navigateSubpage("appearance_advanced")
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

	var sessions []paletteEntry
	var terminals []paletteEntry
	var projects []paletteEntry
	if !cmdOnly {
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
				} else if slices.ContainsFunc(a.agent.index.ArchivedSessions, func(sess agentsvc.Session) bool {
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
				tooltip:     displayHomePath(a.terminalLiveCwd(v, blk)),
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
		working, pinned, recents, scheduled, _, _ := a.agentSidebarShelfBucketsFull()
		seenSess := make(map[string]bool, len(working)+len(pinned)+len(recents)+len(scheduled))
		appendSession := func(sess agentsvc.Session) {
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
				badge = formatSidebarRelativeAge(tx, c.Now(), max(sess.UpdatedAt, sess.CreatedAt))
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
		for _, bucket := range [][]agentsvc.Session{working, pinned, recents, scheduled} {
			for _, sess := range bucket {
				appendSession(sess)
			}
		}
		// Ensure sessions hidden behind an active sidebar project filter stay reachable in Cmd+K.
		for _, sess := range a.agent.index.Sessions {
			if sess.IsHiddenChild() {
				continue
			}
			appendSession(sess)
		}

		for _, proj := range a.agentFilteredProjects(q) {
			if !a.isDesktopPlatform() && proj.IsCreation() {
				continue
			}
			projID := proj.ID
			sub := displayHomePath(proj.RootPath)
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
				active:   proj.ID == a.agent.selectedProjectID,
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
	}

	var sections []paletteSection
	if cmdOnly {
		if len(cmds) > 0 {
			sections = append(sections, paletteSection{key: "commands", title: tx.PaletteSectionCommands(), entries: cmds})
		}
	} else if a.agent.palettePreferCommands {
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

func (a *app) buildQuickPaletteSectionsCached(c *ui.Context, t *ui.Theme, tx locales.Messages, query string) ([]paletteSection, []paletteEntry) {
	wl := a.ensureLayout()
	activeBlkID := ""
	activeSessID := ""
	winCount := len(wl.Windows)
	blkCount := len(wl.Blocks)
	if win := wl.activeWindow(); win != nil {
		activeBlkID = win.FocusedBlockID
		if blk := wl.Blocks[activeBlkID]; blk != nil {
			if blk.Kind == blockKindAgentChat && blk.SessionID != "" {
				activeSessID = blk.SessionID
			} else if blk.AgentSessionID != "" {
				activeSessID = blk.AgentSessionID
			} else if chatBlk := a.primaryChatBlockInWindow(win); chatBlk != nil {
				activeSessID = chatBlk.SessionID
			}
		}
	}
	ageMin := c.Now().Unix() / 30
	loc := a.effectiveLocale(c)
	cache := &a.agent.paletteCache
	if cache.valid &&
		cache.query == query &&
		cache.preferCommands == a.agent.palettePreferCommands &&
		cache.dark == t.Dark &&
		cache.locale == loc &&
		cache.indexRev == a.agent.index.Revision &&
		cache.sessionCount == len(a.agent.index.Sessions) &&
		cache.projectCount == len(a.agent.index.Projects) &&
		cache.windowCount == winCount &&
		cache.blockCount == blkCount &&
		cache.activeBlkID == activeBlkID &&
		cache.activeSessID == activeSessID &&
		cache.ageMinute == ageMin {
		return cache.sections, cache.flat
	}
	sections, flat := a.buildQuickPaletteSections(c, t, tx, query)
	*cache = quickPaletteCacheState{
		valid:          true,
		query:          query,
		preferCommands: a.agent.palettePreferCommands,
		dark:           t.Dark,
		locale:         loc,
		indexRev:       a.agent.index.Revision,
		sessionCount:   len(a.agent.index.Sessions),
		projectCount:   len(a.agent.index.Projects),
		windowCount:    winCount,
		blockCount:     blkCount,
		activeBlkID:    activeBlkID,
		activeSessID:   activeSessID,
		ageMinute:      ageMin,
		sections:       sections,
		flat:           flat,
	}
	return sections, flat
}

func (a *app) quickPaletteOverlay(c *ui.Context, t *ui.Theme, p uiPalette, m UIMetrics) {
	tx := a.tx(c)
	tones := a.agentChatTones(t, p)
	surf := a.agentSurfaces(t, p)

	ui.DialogBase(c.Key("quick-palette"), &a.agent.paletteOpen, func(backdrop, panel ui.Element) {
		touch := a.useTouchUI(c)
		sheet, sheetMaxListH := a.configureAdaptiveDialog(c, backdrop, panel, 540)
		backdrop.Background(ui.RGBA(0, 0, 0, 0.36))
		if !sheet {
			vp := a.viewport
			backdrop.Justify(ui.Start).
				Padding(max(float32(56), vp.SafeTop+16), max(float32(16), vp.SafeRight+8), max(float32(16), vp.SafeBottom+8), max(float32(16), vp.SafeLeft+8))
		}
		panel.Column().Clip().
			Background(surf.PopoverBg).
			Shadow(0, 16, 40, 0, ui.RGBA(0, 0, 0, 0.32)).
			Label(tx.PaletteTitle())
		a.styleAdaptiveDialogPanel(c, panel, sheet, surf.PopoverBorder, 14, 0, 0, 0)

		if !a.agent.paletteOpen {
			return
		}
		if a.bindAdaptiveSheetGesture(c, "quick-palette", sheet, &a.agent.paletteOpen, a.closeQuickPalette, backdrop, panel, 0.36, surf.PopoverBorder) {
			return
		}

		sections, entries := a.buildQuickPaletteSectionsCached(c, t, tx, a.agent.paletteQuery)
		if a.agent.paletteShownQuery != a.agent.paletteQuery {
			// The query changed the entries: the first shows from the top.
			a.agent.paletteShownQuery = a.agent.paletteQuery
			a.agent.paletteShown = ""
		}
		total := len(entries)
		if total == 0 {
			a.agent.paletteHighlight = 0
		} else if a.agent.paletteHighlight < 0 {
			a.agent.paletteHighlight = total - 1
		} else if a.agent.paletteHighlight >= total {
			a.agent.paletteHighlight = 0
		}

		runEntry := func(idx int) {
			if idx < 0 || idx >= len(entries) {
				return
			}
			fn := entries[idx].run
			a.closeQuickPalette()
			if fn != nil {
				fn()
			}
		}

		unfiltered := strings.TrimSpace(a.agent.paletteQuery) == ""
		panel.Children(func() {
			c.OnWindowShortcut(0, ui.KeyEscape, func() {
				a.closeQuickPalette()
			})
			if unfiltered {
				for i := 0; i < total && i < 6; i++ {
					idx := i
					c.OnWindowShortcut(ui.Cmd, ui.Key1+ui.Key(idx), func() {
						runEntry(idx)
					})
				}
			}

			inputFocused := false
			prevQ := a.agent.paletteQuery
			ui.Row(c.Key("quick-palette-search-row")).Height(44).Padding(0, 14).Gap(10).AlignItems(ui.Center).Children(func() {
				agentSearchIcon.standardView(c, tones.Secondary).Shrink(0)
				in := ui.TextInputBase(c.Key("quick-palette-input"), &a.agent.paletteQuery).
					Bind(&a.agent.paletteInputHandle).
					Grow(1).MinWidth(0).FontSize(14).TextColor(p.Text).
					PlaceholderColor(tones.Tertiary).
					Placeholder(tx.PaletteSearchPlaceholder()).
					Label(tx.PaletteSearchPlaceholder())
				inputFocused = in.Focused()

				if a.agent.palettePendingFocus {
					a.agent.paletteInputHandle.Focus(c)
					a.agent.palettePendingFocus = false
				}

				in.OnTextKey(func(k ui.TextKey) bool {
					if k.Mods == ui.Cmd && k.Key >= ui.Key1 && k.Key <= ui.Key6 && strings.TrimSpace(k.Text()) == "" {
						idx := int(k.Key - ui.Key1)
						if idx >= 0 && idx < len(entries) {
							fn := entries[idx].run
							k.SetText("")
							a.closeQuickPalette()
							if fn != nil {
								fn()
							}
							return true
						}
					}
					switch k.Key {
					case ui.KeyDown:
						if total > 0 {
							a.agent.paletteHighlight = (a.agent.paletteHighlight + 1) % total
						}
						return true
					case ui.KeyUp:
						if total > 0 {
							a.agent.paletteHighlight = (a.agent.paletteHighlight - 1 + total) % total
						}
						return true
					case ui.KeyEnter:
						if k.Mods == 0 {
							curEntries := entries
							idx := a.agent.paletteHighlight
							if curQ := k.Text(); curQ != a.agent.paletteQuery {
								_, curEntries = a.buildQuickPaletteSections(c, t, tx, curQ)
								idx = 0
							}
							if idx >= 0 && idx < len(curEntries) {
								fn := curEntries[idx].run
								k.SetText("")
								a.closeQuickPalette()
								if fn != nil {
									fn()
								}
								return true
							}
						}
					case ui.KeyEscape:
						k.SetText("")
						a.closeQuickPalette()
						return true
					}
					return false
				})

				if a.agent.paletteQuery != "" {
					clearSize := float32(20)
					if touch {
						clearSize = 40
					}
					clr := ui.ButtonBase(c.Key("quick-palette-clear")).Size(clearSize, clearSize).Radius(8).Center().
						Label(tx.SidebarSearchClear())
					if clr.Pressed() {
						clr.Background(p.Pressed)
					} else if touchHover(c, clr) {
						clr.Background(surf.RowHover)
					}
					applyTouchPressScale(c, clr, 0.92, a.agentMotionDisabled(c))
					clr.Children(func() { closeIcon.standardView(c, tones.Secondary) })
					clr.OnClick(func() {
						a.touchHapticLight(c)
						a.agent.paletteQuery = ""
						a.agent.paletteHighlight = 0
						a.agent.paletteInputHandle.Focus(c)
					})
				} else if touch {
					closeBtn := ui.ButtonBase(c.Key("quick-palette-close")).Size(40, 40).Radius(8).Center().
						Label(tx.NotifDismiss()).Tooltip(tx.NotifDismiss())
					if closeBtn.Pressed() {
						closeBtn.Background(p.Pressed)
					}
					applyTouchPressScale(c, closeBtn, 0.92, a.agentMotionDisabled(c))
					closeBtn.Children(func() { closeIcon.standardView(c, tones.Secondary) })
					closeBtn.OnClick(func() {
						a.touchHapticLight(c)
						a.closeQuickPalette()
					})
				}
			})
			ui.Box(c).Height(0.5).FillWidth().Background(surf.PopoverBorder).Shrink(0)

			if a.agent.paletteQuery != prevQ {
				a.agent.paletteHighlight = 0
			}

			if !inputFocused {
				c.OnWindowShortcut(0, ui.KeyDown, func() {
					if total > 0 {
						a.agent.paletteHighlight = (a.agent.paletteHighlight + 1) % total
					}
				})
				c.OnWindowShortcut(0, ui.KeyUp, func() {
					if total > 0 {
						a.agent.paletteHighlight = (a.agent.paletteHighlight - 1 + total) % total
					}
				})
				c.OnWindowShortcut(0, ui.KeyEnter, func() {
					if total > 0 {
						runEntry(a.agent.paletteHighlight)
					}
				})
			}

			listMaxH := float32(340)
			listPadBot := float32(6)
			if sheet {
				if sheetMaxListH > 0 {
					listMaxH = max(float32(180), sheetMaxListH-52)
				}
				if !a.viewport.KeyboardOpen && a.viewport.SafeBottom > 0 {
					listPadBot = a.viewport.SafeBottom + 8
				}
			}
			palScroll := ui.Scroll(c.Key("quick-palette-scroll")).Grow(1).MinHeight(0).MaxHeight(listMaxH).TrackScroll(&a.agent.paletteScroll).Clip()
			palViewH := palScroll.LayoutBounds().H
			if palViewH <= 0 {
				palViewH = listMaxH
			}
			palScrollY := a.agent.paletteScroll.Y
			palScroll.Children(func() {
				const itemGap = float32(4)
				ui.Column(c).Padding(6, 6, listPadBot, 6).Gap(itemGap).MinWidth(0).Children(func() {
					if total == 0 {
						ui.Row(c.Key("quick-palette-empty")).Padding(16, 12).Gap(8).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
							renderPixelPlanetBadge(c, 16, t.Dark, p)
							ui.Text(c, tx.PaletteNoMatches()).FontSize(12.5).TextColor(tones.Tertiary)
						})
						return
					}

					type palVisualRow struct {
						isHeader bool
						secKey   string
						secTitle string
						entry    paletteEntry
						flatIdx  int
						h        float32
					}
					vrows := make([]palVisualRow, 0, total+len(sections))
					flatIdx := 0
					for _, sec := range sections {
						vrows = append(vrows, palVisualRow{isHeader: true, secKey: sec.key, secTitle: sec.title, h: 22})
						for _, entry := range sec.entries {
							rowH := float32(34)
							if entry.kind == paletteEntrySession {
								rowH = 36
							}
							if touch {
								rowH = 44
								if entry.kind == paletteEntrySession {
									rowH = 46
								}
							} else {
								rowH = workspaceControlSize(c, rowH)
							}
							vrows = append(vrows, palVisualRow{entry: entry, flatIdx: flatIdx, h: rowH})
							flatIdx++
						}
					}

					// Virtualize long palettes (>24 rows on touch, >50 on desktop) so 100+ session lists stay 120 FPS.
					firstVis, lastVis := 0, len(vrows)
					var topPadH, botPadH float32
					if ((touch && len(vrows) > 24) || len(vrows) > 50) && palViewH > 0 {
						overscan := max(float32(220), palViewH*0.6)
						bandTop := palScrollY - overscan
						bandBot := palScrollY + palViewH + overscan
						// Keep highlighted item mounted if it hasn't scrolled into view yet.
						needHighlightScroll := false
						if a.agent.paletteHighlight >= 0 && a.agent.paletteHighlight < len(entries) &&
							a.agent.paletteShown != entries[a.agent.paletteHighlight].key {
							needHighlightScroll = true
						}
						if !needHighlightScroll {
							curY := float32(6)
							firstVis = len(vrows)
							lastVis = 0
							var firstY, afterLastY, totalEndY float32
							for i, vr := range vrows {
								rowEnd := curY + vr.h
								if rowEnd >= bandTop && curY <= bandBot {
									if i < firstVis {
										firstVis = i
										firstY = curY
									}
									lastVis = i + 1
									afterLastY = rowEnd
								}
								curY = rowEnd + itemGap
							}
							totalEndY = curY - itemGap
							if firstVis >= lastVis {
								firstVis, lastVis = 0, min(len(vrows), 16)
							} else {
								if firstVis > 0 {
									topPadH = max(0, firstY-6-itemGap)
								}
								if lastVis < len(vrows) {
									botPadH = max(0, totalEndY-afterLastY-itemGap)
								}
							}
						}
					}

					if topPadH > 0 {
						ui.Box(c.Key("palette-vpad-top")).FillWidth().Height(topPadH).Shrink(0)
					}
					for _, vr := range vrows[firstVis:lastVis] {
						if vr.isHeader {
							ui.Row(c.Key("palette-sec-"+vr.secKey)).Height(22).Padding(2, 10, 0, 10).AlignItems(ui.Center).Children(func() {
								ui.Text(c, vr.secTitle).FontSize(max(10.5, m.FontSize-2.5)).FontWeight(600).
									TextColor(tones.Tertiary).SingleLine()
							})
							continue
						}
						entry := vr.entry
						idx := vr.flatIdx
						highlighted := idx == a.agent.paletteHighlight
						rowH := vr.h
						titleSize := float32(13)
						if touch {
							titleSize = 13.5
						}
						btn := ui.ButtonBase(c.Key("palette-item-"+entry.key)).
							Height(rowH).Radius(8).Padding(0, 12).Gap(9).
							AlignItems(ui.Center).Justify(ui.Start).
							Role(ui.RoleOption).Label(entry.title).AccessSelected(highlighted)
						if entry.tooltip != "" {
							btn.Tooltip(entry.tooltip)
						}
						if highlighted && a.agent.paletteShown != entry.key {
							// The highlight moved to it: it scrolls into view
							// once, so the wheel scrolls on past it.
							a.agent.paletteShown = entry.key
							btn.ScrollIntoView()
						}
						if btn.Pressed() {
							btn.Background(p.Pressed)
						} else if highlighted || touchHover(c, btn) {
							btn.Background(surf.RowSelected)
						}
						applyTouchPressScale(c, btn, 0.985, a.agentMotionDisabled(c))
						if btn.Clicked() {
							a.touchHapticSelection(c)
						}

						btn.Children(func() {
							switch entry.kind {
							case paletteEntrySession:
								chipName := entry.projectName
								if chipName == "" {
									chipName = entry.title
								}
								renderProjectMonogram(c, t.Dark, p, chipName, 20, 5, 9.5, entry.danger)
							case paletteEntryTerminal:
								ui.Box(c).Size(20, 20).Center().Shrink(0).Children(func() {
									terminalIcon.standardView(c, tones.Secondary)
								})
							case paletteEntryProject:
								if entry.key == "proj-add" {
									agentFolderPlusIcon.standardView(c, tones.Secondary).Shrink(0)
								} else {
									renderProjectMonogram(c, t.Dark, p, entry.title, 20, 5, 9.5, false)
								}
							default:
								agentSquarePenIcon.standardView(c, tones.Secondary).Shrink(0)
							}

							titleTxt := ui.Text(c, entry.title).FontSize(titleSize).SingleLine().Ellipsis("…").MinWidth(0).TextColor(p.Text)
							if entry.subtitle == "" {
								titleTxt.Grow(1)
							} else {
								titleTxt.Shrink(1)
								ui.Text(c, entry.subtitle).FontSize(11.5).TextColor(tones.Tertiary).
									SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
							}
							if highlighted || entry.active {
								titleTxt.FontWeight(600)
							}

							if entry.tag != "" {
								ui.Box(c).Padding(1, 6).Radius(4).Background(surf.SegmentTrackBg).Shrink(0).Children(func() {
									ui.Text(c, entry.tag).FontSize(10.5).TextColor(tones.Secondary).SingleLine()
								})
							} else if entry.kind == paletteEntrySession && entry.projectName != "" {
								ui.Box(c).Padding(1, 6).Radius(4).Background(surf.SegmentTrackBg).Shrink(0).Children(func() {
									ui.Text(c, entry.projectName).FontSize(10.5).TextColor(tones.Tertiary).MaxWidth(110).SingleLine().Ellipsis("…")
								})
							}

							if entry.badge != "" && !(touch && entry.kind == paletteEntryCommand) {
								badgeCol := tones.Tertiary
								if entry.running {
									badgeCol = p.Accent
								}
								ui.Text(c, entry.badge).FontSize(11).FontFeatures("tnum").TextColor(badgeCol).SingleLine().Shrink(0)
							}

							if !touch && unfiltered && idx < 6 {
								ui.Box(c).Padding(1, 5).Radius(4).
									Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder).Shrink(0).Children(func() {
									ui.Text(c, platformCmdKeyText("⌘", "Ctrl+")+strconv.Itoa(idx+1)).FontSize(10.5).FontFeatures("tnum").TextColor(tones.Secondary).SingleLine()
								})
							}
						})

						btn.OnClick(func() {
							runEntry(idx)
						})
						if entry.sessionCopyID != "" {
							copyID := entry.sessionCopyID
							services := c.Services()
							a.attachAdaptiveContextMenuLazy(c, p, btn, "palette-entry-actions-"+entry.key, entry.title, func() []phoneActionSheetItem {
								copyIc := copyIcon
								return []phoneActionSheetItem{{
									label: tx.AgentCopySessionID(),
									icon:  &copyIc,
									run:   func() { services.WriteClipboard(copyID) },
								}}
							})
						}
					}
					if botPadH > 0 {
						ui.Box(c.Key("palette-vpad-bot")).FillWidth().Height(botPadH).Shrink(0)
					}
				})
			})

			if !touch {
				ui.Box(c).Height(0.5).FillWidth().Background(surf.PopoverBorder).Shrink(0)
				ui.Row(c.Key("quick-palette-footer")).Height(32).Padding(0, 14).Gap(8).
					AlignItems(ui.Center).Children(func() {
					for _, hint := range []string{tx.PaletteHintNavigate(), tx.PaletteHintConfirm(), tx.PaletteHintClose()} {
						ui.Box(c).Padding(2, 6).Radius(5).
							Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder).Shrink(0).Children(func() {
							ui.Text(c, hint).FontSize(10.5).TextColor(tones.Secondary).SingleLine()
						})
					}
				})
			}
		})
	})
}
