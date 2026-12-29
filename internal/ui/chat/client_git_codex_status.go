package chat

import (
	"context"
	"github.com/egoist/mygo"
	"io"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/client/gateway"
	"kong/internal/kongrpc"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

func (a *Controller) AgentPaneProject(blk *kit.UIBlock) (agentproto.Project, bool) {
	if blk != nil && blk.Kind != kit.BlockKindAgentChat {
		return agentproto.Project{}, false
	}
	if blk != nil && blk.RoomID != "" {
		if e, ok := a.Host.Rooms().Room(blk.RoomID); ok {
			return a.AgentFindProject(e.ProjectID)
		}
		return agentproto.Project{}, false
	}
	if blk != nil && blk.SessionID != "" {
		if sess, ok := a.AgentFindSession(blk.SessionID); ok {
			if proj, ok := a.AgentFindProject(sess.ProjectID); ok {
				return proj, true
			}
		}
	}
	if kit.IsDraftSideChatBlock(blk) {
		if parent, ok := a.AgentFindSession(blk.OwnerSessionID); ok {
			if proj, ok := a.AgentFindProject(parent.ProjectID); ok {
				return proj, true
			}
		}
	}
	if blk != nil {
		if pv := a.State.Panes[blk.ID]; pv != nil && pv.TargetProjectID != "" {
			if proj, ok := a.AgentFindProject(pv.TargetProjectID); ok && a.takesNewSessions(proj) {
				return proj, true
			}
		}
		if kit.IsWorkbenchDockedChatBlock(blk) || blk.WorkbenchKey != "" || blk.WorkbenchMode != "" {
			if blk.ProjectID != "" {
				if proj, ok := a.AgentFindProject(blk.ProjectID); ok && a.takesNewSessions(proj) {
					return proj, true
				}
			}
			if root := strings.TrimSpace(blk.ExplorerRoot); root != "" && root != "~" {
				if proj, ok := a.AgentMatchProjectByRoot(kit.ServerIDForBlock(blk), root); ok {
					return proj, true
				}
			}
			return agentproto.Project{}, false
		}
	}
	if a.State.SidebarSearch.SelectedProjectID != "" {
		if proj, ok := a.AgentFindProject(a.State.SidebarSearch.SelectedProjectID); ok && a.takesNewSessions(proj) {
			return proj, true
		}
	}
	return a.AgentDefaultProject()
}

func (a *Controller) AgentMatchProjectByRoot(serverID, rootPath string) (agentproto.Project, bool) {
	sid := kit.NormalizeServerID(serverID)
	clean := kit.CleanWorkbenchRoot(sid, rootPath)
	if clean == "" || clean == "~" {
		return agentproto.Project{}, false
	}
	for _, p := range a.AgentUserProjects() {
		pSID, _ := kit.SplitServerEntityID(p.ID)
		if kit.NormalizeServerID(pSID) == sid && kit.CleanWorkbenchRoot(sid, p.RootPath) == clean {
			return p, true
		}
	}
	return agentproto.Project{}, false
}

// takesNewSessions reports whether a new session can start in proj: in Kong's
// Creation workspace only where that mode is on, and never in the folder the
// bots share or in one whose computer this app does not know.
func (a *Controller) takesNewSessions(proj agentproto.Project) bool {
	return !proj.IsBotWorkspace() && !proj.IsElsewhere() && (!proj.IsCreation() || a.creationEnabledForProject(proj.ID))
}

func (a *Controller) pinOtherUnboundPaneProjects(exceptBlockID string) {
	wl := a.Host.EnsureLayout()
	for id, blk := range wl.Blocks {
		if id == exceptBlockID || blk == nil || blk.Kind != kit.BlockKindAgentChat || blk.SessionID != "" {
			continue
		}
		pv := a.State.EnsurePaneView(id)
		if pv.TargetProjectID == "" {
			if cur, ok := a.AgentPaneProject(blk); ok {
				pv.TargetProjectID = cur.ID
			}
		}
	}
}

// noteProjectUsed records a project the user worked in; a bot's own folder is
// not one the user picks.
func (a *Controller) noteProjectUsed(projectID string) {
	if proj, ok := a.AgentFindProject(projectID); ok && !proj.IsBotWorkspace() {
		a.Host.ProjectUsed(proj.ID)
	}
}

func (a *Controller) AgentSelectProjectForPane(blockID, projectID string) {
	if projectID == "" {
		return
	}
	if _, ok := a.AgentFindProject(projectID); !ok {
		return
	}
	var prevProjID string
	if blockID != "" {
		if blk := a.Host.EnsureLayout().Blocks[blockID]; blk != nil && blk.Kind == kit.BlockKindAgentChat {
			if cur, ok := a.AgentPaneProject(blk); ok {
				prevProjID = cur.ID
			}
		}
	}
	projSID, _ := kit.SplitServerEntityID(projectID)
	a.EnsureModelCatalogsForServerAsync(projSID)
	a.gw.Mu.Lock()
	// Switch the sidebar's active project cleanly.
	a.gw.Mu.Unlock()
	a.pinOtherUnboundPaneProjects(blockID)
	a.State.SidebarSearch.SelectedProjectID = projectID
	a.State.SidebarSearch.SelectedProjectAuto = false
	a.gwMgr.SetRememberedNewSessionProjectID(projectID)
	// The project switched away from was in use until now, so the picker's
	// Recent list puts it right behind the picked one.
	if prevProjID != "" && prevProjID != projectID {
		a.noteProjectUsed(prevProjID)
	}
	a.noteProjectUsed(projectID)
	delete(a.State.CollapsedProjects, projectID)
	if blockID != "" {
		pv := a.State.EnsurePaneView(blockID)
		if prevProjID != projectID {
			pv.PickerUI.ModelPickerScope = ""
			pv.PickerUI.modelPickerFavOnly = false
			pv.PickerUI.modelPickerExpanded = false
			pv.PickerUI.ModelPickerQuery = ""
		}
		blk := a.Host.EnsureLayout().Blocks[blockID]
		flow := a.flowToTake(blk, pv)
		pv.Flow = flow
		needDraftSwitch := false
		if blk != nil && blk.Kind == kit.BlockKindAgentChat {
			if blk.SessionID != "" {
				if sess, ok := a.AgentFindSession(blk.SessionID); !ok || sess.ProjectID != projectID {
					needDraftSwitch = true
				}
			} else if pv.TargetProjectID != "" && pv.TargetProjectID != projectID {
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
			draft := pv.Draft
			draftSandbox := ""
			if wasDraft {
				draftSandbox = pv.PickerUI.SandboxOverride
			}
			atts := agentchat.CloneStrings(pv.Attachments)
			media := agentchat.CloneMedia(pv.Media)
			skills := agentchat.CloneSkills(pv.SelectedSkills)
			mentions := agentchat.CloneMentions(pv.Mentions)
			reqActiveID := pv.ReqDeck.ReqActiveID
			reqQuestionIdx := pv.ReqDeck.ReqQuestionIdx
			reqScopeSession := pv.ReqDeck.reqScopeSession
			reqDraftAnswers := agentchat.CloneStringSliceMap(pv.ReqDeck.ReqDraftAnswers)
			reqOtherSelected := agentchat.CloneBoolMap(pv.ReqDeck.ReqOtherSelected)
			reqOtherText := agentchat.CloneStringMap(pv.ReqDeck.ReqOtherText)
			reqMultiSelect := agentchat.CloneBoolMap(pv.ReqDeck.ReqMultiSelect)
			pv.Flow = FlowDraft{}
			a.SwitchChatBlockToDraft(blk, projectID)
			if hasCarried || flow.On {
				pv.Flow = flow
			}
			if hasCarried {
				pv.Draft = draft
				pv.PickerUI.SandboxOverride = draftSandbox
				pv.Attachments = atts
				pv.Media = media
				pv.SelectedSkills = skills
				pv.Mentions = mentions
				pv.ReqDeck.ReqActiveID = reqActiveID
				pv.ReqDeck.ReqQuestionIdx = reqQuestionIdx
				pv.ReqDeck.reqScopeSession = reqScopeSession
				pv.ReqDeck.ReqDraftAnswers = reqDraftAnswers
				pv.ReqDeck.ReqOtherSelected = reqOtherSelected
				pv.ReqDeck.ReqOtherText = reqOtherText
				pv.ReqDeck.ReqMultiSelect = reqMultiSelect
				if wasDraft && oldProjID != projectID {
					a.clearPersistedComposerDraftByKey(agentchat.UnboundDraftKey(oldProjID))
				}
				a.SavePersistedPaneDraft(blk, pv, projectID)
			} else if draftSandbox != "" {
				pv.PickerUI.SandboxOverride = draftSandbox
			}
			a.SyncAgentAttachments()
		}
		pv.TargetProjectID = projectID
	}
	a.Host.InvalidateAllWindows()
	a.RecordWorkspaceNav()
}

func (a *Controller) GitBranchCacheRev() uint64 {
	if a == nil {
		return 0
	}
	return a.State.StatCaches.GitBranchCacheRev
}

func (a *Controller) AgentGitBranchForProject(proj agentproto.Project) (string, bool) {
	sid, _ := kit.SplitServerEntityID(proj.ID)
	return a.agentGitBranchForServer(sid, proj.RootPath)
}

// AgentProjectLacksGit reports whether a project is known to be no Git
// repository. While its computer has not answered yet, it is not.
func (a *Controller) AgentProjectLacksGit(proj agentproto.Project) bool {
	sid, _ := kit.SplitServerEntityID(proj.ID)
	if _, isRepo := a.agentGitBranchForServer(sid, proj.RootPath); isRepo {
		return false
	}
	entry := a.State.StatCaches.GitBranchCache[kit.QualifyServerEntityID(pathfmt.NormalizeServerID(sid), kit.CleanRemoteOrLocalPath(strings.TrimSpace(proj.RootPath)))]
	return entry != nil && !entry.CheckedAt.IsZero() && entry.FailCount == 0
}

// agentCachedGitBranchForProject resolves local branches directly from .git/HEAD
// without spawning subprocesses, and returns only the cached branch for remote
// projects so sidebar lists never trigger background fs.git_info storms.
func (a *Controller) AgentCachedGitBranchForProject(proj agentproto.Project) (string, bool) {
	sid, _ := kit.SplitServerEntityID(proj.ID)
	cleanRoot := strings.TrimSpace(proj.RootPath)
	if cleanRoot == "" {
		return "", false
	}
	normSID := pathfmt.NormalizeServerID(sid)
	if !a.gwMgr.UsesGatewayFS(normSID) {
		return a.agentGitBranchForServer(normSID, cleanRoot)
	}
	if a.State.StatCaches.GitBranchCache == nil {
		return "", false
	}
	if entry := a.State.StatCaches.GitBranchCache[kit.QualifyServerEntityID(normSID, kit.CleanRemoteOrLocalPath(cleanRoot))]; entry != nil {
		return entry.Branch, entry.IsRepo
	}
	return "", false
}

func (a *Controller) agentGitBranchForServer(serverID, rootPath string) (string, bool) {
	cleanRoot := strings.TrimSpace(rootPath)
	if cleanRoot == "" {
		return "", false
	}
	sid := pathfmt.NormalizeServerID(serverID)
	remoteFS := a.gwMgr.UsesGatewayFS(sid)
	cacheKey := kit.QualifyServerEntityID(sid, kit.CleanRemoteOrLocalPath(cleanRoot))
	if a.State.StatCaches.GitBranchCache == nil {
		a.State.StatCaches.GitBranchCache = make(map[string]*AgentGitBranchEntry)
	}
	entry := a.State.StatCaches.GitBranchCache[cacheKey]
	now := time.Now()
	if entry != nil {
		if !entry.NextCheckAt.IsZero() && now.Before(entry.NextCheckAt) {
			return entry.Branch, entry.IsRepo
		}
		ttl := 5 * time.Second
		if remoteFS {
			ttl = 60 * time.Second
		}
		if entry.NextCheckAt.IsZero() && !entry.CheckedAt.IsZero() && now.Sub(entry.CheckedAt) < ttl {
			return entry.Branch, entry.IsRepo
		}
	}
	if !a.Host.RuntimeReady() && !remoteFS {
		branch, isRepo := ResolveGitBranchFromDisk(cleanRoot)
		a.State.StatCaches.GitBranchCache[cacheKey] = &AgentGitBranchEntry{
			Branch:      branch,
			IsRepo:      isRepo,
			CheckedAt:   now,
			NextCheckAt: now.Add(5 * time.Second),
		}
		return branch, isRepo
	}
	if remoteFS && !a.gwMgr.HasControlBackendFor(sid) {
		if entry != nil {
			return entry.Branch, entry.IsRepo
		}
		return "", false
	}
	if entry == nil {
		entry = &AgentGitBranchEntry{}
		a.State.StatCaches.GitBranchCache[cacheKey] = entry
	}
	if !entry.loading {
		entry.loading = true
		asked := entry
		gen := a.gwMgr.ServerGenFor(sid)
		run := func(target, key string) {
			var branch string
			var isRepo bool
			var fetchErr error
			if remoteFS || a.gwMgr.HasControlBackendFor(sid) {
				if a.gwMgr.HasControlBackendFor(sid) {
					ctx := context.Background()
					var info kongrpc.FSGitInfoOutput
					err := a.gwMgr.CallServerNode(ctx, sid, "fs.git_info", kongrpc.FSGitInfoInput{Path: target, BranchOnly: true}, &info)
					if err == nil {
						branch = info.Branch
						isRepo = info.IsRepo
					} else {
						fetchErr = err
					}
				} else {
					fetchErr = gateway.HostNotConnectedError{ServerID: sid}
				}
			} else {
				branch, isRepo = ResolveGitBranchFromDisk(target)
			}
			finish := func() {
				if a.State.StatCaches.GitBranchCache == nil {
					a.State.StatCaches.GitBranchCache = make(map[string]*AgentGitBranchEntry)
				}
				if remoteFS && a.gwMgr.ServerGenFor(sid) != gen {
					if cur := a.State.StatCaches.GitBranchCache[key]; cur != nil {
						cur.loading = false
					}
					return
				}
				doneAt := time.Now()
				prev := a.State.StatCaches.GitBranchCache[key]
				if prev != asked {
					return // something newer is known, or the project changed since the question
				}
				if remoteFS && fetchErr != nil {
					fails := 1
					prevBranch := ""
					prevRepo := false
					if prev != nil {
						fails = prev.FailCount + 1
						prevBranch = prev.Branch
						prevRepo = prev.IsRepo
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
					a.State.StatCaches.GitBranchCache[key] = &AgentGitBranchEntry{
						Branch:      prevBranch,
						IsRepo:      prevRepo,
						CheckedAt:   doneAt,
						NextCheckAt: doneAt.Add(backoff),
						FailCount:   fails,
						loading:     false,
					}
					return
				}
				hadResult := prev != nil && !prev.CheckedAt.IsZero()
				changed := (hadResult && (prev.Branch != branch || prev.IsRepo != isRepo)) || (!hadResult && isRepo)
				nextTTL := 5 * time.Second
				if remoteFS {
					nextTTL = 60 * time.Second
				}
				a.State.StatCaches.GitBranchCache[key] = &AgentGitBranchEntry{
					Branch:      branch,
					IsRepo:      isRepo,
					CheckedAt:   doneAt,
					NextCheckAt: doneAt.Add(nextTTL),
					FailCount:   0,
					loading:     false,
				}
				if changed {
					a.State.StatCaches.GitBranchCacheRev++
				}
				if changed || !hadResult {
					a.Host.InvalidateAllWindows()
				}
			}
			if a.Host.RuntimeReady() {
				mygo.RunOnMain(finish)
			} else {
				finish()
			}
		}
		if a.Host.RuntimeReady() {
			go run(cleanRoot, cacheKey)
		} else {
			run(cleanRoot, cacheKey)
			if updated := a.State.StatCaches.GitBranchCache[cacheKey]; updated != nil {
				entry = updated
			}
		}
	}
	return entry.Branch, entry.IsRepo
}

func ResolveGitBranchFromDisk(rootPath string) (string, bool) {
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

func (a *Controller) ChatBlockForSessionInWindow(win *kit.WorkspaceWindow, sessionID string) *kit.UIBlock {
	if sessionID == "" {
		return nil
	}
	wl := a.Host.EnsureLayout()
	for _, id := range kit.LeafBlockIDsInWindow(win) {
		if blk := wl.Blocks[id]; blk != nil && blk.Kind == kit.BlockKindAgentChat && blk.SessionID == sessionID {
			return blk
		}
	}
	return nil
}

func (a *Controller) focusedWorkspaceChat(win *kit.WorkspaceWindow) *kit.UIBlock {
	if win == nil {
		return nil
	}
	return a.Host.OwningChatBlockInWindow(win, a.Host.EnsureLayout().Blocks[win.FocusedBlockID])
}

func (a *Controller) isSideChatBlock(blk *kit.UIBlock) bool {
	return a.Host.IsCompanionBlock(blk)
}

func (a *Controller) EnsureChatTargetInActiveWindow() (*kit.WorkspaceWindow, *kit.UIBlock) {
	wl := a.Host.EnsureLayout()
	win := wl.ShowSessions()
	if win == nil {
		return nil, nil
	}
	if chat := a.focusedWorkspaceChat(win); chat != nil {
		if wl.FocusWorkspaceBlock(win, chat.ID) {
			return win, chat
		}
	}
	var blk *kit.UIBlock
	var sideChatFallback *kit.UIBlock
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
				if b.Kind == kit.BlockKindAgentChat && !kit.IsWorkbenchDockedChatBlock(b) {
					if a.isSideChatBlock(b) {
						if sideChatFallback == nil {
							sideChatFallback = b
						}
						continue
					}
					blk = b
					break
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
		if b := wl.Blocks[win.FocusedBlockID]; b != nil && b.Kind == kit.BlockKindAgentChat && !kit.IsWorkbenchDockedChatBlock(b) {
			blk = b
		} else {
			blk = sideChatFallback
		}
	}
	if blk == nil && a.Host.ParkActiveWorkbenchForSessionSwitch(win) {
		if restored := a.PrimaryChatBlockInWindow(win); restored != nil {
			blk = restored
		}
	}
	if blk == nil {
		for _, w := range wl.SessionWindows() {
			if w == win {
				continue
			}
			if chat := a.PrimaryChatBlockInWindow(w); chat != nil {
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
			if b := wl.Blocks[id]; b != nil && b.Kind == kit.BlockKindTerminal && b.AgentSessionID != "" {
				orphanSessID = b.AgentSessionID
				break
			}
		}
		if orphanSessID != "" {
			blk = wl.CreateBlock(kit.BlockKindAgentChat)
			blk.SessionID = orphanSessID
			var tiledLayer *kit.WindowLayer
			for _, l := range win.Layers {
				if l.Kind == kit.LayerKindTiled {
					tiledLayer = l
					break
				}
			}
			if tiledLayer == nil {
				win.Layers = append([]*kit.WindowLayer{{
					ID:     wl.AllocID("layer"),
					Kind:   kit.LayerKindTiled,
					Bounds: [4]float32{0, 0, 1, 1},
					Layout: &kit.SplitNode{ID: wl.AllocID("leaf"), BlockID: blk.ID},
				}}, win.Layers...)
			} else if tiledLayer.Layout == nil {
				tiledLayer.Layout = &kit.SplitNode{ID: wl.AllocID("leaf"), BlockID: blk.ID}
			} else {
				tiledLayer.Layout = &kit.SplitNode{
					ID:        wl.AllocID("split"),
					Direction: "horizontal",
					Percent:   50,
					First:     &kit.SplitNode{ID: wl.AllocID("leaf"), BlockID: blk.ID},
					Second:    tiledLayer.Layout,
				}
			}
		} else {
			win = wl.AddWindow(kit.BlockKindAgentChat)
			blk = wl.Blocks[win.FocusedBlockID]
		}
	}
	if blk != nil {
		wl.FocusWorkspaceBlock(win, blk.ID)
	}
	return win, blk
}

func (a *Controller) workspaceChatTarget(preferredBlockID string) (*kit.WorkspaceWindow, *kit.UIBlock) {
	wl := a.Host.EnsureLayout()
	win := wl.ShowSessions()
	if blk := wl.Blocks[preferredBlockID]; blk != nil && blk.Kind == kit.BlockKindAgentChat &&
		!a.isSideChatBlock(blk) && wl.FocusWorkspaceBlock(win, blk.ID) {
		return win, blk
	}
	return a.EnsureChatTargetInActiveWindow()
}

func (a *Controller) BindActivePaneToSession(sessionID string) {
	a.BindWorkspaceSession(sessionID, "")
}

// BindActivePaneToRoom shows a room: it focuses the block that shows it
// already, or puts it into the block new chats go to.
func (a *Controller) BindActivePaneToRoom(roomKey string) {
	wl := a.Host.EnsureLayout()
	// On the Bots side the room is a Bot's: it shows in place of the Bot's
	// chat, so the sidebar stays on the Bots (docs/specs/hive.md 7.6).
	if blk := wl.BotChatBlock(); wl.InBots() && blk != nil {
		blk.RoomID = roomKey
		a.Host.EnterPhoneThreadView()
		a.Host.InvalidateAllWindows()
		return
	}
	if wl.ShowSessions() == nil {
		return
	}
	for _, w := range wl.SessionWindows() {
		for _, l := range w.Layers {
			var ids []string
			kit.CollectLeafBlockIDs(l.Layout, &ids)
			for _, bid := range ids {
				if b := wl.Blocks[bid]; b != nil && b.Kind == kit.BlockKindAgentChat && b.RoomID == roomKey && !l.Minimized {
					wl.FocusWorkspaceBlock(w, b.ID)
					a.Host.EnterPhoneThreadView()
					a.RecordWorkspaceNav()
					a.Host.InvalidateAllWindows()
					return
				}
			}
		}
	}
	// A group lives in its chat: open the chat, and show the group there.
	if e, ok := a.Host.Rooms().Room(roomKey); ok && e.Home != "" {
		if _, found := a.AgentFindSession(e.Home); found {
			a.BindWorkspaceSession(e.Home, "")
			if win := wl.ActiveWindow(); win != nil {
				if blk := wl.Blocks[win.FocusedBlockID]; blk != nil && blk.Kind == kit.BlockKindAgentChat && blk.SessionID == e.Home {
					a.State.EnsurePaneView(blk.ID).FullChatOf = ""
					blk.RoomID = roomKey
				}
			}
			a.Host.InvalidateAllWindows()
			return
		}
	}
	_, blk := a.workspaceChatTarget("")
	if blk == nil {
		return
	}
	a.SwitchBlockSession(blk, "")
	blk.RoomID = roomKey
	if e, ok := a.Host.Rooms().Room(roomKey); ok {
		blk.ServerID = e.ServerID
		a.agentEnsureProjectRevealed(e.ProjectID)
	}
	a.Host.EnterPhoneThreadView()
	a.RecordWorkspaceNav()
	a.Host.InvalidateAllWindows()
}

// chatGroupKey is the group a chat grew into, which a block showing the chat
// shows in its place: none when the person stepped out to the chat's own
// transcript, or when the group ended (docs/specs/hive.md 3).
func (a *Controller) chatGroupKey(blk *kit.UIBlock, sessionID string) string {
	if blk == nil || sessionID == "" || a.isSideChatBlock(blk) {
		return ""
	}
	e, ok := a.Host.Rooms().ForHome(sessionID)
	if !ok || a.State.EnsurePaneView(blk.ID).FullChatOf == e.Key {
		return ""
	}
	return e.Key
}

// OpenFullChat opens a session as its own transcript, also when it is the
// chat a group lives in: the person steps out of the group to read it.
func (a *Controller) OpenFullChat(sessionID string) {
	a.BindWorkspaceSession(sessionID, "")
	for _, blk := range a.Host.EnsureLayout().Blocks {
		if blk == nil || blk.Kind != kit.BlockKindAgentChat || blk.SessionID != sessionID || blk.RoomID == "" {
			continue
		}
		if e, ok := a.Host.Rooms().Room(blk.RoomID); ok && e.Home == sessionID {
			a.State.EnsurePaneView(blk.ID).FullChatOf = e.Key
			blk.RoomID = ""
		}
	}
	a.Host.InvalidateAllWindows()
}

// OpenLinkedSession opens a session that a message or a step names. It names
// the bare ID, which is one of ownerSID's sessions unless another computer has
// it.
func (a *Controller) OpenLinkedSession(ownerSID, sessionID, preferredBlockID string) {
	sessionID = strings.TrimSpace(sessionID)
	id := kit.QualifyServerEntityID(ownerSID, sessionID)
	if strings.HasPrefix(sessionID, "@") {
		id = sessionID
	}
	if _, ok := a.AgentFindSessionAny(id); !ok {
		_, bare := kit.SplitServerEntityID(id)
		for _, list := range [][]agentproto.Session{a.State.Index.Sessions, a.State.Index.ArchivedSessions} {
			for _, sess := range list {
				if _, raw := kit.SplitServerEntityID(sess.ID); raw == bare {
					id = sess.ID
				}
			}
		}
	}
	a.BindWorkspaceSession(id, preferredBlockID)
}

// BindWorkspaceSession opens a session the user picked, at its newest turn,
// also when a pane already shows it.
func (a *Controller) BindWorkspaceSession(sessionID, preferredBlockID string) {
	if sess, ok := a.AgentFindSession(sessionID); ok && sess.IsHiddenChild() {
		rootID := a.Host.Companion().RootCompanionParentID(sess.ID)
		parent, found := a.AgentFindSession(rootID)
		if !found || parent.IsHiddenChild() || parent.ArchivedAt != nil {
			return
		}
		if blk := a.BindWorkspaceChat(parent.ID, preferredBlockID); blk != nil {
			if sess.IsSubagent() {
				a.Host.Companion().OpenSubagentPane(sessionID, blk.ID)
			} else {
				a.Host.Companion().OpenSideChatPane(sessionID, blk.ID)
			}
		} else {
			return
		}
	} else if blk := a.BindWorkspaceChat(sessionID, preferredBlockID); blk != nil {
		openAtNewestTurn(a.State.EnsurePaneView(blk.ID))
	} else {
		return
	}
	a.Host.EnterPhoneThreadView()
	a.RecordWorkspaceNav()
	a.SyncAgentAttachments()
	a.Host.InvalidateAllWindows()
}

// showBotChat opens a bot's chat on the Bots side, where one block shows the
// chat the user picked last.
func (a *Controller) showBotChat(sessionID string) (blk *kit.UIBlock, switched bool) {
	wl := a.Host.EnsureLayout()
	if blk = wl.ShowBots(); blk == nil {
		return nil, false
	}
	if switched = blk.SessionID != sessionID; switched {
		a.SwitchBlockSession(blk, sessionID)
	} else {
		wl.FocusWorkspaceBlock(wl.SideWindow(kit.WindowKindBots), blk.ID)
	}
	return blk, switched
}

// isBotChatID reports whether a session is a bot's chat.
func (a *Controller) isBotChatID(sessionID string) bool {
	sess, ok := a.AgentFindSession(sessionID)
	return ok && sess.IsBotChat()
}

// BindWorkspaceChat shows a session in the window and returns its block: a
// bot's chat on the Bots side, any other in the session windows.
func (a *Controller) BindWorkspaceChat(sessionID, preferredBlockID string) *kit.UIBlock {
	var blk *kit.UIBlock
	var switched bool
	if a.isBotChatID(sessionID) {
		blk, switched = a.showBotChat(sessionID)
	} else {
		blk, switched = a.showSessionChat(sessionID, preferredBlockID)
	}
	if blk == nil {
		return nil
	}
	if a.State.SidebarShelves.KeepActiveUnreadSessionID != "" && a.State.SidebarShelves.KeepActiveUnreadSessionID != sessionID {
		a.State.SidebarShelves.KeepActiveUnreadSessionID = ""
	}
	if sess, ok := a.AgentFindSession(sessionID); ok {
		if switched {
			a.Host.RecordDiag("session", "selected", map[string]any{
				"session_id": sess.ID,
				"thread_id":  sess.ActiveNativeThreadID(),
				"block_id":   blk.ID,
				"status":     sess.Status,
			})
		}
		if sess.HasUnread {
			a.AgentMarkSessionRead(sessionID)
		}
		a.agentEnsureProjectRevealed(sess.ProjectID)
		if !sess.IsBotChat() {
			a.State.SidebarSearch.SelectedProjectID = sess.ProjectID
			a.State.SidebarSearch.SelectedProjectAuto = false
		}
	}
	return blk
}

// showSessionChat focuses the block that shows a session, or puts the session
// into the block new chats go to.
func (a *Controller) showSessionChat(sessionID, preferredBlockID string) (blk *kit.UIBlock, switched bool) {
	wl := a.Host.EnsureLayout()
	activeWin := wl.ShowSessions()
	if activeWin == nil {
		return nil, false
	}
	windows := make([]*kit.WorkspaceWindow, 0, len(wl.Windows))
	windows = append(windows, activeWin)
	for _, w := range wl.SessionWindows() {
		if w != activeWin {
			windows = append(windows, w)
		}
	}
	var win, minimizedWin *kit.WorkspaceWindow
	var minimizedBlock *kit.UIBlock
findVisible:
	for _, w := range windows {
		for _, l := range w.Layers {
			var ids []string
			kit.CollectLeafBlockIDs(l.Layout, &ids)
			for _, bid := range ids {
				if b := wl.Blocks[bid]; b != nil && b.Kind == kit.BlockKindAgentChat && b.SessionID == sessionID && !kit.IsWorkbenchDockedChatBlock(b) {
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
	if blk == nil && a.Host.ParkActiveWorkbenchForSessionSwitch(activeWin) {
		if restored := a.ChatBlockForSessionInWindow(activeWin, sessionID); restored != nil && !kit.IsWorkbenchDockedChatBlock(restored) {
			win, blk = activeWin, restored
		}
	}
	if switched = blk == nil; switched {
		if _, blk = a.workspaceChatTarget(preferredBlockID); blk != nil {
			a.SwitchBlockSession(blk, sessionID)
		}
	} else {
		wl.FocusWorkspaceBlock(win, blk.ID)
	}
	return blk, switched
}
