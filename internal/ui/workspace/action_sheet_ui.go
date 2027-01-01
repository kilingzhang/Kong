package workspace

import (
	"cmp"
	"slices"
	"strconv"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
				menu.Item(r.Label(e, on)).Checked(on).OnClick(func() { r.Pick(e, on) })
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
		if !item.Disabled && item.Run != nil {
			mi.OnClick(item.Run)
		}
	}
}

// AttachAdaptiveContextMenuLazy gives el the menu that build lists as it opens: a
// native one for a right click, or a sheet at the bottom of a phone, for a long
// press too.
func (w *Controller) AttachAdaptiveContextMenuLazy(p kit.Palette, el ui.Element, key, title string, build func() []kit.ActionSheetItem) {
	w.attachContextMenu(p, el, key, live.Just(title), build)
}

// attachContextMenu is AttachAdaptiveContextMenuLazy for a title that changes.
func (w *Controller) attachContextMenu(p kit.Palette, el ui.Element, key string, title func() string, build func() []kit.ActionSheetItem) {
	if !kit.IsPhoneWorkspace() || !kit.UsesTouchControls() {
		el.ContextMenu(func(menu *ui.Menu) { PopulateUIMenuFromActions(menu, build()) })
		return
	}
	sheet := actionSheet{w: w, p: p, key: key, title: title, build: build, open: kit.SheetOpen(key)}
	// The hook runs for a right click anywhere in el, and adds no items, so that no
	// system menu appears.
	el.ContextMenu(func(*ui.Menu) { sheet.show() })
	// A long press makes the element clickable, which takes the press from
	// DragWindow: a phone-width window with a mouse must still move when its
	// header's empty space is dragged.
	if kit.HasTouchPointer() {
		el.OnLongPress(func() {
			kit.PlayTouchHapticMedium()
			sheet.show()
		})
	}
	sheet.render(el)
}

// AttachAdaptiveMenuButtonLazy has btn open the menu that build lists as it opens:
// a native one, or a sheet at the bottom of a phone.
func (w *Controller) AttachAdaptiveMenuButtonLazy(p kit.Palette, btn ui.Element, key, title string, build func() []kit.ActionSheetItem) {
	w.attachMenuButton(p, btn, key, live.Just(title), build)
}

// attachMenuButton is AttachAdaptiveMenuButtonLazy for a title that changes.
func (w *Controller) attachMenuButton(p kit.Palette, btn ui.Element, key string, title func() string, build func() []kit.ActionSheetItem) {
	if !kit.IsPhoneWorkspace() {
		btn.Menu(func(menu *ui.Menu) { PopulateUIMenuFromActions(menu, build()) })
		return
	}
	sheet := actionSheet{w: w, p: p, key: key, title: title, build: build, open: kit.SheetOpen(key)}
	kit.BindTouchClick(btn, func() {
		kit.PlayTouchHapticSelection()
		sheet.show()
	})
	sheet.render(btn)
}

// actionSheet is a menu as a sheet at the bottom of a phone.
type actionSheet struct {
	w     *Controller
	p     kit.Palette
	key   string
	title func() string
	build func() []kit.ActionSheetItem
	open  *ui.Signal[bool]
}

func (a actionSheet) show() {
	if len(a.build()) == 0 {
		return
	}
	ui.Current().Blur()
	kit.MobileSwipeListStateFor().OpenKey = "" // what a swipe has opened
	a.open.Set(true)
}

// pick closes the sheet for one of its items.
func (a actionSheet) pick(item kit.ActionSheetItem) {
	if item.Destructive {
		kit.PlayTouchHapticWarning()
	} else {
		kit.PlayTouchHapticSelection()
	}
	a.open.Set(false)
}

func (a actionSheet) render(anchor ui.Element) {
	surf := a.w.host.AgentSurfaces(kit.Theme(), a.p)
	kit.PhonePopoverOrSheet(anchor, kit.PhonePopoverSheetOpts{Key: a.key, Open: a.open, Title: a.title(), SheetBg: surf.PopoverBg, BorderCol: surf.PopoverBorder, DragHeaderHeight: 56}, func(ui.Element, bool) {
		tones := a.w.host.AgentChatTones(kit.Theme(), a.p)
		items, quick := splitQuickActions(a.build())
		if title := a.title(); title != "" {
			ui.Row().Style(s.Width(s.Fill), s.Padding(2, 4, 4, 4), s.NoShrink(true)).Children(func() {
				ui.Text(title).Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightStrong), s.TextColor(tones.Secondary), s.SingleLine(true), s.Grow(1), s.MinWidth(0))
			})
		}
		icons := slices.ContainsFunc(items, func(it kit.ActionSheetItem) bool { return !it.Separator && it.Icon != nil })
		ui.ScrollView().Key(a.key+"-scroll").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).ScrollbarAxes(false, true).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(2, 0, 8, 0), s.Gap(4)).Children(func() {
				for i, item := range items {
					switch {
					case item.Separator:
						ui.Box().Style(s.Height(0.5), s.Margin(3, 8), s.Background(a.p.Border), s.NoShrink(true))
					case item.Reactions != nil:
						picker := *item.Reactions
						picker.Side = 48
						picker.Pick = func(e string, on bool) {
							a.pick(item)
							item.Reactions.Pick(e, on)
						}
						ui.Box().Key(a.key+"-reactions").Style(s.Width(s.Fill), s.Padding(2, 2, 6, 2)).Children(func() { picker.Render(a.p, kit.MotionContextDisabled()) })
					default:
						a.renderItem(i, item, icons, surf, tones)
					}
				}
			})
		})
		a.renderQuick(quick)
	})
}

func (a actionSheet) renderItem(i int, item kit.ActionSheetItem, icons bool, surf kit.AgentSurfaceSpec, tones kit.AgentTones) {
	p := a.p
	ground, edge := s.RGBA(255, 255, 255, 0.56), s.RGBA(255, 255, 255, 0.72)
	if kit.IsDark() {
		ground, edge = s.RGBA(255, 255, 255, 0.075), s.RGBA(255, 255, 255, 0.12)
	}
	if !kit.MobileGlassContextActive() {
		ground, edge = p.SurfaceSubtle, p.Border
	}
	word, weight, under, icon := p.Text, kit.WeightMedium, p.Text.Alpha(0.06), tones.Secondary
	switch {
	case item.Destructive:
		ground, edge = p.Danger.Alpha(0.11), p.Danger.Alpha(0.28)
		word, weight, under, icon = p.Danger, kit.WeightStrong, p.Danger.Alpha(0.15), p.Danger
	case item.Checked:
		ground, edge = surf.RowSelected, p.Accent.Alpha(0.32)
		word, weight, under, icon = p.Accent, kit.WeightStrong, p.Accent.Alpha(0.14), p.Accent
	}
	row := ui.ButtonBase().Key(a.key+"-item-"+strconv.Itoa(i)).Group().
		Style(s.Width(s.Fill), s.MinHeight(46), s.Radius(12), s.NoShrink(true), s.Align(s.Stretch), s.Disabled(s.Opacity(0.225))).
		Label(item.Label).AccessSelected(item.Checked).Disabled(item.Disabled)
	row.Children(func() {
		vis := ui.Row().Style(s.Width(s.Fill), s.MinHeight(46), s.Padding(7, 12), s.Radius(12), s.Gap(12), s.Background(ground), s.BorderWidth(0.5), s.BorderColor(edge),
			s.GroupPressed(s.Background(p.Pressed)))
		if !item.Disabled {
			kit.ApplyTouchPressScaleTarget(row, vis, 0.97, kit.MotionContextDisabled())
		}
		vis.Children(func() {
			if item.Icon != nil {
				ui.Box().Style(s.Width(28), s.Height(28), s.Radius(8), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true), s.Background(under)).Children(func() { item.Icon.StandardView(icon) })
			} else if icons {
				ui.Box().Style(s.Width(28), s.Height(28), s.NoShrink(true))
			}
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
				ui.Text(item.Label).Style(s.FontSize(kit.FontHeading), s.FontWeight(weight), s.TextColor(word), s.SingleLine(true))
				if item.Subtitle != "" {
					ui.Text(item.Subtitle).Style(s.FontSize(kit.FontLabel), s.TextColor(tones.Secondary), s.SingleLine(true))
				}
			})
			if item.Checked {
				kit.CheckIcon.StandardView(p.Accent).Style(s.NoShrink(true))
			}
		})
	}).OnClick(func() {
		a.pick(item)
		if item.Run != nil {
			item.Run()
		}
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

func (a actionSheet) renderQuick(quick []kit.ActionSheetItem) {
	if len(quick) == 0 {
		return
	}
	p := a.p
	ui.Row().Key(a.key+"-quick").Style(s.Width(s.Fill), s.Gap(8), s.Padding(4, 0, 6, 0), s.NoShrink(true)).Children(func() {
		for _, item := range quick {
			tone, icon := p.Text, p.Text.Alpha(0.82)
			if item.Destructive {
				tone, icon = p.Danger, p.Danger
			}
			btn := ui.ButtonBase().Key(a.key+"-quick-"+strconv.Itoa(item.Quick)).Group().
				Style(s.Grow(1), s.Basis(0), s.MinWidth(0), s.Height(quickActionH), s.Radius(16), s.Align(s.Stretch)).Label(item.Label).Disabled(item.Disabled)
			btn.Children(func() {
				vis := ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Radius(16), s.Gap(7), s.Padding(0, 4), s.Align(s.Center), s.Justify(s.Center),
					s.Background(p.SurfaceSubtle), s.BorderWidth(0.5), s.BorderColor(p.Border), s.GroupPressed(s.Background(p.Pressed)))
				kit.ApplyTouchPressScaleTarget(btn, vis, 0.95, kit.MotionContextDisabled())
				vis.Children(func() {
					if item.Icon != nil {
						ui.Box().Style(s.Width(24), s.Height(24), s.Align(s.Center), s.Justify(s.Center)).Children(func() { item.Icon.DrawView(19, icon, 0, true) })
					}
					ui.Text(cmp.Or(item.Short, item.Label)).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(tone), s.SingleLine(true))
				})
			}).OnClick(func() {
				a.pick(item)
				a.w.runAfterSheet(item.Run)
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
	run  func()
	stop func()
}

func (w *Controller) runAfterSheet(run func()) {
	w.finishSheet()
	switch {
	case run == nil:
	case kit.MotionContextDisabled():
		run()
	default:
		w.PhoneShell.after = afterSheet{run: run, stop: ui.Current().After(sheetGoneAfter, w.finishSheet)}
	}
}

// finishSheet does what still waits for a menu to be gone.
func (w *Controller) finishSheet() {
	after := w.PhoneShell.after
	w.PhoneShell.after = afterSheet{}
	if after.run != nil {
		after.stop()
		after.run()
	}
}
