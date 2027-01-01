package workspace

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/citation"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// renderWorkbenchBadge draws the folder or the computer a workbench is about, a
// button with a menu.
func (g *panel) renderWorkbenchBadge() {
	p, tx, blk := g.p, g.tx, g.blk
	type what struct {
		label, tip   string
		host, online bool
	}
	live.From(func() what {
		sid, root, _ := g.folder()
		title := g.WorkbenchTitle(g.WorkbenchContainingBlock(blk.ID))
		if title == "" {
			title = kit.CleanWorkbenchRoot(sid, root)
		}
		w := what{label: title, tip: root, host: blk.WorkbenchMode == kit.WorkbenchModeHost, online: g.host.HasControlBackendFor(kit.NormalizeServerID(sid))}
		if title != "" && !w.host && kit.NormalizeServerID(sid) != kit.LocalServerID {
			if name := kit.DisplayHostLabel(g.host.MobileServerLabel(sid)); name != "" {
				w.label = name + " · " + title
			}
		}
		if w.tip == "" {
			w.tip = w.label
		}
		return w
	}, func(w what) {
		if w.label == "" {
			return
		}
		ground, icon := p.SurfaceSubtle, kit.AgentFolderIcon
		if g.host.Material() == 0 {
			ground = p.Text.Alpha(0.06)
		}
		if w.host {
			icon = kit.WSRemoteDesktopIcon
		}
		btn := ui.ButtonBase().Key("wb-ctx-pill-"+blk.ID).Style(s.Height(24), s.Padding(0, 8), s.Radius(7), s.Gap(5), s.NoShrink(true), s.Background(ground),
			s.BorderWidth(0.5), s.BorderColor(g.surf.PopoverBorder.Alpha(0.35)), kit.Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed))).
			Label(w.label).Tooltip(w.tip)
		btn.Children(func() {
			icon.StandardView(g.tones.Secondary).Style(s.NoShrink(true))
			ui.Text(w.label).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true), s.MaxWidth(160))
			if w.host {
				dot := g.tones.Tertiary
				if w.online {
					dot = p.Success
				}
				kit.RenderStatusDot(6, dot)
			}
		})
		g.AttachAdaptiveMenuButtonLazy(p, btn, "wb-ctx-menu-"+blk.ID, w.label, func() []kit.ActionSheetItem {
			return []kit.ActionSheetItem{{Label: tx.WorkbenchClose(), Run: func() { g.CloseWorkbench(blk.WorkbenchKey) }}}
		})
	})
}

// renderWorkbenchChatToggle draws the button that shows the chat of a workbench,
// and says while that is away whether something happens in it.
func (g *panel) renderWorkbenchChatToggle(size func() float32) {
	p, tx, blk := g.p, g.tx, g.blk
	bench := func() *StandaloneWorkbenchState { return g.WorkbenchContainingBlock(blk.ID) }
	open := func() bool { wb := bench(); return wb != nil && wb.ChatOpen }
	label := live.Of(func() string {
		if open() {
			return tx.WorkbenchHideAIButton()
		}
		return tx.WorkbenchAIChatButton()
	})
	btn := ui.ButtonBase().Key("rp-wb-ai-toggle-"+blk.ID).Style(s.Height(func() float32 { return max(size(), 24) }), s.Padding(0, 9), s.Radius(8), s.Gap(5), s.NoShrink(true),
		s.TextColor(g.tone), s.Background(p.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(g.surf.PopoverBorder.Alpha(0.45)),
		kit.Hovered(s.Background(p.Hover), s.TextColor(p.Text)), s.Pressed(s.Background(p.Pressed), s.TextColor(p.Text)),
		kit.Holds(open, s.Background(p.AccentContainer), s.TextColor(p.Accent), s.BorderColor(s.Transparent))).Label(label).Tooltip(label)
	kit.ApplyTouchPressScale(btn, 0.95, g.still)
	btn.Children(func() {
		kit.RpSideChatIcon.StandardView(s.Color{}).Style(s.NoShrink(true))
		ui.Text(label).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), s.SingleLine(true))
		live.Show(func() bool {
			wb := bench()
			if wb == nil || wb.ChatOpen {
				return false
			}
			running, unread := g.WorkbenchChatActivity(wb)
			return running || unread
		}, func() { kit.RenderStatusDot(6, p.Accent).Key("rp-wb-ai-dot-" + blk.ID) })
	}).OnClick(func() {
		kit.PlayTouchHapticSelection()
		g.ToggleWorkbenchChat(blk.WorkbenchKey)
	})
}

// renderDockedTitle draws the title of the chat beside a workbench: what that is
// about, and the chat, a button that goes to another one.
func (h *header) renderDockedTitle() {
	p, tx, blk := h.p, h.tx, h.blk
	kit.RpSideChatIcon.StandardView(p.Accent).Style(s.NoShrink(true))
	type what struct{ name, folder string }
	live.From(func() what {
		if proj, ok := h.host.PaneProject(blk); ok {
			return what{name: proj.Name}
		}
		if blk.WorkbenchMode == kit.WorkbenchModeHost {
			return what{name: kit.FirstDisplayHostLabelOr(kit.NormalizeServerID(blk.ServerID), h.host.MobileServerLabel(blk.ServerID))}
		}
		if strings.TrimSpace(blk.ExplorerRoot) == "" {
			return what{}
		}
		folder := kit.RemotePathBase(blk.ExplorerRoot)
		if folder == "" || folder == "." || folder == "/" {
			folder = blk.ExplorerRoot
		}
		return what{folder: folder}
	}, func(w what) {
		switch {
		case w.name != "":
			ui.Text(w.name).Style(s.FontSize(kit.FontBody), s.TextColor(p.Muted), s.SingleLine(true), s.MaxWidth(96))
		case w.folder != "":
			ui.Row().Key("wb-dock-temp-"+blk.ID).Style(s.Height(18), s.Padding(0, 6), s.Radius(5), s.NoShrink(true), s.Background(p.SurfaceSubtle)).Children(func() {
				ui.Text(w.folder).Style(s.FontSize(kit.FontCaption), s.TextColor(p.Muted), s.SingleLine(true), s.MaxWidth(96))
			})
		default:
			return
		}
		h.slash()
	})
	title := live.Of(func() string {
		if blk.SessionID == "" {
			return tx.WorkbenchNewDraftChat()
		}
		if sess, ok := h.session(); ok && strings.TrimSpace(sess.Title) != "" {
			return cleanAgentLabel(citation.PromptDisplayText(sess.Title))
		}
		return tx.AgentUntitledSession()
	})
	open := kit.SheetOpen("wb-dock-sess-" + blk.ID)
	btn := h.crumb("wb-dock-sess-btn-"+blk.ID, open.Get).Style(s.Padding(0, 6), s.Gap(4)).Role(ui.RolePopUpButton).Label(title)
	btn.Children(func() {
		h.title(title)
		kit.WSChevronDownIcon.StandardView(p.Muted).Style(s.NoShrink(true))
	}).OnClick(func() {
		kit.PlayTouchHapticSelection()
		open.Update(func(on bool) bool { return !on })
	})
	h.host.RenderWorkbenchSessionSwitcher(btn, WorkbenchSessionSwitcherOpts{
		Theme: h.t, Pal: p, Tones: h.host.AgentChatTones(h.t, p), Tx: tx, BlockID: blk.ID, Open: open,
		Now: func() WorkbenchChats {
			proj, _ := h.host.PaneProject(blk)
			return WorkbenchChats{ServerID: kit.ServerIDForBlock(blk), RootPath: blk.ExplorerRoot, ProjID: proj.ID, SessID: blk.SessionID}
		},
	})
}
