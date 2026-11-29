package main

import (
	"strconv"

	"github.com/egoist/mygo/ui"
	"kong/internal/client/voice"
)

type phoneActionSheetOpenKey struct{ key string }

// phoneActionSheetItem describes one action (or visual separator) in an adaptive
// context menu or menu button. Desktop and regular-width viewports render these
// items as a native context/popup menu; phone viewports unify them into Kong's
// bottom-anchored spring sheet (phonePopoverOrSheet).
type phoneActionSheetItem struct {
	label       string
	subtitle    string
	icon        *iconRef
	destructive bool
	disabled    bool
	checked     bool
	separator   bool
	run         func()
}

func populateUIMenuFromActions(menu *ui.Menu, items []phoneActionSheetItem) {
	for _, item := range items {
		if item.separator {
			menu.Separator()
			continue
		}
		mi := menu.Item(item.label)
		if item.disabled {
			mi.Disabled(true)
		}
		if item.checked {
			mi.Checked(true)
		}
		if !item.disabled && mi.Chosen() && item.run != nil {
			item.run()
		}
	}
}

// attachAdaptiveContextMenuLazy is the zero-overhead variant of
// attachAdaptiveContextMenu for high-frequency list rows. On desktop it builds
// items only when the context menu is actually opened; on phone it builds items
// only while the bottom action sheet is open or animating closed.
func (a *app) attachAdaptiveContextMenuLazy(
	c *ui.Context,
	p uiPalette,
	el ui.Element,
	key, title string,
	buildItems func() []phoneActionSheetItem,
) {
	if buildItems == nil {
		return
	}
	if !isPhoneWorkspace(c) {
		el.ContextMenu(func(menu *ui.Menu) {
			items := buildItems()
			if len(items) == 0 {
				return
			}
			populateUIMenuFromActions(menu, items)
		})
		return
	}
	open := ui.Local(c.Root(), phoneActionSheetOpenKey{key: key}, func() bool { return false })
	if el.LongPressed() {
		a.blurFocusedInputs(c)
		if listSt := mobileSwipeListStateFor(c); listSt != nil && listSt.openKey != "" {
			listSt.openKey = ""
		}
		*open = true
		c.Invalidate()
	}
	if !a.useTouchUI(c) {
		el.ContextMenu(func(menu *ui.Menu) {
			items := buildItems()
			if len(items) == 0 {
				return
			}
			populateUIMenuFromActions(menu, items)
		})
	}
	if !*open {
		st := ui.Local(c.Root(), adaptiveSheetDragKey{key}, func() adaptiveSheetDragState {
			return adaptiveSheetDragState{}
		})
		if !st.shown {
			return
		}
	}
	items := buildItems()
	if len(items) == 0 {
		*open = false
		return
	}
	a.renderPhoneActionSheet(c, p, key, el, open, title, items)
}

// attachAdaptiveContextMenu attaches a native context menu on desktop/iPad and
// unifies phone viewports onto Kong's bottom-anchored action sheet triggered by
// long press (preserving mouse right-click fallback when a narrow desktop
// window uses a fine pointer).
func (a *app) attachAdaptiveContextMenu(
	c *ui.Context,
	p uiPalette,
	el ui.Element,
	key, title string,
	items []phoneActionSheetItem,
) {
	if len(items) == 0 {
		return
	}
	if !isPhoneWorkspace(c) {
		el.ContextMenu(func(menu *ui.Menu) {
			populateUIMenuFromActions(menu, items)
		})
		return
	}
	open := ui.Local(c.Root(), phoneActionSheetOpenKey{key: key}, func() bool { return false })
	if el.LongPressed() {
		a.blurFocusedInputs(c)
		if listSt := mobileSwipeListStateFor(c); listSt != nil && listSt.openKey != "" {
			listSt.openKey = ""
		}
		*open = true
		c.Invalidate()
	}
	if !a.useTouchUI(c) {
		el.ContextMenu(func(menu *ui.Menu) {
			populateUIMenuFromActions(menu, items)
		})
	}
	a.renderPhoneActionSheet(c, p, key, el, open, title, items)
}

// attachAdaptiveMenuButton attaches a native popup menu button on desktop/iPad
// and unifies phone viewports onto Kong's bottom-anchored action sheet.
func (a *app) attachAdaptiveMenuButton(
	c *ui.Context,
	p uiPalette,
	btn ui.Element,
	key, title string,
	items []phoneActionSheetItem,
) {
	if len(items) == 0 {
		return
	}
	if !isPhoneWorkspace(c) {
		btn.Menu(func(menu *ui.Menu) {
			populateUIMenuFromActions(menu, items)
		})
		return
	}
	open := ui.Local(c.Root(), phoneActionSheetOpenKey{key: key}, func() bool { return false })
	btn.OnClick(func() {
		a.touchHapticSelection(c)
		a.blurFocusedInputs(c)
		*open = !*open
	})
	a.renderPhoneActionSheet(c, p, key, btn, open, title, items)
}

func (a *app) bindMobileAttachmentPickerSheet(c *ui.Context, p uiPalette, btn ui.Element, blockID string) {
	tx := a.msg()
	photoIc := fileImageIcon
	cameraIc := rdCameraIcon
	fileIc := fileDocIcon
	items := []phoneActionSheetItem{
		{
			label: tx.AgentAttachPhotos(),
			icon:  &photoIc,
			run:   func() { a.agentPickImages(blockID, false) },
		},
		{
			label: tx.AgentAttachTakePhoto(),
			icon:  &cameraIc,
			run:   func() { a.agentPickImages(blockID, true) },
		},
		{
			label: tx.AgentAttachChooseFiles(),
			icon:  &fileIc,
			run:   func() { a.agentOpenAttachmentPicker(blockID) },
		},
	}
	if voice.Supported() {
		voiceIc := agentAudioWaveIcon
		items = append(items, phoneActionSheetItem{
			label:    tx.AgentVoiceAudioNote(),
			subtitle: tx.AgentVoiceAudioNoteSubtitle(),
			icon:     &voiceIc,
			run:      func() { a.agentToggleVoiceRecord(blockID) },
		})
	}
	a.attachAdaptiveMenuButton(c, p, btn, "attach-picker-sheet-"+blockID, tx.AgentAttachFiles(), items)
}

func (a *app) renderPhoneActionSheet(
	c *ui.Context,
	p uiPalette,
	key string,
	anchor ui.Element,
	open *bool,
	title string,
	items []phoneActionSheetItem,
) {
	t := c.Theme()
	surf := a.agentSurfaces(t, p)
	tones := a.agentChatTones(t, p)
	disableMotion := a.agentMotionDisabled(c)

	phonePopoverOrSheet(c, anchor, phonePopoverSheetOpts{key: key, open: open, title: title, sheetBg: surf.PopoverBg, borderCol: surf.PopoverBorder}, func(_ ui.Element, _ bool) {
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
					if item.separator {
						ui.Box(c).FillWidth().Height(0.5).Margin(3, 6).Background(p.Border).Shrink(0)
						continue
					}
					rowBg := p.SurfaceSubtle
					rowBorder := p.Border
					labelCol := p.Text
					iconBg := p.Text.Alpha(0.06)
					iconCol := tones.Secondary
					if item.destructive {
						rowBg = p.Danger.Alpha(0.09)
						rowBorder = p.Danger.Alpha(0.24)
						labelCol = p.Danger
						iconBg = p.Danger.Alpha(0.14)
						iconCol = p.Danger
					} else if item.checked {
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
						Label(item.label).Disabled(item.disabled)
					if item.disabled {
						row.Opacity(0.45)
					} else if row.Pressed() {
						row.Background(p.Pressed)
					}
					if !item.disabled {
						applyTouchPressScale(c, row, 0.98, disableMotion)
					}
					row.Children(func() {
						if item.icon != nil {
							ui.Box(c).Size(28, 28).Radius(8).Center().Shrink(0).
								Background(iconBg).Children(func() {
								item.icon.standardView(c, iconCol)
							})
						}
						if item.subtitle != "" {
							ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
								txt := ui.Text(c, item.label).FontSize(14.5).FontWeight(500).TextColor(labelCol).
									SingleLine().Ellipsis("…")
								if item.checked || item.destructive {
									txt.FontWeight(600)
								}
								ui.Text(c, item.subtitle).FontSize(12).TextColor(tones.Secondary).
									SingleLine().Ellipsis("…")
							})
						} else {
							txt := ui.Text(c, item.label).FontSize(14.5).FontWeight(500).TextColor(labelCol).
								SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
							if item.checked || item.destructive {
								txt.FontWeight(600)
							}
						}
						if item.checked {
							checkIcon.standardView(c, p.Accent).Shrink(0)
						}
					})
					if !item.disabled {
						row.OnClick(func() {
							if item.destructive {
								a.touchHapticWarning(c)
							} else {
								a.touchHapticSelection(c)
							}
							*open = false
							if item.run != nil {
								item.run()
							}
						})
					}
				}
			})
		})
	})
}
