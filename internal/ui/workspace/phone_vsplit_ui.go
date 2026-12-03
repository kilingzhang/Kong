package workspace

import (
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/locales"
)

const (
	phoneVSplitDefaultPct float32 = 0.42
	phoneVSplitMinPct     float32 = 0.30
	phoneVSplitMaxPct     float32 = 0.55
	phoneVSplitHeaderH    float32 = 34
	phoneVSplitDividerH   float32 = 16
)

type phoneVSplitDragKey struct{}

type phoneVSplitDragState struct {
	basePct     float32
	wasDragging bool
}

func clampPhoneVSplitPct(pct float32) float32 {
	if pct <= 0 {
		return phoneVSplitDefaultPct
	}
	return max(phoneVSplitMinPct, min(phoneVSplitMaxPct, pct))
}

// RenderPhoneVerticalCompanionSplit renders the top pinned companion pane
// (Terminal, Git Diff, or Remote Desktop) above the active chat thread with a
// live draggable 16pt vertical divider clamped to [0.30, 0.55].
func (w *Controller) RenderPhoneVerticalCompanionSplit(c *ui.Context, t *ui.Theme, p kit.Palette, m kit.UIMetrics, availW, availH float32) {
	if w == nil || c == nil || w.PhoneShell.SplitTopKind == kit.MobileVSplitNone {
		return
	}
	tx := w.host.Tx(c)
	wl := w.EnsureLayout()
	win := wl.ActiveWindow()
	if win == nil {
		return
	}
	chatBlk := w.ResolveWorkspaceChatBlock(win, win.FocusedBlockID)
	if chatBlk == nil {
		chatBlk = w.host.PrimaryChatBlockInWindow(win)
	}

	winW, winH := c.Size()
	effW := availW
	if effW <= 0 {
		effW = max(float32(280), winW)
	}
	effH := availH
	if effH <= 0 {
		effH = max(float32(360), winH)
	}

	w.PhoneShell.SplitTopPct = clampPhoneVSplitPct(w.PhoneShell.SplitTopPct)
	dragSt := ui.Local(c.Root(), phoneVSplitDragKey{}, func() phoneVSplitDragState {
		return phoneVSplitDragState{basePct: w.PhoneShell.SplitTopPct}
	})
	if !dragSt.wasDragging {
		dragSt.basePct = w.PhoneShell.SplitTopPct
	}

	topH := max(float32(96), effH*w.PhoneShell.SplitTopPct)
	vp := w.host.Viewport()
	if vp.KeyboardOpen && !dragSt.wasDragging {
		visH := max(float32(180), effH-vp.IMEHeight)
		composerFocused := false
		if chatBlk != nil {
			composerFocused, _, _, _, _ = w.host.ChatPaneUIState(chatBlk.ID)
		}
		if composerFocused {
			topH = min(topH, max(float32(96), visH-232))
		} else {
			topH = min(max(topH, 200), max(float32(110), visH-100))
		}
	}
	bodyH := max(float32(48), topH-phoneVSplitHeaderH-phoneVSplitDividerH)
	disableMotion := kit.MotionDisabled(w.host.Motion(), c)

	root := ui.Column(c.Key("phone-vsplit-root")).FillWidth().Height(topH).Shrink(0).
		Background(p.Pane).Clip()
	root.Children(func() {
		w.renderPhoneVSplitHeader(c, p, tx, disableMotion)

		ui.Column(c.Key("phone-vsplit-body")).Grow(1).FillWidth().MinWidth(0).MinHeight(0).Clip().Children(func() {
			if w.phoneSheetOwnsCompanionKind(w.PhoneShell.SplitTopKind) {
				ui.Box(c.Key("phone-vsplit-sheet-yield")).Fill()
				return
			}
			switch w.PhoneShell.SplitTopKind {
			case kit.MobileVSplitTerminal:
				if termBlk := w.ensurePhoneTerminalBlock(win, chatBlk); termBlk != nil {
					if win != nil && chatBlk != nil && win.FocusedBlockID == termBlk.ID {
						win.FocusedBlockID = chatBlk.ID
					}
					w.host.TerminalRenderBlock(c, t, p, m, termBlk, false)
				}
			case kit.MobileVSplitDiff:
				if diffBlk := w.ensurePhoneDiffBlock(win, chatBlk); diffBlk != nil {
					if win != nil && chatBlk != nil && win.FocusedBlockID == diffBlk.ID {
						win.FocusedBlockID = chatBlk.ID
					}
					w.host.GitPanelRenderBlock(c, t, p, m, diffBlk.ID, false, effW)
				}
			case kit.MobileVSplitRemote:
				if !w.host.RDRenderCompactStage(c, p, effW, bodyH) {
					kit.RenderFilePreviewEmptyCard(c, p, kit.WSRemoteDesktopIcon, tx.MobileVSplitRemote(), tx.MobileNodesEmptyHint(), nil)
				}
			}
		})

		w.renderPhoneVSplitDivider(c, p, tx, effH, dragSt)
	})
}

func (w *Controller) renderPhoneVSplitHeader(c *ui.Context, p kit.Palette, tx locales.Messages, disableMotion bool) {
	icon, title := w.phoneVSplitKindMeta(tx)
	ui.Row(c.Key("phone-vsplit-hdr")).FillWidth().Height(phoneVSplitHeaderH).Shrink(0).
		Padding(0, 8, 0, 12).Gap(6).AlignItems(ui.Center).Background(p.SurfaceSubtle).Children(func() {
		icon.StandardView(c, p.Accent).Shrink(0)
		ui.Text(c, title).FontSize(12).FontWeight(600).TextColor(p.Text).
			SingleLine().Ellipsis("…").Grow(1).MinWidth(0)

		closeBtn := ui.ButtonBase(c.Key("phone-vsplit-close")).
			Size(30, 30).Radius(15).Center().Shrink(0).
			Role(ui.RoleButton).Label(tx.MobileVSplitCloseTop()).Tooltip(tx.MobileVSplitCloseTop())
		closeTone := p.Muted
		closeBg := p.Text.Alpha(0.06)
		if closeBtn.Pressed() {
			closeBg = p.Pressed
			closeTone = p.Text
		} else if kit.TouchHover(c, closeBtn) {
			closeBg = p.Hover
			closeTone = p.Text
		}
		closeBtn.Background(closeBg)
		kit.ApplyTouchPressScale(c, closeBtn, 0.92, disableMotion)
		closeBtn.Children(func() {
			kit.CloseIcon.ActionView(c, closeTone)
		})
		kit.BindTouchClick(c, closeBtn, func() {
			w.TouchHapticLight(c)
			w.PhoneShell.SplitTopKind = kit.MobileVSplitNone
			w.PhoneShell.SplitDividerDrag = ui.Point{}
			c.Services().Invalidate()
		})
	})
	ui.Box(c).FillWidth().Height(0.5).Shrink(0).Background(p.Border)
}

func (w *Controller) phoneVSplitKindMeta(tx locales.Messages) (kit.IconRef, string) {
	switch w.PhoneShell.SplitTopKind {
	case kit.MobileVSplitTerminal:
		return kit.TerminalIcon, tx.MobileVSplitTerminal()
	case kit.MobileVSplitDiff:
		return kit.DiffIcon, tx.MobileVSplitDiff()
	case kit.MobileVSplitRemote:
		return kit.WSRemoteDesktopIcon, tx.MobileVSplitRemote()
	default:
		return kit.MobileSplitVerticalIcon, tx.MobileVSplitPinTop()
	}
}

func (w *Controller) renderPhoneVSplitDivider(
	c *ui.Context,
	p kit.Palette,
	tx locales.Messages,
	effH float32,
	dragSt *phoneVSplitDragState,
) {
	minDY := (phoneVSplitMinPct - dragSt.basePct) * effH
	maxDY := (phoneVSplitMaxPct - dragSt.basePct) * effH
	bounds := ui.Rect{Y: minDY, H: max(float32(1), maxDY-minDY)}

	divider := ui.Box(c.Key("phone-vsplit-divider")).FillWidth().Height(phoneVSplitDividerH).Shrink(0).
		Center().Cursor(ui.CursorResizeNS).Background(p.SurfaceSubtle).
		BorderWidth(0.5, 0, 0.5, 0).BorderColor(p.Border).
		Label(tx.MobileVSplitPinTop())

	divider.Draggable(&w.PhoneShell.SplitDividerDrag, ui.DraggableOptions{
		Axis:      ui.Vertical,
		Bounds:    &bounds,
		Rigid:     true,
		Animation: kit.MotionInstantDrag,
		Snap: func(pt ui.Point) ui.Point {
			next := clampPhoneVSplitPct(dragSt.basePct + pt.Y/max(float32(1), effH))
			w.PhoneShell.SplitTopPct = next
			dragSt.basePct = next
			dragSt.wasDragging = false
			return ui.Point{}
		},
	})

	dragging := divider.Dragging()
	dragY := divider.DragOffset().Y
	if dragging {
		dragSt.wasDragging = true
		w.PhoneShell.SplitTopPct = clampPhoneVSplitPct(dragSt.basePct + dragY/max(float32(1), effH))
		divider.Translate(0, -dragY)
	}

	pillW := float32(36)
	pillH := float32(4)
	pillCol := p.BorderStrong
	if dragging {
		pillW = 44
		pillH = 4.5
		pillCol = p.Accent
	}
	divider.Children(func() {
		ui.Box(c.Key("phone-vsplit-grabber")).Size(pillW, pillH).Radius(pillH / 2).Background(pillCol)
	})
}
