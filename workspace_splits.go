package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
	"kong/internal/kongd"
	"kong/locales"
)

const (
	gitSummaryCacheTTL       = 5 * time.Second
	remoteGitSummaryCacheTTL = 30 * time.Second
)

func formatGitStatCount(n int) string {
	if n < 0 {
		n = -n
	}
	s := strconv.Itoa(n)
	if len(s) <= 3 {
		return s
	}
	var b strings.Builder
	rem := len(s) % 3
	if rem > 0 {
		b.WriteString(s[:rem])
		if len(s) > rem {
			b.WriteByte(',')
		}
	}
	for i := rem; i < len(s); i += 3 {
		if i > rem {
			b.WriteByte(',')
		}
		b.WriteString(s[i : i+3])
	}
	return b.String()
}

func (a *app) resolveWorkspaceChatBlock(win *WorkspaceWindow, blockID string) *UIBlock {
	if a == nil {
		return nil
	}
	wl := a.ensureLayout()
	if win == nil {
		win = wl.activeWindow()
	}
	if win == nil {
		return nil
	}
	if blockID != "" {
		if blk := wl.Blocks[blockID]; blk != nil {
			if blk.Kind == blockKindAgentChat && !a.isCompanionBlock(blk) {
				return blk
			}
			if owner := a.owningChatBlockInWindow(win, blk); owner != nil {
				return owner
			}
		}
	}
	if win.FocusedBlockID != "" && win.FocusedBlockID != blockID {
		if blk := wl.Blocks[win.FocusedBlockID]; blk != nil {
			if blk.Kind == blockKindAgentChat && !a.isCompanionBlock(blk) {
				return blk
			}
			if owner := a.owningChatBlockInWindow(win, blk); owner != nil {
				return owner
			}
		}
	}
	return a.primaryChatBlockInWindow(win)
}

func (a *app) agentBlockEffectiveServerAndRoot(blk *UIBlock) (serverID, rootPath string, proj agentsvc.Project, hasProj bool) {
	serverID = localServerID
	if a == nil {
		return serverID, "", agentsvc.Project{}, false
	}
	if blk != nil {
		if p, ok := a.agentPaneProject(blk); ok {
			proj = p
			hasProj = true
			rootPath = strings.TrimSpace(p.RootPath)
			serverID, _ = splitServerEntityID(p.ID)
			return normalizeServerID(serverID), rootPath, proj, true
		}
		serverID = a.blockWorkspaceServerID(blk)
		if blk.ProjectID != "" {
			if p, ok := a.agentFindProject(blk.ProjectID); ok {
				proj = p
				hasProj = true
				rootPath = strings.TrimSpace(p.RootPath)
				if sid, _ := splitServerEntityID(p.ID); sid != "" {
					serverID = sid
				}
				return normalizeServerID(serverID), rootPath, proj, true
			}
		}
		if cwd := strings.TrimSpace(a.terminalBlockCwd(blk)); cwd != "" {
			rootPath = cwd
		}
	}
	if rootPath == "" && a.agent.selectedProjectID != "" {
		if p, ok := a.agentFindProject(a.agent.selectedProjectID); ok {
			proj = p
			hasProj = true
			rootPath = strings.TrimSpace(p.RootPath)
			if sid, _ := splitServerEntityID(p.ID); sid != "" {
				serverID = sid
			}
		}
	}
	return normalizeServerID(serverID), rootPath, proj, hasProj
}

func (a *app) findOwnedTerminalBlock(win *WorkspaceWindow, chatBlk *UIBlock) *UIBlock {
	if a == nil || win == nil || chatBlk == nil {
		return nil
	}
	wl := a.ensureLayout()
	singleChat := a.countPrimaryChatBlocksInWindow(win) <= 1
	for _, layer := range win.Layers {
		if layer == nil {
			continue
		}
		var ids []string
		collectLeafBlockIDs(layer.Layout, &ids)
		for _, id := range ids {
			cand := wl.Blocks[id]
			if cand == nil || cand.Kind != blockKindTerminal {
				continue
			}
			if owned, _ := a.blockBelongsToChatSlot(win, cand, chatBlk, chatBlk.SessionID, singleChat); owned {
				return cand
			}
		}
	}
	return nil
}

func (a *app) toggleWorkspaceTerminalSplit(blockID string) bool {
	wl := a.ensureLayout()
	win := wl.windowContainingBlock(blockID)
	if win == nil {
		win = wl.activeWindow()
	}
	if win == nil {
		return false
	}
	chatBlk := a.resolveWorkspaceChatBlock(win, blockID)
	anchorBlk := chatBlk
	if anchorBlk == nil {
		anchorBlk = wl.Blocks[blockID]
	}
	if anchorBlk == nil {
		return false
	}
	if existing := a.findOwnedTerminalBlock(win, anchorBlk); existing != nil {
		wl.closeBlock(existing.ID)
		win.FocusedBlockID = anchorBlk.ID
		a.syncAgentAttachments()
		a.recordWorkspaceNav()
		a.invalidateAllWindows()
		return true
	}

	targetID := anchorBlk.ID
	if !slices.Contains(leafBlockIDsInWindow(win), targetID) {
		return false
	}
	a.enterPhoneThreadView()
	newID := wl.splitBlockSideWithPercent(targetID, "down", blockKindTerminal, goldenSplitPct)
	if newID == "" {
		return false
	}
	if termBlk := wl.Blocks[newID]; termBlk != nil {
		a.initTerminalBlockDefaults(termBlk, anchorBlk)
		a.bindAuxiliaryBlockOwnerFromAnchor(termBlk, anchorBlk)
		v := a.ensureTerminalViewStruct(newID)
		v.unreadBell = false
		v.pendingFocus = true
	}
	a.recordWorkspaceNav()
	a.invalidateAllWindows()
	return true
}

func (a *app) runProjectScriptInWorkspaceTerminal(chatBlockID string, script agentsvc.ProjectScript) string {
	cmd := strings.TrimRight(strings.TrimSpace(script.Command), "\r\n")
	if cmd == "" {
		return ""
	}
	wl := a.ensureLayout()
	win := wl.windowContainingBlock(chatBlockID)
	if win == nil {
		win = wl.activeWindow()
	}
	if win == nil {
		return ""
	}
	wl.ActiveWindowID = win.ID
	chatBlk := a.resolveWorkspaceChatBlock(win, chatBlockID)
	if chatBlk == nil {
		chatBlk = wl.Blocks[chatBlockID]
	}
	if chatBlk == nil {
		return ""
	}

	termBlk := a.findOwnedTerminalBlock(win, chatBlk)
	if termBlk != nil {
		for _, l := range win.Layers {
			if l == nil {
				continue
			}
			var ids []string
			collectLeafBlockIDs(l.Layout, &ids)
			if slices.Contains(ids, termBlk.ID) {
				l.Minimized = false
				break
			}
		}
	} else {
		newID := wl.splitBlockSideWithPercent(chatBlk.ID, "down", blockKindTerminal, goldenSplitPct)
		if newID == "" {
			return ""
		}
		termBlk = wl.Blocks[newID]
		if termBlk == nil {
			return ""
		}
		a.initTerminalBlockDefaults(termBlk, chatBlk)
		a.bindAuxiliaryBlockOwnerFromAnchor(termBlk, chatBlk)
	}

	win.FocusedBlockID = termBlk.ID
	if win.ZoomedBlockID != "" && win.ZoomedBlockID != termBlk.ID {
		win.ZoomedBlockID = ""
	}
	v := a.ensureTerminalViewStruct(termBlk.ID)
	v.unreadBell = false
	v.pendingFocus = true

	if v.hasInfo && v.info.Exited {
		if v.term != nil {
			v.pendingStale = terminalCurrentText(v.term)
		}
		v.pendingInput = cmd
		v.pendingSubmit = true
		v.surfaceSized = false
		a.recordWorkspaceNav()
		a.restartTerminalBlock(termBlk.ID)
		return termBlk.ID
	}

	if v.term != nil && v.surfaceSized && v.pendingInput == "" {
		v.term.Paste(cmd)
		v.term.Send([]byte("\r"))
	} else {
		v.pendingInput = cmd
		v.pendingSubmit = true
	}
	a.recordWorkspaceNav()
	a.invalidateAllWindows()
	return termBlk.ID
}

func (a *app) findOwnedGitChangesBlock(win *WorkspaceWindow, chatBlk *UIBlock) *UIBlock {
	if a == nil || win == nil {
		return nil
	}
	wl := a.ensureLayout()
	singleChat := a.countPrimaryChatBlocksInWindow(win) <= 1
	for _, layer := range win.Layers {
		if layer == nil {
			continue
		}
		var ids []string
		collectLeafBlockIDs(layer.Layout, &ids)
		for _, id := range ids {
			cand := wl.Blocks[id]
			if cand == nil || cand.Kind != blockKindGitChanges {
				continue
			}
			if chatBlk == nil || singleChat {
				return cand
			}
			if owned, _ := a.blockBelongsToChatSlot(win, cand, chatBlk, chatBlk.SessionID, singleChat); owned {
				return cand
			}
		}
	}
	return nil
}

func (a *app) toggleWorkspaceChangesSplit(blockID string, openOnly bool, baseRef string) string {
	wl := a.ensureLayout()
	win := wl.windowContainingBlock(blockID)
	if win == nil {
		win = wl.activeWindow()
	}
	if win == nil {
		return ""
	}
	chatBlk := a.resolveWorkspaceChatBlock(win, blockID)
	anchorBlk := chatBlk
	if anchorBlk == nil {
		anchorBlk = wl.Blocks[blockID]
	}
	if anchorBlk == nil {
		return ""
	}

	if existing := a.findOwnedGitChangesBlock(win, anchorBlk); existing != nil {
		if !openOnly {
			wl.closeBlock(existing.ID)
			win.FocusedBlockID = anchorBlk.ID
			a.syncAgentAttachments()
			a.recordWorkspaceNav()
			a.invalidateAllWindows()
			return ""
		}
		for _, l := range win.Layers {
			if l == nil {
				continue
			}
			var ids []string
			collectLeafBlockIDs(l.Layout, &ids)
			if slices.Contains(ids, existing.ID) {
				l.Minimized = false
				break
			}
		}
		if strings.TrimSpace(baseRef) != "" {
			existing.GitChangesBaseRef = strings.TrimSpace(baseRef)
		}
		sid, root, proj, hasProj := a.agentBlockEffectiveServerAndRoot(anchorBlk)
		existing.ServerID = sid
		if hasProj {
			existing.ProjectID = proj.ID
		}
		gp := a.ensureGitChangesPane(existing.ID)
		gp.serverID = sid
		gp.rootPath = root
		if existing.GitChangesBaseRef != "" {
			gp.baseRef = existing.GitChangesBaseRef
		}
		win.FocusedBlockID = existing.ID
		if win.ZoomedBlockID != "" && win.ZoomedBlockID != existing.ID {
			win.ZoomedBlockID = ""
		}
		a.refreshGitChangesPane(existing.ID, true)
		a.recordWorkspaceNav()
		a.invalidateAllWindows()
		return existing.ID
	}

	newID := wl.splitBlockSideWithPercent(anchorBlk.ID, "right", blockKindGitChanges, goldenSplitPct)
	if newID == "" {
		return ""
	}
	changesBlk := wl.Blocks[newID]
	if changesBlk != nil {
		sid, root, proj, hasProj := a.agentBlockEffectiveServerAndRoot(anchorBlk)
		changesBlk.ServerID = sid
		if hasProj {
			changesBlk.ProjectID = proj.ID
		}
		if strings.TrimSpace(baseRef) != "" {
			changesBlk.GitChangesBaseRef = strings.TrimSpace(baseRef)
		} else {
			changesBlk.GitChangesBaseRef = "HEAD"
		}
		a.bindAuxiliaryBlockOwnerFromAnchor(changesBlk, anchorBlk)
		gp := a.ensureGitChangesPane(changesBlk.ID)
		gp.serverID = sid
		gp.rootPath = root
		gp.baseRef = changesBlk.GitChangesBaseRef
		a.refreshGitChangesPane(changesBlk.ID, true)
	}
	a.recordWorkspaceNav()
	a.invalidateAllWindows()
	return newID
}

func gitSummaryCacheKey(serverID, rootPath, baseRef string) string {
	sid := normalizeServerID(serverID)
	base := strings.TrimSpace(baseRef)
	if base == "" {
		base = "HEAD"
	}
	return qualifyServerEntityID(sid, filepath.Clean(rootPath)) + "::" + base
}

func (a *app) invalidateGitSummaryCache(serverID, rootPath string) {
	if a == nil || a.agent.gitSummaryCache == nil {
		return
	}
	clean := strings.TrimSpace(rootPath)
	if clean == "" {
		clear(a.agent.gitSummaryCache)
		return
	}
	prefix := qualifyServerEntityID(normalizeServerID(serverID), filepath.Clean(clean)) + "::"
	for k := range a.agent.gitSummaryCache {
		if strings.HasPrefix(k, prefix) {
			delete(a.agent.gitSummaryCache, k)
		}
	}
}

func (a *app) invalidateGitStateForRepo(serverID, rootPath string) {
	if a == nil {
		return
	}
	sid := normalizeServerID(serverID)
	clean := strings.TrimSpace(rootPath)
	if clean != "" && a.agent.gitBranchCache != nil {
		delete(a.agent.gitBranchCache, qualifyServerEntityID(sid, filepath.Clean(clean)))
	}
	a.invalidateGitSummaryCache(sid, clean)
	for blockID, gp := range a.gitChanges {
		if gp == nil {
			continue
		}
		if normalizeServerID(gp.serverID) == sid && (clean == "" || filepath.Clean(gp.rootPath) == filepath.Clean(clean)) {
			gp.fileDiffs = make(map[string]*gitChangesFileDiffCache)
			a.refreshGitChangesPane(blockID, true)
		}
	}
	a.invalidateAllWindows()
}

func (a *app) refreshGitStateAfterTurn(sessionID string) {
	if a == nil || sessionID == "" {
		return
	}
	sess, ok := a.agentFindSession(sessionID)
	if !ok {
		return
	}
	proj, hasProj := a.agentFindProject(sess.ProjectID)
	if !hasProj || strings.TrimSpace(proj.RootPath) == "" {
		return
	}
	sid, _ := splitServerEntityID(proj.ID)
	sid = normalizeServerID(sid)
	cleanRoot := filepath.Clean(proj.RootPath)

	a.invalidateGitSummaryCache(sid, cleanRoot)
	if a.agent.gitBranchCache != nil {
		delete(a.agent.gitBranchCache, qualifyServerEntityID(sid, cleanRoot))
	}

	// Only trigger network/subprocess refreshes when an open Changes panel or open Workspace popover watches this repo.
	for blockID, gp := range a.gitChanges {
		if gp == nil {
			continue
		}
		if normalizeServerID(gp.serverID) == sid && filepath.Clean(gp.rootPath) == cleanRoot {
			gp.fileDiffs = make(map[string]*gitChangesFileDiffCache)
			a.refreshGitChangesPane(blockID, true)
		}
	}
	if a.layout != nil {
		for blockID, pv := range a.agent.panes {
			if pv == nil || (!pv.workspacePopoverOpen && !a.prefs.Interface.ThreadDetailsOpen) {
				continue
			}
			blk := a.layout.Blocks[blockID]
			if blk == nil {
				continue
			}
			bSID, bRoot, _, _ := a.agentBlockEffectiveServerAndRoot(blk)
			if bSID == sid && bRoot != "" && filepath.Clean(bRoot) == cleanRoot {
				a.agentGitSummaryForServer(bSID, bRoot, "HEAD", true)
			}
		}
	}
}

func (a *app) agentGitSummaryForServer(serverID, rootPath, baseRef string, force bool) (kongd.FSGitSummaryOutput, bool, string) {
	cleanRoot := strings.TrimSpace(rootPath)
	if cleanRoot == "" {
		return kongd.FSGitSummaryOutput{}, false, ""
	}
	sid := normalizeServerID(serverID)
	base := strings.TrimSpace(baseRef)
	if base == "" {
		base = "HEAD"
	}
	remoteFS := a.shouldUseRemoteFS(sid)
	if a.agent.gitSummaryCache == nil {
		a.agent.gitSummaryCache = make(map[string]*agentGitSummaryEntry)
	}
	key := gitSummaryCacheKey(sid, cleanRoot, base)
	entry := a.agent.gitSummaryCache[key]
	now := time.Now()
	if !force && entry != nil {
		if !entry.nextCheckAt.IsZero() && now.Before(entry.nextCheckAt) {
			return entry.summary, entry.loading, entry.err
		}
		ttl := gitSummaryCacheTTL
		if remoteFS {
			ttl = remoteGitSummaryCacheTTL
		}
		if entry.nextCheckAt.IsZero() && !entry.checkedAt.IsZero() && now.Sub(entry.checkedAt) < ttl {
			return entry.summary, entry.loading, entry.err
		}
	}
	if !a.runtimeReady && !remoteFS {
		out, err := kongd.GitSummary(context.Background(), cleanRoot, base)
		errMsg := ""
		if err != nil {
			errMsg = err.Error()
		}
		a.agent.gitSummaryCache[key] = &agentGitSummaryEntry{
			summary:     out,
			checkedAt:   now,
			nextCheckAt: now.Add(gitSummaryCacheTTL),
			err:         errMsg,
		}
		return out, false, errMsg
	}
	if remoteFS && a.serverClientFor(sid) == nil {
		if entry != nil {
			return entry.summary, false, entry.err
		}
		return kongd.FSGitSummaryOutput{}, false, "host disconnected"
	}
	if entry == nil {
		entry = &agentGitSummaryEntry{}
		a.agent.gitSummaryCache[key] = entry
	}
	if !entry.loading {
		entry.loading = true
		entry.gen++
		reqGen := entry.gen
		srvGen := a.serverGenFor(sid)
		run := func() {
			timeout := 8 * time.Second
			if remoteFS {
				timeout = 12 * time.Second
			}
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			var out kongd.FSGitSummaryOutput
			var err error
			if remoteFS {
				if client := a.serverClientFor(sid); client != nil {
					out, err = client.FSGitSummary(ctx, kongd.FSGitSummaryInput{Path: cleanRoot, BaseRef: base})
				} else {
					err = errors.New("host disconnected")
				}
			} else {
				out, err = kongd.GitSummary(ctx, cleanRoot, base)
			}
			finish := func() {
				if remoteFS && a.serverGenFor(sid) != srvGen {
					if cur := a.agent.gitSummaryCache[key]; cur != nil && cur.gen == reqGen {
						cur.loading = false
					}
					return
				}
				cur := a.agent.gitSummaryCache[key]
				if cur == nil {
					cur = &agentGitSummaryEntry{}
					a.agent.gitSummaryCache[key] = cur
				}
				if cur.gen != 0 && cur.gen != reqGen {
					return
				}
				doneAt := time.Now()
				cur.loading = false
				cur.checkedAt = doneAt
				if err != nil {
					cur.err = err.Error()
					if remoteFS {
						cur.failCount++
						backoff := remoteGitSummaryCacheTTL
						for i := 1; i < cur.failCount && backoff < 5*time.Minute; i++ {
							backoff *= 2
						}
						if backoff > 5*time.Minute {
							backoff = 5 * time.Minute
						}
						cur.nextCheckAt = doneAt.Add(backoff)
					} else {
						cur.nextCheckAt = doneAt.Add(gitSummaryCacheTTL)
					}
				} else {
					cur.err = ""
					cur.failCount = 0
					cur.summary = out
					ttl := gitSummaryCacheTTL
					branchTTL := 5 * time.Second
					if remoteFS {
						ttl = remoteGitSummaryCacheTTL
						branchTTL = 60 * time.Second
					}
					cur.nextCheckAt = doneAt.Add(ttl)
					// Also keep the branch cache fresh whenever a summary finishes.
					if a.agent.gitBranchCache == nil {
						a.agent.gitBranchCache = make(map[string]*agentGitBranchEntry)
					}
					a.agent.gitBranchCache[qualifyServerEntityID(sid, filepath.Clean(cleanRoot))] = &agentGitBranchEntry{
						branch:      out.Branch,
						isRepo:      out.IsRepo,
						checkedAt:   doneAt,
						nextCheckAt: doneAt.Add(branchTTL),
					}
				}
				a.invalidateAllWindows()
			}
			if a.runtimeReady {
				mygo.RunOnMain(finish)
			} else {
				finish()
			}
		}
		if a.runtimeReady {
			go run()
		} else {
			run()
		}
	}
	return entry.summary, entry.loading, entry.err
}

func (a *app) fetchGitBranchesForServer(serverID, rootPath string, done func(kongd.FSGitBranchesOutput, error)) {
	cleanRoot := strings.TrimSpace(rootPath)
	if cleanRoot == "" {
		if done != nil {
			done(kongd.FSGitBranchesOutput{}, errors.New("project directory is empty"))
		}
		return
	}
	sid := normalizeServerID(serverID)
	remoteFS := a.shouldUseRemoteFS(sid)
	if !a.runtimeReady && !remoteFS {
		out, err := kongd.GitBranches(context.Background(), cleanRoot)
		if done != nil {
			done(out, err)
		}
		return
	}
	srvGen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var out kongd.FSGitBranchesOutput
		var err error
		if remoteFS {
			if client := a.serverClientFor(sid); client != nil {
				out, err = client.FSGitBranches(ctx, cleanRoot)
			} else {
				err = errors.New("host disconnected")
			}
		} else {
			out, err = kongd.GitBranches(ctx, cleanRoot)
		}
		mygo.RunOnMain(func() {
			if remoteFS && a.serverGenFor(sid) != srvGen {
				return
			}
			if done != nil {
				done(out, err)
			}
		})
	}()
}

func (a *app) checkoutGitBranchForServer(serverID string, in kongd.FSGitCheckoutInput, done func(kongd.FSGitCheckoutOutput, error)) {
	sid := normalizeServerID(serverID)
	remoteFS := a.shouldUseRemoteFS(sid)
	if !a.runtimeReady && !remoteFS {
		out, err := kongd.GitCheckout(context.Background(), in)
		if err == nil {
			a.invalidateGitStateForRepo(sid, in.Path)
		}
		if done != nil {
			done(out, err)
		}
		return
	}
	srvGen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 22*time.Second)
		defer cancel()
		var out kongd.FSGitCheckoutOutput
		var err error
		if remoteFS {
			if client := a.serverClientFor(sid); client != nil {
				out, err = client.FSGitCheckout(ctx, in)
			} else {
				err = errors.New("host disconnected")
			}
		} else {
			out, err = kongd.GitCheckout(ctx, in)
		}
		mygo.RunOnMain(func() {
			if remoteFS && a.serverGenFor(sid) != srvGen {
				return
			}
			if err == nil {
				a.invalidateGitStateForRepo(sid, in.Path)
			}
			if done != nil {
				done(out, err)
			}
		})
	}()
}

func (a *app) execGitActionForServer(serverID string, in kongd.FSGitActionInput, done func(kongd.FSGitActionOutput, error)) {
	sid := normalizeServerID(serverID)
	remoteFS := a.shouldUseRemoteFS(sid)
	shouldInvalidate := in.Action != "generate_message"
	if !a.runtimeReady && !remoteFS {
		out, err := kongd.GitAction(context.Background(), in, nil)
		if err == nil && shouldInvalidate {
			a.invalidateGitStateForRepo(sid, in.Path)
		}
		if done != nil {
			done(out, err)
		}
		return
	}
	srvGen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
		defer cancel()
		var out kongd.FSGitActionOutput
		var err error
		if remoteFS {
			if client := a.serverClientFor(sid); client != nil {
				out, err = client.FSGitAction(ctx, in)
			} else {
				err = errors.New("host disconnected")
			}
		} else {
			out, err = kongd.GitAction(ctx, in, nil)
		}
		mygo.RunOnMain(func() {
			if remoteFS && a.serverGenFor(sid) != srvGen {
				return
			}
			if err == nil && shouldInvalidate {
				a.invalidateGitStateForRepo(sid, in.Path)
			}
			if done != nil {
				done(out, err)
			}
		})
	}()
}

func (a *app) fetchGitDiffForServer(serverID string, in kongd.FSGitDiffInput, done func(kongd.FSGitDiffOutput, error)) {
	sid := normalizeServerID(serverID)
	remoteFS := a.shouldUseRemoteFS(sid)
	if !a.runtimeReady && !remoteFS {
		out, err := kongd.GitDiff(context.Background(), in)
		if done != nil {
			done(out, err)
		}
		return
	}
	srvGen := a.serverGenFor(sid)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		var out kongd.FSGitDiffOutput
		var err error
		if remoteFS {
			if client := a.serverClientFor(sid); client != nil {
				out, err = client.FSGitDiff(ctx, in)
			} else {
				err = errors.New("host disconnected")
			}
		} else {
			out, err = kongd.GitDiff(ctx, in)
		}
		mygo.RunOnMain(func() {
			if remoteFS && a.serverGenFor(sid) != srvGen {
				return
			}
			if done != nil {
				done(out, err)
			}
		})
	}()
}

func (a *app) attachAgentHeaderContextMenu(
	c *ui.Context, p uiPalette, hdr ui.Element, tx locales.Messages,
	wl *workspaceLayout, win *WorkspaceWindow, layer *WindowLayer, blk *UIBlock,
	isTiled, isSingleInLayer bool,
) {
	if wl == nil || win == nil || layer == nil || blk == nil {
		return
	}
	peerSplitPct := float32(50)
	if a.prefs.Interface.GoldenSplits {
		peerSplitPct = goldenSplitPct
	}
	items := []phoneActionSheetItem{
		{
			label: tx.LayoutSplitH(),
			run: func() {
				wl.splitBlockWithPercent(blk.ID, "horizontal", blockKindAgentChat, peerSplitPct)
				if a.prefs.Interface.AutoBalance && !a.prefs.Interface.GoldenSplits {
					balanceSplitTree(layer.Layout)
				}
				a.recordWorkspaceNav()
			},
		},
		{
			label: tx.LayoutSplitV(),
			run: func() {
				wl.splitBlockWithPercent(blk.ID, "vertical", blockKindAgentChat, peerSplitPct)
				if a.prefs.Interface.AutoBalance && !a.prefs.Interface.GoldenSplits {
					balanceSplitTree(layer.Layout)
				}
				a.recordWorkspaceNav()
			},
		},
		{
			label: tx.LayoutSplitTerminal(),
			run: func() {
				newID := wl.splitBlockWithPercent(blk.ID, "horizontal", blockKindTerminal, goldenSplitPct)
				if newID != "" {
					a.initTerminalBlockDefaults(wl.Blocks[newID], blk)
					v := a.ensureTerminalViewStruct(newID)
					v.pendingFocus = true
				}
				a.recordWorkspaceNav()
			},
		},
		{
			label: tx.LayoutSplitExplorer(),
			run:   func() { a.openExplorerInWorkspace(blk.ID, "") },
		},
	}
	if blk.SessionID != "" {
		if a.agentSideChatDisabledReason(tx, blk) == "" {
			items = append(items, phoneActionSheetItem{
				label: tx.AgentSideChatNew(),
				run:   func() { a.agentStartSideChat(blk.ID, "") },
			})
		}
		if sv := a.agent.sessions[blk.SessionID]; sv != nil && sv.swarmBoard != nil {
			items = append(items, phoneActionSheetItem{
				label: tx.SwarmBoardOpenTooltip(),
				run:   func() { a.ensureSwarmBoardSplitOpen(blk.ID, blk.SessionID) },
			})
		}
	}
	if isTiled {
		items = append(items, phoneActionSheetItem{
			label: tx.LayoutAddFloat(),
			run:   func() { a.floatBlockToNewLayer(wl, blk) },
		})
	}
	if !isSingleInLayer {
		items = append(items, phoneActionSheetItem{
			label: tx.LayoutSwapNext(),
			run:   func() { wl.swapWithNext(blk.ID) },
		})
	}
	zoomLabel := tx.LayoutZoom()
	if win.ZoomedBlockID == blk.ID {
		zoomLabel = tx.LayoutUnzoom()
	}
	if !isSingleInLayer || win.ZoomedBlockID == blk.ID {
		items = append(items, phoneActionSheetItem{
			label: zoomLabel,
			run:   func() { wl.toggleZoom(blk.ID) },
		})
	}
	if !(isTiled && isSingleInLayer && len(win.Layers) == 1 && len(wl.Windows) <= 1) {
		closeIc := closeIcon
		items = append(items, phoneActionSheetItem{
			label:       tx.LayoutClosePane(),
			icon:        &closeIc,
			destructive: true,
			run: func() {
				wl.closeBlock(blk.ID)
				a.syncAgentAttachments()
				a.recordWorkspaceNav()
			},
		})
	}
	a.attachAdaptiveContextMenu(c, p, hdr, "hdr-actions-"+blk.ID, tx.LayoutPaneActions(), items)
}

func (a *app) toastGitActionSuccess(out kongd.FSGitActionOutput, tx locales.Messages) {
	if a == nil {
		return
	}
	title := tx.WorkspaceGitActionDoneTitle()
	body := out.Summary
	if out.PRURL != "" {
		title = tx.WorkspaceGitPRCreatedTitle()
		body = out.PRURL
	} else if out.CommitSHA != "" && out.Action == "commit" {
		title = tx.WorkspaceGitCommittedTitle(out.CommitSHA)
		body = out.Branch
	} else if out.Action == "commit_push" {
		title = tx.WorkspaceGitCommittedPushedTitle()
		if out.CommitSHA != "" {
			body = fmt.Sprintf("%s · %s", out.CommitSHA, out.Branch)
		}
	} else if out.Action == "push" {
		title = tx.WorkspaceGitPushedTitle()
		body = out.Branch
	} else if out.Action == "pull" {
		title = tx.WorkspaceGitPulledTitle()
		body = out.Branch
	} else if out.Action == "fetch" {
		title = tx.WorkspaceGitFetchedTitle()
		body = out.Branch
	}
	a.queueToast("success", title, body)
}
