package workspace

import (
	"strconv"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

func PopulateUIMenuFromActions(menu *ui.Menu, items []kit.ActionSheetItem) {
	for _, item := range items {
		if item.Separator {
			menu.Separator()
			continue
		}
		mi := menu.Item(item.Label)
		if item.Disabled {
			mi.Disabled(true)
		}
		if item.Checked {
			mi.Checked(true)
		}
		if !item.Disabled && mi.Chosen() && item.Run != nil {
			item.Run()
		}
	}
}

// attachAdaptiveContextMenuLazy is the zero-overhead variant of
// attachAdaptiveContextMenu for high-frequency list rows. On desktop it builds
// items only when the context menu is actually opened; on phone it builds items
// only while the bottom action sheet is open or animating closed.
func (w *Controller) AttachAdaptiveContextMenuLazy(
	c *ui.Context,
	p kit.Palette,
	el ui.Element,
	key, title string,
	buildItems func() []kit.ActionSheetItem,
) {
	if buildItems == nil {
		return
	}
	if !kit.IsPhoneWorkspace(c) {
		el.ContextMenu(func(menu *ui.Menu) {
			items := buildItems()
			if len(items) == 0 {
				return
			}
			PopulateUIMenuFromActions(menu, items)
		})
		return
	}
	open := ui.Local(c.Root(), kit.PhoneActionSheetOpenKey{Key: key}, func() bool { return false })
	if el.LongPressed() {
		w.BlurFocusedInputs(c)
		if listSt := kit.MobileSwipeListStateFor(c); listSt != nil && listSt.OpenKey != "" {
			listSt.OpenKey = ""
		}
		*open = true
		c.Invalidate()
	}
	if !w.UseTouchUI(c) {
		el.ContextMenu(func(menu *ui.Menu) {
			items := buildItems()
			if len(items) == 0 {
				return
			}
			PopulateUIMenuFromActions(menu, items)
		})
	}
	if !*open {
		if !kit.PhoneSheetShown(c, key) {
			return
		}
	}
	items := buildItems()
	if len(items) == 0 {
		*open = false
		return
	}
	w.RenderPhoneActionSheet(c, p, key, el, open, title, items)
}

// attachAdaptiveContextMenu attaches a native context menu on desktop/iPad and
// unifies phone viewports onto Kong's bottom-anchored action sheet triggered by
// long press (preserving mouse right-click fallback when a narrow desktop
// window uses a fine pointer).
func (w *Controller) AttachAdaptiveContextMenu(
	c *ui.Context,
	p kit.Palette,
	el ui.Element,
	key, title string,
	items []kit.ActionSheetItem,
) {
	if len(items) == 0 {
		return
	}
	if !kit.IsPhoneWorkspace(c) {
		el.ContextMenu(func(menu *ui.Menu) {
			PopulateUIMenuFromActions(menu, items)
		})
		return
	}
	open := ui.Local(c.Root(), kit.PhoneActionSheetOpenKey{Key: key}, func() bool { return false })
	if el.LongPressed() {
		w.BlurFocusedInputs(c)
		if listSt := kit.MobileSwipeListStateFor(c); listSt != nil && listSt.OpenKey != "" {
			listSt.OpenKey = ""
		}
		*open = true
		c.Invalidate()
	}
	if !w.UseTouchUI(c) {
		el.ContextMenu(func(menu *ui.Menu) {
			PopulateUIMenuFromActions(menu, items)
		})
	}
	w.RenderPhoneActionSheet(c, p, key, el, open, title, items)
}

// attachAdaptiveMenuButton attaches a native popup menu button on desktop/iPad
// and unifies phone viewports onto Kong's bottom-anchored action sheet.
func (w *Controller) AttachAdaptiveMenuButton(
	c *ui.Context,
	p kit.Palette,
	btn ui.Element,
	key, title string,
	items []kit.ActionSheetItem,
) {
	if len(items) == 0 {
		return
	}
	if !kit.IsPhoneWorkspace(c) {
		btn.Menu(func(menu *ui.Menu) {
			PopulateUIMenuFromActions(menu, items)
		})
		return
	}
	open := ui.Local(c.Root(), kit.PhoneActionSheetOpenKey{Key: key}, func() bool { return false })
	btn.OnClick(func() {
		w.TouchHapticSelection(c)
		w.BlurFocusedInputs(c)
		*open = !*open
	})
	w.RenderPhoneActionSheet(c, p, key, btn, open, title, items)
}


func (w *Controller) RenderPhoneActionSheet(
	c *ui.Context,
	p kit.Palette,
	key string,
	anchor ui.Element,
	open *bool,
	title string,
	items []kit.ActionSheetItem,
) {
	t := c.Theme()
	surf := w.host.AgentSurfaces(t, p)
	tones := w.host.AgentChatTones(t, p)
	disableMotion := kit.MotionDisabled(w.host.Motion(), c)

	kit.PhonePopoverOrSheet(c, anchor, kit.PhonePopoverSheetOpts{Key: key, Open: open, Title: title, SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder}, func(_ ui.Element, _ bool) {
		if title != "" {
			ui.Row(c).FillWidth().Padding(2, 4, 4, 4).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, title).FontSize(14).FontWeight(600).TextColor(tones.Secondary).
					SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			})
		}
		ui.Scroll(c.Key(key+"-scroll")).FillWidth().Grow(1).MinHeight(0).ScrollbarAxes(false, true).Children(func() {
			ui.Column(c).FillWidth().Padding(2, 0, 8, 0).Gap(5).Children(func() {
				for idx, raw := range items {
					item := raw
					if item.Separator {
						ui.Box(c).FillWidth().Height(0.5).Margin(3, 6).Background(p.Border).Shrink(0)
						continue
					}
					rowBg := p.SurfaceSubtle
					rowBorder := p.Border
					labelCol := p.Text
					iconBg := p.Text.Alpha(0.06)
					iconCol := tones.Secondary
					if item.Destructive {
						rowBg = p.Danger.Alpha(0.09)
						rowBorder = p.Danger.Alpha(0.24)
						labelCol = p.Danger
						iconBg = p.Danger.Alpha(0.14)
						iconCol = p.Danger
					} else if item.Checked {
						rowBg = surf.RowSelected
						rowBorder = p.Accent.Alpha(0.32)
						labelCol = p.Accent
						iconBg = p.Accent.Alpha(0.14)
						iconCol = p.Accent
					}

					row := ui.ButtonBase(c.Key(key+"-item-"+strconv.Itoa(idx))).
						FillWidth().MinHeight(46).Padding(8, 14).Radius(12).Gap(12).
						AlignItems(ui.Center).Justify(ui.Start).
						Background(rowBg).Border(0.5, rowBorder).
						Label(item.Label).Disabled(item.Disabled)
					if item.Disabled {
						row.Opacity(0.45)
					} else if row.Pressed() {
						row.Background(p.Pressed)
					}
					if !item.Disabled {
						kit.ApplyTouchPressScale(c, row, 0.98, disableMotion)
					}
					row.Children(func() {
						if item.Icon != nil {
							ui.Box(c).Size(28, 28).Radius(8).Center().Shrink(0).
								Background(iconBg).Children(func() {
								item.Icon.StandardView(c, iconCol)
							})
						}
						if item.Subtitle != "" {
							ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
								txt := ui.Text(c, item.Label).FontSize(14.5).FontWeight(500).TextColor(labelCol).
									SingleLine().Ellipsis("…")
								if item.Checked || item.Destructive {
									txt.FontWeight(600)
								}
								ui.Text(c, item.Subtitle).FontSize(12).TextColor(tones.Secondary).
									SingleLine().Ellipsis("…")
							})
						} else {
							txt := ui.Text(c, item.Label).FontSize(14.5).FontWeight(500).TextColor(labelCol).
								SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
							if item.Checked || item.Destructive {
								txt.FontWeight(600)
							}
						}
						if item.Checked {
							kit.CheckIcon.StandardView(c, p.Accent).Shrink(0)
						}
					})
					if !item.Disabled {
						row.OnClick(func() {
							if item.Destructive {
								w.TouchHapticWarning(c)
							} else {
								w.TouchHapticSelection(c)
							}
							*open = false
							if item.Run != nil {
								item.Run()
							}
						})
					}
				}
			})
		})
	})
}
