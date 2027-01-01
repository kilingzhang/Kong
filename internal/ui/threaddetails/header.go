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

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/live"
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
func (ctrl *Controller) OpenWorkspacePopover(blockID, subView string) {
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
	if _, inlineOK := ctrl.ResolveInlinePlacement(blk, st, ctrl.host.EstimatedCanvasWidth()); inlineOK {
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
func (ctrl *Controller) OpenWorkspaceGitAction(blockID, mode string) {
	if ctrl == nil || ctrl.host == nil || blockID == "" {
		return
	}
	st := ctrl.host.PaneState(blockID, true)
	if st.Commit != nil {
		st.Commit.GitActionMode = prefs.NormalizeDefaultGitAction(mode)
	}
	ctrl.OpenWorkspacePopover(blockID, "git_action")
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
			cur.Commit.GitErr = ctrl.host.Tx().GitChangesCleanTitle()
		}
		ctrl.host.InvalidateAllWindows()
	})
}

func (ctrl *Controller) attachVisibilityContextMenu(p kit.Palette, el ui.Element, key string, tx locales.Messages) {
	ctrl.host.AttachAdaptiveContextMenu(p, el, key, tx.TdShowInThreadDetails(), func() []MenuActionItem {
		items := []MenuActionItem{
			{Label: tx.TdShowInThreadDetails(), Disabled: true},
			{Separator: true},
		}
		for _, spec := range prefs.AllThreadDetailsItemSpecs {
			shown := ctrl.host.IsItemVisible(spec.ID)
			items = append(items, MenuActionItem{
				Label:   ItemLabel(tx, spec.ID),
				Checked: shown,
				Run:     func() { ctrl.host.SetItemVisible(spec.ID, !shown) },
			})
		}
		return append(items,
			MenuActionItem{Separator: true},
			MenuActionItem{
				Label:    tx.TdResetToDefault(),
				Disabled: ctrl.host.IsDefaultVisibility(),
				Run:      func() { ctrl.host.ResetVisibility() },
			},
		)
	})
}

// headerButton is one icon button in a chat's header.
type headerButton struct {
	key    string
	icon   kit.IconRef
	label  func() string
	active func() bool // Nil: never on.
	run    func()
}

// render draws the button in the tone of the header, and brighter under the
// pointer.
func (b headerButton) render(p kit.Palette, tone style.Color) ui.Element {
	size, radius := kit.WorkspaceControlSize(24), float32(6)
	if kit.UsesTouchControls() {
		size, radius = max(size, 38), 8
	}
	live.Else(&b.active, false)
	btn := ui.ButtonBase().Key(b.key).Label(b.label).Tooltip(b.label).AccessSelected(b.active).
		Style(style.Width(size), style.Height(size), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true), style.Radius(radius))
	down, over := kit.Down(btn), kit.Over(btn)
	btn.Style(live.Style(func() style.Attr {
		switch {
		case down():
			return style.Background(p.Pressed)
		case over():
			return style.Background(p.Hover)
		case b.active():
			return style.Background(p.SurfaceSubtle)
		}
		return style.Of()
	}))
	kit.ApplyHoverColorTransition(btn)
	kit.ApplyTouchPressScale(btn, 0.92, kit.MotionContextDisabled())
	btn.Children(func() {
		b.icon.ActionView(live.Of(func() style.Color {
			switch {
			case down() || over():
				return p.Text
			case b.active():
				return p.Accent
			}
			return tone
		}))
	})
	kit.BindTouchClick(btn, func() {
		kit.PlayTouchHapticSelection()
		b.run()
	})
	return btn
}

// RenderHeaderActions draws the buttons at the end of a chat's header, and the
// details that open from them where the chat has no room for the card.
func (ctrl *Controller) RenderHeaderActions(args HeaderActionsArgs) {
	live.View(func() {
		p, tx := args.Palette, args.Tx
		blk := live.Read(args.Block)
		st := live.Read(func() PaneState { return ctrl.host.PaneState(blk.ID, true) })
		if !st.Valid() {
			return
		}

		inline := live.Of(func() bool {
			w := args.LeafW()
			if w <= 0 {
				w = ctrl.host.EstimatedCanvasWidth()
			}
			_, inline := ctrl.ResolveInlinePlacement(blk, st, w)
			return inline
		})
		live.Sync(func() {
			if inline() {
				st.Branch.WorkspacePopoverOpen = false
			}
		})

		always := func(label string) func() string { return func() string { return label } }
		show := func(b headerButton) ui.Element { return b.render(p, args.HeaderActionTone) }

		var menu ui.Element
		ui.Row().Key("leaf-hdr-actions-"+blk.ID).Style(style.NoShrink(true), style.Gap(args.ActionGap), style.Align(style.Center)).Children(func() {
			live.Show(func() bool { return args.Pane().Zoomed }, func() {
				show(headerButton{key: "ws-hdr-unzoom-" + blk.ID, icon: kit.UnzoomIcon, label: always(tx.LayoutUnzoom()), run: args.OnToggleZoom})
			})
			if blk.SessionID != "" {
				show(headerButton{
					key: "ws-hdr-refresh-" + blk.ID, icon: kit.RefreshIcon, label: always(tx.WorkspaceForceRefreshTooltip()),
					active: live.Of(func() bool { return ctrl.host.SessionViewInfo(blk.SessionID).ForceRefreshing }),
					run:    func() { ctrl.host.ForceRefreshSession(blk.SessionID) },
				})
			}
			menu = show(headerButton{
				key: "ws-hdr-menu-" + blk.ID, icon: kit.WSMenuHeaderIcon, label: always(tx.WorkspaceMenuTooltip()),
				active: live.Of(func() bool {
					if inline() {
						return ctrl.host.ThreadDetailsOpen()
					}
					return st.Branch.WorkspacePopoverOpen
				}),
				run: func() { ctrl.toggleDetails(blk.ID, st, inline()) },
			})
			live.Show(func() bool { return !args.Pane().RightPanelOpen }, func() {
				show(headerButton{
					key: "ws-hdr-term-" + blk.ID, icon: kit.WSTerminalDrawerIcon, label: always(tx.WorkspaceToggleTerminalTooltip()),
					active: live.Of(func() bool { return args.Pane().TermOpen }),
					run:    func() { ctrl.host.ToggleTerminalSplit(blk.ID) },
				})

				// How many tabs wait behind the closed panel.
				hidden := live.Of(func() int { return args.Pane().HiddenRightPanelTabs })
				changes := show(headerButton{
					key: "ws-hdr-changes-" + blk.ID, icon: kit.WSChangesPanelIcon, label: always(tx.WorkspaceToggleChangesTooltip()),
					run: func() { ctrl.host.ToggleRightPanel(blk.ID) },
				})
				changes.Tooltip(live.Of(func() string {
					if n := hidden(); n > 0 {
						return tx.WorkspaceToggleChangesHiddenTooltip(n)
					}
					return tx.WorkspaceToggleChangesTooltip()
				}))
				changes.DrawOver(func(pt *ui.Painter, r ui.Rect) {
					if hidden() > 0 {
						const dot = 5
						pt.Fill(ui.Rect{X: r.X + r.W - dot - 3, Y: r.Y + 3, W: dot, H: dot}, p.Accent, dot/2.0)
					}
				})

				live.Show(func() bool { return args.Pane().CanClose }, func() {
					show(headerButton{key: "ws-hdr-close-" + blk.ID, icon: kit.CloseIcon, label: always(tx.LayoutClosePane()), run: args.OnClosePane})
				})
			})
		})

		live.Show(func() bool { return !inline() && (st.Branch.WorkspacePopoverOpen || kit.IsPhoneWorkspace()) }, func() {
			ctrl.renderNarrowPopover(ctrlArgs{t: args.Theme, p: p, tx: tx, blk: live.Just(blk), st: live.Just(st)}.known(), menu)
		})
	})
}

// toggleDetails opens or closes the details of a chat: its card where that has
// room, else the popover of its header.
func (ctrl *Controller) toggleDetails(blockID string, st PaneState, inline bool) {
	switch {
	case !inline && !st.Branch.WorkspacePopoverOpen:
		ctrl.OpenWorkspacePopover(blockID, "")
	case !inline:
		st.Branch.WorkspacePopoverOpen = false
		st.CloseAllMenus()
	case ctrl.host.ThreadDetailsOpen():
		ctrl.host.SetThreadDetailsOpen(false)
		st.CloseAllMenus()
	default:
		ctrl.host.SetThreadDetailsOpen(true)
		sid, root, _, known := ctrl.host.BlockEffectiveServerAndRoot(blockID)
		if known && root != "" {
			ctrl.host.GitSummaryForServer(sid, root, "HEAD", true)
		}
	}
}

// RenderPopoverSheet renders the thread-details sheet anchored to a compact header button.
func (ctrl *Controller) RenderPopoverSheet(
	t *ui.Theme, p kit.Palette, tx locales.Messages, blk func() BlockRef, anchor ui.Element,
) {
	st := live.Of(func() PaneState { return ctrl.host.PaneState(blk().ID, false) })
	live.Show(func() bool { return st().Valid() }, func() {
		ctrl.renderNarrowPopover(ctrlArgs{t: t, p: p, tx: tx, blk: blk, st: st}.known(), anchor)
	})
}

func (ctrl *Controller) renderNarrowPopover(args ctrlArgs, anchor ui.Element) {
	live.View(func() {
		t := args.t
		p := args.p
		tx := args.tx
		blk := live.Of(args.blk)
		st := live.Read(args.st)
		live.Show(func() bool { return st.Valid() }, func() {
			if live.Read(func() bool { return !st.Branch.WorkspacePopoverOpen && !kit.IsPhoneWorkspace() }) {
				return
			}
			surf := ctrl.host.AgentSurfaces(t, p)
			disableMotion := kit.MotionContextDisabled()

			kit.PhonePopoverOrSheet(anchor, kit.PhonePopoverSheetOpts{
				Key:              live.Read(func() string { return "ws-pop-sheet-" + blk().ID }),
				Open:             live.Field(func() *bool { return &st.Branch.WorkspacePopoverOpen }),
				Title:            tx.WorkspaceMenuTooltip(),
				SheetBg:          surf.PopoverBg,
				BorderCol:        surf.PopoverBorder,
				DragHeaderHeight: 62,
				OnOpenSheet:      func() { ctrl.host.ClearComposerFocus(blk().ID) },
			}, func(panel ui.Element, sheet bool) {
				ui.Shortcut(0, ui.KeyEscape, func() {
					if st.AnyMenuOpen() {
						st.CloseAllMenus()
						return
					}
					st.Branch.WorkspacePopoverOpen = false
				})
				if sheet {
					ctrl.renderNarrowSheetContent(args, surf, disableMotion)
					return
				}
				ctrl.renderNarrowDesktopPopover(args, panel, surf)
			})
		})
	})
}

func (ctrl *Controller) renderNarrowSheetContent(args ctrlArgs, surf kit.AgentSurfaceSpec, disableMotion bool) {
	live.View(func() {
		t := args.t
		p := args.p
		tx := args.tx
		blk := live.Of(args.blk)
		st := live.Read(args.st)
		tones := ctrl.host.AgentChatTones(t, p)
		btnSz := kit.WorkspaceControlSize(28)
		ui.Row().Style(style.Width(style.Fill), style.Padding(0, 2, 6, 4), style.Gap(6), style.Align(style.Center), style.NoShrink(true)).Children(func() {
			ui.Text(tx.TdTitle()).Style(style.FontSize(kit.FontHeading), style.FontWeight(kit.WeightStrong), style.TextColor(p.Text), style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.MinWidth(0))
			visBtn := ui.ButtonBase().Key("ws-sheet-vis-"+blk().ID).Style(style.Width(btnSz), style.Height(btnSz), style.Radius(btnSz/2), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).
				Label(tx.TdShowInThreadDetails()).Tooltip(tx.TdShowInThreadDetails())
			visBtnDown := kit.Down(visBtn)
			visBtnOver := kit.Over(visBtn)
			visBtn.Children(func() {
				pill := ui.Box().Style(style.Width(36), style.Height(36), style.Radius(18), style.Align(style.Center), style.Justify(style.Center), style.Background(surf.SegmentTrackBg), style.BorderWidth(0.5), style.BorderColor(surf.PopoverBorder))
				pill.Style(live.Style(func() style.Attr {
					switch {
					case st.MenusA.VisibilityMenuOpen:
						return style.Background(surf.RowSelected)
					case visBtnDown():
						return style.Background(p.Pressed)
					case visBtnOver():
						return style.Background(surf.RowHover)
					}
					return style.Of()
				}))
				kit.ApplyInteractivePressScaleTarget(visBtn, pill, kit.DesktopPressScaleFromTouch(0.92), 0.92, disableMotion)
				pill.Children(func() { kit.TdSlidersIcon.StandardView(tones.Secondary) })
			})
			kit.BindTouchClick(visBtn, func() {
				kit.PlayTouchHapticSelection()
				next := !st.MenusA.VisibilityMenuOpen
				st.CloseAllMenus()
				st.MenusA.VisibilityMenuOpen = next
			})
			live.Show(func() bool { return st.MenusA.VisibilityMenuOpen || kit.IsPhoneWorkspace() }, func() {
				ctrl.renderVisibilityPopover(ctrlArgs{p: p, tones: tones, surf: surf, tx: tx, blk: blk, st: live.Just(st)}.known(), visBtn)
			})
			closeBtn := ui.ButtonBase().Key("ws-sheet-close-"+blk().ID).Style(style.Width(btnSz), style.Height(btnSz), style.Radius(btnSz/2), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).
				Label(tx.LayoutClosePane())
			closeBtnDown := kit.Down(closeBtn)
			closeBtnOver := kit.Over(closeBtn)
			closeBtn.Children(func() {
				pill := ui.Box().Style(style.Width(36), style.Height(36), style.Radius(18), style.Align(style.Center), style.Justify(style.Center), style.Background(surf.SegmentTrackBg), style.BorderWidth(0.5), style.BorderColor(surf.PopoverBorder))
				pill.Style(live.Style(func() style.Attr {
					switch {
					case closeBtnDown():
						return style.Background(p.Pressed)
					case closeBtnOver():
						return style.Background(surf.RowHover)
					}
					return style.Of()
				}))
				kit.ApplyInteractivePressScaleTarget(closeBtn, pill, kit.DesktopPressScaleFromTouch(0.92), 0.92, disableMotion)
				pill.Children(func() { kit.CloseIcon.StandardView(tones.Secondary) })
			})
			kit.BindTouchClick(closeBtn, func() {
				kit.PlayTouchHapticLight()
				st.CloseAllMenus()
				st.Branch.WorkspacePopoverOpen = false
			})
		})
		safeBottom := live.Of(func() float32 {
			_, _, _, safeBottom := ctrl.host.ViewportKeyboardState()
			return safeBottom
		})
		ui.ScrollView().Key("ws-pop-sheet-scroll-"+blk().ID).Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0)).
			TrackScroll(live.Read(func() *ui.ScrollState { return &st.Layout.CardScroll })).ScrollbarAxes(false, true).Children(func() {
			ui.Column().Style(style.Width(style.Fill), live.Style(func() style.Attr { return style.Padding(0, 0, max(float32(14), safeBottom()+8), 0) })).Children(func() {
				ctrl.renderCardBody(cardArgs{t: t, p: p, tx: tx, blk: blk, st: live.Of(func() PaneState { return st }), density: live.Just(DensityFull), inSheet: true})
			})
		})
	})
}

func (ctrl *Controller) renderNarrowDesktopPopover(args ctrlArgs, panel ui.Element, surf kit.AgentSurfaceSpec) {
	live.View(func() {
		c := ui.Current()
		t := args.t
		p := args.p
		tx := args.tx
		blk := live.Of(args.blk)
		st := live.Read(args.st)
		winW := func() float32 { return c.Size().Get().Width }
		winH := func() float32 { return c.Size().Get().Height }
		top := func() float32 { return c.SafeArea().Get().Top }
		right := func() float32 { return c.SafeArea().Get().Right }
		bottom := func() float32 { return c.SafeArea().Get().Bottom }
		left := func() float32 { return c.SafeArea().Get().Left }
		popW := live.Of(func() float32 {
			if winW() > 0 {
				return min(CardWidth, max(240, winW()-left()-right()-24))
			}
			return CardWidth
		})
		popoverMaxH := live.Of(func() float32 {
			if winH() > 0 {
				return max(180, min(winH()-104, winH()-top()-bottom()-56))
			}
			return 520
		})
		density := live.Of(func() Density {
			return ResolveCardDensity(popoverMaxH(), st.Layout.CardCoreFullH, st.Layout.CardCoreCompactH)
		})
		panel.Style(style.Width(popW), style.MaxHeight(popoverMaxH), style.Radius(16), style.Padding(0), style.Overflow(style.Clip), style.Background(surf.PopoverBg), style.BorderWidth(1), style.BorderColor(surf.PopoverBorder), style.Shadow(style.BoxShadow{X: 0, Y: 12, Blur: 32, Spread: 0, Color: style.RGBA(0, 0, 0, 0.24)}))
		ctrl.attachVisibilityContextMenu(p, panel, live.Read(func() string { return "td-vis-pop-" + blk().ID }), tx)
		panel.Children(func() {
			live.Show(func() bool { return kit.UsesTouchControls() }, func() {
				tones := ctrl.host.AgentChatTones(t, p)
				btnSz := kit.WorkspaceControlSize(28)
				ui.Row().Style(style.Width(style.Fill), style.Padding(6, 8, 2, 12), style.Gap(6), style.Align(style.Center), style.NoShrink(true)).Children(func() {
					ui.Text(tx.TdTitle()).Style(style.FontSize(kit.FontBody), style.FontWeight(kit.WeightStrong), style.TextColor(tones.Secondary), style.SingleLine(true), style.Ellipsis("…"), style.Grow(1), style.MinWidth(0))
					visBtn := ui.ButtonBase().Key("ws-pop-vis-"+blk().ID).Style(style.Width(btnSz), style.Height(btnSz), style.Radius(8), style.Align(style.Center), style.Justify(style.Center), style.NoShrink(true)).
						Label(tx.TdShowInThreadDetails()).Tooltip(tx.TdShowInThreadDetails())
					visBtn.Style(style.When(live.Of(func() bool { return st.MenusA.VisibilityMenuOpen }), style.Background(surf.RowSelected)))
					visBtn.Style(style.When(live.Of(func() bool { return !st.MenusA.VisibilityMenuOpen }), style.Hover(style.Background(surf.RowHover))))
					visBtn.Style(style.When(live.Of(func() bool { return !st.MenusA.VisibilityMenuOpen }), style.Pressed(style.Background(p.Pressed))))
					visBtn.Children(func() { kit.TdSlidersIcon.StandardView(tones.Secondary) })
					visBtn.OnClick(func() {
						next := !st.MenusA.VisibilityMenuOpen
						st.CloseAllMenus()
						st.MenusA.VisibilityMenuOpen = next
					})
					ctrl.renderVisibilityPopover(ctrlArgs{p: p, tones: tones, surf: surf, tx: tx, blk: blk, st: live.Just(st)}.known(), visBtn)
				})
			})
			ui.ScrollView().Key("td-popover-scroll-"+blk().ID).Style(style.Width(style.Fill), style.MaxHeight(popoverMaxH)).
				TrackScroll(live.Read(func() *ui.ScrollState { return &st.Layout.CardScroll })).ScrollbarAxes(false, true).Children(func() {
				ctrl.renderCardBody(cardArgs{t: t, p: p, tx: tx, blk: blk, st: live.Of(func() PaneState { return st }), density: density, inSheet: false})
			})
		})
	})
}

// place is where a pane works.
type place struct {
	sid, root string
	proj      agentproto.Project
	hasProj   bool
}

// RenderResidentOverlay renders the inline resident card and any open script/commit modal dialogs.
func (ctrl *Controller) RenderResidentOverlay(args ResidentOverlayArgs) {
	live.View(func() {
		if ctrl == nil || ctrl.host == nil {
			return
		}
		blk := live.Of(args.Block)
		st := live.Read(func() PaneState { return ctrl.host.PaneState(blk().ID, false) })
		live.Show(func() bool { return ctrl.host.CanShowThreadDetails(blk().ID) && st.Valid() }, func() {
			at := live.Of(func() place {
				var at place
				at.sid, at.root, at.proj, at.hasProj = ctrl.host.BlockEffectiveServerAndRoot(blk().ID)
				return at
			})

			surf := ctrl.host.AgentSurfaces(args.Theme, args.Palette)
			tones := ctrl.host.AgentChatTones(args.Theme, args.Palette)
			placement, inlineOK := live.Two(func() (CardPlacement, bool) { return ctrl.ResolveInlinePlacement(blk(), st, args.PaneW()) })
			if live.Read(func() bool { return inlineOK() && st.Branch.WorkspacePopoverOpen }) {
				live.Sync(func() {
					st.Branch.WorkspacePopoverOpen = false
				})
			}
			needSum := live.Of(func() bool { return (inlineOK() && ctrl.host.ThreadDetailsOpen()) || st.Layout.CommitDialogOpen })
			sum := live.Of(func() kongrpc.FSGitSummaryOutput {
				var sum kongrpc.FSGitSummaryOutput
				if at := at(); needSum() && at.hasProj && at.root != "" {
					sum, _, _ = ctrl.host.GitSummaryForServer(at.sid, at.root, "HEAD", false)
				}
				return sum
			})

			if live.Read(func() bool { return inlineOK() && ctrl.host.ThreadDetailsOpen() }) {
				density := live.Of(func() Density {
					return ResolveCardDensity(placement().Height, st.Layout.CardCoreFullH, st.Layout.CardCoreCompactH)
				})
				card := ui.Column().Key("td-resident-card-"+blk().ID).
					Style(style.Position(style.Absolute), live.Style(func() style.Attr { return style.Top(placement().Y) }), live.Style(func() style.Attr { return style.Right(placement().Right) }), style.ZIndex(20), live.Style(func() style.Attr { return style.Width(placement().Width) }), live.Style(func() style.Attr { return style.MaxHeight(placement().Height) }), style.Radius(16), style.Overflow(style.Clip), style.Background(surf.PopoverBg), style.BorderWidth(1), style.BorderColor(surf.PopoverBorder), style.Shadow(style.BoxShadow{X: 0, Y: 10, Blur: 30, Spread: 0, Color: style.RGBA(0, 0, 0, 0.16)}))
				kit.ApplyCardEnterExit(card, -6)
				ctrl.attachVisibilityContextMenu(args.Palette, card, live.Read(func() string { return "td-vis-card-" + blk().ID }), args.Tx)
				card.Children(func() {
					ui.ScrollView().Key("td-resident-scroll-"+blk().ID).Style(style.Width(style.Fill), live.Style(func() style.Attr { return style.MaxHeight(placement().Height) })).
						TrackScroll(live.Read(func() *ui.ScrollState { return &st.Layout.CardScroll })).ScrollbarAxes(false, true).Children(func() {
						ctrl.renderCardBody(cardArgs{t: args.Theme, p: args.Palette, tx: args.Tx, blk: blk, st: live.Of(func() PaneState { return st }), density: density, inSheet: false})
					})
				})
			}

			if live.Read(func() bool { return st.MenusB.ScriptModalOpen || st.Layout.CommitDialogOpen }) {
				ctrl.renderModals(ctrlArgs{
					t: args.Theme, p: args.Palette, tones: tones, surf: surf, tx: args.Tx, blk: blk, st: live.Just(st),
					sid: live.Read(func() string { return at().sid }), root: live.Of(func() string { return at().root }),
					proj: live.Of(func() agentproto.Project { return at().proj }), hasProj: live.Of(func() bool { return at().hasProj }), sum: sum,
				}.known())
			}
		})
	})
}

func (ctrl *Controller) styleRow(btn ui.Element, p kit.Palette, surf kit.AgentSurfaceSpec, active, disabled bool) {
	kit.StyleThreadDetailsRow(btn, kit.ThreadDetailsRowOpts{
		Palette:   p,
		Surface:   surf,
		Active:    func() bool { return active },
		Disabled:  func() bool { return disabled },
		MinHeight: kit.WorkspaceControlSize(34),
		OnHaptic:  func() { kit.PlayTouchHapticSelection() },
	})
}
