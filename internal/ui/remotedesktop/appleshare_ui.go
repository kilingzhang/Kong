package remotedesktop

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

func remoteDesktopHostRecordPlatform(rec kongproto.HostRecord) string {
	if rec.Card == nil {
		return ""
	}
	if platform := kongproto.PlatformSlugForGOOS(rec.Card.Platform); platform != "" {
		return platform
	}
	return kongproto.PlatformSlugForGOOS(rec.Card.Capabilities.OS)
}

func remoteDesktopHostRecordSupportsAppleShare(rec kongproto.HostRecord) bool {
	platform := remoteDesktopHostRecordPlatform(rec)
	return platform == "" || platform == "macos"
}

func (r *Controller) remoteDesktopHostPlatform(st *remoteDesktopState) string {
	if st == nil {
		return ""
	}
	if platform := kongproto.PlatformSlugForGOOS(st.status.Platform); platform != "" {
		return platform
	}
	rec := r.remoteHostRecord(kit.FirstNonEmptyString(st.recordID, st.hostID))
	return remoteDesktopHostRecordPlatform(rec)
}

func (r *Controller) remoteDesktopSupportsAppleShare(st *remoteDesktopState) bool {
	platform := r.remoteDesktopHostPlatform(st)
	return platform == "" || platform == "macos"
}

// remoteDesktopModifierLabel names the modifier as the host keyboard does:
// Windows shows Win/Ctrl/Alt/Shift, macOS keeps its own key names.
func (r *Controller) remoteDesktopModifierLabel(st *remoteDesktopState, tx locales.Messages, id string) string {
	if r.remoteDesktopHostPlatform(st) == "windows" {
		switch id {
		case "cmd":
			return "Win"
		case "ctrl":
			return "Ctrl"
		case "alt":
			return "Alt"
		case "shift":
			return "Shift"
		}
	}
	switch id {
	case "cmd":
		return tx.RemoteDesktopKeyCmd()
	case "ctrl":
		return tx.RemoteDesktopKeyCtrl()
	case "alt":
		return tx.RemoteDesktopKeyOpt()
	case "shift":
		return tx.RemoteDesktopKeyShift()
	}
	return id
}

// remoteDesktopModifierSymbol is the compact touch-key label for a modifier.
func (r *Controller) remoteDesktopModifierSymbol(st *remoteDesktopState, tx locales.Messages, id string) string {
	if r.remoteDesktopHostPlatform(st) == "windows" {
		return r.remoteDesktopModifierLabel(st, tx, id)
	}
	switch id {
	case "cmd":
		return "⌘"
	case "ctrl":
		return "⌃"
	case "alt":
		return "⌥"
	case "shift":
		return "⇧"
	}
	return r.remoteDesktopModifierLabel(st, tx, id)
}

// renderRDAppleShareAuthStage asks for what Screen Sharing on the Mac wants to
// know.
func (r *Controller) renderRDAppleShareAuthStage(p kit.Palette, ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, closePanel func()) {
	as := st.ensureApple()
	// Kong on the Mac carries the session, so only a Mac without Kong needs an
	// address.
	viaKong := live.Of(func() bool { return appleShareViaKong(r.remoteHostRecord(st.recordID)) })
	submit := func() { r.startAppleShareConnect(st, false) }
	if closePanel != nil {
		ui.Shortcut(0, ui.KeyEscape, closePanel)
	}
	field := func(key, label, hint string, value *string) *ui.TextInputElement {
		var in *ui.TextInputElement
		ui.Column().Style(s.Width(s.Fill), s.Gap(5)).Children(func() {
			ui.Text(label).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(ch.fgMuted))
			in = kit.SettingsTextField(key, live.Field(func() *string { return value }), label, hint, 0)
			in.Style(s.Width(s.Fill))
		})
		return in
	}
	choice := func(key, label string, on func() bool, set func(on bool)) {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			ui.Text(label).Style(s.Grow(1), s.FontSize(kit.FontLabel), s.TextColor(ch.fgMuted), s.SingleLine(true), s.Ellipsis("…"))
			kit.SettingsSwitch(live.Via(on, set)).Key(key).Label(label)
		})
	}
	rdCardStage(ch, "rd-appleshare-auth-stage", 420, s.Of(s.Padding(22), s.Gap(14)), func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
			ui.Text(tx.RemoteDesktopAppleShareAuthTitle()).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(ch.fgPrimary))
			ui.Text(tx.RemoteDesktopAppleShareAuthDetail()).Style(s.FontSize(kit.FontBody), s.TextColor(ch.fgMuted), s.MaxLines(3))
		})
		ui.Show(func() bool { return !viaKong() }, func() { field("rd-as-addr", tx.RemoteDesktopAppleShareAddrLabel(), "mac-studio.local:5900", &as.addr) })
		field("rd-as-user", tx.RemoteDesktopAppleShareUserLabel(), tx.RemoteDesktopAppleShareUserPlaceholder(), &as.user)
		field("rd-as-pass", tx.RemoteDesktopAppleSharePasswordLabel(), tx.RemoteDesktopAppleSharePasswordPlaceholder(), &as.password).Password(true).OnSubmit(submit).Focus()

		ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			choice("rd-as-keychain", tx.RemoteDesktopAppleShareSaveKeychain(), func() bool { return as.saveInKeychain }, func(on bool) { as.saveInKeychain = on })
			choice("rd-as-hp", tx.RemoteDesktopAppleShareHighPerf(), func() bool { return !as.highPerfDisabled }, func(on bool) { as.highPerfDisabled = !on })
			choice("rd-as-vdisplay", tx.RemoteDesktopVirtualDisplay(), func() bool { return as.virtualDisplay }, func(on bool) { as.virtualDisplay = on })
		})

		live.Show(func() bool { return as.authErr != "" }, func() {
			ui.Box().Style(s.Width(s.Fill), s.Padding(8, 10), s.Radius(8), s.Background(ch.dangerBg), rdRim(ch.dangerBorder)).Children(func() {
				ui.Text(live.Of(func() string { return as.authErr })).Style(s.FontSize(kit.FontLabel), s.TextColor(ch.danger), s.MaxLines(6)).Selectable()
			})
		})

		ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(8)).Children(func() {
			ui.Show(viaKong, func() {
				rdStageBtn("rd-as-switch-kong", ch, tx.RemoteDesktopSwitchToKong(), 12, false, func() { r.switchRemoteDesktopMode(kongproto.RemoteDesktopModeKong) })
			})
			ui.Spacer()
			if closePanel != nil {
				rdStageBtn("rd-as-close", ch, tx.RemoteDesktopClose(), 12, false, closePanel)
			}
			kit.SettingsPrimaryButton("rd-as-connect", p, tx.RemoteDesktopAppleShareConnect()).Style(s.MinHeight(32)).OnClick(submit).Disabled(live.Of(func() bool {
				return as.connecting || as.password == "" || strings.TrimSpace(as.user) == "" || !viaKong() && strings.TrimSpace(as.addr) == ""
			}))
		})
	})
}

// renderRDConnectionMode chooses between Kong's own picture and Apple's Screen
// Sharing.
func (r *Controller) renderRDConnectionMode(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState, tall bool) {
	live.From(func() bool { return r.remoteDesktopSupportsAppleShare(st) }, func(apple bool) {
		now := func() kongproto.RemoteDesktopMode {
			if mode := st.applePreferredMode(); apple || mode != kongproto.RemoteDesktopModeAppleShare {
				return mode
			}
			return kongproto.RemoteDesktopModeKong
		}
		mode := func(key, label string, mode kongproto.RemoteDesktopMode) rdChoice {
			return rdChoice{key: key, label: label, on: func() bool { return now() == mode }, pick: func() { r.switchRemoteDesktopMode(mode) }}
		}
		modes := []rdChoice{
			mode("rd-cm-auto", tx.RemoteDesktopConnModeAuto(), kongproto.RemoteDesktopModeAuto),
			mode("rd-cm-kong", tx.RemoteDesktopConnModeKong(), kongproto.RemoteDesktopModeKong),
		}
		if apple {
			modes = append(modes, mode("rd-cm-apple", tx.RemoteDesktopConnModeAppleShare(), kongproto.RemoteDesktopModeAppleShare))
		}
		rdChoices(ch, tall, tx.RemoteDesktopConnModeLabel(), modes...)
	})
}

// renderRDAppleShareControls are the settings of a picture that Screen Sharing
// brings.
func (r *Controller) renderRDAppleShareControls(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState) {
	as := st.ensureApple()
	rdLine(ch)
	rdSwitch{key: "rd-as-info-hp", label: tx.RemoteDesktopAppleShareHighPerf(), on: func() bool { return !as.highPerfDisabled }, toggle: func() {
		as.highPerfDisabled = !as.highPerfDisabled
		st.closeMenus()
		r.startAppleShareConnect(st, false)
	}}.render(ch)
	rdSwitch{key: "rd-as-info-vdisplay", label: tx.RemoteDesktopVirtualDisplay(), on: func() bool { return as.virtualDisplay }, toggle: func() { r.toggleAppleShareVirtualDisplay(st) }}.render(ch)
	ui.Row().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
		rdMenuBtn("rd-as-full-refresh", ch, tx.RemoteDesktopAppleShareRefresh(), func() bool { return as.session == nil }, func() {
			st.closeMenus()
			r.requestAppleShareFullUpdate(st)
		})
		rdMenuBtn("rd-as-edit-creds", ch, tx.RemoteDesktopAppleShareCredentials(), nil, func() {
			st.closeMenus()
			r.openAppleShareAuthStage(st, "")
		})
	})
}

// renderRDNoticeModeSwitchButton offers the other way to the picture where this
// one failed.
func (r *Controller) renderRDNoticeModeSwitchButton(ch rdChromePalette, tx locales.Messages, st *remoteDesktopState) {
	live.From(func() kongproto.RemoteDesktopMode {
		switch {
		case !st.isAppleShare() && r.remoteDesktopSupportsAppleShare(st):
			return kongproto.RemoteDesktopModeAppleShare
		case st.isAppleShare() && len(r.remoteHostRecord(st.recordID).Endpoints) > 0:
			return kongproto.RemoteDesktopModeKong
		}
		return ""
	}, func(other kongproto.RemoteDesktopMode) {
		change := func() { r.switchRemoteDesktopMode(other) }
		switch other {
		case kongproto.RemoteDesktopModeKong:
			rdStageBtn("rd-notice-switch-kong", ch, tx.RemoteDesktopSwitchToKong(), 14, false, change).Style(s.FontSize(kit.FontBody))
		case kongproto.RemoteDesktopModeAppleShare:
			rdStageBtn("rd-notice-switch-appleshare", ch, tx.RemoteDesktopTryAppleShare(), 14, false, change).Style(s.FontSize(kit.FontBody))
		}
	})
}
