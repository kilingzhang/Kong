package threaddetails

import (
	"context"
	"kong/internal/agentproto"
	"kong/internal/client/prefs"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
)

const (
	rpKindBrowser  = "preview"
	rpKindFiles    = "files"
	rpKindDiff     = "diff"
	rpKindSideChat = "side-chat"
)

const (
	localServersCacheTTL    = 8 * time.Second
	localServersCacheMax    = 32
	localServersListTimeout = 4 * time.Second
	// The computer gives a server 3 seconds to end by itself.
	localServerStopTimeout = 10 * time.Second
)

// localServers returns what is known about the servers of one chat, and where
// to ask for them. Each chat has its own entry, so that two chats side by side
// never show or replace each other's.
func (ctrl *Controller) localServers(blockID, sessionID string) (entry *LocalServersCacheState, sid, root string) {
	if ctrl == nil || ctrl.host == nil || blockID == "" {
		return nil, "", ""
	}
	sid, root, _, _ = ctrl.host.BlockEffectiveServerAndRoot(blockID)
	root = strings.TrimSpace(root)
	if root == "" || !ctrl.host.HasGateway() {
		return nil, "", ""
	}
	key := ctrl.host.NormalizeServerID(sid) + "\x00" + root + "\x00" + sessionID
	entry = ctrl.localServersCache[key]
	if entry == nil {
		if ctrl.localServersCache == nil {
			ctrl.localServersCache = make(map[string]*LocalServersCacheState)
		}
		if len(ctrl.localServersCache) >= localServersCacheMax {
			maps.DeleteFunc(ctrl.localServersCache, func(_ string, old *LocalServersCacheState) bool {
				return !old.Loading && len(old.Stopping) == 0 && time.Since(old.CheckedAt) > localServersCacheTTL
			})
		}
		entry = &LocalServersCacheState{}
		ctrl.localServersCache[key] = entry
	}
	return entry, sid, root
}

// CachedLocalDevServers returns the servers of a chat: what it started, and
// what a person started in its folder. It asks the computer that has the
// folder when the answer is old.
func (ctrl *Controller) CachedLocalDevServers(blockID, sessionID string) []LocalDevServerEntry {
	entry, sid, root := ctrl.localServers(blockID, sessionID)
	if entry == nil {
		return nil
	}
	status := ctrl.host.SessionViewInfo(sessionID).Status
	if entry.Loading || (time.Since(entry.CheckedAt) < localServersCacheTTL && entry.Status == status) {
		return entry.Servers
	}
	entry.Loading, entry.Status = true, status
	stops := entry.stops
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), localServersListTimeout)
		found, err := ctrl.host.CallNodeWorkspacePortsList(ctx, sid, root, sessionID)
		cancel()
		ctrl.host.PostHubUIUpdate(func() {
			entry.Loading = false
			if stops != entry.stops {
				ctrl.host.InvalidateAllWindows()
				return
			}
			entry.CheckedAt = time.Now()
			// A computer that does not answer says nothing about its servers.
			if err != nil || slices.Equal(entry.Servers, found) {
				return
			}
			entry.Servers = found
			ctrl.host.InvalidateAllWindows()
		})
	}()
	return entry.Servers
}

func (ctrl *Controller) stoppingDevServer(blockID, sessionID string, pid int) bool {
	entry, _, _ := ctrl.localServers(blockID, sessionID)
	return entry != nil && entry.Stopping[pid]
}

// StopWorkspaceDevServer ends a server of the chat on the computer that has
// its folder.
func (ctrl *Controller) StopWorkspaceDevServer(blockID, sessionID string, pid int) {
	entry, sid, root := ctrl.localServers(blockID, sessionID)
	if entry == nil || pid <= 1 || entry.Stopping[pid] {
		return
	}
	if entry.Stopping == nil {
		entry.Stopping = make(map[int]bool)
	}
	entry.Stopping[pid] = true
	ctrl.host.InvalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), localServerStopTimeout)
		err := ctrl.host.CallNodeWorkspacePortStop(ctx, sid, root, sessionID, pid)
		cancel()
		ctrl.host.PostHubUIUpdate(func() {
			delete(entry.Stopping, pid)
			entry.stops++
			entry.CheckedAt = time.Time{}
			if err != nil {
				ctrl.host.QueueErrorToast(err)
			} else {
				entry.Servers = slices.DeleteFunc(slices.Clone(entry.Servers), func(s LocalDevServerEntry) bool { return s.PID == pid })
			}
			ctrl.host.InvalidateAllWindows()
		})
	}()
}

const (
	sessionServicesCacheTTL   = 8 * time.Second
	sessionServiceLogsTail    = 120
	sessionServiceRPCTimeout  = 8 * time.Second
	sessionServiceStopTimeout = 20 * time.Second
)

func (ctrl *Controller) sessionServicesKey(sid, sessionID string) string {
	sid = strings.TrimSpace(sid)
	sessionID = strings.TrimSpace(sessionID)
	if ctrl != nil && ctrl.host != nil {
		sid = strings.TrimSpace(ctrl.host.NormalizeServerID(sid))
	}
	return sid + "\x00" + sessionID
}

func (ctrl *Controller) sessionServiceUIKey(sessionID, serviceID string) string {
	return strings.TrimSpace(sessionID) + "\x00" + strings.TrimSpace(serviceID)
}

func (ctrl *Controller) serviceUIState() *SessionServiceUIState {
	if ctrl.sessionServiceUI.LogsOpen == nil {
		ctrl.sessionServiceUI.LogsOpen = make(map[string]bool)
	}
	if ctrl.sessionServiceUI.Logs == nil {
		ctrl.sessionServiceUI.Logs = make(map[string]kongrpc.SessionServiceLogsOutput)
	}
	if ctrl.sessionServiceUI.LogsLoading == nil {
		ctrl.sessionServiceUI.LogsLoading = make(map[string]bool)
	}
	if ctrl.sessionServiceUI.LogsErr == nil {
		ctrl.sessionServiceUI.LogsErr = make(map[string]string)
	}
	if ctrl.sessionServiceUI.StopBusy == nil {
		ctrl.sessionServiceUI.StopBusy = make(map[string]bool)
	}
	return &ctrl.sessionServiceUI
}

func (ctrl *Controller) invalidateSessionServicesCache(sid, sessionID string) {
	if ctrl == nil {
		return
	}
	if entry := ctrl.sessionServicesCache[ctrl.sessionServicesKey(sid, sessionID)]; entry != nil {
		entry.CheckedAt = time.Time{}
	}
}

// CachedSessionServices loads managed services for one session on demand and
// reuses the result briefly, matching the workspace port-list cache.
func (ctrl *Controller) CachedSessionServices(sid, sessionID string) []agentproto.SessionService {
	if ctrl == nil || ctrl.host == nil {
		return nil
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" || !ctrl.host.HasGateway() {
		return nil
	}
	if ctrl.sessionServicesCache == nil {
		ctrl.sessionServicesCache = make(map[string]*SessionServicesCacheState)
	}
	key := ctrl.sessionServicesKey(sid, sessionID)
	entry := ctrl.sessionServicesCache[key]
	if entry == nil {
		entry = &SessionServicesCacheState{}
		ctrl.sessionServicesCache[key] = entry
	}
	if !entry.CheckedAt.IsZero() && time.Since(entry.CheckedAt) < sessionServicesCacheTTL {
		return entry.Services
	}
	if entry.Loading {
		return entry.Services
	}

	entry.Loading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), sessionServiceRPCTimeout)
		found, err := ctrl.host.CallNodeSessionServicesList(ctx, sid, sessionID)
		cancel()
		ctrl.host.PostHubUIUpdate(func() {
			entry.Loading = false
			entry.CheckedAt = time.Now()
			if err != nil {
				return
			}
			changed := !sameSessionServices(entry.Services, found)
			entry.Services = found
			if changed {
				ctrl.host.InvalidateAllWindows()
			}
		})
	}()
	return entry.Services
}

// StopSessionService terminates one managed service and refreshes the listing.
func (ctrl *Controller) StopSessionService(sid, sessionID, serviceID string) {
	if ctrl == nil || ctrl.host == nil {
		return
	}
	sessionID = strings.TrimSpace(sessionID)
	serviceID = strings.TrimSpace(serviceID)
	if sessionID == "" || serviceID == "" || !ctrl.host.HasGateway() {
		return
	}
	uiState := ctrl.serviceUIState()
	uiKey := ctrl.sessionServiceUIKey(sessionID, serviceID)
	if uiState.StopBusy[uiKey] {
		return
	}
	uiState.StopBusy[uiKey] = true
	ctrl.host.InvalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), sessionServiceStopTimeout)
		_, err := ctrl.host.CallNodeSessionServiceStop(ctx, sid, sessionID, serviceID)
		cancel()
		ctrl.host.PostHubUIUpdate(func() {
			delete(uiState.StopBusy, uiKey)
			if err != nil {
				ctrl.host.QueueErrorToast(err)
			} else {
				ctrl.invalidateSessionServicesCache(sid, sessionID)
				ctrl.CachedSessionServices(sid, sessionID)
			}
			ctrl.host.InvalidateAllWindows()
		})
	}()
}

// ToggleSessionServiceLogs expands or collapses one service's log tail and
// loads the tail the first time it opens.
func (ctrl *Controller) ToggleSessionServiceLogs(sid, sessionID string, service agentproto.SessionService) {
	if ctrl == nil || ctrl.host == nil {
		return
	}
	sessionID = strings.TrimSpace(sessionID)
	serviceID := strings.TrimSpace(service.ID)
	if sessionID == "" || serviceID == "" || !ctrl.host.HasGateway() {
		return
	}
	uiState := ctrl.serviceUIState()
	uiKey := ctrl.sessionServiceUIKey(sessionID, serviceID)
	open := !uiState.LogsOpen[uiKey]
	uiState.LogsOpen[uiKey] = open
	if open {
		if _, loaded := uiState.Logs[uiKey]; !loaded && !uiState.LogsLoading[uiKey] {
			uiState.LogsLoading[uiKey] = true
			delete(uiState.LogsErr, uiKey)
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), sessionServiceRPCTimeout)
				out, err := ctrl.host.CallNodeSessionServiceLogs(ctx, sid, sessionID, serviceID, sessionServiceLogsTail)
				cancel()
				ctrl.host.PostHubUIUpdate(func() {
					delete(uiState.LogsLoading, uiKey)
					if err != nil {
						uiState.LogsErr[uiKey] = err.Error()
					} else {
						delete(uiState.LogsErr, uiKey)
						uiState.Logs[uiKey] = out
					}
					ctrl.host.InvalidateAllWindows()
				})
			}()
		}
	} else {
		delete(uiState.Logs, uiKey)
		delete(uiState.LogsErr, uiKey)
	}
	ctrl.host.InvalidateAllWindows()
}

func sameSessionServices(a, b []agentproto.SessionService) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID ||
			a[i].Name != b[i].Name ||
			a[i].Command != b[i].Command ||
			a[i].State != b[i].State ||
			a[i].Port != b[i].Port ||
			a[i].PID != b[i].PID ||
			a[i].Error != b[i].Error ||
			a[i].UpdatedAtMs != b[i].UpdatedAtMs {
			return false
		}
	}
	return true
}

// OpenWorkspacePopover opens the thread-details popover or switches to the requested sub-view.
func (ctrl *Controller) OpenWorkspacePopover(c *ui.Context, blockID, subView string) {
	if ctrl == nil || ctrl.host == nil || blockID == "" {
		return
	}
	st := ctrl.host.PaneState(blockID, true)
	if !st.Valid() {
		return
	}
	ctrl.host.ClearComposerOverlaysOnPopoverOpen(blockID)
	st.Commit.GitErr = ""
	st.Branch.BranchesErr = ""
	st.Branch.ScriptErr = ""

	sid, root, _, hasProj := ctrl.host.BlockEffectiveServerAndRoot(blockID)
	var sum kongrpc.FSGitSummaryOutput
	if hasProj && root != "" {
		sum, _, _ = ctrl.host.GitSummaryForServer(sid, root, "HEAD", true)
	}

	if subView == "git_action" {
		if st.Commit.GitActionMode == "" {
			st.Commit.GitActionMode = prefs.NormalizeDefaultGitAction(ctrl.host.DefaultGitAction())
		}
		ctrl.openCommitModal(blockID, st, st.Commit.GitActionMode, sid, root, sum)
		return
	}

	blk := BlockRef{ID: blockID}
	paneW := float32(0)
	if c != nil {
		paneW = ctrl.host.EstimatedCanvasWidth(c)
	}
	if _, inlineOK := ctrl.ResolveInlinePlacement(c, blk, st, paneW); inlineOK {
		if !ctrl.host.ThreadDetailsOpen() {
			ctrl.host.SetThreadDetailsOpen(true)
		}
		st.CloseAllMenus()
		switch subView {
		case "branches":
			st.MenusA.BranchMenuOpen = true
			if hasProj && root != "" {
				ctrl.LoadWorkspacePopoverBranches(blockID, st, sid, root)
			}
		case "open_in":
			st.MenusA.OpenInMenuOpen = true
		case "git_menu":
			st.MenusA.GitActionsMenuOpen = true
		}
		ctrl.host.InvalidateAllWindows()
		return
	}

	st.Branch.WorkspacePopoverOpen = true
	if c != nil && !ctrl.host.MotionDisabled(c) && !c.Instant() {
		st.Branch.WorkspacePopoverOpenedAt = c.Now()
	} else {
		st.Branch.WorkspacePopoverOpenedAt = time.Time{}
	}
	st.CloseAllMenus()
	if subView == "branches" {
		st.MenusA.BranchMenuOpen = true
		if hasProj && root != "" {
			ctrl.LoadWorkspacePopoverBranches(blockID, st, sid, root)
		}
	}
	ctrl.host.InvalidateAllWindows()
}

// OpenWorkspaceGitAction selects a git action mode and opens the workspace commit/PR dialog.
func (ctrl *Controller) OpenWorkspaceGitAction(c *ui.Context, blockID, mode string) {
	if ctrl == nil || ctrl.host == nil || blockID == "" {
		return
	}
	st := ctrl.host.PaneState(blockID, true)
	if st.Commit != nil {
		st.Commit.GitActionMode = prefs.NormalizeDefaultGitAction(mode)
	}
	ctrl.OpenWorkspacePopover(c, blockID, "git_action")
}

// LoadWorkspacePopoverBranches triggers an async branch list fetch for the block's repository root.
func (ctrl *Controller) LoadWorkspacePopoverBranches(blockID string, st PaneState, sid, root string) {
	if ctrl == nil || ctrl.host == nil || st.Branch == nil || root == "" || st.Branch.BranchesLoading {
		return
	}
	st.Branch.BranchesLoading = true
	st.Branch.BranchesErr = ""
	ctrl.host.FetchGitBranchesForServer(sid, root, func(out kongrpc.FSGitBranchesOutput, err error) {
		cur := ctrl.host.PaneState(blockID, false)
		if cur.Branch == nil {
			return
		}
		cur.Branch.BranchesLoading = false
		if err != nil {
			cur.Branch.BranchesErr = err.Error()
		} else {
			cur.Branch.BranchesRoot = root
			cur.Branch.Branches = out.Branches
		}
		ctrl.host.InvalidateAllWindows()
	})
}

func (ctrl *Controller) prepareWorkspaceGitActionForm(st PaneState, sid, root string, sum kongrpc.FSGitSummaryOutput) {
	if st.Commit == nil {
		return
	}
	genKey := sid + "::" + root
	if st.Commit.GitMsgGenKey != genKey {
		st.Commit.GitMsgGenKey = genKey
		st.Commit.GitMsg = ""
		st.Commit.GitMsgDirty = false
		st.Commit.PRTitle = ""
		st.Commit.PRBase = ""
	}
	st.Commit.GitErr = ""
	st.Commit.GitStageAll = len(sum.Files) > 0 && !sum.HasStaged
	if st.Commit.GitActionMode == "create_pr" && strings.TrimSpace(st.Commit.PRBase) == "" {
		if sum.DefaultBranch != "" && sum.DefaultBranch != sum.Branch {
			st.Commit.PRBase = sum.DefaultBranch
		}
	}
}

func (ctrl *Controller) requestWorkspaceCommitMessage(blockID string, st PaneState, sid, root string) {
	if st.Commit == nil || root == "" || st.Commit.GitMsgGenLoading {
		return
	}
	st.Commit.GitMsgGenLoading = true
	st.Commit.GitErr = ""
	ctrl.host.ExecGitActionForServer(sid, kongrpc.FSGitActionInput{
		Path:   root,
		Action: "generate_message",
	}, func(out kongrpc.FSGitActionOutput, err error) {
		cur := ctrl.host.PaneState(blockID, false)
		if cur.Commit == nil {
			return
		}
		cur.Commit.GitMsgGenLoading = false
		if err != nil {
			cur.Commit.GitErr = err.Error()
			ctrl.host.QueueErrorToast(err)
		} else if strings.TrimSpace(out.GeneratedMessage) != "" && !cur.Commit.GitMsgDirty {
			cur.Commit.GitMsg = strings.TrimSpace(out.GeneratedMessage)
			if cur.Commit.GitActionMode == "create_pr" && strings.TrimSpace(cur.Commit.PRTitle) == "" {
				firstLine, _, _ := strings.Cut(cur.Commit.GitMsg, "\n")
				cur.Commit.PRTitle = strings.TrimSpace(firstLine)
			}
		} else if strings.TrimSpace(out.GeneratedMessage) == "" && !cur.Commit.GitMsgDirty {
			cur.Commit.GitErr = ctrl.host.Messages().GitChangesCleanTitle()
		}
		ctrl.host.InvalidateAllWindows()
	})
}

func (ctrl *Controller) attachVisibilityContextMenu(c *ui.Context, p kit.Palette, el ui.Element, key string, tx locales.Messages) {
	items := []MenuActionItem{
		{Label: tx.TdShowInThreadDetails(), Disabled: true},
		{Separator: true},
	}
	for _, spec := range prefs.AllThreadDetailsItemSpecs {
		itemID := spec.ID
		vis := ctrl.host.IsItemVisible(itemID)
		lbl := ItemLabel(tx, itemID)
		items = append(items, MenuActionItem{
			Label:   lbl,
			Checked: vis,
			Run:     func() { ctrl.host.SetItemVisible(itemID, !vis) },
		})
	}
	items = append(items,
		MenuActionItem{Separator: true},
		MenuActionItem{
			Label:    tx.TdResetToDefault(),
			Disabled: ctrl.host.IsDefaultVisibility(),
			Run:      func() { ctrl.host.ResetVisibility() },
		},
	)
	ctrl.host.AttachAdaptiveContextMenu(c, p, el, key, tx.TdShowInThreadDetails(), items)
}

// RenderHeaderActions renders the workspace action cluster on regular agent chat headers.
func (ctrl *Controller) RenderHeaderActions(c *ui.Context, args HeaderActionsArgs) {
	t, p, tx, blk, headerActionTone, actionGap :=
		args.Theme, args.Palette, args.Tx, args.Block, args.HeaderActionTone, args.ActionGap
	st := ctrl.host.PaneState(blk.ID, true)
	if !st.Valid() {
		return
	}
	disableMotion := ctrl.host.MotionDisabled(c)

	paneW := args.LeafW
	if paneW <= 0 {
		paneW = blk.LastBounds.W
	}
	if paneW <= 0 {
		paneW = ctrl.host.EstimatedCanvasWidth(c)
	}
	_, inlineMode := ctrl.ResolveInlinePlacement(c, blk, st, paneW)
	if inlineMode && st.Branch.WorkspacePopoverOpen {
		st.Branch.WorkspacePopoverOpen = false
	}
	detailsActive := (inlineMode && ctrl.host.ThreadDetailsOpen()) || (!inlineMode && st.Branch.WorkspacePopoverOpen)

	var menuBtn ui.Element
	ui.Row(c.Key("leaf-hdr-actions-" + blk.ID)).Shrink(0).Gap(actionGap).AlignItems(ui.Center).Children(func() {
		renderHdrBtn := func(key string, icon kit.IconRef, label string, active bool, onClick func()) ui.Element {
			size := kit.WorkspaceControlSize(c, 24)
			r := float32(6)
			if kit.UsesTouchControls(c) {
				size = max(size, 38)
				r = 8
			}
			btn := ui.ButtonBase(c.Key(key)).Size(size, size).Center().Shrink(0).Radius(r).
				Label(label).Tooltip(label).AccessSelected(active)
			tone := headerActionTone
			if active {
				btn.Background(p.SurfaceSubtle)
				tone = p.Accent
			}
			if btn.Pressed() {
				btn.Background(p.Pressed)
				tone = p.Text
			} else if kit.TouchHover(c, btn) {
				btn.Background(p.Hover)
				tone = p.Text
			}
			kit.ApplyHoverColorTransition(c, btn)
			kit.ApplyTouchPressScale(c, btn, 0.92, disableMotion)
			btn.Children(func() { icon.ActionView(c, tone) })
			kit.BindTouchClick(c, btn, func() {
				ctrl.host.TouchHapticSelection(c)
				if onClick != nil {
					onClick()
				}
			})
			return btn
		}

		if args.ShowUnzoom && args.OnToggleZoom != nil {
			renderHdrBtn("ws-hdr-unzoom-"+blk.ID, kit.UnzoomIcon, tx.LayoutUnzoom(), false, args.OnToggleZoom)
		}

		if blk.SessionID != "" {
			sv := ctrl.host.SessionViewInfo(blk.SessionID)
			renderHdrBtn("ws-hdr-refresh-"+blk.ID, kit.RefreshIcon, tx.WorkspaceForceRefreshTooltip(), sv.ForceRefreshing, func() {
				ctrl.host.ForceRefreshSession(blk.SessionID)
			})
		}

		menuBtn = renderHdrBtn("ws-hdr-menu-"+blk.ID, kit.WSMenuHeaderIcon, tx.WorkspaceMenuTooltip(), detailsActive, func() {
			if inlineMode {
				next := !ctrl.host.ThreadDetailsOpen()
				ctrl.host.SetThreadDetailsOpen(next)
				if !next {
					st.CloseAllMenus()
				} else {
					sid, root, _, hasProj := ctrl.host.BlockEffectiveServerAndRoot(blk.ID)
					if hasProj && root != "" {
						ctrl.host.GitSummaryForServer(sid, root, "HEAD", true)
					}
				}
				return
			}
			if st.Branch.WorkspacePopoverOpen {
				st.Branch.WorkspacePopoverOpen = false
				st.CloseAllMenus()
				return
			}
			ctrl.OpenWorkspacePopover(c, blk.ID, "")
		})

		if !args.RightPanelOpen {
			renderHdrBtn("ws-hdr-term-"+blk.ID, kit.WSTerminalDrawerIcon, tx.WorkspaceToggleTerminalTooltip(), args.TermOpen, func() {
				ctrl.host.ToggleTerminalSplit(blk.ID)
			})

			changesBtn := renderHdrBtn("ws-hdr-changes-"+blk.ID, kit.WSChangesPanelIcon, tx.WorkspaceToggleChangesTooltip(), false, func() {
				ctrl.host.ToggleRightPanel(blk.ID)
			})
			if args.HiddenRightPanelTabs > 0 {
				changesBtn.Tooltip(tx.WorkspaceToggleChangesHiddenTooltip(args.HiddenRightPanelTabs))
				changesBtn.DrawOver(func(pt *ui.Painter, r ui.Rect) {
					dotSz := float32(5)
					pt.Fill(ui.Rect{X: r.X + r.W - dotSz - 3, Y: r.Y + 3, W: dotSz, H: dotSz}, p.Accent, dotSz/2)
				})
			}

			if args.CanClosePane && args.OnClosePane != nil {
				renderHdrBtn("ws-hdr-close-"+blk.ID, kit.CloseIcon, tx.LayoutClosePane(), false, args.OnClosePane)
			}
		}
	})

	if !inlineMode && (st.Branch.WorkspacePopoverOpen || kit.IsPhoneWorkspace(c)) {
		ctrl.renderNarrowPopover(c, ctrlArgs{t: t, p: p, tx: tx, blk: blk, st: st}, menuBtn)
	}
}

// RenderPopoverSheet renders the thread-details sheet anchored to a compact header button.
func (ctrl *Controller) RenderPopoverSheet(
	c *ui.Context, t *ui.Theme, p kit.Palette, tx locales.Messages, blk BlockRef, anchor ui.Element,
) {
	st := ctrl.host.PaneState(blk.ID, false)
	if !st.Valid() {
		return
	}
	ctrl.renderNarrowPopover(c, ctrlArgs{t: t, p: p, tx: tx, blk: blk, st: st}, anchor)
}

func (ctrl *Controller) renderNarrowPopover(c *ui.Context, args ctrlArgs, anchor ui.Element) {
	t, p, tx, blk, st := args.t, args.p, args.tx, args.blk, args.st
	if !st.Valid() {
		return
	}
	if !st.Branch.WorkspacePopoverOpen && !kit.IsPhoneWorkspace(c) {
		return
	}
	surf := ctrl.host.AgentSurfaces(t, p)
	disableMotion := ctrl.host.MotionDisabled(c)

	kit.PhonePopoverOrSheet(c, anchor, kit.PhonePopoverSheetOpts{
		Key:              "ws-pop-sheet-" + blk.ID,
		Open:             &st.Branch.WorkspacePopoverOpen,
		Title:            tx.WorkspaceMenuTooltip(),
		SheetBg:          surf.PopoverBg,
		BorderCol:        surf.PopoverBorder,
		DragHeaderHeight: 62,
		OnOpenSheet:      func() { ctrl.host.ClearComposerFocus(blk.ID) },
	}, func(panel ui.Element, sheet bool) {
		c.OnWindowShortcut(0, ui.KeyEscape, func() {
			if st.AnyMenuOpen() {
				st.CloseAllMenus()
				return
			}
			st.Branch.WorkspacePopoverOpen = false
		})
		if sheet {
			ctrl.renderNarrowSheetContent(c, args, surf, disableMotion)
			return
		}
		ctrl.renderNarrowDesktopPopover(c, args, panel, surf)
	})
}

func (ctrl *Controller) renderNarrowSheetContent(c *ui.Context, args ctrlArgs, surf kit.AgentSurfaceSpec, disableMotion bool) {
	t, p, tx, blk, st := args.t, args.p, args.tx, args.blk, args.st
	tones := ctrl.host.AgentChatTones(t, p)
	btnSz := ctrl.host.TouchControlSize(c, 28)
	ui.Row(c).FillWidth().Padding(0, 2, 6, 4).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Text(c, tx.TdTitle()).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text).
			SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		visBtn := ui.ButtonBase(c.Key("ws-sheet-vis-"+blk.ID)).Size(btnSz, btnSz).Radius(btnSz / 2).Center().Shrink(0).
			Label(tx.TdShowInThreadDetails()).Tooltip(tx.TdShowInThreadDetails())
		visBtn.Children(func() {
			pill := ui.Box(c).Size(36, 36).Radius(18).Center().Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder)
			if st.MenusA.VisibilityMenuOpen {
				pill.Background(surf.RowSelected)
			} else if visBtn.Pressed() {
				pill.Background(p.Pressed)
			} else if kit.TouchHover(c, visBtn) {
				pill.Background(surf.RowHover)
			}
			kit.ApplyInteractivePressScaleTarget(c, visBtn, pill, kit.DesktopPressScaleFromTouch(0.92), 0.92, disableMotion)
			pill.Children(func() { kit.TdSlidersIcon.StandardView(c, tones.Secondary) })
		})
		kit.BindTouchClick(c, visBtn, func() {
			ctrl.host.TouchHapticSelection(c)
			next := !st.MenusA.VisibilityMenuOpen
			st.CloseAllMenus()
			st.MenusA.VisibilityMenuOpen = next
		})
		if st.MenusA.VisibilityMenuOpen || kit.IsPhoneWorkspace(c) {
			ctrl.renderVisibilityPopover(c, ctrlArgs{p: p, tones: tones, surf: surf, tx: tx, blk: blk, st: st}, visBtn)
		}
		closeBtn := ui.ButtonBase(c.Key("ws-sheet-close-"+blk.ID)).Size(btnSz, btnSz).Radius(btnSz / 2).Center().Shrink(0).
			Label(tx.LayoutClosePane())
		closeBtn.Children(func() {
			pill := ui.Box(c).Size(36, 36).Radius(18).Center().Background(surf.SegmentTrackBg).Border(0.5, surf.PopoverBorder)
			if closeBtn.Pressed() {
				pill.Background(p.Pressed)
			} else if kit.TouchHover(c, closeBtn) {
				pill.Background(surf.RowHover)
			}
			kit.ApplyInteractivePressScaleTarget(c, closeBtn, pill, kit.DesktopPressScaleFromTouch(0.92), 0.92, disableMotion)
			pill.Children(func() { kit.CloseIcon.StandardView(c, tones.Secondary) })
		})
		kit.BindTouchClick(c, closeBtn, func() {
			ctrl.host.TouchHapticLight(c)
			st.CloseAllMenus()
			st.Branch.WorkspacePopoverOpen = false
		})
	})
	_, _, _, safeBottom := ctrl.host.ViewportKeyboardState()
	ui.Scroll(c.Key("ws-pop-sheet-scroll-"+blk.ID)).FillWidth().Grow(1).MinHeight(0).
		TrackScroll(&st.Layout.CardScroll).ScrollbarAxes(false, true).Children(func() {
		ui.Column(c).FillWidth().Padding(0, 0, max(float32(14), safeBottom+8), 0).Children(func() {
			ctrl.renderCardBody(c, cardArgs{t: t, p: p, tx: tx, blk: blk, st: st, density: DensityFull, inSheet: true})
		})
	})
}

func (ctrl *Controller) renderNarrowDesktopPopover(c *ui.Context, args ctrlArgs, panel ui.Element, surf kit.AgentSurfaceSpec) {
	t, p, tx, blk, st := args.t, args.p, args.tx, args.blk, args.st
	winW, winH := c.Size()
	top, right, bottom, left := c.SafeArea()
	popW := CardWidth
	if winW > 0 {
		popW = min(CardWidth, max(240, winW-left-right-24))
	}
	popoverMaxH := float32(520)
	if winH > 0 {
		popoverMaxH = max(180, min(winH-104, winH-top-bottom-56))
	}
	density := ResolveCardDensity(popoverMaxH, st.Layout.CardCoreFullH, st.Layout.CardCoreCompactH)
	panel.Width(popW).MaxHeight(popoverMaxH).Radius(16).Padding(0).Clip().
		Background(surf.PopoverBg).Border(1, surf.PopoverBorder).
		Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.24))
	ctrl.attachVisibilityContextMenu(c, p, panel, "td-vis-pop-"+blk.ID, tx)
	panel.Children(func() {
		if ctrl.host.UseTouchUI(c) {
			tones := ctrl.host.AgentChatTones(t, p)
			btnSz := ctrl.host.TouchControlSize(c, 28)
			ui.Row(c).FillWidth().Padding(6, 8, 2, 12).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, tx.TdTitle()).FontSize(kit.FontBody).FontWeight(kit.WeightStrong).TextColor(tones.Secondary).
					SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
				visBtn := ui.ButtonBase(c.Key("ws-pop-vis-"+blk.ID)).Size(btnSz, btnSz).Radius(8).Center().Shrink(0).
					Label(tx.TdShowInThreadDetails()).Tooltip(tx.TdShowInThreadDetails())
				if st.MenusA.VisibilityMenuOpen {
					visBtn.Background(surf.RowSelected)
				} else if visBtn.Pressed() {
					visBtn.Background(p.Pressed)
				} else if visBtn.Hovered() {
					visBtn.Background(surf.RowHover)
				}
				visBtn.Children(func() { kit.TdSlidersIcon.StandardView(c, tones.Secondary) })
				visBtn.OnClick(func() {
					next := !st.MenusA.VisibilityMenuOpen
					st.CloseAllMenus()
					st.MenusA.VisibilityMenuOpen = next
				})
				if st.MenusA.VisibilityMenuOpen || kit.PhoneSheetShown(c, "td-vis-pop-"+blk.ID) {
					ctrl.renderVisibilityPopover(c, ctrlArgs{p: p, tones: tones, surf: surf, tx: tx, blk: blk, st: st}, visBtn)
				}
			})
		}
		ui.Scroll(c.Key("td-popover-scroll-"+blk.ID)).FillWidth().MaxHeight(popoverMaxH).
			TrackScroll(&st.Layout.CardScroll).ScrollbarAxes(false, true).Children(func() {
			ctrl.renderCardBody(c, cardArgs{t: t, p: p, tx: tx, blk: blk, st: st, density: density, inSheet: false})
		})
	})
}

// RenderResidentOverlay renders the inline resident card and any open script/commit modal dialogs.
func (ctrl *Controller) RenderResidentOverlay(c *ui.Context, args ResidentOverlayArgs) {
	if ctrl == nil || ctrl.host == nil {
		return
	}
	blk := args.Block
	st := ctrl.host.PaneState(blk.ID, false)
	if !ctrl.host.CanShowThreadDetails(blk.ID) || !st.Valid() {
		return
	}
	sid, root, proj, hasProj := ctrl.host.BlockEffectiveServerAndRoot(blk.ID)

	surf := ctrl.host.AgentSurfaces(args.Theme, args.Palette)
	tones := ctrl.host.AgentChatTones(args.Theme, args.Palette)
	placement, inlineOK := ctrl.ResolveInlinePlacement(c, blk, st, args.PaneW)
	if inlineOK && st.Branch.WorkspacePopoverOpen {
		st.Branch.WorkspacePopoverOpen = false
	}
	var sum kongrpc.FSGitSummaryOutput
	needSum := (inlineOK && ctrl.host.ThreadDetailsOpen()) || st.Layout.CommitDialogOpen
	if needSum && hasProj && root != "" {
		sum, _, _ = ctrl.host.GitSummaryForServer(sid, root, "HEAD", false)
	}

	if inlineOK && ctrl.host.ThreadDetailsOpen() {
		density := ResolveCardDensity(placement.Height, st.Layout.CardCoreFullH, st.Layout.CardCoreCompactH)
		card := ui.Column(c.Key("td-resident-card-"+blk.ID)).
			Absolute().Top(placement.Y).Right(placement.Right).ZIndex(20).
			Width(placement.Width).MaxHeight(placement.Height).
			Radius(16).Clip().
			Background(surf.PopoverBg).Border(1, surf.PopoverBorder).
			Shadow(0, 10, 30, 0, ui.RGBA(0, 0, 0, 0.16))
		kit.ApplyCardEnterExit(c, card, -6)
		card.HandleInput(func(ev ui.InputEvent) bool {
			return false
		})
		ctrl.attachVisibilityContextMenu(c, args.Palette, card, "td-vis-card-"+blk.ID, args.Tx)
		card.Children(func() {
			ui.Scroll(c.Key("td-resident-scroll-"+blk.ID)).FillWidth().MaxHeight(placement.Height).
				TrackScroll(&st.Layout.CardScroll).ScrollbarAxes(false, true).Children(func() {
				ctrl.renderCardBody(c, cardArgs{t: args.Theme, p: args.Palette, tx: args.Tx, blk: blk, st: st, density: density, inSheet: false})
			})
		})
	}

	if st.MenusB.ScriptModalOpen || st.Layout.CommitDialogOpen {
		ctrl.renderModals(c, ctrlArgs{
			t: args.Theme, p: args.Palette, tones: tones, surf: surf, tx: args.Tx, blk: blk, st: st,
			sid: sid, root: root, proj: proj, hasProj: hasProj, sum: sum,
		})
	}
}

func (ctrl *Controller) styleRow(c *ui.Context, btn ui.Element, p kit.Palette, surf kit.AgentSurfaceSpec, active, disabled bool) {
	kit.StyleThreadDetailsRow(c, btn, kit.ThreadDetailsRowOpts{
		Palette:       p,
		Surface:       surf,
		Active:        active,
		Disabled:      disabled,
		DisableMotion: ctrl.host.MotionDisabled(c),
		MinHeight:     ctrl.host.TouchControlSize(c, 34),
		OnHaptic:      func() { ctrl.host.TouchHapticSelection(c) },
	})
}
