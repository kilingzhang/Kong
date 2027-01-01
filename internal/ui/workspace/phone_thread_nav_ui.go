package workspace

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// threadNav is what the bar over a chat says and leads to.
type threadNav struct {
	// chat is the chat the bar is of, and menu the pane its menu is for.
	chat, menu *kit.UIBlock
	// anchor is the pane that the workspace opens beside, and tabs is how many
	// tabs that has.
	anchor string
	tabs   int
	title  string
	// written is set for a title that an agent or the user wrote.
	written  bool
	subtitle string
	// devices are the computers of a session that was sent to another one.
	devices            kit.SessionDevices
	engine, engineName string
}

// phoneRename is the sheet that gives a chat another title. was is the title as
// it is stored.
type phoneRename struct {
	open                bool
	session, title, was string
	focus               bool
}

// renderNavBar draws the bar at the top of the screen in front: the way back, and
// what the side that shows says there.
func (f *phone) renderNavBar() {
	type shown struct {
		win  *kit.WorkspaceWindow
		side string
	}
	live.From(func() (at shown) {
		if at.win = f.EnsureLayout().ActiveWindow(); at.win != nil {
			at.side = at.win.Side()
		}
		return at
	}, func(at shown) {
		switch {
		case at.win == nil:
		case at.win.IsBots():
			f.navRow(true, func() {
				f.renderNavBack()
				f.host.RenderBotPhoneHeader(f.p, live.Of(func() string {
					if blk := f.EnsureLayout().BotChatBlock(); blk != nil {
						return blk.SessionID
					}
					return ""
				}))
			})
		case at.side != "":
			f.navRow(false, func() {
				f.renderNavHairline()
				f.renderNavBack()
				f.renderSideTitle(at.side)
			})
		default:
			f.renderChatBar(at.win)
		}
	})
}

// navRow is the bar at the top of a screen. chat gives it the color of a Bot's
// chat, for the name to float over what is said, and has it stand over the chat,
// which would cut off the shadows of the buttons.
func (f *phone) navRow(chat bool, draw func()) ui.Element {
	row := ui.Row().Key("phone-thread-nav-bar").Style(s.Width(s.Fill), s.NoShrink(true), s.Gap(6), live.Style(func() s.Attr {
		left, right := f.ends()
		return s.Of(s.Height(f.navH()), s.Padding(f.topInset(), right, 0, left))
	}))
	if chat {
		row.Style(s.Background(f.p.Canvas), s.ZIndex(1))
	}
	if f.IsDesktopPlatform() {
		row.DragWindow()
	}
	return row.Children(func() {
		if !chat {
			kit.ApplyMobileTopBarFrostedGlass(ui.Box().Style(everywhere).IgnoreInput(true), kit.PhonePageCanvas(f.t.Dark, f.p))
		}
		draw()
	})
}

func (f *phone) renderNavHairline() {
	ui.Box().Key("phone-thread-nav-hairline").Style(s.Position(s.Absolute), s.Left(0), s.Right(0), s.Bottom(0), s.Height(0.5), s.Background(f.p.Border.Alpha(0.45))).IgnoreInput(true)
}

// renderNavBack draws the way back, with a dot while something waits for the user
// there.
func (f *phone) renderNavBack() {
	kit.PhoneTopBarIconButton(kit.PhoneTopBarIconButtonOpts{
		Key: "phone-thread-nav-back", Label: f.tx.NavBack(), Icon: kit.NavBackIcon, Tone: f.p.Text.Alpha(0.90),
		Size: kit.WorkspaceControlSize(32), Palette: f.p, DisableMotion: f.still,
		OnClick: func() {
			kit.PlayTouchHapticLight()
			f.BlurFocusedInputs()
			if f.CanPopCompactPane() {
				f.PopToPrimaryPane()
				return
			}
			f.PopPhoneScreen()
		},
	}).Children(func() {
		live.Show(func() bool { return f.host.MobileWaitingCount() > 0 }, func() {
			kit.RenderBadgeDot(8, 1.5, kit.WaitingColor(f.t.Dark), kit.PhonePageCanvas(f.t.Dark, f.p)).Key("phone-thread-nav-back-dot").Style(s.Position(s.Absolute), s.Top(3), s.Right(3))
		})
	})
}

// renderSideTitle is what the bar says of a side that is not a chat.
func (f *phone) renderSideTitle(side string) {
	title := ""
	switch side {
	case kit.WindowKindTasks:
		f.host.RenderTaskPhoneBar(f.t, f.p)
		return
	case kit.WindowKindSchedules:
		title = f.tx.CatScheduledTasks()
	case kit.WindowKindWorkflows:
		title = f.tx.FlowTitle()
	}
	ui.Text(title).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(f.p.Text), s.SingleLine(true))
}

// chatBar is the bar over a chat.
type chatBar struct {
	*phone
	win *kit.WorkspaceWindow
	now func() threadNav
}

func (f *phone) renderChatBar(win *kit.WorkspaceWindow) {
	b := &chatBar{phone: f, win: win}
	b.now = live.Memo(func() threadNav { return f.threadNav(win) })
	live.Sync(func() {
		if sid, root := f.threadFolder(b.now().chat); root != "" {
			f.host.GitSummary(sid, root, "HEAD", false) // for its branch
		}
	})
	row := f.navRow(false, func() {
		f.renderNavHairline()
		f.renderNavBack()
		live.From(b.key, func(key string) {
			b.renderTitle(key)
			b.renderWorkspacePill()
			b.renderMore(key)
		})
	})
	live.View(func() {
		if blk := live.Which(b.details); blk != nil {
			f.host.ThreadDetailsRenderPopoverSheet(f.t, f.p, f.tx, blk, row)
		}
	})
	f.renderRenameSheet(row)
}

// key tells the bars of two panes apart.
func (b *chatBar) key() string {
	if blk := b.now().menu; blk != nil {
		return blk.ID
	}
	return b.win.ID
}

// details is the chat whose details the title opens, nil for none.
func (b *chatBar) details() *kit.UIBlock {
	if blk := b.now().menu; b.phoneThreadDetailsBlock(blk) {
		return blk
	}
	return nil
}

func (b *chatBar) hasDetails() bool {
	n := b.now()
	return b.details() != nil && (n.menu.SessionID != "" || n.subtitle != "" || n.engine != "")
}

func (b *chatBar) renderTitle(key string) {
	p := b.p
	label := live.Of(func() string { return cleanAgentLabel(b.now().title) })
	btn := ui.ButtonBase().Key("phone-thread-nav-title-"+key).Style(s.Grow(1), s.Shrink(1), s.MinWidth(0), s.MinHeight(38), s.Padding(2, 6), s.Radius(10), s.Justify(s.Start),
		kit.Hovered(s.Background(p.Hover)), s.Pressed(s.Background(p.Pressed))).Label(label)
	btn.Children(func() {
		vis := ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(1), s.Align(s.Start), s.Overflow(s.Clip))
		kit.ApplyTouchPressScaleTarget(btn, vis, 0.96, b.still)
		vis.Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(4)).Children(func() {
				type words struct {
					written bool
					block   string
				}
				live.From(func() words {
					n := b.now()
					if n.chat == nil {
						return words{written: n.written}
					}
					return words{n.written, n.chat.ID}
				}, func(at words) {
					if at.written {
						b.renderAgentTitle(AgentMarkdownOpts{
							BlockID: at.block, Source: live.Of(func() string { return b.now().title }), Tone: live.Just(p.Text), FontSize: kit.FontHeading, FontWeight: kit.WeightStrong,
						})
						return
					}
					ui.Text(live.Of(func() string { return b.now().title })).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true), s.Shrink(1), s.MinWidth(0))
				})
				live.Show(b.hasDetails, func() { kit.WSChevronDownIcon.DrawView(10, p.Muted, 0, true).Style(s.NoShrink(true), s.Y(0.75)) })
			})
			live.Show(func() bool { n := b.now(); return n.engine != "" || n.subtitle != "" }, b.renderSubtitle)
		})
	}).OnClick(func() {
		kit.PlayTouchHapticSelection()
		switch blk := b.now().menu; {
		case blk != nil && blk.RoomID != "":
			b.BlurFocusedInputs()
			b.host.RoomShowDetails(blk.ID, blk.RoomID)
		case b.hasDetails():
			b.BlurFocusedInputs()
			b.host.ThreadDetailsOpenWorkspacePopover(blk.ID, "")
		default:
			b.host.OpenQuickPalette(false)
		}
	})
}

// renderSubtitle says where a chat runs, or how a hive is.
func (b *chatBar) renderSubtitle() {
	p := b.p
	type mark struct {
		devices      kit.SessionDevices
		engine, name string
	}
	ui.Row().Style(s.Width(s.Fill), s.Height(16), s.MinWidth(0), s.Gap(5)).Children(func() {
		live.From(func() mark { n := b.now(); return mark{n.devices, n.engine, n.engineName} }, func(at mark) {
			switch {
			case at.devices.Files != "":
				kit.RenderSessionDevices(b.tx, kit.SessionDevicesOpts{Devices: at.devices, Dark: b.t.Dark, FontSize: kit.FontCaption, Color: p.Muted, NameMaxWidth: 80, TextOffsetY: -0.5}).Style(s.NoShrink(true))
			case at.engine != "":
				ui.Box().Style(s.Width(12), s.Height(16), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
					icon := kit.EngineBrandIcon(at.engine).DrawView(kit.EngineBrandOpticalSize(at.engine, 9.5), kit.EngineBrandColor(at.engine, b.t.Dark, p.Muted, false, false), 0, false).Style(s.Y(0.5))
					if at.name != "" {
						icon.Label(at.name)
					}
				})
			}
		})
		live.Show(func() bool { return b.now().subtitle != "" }, func() {
			ui.Text(live.Of(func() string { return b.now().subtitle })).Style(s.FontSize(kit.FontCaption), s.TextColor(p.Muted), s.SingleLine(true), s.Grow(1), s.MinWidth(0), s.Y(-0.5))
		})
	})
}

// renderWorkspacePill draws the button that opens the workspace of the chat, and
// says how many tabs that has. Its label gives way to an icon only when the title
// would need the room: a short title keeps the label, and a long one keeps enough
// to be read on a narrow phone.
func (b *chatBar) renderWorkspacePill() {
	const leastTitle float32 = 190
	p, tx := b.p, b.tx
	type words struct{ label, title, subtitle, names string }
	label := live.Of(func() string {
		if n := b.now().tabs; n > 0 {
			return tx.MobileWorkspacePillCount(n)
		}
		return tx.MobileWorkspacePill()
	})
	said := ui.NewMemo(live.Of(func() words {
		n := b.now()
		at := words{label: label(), title: cleanAgentLabel(n.title), subtitle: n.subtitle, names: n.devices.Files}
		if n.devices.Sent() {
			at.names = n.devices.Agent + at.names
		}
		return at
	}))
	width := func(text string, size float32, weight s.Weight) float32 {
		return ui.ShapeText(text, s.Of(s.FontSize(size), s.FontWeight(weight)), 0).Width
	}
	// needs is what the title and what stands under it want, and the label.
	needs := ui.NewMemo(func() (w struct{ title, sub, label float32 }) {
		at := said.Get()
		w.title, w.label = width(at.title, kit.FontHeading, kit.WeightStrong), width(at.label, kit.FontBody, kit.WeightStrong)
		if w.sub = width(at.subtitle, kit.FontCaption, kit.WeightRegular); at.names != "" {
			w.sub += width(at.names, kit.FontCaption, kit.WeightRegular)
		}
		return w
	})
	bare := live.Of(func() bool {
		w, n := needs.Get(), b.now()
		if n.devices.Sent() {
			w.sub += 54 // both icons, both paddings, the gap
		} else if n.devices.Files != "" {
			w.sub += 31 // one icon, the padding of one part, the gap
		}
		title := max(w.title+14, w.sub) + 12 // chevron and gap, the button's padding
		beside := kit.WorkspaceControlSize(32) + 3*4
		if !b.boxHasMenu() {
			beside += kit.WorkspaceControlSize(30)
		}
		left, right := b.ends()
		row := b.host.Viewport().WindowW - left - right
		return row > 0 && row-beside-(w.label+22) < min(title, leastTitle)
	})
	opened := live.Of(func() bool {
		blk := b.EnsureLayout().Blocks[b.win.FocusedBlockID]
		return blk != nil && blk.Kind == kit.BlockKindRightPanel
	})
	live.From(bare, func(bare bool) {
		btn := ui.ButtonBase().Key("phone-thread-nav-ws").Group().Style(s.Height(36), s.Radius(18), s.NoShrink(true)).Label(label).AccessSelected(opened)
		if bare {
			btn.Style(s.MinWidth(38)).Tooltip(label)
		}
		btn.Children(func() {
			vis := ui.Row().Style(s.Height(s.Fill), s.Radius(18), s.Gap(4), s.Justify(s.Center), s.TextColor(p.AccentOnContainer))
			if bare {
				vis.Style(s.MinWidth(38), s.Padding(0, 9))
			} else {
				vis.Style(s.Padding(0, 12))
			}
			if kit.ApplyMobileControlGlass(vis, p, 18, btn) {
				vis.Style(s.When(live.Of(func() bool { return opened() || b.now().tabs > 0 }), s.BorderWidth(0.75), s.BorderColor(p.Accent.Alpha(0.45))))
			} else {
				vis.Style(s.Background(p.AccentContainer), s.GroupPressed(s.Background(p.AccentContainer.Mix(p.Text, 0.08))))
			}
			kit.ApplyTouchPressScaleTarget(btn, vis, 0.92, b.still)
			word := s.Of(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.FontFeatures("tnum"), s.SingleLine(true))
			vis.Children(func() {
				if !bare {
					ui.Text(label).Style(word)
					return
				}
				kit.WorkspaceIcon.DrawView(15, s.Color{}, 0, true)
				live.Show(func() bool { return b.now().tabs > 0 }, func() {
					ui.Text(live.Of(func() string { return strconv.Itoa(b.now().tabs) })).Style(word)
				})
			})
		})
		kit.BindTouchClick(btn, func() {
			kit.PlayTouchHapticSelection()
			b.BlurFocusedInputs()
			if id := b.now().anchor; id != "" {
				b.EnsureWorkspaceRightPanelOpen(id)
			}
		})
	})
}

// boxHasMenu reports whether the menu of the chat hangs on its message box.
func (b *chatBar) boxHasMenu() bool { return b.PhoneChatMenu(b.now().menu) != nil }

func (b *chatBar) renderMore(key string) {
	live.Show(func() bool { return !b.boxHasMenu() }, func() {
		btn := kit.PhoneTopBarIconButton(kit.PhoneTopBarIconButtonOpts{
			Key: "phone-thread-nav-more-" + key, Label: b.tx.LayoutPaneActions(), Icon: kit.IconRef{Symbol: "ellipsis"}, Size: kit.WorkspaceControlSize(30), Palette: b.p, DisableMotion: b.still,
		})
		b.AttachAdaptiveMenuButtonLazy(b.p, btn, "phone-thread-more-"+key, b.tx.LayoutPaneActions(), func() []kit.ActionSheetItem { return b.phoneMenu(b.now().menu) })
	})
}

// renderRenameSheet draws the sheet that gives a chat another title.
func (f *phone) renderRenameSheet(anchor ui.Element) {
	p, tx, surf := f.p, f.tx, f.host.AgentSurfaces(f.t, f.p)
	rn := &f.PhoneShell.rename
	shut := func() {
		rn.open, rn.focus = false, false
		f.BlurFocusedInputs()
	}
	save := func() {
		if title := strings.TrimSpace(rn.title); title != "" && title != rn.was && rn.session != "" {
			f.host.RenameSession(rn.session, title)
		}
		shut()
	}
	kit.PhonePopoverOrSheet(anchor, kit.PhonePopoverSheetOpts{
		Key: "phone-nav-rename-sheet", Open: live.Field(func() *bool { return &rn.open }), Title: tx.AgentRenameSession(), SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder, DragHeaderHeight: 56,
	}, func(ui.Element, bool) {
		ui.Text(tx.AgentRenameSession()).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true))
		ui.Row().Key("phone-nav-rename-box").Style(s.Width(s.Fill), s.Height(42), s.Padding(0, 12), s.Radius(10), s.Background(p.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(p.Border),
			s.FocusWithin(s.BorderWidth(1.25), s.BorderColor(p.Accent.Alpha(0.75)))).Children(func() {
			in := ui.TextInputBase(live.Field(func() *string { return &rn.title })).Placeholder(tx.AgentRenamePlaceholder()).OnSubmit(save)
			in.Key("phone-nav-rename-in").Label(tx.AgentRenamePlaceholder()).Style(s.Grow(1), s.Height(s.Fill), s.MinWidth(0), s.FontSize(kit.FontHeading), s.TextColor(p.Text), s.PlaceholderColor(p.Muted))
			kit.FocusWanted(in, &rn.focus, func() string { return rn.title })
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.PaddingTop(4)).Children(func() {
			f.sheetButton("phone-nav-rename-cancel", tx.AgentRenameCancel(), false, func() {
				kit.PlayTouchHapticLight()
				shut()
			})
			f.sheetButton("phone-nav-rename-save", tx.AgentRenameSave(), true, func() {
				kit.PlayTouchHapticSelection()
				save()
			})
		})
	})
}

// sheetButton is one of the buttons at the end of a sheet. The main one is
// filled.
func (f *phone) sheetButton(key, label string, main bool, run func()) {
	p := f.p
	btn := ui.ButtonBase().Key(key).Group().Style(s.Grow(1), s.Height(42), s.Radius(12), s.Align(s.Stretch)).Label(label).OnClick(run)
	btn.Children(func() {
		vis := ui.Box().Style(s.Width(s.Fill), s.Radius(12), s.Align(s.Center), s.Justify(s.Center), s.FontSize(kit.FontReading))
		if main {
			vis.Style(s.Background(p.Accent), s.TextColor(p.AccentOnSolid), s.FontWeight(kit.WeightStrong))
		} else {
			vis.Style(s.Background(p.Text.Alpha(0.06)), s.TextColor(p.Text), s.FontWeight(kit.WeightMedium), s.GroupPressed(s.Background(p.Pressed)))
		}
		kit.ApplyTouchPressScaleTarget(btn, vis, 0.95, f.still)
		vis.Children(func() { ui.Text(label).Style(s.SingleLine(true)) })
	})
}

// phoneThreadDetailsBlock reports whether blk is a regular agent chat pane whose
// ThreadDetails sheet belongs to the thread header. Phone tiled panes skip the
// leaf header, so the thread nav bar renders that sheet instead.
func (w *Controller) phoneThreadDetailsBlock(blk *kit.UIBlock) bool {
	if w == nil || blk == nil || blk.Kind != kit.BlockKindAgentChat {
		return false
	}
	proj, _ := w.host.PaneProject(blk)
	if proj.IsCreation() && w.host.CreationModeEnabled() {
		return false
	}
	if blk.SessionID != "" {
		if sess, ok := w.host.FindSession(blk.SessionID); ok {
			if sess.IsCreation() && w.host.CreationModeEnabled() {
				return false
			}
			if w.IsCompanionBlock(blk) {
				return false
			}
		}
	}
	return true
}

// threadFolder is the folder a chat works in, and the computer that has it.
func (w *Controller) threadFolder(chat *kit.UIBlock) (serverID, root string) {
	serverID, root, _, _ = w.AgentBlockEffectiveServerAndRoot(chat)
	if chat != nil && chat.SessionID != "" {
		if sess, ok := w.host.FindSession(chat.SessionID); ok {
			if id := kit.AgentSessionServerID(sess); id != "" {
				serverID = id
			}
		}
	}
	return serverID, root
}

func (w *Controller) threadNav(win *kit.WorkspaceWindow) (n threadNav) {
	tx, wl := w.host.Tx(), w.EnsureLayout()
	var tiled *kit.WindowLayer
	var ids []string
	for _, layer := range win.Layers {
		if layer != nil && layer.Kind == kit.LayerKindTiled {
			if tiled = layer; layer.Layout != nil {
				ids = leafIDs(layer.Layout)
			}
			break
		}
	}

	n.chat = w.ResolveWorkspaceChatBlock(win, win.FocusedBlockID)
	if n.chat == nil && tiled != nil {
		if pid := w.PhonePrimaryBlockID(win, tiled); pid != "" {
			n.chat = wl.Blocks[pid]
		}
	}
	if n.chat == nil {
		n.chat = wl.Blocks[win.FocusedBlockID]
	}
	if win.FocusedBlockID != "" {
		n.menu = wl.Blocks[win.FocusedBlockID]
	}
	if n.menu == nil || n.menu.Kind == kit.BlockKindRightPanel && n.chat != nil {
		n.menu = n.chat // the workspace slides over the chat, whose bar this is
	}
	if n.menu == nil && len(ids) > 0 {
		n.menu = wl.Blocks[ids[0]]
	}
	switch {
	case n.chat != nil:
		n.anchor = n.chat.ID
	case n.menu != nil:
		n.anchor = n.menu.ID
	case len(ids) > 0:
		n.anchor = ids[0]
	}
	n.tabs = w.countPhoneWorkspaceOpenTabs(win, n.chat)

	var sess agentproto.Session
	known := false
	if n.chat != nil && n.chat.SessionID != "" {
		sess, known = w.host.FindSession(n.chat.SessionID)
	}
	n.written = known && strings.TrimSpace(sess.Title) != ""
	n.title = w.resolvePhoneThreadNavTitle(win, n.chat, sess, known)
	if n.chat != nil && n.chat.RoomID != "" {
		// A room says how it is where a chat says where it runs.
		n.subtitle = w.host.RoomPhoneStatus(tx, n.chat.RoomID)
		return n
	}

	sid, root := w.threadFolder(n.chat)
	host := kit.FirstDisplayHostLabelOr(tx.DevicesUnnamed(), w.host.MobileServerLabel(sid))
	if n.chat != nil && n.chat.Kind == kit.BlockKindAgentChat && n.chat.SessionID == "" {
		host = "" // a new chat's chip under the message box names its device
	}
	branch := ""
	if root != "" {
		branch = strings.TrimSpace(w.host.LastGitSummary(sid, root, "HEAD").Branch)
	}
	if known {
		checkout := kit.ResolveSessionCheckoutDisplay(sess, branch)
		if branch = checkout.Label; checkout.IsWorktree {
			if branch = "wt"; checkout.Label != "" {
				branch += " · " + checkout.Label
			}
		}
		if n.engine = strings.TrimSpace(sess.EffectiveEngine()); n.engine != "" {
			n.engineName = strings.TrimSpace(w.host.MobileEngineDisplayLabel(tx, n.engine))
		}
		if n.devices = w.host.SessionDevices(tx, sess); n.devices.Files == "" && n.engine != "" {
			n.devices = kit.SessionDevices{Files: host, Engine: n.engine, EngineLabel: n.engineName}
		}
		if n.devices.Files != "" {
			host = "" // the capsule names it
		}
	}
	n.subtitle = kit.JoinWords(host, branch)
	return n
}

func (w *Controller) countPhoneWorkspaceOpenTabs(win *kit.WorkspaceWindow, chatBlk *kit.UIBlock) int {
	if w == nil || win == nil {
		return 0
	}
	if rpBlk := w.FindOwnedRightPanelBlock(win, chatBlk); rpBlk != nil {
		if rp := w.RightPanels[rpBlk.ID]; rp != nil {
			return len(rp.Surfaces)
		}
		return 0
	}
	return w.HiddenRightPanelTabCount(win, chatBlk)
}

func (w *Controller) resolvePhoneThreadNavTitle(win *kit.WorkspaceWindow, chatBlk *kit.UIBlock, sess agentproto.Session, hasSess bool) string {
	tx := w.host.Tx()
	if hasSess && strings.TrimSpace(sess.Title) != "" {
		return citation.PromptDisplayText(sess.Title)
	}
	if chatBlk != nil && (hasSess || chatBlk.RoomID != "") {
		return w.BlockTitle(tx, chatBlk)
	}
	if w.CanPopCompactPane() {
		if focused := w.EnsureLayout().Blocks[win.FocusedBlockID]; focused != nil {
			return w.BlockTitle(tx, focused)
		}
	}
	if chatBlk != nil {
		if chatBlk.Kind == kit.BlockKindAgentChat {
			return tx.AgentUntitledSession()
		}
		return w.BlockTitle(tx, chatBlk)
	}
	return tx.AgentPaneTitle()
}

func (w *Controller) phonePaneIcon(blk *kit.UIBlock) kit.IconRef {
	if blk != nil && blk.Kind == kit.BlockKindAgentChat {
		if blk.SessionID != "" {
			if sess, ok := w.host.FindSession(blk.SessionID); ok {
				if sess.IsSubagent() {
					return w.host.SubagentProviderIcon(sess)
				}
				if sess.IsSideChat() {
					return kit.AgentSideChatIcon
				}
			}
		}
		return kit.MobileSessionsIcon
	}
	return w.BlockIcon(blk)
}
