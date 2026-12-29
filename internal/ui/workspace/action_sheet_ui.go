package workspace

import (
	"cmp"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"slices"
	"strconv"
	"time"
)

func PopulateUIMenuFromActions(menu *ui.Menu, items []kit.ActionSheetItem) {
	for _, item := range items {
		if item.Separator {
			menu.Separator()
			continue
		}
		if r := item.Reactions; r != nil {
			for _, e := range r.Emoji {
				on := slices.Contains(r.On, e)
				if menu.Item(r.Label(e, on)).Checked(on).Chosen() {
					r.Pick(e, on)
				}
			}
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
	if !kit.IsPhoneWorkspace(c) || !w.UseTouchUI(c) {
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
	// A mouse right click (or Control-click) opens the same sheet as a touch
	// long press. The context-menu hook observes it because MyGo gives the
	// press to the innermost clickable child, while the hook runs for the
	// container the click lands in. It adds no native items, so no system
	// menu appears.
	el.ContextMenu(func(*ui.Menu) { w.openPhoneActionSheet(c, open) })
	// LongPressed and RightClicked mark the element clickable, which takes the
	// press from DragWindow: a phone-width window with a mouse must still move
	// when its header's empty space is dragged. A mouse right click opens the
	// sheet through the context-menu hook above, so the long-press path stays
	// on touch pointers, where a header drag is never a window drag.
	if kit.HasTouchPointer(c) && (el.LongPressed() || el.RightClicked()) {
		w.TouchHapticMedium(c)
		w.openPhoneActionSheet(c, open)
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

// openPhoneActionSheet opens the bottom action sheet for key, closing any
// revealed swipe actions and keyboard focus first.
func (w *Controller) openPhoneActionSheet(c *ui.Context, open *bool) {
	w.BlurFocusedInputs(c)
	kit.MobileSwipeListStateFor(c).OpenKey = ""
	*open = true
	c.Invalidate()
}

// AttachAdaptiveContextMenu opens the same phone sheet for a touch long press
// and a mouse right click. Larger workspaces keep their native context menu.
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
	w.AttachAdaptiveContextMenuLazy(c, p, el, key, title, func() []kit.ActionSheetItem { return items })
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
	w.AttachAdaptiveMenuButtonLazy(c, p, btn, key, title, func() []kit.ActionSheetItem { return items })
}

func (w *Controller) AttachAdaptiveMenuButtonLazy(
	c *ui.Context,
	p kit.Palette,
	btn ui.Element,
	key, title string,
	buildItems func() []kit.ActionSheetItem,
) {
	if buildItems == nil {
		return
	}
	if !kit.IsPhoneWorkspace(c) {
		btn.Menu(func(menu *ui.Menu) {
			items := buildItems()
			if len(items) == 0 {
				return
			}
			PopulateUIMenuFromActions(menu, items)
		})
		return
	}
	open := ui.Local(c.Root(), kit.PhoneActionSheetOpenKey{Key: key}, func() bool { return false })
	kit.BindTouchClick(c, btn, func() {
		w.TouchHapticSelection(c)
		w.BlurFocusedInputs(c)
		*open = !*open
	})
	if !*open && !kit.PhoneSheetShown(c, key) {
		return
	}
	items := buildItems()
	if len(items) == 0 {
		*open = false
		return
	}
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
	items, quick := splitQuickActions(items)

	kit.PhonePopoverOrSheet(c, anchor, kit.PhonePopoverSheetOpts{Key: key, Open: open, Title: title, SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder, DragHeaderHeight: 56}, func(_ ui.Element, _ bool) {
		if title != "" {
			ui.Row(c).FillWidth().Padding(2, 4, 4, 4).AlignItems(ui.Center).Shrink(0).Children(func() {
				ui.Text(c, title).FontSize(kit.FontReading).FontWeight(kit.WeightStrong).TextColor(tones.Secondary).
					SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
			})
		}
		hasAnyIcon := false
		for _, raw := range items {
			if !raw.Separator && raw.Icon != nil {
				hasAnyIcon = true
				break
			}
		}
		ui.Scroll(c.Key(key+"-scroll")).FillWidth().Grow(1).MinHeight(0).ScrollbarAxes(false, true).Children(func() {
			ui.Column(c).FillWidth().Padding(2, 0, 8, 0).Gap(4).Children(func() {
				for idx, raw := range items {
					item := raw
					if item.Separator {
						ui.Box(c).FillWidth().Height(0.5).Margin(3, 8).Background(p.Border).Shrink(0)
						continue
					}
					if item.Reactions != nil {
						picker := *item.Reactions
						picker.Side = 48
						picker.Pick = func(e string, on bool) {
							w.TouchHapticSelection(c)
							*open = false
							item.Reactions.Pick(e, on)
						}
						ui.Box(c.Key(key+"-reactions")).FillWidth().Padding(2, 2, 6, 2).Children(func() { picker.Render(c, p, disableMotion) })
						continue
					}
					rowBg := ui.RGBA(255, 255, 255, 0.56)
					rowBorder := ui.RGBA(255, 255, 255, 0.72)
					if t.Dark {
						rowBg = ui.RGBA(255, 255, 255, 0.075)
						rowBorder = ui.RGBA(255, 255, 255, 0.12)
					}
					if !kit.MobileGlassContextActive(c) {
						rowBg = p.SurfaceSubtle
						rowBorder = p.Border
					}
					labelCol := p.Text
					iconBg := p.Text.Alpha(0.06)
					iconCol := tones.Secondary
					if item.Destructive {
						rowBg = p.Danger.Alpha(0.11)
						rowBorder = p.Danger.Alpha(0.28)
						labelCol = p.Danger
						iconBg = p.Danger.Alpha(0.15)
						iconCol = p.Danger
					} else if item.Checked {
						rowBg = surf.RowSelected
						rowBorder = p.Accent.Alpha(0.32)
						labelCol = p.Accent
						iconBg = p.Accent.Alpha(0.14)
						iconCol = p.Accent
					}

					row := ui.ButtonBase(c.Key(key + "-item-" + strconv.Itoa(idx))).
						FillWidth().MinHeight(46).Radius(12).
						AlignItems(ui.Stretch).Justify(ui.Center).
						Label(item.Label).AccessSelected(item.Checked).Disabled(item.Disabled)
					if item.Disabled {
						row.Opacity(0.45)
					}
					row.Children(func() {
						vis := ui.Row(c).FillWidth().MinHeight(46).Padding(7, 12).Radius(12).Gap(12).
							AlignItems(ui.Center).Justify(ui.Start).
							Background(rowBg).Border(0.5, rowBorder)
						if !item.Disabled && row.Pressed() {
							vis.Background(p.Pressed)
						}
						if !item.Disabled {
							kit.ApplyTouchPressScaleTarget(c, row, vis, 0.97, disableMotion)
						}
						vis.Children(func() {
							if item.Icon != nil {
								ui.Box(c).Size(28, 28).Radius(8).Center().Shrink(0).
									Background(iconBg).Children(func() {
									item.Icon.StandardView(c, iconCol)
								})
							} else if hasAnyIcon {
								ui.Box(c).Size(28, 28).Shrink(0)
							}
							if item.Subtitle != "" {
								ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
									txt := ui.Text(c, item.Label).FontSize(kit.FontHeading).FontWeight(kit.WeightMedium).TextColor(labelCol).
										SingleLine().Ellipsis("…")
									if item.Checked || item.Destructive {
										txt.FontWeight(kit.WeightStrong)
									}
									ui.Text(c, item.Subtitle).FontSize(kit.FontLabel).TextColor(tones.Secondary).
										SingleLine().Ellipsis("…")
								})
							} else {
								txt := ui.Text(c, item.Label).FontSize(kit.FontHeading).FontWeight(kit.WeightMedium).TextColor(labelCol).
									SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
								if item.Checked || item.Destructive {
									txt.FontWeight(kit.WeightStrong)
								}
							}
							if item.Checked {
								kit.CheckIcon.StandardView(c, p.Accent).Shrink(0)
							}
						})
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
		w.renderQuickActions(c, p, key, open, quick, disableMotion)
	})
}

// splitQuickActions takes the common actions out of a menu, for the big buttons
// under it. One alone stays in the list.
func splitQuickActions(items []kit.ActionSheetItem) (list, quick []kit.ActionSheetItem) {
	for _, it := range items {
		switch {
		case it.Quick > 0:
			quick = append(quick, it)
		case it.Separator && (len(list) == 0 || list[len(list)-1].Separator):
		default:
			list = append(list, it)
		}
	}
	if len(quick) < 2 {
		return items, nil
	}
	if n := len(list); n > 0 && list[n-1].Separator {
		list = list[:n-1]
	}
	slices.SortStableFunc(quick, func(a, b kit.ActionSheetItem) int { return a.Quick - b.Quick })
	return list, quick
}

const quickActionH = float32(72)

func (w *Controller) renderQuickActions(c *ui.Context, p kit.Palette, key string, open *bool, quick []kit.ActionSheetItem, still bool) {
	if len(quick) == 0 {
		return
	}
	ui.Row(c.Key(key+"-quick")).FillWidth().Gap(8).Padding(4, 0, 6, 0).Shrink(0).Children(func() {
		for _, item := range quick {
			btn := ui.ButtonBase(c.Key(key + "-quick-" + strconv.Itoa(item.Quick))).Grow(1).Basis(0).MinWidth(0).Height(quickActionH).Radius(16).
				AlignItems(ui.Stretch).Label(item.Label).Disabled(item.Disabled)
			btn.Children(func() {
				vis := ui.Column(c).Fill().Radius(16).Gap(7).Padding(0, 4).Center().Background(p.SurfaceSubtle).Border(0.5, p.Border)
				tone, icon := p.Text, p.Text.Alpha(0.82)
				if item.Destructive {
					tone, icon = p.Danger, p.Danger
				}
				if btn.Pressed() {
					vis.Background(p.Pressed)
				}
				kit.ApplyTouchPressScaleTarget(c, btn, vis, 0.95, still)
				vis.Children(func() {
					if item.Icon != nil {
						ui.Box(c).Size(24, 24).Center().Children(func() { item.Icon.DrawView(c, 19, icon, 0, true) })
					}
					ui.Text(c, cmp.Or(item.Short, item.Label)).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(tone).SingleLine().Ellipsis("…")
				})
			})
			btn.OnClick(func() {
				if item.Destructive {
					w.TouchHapticWarning(c)
				} else {
					w.TouchHapticSelection(c)
				}
				*open = false
				w.runAfterSheet(c, item.Run, still)
			})
		}
	})
}

// sheetGoneAfter is how long a menu takes to slide away.
const sheetGoneAfter = 230 * time.Millisecond

// afterSheet is what a menu does once it has slid away. The menu of a row goes
// with its row, and settling a chat takes the row out of the list: done at once
// it would cut the menu off.
type afterSheet struct {
	run func()
	at  time.Time
}

func (w *Controller) runAfterSheet(c *ui.Context, run func(), still bool) {
	w.finishSheet()
	if run == nil {
		return
	}
	if still {
		run()
		return
	}
	w.PhoneShell.after = afterSheet{run: run, at: c.Now().Add(sheetGoneAfter)}
	c.Invalidate()
}

// finishSheet does what still waits for a menu to be gone.
func (w *Controller) finishSheet() {
	if run := w.PhoneShell.after.run; run != nil {
		w.PhoneShell.after = afterSheet{}
		run()
	}
}

// tickAfterSheet runs in every frame of the phone's screens.
func (w *Controller) tickAfterSheet(c *ui.Context) {
	if after := w.PhoneShell.after; after.run != nil {
		if c.Now().Before(after.at) {
			c.AnimationFrame()
			return
		}
		w.finishSheet()
		c.Invalidate()
	}
}
