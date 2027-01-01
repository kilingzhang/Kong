package remotedesktop

import (
	"runtime"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// The menu of what to do on the computer: its shortcuts, the keys this keyboard
// lacks, the user's own texts, its security, and the clipboard.

func rdSmallHeading(ch rdChromePalette, words string) {
	ui.Text(words).Style(s.Padding(0, 4), s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(ch.fgFaint))
}

// rdPopKey is a small key in a menu.
func rdPopKey(key string, ch rdChromePalette, label string, onClick func()) ui.Element {
	return ui.ButtonBase().Key(key).Label(label).Style(s.Height(24), s.Padding(0, 8), s.Radius(6), s.Direction(s.Vertical), s.Gap(1), rdCenter(),
		s.Background(ch.pillBg), kit.Hovered(s.Background(ch.pillHover)), rdInk(kit.FontCaption, kit.WeightMedium, ch.fgPrimary)).
		OnClick(onClick)
}

func (r *Controller) renderDesktopCommandKeys(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState) {
	c, kb := ui.Current(), &st.softKB
	tap := func(key string) func() {
		return func() {
			st.menusA.cmdMenuOpen = false
			r.remoteDesktopSendKeyTap(key)
		}
	}
	ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(4)).Children(func() {
		for _, mod := range []struct{ id, key string }{{"cmd", "command"}, {"ctrl", "control"}, {"alt", "alt"}, {"shift", "shift"}} {
			label, on := r.remoteDesktopModifierLabel(st, tx, mod.id), live.Of(func() bool { return kb.modifiers[mod.id] })
			rdPopKey("remote-desktop-mod-"+mod.id, ch, label, func() { r.remoteDesktopTapModifier(mod.id, mod.key, c.Now()) }).AccessSelected(on).
				Style(kit.Holds(on, s.Background(ch.accent), s.TextColor(rdWhite))).Children(func() {
				rdLabel(label)
				live.Show(func() bool { return kb.modLocked[mod.id] }, func() { ui.Box().Style(rdSize(12, 1.5), s.Radius(1), s.Background(rdWhite)) })
			})
		}
		for _, k := range []struct{ id, key, label string }{{"esc", "escape", tx.RemoteDesktopKeyEsc()}, {"tab", "tab", tx.RemoteDesktopKeyTab()}} {
			rdPopKey("remote-desktop-tap-"+k.id, ch, k.label, tap(k.key)).Children(func() { rdLabel(k.label) })
		}
	})
	ui.Text(tx.RemoteDesktopFunctionKeys()).Style(s.Padding(2, 4, 0, 4), s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightStrong), s.TextColor(ch.fgFaint))
	ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(4)).Children(func() {
		for i := 1; i <= 12; i++ {
			name := strconv.Itoa(i)
			rdPopKey("rd-cmd-fn-F"+name, ch, "F"+name, tap("f"+name)).Style(rdSize(40, 22), s.Padding(0), s.Radius(5), s.FontFeatures("tnum")).Children(func() { rdLabel("F" + name) })
		}
	})
}

func (r *Controller) renderDesktopCommandQuickInputs(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, watching func() bool) {
	kb := &st.softKB
	empty := live.Of(func() bool { return strings.TrimSpace(kb.quickInputText) == "" })
	add := func() {
		if !empty() {
			r.host.AddQuickInput(kb.quickInputLabel, kb.quickInputText)
			kb.quickInputLabel, kb.quickInputText = "", ""
		}
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
		rdSmallHeading(ch, tx.RemoteDesktopQuickInput())
		live.Show(func() bool { return len(r.host.QuickInputs()) == 0 }, func() {
			ui.Text(tx.RemoteDesktopQuickInputEmpty()).Style(s.Padding(0, 4), s.FontSize(kit.FontCaption), s.TextColor(ch.fgFaint))
		})
		live.Each(r.host.QuickInputs, func(item QuickInput) string { return item.ID }, func(id string, item func() QuickInput) {
			label := live.Of(func() string { return kit.FirstNonEmptyString(item().Label, item().Text) })
			ui.Row().Style(s.Width(s.Fill), s.Gap(4), s.Align(s.Center)).Children(func() {
				ui.ButtonBase().Key("rd-qi-send-"+id).Label(label).Disabled(live.Of(watching)).Style(s.Grow(1), s.MinWidth(0), s.Height(26), s.Padding(0, 8), s.Radius(6),
					s.Align(s.Center), s.Justify(s.Start), s.Background(ch.pillBg), kit.Hovered(s.Background(ch.pillHover))).
					OnClick(func() {
						st.menusA.cmdMenuOpen = false
						r.remoteDesktopDispatchVirtualText(item().Text)
					}).Children(func() {
					ui.Text(label).Style(s.FontSize(kit.FontLabel), s.TextColor(ch.fgPrimary), s.SingleLine(true), s.Ellipsis("…"))
				})
				ui.ButtonBase().Key("rd-qi-del-"+id).Label(tx.RemoteDesktopClose()).Style(rdSize(24, 24), s.Radius(6), rdCenter(), s.NoShrink(true), kit.Hovered(s.Background(ch.dangerBg))).
					OnClick(func() { r.host.RemoveQuickInput(id) }).Children(func() { kit.CloseIcon.StandardView(ch.fgMuted) })
			})
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(4), s.Align(s.Center)).Children(func() {
			ui.TextInputBase(live.Field(func() *string { return &kb.quickInputText })).Placeholder(tx.RemoteDesktopQuickInputTextPlaceholder()).OnSubmit(add).
				Key("rd-qi-text").Style(s.Grow(1), s.MinWidth(0), s.Height(26), s.Padding(0, 8), s.Radius(6), s.Background(ch.pillBg), rdRim(ch.pillBorder),
				s.FontSize(kit.FontCaption), s.TextColor(ch.fgPrimary), s.PlaceholderColor(ch.fgFaint))
			ui.ButtonBase().Key("rd-qi-add").Label(tx.RemoteDesktopQuickInputAdd()).Disabled(empty).Style(s.Height(26), s.Padding(0, 10), s.Radius(6), rdCenter(), s.NoShrink(true),
				s.Background(ch.accent), rdInk(kit.FontCaption, kit.WeightStrong, rdWhite)).
				OnClick(add).Children(func() { rdLabel(tx.RemoteDesktopQuickInputAdd()) })
		})
	})
}

// rdSecuritySwitch is a setting of the computer itself.
type rdSecuritySwitch struct {
	key, label string
	on         func() bool
	set        func(on bool)
}

// securitySwitches are the settings of the computer that are on or off.
func (r *Controller) securitySwitches(st *remoteDesktopState) (autoLock, keepAwake rdSecuritySwitch) {
	autoLock = rdSecuritySwitch{
		key: "autolock", label: r.hostText("AutoLockOnDisconnect"), on: func() bool { return st.status.AutoLockOnDisconnect },
		set: func(on bool) {
			r.remoteDesktopToggleHostSecurity(kongproto.RemoteHostUnlockConfig{AutoLockOnDisconnect: &on})
		},
	}
	keepAwake = rdSecuritySwitch{
		key: "keepawake", label: r.hostText("KeepAwake"), on: func() bool { return st.status.KeepAwake },
		set: func(on bool) {
			r.remoteDesktopToggleHostSecurity(kongproto.RemoteHostUnlockConfig{KeepAwake: &on})
		},
	}
	return autoLock, keepAwake
}

func (r *Controller) renderDesktopCommandHostSecurity(ch rdChromePalette, st *remoteDesktopState) {
	busy := func() bool { return st.unlockUI.unlockBusy }
	password := func() {
		st.menusA.cmdMenuOpen = false
		r.remoteDesktopOpenUnlockModal("configure")
	}
	line := func(label string, control func()) {
		ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Center)).Children(func() {
			ui.Text(label).Style(s.Grow(1), s.FontSize(kit.FontLabel), s.TextColor(ch.fgPrimary), s.SingleLine(true), s.Ellipsis("…"))
			control()
		})
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
		ui.Text(r.hostText("SecuritySection")).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(ch.fgMuted))
		line(r.hostText("AutoUnlock"), func() {
			live.From(func() bool { return st.status.AutoUnlockEnabled }, func(on bool) {
				if !on {
					rdMenuBtn("rd-sec-autounlock-enable", ch, r.hostText("AutoUnlockEnable"), busy, password)
					return
				}
				rdMenuBtn("rd-sec-autounlock-pw", ch, r.hostText("UnlockPasswordEdit"), busy, password)
				rdMenuBtn("rd-sec-autounlock-off", ch, r.hostText("AutoUnlockDisable"), busy, func() {
					off := false
					r.remoteDesktopToggleHostSecurity(kongproto.RemoteHostUnlockConfig{AutoUnlockEnabled: &off})
				})
			})
		})
		autoLock, keepAwake := r.securitySwitches(st)
		for _, o := range []rdSecuritySwitch{autoLock, keepAwake} {
			line(o.label, func() {
				on := live.Copy(o.on)
				kit.SettingsSwitch(on).Key("rd-sec-" + o.key).Label(o.label).Disabled(live.Of(busy)).OnChange(func() { o.set(on.Peek()) })
			})
		}
	})
}

// rdCommand is a shortcut of the computer, sent by its name.
type rdCommand struct {
	id, label, badge, key string
	mods                  []string
}

func rdCommands(tx locales.Messages, windows bool) []rdCommand {
	if windows {
		return []rdCommand{{id: "lock", label: tx.RemoteDesktopCmdLockScreen(), badge: "Win+L"}}
	}
	return []rdCommand{
		{"spotlight", tx.RemoteDesktopCmdSpotlight(), "⌘Space", "space", []string{"cmd"}},
		{"switch-app", tx.RemoteDesktopCmdSwitchApp(), "⌘Tab", "tab", []string{"cmd"}},
		{"mission", tx.RemoteDesktopCmdMissionControl(), "⌃↑", "arrowup", []string{"ctrl"}},
		{"app-windows", tx.RemoteDesktopCmdAppWindows(), "⌃↓", "arrowdown", []string{"ctrl"}},
		{"show-desktop", tx.RemoteDesktopCmdShowDesktop(), "F11", "f11", nil},
		{id: "lock", label: tx.RemoteDesktopCmdLockScreen(), badge: "⌃⌘Q"},
		{"force-quit", tx.RemoteDesktopCmdForceQuit(), "⌘⌥Esc", "escape", []string{"cmd", "alt"}},
	}
}

func (r *Controller) renderDesktopCommandsPopover(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, anchor ui.Element) {
	watching := func() bool { return st.leaseID == "" || st.target.Kind != "display" }
	r.rdBarMenu(ch, anchor, rdBarMenu{key: "rd-cmd-sheet", title: tx.RemoteDesktopCommands(), open: &st.menusA.cmdMenuOpen, width: 284, pad: 10, gap: 7, scrolls: true}, func(bool) {
		rdSmallHeading(ch, tx.RemoteDesktopCommands())
		live.From(func() bool { return r.remoteDesktopHostPlatform(st) == "windows" }, func(windows bool) {
			for _, cmd := range rdCommands(tx, windows) {
				ui.ButtonBase().Key("rd-cmd-"+cmd.id).Label(cmd.label).Disabled(live.Of(watching)).Style(s.Width(s.Fill), s.Height(28), s.Padding(0, 8), s.Radius(7), s.Align(s.Center),
					s.FontSize(kit.FontLabel), s.TextColor(ch.fgPrimary), kit.Hovered(s.Background(ch.pillHover)), s.Disabled(s.TextColor(ch.fgFaint))).
					OnClick(func() {
						st.menusA.cmdMenuOpen = false
						if cmd.key == "" {
							r.remoteDesktopLockScreen()
							return
						}
						r.remoteDesktopSendKeyTap(cmd.key, cmd.mods...)
					}).Children(func() {
					ui.Text(cmd.label).Style(s.Grow(1), s.SingleLine(true))
					ui.Text(cmd.badge).Style(s.Padding(2, 6), s.Radius(5), s.Background(ch.pillBg), rdRim(ch.pillBorder), s.FontFeatures("tnum"),
						rdWords(kit.FontCaption, kit.WeightMedium, ch.fgMuted))
				})
			}
		})
		live.Show(func() bool { return !watching() }, func() {
			rdLine(ch)
			r.renderDesktopCommandKeys(ch, tx, st)
		})
		rdLine(ch)
		if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
			// The input method of this computer writes, and the finished text goes
			// to the other one.
			rdSwitch{
				key: "rd-cmd-local-ime", icon: &kit.RDIMEIcon, label: tx.RemoteDesktopLocalIME(), on: func() bool { return st.cursorClip.localIME },
				toggle: func() {
					st.cursorClip.localIME = !st.cursorClip.localIME
					r.syncRemoteDesktopNativeInteraction()
				},
			}.render(ch)
			rdLine(ch)
		}
		r.renderDesktopCommandQuickInputs(ch, tx, st, watching)
		rdLine(ch)
		live.Show(func() bool { return st.status.RemoteDesktopControl && !st.isAppleShare() }, func() {
			r.renderDesktopCommandHostSecurity(ch, st)
			rdLine(ch)
		})
		after := func(do func()) func() {
			return func() {
				st.menusA.cmdMenuOpen = false
				do()
			}
		}
		ui.Row().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			rdMenuBtn("remote-desktop-sync-clipboard", ch, tx.RemoteDesktopSyncClipboard(), watching, after(r.remoteDesktopSyncClipboardToHost))
			rdMenuBtn("remote-desktop-pull-clipboard", ch, tx.RemoteDesktopPullClipboard(), func() bool { return !st.hasActiveStreamOrApple() }, after(r.remoteDesktopPullClipboardFromHost))
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
			rdMenuBtn("remote-desktop-snapshot", ch, tx.RemoteDesktopSnapshot(), func() bool { return st.busy || st.isAppleShare() }, after(func() { r.startRemoteDesktopTarget(st.target, true) }))
			rdMenuBtn("rd-cmd-scale", ch, tx.RemoteDesktopScaleToggle(), nil, after(r.remoteDesktopToggleScale))
		})
	})
}
