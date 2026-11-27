package main

import (
	"fmt"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongd"
	"kong/locales"
	"runtime"
	"strconv"
	"strings"
	"time"
)

func (a *app) renderDesktopClipboardPopover(c *ui.Context, ch rdChromePalette, tx locales.Messages, anchor ui.Element) {
	st := a.remoteDesktopState()
	controlling := st.leaseID != "" && st.target.Kind == "display"
	phonePopoverOrSheet(c, "rd-clip-sheet", anchor, &st.menusA.clipMenuOpen, tx.RemoteDesktopClipboard(), ch.popBg, ch.popBorder, nil, func(panel ui.Element, sheet bool) {
		renderContent := func() {
			ui.Text(c, tx.RemoteDesktopClipboard()).Padding(0, 4).FontSize(10.5).FontWeight(600).TextColor(ch.fgFaint)

			// Auto-sync clipboard toggle row.
			autoOn := !st.cursorClip.clipboardSyncDisabled
			syncRow := ui.ButtonBase(c.Key("rd-clip-auto-toggle")).FillWidth().Height(32).Padding(0, 8).Radius(8).
				AlignItems(ui.Center).Label(tx.RemoteDesktopClipboardAutoSync()).AccessSelected(autoOn)
			if syncRow.Hovered() {
				syncRow.Background(ch.pillHover)
			}
			syncRow.Children(func() {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tx.RemoteDesktopClipboardAutoSync()).Grow(1).FontSize(12).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
					trackCol := ch.pillBg
					knobAlign := ui.Start
					if autoOn {
						trackCol = ch.emerald
						knobAlign = ui.End
					}
					ui.Row(c).Size(30, 17).Padding(2).Radius(8.5).Background(trackCol).AlignItems(ui.Center).Justify(knobAlign).Shrink(0).Children(func() {
						ui.Box(c).Size(13, 13).Radius(6.5).Background(ui.Hex("#FFFFFF"))
					})
				})
			})
			syncRow.OnClick(func() {
				st.cursorClip.clipboardSyncDisabled = !st.cursorClip.clipboardSyncDisabled
				a.invalidateAllWindows()
			})

			ui.Box(c).FillWidth().Height(0.5).Background(ch.pillBorder)

			ui.Column(c).FillWidth().Gap(6).Children(func() {
				a.rdPopActionBtn(c, "rd-clip-send", ch, tx.RemoteDesktopSyncClipboard(), !controlling, func() {
					st.menusA.clipMenuOpen = false
					a.remoteDesktopSyncClipboardToHost()
				})
				a.rdPopActionBtn(c, "rd-clip-pull", ch, tx.RemoteDesktopPullClipboard(), st.stream == nil, func() {
					st.menusA.clipMenuOpen = false
					a.remoteDesktopPullClipboardFromHost()
				})
			})
		}
		if sheet {
			ui.Column(c).FillWidth().Padding(2, 0, 8, 0).Gap(8).Children(renderContent)
			return
		}
		panel.Margin(6, 0, 0, 0).Width(240).Padding(10).Gap(8).Radius(13).
			Background(ch.popBg).Border(1, ch.popBorder).
			Shadow(0, 16, 40, 0, ui.RGBA(0, 0, 0, 0.52)).Children(renderContent)
	})
}

func (a *app) renderDesktopCommandsPopover(c *ui.Context, ch rdChromePalette, tx locales.Messages, anchor ui.Element) {
	st := a.remoteDesktopState()
	controlling := st.leaseID != "" && st.target.Kind == "display"
	phonePopoverOrSheet(c, "rd-cmd-sheet", anchor, &st.menusA.cmdMenuOpen, tx.RemoteDesktopCommands(), ch.popBg, ch.popBorder, nil, func(panel ui.Element, sheet bool) {
		renderContent := func() {
			ui.Text(c, tx.RemoteDesktopCommands()).Padding(0, 4).FontSize(10.5).FontWeight(600).TextColor(ch.fgFaint)
			for _, cmd := range []struct {
				id, label, badge, key string
				mods                  []string
			}{
				{"spotlight", tx.RemoteDesktopCmdSpotlight(), "⌘Space", "space", []string{"cmd"}},
				{"switch-app", tx.RemoteDesktopCmdSwitchApp(), "⌘Tab", "tab", []string{"cmd"}},
				{"mission", tx.RemoteDesktopCmdMissionControl(), "⌃↑", "arrowup", []string{"ctrl"}},
				{"app-windows", tx.RemoteDesktopCmdAppWindows(), "⌃↓", "arrowdown", []string{"ctrl"}},
				{"show-desktop", tx.RemoteDesktopCmdShowDesktop(), "F11", "f11", nil},
				{"lock", tx.RemoteDesktopCmdLockScreen(), "⌃⌘Q", "q", []string{"ctrl", "cmd"}},
				{"force-quit", tx.RemoteDesktopCmdForceQuit(), "⌘⌥Esc", "escape", []string{"cmd", "alt"}},
			} {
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
						ui.Text(c, item.label).Grow(1).FontSize(12).TextColor(fg).SingleLine()
						ui.Box(c).Padding(2, 6).Radius(5).Background(ch.pillBg).Border(0.5, ch.pillBorder).Children(func() {
							ui.Text(c, item.badge).FontSize(10.5).FontWeight(500).FontFeatures("tnum").TextColor(ch.fgMuted).SingleLine()
						})
					})
				})
				row.OnClick(func() {
					st.menusA.cmdMenuOpen = false
					a.remoteDesktopSendKeyTap(item.key, item.mods...)
				})
			}

			// 3-state Sticky/Locked modifiers + Esc/Tab + F1–F12.
			if controlling {
				ui.Box(c).FillWidth().Height(0.5).Background(ch.pillBorder)
				ui.Row(c).FillWidth().Wrap().Gap(4).Children(func() {
					if st.softKB.modifiers == nil {
						st.softKB.modifiers = map[string]bool{}
					}
					for _, m := range []struct{ id, key, label string }{
						{"cmd", "command", tx.RemoteDesktopKeyCmd()},
						{"ctrl", "control", tx.RemoteDesktopKeyCtrl()},
						{"alt", "alt", tx.RemoteDesktopKeyOpt()},
						{"shift", "shift", tx.RemoteDesktopKeyShift()},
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
								ui.Text(c, mod.label).FontSize(11).FontWeight(500).TextColor(fg).SingleLine()
								if locked {
									ui.Box(c).Size(12, 1.5).Radius(1).Background(ui.Hex("#FFFFFF"))
								}
							})
						})
						btn.OnClick(func() {
							a.remoteDesktopTapModifier(mod.id, mod.key, time.Now())
							a.invalidateAllWindows()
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
							ui.Text(c, entry.label).FontSize(11).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
						})
						btn.OnClick(func() {
							st.menusA.cmdMenuOpen = false
							a.remoteDesktopSendKeyTap(entry.key)
						})
					}
				})

				// Compact F1–F12 function keys grid.
				ui.Text(c, tx.RemoteDesktopFunctionKeys()).Padding(2, 4, 0, 4).FontSize(10).FontWeight(600).TextColor(ch.fgFaint)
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
							ui.Text(c, lbl).FontSize(10.5).FontWeight(500).FontFeatures("tnum").TextColor(ch.fgPrimary).SingleLine()
						})
						btn.OnClick(func() {
							st.menusA.cmdMenuOpen = false
							a.remoteDesktopSendKeyTap(key)
						})
					}
				})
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
						rdIMEIcon.standardView(c, ch.fgMuted).Shrink(0)
						ui.Text(c, tx.RemoteDesktopLocalIME()).Grow(1).FontSize(11.5).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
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
					a.syncRemoteDesktopNativeInteraction()
					a.invalidateAllWindows()
				})
				ui.Box(c).FillWidth().Height(0.5).Background(ch.pillBorder)
			}

			// Quick Input custom macros (1-tap typing, persisted in preferences).
			ui.Column(c).FillWidth().Gap(5).Children(func() {
				ui.Text(c, tx.RemoteDesktopQuickInput()).Padding(0, 4).FontSize(10.5).FontWeight(600).TextColor(ch.fgFaint)
				if len(a.prefs.RemoteDesktop.QuickInputs) == 0 {
					ui.Text(c, tx.RemoteDesktopQuickInputEmpty()).Padding(0, 4).FontSize(10.5).TextColor(ch.fgFaint)
				} else {
					for _, qi := range a.prefs.RemoteDesktop.QuickInputs {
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
								ui.Text(c, lbl).FontSize(11.5).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
							})
							sendBtn.OnClick(func() {
								st.menusA.cmdMenuOpen = false
								a.remoteDesktopDispatchVirtualText(item.Text)
							})
							delBtn := ui.ButtonBase(c.Key("rd-qi-del-"+item.ID)).Size(24, 24).Radius(6).Center().Shrink(0).Label(tx.RemoteDesktopClose())
							if delBtn.Hovered() {
								delBtn.Background(ch.dangerBg)
							}
							delBtn.Children(func() { closeIcon.standardView(c, ch.fgMuted) })
							delBtn.OnClick(func() {
								a.removeRDQuickInput(item.ID)
								a.invalidateAllWindows()
							})
						})
					}
				}
				ui.Row(c).FillWidth().Gap(4).AlignItems(ui.Center).Children(func() {
					ui.TextInputBase(c.Key("rd-qi-text"), &st.softKB.quickInputText).
						Grow(1).Height(26).Padding(0, 8).Radius(6).
						Background(ch.pillBg).Border(0.5, ch.pillBorder).
						FontSize(11).TextColor(ch.fgPrimary).PlaceholderColor(ch.fgFaint).
						Placeholder(tx.RemoteDesktopQuickInputTextPlaceholder()).
						OnSubmit(func() {
							if strings.TrimSpace(st.softKB.quickInputText) != "" {
								a.addRDQuickInput(st.softKB.quickInputLabel, st.softKB.quickInputText)
								st.softKB.quickInputLabel = ""
								st.softKB.quickInputText = ""
								a.invalidateAllWindows()
							}
						})
					addBtn := ui.ButtonBase(c.Key("rd-qi-add")).Height(26).Padding(0, 10).Radius(6).Center().Shrink(0).
						Background(ch.accent).Label(tx.RemoteDesktopQuickInputAdd()).
						Disabled(strings.TrimSpace(st.softKB.quickInputText) == "")
					addBtn.Children(func() {
						ui.Text(c, tx.RemoteDesktopQuickInputAdd()).FontSize(11).FontWeight(600).TextColor(ui.Hex("#FFFFFF")).SingleLine()
					})
					addBtn.OnClick(func() {
						if strings.TrimSpace(st.softKB.quickInputText) != "" {
							a.addRDQuickInput(st.softKB.quickInputLabel, st.softKB.quickInputText)
							st.softKB.quickInputLabel = ""
							st.softKB.quickInputText = ""
							a.invalidateAllWindows()
						}
					})
				})
			})

			ui.Box(c).FillWidth().Height(0.5).Background(ch.pillBorder)

			// UU-aligned Security section: Auto-Unlock, Auto-Lock on disconnect, Keep Awake.
			if st.status.RemoteDesktopControl {
				rhText := func(key string) string {
					return locales.Catalog.Format(a.effectiveLocale(c), "remoteHost"+key, nil)
				}
				ui.Column(c).FillWidth().Gap(5).Children(func() {
					ui.Text(c, rhText("SecuritySection")).FontSize(10.5).FontWeight(600).TextColor(ch.fgMuted)
					// 1. Auto-Unlock button (Enable -> password modal; when ON -> Password / Disable).
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, rhText("AutoUnlock")).Grow(1).FontSize(11.5).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
						if !st.status.AutoUnlockEnabled {
							a.rdPopActionBtn(c, "rd-sec-autounlock-enable", ch, rhText("AutoUnlockEnable"), st.unlockUI.unlockBusy, func() {
								st.menusA.cmdMenuOpen = false
								a.remoteDesktopOpenUnlockModal("configure")
							})
						} else {
							a.rdPopActionBtn(c, "rd-sec-autounlock-pw", ch, rhText("UnlockPasswordEdit"), st.unlockUI.unlockBusy, func() {
								st.menusA.cmdMenuOpen = false
								a.remoteDesktopOpenUnlockModal("configure")
							})
							a.rdPopActionBtn(c, "rd-sec-autounlock-off", ch, rhText("AutoUnlockDisable"), st.unlockUI.unlockBusy, func() {
								off := false
								a.remoteDesktopToggleHostSecurity(kongd.RemoteHostUnlockConfig{AutoUnlockEnabled: &off})
							})
						}
					})
					// 2. Auto-Lock after disconnect toggle.
					autoLock := st.status.AutoLockOnDisconnect
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, rhText("AutoLockOnDisconnect")).Grow(1).FontSize(11.5).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
						settingsSwitchKeyed(c.Key("rd-sec-autolock"), &autoLock).
							Disabled(st.unlockUI.unlockBusy).
							OnChange(func() {
								v := autoLock
								a.remoteDesktopToggleHostSecurity(kongd.RemoteHostUnlockConfig{AutoLockOnDisconnect: &v})
							})
					})
					// 3. Keep Mac awake toggle.
					keepAwake := st.status.KeepAwake
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
						ui.Text(c, rhText("KeepAwake")).Grow(1).FontSize(11.5).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
						settingsSwitchKeyed(c.Key("rd-sec-keepawake"), &keepAwake).
							Disabled(st.unlockUI.unlockBusy).
							OnChange(func() {
								v := keepAwake
								a.remoteDesktopToggleHostSecurity(kongd.RemoteHostUnlockConfig{KeepAwake: &v})
							})
					})
				})
				ui.Box(c).FillWidth().Height(0.5).Background(ch.pillBorder)
			}

			// Clipboard push/pull + snapshot.
			ui.Row(c).FillWidth().Gap(6).Children(func() {
				a.rdPopActionBtn(c, "remote-desktop-sync-clipboard", ch, tx.RemoteDesktopSyncClipboard(), !controlling, func() {
					st.menusA.cmdMenuOpen = false
					a.remoteDesktopSyncClipboardToHost()
				})
				a.rdPopActionBtn(c, "remote-desktop-pull-clipboard", ch, tx.RemoteDesktopPullClipboard(), st.stream == nil, func() {
					st.menusA.cmdMenuOpen = false
					a.remoteDesktopPullClipboardFromHost()
				})
			})
			ui.Row(c).FillWidth().Gap(6).Children(func() {
				a.rdPopActionBtn(c, "remote-desktop-snapshot", ch, tx.RemoteDesktopSnapshot(), st.busy, func() {
					st.menusA.cmdMenuOpen = false
					a.startRemoteDesktopTarget(st.target, true)
				})
				a.rdPopActionBtn(c, "rd-cmd-scale", ch, tx.RemoteDesktopScaleToggle(), false, func() {
					st.menusA.cmdMenuOpen = false
					a.remoteDesktopToggleScale()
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

func (a *app) rdPopActionBtn(c *ui.Context, key string, ch rdChromePalette, label string, disabled bool, onClick func()) {
	btn := ui.ButtonBase(c.Key(key)).Grow(1).Height(28).Padding(0, 8).Radius(7).Center().
		Background(ch.pillBg).Border(0.5, ch.pillBorder).Label(label).Disabled(disabled)
	fg := ch.fgPrimary
	if disabled {
		fg = ch.fgFaint
	} else if btn.Hovered() {
		btn.Background(ch.pillHover)
	}
	btn.Children(func() {
		ui.Text(c, label).FontSize(11.5).FontWeight(500).TextColor(fg).SingleLine().Ellipsis("…")
	})
	btn.OnClick(onClick)
}

func (a *app) renderDesktopMainStage(c *ui.Context, p uiPalette, ch rdChromePalette, tx locales.Messages, closePanel func()) {
	st := a.remoteDesktopState()
	switch st.phase {
	case remoteDesktopConnecting:
		a.renderRDConnectingStage(c, p, ch, tx, closePanel)
	case remoteDesktopUnsupported:
		a.renderRDNoticeStage(c, ch, tx, tx.RemoteDesktopUnsupported(), "", nil, closePanel)
	case remoteDesktopNeedsEncryption:
		a.renderRDNoticeStage(c, ch, tx, tx.RemoteDesktopNeedsEncryptionTitle(), tx.RemoteDesktopNeedsEncryptionDetail(), nil, closePanel)
	case remoteDesktopPermissionNeeded:
		a.renderRDNoticeStage(c, ch, tx, tx.RemoteDesktopPermissionTitle(), tx.RemoteDesktopPermissionDetail(), a.remoteDesktopRetryConnect, closePanel)
	case remoteDesktopNeedsRestart:
		a.renderRDNoticeStage(c, ch, tx, tx.RemoteDesktopPermissionTitle(), tx.RemoteDesktopNeedsRestart(), a.remoteDesktopRetryConnect, closePanel)
	case remoteDesktopRemoteDisabled:
		a.renderRDNoticeStage(c, ch, tx, tx.RemoteDesktopRemoteDisabledTitle(), tx.RemoteDesktopRemoteDisabledDetail(), a.remoteDesktopRetryConnect, closePanel)
	case remoteDesktopNeedsPairing:
		a.renderRDPairingStage(c, ch, tx, closePanel)
	case remoteDesktopError:
		a.renderRDNoticeStage(c, ch, tx, tx.RemoteDesktopTitle(), st.detail, a.remoteDesktopRetryConnect, closePanel)
	default:
		a.renderRDVideoCanvas(c, p, ch, tx, false)
	}
}

func (a *app) renderRDConnectingStage(c *ui.Context, p uiPalette, ch rdChromePalette, tx locales.Messages, closePanel func()) {
	st := a.remoteDesktopState()
	stageMsg := tx.RemoteDesktopStageConnecting()
	if st.client != nil {
		stageMsg = tx.RemoteDesktopStageStarting()
	}
	ui.Box(c.Key("rd-connecting-stage")).Grow(1).FillWidth().Center().Padding(24).Children(func() {
		ui.Column(c).MaxWidth(360).FillWidth().Padding(24, 24).Gap(14).Radius(16).
			Background(ch.popBg).Border(1, ch.popBorder).AlignItems(ui.Center).
			Shadow(0, 20, 48, 0, ui.RGBA(0, 0, 0, 0.45)).Children(func() {
			darkP := uiColors(true)
			renderPixelOrbitSpinner(c, 26, true, darkP, a.agentMotionDisabled(c))
			ui.Column(c).Gap(4).AlignItems(ui.Center).Children(func() {
				title := st.label
				if title == "" {
					title = tx.RemoteDesktopTitle()
				}
				ui.Text(c, title).FontSize(15).FontWeight(600).TextColor(ch.fgPrimary).SingleLine()
				ui.Text(c, stageMsg).FontSize(12.5).TextColor(ch.fgMuted).TextAlign(ui.Center)
			})
			ui.ButtonBase(c.Key("rd-connecting-cancel")).Height(32).Padding(0, 16).Radius(8).Center().
				Background(ch.pillBg).Border(0.5, ch.pillBorder).Label(tx.ServerCancel()).
				OnClick(closePanel).Children(func() {
				ui.Text(c, tx.ServerCancel()).FontSize(12).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
			})
		})
	})
}

func (a *app) renderRDNoticeStage(c *ui.Context, ch rdChromePalette, tx locales.Messages, title, detail string, retry, closePanel func()) {
	ui.Box(c.Key("remote-desktop-notice")).Grow(1).FillWidth().Center().Padding(24).Children(func() {
		ui.Column(c).MaxWidth(420).FillWidth().Padding(22, 24).Gap(12).Radius(16).
			Background(ch.popBg).Border(1, ch.popBorder).AlignItems(ui.Start).
			Shadow(0, 20, 48, 0, ui.RGBA(0, 0, 0, 0.45)).Selectable().Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				wsRemoteDesktopIcon.standardView(c, ch.accent).Shrink(0)
				ui.Text(c, title).FontSize(14.5).FontWeight(600).TextColor(ch.fgPrimary)
			})
			if detail != "" {
				ui.Text(c, detail).FontSize(12.5).LineHeight(1.5).TextColor(ch.fgMuted)
			}
			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Margin(4, 0, 0, 0).Children(func() {
				if closePanel != nil {
					btn := ui.ButtonBase(c.Key("rd-notice-close")).Height(32).Padding(0, 14).Radius(8).Center().
						Background(ch.pillBg).Border(0.5, ch.pillBorder).Label(tx.RemoteDesktopClose())
					btn.Children(func() {
						ui.Text(c, tx.RemoteDesktopClose()).FontSize(12).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
					})
					btn.OnClick(closePanel)
				}
				if retry != nil {
					btn := ui.ButtonBase(c.Key("remote-desktop-retry")).Height(32).Padding(0, 16).Radius(8).Center().
						Background(ch.accent).Label(tx.RemoteDesktopRetry())
					btn.Children(func() {
						ui.Text(c, tx.RemoteDesktopRetry()).FontSize(12).FontWeight(600).TextColor(ui.Hex("#FFFFFF")).SingleLine()
					})
					btn.OnClick(retry)
				}
			})
		})
	})
}

func (a *app) renderRDVideoCanvas(c *ui.Context, p uiPalette, ch rdChromePalette, tx locales.Messages, showVirtualCursor bool) {
	st := a.remoteDesktopState()
	a.syncRemoteDesktopNativeInteraction()
	controlling := st.phase == remoteDesktopStreaming && st.leaseID != "" && st.target.Kind == "display"
	surface := ui.Box(c.Key("remote-desktop-surface")).
		Bind(&st.cursorClip.canvasHandle).
		Grow(1).FillWidth().MinHeight(120).
		Background(ui.Hex("#000000")).Clip()
	if st.surface == nil && controlling && st.cursorClip.localIME {
		surface.HandleTextInput(a.ensureRemoteDesktopIMEClient(st))
	} else {
		surface.HandleTextInput(nil)
	}
	surface.Cursor(remoteDesktopUICursor(st.cursorClip.cursorShape)).
		Focusable().Label(tx.RemoteDesktopSurfaceLabel())
	if st.cursorClip.canvasPendingFocus && st.phase == remoteDesktopStreaming && !st.softKB.keyboardOpen {
		st.cursorClip.canvasPendingFocus = false
		st.cursorClip.canvasHandle.Focus(c)
		if st.svc != nil && st.codec.IsVideo() {
			_ = st.svc.Focus()
		}
	}
	surface.HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind == ui.InputPointerDown {
			if a.isEmbeddedRemoteDesktop() {
				a.focusEmbeddedRemoteDesktop()
			}
			if st.menusA.infoMenuOpen || st.menusA.targetMenuOpen || st.menusA.clipMenuOpen || st.menusA.cmdMenuOpen {
				st.closeMenus()
				a.invalidateAllWindows()
			}
			// Tapping the picture while the mobile overlay toolbar is open
			// dismisses it immediately and returns focus to the remote Mac.
			if showVirtualCursor && st.menusA.mobileToolbarExpanded {
				st.menusA.mobileToolbarExpanded = false
				a.invalidateAllWindows()
			}
			if !st.softKB.keyboardOpen {
				st.cursorClip.canvasHandle.Focus(c)
			}
			// Automatically re-acquire control when clicking the display after an
			// idle lease timeout, unless the user explicitly chose View-Only.
			if st.leaseID == "" && !st.decoder.userViewOnly && st.target.Kind == "display" &&
				st.status.RemoteDesktopControl && st.status.AccessibilityReady && !st.busy && st.sessionID != "" {
				a.remoteDesktopAcquireControl()
			}
		}
		return a.remoteDesktopInput(ev, st.cursorClip.canvasHandle.Bounds(c))
	})
	surface.Children(func() {
		bounds := st.cursorClip.canvasHandle.Bounds(c)
		if bounds.W > 0 && bounds.H > 0 {
			st.viewportHUD.lastCanvasW, st.viewportHUD.lastCanvasH = bounds.W, bounds.H
		}
		dropOver := false
		if st.surface == nil && controlling {
			if files := surface.DroppedFiles(); len(files) > 0 {
				a.remoteDesktopUploadDroppedFiles(files)
			}
			dropOpts := transfer.DropOptions{
				Formats:    []transfer.Format{transfer.URIList, transfer.FileList},
				Operations: transfer.Copy,
			}
			if drop, ok := ui.DropData(surface, dropOpts); ok {
				if paths := remoteDesktopTransferPaths(drop.Data); len(paths) > 0 {
					a.remoteDesktopUploadDroppedFiles(paths)
				}
			}
			_, dataOver := ui.DataDragOver(surface, dropOpts)
			dropOver = surface.FileDragOver() || dataOver
		}
		switch {
		case st.surface != nil && st.codec.IsVideo():
			// Embed the native open-screen-sharing RemoteSurface directly so AppKit
			// (macOS) and UIKit (iOS) receive raw pointer, scroll, magnify, touch,
			// pointer-lock, and hardware keyboard events natively, while MyGo
			// overlays rendered below sit in Covers above it.
			ui.NativeView(c, st.surface).Fill()
			if st.stream != nil && !st.decoder.hasDecodedFrame && !st.switching {
				ui.Box(c.Key("rd-awaiting-frame-overlay")).Absolute().Fill().IgnoreInput(true).Center().Children(func() {
					ui.Column(c).Gap(10).AlignItems(ui.Center).Children(func() {
						renderPixelOrbitSpinner(c, 22, true, uiColors(true), a.agentMotionDisabled(c))
						ui.Text(c, tx.RemoteDesktopStageStarting()).FontSize(12).TextColor(ch.fgMuted)
					})
				})
			}
		case st.surface == nil && st.svc != nil && st.codec.IsVideo():
			if st.decoder.videoBitmap != nil {
				img := ui.Image(c, st.decoder.videoBitmap).Fill().Fit(ui.Contain)
				if zoom := max(1.0, st.zoom); zoom > 1.001 && bounds.W > 0 && bounds.H > 0 {
					txPan := float32(st.softKB.panX * float64(bounds.W))
					tyPan := float32(st.softKB.panY * float64(bounds.H))
					img.TransformOrigin(0.5, 0.5).Scale(float32(zoom), float32(zoom)).Translate(txPan, tyPan)
				}
			}
			if st.stream != nil && !st.decoder.hasDecodedFrame && !st.switching {
				ui.Box(c.Key("rd-awaiting-frame-overlay")).Absolute().Fill().IgnoreInput(true).Center().Children(func() {
					ui.Column(c).Gap(10).AlignItems(ui.Center).Children(func() {
						renderPixelOrbitSpinner(c, 22, true, uiColors(true), a.agentMotionDisabled(c))
						ui.Text(c, tx.RemoteDesktopStageStarting()).FontSize(12).TextColor(ch.fgMuted)
					})
				})
			}
		case st.decoder.jpeg != nil:
			ui.Image(c, st.decoder.jpeg).Fill().Fit(ui.Contain)
		default:
			ui.Box(c).Fill().Center().Children(func() {
				if st.phase == remoteDesktopReady && !st.busy && st.targetValid() {
					btn := ui.ButtonBase(c.Key("remote-desktop-resume")).Height(38).Padding(0, 18).Radius(19).Center().
						Background(ch.accent).Label(tx.RemoteDesktopRetry())
					btn.Children(func() {
						ui.Text(c, tx.RemoteDesktopRetry()).FontSize(13).FontWeight(600).TextColor(ui.Hex("#FFFFFF")).SingleLine()
					})
					btn.OnClick(func() { a.startRemoteDesktopTarget(st.target, false) })
					return
				}
				ui.Column(c).Gap(10).AlignItems(ui.Center).Children(func() {
					renderPixelOrbitSpinner(c, 22, true, uiColors(true), a.agentMotionDisabled(c))
					ui.Text(c, tx.RemoteDesktopStageStarting()).FontSize(12).TextColor(ch.fgMuted)
				})
			})
		}

		// Dimmed transition overlay while switching display or quality
		// so the previous frame stays subtly visible instead of flashing black.
		if st.switching {
			ui.Box(c.Key("rd-switching-overlay")).Absolute().Fill().
				Background(ui.RGBA(0, 0, 0, 0.55)).Center().Children(func() {
				ui.Row(c).Padding(10, 16).Gap(10).Radius(14).AlignItems(ui.Center).
					Background(ui.RGBA(17, 19, 27, 0.88)).Border(0.5, ch.pillBorder).Children(func() {
					renderPixelOrbitSpinner(c, 16, true, uiColors(true), a.agentMotionDisabled(c))
					ui.Text(c, tx.RemoteDesktopSwitching()).FontSize(12).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
				})
			})
		}

		// Note: In mobile App Mode, App Library and docked bottom Home Bar are
		// rendered cleanly at the mobile stage level (non-overlapping with video).

		// High-contrast virtual cursor reticle fallback ONLY for JPEG/headless
		// mode. Native video renders a crisp macOS vector cursor at 120Hz via
		// CursorOverlayLayer + PointerLoupeView directly in CoreAnimation.
		if showVirtualCursor && st.surface == nil && st.cursorClip.trackpadMode && st.leaseID != "" && st.target.Kind == "display" {
			fw, fh := st.decoder.frameW, st.decoder.frameH
			if fw <= 0 || fh <= 0 {
				fw, fh = 1920, 1080
			}
			if cx, cy, ok := remoteDesktopPointToView(st.cursorClip.cursorNX, st.cursorClip.cursorNY, bounds, fw, fh, max(1, st.zoom), st.softKB.panX, st.softKB.panY); ok {
				// Subtle tap ripple ring on click (200ms, zero idle timers).
				if !st.leaseInput.lastClickAt.IsZero() {
					age := time.Since(st.leaseInput.lastClickAt)
					if age < 200*time.Millisecond && !a.agentMotionDisabled(c) {
						tFrac := float32(age.Seconds() / 0.2)
						ringR := 10 + tFrac*14
						ui.Box(c.Key("rd-cursor-ripple")).Absolute().IgnoreInput(true).
							Left(cx-ringR).Top(cy-ringR).Size(ringR*2, ringR*2).Radius(ringR).
							Border(1.5, ch.accent.Alpha(1-tFrac))
						c.AnimationFrame()
					}
				}
				// Crisp obsidian-center + white-ring pointer indicator.
				ui.Box(c.Key("rd-virtual-cursor")).Absolute().IgnoreInput(true).
					Left(cx-7).Top(cy-7).Size(14, 14).Radius(7).
					Background(ui.RGBA(17, 19, 27, 0.85)).Border(2, ui.Hex("#FFFFFF")).
					Shadow(0, 2, 6, 0, ui.RGBA(0, 0, 0, 0.7)).Center().Children(func() {
					ui.Box(c).Size(4, 4).Radius(2).Background(ch.accent)
				})
			}
		}

		// Tactile long-press circular progress ring (fallback for JPEG/headless
		// mode; native iOS video renders PressIndicatorView directly in UIKit).
		if showVirtualCursor && st.surface == nil && st.leaseInput.pressActive && st.leaseInput.pressTouch && !st.leaseInput.pressDragged && !st.leaseInput.trackpadDrag && !st.leaseInput.pressAt.IsZero() {
			elapsed := time.Since(st.leaseInput.pressAt)
			const holdDelay = 150 * time.Millisecond
			if elapsed >= holdDelay {
				prog := float32((elapsed - holdDelay).Seconds() / (remoteDesktopLongPress - holdDelay).Seconds())
				if prog > 1 {
					prog = 1
				}
				ix, iy := st.leaseInput.pressX, st.leaseInput.pressY
				if st.cursorClip.trackpadMode {
					fw, fh := st.decoder.frameW, st.decoder.frameH
					if fw <= 0 || fh <= 0 {
						fw, fh = 1920, 1080
					}
					if cx, cy, ok := remoteDesktopPointToView(st.cursorClip.cursorNX, st.cursorClip.cursorNY, bounds, fw, fh, max(1, st.zoom), st.softKB.panX, st.softKB.panY); ok {
						ix, iy = cx, cy
					}
				}
				outerR := float32(22)
				innerD := 10 + prog*(outerR*2-10)
				ringAlpha := float32(0.35) + prog*0.65
				fillAlpha := float32(0.06) + prog*0.22
				ui.Box(c.Key("rd-press-indicator")).Absolute().IgnoreInput(true).
					Left(ix-outerR).Top(iy-outerR).Size(outerR*2, outerR*2).Radius(outerR).
					Background(ui.RGBA(0, 0, 0, 0.28)).Border(2.5, ui.RGBA(255, 255, 255, ringAlpha)).
					Shadow(0, 2, 8, 0, ui.RGBA(0, 0, 0, 0.45)).Center().Children(func() {
					ui.Box(c).Size(innerD, innerD).Radius(innerD / 2).Background(ui.RGBA(255, 255, 255, fillAlpha))
				})
				if prog < 1 && !a.agentMotionDisabled(c) {
					c.AnimationFrame()
				}
			} else if !a.agentMotionDisabled(c) {
				c.AnimationFrame()
			}
		}

		// In mobile Portrait Trackpad mode, gently etch the empty lower letterbox
		// region as a dedicated MacBook Trackpad zone so the user's thumb never
		// blocks the remote Mac screen.
		if showVirtualCursor && st.cursorClip.trackpadMode && st.leaseID != "" && st.target.Kind == "display" && !st.softKB.keyboardOpen && st.zoom <= 1.01 {
			fw, fh := st.decoder.frameW, st.decoder.frameH
			if fw <= 0 || fh <= 0 {
				fw, fh = 1920, 1080
			}
			_, ly, _, lh := remoteDesktopLetterbox(bounds.W, bounds.H, fw, fh)
			emptyBottom := bounds.H - (ly + lh)
			if bounds.H > bounds.W && emptyBottom >= 170 {
				padTop := ly + lh + 14
				padH := emptyBottom - 86
				if padH >= 96 {
					ui.Box(c.Key("rd-portrait-trackpad-zone")).Absolute().IgnoreInput(true).
						Left(16).Right(16).Top(padTop).Height(padH).Radius(18).
						Background(ui.RGBA(255, 255, 255, 0.025)).Border(0.5, ui.RGBA(255, 255, 255, 0.08)).
						Center().Padding(12).Children(func() {
						ui.Column(c).Gap(6).AlignItems(ui.Center).Children(func() {
							rdCursorIcon.standardView(c, ui.RGBA(243, 245, 250, 0.24))
							ui.Text(c, tx.RemoteDesktopTrackpadGuide()).FontSize(11).TextColor(ui.RGBA(243, 245, 250, 0.34)).TextAlign(ui.Center)
						})
					})
				}
			}
		}

		// Native Drag-and-Drop "Send to remote Desktop" visual overlay.
		if st.cursorClip.dropHover || dropOver {
			ui.Box(c.Key("rd-drop-overlay")).Absolute().Fill().IgnoreInput(true).
				Padding(12).Background(ui.RGBA(12, 16, 28, 0.56)).Center().Children(func() {
				ui.Box(c).Fill().Radius(14).Border(2, ch.accent).Center().Children(func() {
					ui.Row(c).Padding(12, 20).Gap(10).Radius(16).AlignItems(ui.Center).
						Background(ui.RGBA(17, 19, 27, 0.92)).Border(1, ch.accent.Alpha(0.65)).
						Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, 0.6)).Children(func() {
						rdDropFileIcon.standardView(c, ch.accent).Shrink(0)
						ui.Text(c, tx.RemoteDesktopDropOverlay()).FontSize(13.5).FontWeight(600).TextColor(ch.fgPrimary).SingleLine()
					})
				})
			})
		}

		// Toggleable monospace Performance / Debug HUD (open-screen-sharing style).
		if st.unlockUI.showDebugHUD && st.phase == remoteDesktopStreaming {
			a.renderRDDebugHUD(c, ch, tx, showVirtualCursor)
		}

		// Pointer Lock 3-second floating release hint (open-screen-sharing style).
		if st.viewportHUD.pointerLocked && time.Now().Before(st.viewportHUD.pointerLockHintUntil) {
			ui.Row(c.Key("rd-pointer-lock-hint")).Absolute().IgnoreInput(true).Top(14).Left(16).Right(16).Justify(ui.Center).Children(func() {
				ui.Box(c).Padding(7, 14).Radius(16).
					Background(ui.RGBA(17, 19, 27, 0.90)).Border(0.5, ch.pillBorder).
					Shadow(0, 8, 22, 0, ui.RGBA(0, 0, 0, 0.5)).Children(func() {
					ui.Text(c, platformCmdKeyText(tx.RemoteDesktopPointerLockHint(), tx.RemoteDesktopPointerLockHintCtrlAlt())).FontSize(12).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
				})
			})
		}

		// Ephemeral non-blocking HUD toast (e.g. clipboard synced).
		if st.softKB.toastText != "" && time.Now().Before(st.softKB.toastUntil) {
			ui.Row(c.Key("rd-hud-toast-row")).Absolute().IgnoreInput(true).Bottom(18).Left(16).Right(16).Justify(ui.Center).Children(func() {
				ui.Box(c).Padding(7, 14).Radius(16).
					Background(ui.RGBA(17, 19, 27, 0.90)).Border(0.5, ch.pillBorder).
					Shadow(0, 8, 22, 0, ui.RGBA(0, 0, 0, 0.5)).Children(func() {
					ui.Text(c, st.softKB.toastText).FontSize(12).FontWeight(500).TextColor(ch.fgPrimary).SingleLine()
				})
			})
		}

		// Subtle dismissible transient status banner (e.g. window read-only, accessibility needed, or lease conflict).
		if st.detail != "" {
			ui.Row(c.Key("rd-detail-banner")).Absolute().Bottom(14).Left(14).MaxWidth(520).
				Padding(6, 8, 6, 12).Gap(8).Radius(10).AlignItems(ui.Center).
				Background(ui.RGBA(17, 19, 27, 0.90)).Border(0.5, ch.pillBorder).
				Shadow(0, 8, 22, 0, ui.RGBA(0, 0, 0, 0.5)).Children(func() {
				ui.Text(c, a.remoteDesktopDetailText(tx)).FontSize(12).TextColor(ch.fgPrimary).SingleLine().Ellipsis("…")
				dis := ui.ButtonBase(c.Key("rd-detail-dismiss")).Size(20, 20).Radius(10).Center().Shrink(0).
					Label(tx.RemoteDesktopClose())
				if dis.Hovered() {
					dis.Background(ch.pillHover)
				}
				dis.Children(func() { closeIcon.standardView(c, ch.fgMuted) })
				dis.OnClick(func() {
					st.detail = ""
					a.invalidateAllWindows()
				})
			})
		}
	})
}

func formatRDBitrate(bps float64) string {
	if bps <= 0 {
		return "—"
	}
	if bps >= 1_000_000 {
		return fmt.Sprintf("%.1f Mbps", bps/1_000_000)
	}
	return fmt.Sprintf("%.0f kbps", bps/1_000)
}

func (a *app) renderRDDebugHUD(c *ui.Context, ch rdChromePalette, tx locales.Messages, mobile bool) {
	st := a.remoteDesktopState()
	topOff := float32(10)
	if mobile {
		topOff = 60
	}
	route := a.remoteDesktopRouteSummary(tx)
	routeCol := ch.fgPrimary
	if st.decoder.transportName == "iroh_rtp" {
		if st.decoder.irohPathKind == "relay" || (st.viewportHUD.hasRTT && st.viewportHUD.rttUs >= 120_000) {
			routeCol = ch.amber
		} else {
			routeCol = ch.emerald
		}
	}
	codec := strings.ToUpper(string(st.codec))
	if codec == "" {
		codec = "—"
	}
	if st.avDisplay.hdrEnabled && st.codec == kongd.RemoteHostCodecHEVC {
		codec += " HDR"
	} else if st.avDisplay.chroma444Enabled && st.codec == kongd.RemoteHostCodecHEVC {
		codec += " 4:4:4"
	}
	res := "—"
	if st.decoder.frameW > 0 && st.decoder.frameH > 0 {
		res = fmt.Sprintf("%dx%d", st.decoder.frameW, st.decoder.frameH)
	}
	fps := int(st.viewportHUD.shownFPS + 0.5)
	if fps <= 0 {
		fps = st.decoder.measuredFPS
	}
	if fps <= 0 {
		fps = st.decoder.streamFPS
	}
	fpsText := "—"
	fpsCol := ch.fgPrimary
	if fps > 0 {
		fpsText = fmt.Sprintf("%d fps", fps)
		if fps < 20 {
			fpsCol = ch.amber
		}
	}
	rttText := "—"
	rttCol := ch.fgPrimary
	if st.viewportHUD.hasRTT {
		rttMsFloat := float64(st.viewportHUD.rttUs) / 1000.0
		if rttMsFloat < 0.1 {
			rttText = "< 0.1 ms"
		} else if rttMsFloat < 10.0 {
			rttText = fmt.Sprintf("%.1f ms", rttMsFloat)
		} else {
			rttText = fmt.Sprintf("%d ms", (st.viewportHUD.rttUs+500)/1000)
		}
		if rttMsFloat >= 100 {
			rttCol = ch.danger
		} else if rttMsFloat >= 45 {
			rttCol = ch.amber
		}
	} else if st.viewportHUD.rttMs > 0 {
		rttText = fmt.Sprintf("%d ms", st.viewportHUD.rttMs)
		if st.viewportHUD.rttMs >= 100 {
			rttCol = ch.danger
		} else if st.viewportHUD.rttMs >= 45 {
			rttCol = ch.amber
		}
	}
	decodeText := "—"
	if st.viewportHUD.decodeMs > 0 {
		decodeText = fmt.Sprintf("%.1f ms", st.viewportHUD.decodeMs)
	}
	bitrateText := formatRDBitrate(st.viewportHUD.bitrateBps)
	scaleLbl := tx.RemoteDesktopFitWindow()
	if st.zoom > 1.01 {
		pct := strconv.Itoa(int(st.zoom*100 + 0.5))
		if st.viewportHUD.scaleActual {
			scaleLbl = "1:1 · " + pct + "%"
		} else {
			scaleLbl = pct + "%"
		}
	}
	inputLbl := tx.RemoteDesktopWatching()
	inputCol := ch.info
	if st.leaseID != "" {
		inputLbl = tx.RemoteDesktopControlling()
		inputCol = ch.emerald
	}

	ui.Column(c.Key("rd-debug-hud")).Absolute().Top(topOff).Right(10).Width(232).
		Padding(8, 10).Gap(3).Radius(10).
		Background(ui.RGBA(0, 0, 0, 0.84)).Border(0.5, ui.RGBA(255, 255, 255, 0.14)).
		Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, 0.52)).Children(func() {
		pair := func(left string, leftCol ui.Color, right string, rightCol ui.Color) {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, left).Grow(1).FontSize(11).FontFeatures("tnum").TextColor(leftCol).SingleLine().Ellipsis("…")
				ui.Text(c, right).FontSize(11).FontWeight(500).FontFeatures("tnum").TextColor(rightCol).SingleLine()
			})
		}
		pair(route, routeCol, codec, ch.fgPrimary)
		pair(res, ch.fgMuted, fpsText, fpsCol)
		ui.Box(c).FillWidth().Height(0.5).Margin(2, 0).Background(ui.RGBA(255, 255, 255, 0.12))
		pair(tx.RemoteDesktopDebugRTT(), ch.fgMuted, rttText, rttCol)
		pair(tx.RemoteDesktopDebugDecode(), ch.fgMuted, decodeText, ch.fgPrimary)
		pair(tx.RemoteDesktopDebugBitrate(), ch.fgMuted, bitrateText, ch.fgPrimary)
		pair(tx.RemoteDesktopDebugScale(), ch.fgMuted, scaleLbl, ch.fgPrimary)
		pair(tx.RemoteDesktopDebugInput(), ch.fgMuted, inputLbl, inputCol)
		if st.viewportHUD.frameDecoded > 0 || st.viewportHUD.frameDrops > 0 || st.viewportHUD.stutters > 0 {
			dropCol := ch.fgPrimary
			if st.viewportHUD.frameDrops > 0 {
				dropCol = ch.amber
			}
			stutterCol := ch.fgPrimary
			if st.viewportHUD.stutters > 0 {
				stutterCol = ch.danger
			}
			pair(tx.RemoteDesktopDebugFrames(), ch.fgMuted, strconv.FormatInt(st.viewportHUD.frameDecoded, 10), ch.fgPrimary)
			pair(tx.RemoteDesktopDebugDropped(), ch.fgMuted, strconv.FormatInt(st.viewportHUD.frameDrops, 10), dropCol)
			pair(tx.RemoteDesktopDebugStutters(), ch.fgMuted, strconv.FormatInt(st.viewportHUD.stutters, 10), stutterCol)
		}
		// 40-bar StutterTimeline chart (open-screen-sharing style: blue < 50ms, red >= 50ms, 50ms threshold line).
		if len(st.viewportHUD.stutterTimeline) > 0 {
			ui.Box(c).FillWidth().Height(0.5).Margin(3, 0, 2, 0).Background(ui.RGBA(255, 255, 255, 0.12))
			const chartH = float32(32)
			ui.Box(c.Key("rd-stutter-chart")).FillWidth().Height(chartH).Clip().Children(func() {
				// 50ms stutter threshold hairline at 25% height (50/200ms).
				ui.Box(c).Absolute().Left(0).Right(0).Bottom(chartH * 0.25).Height(0.5).
					Background(ui.RGBA(248, 113, 113, 0.35))
				ui.Row(c).Fill().Gap(1.5).AlignItems(ui.End).Children(func() {
					n := len(st.viewportHUD.stutterTimeline)
					start := 0
					if n > 40 {
						start = n - 40
					}
					for i := start; i < n; i++ {
						ms := st.viewportHUD.stutterTimeline[i]
						frac := float32(ms / 200.0)
						if frac < 0.08 {
							frac = 0.08
						}
						if frac > 1.0 {
							frac = 1.0
						}
						col := ch.info.Alpha(0.85)
						if ms >= 50.0 {
							col = ch.danger
						}
						ui.Box(c).Grow(1).Height(chartH * frac).Radius(1).Background(col)
					}
				})
			})
		}
	})
}

func (a *app) remoteDesktopDetailText(tx locales.Messages) string {
	st := a.remoteDesktopState()
	switch st.detail {
	case "control_lease_conflict":
		return tx.RemoteDesktopLeaseConflict()
	case "accessibility_required":
		return tx.RemoteDesktopAccessibilityNeeded()
	case "needs_restart":
		return tx.RemoteDesktopNeedsRestart()
	case "window":
		return tx.RemoteDesktopReadOnly()
	}
	return st.detail
}
