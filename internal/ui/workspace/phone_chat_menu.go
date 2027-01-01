package workspace

import (
	"cmp"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/ui/kit"
	"kong/locales"
)

// phoneMenuLayer is the layer whose panes the menu of a screen lists.
func phoneMenuLayer(win *kit.WorkspaceWindow) *kit.WindowLayer {
	for _, layer := range win.Layers {
		if layer != nil && layer.Kind == kit.LayerKindTiled {
			return layer
		}
	}
	if len(win.Layers) > 0 {
		return win.Layers[0]
	}
	return nil
}

// PhoneChatMenu gives the menu of the chat in blk to a button of its message
// box, where the thumb is. It is nil where the box does not carry the menu: off
// the phone, in a Bot's chat and a hive, and on screens without a message box,
// which have the button in the bar at the top.
func (w *Controller) PhoneChatMenu(blk *kit.UIBlock) func(p kit.Palette, btn ui.Element) {
	if !w.NavA.PhoneWorkspace || blk == nil || blk.Kind != kit.BlockKindAgentChat || blk.RoomID != "" || blk.SessionID == "" {
		return nil
	}
	sess, ok := w.host.FindSession(blk.SessionID)
	if !ok || sess.IsBotChat() || sess.IsProviderNativeSubagent() {
		return nil
	}
	return func(p kit.Palette, btn ui.Element) {
		w.attachMenuButton(p, btn, "phone-chat-menu-"+blk.ID, func() string {
			sess, _ := w.host.FindSession(blk.SessionID)
			return cmp.Or(cleanAgentLabel(citation.PromptDisplayText(sess.Title)), w.host.Tx().AgentUntitledSession())
		}, func() []kit.ActionSheetItem { return w.phoneMenu(blk) })
	}
}

// phoneMenu is the menu of the screen in front, whose pane is blk.
func (w *Controller) phoneMenu(blk *kit.UIBlock) []kit.ActionSheetItem {
	wl := w.EnsureLayout()
	win := wl.ActiveWindow()
	if win == nil {
		return nil
	}
	return w.buildPhoneNavOverflowActions(w.host.Tx(), wl, win, phoneMenuLayer(win), blk)
}

func (w *Controller) buildPhoneNavOverflowActions(
	tx locales.Messages,
	wl *kit.WorkspaceLayout,
	win *kit.WorkspaceWindow,
	layer *kit.WindowLayer,
	blk *kit.UIBlock,
) []kit.ActionSheetItem {
	var items []kit.ActionSheetItem
	appendSep := func() {
		if len(items) > 0 && !items[len(items)-1].Separator {
			items = append(items, kit.ActionSheetItem{Separator: true})
		}
	}
	if w.NavA.PhoneWorkspace && layer != nil && layer.Layout != nil && wl != nil && win != nil {
		var paneIDs []string
		kit.CollectLeafBlockIDs(layer.Layout, &paneIDs)
		var nonRP []*kit.UIBlock
		for _, pid := range paneIDs {
			if targetBlk := wl.Blocks[pid]; targetBlk != nil && targetBlk.Kind != kit.BlockKindRightPanel {
				nonRP = append(nonRP, targetBlk)
			}
		}
		if len(nonRP) > 1 {
			focusedID := win.FocusedBlockID
			for i, targetBlk := range nonRP {
				targetID := targetBlk.ID
				ic := w.phonePaneIcon(targetBlk)
				items = append(items, kit.ActionSheetItem{
					Label:    w.BlockTitle(tx, targetBlk),
					Subtitle: tx.LayoutPaneNumberFmt(strconv.Itoa(i + 1)),
					Icon:     &ic,
					Checked:  targetID == focusedID,
					Run: func() {
						win.FocusedBlockID = targetID
						if win.ZoomedBlockID != "" && win.ZoomedBlockID != targetID {
							win.ZoomedBlockID = ""
						}
						w.host.SyncAgentAttachments()
						w.host.RecordWorkspaceNav()
						w.host.InvalidateAllWindows()
					},
				})
			}
		}
	}
	var roomLast []kit.ActionSheetItem
	if blk != nil && blk.RoomID != "" {
		roomItems, last := w.host.RoomPhoneActions(tx, blk.ID, blk.RoomID)
		if roomLast = last; len(roomItems) > 0 {
			appendSep()
			items = append(items, roomItems...)
		}
	}
	if wl != nil && win != nil && layer != nil && blk != nil {
		if ctxItems := w.buildPhoneFocusedPaneOverflowActions(tx, blk); len(ctxItems) > 0 {
			appendSep()
			items = append(items, ctxItems...)
		}
		if w.phoneThreadDetailsBlock(blk) && (blk.SessionID != "" || blk.ProjectID != "") {
			appendSep()
			tdIc := kit.InfoIcon
			targetBlkID := blk.ID
			items = append(items, kit.ActionSheetItem{
				Label: tx.WorkspaceMenuTooltip(),
				Icon:  &tdIc,
				Run:   func() { w.host.ThreadDetailsOpenWorkspacePopover(targetBlkID, "") },
			})
		}
		if blk.SessionID != "" {
			var threadItems []kit.ActionSheetItem
			sess, hasSess := w.host.FindSession(blk.SessionID)
			turnRunning := hasSess && sess.HasActiveWork()
			if w.host.SideChatDisabledReason(tx, blk.ID) == "" {
				scIc := kit.AgentSideChatIcon
				threadItems = append(threadItems, kit.ActionSheetItem{
					Label: tx.AgentSideChatNew(),
					Icon:  &scIc,
					Run:   func() { w.host.StartSideChat(blk.ID, "") },
				})
			}
			pinLbl, pinShort := tx.AgentPinSession(), tx.SessionMenuPin()
			pinIc := kit.AgentPinIcon
			if w.host.SessionPinned(blk.SessionID) {
				pinLbl, pinShort = tx.AgentUnpinSession(), tx.SessionMenuUnpin()
				pinIc = kit.AgentPinSlashIcon
			}
			sid := blk.SessionID
			if hasSess && !turnRunning && !sess.IsBotChat() {
				threadItems = append(threadItems, w.phoneChatLeaveActions(tx, sess)...)
			}
			threadItems = append(threadItems, kit.ActionSheetItem{
				Label: pinLbl,
				Quick: 3,
				Short: pinShort,
				Icon:  &pinIc,
				Run:   func() { w.host.ToggleSessionPin(sid) },
			})
			renameIc := kit.WSEditIcon
			curTitle := sess.Title
			renameTitle := strings.TrimSpace(citation.PromptDisplayText(curTitle))
			threadItems = append(threadItems, kit.ActionSheetItem{
				Label: tx.AgentRenameSession(),
				Icon:  &renameIc,
				Run: func() {
					// The sheet edits the title the user reads and keeps the
					// stored value as the unchanged baseline.
					w.PhoneShell.rename = phoneRename{open: true, session: sid, title: renameTitle, was: curTitle, focus: true}
				},
			})
			regenLbl := tx.AgentRegenerateTitle()
			if hasSess && sess.TitlePending {
				regenLbl = tx.AgentRegeneratingTitle()
			}
			regenIc := kit.AgentSparkIcon
			threadItems = append(threadItems, kit.ActionSheetItem{
				Label:    regenLbl,
				Icon:     &regenIc,
				Disabled: hasSess && sess.TitlePending,
				Run:      func() { w.host.RegenerateSessionTitle(sid) },
			})
			refIc := kit.RefreshIcon
			threadItems = append(threadItems, kit.ActionSheetItem{
				Label: tx.WorkspaceForceRefreshTooltip(),
				Icon:  &refIc,
				Run:   func() { w.host.ForceRefreshSession(sid) },
			})
			if copyID := w.host.SessionCopyID(sid); copyID != "" {
				copyIc := kit.CopyIcon
				threadItems = append(threadItems, kit.ActionSheetItem{
					Label: tx.AgentCopySessionID(),
					Icon:  &copyIc,
					Run: func() {
						ui.Current().WriteClipboard(copyID)
						w.host.QueueToast("success", tx.ServerCopied(), "")
					},
				})
			}
			if len(threadItems) > 0 {
				appendSep()
				items = append(items, threadItems...)
			}
		}
	}
	appendSep()
	searchIc := kit.SearchIcon
	items = append(items, kit.ActionSheetItem{
		Label: tx.PaletteTitle(),
		Icon:  &searchIc,
		Run:   func() { w.host.OpenQuickPalette(false) },
	})
	if len(roomLast) > 0 {
		appendSep()
		items = append(items, roomLast...)
	}
	items = append(items, w.buildPhoneNavSessionFooterActions(tx, wl, win, layer, blk, len(items) > 0)...)
	return items
}

// phoneChatLeaveActions are what is done with a chat that has been read: it is
// done, or it is kept for later. Both go back to the list, because a chat that
// stays open counts as read.
func (w *Controller) phoneChatLeaveActions(tx locales.Messages, sess agentproto.Session) []kit.ActionSheetItem {
	settleIc, unreadIc := kit.AgentSettleCheckIcon, kit.AgentMarkUnreadIcon
	unread := kit.ActionSheetItem{
		Label: tx.AgentMarkSessionUnread(), Quick: 4, Short: tx.SessionMenuUnread(), Icon: &unreadIc,
		Run: func() {
			w.host.SetSessionUnread(sess.ID, true)
			w.BlurFocusedInputs()
			w.PopPhoneScreen()
		},
	}
	if sess.SettledAt != nil {
		settleIc = kit.AgentResetIcon
		return []kit.ActionSheetItem{{
			Label: tx.AgentReopenSession(), Quick: 1, Icon: &settleIc,
			Run: func() { w.host.SetSessionSettled(sess.ID, false) },
		}, unread}
	}
	return []kit.ActionSheetItem{{
		Label: tx.AgentSettleSession(), Quick: 1, Icon: &settleIc,
		Run: func() {
			w.host.SetSessionSettled(sess.ID, true)
			w.BlurFocusedInputs()
			w.PopPhoneScreen()
		},
	}, unread}
}

func (w *Controller) buildPhoneNavSessionFooterActions(
	tx locales.Messages, wl *kit.WorkspaceLayout, win *kit.WorkspaceWindow,
	layer *kit.WindowLayer, blk *kit.UIBlock, hasItems bool,
) []kit.ActionSheetItem {
	var items []kit.ActionSheetItem
	appendSep := func() {
		if (hasItems || len(items) > 0) && (len(items) == 0 || !items[len(items)-1].Separator) {
			items = append(items, kit.ActionSheetItem{Separator: true})
		}
	}
	if wl != nil && win != nil && layer != nil && blk != nil && blk.SessionID != "" {
		if sess, hasSess := w.host.FindSession(blk.SessionID); hasSess && !sess.HasActiveWork() && !sess.IsBotChat() {
			appendSep()
			archIc := kit.AgentArchiveIcon
			sid := blk.SessionID
			items = append(items, kit.ActionSheetItem{
				Label:       tx.AgentArchiveSession(),
				Quick:       2,
				Short:       tx.CatArchive(),
				Icon:        &archIc,
				Destructive: true,
				Run:         func() { w.host.RequestArchiveWithCheck(sid) },
			})
		}
	}
	if wl != nil && win != nil && layer != nil && blk != nil {
		primaryID := w.PhonePrimaryBlockID(win, layer)
		if primaryID != "" && blk.ID != primaryID {
			appendSep()
			closeIc := kit.CloseIcon
			targetID := blk.ID
			items = append(items, kit.ActionSheetItem{
				Label:       tx.LayoutClosePane(),
				Icon:        &closeIc,
				Destructive: true,
				Run: func() {
					wl.CloseBlock(targetID)
					if wl.Blocks[win.FocusedBlockID] == nil && wl.Blocks[primaryID] != nil {
						win.FocusedBlockID = primaryID
					}
					w.host.SyncAgentAttachments()
					w.host.RecordWorkspaceNav()
					w.host.InvalidateAllWindows()
				},
			})
		}
	}
	return items
}

func (w *Controller) buildPhoneFocusedPaneOverflowActions(tx locales.Messages, blk *kit.UIBlock) []kit.ActionSheetItem {
	if w == nil || blk == nil {
		return nil
	}
	switch blk.Kind {
	case kit.BlockKindTerminal:
		findIc := kit.SearchIcon
		clearIc := w.host.TerminalClearIcon()
		return []kit.ActionSheetItem{
			{
				Label: tx.TerminalActionFind(),
				Icon:  &findIc,
				Run:   func() { w.host.TerminalOpenFind(blk.ID) },
			},
			{
				Label: tx.TerminalActionClear(),
				Icon:  &clearIc,
				Run:   func() { w.host.TerminalClearBlock(blk.ID, blk.TerminalID) },
			},
		}
	case kit.BlockKindGitChanges:
		wrapIc := kit.WrapLinesIcon
		refIc := kit.RefreshIcon
		return []kit.ActionSheetItem{
			{
				Label:   tx.FilePreviewToggleWrap(),
				Icon:    &wrapIc,
				Checked: w.host.GitPanelSoftWrap(blk.ID),
				Run:     func() { w.host.GitPanelToggleSoftWrap(blk.ID) },
			},
			{
				Label: tx.ExplorerRefresh(),
				Icon:  &refIc,
				Run:   func() { w.host.GitPanelRefreshPane(blk.ID, true) },
			},
		}
	default:
		return nil
	}
}
