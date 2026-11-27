package main

import (
	"context"
	"github.com/egoist/mygo"
	"io"
	"kong/internal/agentsvc"
	"kong/internal/kongd"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

func (a *app) agentPaneProject(blk *UIBlock) (agentsvc.Project, bool) {
	if blk != nil && blk.Kind != blockKindAgentChat {
		return agentsvc.Project{}, false
	}
	if blk != nil && blk.SessionID != "" {
		if sess, ok := a.agentFindSession(blk.SessionID); ok {
			if proj, ok := a.agentFindProject(sess.ProjectID); ok {
				return proj, true
			}
		}
	}
	if isDraftSideChatBlock(blk) {
		if parent, ok := a.agentFindSession(blk.OwnerSessionID); ok {
			if proj, ok := a.agentFindProject(parent.ProjectID); ok {
				return proj, true
			}
		}
	}
	if blk != nil {
		if pv := a.agent.panes[blk.ID]; pv != nil && pv.targetProjectID != "" {
			if proj, ok := a.agentFindProject(pv.targetProjectID); ok {
				return proj, true
			}
		}
	}
	if a.agent.sidebarSearch.selectedProjectID != "" {
		if proj, ok := a.agentFindProject(a.agent.sidebarSearch.selectedProjectID); ok {
			return proj, true
		}
	}
	return a.agentDefaultProject()
}

func (a *app) pinOtherUnboundPaneProjects(exceptBlockID string) {
	wl := a.ensureLayout()
	for id, blk := range wl.Blocks {
		if id == exceptBlockID || blk == nil || blk.Kind != blockKindAgentChat || blk.SessionID != "" {
			continue
		}
		pv := a.agent.ensurePaneView(id)
		if pv.targetProjectID == "" {
			if cur, ok := a.agentPaneProject(blk); ok {
				pv.targetProjectID = cur.ID
			}
		}
	}
}

func (a *app) agentSelectProjectForPane(blockID, projectID string) {
	if projectID == "" {
		return
	}
	if _, ok := a.agentFindProject(projectID); !ok {
		return
	}
	var prevProjID string
	if blockID != "" {
		if blk := a.ensureLayout().Blocks[blockID]; blk != nil && blk.Kind == blockKindAgentChat {
			if cur, ok := a.agentPaneProject(blk); ok {
				prevProjID = cur.ID
			}
		}
	}
	projSID, _ := splitServerEntityID(projectID)
	a.ensureModelCatalogsForServerAsync(projSID)
	a.gw.mu.Lock()
	// Switch the sidebar's active project cleanly.
	a.gw.mu.Unlock()
	a.pinOtherUnboundPaneProjects(blockID)
	a.agent.sidebarSearch.selectedProjectID = projectID
	a.agent.sidebarSearch.selectedProjectAuto = false
	a.setRememberedNewSessionProjectID(projectID)
	delete(a.agent.collapsedProjects, projectID)
	if blockID != "" {
		pv := a.agent.ensurePaneView(blockID)
		if prevProjID != projectID {
			pv.pickerUI.modelPickerScope = ""
			pv.pickerUI.modelPickerFavOnly = false
			pv.pickerUI.modelPickerExpanded = false
			pv.pickerUI.modelPickerQuery = ""
		}
		blk := a.ensureLayout().Blocks[blockID]
		needDraftSwitch := false
		if blk != nil && blk.Kind == blockKindAgentChat {
			if blk.SessionID != "" {
				if sess, ok := a.agentFindSession(blk.SessionID); !ok || sess.ProjectID != projectID {
					needDraftSwitch = true
				}
			} else if pv.targetProjectID != "" && pv.targetProjectID != projectID {
				needDraftSwitch = true
			} else {
				blk.ServerID = projSID
			}
		}
		if needDraftSwitch {
			wasDraft := blk.SessionID == ""
			oldProjID := ""
			if wasDraft {
				oldProjID = a.agentDraftProjectIDForPane(blk, pv, "")
			}
			hasCarried := agentPaneHasPersistableDraft(pv)
			draft := pv.draft
			draftSandbox := ""
			if wasDraft {
				draftSandbox = pv.pickerUI.sandboxOverride
			}
			atts := cloneAgentStrings(pv.attachments)
			media := cloneAgentMedia(pv.media)
			skills := cloneAgentSkills(pv.selectedSkills)
			mentions := cloneAgentMentions(pv.mentions)
			reqActiveID := pv.reqDeck.reqActiveID
			reqQuestionIdx := pv.reqDeck.reqQuestionIdx
			reqScopeSession := pv.reqDeck.reqScopeSession
			reqDraftAnswers := cloneAgentStringSliceMap(pv.reqDeck.reqDraftAnswers)
			reqOtherSelected := cloneAgentBoolMap(pv.reqDeck.reqOtherSelected)
			reqOtherText := cloneAgentStringMap(pv.reqDeck.reqOtherText)
			reqMultiSelect := cloneAgentBoolMap(pv.reqDeck.reqMultiSelect)
			a.switchChatBlockToDraft(blk, projectID)
			if hasCarried {
				pv.draft = draft
				pv.pickerUI.sandboxOverride = draftSandbox
				pv.attachments = atts
				pv.media = media
				pv.selectedSkills = skills
				pv.mentions = mentions
				pv.reqDeck.reqActiveID = reqActiveID
				pv.reqDeck.reqQuestionIdx = reqQuestionIdx
				pv.reqDeck.reqScopeSession = reqScopeSession
				pv.reqDeck.reqDraftAnswers = reqDraftAnswers
				pv.reqDeck.reqOtherSelected = reqOtherSelected
				pv.reqDeck.reqOtherText = reqOtherText
				pv.reqDeck.reqMultiSelect = reqMultiSelect
				if wasDraft && oldProjID != projectID {
					a.clearPersistedComposerDraftByKey(agentUnboundDraftKey(oldProjID))
				}
				a.savePersistedPaneDraft(blk, pv, projectID)
			} else if draftSandbox != "" {
				pv.pickerUI.sandboxOverride = draftSandbox
			}
			a.syncAgentAttachments()
		}
		pv.targetProjectID = projectID
	}
	a.invalidateAllWindows()
	a.recordWorkspaceNav()
}

func (a *app) agentGitBranchForProject(proj agentsvc.Project) (string, bool) {
	sid, _ := splitServerEntityID(proj.ID)
	return a.agentGitBranchForServer(sid, proj.RootPath)
}

// agentCachedGitBranchForProject resolves local branches directly from .git/HEAD
// without spawning subprocesses, and returns only the cached branch for remote
// projects so sidebar lists never trigger background fs.git_info storms.
func (a *app) agentCachedGitBranchForProject(proj agentsvc.Project) (string, bool) {
	sid, _ := splitServerEntityID(proj.ID)
	cleanRoot := strings.TrimSpace(proj.RootPath)
	if cleanRoot == "" {
		return "", false
	}
	normSID := normalizeServerID(sid)
	if !a.usesGatewayFS(normSID) {
		return a.agentGitBranchForServer(normSID, cleanRoot)
	}
	if a.agent.statCaches.gitBranchCache == nil {
		return "", false
	}
	if entry := a.agent.statCaches.gitBranchCache[qualifyServerEntityID(normSID, cleanRoot)]; entry != nil {
		return entry.branch, entry.isRepo
	}
	return "", false
}

func (a *app) agentGitBranchForServer(serverID, rootPath string) (string, bool) {
	cleanRoot := strings.TrimSpace(rootPath)
	if cleanRoot == "" {
		return "", false
	}
	sid := normalizeServerID(serverID)
	remoteFS := a.usesGatewayFS(sid)
	cacheKey := qualifyServerEntityID(sid, cleanRoot)
	if a.agent.statCaches.gitBranchCache == nil {
		a.agent.statCaches.gitBranchCache = make(map[string]*agentGitBranchEntry)
	}
	entry := a.agent.statCaches.gitBranchCache[cacheKey]
	now := time.Now()
	if entry != nil {
		if !entry.nextCheckAt.IsZero() && now.Before(entry.nextCheckAt) {
			return entry.branch, entry.isRepo
		}
		ttl := 5 * time.Second
		if remoteFS {
			ttl = 60 * time.Second
		}
		if entry.nextCheckAt.IsZero() && !entry.checkedAt.IsZero() && now.Sub(entry.checkedAt) < ttl {
			return entry.branch, entry.isRepo
		}
	}
	if !a.winLifecycle.runtimeReady && !remoteFS {
		branch, isRepo := resolveGitBranchFromDisk(cleanRoot)
		a.agent.statCaches.gitBranchCache[cacheKey] = &agentGitBranchEntry{
			branch:      branch,
			isRepo:      isRepo,
			checkedAt:   now,
			nextCheckAt: now.Add(5 * time.Second),
		}
		return branch, isRepo
	}
	if remoteFS && !a.hasControlBackendFor(sid) {
		if entry != nil {
			return entry.branch, entry.isRepo
		}
		return "", false
	}
	if entry == nil {
		entry = &agentGitBranchEntry{}
		a.agent.statCaches.gitBranchCache[cacheKey] = entry
	}
	if !entry.loading {
		entry.loading = true
		gen := a.serverGenFor(sid)
		run := func(target, key string) {
			var branch string
			var isRepo bool
			var fetchErr error
			if remoteFS || a.hasControlBackendFor(sid) {
				if a.hasControlBackendFor(sid) {
					ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
					var info kongd.FSGitInfoOutput
					_, err := a.callServerNode(ctx, sid, "fs.git_info", kongd.FSGitInfoInput{Path: target, BranchOnly: true}, &info)
					cancel()
					if err == nil {
						branch = info.Branch
						isRepo = info.IsRepo
					} else {
						fetchErr = err
					}
				} else {
					fetchErr = hostNotConnectedError{serverID: sid}
				}
			} else {
				branch, isRepo = resolveGitBranchFromDisk(target)
			}
			finish := func() {
				if a.agent.statCaches.gitBranchCache == nil {
					a.agent.statCaches.gitBranchCache = make(map[string]*agentGitBranchEntry)
				}
				if remoteFS && a.serverGenFor(sid) != gen {
					if cur := a.agent.statCaches.gitBranchCache[key]; cur != nil {
						cur.loading = false
					}
					return
				}
				doneAt := time.Now()
				prev := a.agent.statCaches.gitBranchCache[key]
				if remoteFS && fetchErr != nil {
					fails := 1
					prevBranch := ""
					prevRepo := false
					if prev != nil {
						fails = prev.failCount + 1
						prevBranch = prev.branch
						prevRepo = prev.isRepo
					}
					backoff := 30 * time.Second
					for i := 1; i < fails && backoff < 5*time.Minute; i++ {
						backoff *= 2
					}
					if backoff > 5*time.Minute {
						backoff = 5 * time.Minute
					}
					// Preserve previously known branch on transient remote error/timeout
					// and back off instead of hammering the remote host every 5 seconds.
					a.agent.statCaches.gitBranchCache[key] = &agentGitBranchEntry{
						branch:      prevBranch,
						isRepo:      prevRepo,
						checkedAt:   doneAt,
						nextCheckAt: doneAt.Add(backoff),
						failCount:   fails,
						loading:     false,
					}
					return
				}
				hadResult := prev != nil && !prev.checkedAt.IsZero()
				changed := (hadResult && (prev.branch != branch || prev.isRepo != isRepo)) || (!hadResult && isRepo)
				nextTTL := 5 * time.Second
				if remoteFS {
					nextTTL = 60 * time.Second
				}
				a.agent.statCaches.gitBranchCache[key] = &agentGitBranchEntry{
					branch:      branch,
					isRepo:      isRepo,
					checkedAt:   doneAt,
					nextCheckAt: doneAt.Add(nextTTL),
					failCount:   0,
					loading:     false,
				}
				if changed {
					a.invalidateAllWindows()
				}
			}
			if a.winLifecycle.runtimeReady {
				mygo.RunOnMain(finish)
			} else {
				finish()
			}
		}
		if a.winLifecycle.runtimeReady {
			go run(cleanRoot, cacheKey)
		} else {
			run(cleanRoot, cacheKey)
			if updated := a.agent.statCaches.gitBranchCache[cacheKey]; updated != nil {
				entry = updated
			}
		}
	}
	return entry.branch, entry.isRepo
}

func resolveGitBranchFromDisk(rootPath string) (string, bool) {
	dir := filepath.Clean(rootPath)
	for range 12 {
		dotGit := filepath.Join(dir, ".git")
		info, err := os.Stat(dotGit)
		if err == nil {
			gitDir := dotGit
			if !info.IsDir() {
				raw, readErr := readSmallFileHead(dotGit, 4096)
				if readErr != nil {
					return "", false
				}
				line := strings.TrimSpace(raw)
				const prefix = "gitdir:"
				if !strings.HasPrefix(strings.ToLower(line), prefix) {
					return "", false
				}
				target := strings.TrimSpace(line[len(prefix):])
				if target == "" {
					return "", false
				}
				if !filepath.IsAbs(target) {
					target = filepath.Clean(filepath.Join(dir, target))
				}
				gitDir = target
			}
			headRaw, headErr := readSmallFileHead(filepath.Join(gitDir, "HEAD"), 4096)
			if headErr != nil {
				return "", false
			}
			headLine := strings.TrimSpace(headRaw)
			if strings.HasPrefix(headLine, "ref:") {
				ref := strings.TrimSpace(strings.TrimPrefix(headLine, "ref:"))
				if strings.HasPrefix(ref, "refs/heads/") {
					return strings.TrimPrefix(ref, "refs/heads/"), true
				}
				if ref != "" {
					return path.Base(ref), true
				}
				return "", false
			}
			if len(headLine) >= 7 {
				return headLine[:7], true
			}
			return "", false
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", false
}

func readSmallFileHead(p string, limit int64) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	buf, err := io.ReadAll(io.LimitReader(f, limit))
	if err != nil {
		return "", err
	}
	return string(buf), nil
}

func (a *app) chatBlockForSessionInWindow(win *WorkspaceWindow, sessionID string) *UIBlock {
	if sessionID == "" {
		return nil
	}
	wl := a.ensureLayout()
	for _, id := range leafBlockIDsInWindow(win) {
		if blk := wl.Blocks[id]; blk != nil && blk.Kind == blockKindAgentChat && blk.SessionID == sessionID {
			return blk
		}
	}
	return nil
}

func (a *app) focusedWorkspaceChat(win *WorkspaceWindow) *UIBlock {
	if win == nil {
		return nil
	}
	return a.owningChatBlockInWindow(win, a.ensureLayout().Blocks[win.FocusedBlockID])
}

func (a *app) isSideChatBlock(blk *UIBlock) bool {
	return a.isCompanionBlock(blk)
}

func (a *app) ensureChatTargetInActiveWindow() (*WorkspaceWindow, *UIBlock) {
	wl := a.ensureLayout()
	win := wl.activeWindow()
	if win == nil {
		return nil, nil
	}
	if chat := a.focusedWorkspaceChat(win); chat != nil {
		if wl.focusWorkspaceBlock(win, chat.ID) {
			return win, chat
		}
	}
	var blk *UIBlock
	var sideChatFallback *UIBlock
	var fallback *UIBlock
	for _, pass := range []bool{true, false} {
		for _, l := range win.Layers {
			if pass && l.Minimized {
				continue
			}
			var ids []string
			collectLeafBlockIDs(l.Layout, &ids)
			for _, id := range ids {
				b := wl.Blocks[id]
				if b == nil {
					continue
				}
				if b.Kind == blockKindAgentChat {
					if a.isSideChatBlock(b) {
						if sideChatFallback == nil {
							sideChatFallback = b
						}
						continue
					}
					blk = b
					break
				}
				if b.Kind == blockKindFilePreview && fallback == nil {
					fallback = b
				}
			}
			if blk != nil {
				break
			}
		}
		if blk != nil {
			break
		}
	}
	if blk == nil && sideChatFallback != nil {
		if b := wl.Blocks[win.FocusedBlockID]; b != nil && b.Kind == blockKindAgentChat {
			blk = b
		} else {
			blk = sideChatFallback
		}
	}
	if blk == nil && fallback != nil {
		blk = fallback
		blk.Kind = blockKindAgentChat
		blk.FilePath = ""
		a.destroyFilePreviewPane(blk.ID)
	}
	if blk == nil {
		for _, w := range wl.Windows {
			if w == win {
				continue
			}
			if chat := a.primaryChatBlockInWindow(w); chat != nil {
				wl.ActiveWindowID = w.ID
				win = w
				blk = chat
				break
			}
		}
	}
	if blk == nil {
		orphanSessID := ""
		for _, id := range leafBlockIDsInWindow(win) {
			if b := wl.Blocks[id]; b != nil && b.Kind == blockKindTerminal && b.AgentSessionID != "" {
				orphanSessID = b.AgentSessionID
				break
			}
		}
		if orphanSessID != "" {
			blk = wl.createBlock(blockKindAgentChat)
			blk.SessionID = orphanSessID
			var tiledLayer *WindowLayer
			for _, l := range win.Layers {
				if l.Kind == layerKindTiled {
					tiledLayer = l
					break
				}
			}
			if tiledLayer == nil {
				win.Layers = append([]*WindowLayer{{
					ID:     wl.allocID("layer"),
					Kind:   layerKindTiled,
					Bounds: [4]float32{0, 0, 1, 1},
					Layout: &SplitNode{ID: wl.allocID("leaf"), BlockID: blk.ID},
				}}, win.Layers...)
			} else if tiledLayer.Layout == nil {
				tiledLayer.Layout = &SplitNode{ID: wl.allocID("leaf"), BlockID: blk.ID}
			} else {
				tiledLayer.Layout = &SplitNode{
					ID:        wl.allocID("split"),
					Direction: "horizontal",
					Percent:   50,
					First:     &SplitNode{ID: wl.allocID("leaf"), BlockID: blk.ID},
					Second:    tiledLayer.Layout,
				}
			}
		} else {
			win = wl.addWindow(blockKindAgentChat)
			blk = wl.Blocks[win.FocusedBlockID]
		}
	}
	if blk != nil {
		wl.focusWorkspaceBlock(win, blk.ID)
	}
	return win, blk
}

func (a *app) workspaceChatTarget(preferredBlockID string) (*WorkspaceWindow, *UIBlock) {
	wl := a.ensureLayout()
	win := wl.activeWindow()
	if blk := wl.Blocks[preferredBlockID]; blk != nil && blk.Kind == blockKindAgentChat &&
		!a.isSideChatBlock(blk) && wl.focusWorkspaceBlock(win, blk.ID) {
		return win, blk
	}
	return a.ensureChatTargetInActiveWindow()
}

func (a *app) bindActivePaneToSession(sessionID string) {
	a.bindWorkspaceSession(sessionID, "")
}

func (a *app) bindWorkspaceSession(sessionID, preferredBlockID string) {
	if sess, ok := a.agentFindSession(sessionID); ok && sess.IsHiddenChild() {
		rootID := a.agentRootCompanionParentID(sess.ID)
		parent, found := a.agentFindSession(rootID)
		if !found || parent.IsHiddenChild() || parent.ArchivedAt != nil {
			return
		}
		if blk := a.bindWorkspaceChat(parent.ID, preferredBlockID); blk != nil {
			if sess.IsSubagent() {
				a.agentOpenSubagentPane(sessionID, blk.ID)
			} else {
				a.agentOpenSideChatPane(sessionID, blk.ID)
			}
		} else {
			return
		}
	} else if a.bindWorkspaceChat(sessionID, preferredBlockID) == nil {
		return
	}
	a.enterPhoneThreadView()
	a.recordWorkspaceNav()
	a.syncAgentAttachments()
	a.invalidateAllWindows()
}

func (a *app) bindWorkspaceChat(sessionID, preferredBlockID string) *UIBlock {
	wl := a.ensureLayout()
	activeWin := wl.activeWindow()
	if activeWin == nil {
		return nil
	}
	windows := make([]*WorkspaceWindow, 0, len(wl.Windows))
	windows = append(windows, activeWin)
	for _, w := range wl.Windows {
		if w != activeWin {
			windows = append(windows, w)
		}
	}
	var win, minimizedWin *WorkspaceWindow
	var blk, minimizedBlock *UIBlock
findVisible:
	for _, w := range windows {
		for _, l := range w.Layers {
			var ids []string
			collectLeafBlockIDs(l.Layout, &ids)
			for _, bid := range ids {
				if b := wl.Blocks[bid]; b != nil && b.Kind == blockKindAgentChat && b.SessionID == sessionID {
					if l.Minimized {
						if minimizedBlock == nil {
							minimizedWin, minimizedBlock = w, b
						}
						continue
					}
					win, blk = w, b
					break findVisible
				}
			}
		}
	}
	if blk == nil {
		win, blk = minimizedWin, minimizedBlock
	}
	switched := blk == nil
	if switched {
		_, blk = a.workspaceChatTarget(preferredBlockID)
		if blk == nil {
			return nil
		}
		a.switchBlockSession(blk, sessionID)
	} else {
		wl.focusWorkspaceBlock(win, blk.ID)
	}
	if a.agent.sidebarShelves.keepActiveUnreadSessionID != "" && a.agent.sidebarShelves.keepActiveUnreadSessionID != sessionID {
		a.agent.sidebarShelves.keepActiveUnreadSessionID = ""
	}
	if sess, ok := a.agentFindSession(sessionID); ok {
		if switched {
			a.recordDiag("session", "selected", map[string]any{
				"session_id": sess.ID,
				"thread_id":  sess.ActiveNativeThreadID(),
				"block_id":   blk.ID,
				"status":     sess.Status,
			})
		}
		if sess.HasUnread {
			a.agentMarkSessionRead(sessionID)
		}
		a.agentEnsureProjectRevealed(sess.ProjectID)
		a.agent.sidebarSearch.selectedProjectID = sess.ProjectID
		a.agent.sidebarSearch.selectedProjectAuto = false
	}
	return blk
}

func (a *app) applyCodexStatus(serverID string, st agentsvc.DaemonStatus) {
	sid := normalizeServerID(serverID)
	now := time.Now()
	if sid == localServerID {
		if len(st.Models) == 0 && st.Error != "" && len(a.agent.providerStat.daemon.Models) > 0 {
			st.Models = a.agent.providerStat.daemon.Models
		}
		a.agent.providerStat.daemonErr = ""
		a.agent.providerStat.daemon = st
		a.agent.providerStat.daemonLoaded = true
		a.agent.providerStat.daemonLoading = false
		a.agent.providerStat.daemonUpdatedAt = now
		return
	}
	a.gw.mu.Lock()
	if cur := a.gw.nodes[sid]; cur != nil {
		if len(st.Models) == 0 && st.Error != "" && len(cur.providers.daemonStatus.Models) > 0 {
			st.Models = cur.providers.daemonStatus.Models
		}
		cur.providers.daemonStatus = st
		cur.providers.daemonLoaded = true
		cur.providers.daemonLoading = false
		cur.providers.daemonUpdatedAt = now
	}
	a.gw.mu.Unlock()
}

func (a *app) codexStatusForServer(serverID string) (agentsvc.DaemonStatus, bool) {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return a.agent.providerStat.daemon, a.agent.providerStat.daemonLoaded || len(a.agent.providerStat.daemon.Models) > 0
	}
	a.gw.mu.RLock()
	defer a.gw.mu.RUnlock()
	if cur := a.gw.nodes[sid]; cur != nil {
		return cur.providers.daemonStatus, cur.providers.daemonLoaded || len(cur.providers.daemonStatus.Models) > 0
	}
	return agentsvc.DaemonStatus{}, false
}

func (a *app) codexLoadingForServer(serverID string) bool {
	sid := normalizeServerID(serverID)
	if sid == localServerID {
		return a.agent.providerStat.daemonLoading
	}
	a.gw.mu.RLock()
	defer a.gw.mu.RUnlock()
	if cur := a.gw.nodes[sid]; cur != nil {
		return cur.providers.daemonLoading
	}
	return false
}

func (a *app) codexStatusStaleForServer(serverID string, maxAge time.Duration) bool {
	sid := normalizeServerID(serverID)
	var updatedAt time.Time
	if sid == localServerID {
		updatedAt = a.agent.providerStat.daemonUpdatedAt
	} else {
		a.gw.mu.RLock()
		if cur := a.gw.nodes[sid]; cur != nil {
			updatedAt = cur.providers.daemonUpdatedAt
		}
		a.gw.mu.RUnlock()
	}
	return updatedAt.IsZero() || time.Since(updatedAt) >= maxAge
}

func (a *app) refreshCodexStatusAsync() {
	a.refreshCodexStatusForServerAsync(localServerID)
}

// ensureModelCatalogsForServerAsync refreshes missing or stale engine model
// catalogs for serverID on demand (when selecting a remote project/session,
// opening the model picker, or reconnecting an active pane's peer).
func (a *app) ensureModelCatalogsForServerAsync(serverID string) {
	sid := normalizeServerID(serverID)
	if !a.hasControlBackendFor(sid) {
		return
	}
	if cxSt, ok := a.codexStatusForServer(sid); !ok || len(cxSt.Models) == 0 || a.codexStatusStaleForServer(sid, 60*time.Second) {
		a.refreshCodexStatusForServerAsync(sid)
	}
	if agySt, ok := a.antigravityStatusForServer(sid); !ok || !agySt.Account.SignedIn || len(agySt.Models) == 0 || a.antigravityStatusStaleForServer(sid, 60*time.Second) {
		a.refreshAntigravityStatusForServerAsync(sid)
	}
	if clSt, ok := a.claudeStatusForServer(sid); !ok || !clSt.Probed || len(clSt.Models) == 0 {
		a.refreshClaudeStatusForServerAsync(sid, false)
	}
	if sid != localServerID {
		a.ensureNodeConfigLoadedAsync(sid, false)
		a.ensureExtCLIMaps()
		if !a.agent.binExtB.extBinariesServerLoaded[sid] {
			a.refreshExternalCLIBinariesForServerAsync(sid)
		}
	}
}

// ensureModelCatalogForScopeAsync triggers a targeted catalog refresh when the
// user switches to an agent tab or Favorites inside the model picker.
func (a *app) ensureModelCatalogForScopeAsync(serverID, scope string) {
	sid := normalizeServerID(serverID)
	if !a.hasControlBackendFor(sid) {
		return
	}
	switch scope {
	case "", composerScopeFavorites:
		a.ensureModelCatalogsForServerAsync(sid)
	case composerScopeOrchestration:
		return
	case agentsvc.EngineCodex:
		if cxSt, ok := a.codexStatusForServer(sid); !ok || len(cxSt.Models) == 0 || a.codexStatusStaleForServer(sid, 60*time.Second) {
			a.refreshCodexStatusForServerAsync(sid)
		}
	case agentsvc.EngineAntigravity:
		if agySt, ok := a.antigravityStatusForServer(sid); !ok || !agySt.Account.SignedIn || len(agySt.Models) == 0 || a.antigravityStatusStaleForServer(sid, 60*time.Second) {
			a.refreshAntigravityStatusForServerAsync(sid)
		}
	case agentsvc.EngineClaude:
		if clSt, ok := a.claudeStatusForServer(sid); !ok || !clSt.Probed || len(clSt.Models) == 0 {
			a.refreshClaudeStatusForServerAsync(sid, false)
		}
	default:
		if isSecondaryOptionalCLIDriver(scope) {
			a.ensureExtCLIMaps()
			if sid != localServerID && !a.agent.binExtB.extBinariesServerLoaded[sid] {
				a.refreshExternalCLIBinariesForServerAsync(sid)
			}
			key := a.externalEngineModelsKey(sid, scope)
			if !a.agent.binExtB.extModelsLoaded[key] && !a.agent.binExtB.extModelsLoading[key] {
				a.refreshExternalEngineModelsAsync(sid, scope, false)
			}
		}
	}
}

func (a *app) hasOpenPaneForServer(serverID string) bool {
	sid := normalizeServerID(serverID)
	if a == nil || a.layout == nil {
		return false
	}
	for _, blk := range a.layout.Blocks {
		if blk == nil || blk.Kind != blockKindAgentChat {
			continue
		}
		if a.blockWorkspaceServerID(blk) == sid {
			return true
		}
		if proj, ok := a.agentPaneProject(blk); ok && proj.ID != "" {
			if psid, _ := splitServerEntityID(proj.ID); psid == sid {
				return true
			}
		}
	}
	return false
}

func (a *app) ensureModelCatalogsForOpenPanes() {
	if a == nil {
		return
	}
	seen := make(map[string]bool)
	checkSID := func(sid string) {
		norm := normalizeServerID(sid)
		if norm == localServerID || seen[norm] {
			return
		}
		seen[norm] = true
		a.ensureModelCatalogsForServerAsync(norm)
	}
	if a.layout != nil {
		for _, blk := range a.layout.Blocks {
			if blk == nil || blk.Kind != blockKindAgentChat {
				continue
			}
			checkSID(a.blockWorkspaceServerID(blk))
			if proj, ok := a.agentPaneProject(blk); ok && proj.ID != "" {
				psid, _ := splitServerEntityID(proj.ID)
				checkSID(psid)
			}
		}
	}
	if pid := a.agent.sidebarSearch.selectedProjectID; pid != "" && !a.agent.sidebarSearch.selectedProjectAuto {
		psid, _ := splitServerEntityID(pid)
		checkSID(psid)
	}
}

func (a *app) refreshCodexStatusForServerAsync(serverID string) {
	sid := normalizeServerID(serverID)
	if !a.hasControlBackendFor(sid) {
		return
	}
	alreadyHasModels := false
	if sid == localServerID {
		if a.agent.providerStat.daemonLoading {
			return
		}
		alreadyHasModels = len(a.agent.providerStat.daemon.Models) > 0
		a.agent.providerStat.daemonLoading = true
	} else {
		a.gw.mu.Lock()
		cur := a.gw.nodes[sid]
		if cur == nil || cur.providers.daemonLoading {
			a.gw.mu.Unlock()
			return
		}
		alreadyHasModels = len(cur.providers.daemonStatus.Models) > 0
		cur.providers.daemonLoading = true
		a.gw.mu.Unlock()
	}
	gen := a.serverGenFor(sid)
	cachedTimeout := 3 * time.Second
	liveTimeout := 12 * time.Second
	if sid != localServerID {
		cachedTimeout = 8 * time.Second
		liveTimeout = 25 * time.Second
	}
	a.runAgentRPC(func() {
		// Stage 1 (SWR fast path): fetch disk/memory cached Codex models immediately
		// without waiting for codex app-server cold startup when client has no models yet.
		if !alreadyHasModels {
			fastCtx, fastCancel := context.WithTimeout(context.Background(), cachedTimeout)
			var cachedSnap agentsvc.ProviderStatusSnapshot
			_, cacheErr := a.callServerNode(fastCtx, sid, "provider.status", map[string]any{
				"driver": agentsvc.EngineCodex,
				"cached": true,
			}, &cachedSnap)
			fastCancel()
			cached, _ := agentsvc.DecodeProviderStatusDetail[agentsvc.DaemonStatus](cachedSnap)
			if cacheErr == nil && len(cached.Models) > 0 {
				snap := cached
				applyCached := func() {
					if a.serverGenFor(sid) != gen {
						return
					}
					if sid == localServerID {
						if len(a.agent.providerStat.daemon.Models) == 0 {
							a.agent.providerStat.daemon = snap
							a.agent.providerStat.daemonLoaded = true
						}
					} else {
						a.gw.mu.Lock()
						if cur := a.gw.nodes[sid]; cur != nil && len(cur.providers.daemonStatus.Models) == 0 {
							cur.providers.daemonStatus = snap
							cur.providers.daemonLoaded = true
						}
						a.gw.mu.Unlock()
					}
					a.invalidateAllWindows()
				}
				if a.winLifecycle.runtimeReady {
					mygo.RunOnMain(applyCached)
				} else {
					applyCached()
				}
			}
		}

		// Stage 2: live provider.status refresh for Codex.
		ctx, cancel := context.WithTimeout(context.Background(), liveTimeout)
		defer cancel()
		var liveSnap agentsvc.ProviderStatusSnapshot
		_, err := a.callServerNode(ctx, sid, "provider.status", map[string]any{
			"driver": agentsvc.EngineCodex,
		}, &liveSnap)
		st, _ := agentsvc.DecodeProviderStatusDetail[agentsvc.DaemonStatus](liveSnap)
		apply := func() {
			if a.serverGenFor(sid) != gen {
				if sid != localServerID {
					a.gw.mu.Lock()
					if cur := a.gw.nodes[sid]; cur != nil {
						cur.providers.daemonLoading = false
					}
					a.gw.mu.Unlock()
				}
				return
			}
			if sid == localServerID {
				a.agent.providerStat.daemonLoading = false
				if err != nil {
					a.agent.providerStat.daemonErr = err.Error()
				} else {
					a.applyCodexStatus(sid, st)
				}
			} else {
				a.gw.mu.Lock()
				if cur := a.gw.nodes[sid]; cur != nil {
					cur.providers.daemonLoading = false
				}
				a.gw.mu.Unlock()
				if err == nil {
					a.applyCodexStatus(sid, st)
				}
			}
			a.invalidateAllWindows()
		}
		if a.winLifecycle.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	})
}
