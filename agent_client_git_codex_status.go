package main

import (
	"kong/internal/ui/kit"
	"context"
	"github.com/egoist/mygo"
	"io"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/kongrpc"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

func (a *app) agentPaneProject(blk *UIBlock) (agentproto.Project, bool) {
	if blk != nil && blk.Kind != blockKindAgentChat {
		return agentproto.Project{}, false
	}
	if blk != nil && blk.SessionID != "" {
		if sess, ok := a.agentFindSession(blk.SessionID); ok {
			if proj, ok := a.agentFindProject(sess.ProjectID); ok {
				return proj, true
			}
		}
	}
	if kit.IsDraftSideChatBlock(blk) {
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
	if a.agent.sidebarSearch.SelectedProjectID != "" {
		if proj, ok := a.agentFindProject(a.agent.sidebarSearch.SelectedProjectID); ok {
			return proj, true
		}
	}
	return a.agentDefaultProject()
}

func (a *app) pinOtherUnboundPaneProjects(exceptBlockID string) {
	wl := a.wsCtrl().EnsureLayout()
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
		if blk := a.wsCtrl().EnsureLayout().Blocks[blockID]; blk != nil && blk.Kind == blockKindAgentChat {
			if cur, ok := a.agentPaneProject(blk); ok {
				prevProjID = cur.ID
			}
		}
	}
	projSID, _ := splitServerEntityID(projectID)
	a.ensureModelCatalogsForServerAsync(projSID)
	a.gw.Mu.Lock()
	// Switch the sidebar's active project cleanly.
	a.gw.Mu.Unlock()
	a.pinOtherUnboundPaneProjects(blockID)
	a.agent.sidebarSearch.SelectedProjectID = projectID
	a.agent.sidebarSearch.SelectedProjectAuto = false
	a.gwMgr().SetRememberedNewSessionProjectID(projectID)
	delete(a.agent.collapsedProjects, projectID)
	if blockID != "" {
		pv := a.agent.ensurePaneView(blockID)
		if prevProjID != projectID {
			pv.pickerUI.modelPickerScope = ""
			pv.pickerUI.modelPickerFavOnly = false
			pv.pickerUI.modelPickerExpanded = false
			pv.pickerUI.modelPickerQuery = ""
		}
		blk := a.wsCtrl().EnsureLayout().Blocks[blockID]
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
			atts := agentchat.CloneStrings(pv.attachments)
			media := agentchat.CloneMedia(pv.media)
			skills := agentchat.CloneSkills(pv.selectedSkills)
			mentions := agentchat.CloneMentions(pv.mentions)
			reqActiveID := pv.reqDeck.reqActiveID
			reqQuestionIdx := pv.reqDeck.reqQuestionIdx
			reqScopeSession := pv.reqDeck.reqScopeSession
			reqDraftAnswers := agentchat.CloneStringSliceMap(pv.reqDeck.reqDraftAnswers)
			reqOtherSelected := agentchat.CloneBoolMap(pv.reqDeck.reqOtherSelected)
			reqOtherText := agentchat.CloneStringMap(pv.reqDeck.reqOtherText)
			reqMultiSelect := agentchat.CloneBoolMap(pv.reqDeck.reqMultiSelect)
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
					a.clearPersistedComposerDraftByKey(agentchat.UnboundDraftKey(oldProjID))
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

func (a *app) agentGitBranchForProject(proj agentproto.Project) (string, bool) {
	sid, _ := splitServerEntityID(proj.ID)
	return a.agentGitBranchForServer(sid, proj.RootPath)
}

// agentCachedGitBranchForProject resolves local branches directly from .git/HEAD
// without spawning subprocesses, and returns only the cached branch for remote
// projects so sidebar lists never trigger background fs.git_info storms.
func (a *app) agentCachedGitBranchForProject(proj agentproto.Project) (string, bool) {
	sid, _ := splitServerEntityID(proj.ID)
	cleanRoot := strings.TrimSpace(proj.RootPath)
	if cleanRoot == "" {
		return "", false
	}
	normSID := normalizeServerID(sid)
	if !a.gwMgr().UsesGatewayFS(normSID) {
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
	remoteFS := a.gwMgr().UsesGatewayFS(sid)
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
	if remoteFS && !a.gwMgr().HasControlBackendFor(sid) {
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
		gen := a.gwMgr().ServerGenFor(sid)
		run := func(target, key string) {
			var branch string
			var isRepo bool
			var fetchErr error
			if remoteFS || a.gwMgr().HasControlBackendFor(sid) {
				if a.gwMgr().HasControlBackendFor(sid) {
					ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
					var info kongrpc.FSGitInfoOutput
					_, err := a.gwMgr().CallServerNode(ctx, sid, "fs.git_info", kongrpc.FSGitInfoInput{Path: target, BranchOnly: true}, &info)
					cancel()
					if err == nil {
						branch = info.Branch
						isRepo = info.IsRepo
					} else {
						fetchErr = err
					}
				} else {
					fetchErr = hostNotConnectedError{ServerID: sid}
				}
			} else {
				branch, isRepo = resolveGitBranchFromDisk(target)
			}
			finish := func() {
				if a.agent.statCaches.gitBranchCache == nil {
					a.agent.statCaches.gitBranchCache = make(map[string]*agentGitBranchEntry)
				}
				if remoteFS && a.gwMgr().ServerGenFor(sid) != gen {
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
	wl := a.wsCtrl().EnsureLayout()
	for _, id := range kit.LeafBlockIDsInWindow(win) {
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
	return a.wsCtrl().OwningChatBlockInWindow(win, a.wsCtrl().EnsureLayout().Blocks[win.FocusedBlockID])
}

func (a *app) isSideChatBlock(blk *UIBlock) bool {
	return a.wsCtrl().IsCompanionBlock(blk)
}

func (a *app) ensureChatTargetInActiveWindow() (*WorkspaceWindow, *UIBlock) {
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	if win == nil {
		return nil, nil
	}
	if chat := a.focusedWorkspaceChat(win); chat != nil {
		if wl.FocusWorkspaceBlock(win, chat.ID) {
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
			kit.CollectLeafBlockIDs(l.Layout, &ids)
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
		a.explorer().DestroyFilePreviewPane(blk.ID)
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
		for _, id := range kit.LeafBlockIDsInWindow(win) {
			if b := wl.Blocks[id]; b != nil && b.Kind == blockKindTerminal && b.AgentSessionID != "" {
				orphanSessID = b.AgentSessionID
				break
			}
		}
		if orphanSessID != "" {
			blk = wl.CreateBlock(blockKindAgentChat)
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
					ID:     wl.AllocID("layer"),
					Kind:   layerKindTiled,
					Bounds: [4]float32{0, 0, 1, 1},
					Layout: &SplitNode{ID: wl.AllocID("leaf"), BlockID: blk.ID},
				}}, win.Layers...)
			} else if tiledLayer.Layout == nil {
				tiledLayer.Layout = &SplitNode{ID: wl.AllocID("leaf"), BlockID: blk.ID}
			} else {
				tiledLayer.Layout = &SplitNode{
					ID:        wl.AllocID("split"),
					Direction: "horizontal",
					Percent:   50,
					First:     &SplitNode{ID: wl.AllocID("leaf"), BlockID: blk.ID},
					Second:    tiledLayer.Layout,
				}
			}
		} else {
			win = wl.AddWindow(blockKindAgentChat)
			blk = wl.Blocks[win.FocusedBlockID]
		}
	}
	if blk != nil {
		wl.FocusWorkspaceBlock(win, blk.ID)
	}
	return win, blk
}

func (a *app) workspaceChatTarget(preferredBlockID string) (*WorkspaceWindow, *UIBlock) {
	wl := a.wsCtrl().EnsureLayout()
	win := wl.ActiveWindow()
	if blk := wl.Blocks[preferredBlockID]; blk != nil && blk.Kind == blockKindAgentChat &&
		!a.isSideChatBlock(blk) && wl.FocusWorkspaceBlock(win, blk.ID) {
		return win, blk
	}
	return a.ensureChatTargetInActiveWindow()
}

func (a *app) bindActivePaneToSession(sessionID string) {
	a.bindWorkspaceSession(sessionID, "")
}

func (a *app) bindWorkspaceSession(sessionID, preferredBlockID string) {
	if sess, ok := a.agentFindSession(sessionID); ok && sess.IsHiddenChild() {
		rootID := a.companion().RootCompanionParentID(sess.ID)
		parent, found := a.agentFindSession(rootID)
		if !found || parent.IsHiddenChild() || parent.ArchivedAt != nil {
			return
		}
		if blk := a.bindWorkspaceChat(parent.ID, preferredBlockID); blk != nil {
			if sess.IsSubagent() {
				a.companion().OpenSubagentPane(sessionID, blk.ID)
			} else {
				a.companion().OpenSideChatPane(sessionID, blk.ID)
			}
		} else {
			return
		}
	} else if a.bindWorkspaceChat(sessionID, preferredBlockID) == nil {
		return
	}
	a.wsCtrl().EnterPhoneThreadView()
	a.recordWorkspaceNav()
	a.syncAgentAttachments()
	a.invalidateAllWindows()
}

func (a *app) bindWorkspaceChat(sessionID, preferredBlockID string) *UIBlock {
	wl := a.wsCtrl().EnsureLayout()
	activeWin := wl.ActiveWindow()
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
			kit.CollectLeafBlockIDs(l.Layout, &ids)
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
		wl.FocusWorkspaceBlock(win, blk.ID)
	}
	if a.agent.sidebarShelves.KeepActiveUnreadSessionID != "" && a.agent.sidebarShelves.KeepActiveUnreadSessionID != sessionID {
		a.agent.sidebarShelves.KeepActiveUnreadSessionID = ""
	}
	if sess, ok := a.agentFindSession(sessionID); ok {
		if switched {
			a.shell().RecordDiag("session", "selected", map[string]any{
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
		a.agent.sidebarSearch.SelectedProjectID = sess.ProjectID
		a.agent.sidebarSearch.SelectedProjectAuto = false
	}
	return blk
}
