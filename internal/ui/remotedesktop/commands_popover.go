package remotedesktop

import (
	"fmt"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

func (r *Controller) renderDesktopCommandModifiersAndFnKeys(c *ui.Context, ch rdChromePalette, tx locales.Messages, st *remoteDesktopState) {
	ui.Row(c).FillWidth().Wrap().Gap(4).Children(func() {
		if st.softKB.modifiers == nil {
			st.softKB.modifiers = map[string]bool{}
		}
		for _, m := range []struct{ id, key, label string }{
			{"cmd", "command", r.remoteDesktopModifierLabel(st, tx, "cmd")},
			{"ctrl", "control", r.remoteDesktopModifierLabel(st, tx, "ctrl")},
			{"alt", "alt", r.remoteDesktopModifierLabel(st, tx, "alt")},
			{"shift", "shift", r.remoteDesktopModifierLabel(st, tx, "shift")},
		} {
			mod := m
			active := st.softKB.modifiers[mod.id]
			locked := st.softKB.modLocked[mod.id]
			btn := ui.ButtonBase(c.Key("remote-desktop-mod-"+mod.id)).Height(24).Padding(0, 8).Radius(6).Center().
				Background(ch.pillBg).Label(mod.label).AccessSelected(active)
			fg := ch.fgPrimary
			if active {
				btn.Background(ch.accent)
				fg = ui.Hex("#FFFFFF")
			} else if btn.Hovered() {
				btn.Background(ch.pillHover)
			}
			btn.Children(func() {
				ui.Column(c).AlignItems(ui.Center).Gap(1).Children(func() {
					ui.Text(c, mod.label).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
					if locked {
						ui.Box(c).Size(12, 1.5).Radius(1).Background(ui.Hex("#FFFFFF"))
					}
				})
			})
			btn.OnClick(func() {
				r.remoteDesktopTapModifier(mod.id, mod.key, time.Now())
				r.host.InvalidateAllWindows()
			})
		}
		for _, tap := range []struct{ id, key, label string }{
			{"esc", "escape", tx.RemoteDesktopKeyEsc()},
			{"tab", "tab", tx.RemoteDesktopKeyTab()},
		} {
			entry := tap
			btn := ui.ButtonBase(c.Key("remote-desktop-tap-"+entry.id)).Height(24).Padding(0, 8).Radius(6).Center().
				Background(ch.pillBg).Label(entry.label)
			if btn.Hovered() {
				btn.Background(ch.pillHover)
			}
			btn.Children(func() {
				ui.Text(c, entry.label).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(ch.fgPrimary).SingleLine()
			})
			btn.OnClick(func() {
				st.menusA.cmdMenuOpen = false
				r.remoteDesktopSendKeyTap(entry.key)
			})
		}
	})

	// Compact F1–F12 function keys grid.
	ui.Text(c, tx.RemoteDesktopFunctionKeys()).Padding(2, 4, 0, 4).FontSize(kit.FontMicro).FontWeight(kit.WeightStrong).TextColor(ch.fgFaint)
	ui.Row(c).FillWidth().Wrap().Gap(4).Children(func() {
		for i := 1; i <= 12; i++ {
			fnIdx := i
			lbl := fmt.Sprintf("F%d", fnIdx)
			key := fmt.Sprintf("f%d", fnIdx)
			btn := ui.ButtonBase(c.Key("rd-cmd-fn-" + lbl)).Width(40).Height(22).Radius(5).Center().
				Background(ch.pillBg).Label(lbl)
			if btn.Hovered() {
				btn.Background(ch.pillHover)
			}
			btn.Children(func() {
				ui.Text(c, lbl).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).FontFeatures("tnum").TextColor(ch.fgPrimary).SingleLine()
			})
			btn.OnClick(func() {
				st.menusA.cmdMenuOpen = false
				r.remoteDesktopSendKeyTap(key)
			})
		}
	})
}

func (r *Controller) renderDesktopCommandQuickInputs(c *ui.Context, ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, controlling bool) {
	ui.Column(c).FillWidth().Gap(5).Children(func() {
		ui.Text(c, tx.RemoteDesktopQuickInput()).Padding(0, 4).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(ch.fgFaint)
		quickInputs := r.host.QuickInputs()
		if len(quickInputs) == 0 {
			ui.Text(c, tx.RemoteDesktopQuickInputEmpty()).Padding(0, 4).FontSize(kit.FontCaption).TextColor(ch.fgFaint)
		} else {
			for _, qi := range quickInputs {
				item := qi
				lbl := item.Label
				if lbl == "" {
					lbl = item.Text
				}
				ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
					sendBtn := ui.ButtonBase(c.Key("rd-qi-send-"+item.ID)).Grow(1).Height(26).Padding(0, 8).Radius(6).
						Background(ch.pillBg).AlignItems(ui.Center).Justify(ui.Start).Disabled(!controlling).Label(lbl)
					if sendBtn.Hovered() {
						sendBtn.Background(ch.pillHover)
					}
					sendBtn.Children(func() {
						ui.Text(c, lbl).FontSize(kit.FontLabel).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
					})
					sendBtn.OnClick(func() {
						st.menusA.cmdMenuOpen = false
						r.remoteDesktopDispatchVirtualText(item.Text)
					})
					delBtn := ui.ButtonBase(c.Key("rd-qi-del-"+item.ID)).Size(24, 24).Radius(6).Center().Shrink(0).Label(tx.RemoteDesktopClose())
					if delBtn.Hovered() {
						delBtn.Background(ch.dangerBg)
					}
					delBtn.Children(func() { kit.CloseIcon.StandardView(c, ch.fgMuted) })
					delBtn.OnClick(func() {
						r.host.RemoveQuickInput(item.ID)
						r.host.InvalidateAllWindows()
					})
				})
			}
		}
		ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
			ui.TextInputBase(c.Key("rd-qi-text"), &st.softKB.quickInputText).
				Grow(1).Height(26).Padding(0, 8).Radius(6).
				Background(ch.pillBg).Border(0.5, ch.pillBorder).
				FontSize(kit.FontCaption).TextColor(ch.fgPrimary).PlaceholderColor(ch.fgFaint).
				Placeholder(tx.RemoteDesktopQuickInputTextPlaceholder()).
				OnSubmit(func() {
					if strings.TrimSpace(st.softKB.quickInputText) != "" {
						r.host.AddQuickInput(st.softKB.quickInputLabel, st.softKB.quickInputText)
						st.softKB.quickInputLabel = ""
						st.softKB.quickInputText = ""
						r.host.InvalidateAllWindows()
					}
				})
			addBtn := ui.ButtonBase(c.Key("rd-qi-add")).Height(26).Padding(0, 10).Radius(6).Center().Shrink(0).
				Background(ch.accent).Label(tx.RemoteDesktopQuickInputAdd()).
				Disabled(strings.TrimSpace(st.softKB.quickInputText) == "")
			addBtn.Children(func() {
				ui.Text(c, tx.RemoteDesktopQuickInputAdd()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(ui.Hex("#FFFFFF")).SingleLine()
			})
			addBtn.OnClick(func() {
				if strings.TrimSpace(st.softKB.quickInputText) != "" {
					r.host.AddQuickInput(st.softKB.quickInputLabel, st.softKB.quickInputText)
					st.softKB.quickInputLabel = ""
					st.softKB.quickInputText = ""
					r.host.InvalidateAllWindows()
				}
			})
		})
	})
}

func (r *Controller) renderDesktopCommandHostSecurity(c *ui.Context, ch rdChromePalette, st *remoteDesktopState) {
	rhText := func(key string) string {
		return locales.Catalog.Format(r.host.EffectiveLocale(c), "remoteHost"+key, nil)
	}
	ui.Column(c).FillWidth().Gap(5).Children(func() {
		ui.Text(c, rhText("SecuritySection")).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(ch.fgMuted)
		// 1. Auto-Unlock button (Enable -> password modal; when ON -> Password / Disable).
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, rhText("AutoUnlock")).Grow(1).FontSize(kit.FontLabel).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
			if !st.status.AutoUnlockEnabled {
				r.rdPopActionBtn(c, "rd-sec-autounlock-enable", ch, rhText("AutoUnlockEnable"), st.unlockUI.unlockBusy, func() {
					st.menusA.cmdMenuOpen = false
					r.remoteDesktopOpenUnlockModal("configure")
				})
			} else {
				r.rdPopActionBtn(c, "rd-sec-autounlock-pw", ch, rhText("UnlockPasswordEdit"), st.unlockUI.unlockBusy, func() {
					st.menusA.cmdMenuOpen = false
					r.remoteDesktopOpenUnlockModal("configure")
				})
				r.rdPopActionBtn(c, "rd-sec-autounlock-off", ch, rhText("AutoUnlockDisable"), st.unlockUI.unlockBusy, func() {
					off := false
					r.remoteDesktopToggleHostSecurity(kongproto.RemoteHostUnlockConfig{AutoUnlockEnabled: &off})
				})
			}
		})
		// 2. Auto-Lock after disconnect toggle.
		autoLock := st.status.AutoLockOnDisconnect
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, rhText("AutoLockOnDisconnect")).Grow(1).FontSize(kit.FontLabel).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
			kit.SettingsSwitchKeyed(c.Key("rd-sec-autolock"), &autoLock).
				Disabled(st.unlockUI.unlockBusy).
				OnChange(func() {
					v := autoLock
					r.remoteDesktopToggleHostSecurity(kongproto.RemoteHostUnlockConfig{AutoLockOnDisconnect: &v})
				})
		})
		// 3. Keep Mac awake toggle.
		keepAwake := st.status.KeepAwake
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, rhText("KeepAwake")).Grow(1).FontSize(kit.FontLabel).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
			kit.SettingsSwitchKeyed(c.Key("rd-sec-keepawake"), &keepAwake).
				Disabled(st.unlockUI.unlockBusy).
				OnChange(func() {
					v := keepAwake
					r.remoteDesktopToggleHostSecurity(kongproto.RemoteHostUnlockConfig{KeepAwake: &v})
				})
		})
	})
}

func (r *Controller) renderDesktopCommandsPopover(c *ui.Context, ch rdChromePalette, tx locales.Messages, anchor ui.Element) {
	st := r.remoteDesktopState()
	controlling := st.leaseID != "" && st.target.Kind == "display"
	kit.PhonePopoverOrSheet(c, anchor, kit.PhonePopoverSheetOpts{Key: "rd-cmd-sheet", Open: &st.menusA.cmdMenuOpen, Title: tx.RemoteDesktopCommands(), SheetBg: ch.popBg, BorderCol: ch.popBorder}, func(panel ui.Element, sheet bool) {
		renderContent := func() {
			isWindowsHost := r.remoteDesktopHostPlatform(st) == "windows"
			ui.Text(c, tx.RemoteDesktopCommands()).Padding(0, 4).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(ch.fgFaint)
			type cmdEntry struct {
				id, label, badge, key string
				mods                  []string
				lock                  bool
			}
			items := []cmdEntry{
				{"spotlight", tx.RemoteDesktopCmdSpotlight(), "⌘Space", "space", []string{"cmd"}, false},
				{"switch-app", tx.RemoteDesktopCmdSwitchApp(), "⌘Tab", "tab", []string{"cmd"}, false},
				{"mission", tx.RemoteDesktopCmdMissionControl(), "⌃↑", "arrowup", []string{"ctrl"}, false},
				{"app-windows", tx.RemoteDesktopCmdAppWindows(), "⌃↓", "arrowdown", []string{"ctrl"}, false},
				{"show-desktop", tx.RemoteDesktopCmdShowDesktop(), "F11", "f11", nil, false},
				{"lock", tx.RemoteDesktopCmdLockScreen(), "⌃⌘Q", "", nil, true},
				{"force-quit", tx.RemoteDesktopCmdForceQuit(), "⌘⌥Esc", "escape", []string{"cmd", "alt"}, false},
			}
			if isWindowsHost {
				items = []cmdEntry{
					{"lock", tx.RemoteDesktopCmdLockScreen(), "Win+L", "", nil, true},
				}
			}
			for _, cmd := range items {
				item := cmd
				row := ui.ButtonBase(c.Key("rd-cmd-"+item.id)).FillWidth().Height(28).Padding(0, 8).Radius(7).
					AlignItems(ui.Center).Disabled(!controlling).Label(item.label)
				if row.Hovered() {
					row.Background(ch.pillHover)
				}
				row.Children(func() {
					ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
						fg := ch.fgPrimary
						if !controlling {
							fg = ch.fgFaint
						}
						ui.Text(c, item.label).Grow(1).FontSize(kit.FontLabel).TextColor(fg).SingleLine()
						ui.Box(c).Padding(2, 6).Radius(5).Background(ch.pillBg).Border(0.5, ch.pillBorder).Children(func() {
							ui.Text(c, item.badge).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).FontFeatures("tnum").TextColor(ch.fgMuted).SingleLine()
						})
					})
				})
				row.OnClick(func() {
					st.menusA.cmdMenuOpen = false
					if item.lock {
						r.remoteDesktopLockScreen()
						return
					}
					r.remoteDesktopSendKeyTap(item.key, item.mods...)
				})
			}

			// 3-state Sticky/Locked modifiers + Esc/Tab + F1–F12.
			if controlling {
				ui.Box(c).FillWidth().Height(0.5).Background(ch.pillBorder)
				r.renderDesktopCommandModifiersAndFnKeys(c, ch, tx, st)
			}

			ui.Box(c).FillWidth().Height(0.5).Background(ch.pillBorder)

			// Local Input Method (IME) toggle so Pinyin/Japanese candidate
			// window pops up locally and commits text to the remote host.
			if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
				imeRow := ui.ButtonBase(c.Key("rd-cmd-local-ime")).FillWidth().Height(28).Padding(0, 8).Radius(7).
					AlignItems(ui.Center).Label(tx.RemoteDesktopLocalIME()).AccessSelected(st.cursorClip.localIME)
				if imeRow.Hovered() {
					imeRow.Background(ch.pillHover)
				}
				imeRow.Children(func() {
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						kit.RDIMEIcon.StandardView(c, ch.fgMuted).Shrink(0)
						ui.Text(c, tx.RemoteDesktopLocalIME()).Grow(1).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(ch.fgPrimary).SingleLine()
						trackCol := ch.pillBg
						knobAlign := ui.Start
						if st.cursorClip.localIME {
							trackCol = ch.emerald
							knobAlign = ui.End
						}
						ui.Row(c).Size(28, 16).Padding(2).Radius(8).Background(trackCol).AlignItems(ui.Center).Justify(knobAlign).Shrink(0).Children(func() {
							ui.Box(c).Size(12, 12).Radius(6).Background(ui.Hex("#FFFFFF"))
						})
					})
				})
				imeRow.OnClick(func() {
					st.cursorClip.localIME = !st.cursorClip.localIME
					r.syncRemoteDesktopNativeInteraction()
					r.host.InvalidateAllWindows()
				})
				ui.Box(c).FillWidth().Height(0.5).Background(ch.pillBorder)
			}

			// Quick Input custom macros (1-tap typing, persisted in preferences).
			r.renderDesktopCommandQuickInputs(c, ch, tx, st, controlling)

			ui.Box(c).FillWidth().Height(0.5).Background(ch.pillBorder)

			// UU-aligned Security section: Auto-Unlock, Auto-Lock on disconnect, Keep Awake.
			if st.status.RemoteDesktopControl && !st.isAppleShare() {
				r.renderDesktopCommandHostSecurity(c, ch, st)
				ui.Box(c).FillWidth().Height(0.5).Background(ch.pillBorder)
			}

			// Clipboard push/pull + snapshot.
			ui.Row(c).FillWidth().Gap(6).Children(func() {
				r.rdPopActionBtn(c, "remote-desktop-sync-clipboard", ch, tx.RemoteDesktopSyncClipboard(), !controlling, func() {
					st.menusA.cmdMenuOpen = false
					r.remoteDesktopSyncClipboardToHost()
				})
				r.rdPopActionBtn(c, "remote-desktop-pull-clipboard", ch, tx.RemoteDesktopPullClipboard(), !st.hasActiveStreamOrApple(), func() {
					st.menusA.cmdMenuOpen = false
					r.remoteDesktopPullClipboardFromHost()
				})
			})
			ui.Row(c).FillWidth().Gap(6).Children(func() {
				r.rdPopActionBtn(c, "remote-desktop-snapshot", ch, tx.RemoteDesktopSnapshot(), st.busy || st.isAppleShare(), func() {
					st.menusA.cmdMenuOpen = false
					r.startRemoteDesktopTarget(st.target, true)
				})
				r.rdPopActionBtn(c, "rd-cmd-scale", ch, tx.RemoteDesktopScaleToggle(), false, func() {
					st.menusA.cmdMenuOpen = false
					r.remoteDesktopToggleScale()
				})
			})
		}
		if sheet {
			ui.Scroll(c.Key("rd-cmd-sheet-scroll")).FillWidth().Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).FillWidth().Padding(2, 0, 8, 0).Gap(7).Children(renderContent)
			})
			return
		}
		panel.Margin(6, 0, 0, 0).Width(284).Padding(10).Gap(7).Radius(13).
			Background(ch.popBg).Border(1, ch.popBorder).
			Shadow(0, 16, 40, 0, ui.RGBA(0, 0, 0, 0.52)).Children(renderContent)
	})
}
