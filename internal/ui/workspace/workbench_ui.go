package workspace

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/ui/kit"
)

func (w *Controller) renderWorkbenchTopBarBadge(c *ui.Context, rc *rightPanelRenderCtx) {
	p, tx, tones, blk := rc.p, rc.tx, rc.tones, rc.blk
	wb := w.WorkbenchContainingBlock(blk.ID)
	title := w.WorkbenchTitle(wb)
	if title == "" {
		title = kit.CleanWorkbenchRoot(rc.sid, rc.root)
	}
	if title == "" {
		return
	}
	badgeIcon := kit.AgentFolderIcon
	isHost := blk.WorkbenchMode == kit.WorkbenchModeHost
	if isHost {
		badgeIcon = kit.WSRemoteDesktopIcon
	}
	lbl := title
	if !isHost && kit.NormalizeServerID(rc.sid) != kit.LocalServerID {
		if srv := kit.DisplayHostLabel(w.host.MobileServerLabel(rc.sid)); srv != "" {
			lbl = srv + " · " + title
		}
	}
	tip := rc.root
	if tip == "" {
		tip = lbl
	}
	badgeBg := p.SurfaceSubtle
	if w.host.Material() == 0 {
		badgeBg = p.Text.Alpha(0.06)
	}
	btn := ui.ButtonBase(c.Key("wb-ctx-pill-"+blk.ID)).
		Height(24).Padding(0, 8).Radius(7).Gap(5).Center().Shrink(0).
		Background(badgeBg).Border(0.5, rc.surf.PopoverBorder.Alpha(0.35)).
		Label(lbl).Tooltip(tip)
	if btn.Pressed() {
		btn.Background(p.Pressed)
	} else if kit.TouchHover(c, btn) {
		btn.Background(p.Hover)
	}
	btn.Children(func() {
		badgeIcon.StandardView(c, tones.Secondary).Shrink(0)
		ui.Text(c, lbl).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().MaxWidth(160).Ellipsis("…")
		if isHost {
			dotCol := tones.Tertiary
			if w.host.HasControlBackendFor(kit.NormalizeServerID(rc.sid)) {
				dotCol = p.Success
			}
			ui.Box(c).Size(6, 6).Radius(3).Shrink(0).Background(dotCol)
		}
	})
	w.AttachAdaptiveMenuButtonLazy(c, p, btn, "wb-ctx-menu-"+blk.ID, lbl, func() []kit.ActionSheetItem {
		return []kit.ActionSheetItem{
			{
				Label: tx.WorkbenchClose(),
				Run:   func() { w.CloseWorkbench(blk.WorkbenchKey) },
			},
		}
	})
}

func (w *Controller) renderWorkbenchAIChatToggleButton(c *ui.Context, rc *rightPanelRenderCtx, hdrBtnSize float32, disableMotion bool) {
	p, tx, blk := rc.p, rc.tx, rc.blk
	wb := w.WorkbenchContainingBlock(blk.ID)
	chatOpen := wb != nil && wb.ChatOpen
	running, unread := false, false
	if !chatOpen && wb != nil {
		running, unread = w.WorkbenchChatActivity(wb)
	}
	label := tx.WorkbenchAIChatButton()
	if chatOpen {
		label = tx.WorkbenchHideAIButton()
	}
	btn := ui.ButtonBase(c.Key("rp-wb-ai-toggle-"+blk.ID)).
		Height(max(hdrBtnSize, 24)).Padding(0, 9).Radius(8).Gap(5).Center().Shrink(0).
		Label(label).Tooltip(label)
	if chatOpen {
		btn.Background(p.AccentContainer)
	} else {
		btn.Border(0.5, rc.surf.PopoverBorder.Alpha(0.45))
		if btn.Pressed() {
			btn.Background(p.Pressed)
		} else if kit.TouchHover(c, btn) {
			btn.Background(p.Hover)
		} else {
			btn.Background(p.SurfaceSubtle)
		}
	}
	kit.ApplyTouchPressScale(c, btn, 0.95, disableMotion)
	fg := rc.headerActionTone
	if chatOpen {
		fg = p.Accent
	} else if kit.TouchHover(c, btn) || btn.Pressed() {
		fg = p.Text
	}
	btn.Children(func() {
		kit.RpSideChatIcon.StandardView(c, fg).Shrink(0)
		ui.Text(c, label).FontSize(kit.FontLabel).FontWeight(kit.WeightStrong).TextColor(fg).SingleLine()
		if !chatOpen && (running || unread) {
			ui.Box(c).Key("rp-wb-ai-dot-"+blk.ID).Size(6, 6).Radius(3).Shrink(0).Background(p.Accent)
		}
	})
	btn.OnClick(func() {
		w.TouchHapticSelection(c)
		w.ToggleWorkbenchChat(blk.WorkbenchKey)
	})
}

func (w *Controller) renderDockedWorkbenchChatHeaderTitle(c *ui.Context, hc *leafHeaderCtx, proj agentproto.Project, hasProj bool) {
	t, p, tx := hc.t, hc.p, hc.tx
	blk, hdrTextColor := hc.blk, hc.hdrTextColor
	kit.RpSideChatIcon.StandardView(c, p.Accent).Shrink(0)
	if hasProj {
		ui.Text(c, proj.Name).FontSize(kit.FontBody).TextColor(p.Muted).SingleLine().MaxWidth(96).Ellipsis("…")
		ui.Text(c, "/").FontSize(kit.FontBody).TextColor(p.Tertiary).SingleLine().Shrink(0)
	} else if blk.WorkbenchMode == kit.WorkbenchModeHost {
		hostName := kit.FirstDisplayHostLabelOr(kit.NormalizeServerID(blk.ServerID), w.host.MobileServerLabel(blk.ServerID))
		ui.Text(c, hostName).FontSize(kit.FontBody).TextColor(p.Muted).SingleLine().MaxWidth(96).Ellipsis("…")
		ui.Text(c, "/").FontSize(kit.FontBody).TextColor(p.Tertiary).SingleLine().Shrink(0)
	} else if strings.TrimSpace(blk.ExplorerRoot) != "" {
		dirName := kit.RemotePathBase(blk.ExplorerRoot)
		if dirName == "" || dirName == "." || dirName == "/" {
			dirName = blk.ExplorerRoot
		}
		ui.Box(c.Key("wb-dock-temp-"+blk.ID)).Height(18).Padding(0, 6).Radius(5).Center().Shrink(0).
			Background(p.SurfaceSubtle).Children(func() {
			ui.Text(c, dirName).FontSize(kit.FontCaption).TextColor(p.Muted).SingleLine().MaxWidth(96).Ellipsis("…")
		})
		ui.Text(c, "/").FontSize(kit.FontBody).TextColor(p.Tertiary).SingleLine().Shrink(0)
	}
	sessTitle := tx.WorkbenchNewDraftChat()
	if blk.SessionID != "" {
		sessTitle = tx.AgentUntitledSession()
		if sess, ok := w.host.FindSession(blk.SessionID); ok && strings.TrimSpace(sess.Title) != "" {
			sessTitle = cleanAgentLabel(citation.PromptDisplayText(sess.Title))
		}
	}
	swOpen := ui.Local(c.Root(), kit.PhoneActionSheetOpenKey{Key: "wb-dock-sess-" + blk.ID}, func() bool { return false })
	swBtn := ui.ButtonBase(c.Key("wb-dock-sess-btn-"+blk.ID)).Height(kit.WorkspaceControlSize(c, 22)).Padding(0, 6).Radius(6).Gap(4).
		AlignItems(ui.Center).Shrink(1).MinWidth(0).Role(ui.RolePopUpButton).Label(sessTitle)
	if swBtn.Pressed() {
		swBtn.Background(p.Pressed)
	} else if *swOpen || kit.TouchHover(c, swBtn) {
		swBtn.Background(p.Hover)
	}
	swBtn.Children(func() {
		ui.Text(c, sessTitle).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(hdrTextColor).SingleLine().Ellipsis("…")
		kit.WSChevronDownIcon.StandardView(c, p.Muted).Shrink(0)
	})
	swBtn.OnClick(func() {
		w.TouchHapticSelection(c)
		*swOpen = !*swOpen
	})
	w.host.RenderWorkbenchSessionSwitcher(c, swBtn, WorkbenchSessionSwitcherOpts{
		Theme: t, Pal: p, Tones: w.host.AgentChatTones(t, p), Tx: tx,
		BlockID: blk.ID, ServerID: kit.ServerIDForBlock(blk),
		RootPath: blk.ExplorerRoot, ProjID: proj.ID, SessID: blk.SessionID, Open: swOpen,
	})
}
