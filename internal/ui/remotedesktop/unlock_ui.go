package remotedesktop

import (
	"context"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

func itoa(v uint64) string {
	return strconv.FormatUint(v, 10)
}

// ---------------------------------------------------------------------------
// UU-Aligned Lock Screen Auto-Unlock, On-Screen Unlock Modal & Security Menu
// ---------------------------------------------------------------------------

func (r *Controller) remoteDesktopOpenUnlockModal(mode string) {
	st := r.remoteDesktopState()
	if !st.open || st.client == nil {
		return
	}
	if mode == "" {
		mode = "unlock"
	}
	st.unlockUI.unlockModalMode = mode
	st.unlockUI.unlockModalOpen = true
	r.closeMobileSoftKeyboard(st)
	st.unlockUI.unlockModalSave = true
	st.unlockUI.unlockPassDraft = ""
	st.unlockUI.unlockErr = ""
	r.syncRemoteDesktopNativeInteraction()
	r.host.InvalidateAllWindows()
}

// unlockFailureText says why the host stayed locked. detail is the host's
// RemoteHostUnlockResult.Detail, or the error that kept its answer from us.
func (r *Controller) unlockFailureText(detail string) string {
	key := "remoteHostUnlockFailedReason"
	switch detail {
	case "":
		key = "remoteHostUnlockFailed"
	case kongproto.RemoteHostUnlockNoPassword:
		key = "remoteHostUnlockNoPassword"
	case kongproto.RemoteHostUnlockRejected:
		key = "remoteHostUnlockRejected"
	case kongproto.RemoteHostUnlockStillLocked:
		key = "remoteHostUnlockStillLocked"
	}
	return locales.Catalog.Format(r.host.EffectiveLocale(), key, map[string]any{"reason": detail})
}

// unlockByItself opens a locked computer with the password it keeps, when the
// picture begins or is back. A covered computer locks after its viewer left.
func (r *Controller) unlockByItself(st *remoteDesktopState) {
	if !st.status.ScreenLocked || !st.status.AutoUnlockEnabled || !st.status.AutoUnlockPasswordSet ||
		st.unlockUI.stayLocked || st.unlockUI.autoUnlocking {
		return
	}
	st.unlockUI.autoUnlocking = true
	go r.remoteDesktopAutoUnlockAsync(st.gen, st.client, r.coversOnUnlock(st))
}

func (r *Controller) remoteDesktopAutoUnlockAsync(gen uint64, client *kongrpc.Client, cover bool) {
	ctx := context.Background()
	var res kongproto.RemoteHostUnlockResult
	err := client.Call(ctx, "remotehost.unlock", kongproto.RemoteHostUnlockRequest{Cover: cover}, &res)
	if err == nil && res.Unlocked {
		r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.unlockUI.autoUnlocking = false
			st.status.ScreenLocked = false
			st.unlockUI.unlockErr = ""
		})
		r.refreshStatusAfterUnlock(gen, client, true)
		return
	}
	var status kongproto.RemoteHostStatus
	sErr := client.Call(ctx, "remotehost.status", map[string]any{}, &status)
	r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
		st.unlockUI.autoUnlocking = false
		if sErr == nil {
			st.status = status
		}
		// Auto-unlock failed: say why, and prompt right over the remote screen
		// for the Mac login password.
		if st.status.ScreenLocked && st.status.RemoteDesktopControl {
			st.unlockUI.unlockModalMode = "unlock"
			st.unlockUI.unlockModalSave = true
			st.unlockUI.unlockModalOpen = true
			r.closeMobileSoftKeyboard(st)
			st.unlockUI.unlockPassDraft = ""
			detail := res.Detail
			if err != nil {
				detail = err.Error()
			}
			st.unlockUI.unlockErr = r.unlockFailureText(detail)
			r.syncRemoteDesktopNativeInteraction()
		}
	})
}

// refreshStatusAfterUnlock asks for the whole status once the computer said
// whether it unlocked.
func (r *Controller) refreshStatusAfterUnlock(gen uint64, client *kongrpc.Client, unlocked bool) {
	var status kongproto.RemoteHostStatus
	if err := client.Call(context.Background(), "remotehost.status", map[string]any{}, &status); err != nil {
		return
	}
	if unlocked {
		status.ScreenLocked = false
	}
	r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
		st.status = status
		r.askPrivacy(st, "remotehost.privacy.status", map[string]any{}, nil) // it may have covered its screen
	})
}

func (r *Controller) remoteDesktopSubmitUnlockModal() {
	st := r.remoteDesktopState()
	if !st.open || st.client == nil || st.unlockUI.unlockBusy || st.unlockUI.unlockPassDraft == "" {
		return
	}
	gen := st.gen
	client := st.client
	mode := st.unlockUI.unlockModalMode
	pw := st.unlockUI.unlockPassDraft
	save := st.unlockUI.unlockModalSave
	cover := r.coversOnUnlock(st)
	st.unlockUI.unlockBusy = true
	st.unlockUI.unlockErr = ""
	r.host.InvalidateAllWindows()
	go func() {
		ctx := context.Background()
		if mode == "configure" {
			on := true
			var status kongproto.RemoteHostStatus
			err := client.Call(ctx, "remotehost.unlock.configure", kongproto.RemoteHostUnlockConfig{
				AutoUnlockEnabled: &on,
				Password:          &pw,
			}, &status)
			r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
				st.unlockUI.unlockBusy = false
				if err != nil {
					st.unlockUI.unlockErr = err.Error()
					return
				}
				st.status = status
				st.unlockUI.unlockModalOpen = false
				st.unlockUI.unlockPassDraft = ""
				st.unlockUI.unlockErr = ""
				r.syncRemoteDesktopNativeInteraction()
			})
			return
		}
		var res kongproto.RemoteHostUnlockResult
		err := client.Call(ctx, "remotehost.unlock", kongproto.RemoteHostUnlockRequest{
			Password: pw,
			Save:     save,
			Cover:    cover,
		}, &res)
		r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.unlockUI.unlockBusy = false
			if err != nil || !res.Unlocked {
				detail := res.Detail
				if err != nil {
					detail = err.Error()
				}
				st.unlockUI.unlockErr = r.unlockFailureText(detail)
				return
			}
			st.status.ScreenLocked = false
			st.unlockUI.stayLocked = false
			st.unlockUI.unlockModalOpen = false
			st.unlockUI.unlockPassDraft = ""
			st.unlockUI.unlockErr = ""
			r.syncRemoteDesktopNativeInteraction()
		})
		r.refreshStatusAfterUnlock(gen, client, err == nil && res.Unlocked)
	}()
}

func (r *Controller) remoteDesktopToggleHostSecurity(cfg kongproto.RemoteHostUnlockConfig) {
	st := r.remoteDesktopState()
	if !st.open || st.client == nil || st.unlockUI.unlockBusy {
		return
	}
	gen := st.gen
	client := st.client
	st.unlockUI.unlockBusy = true
	r.host.InvalidateAllWindows()
	go func() {
		ctx := context.Background()
		var status kongproto.RemoteHostStatus
		err := client.Call(ctx, "remotehost.unlock.configure", cfg, &status)
		r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.unlockUI.unlockBusy = false
			if err == nil {
				st.status = status
				if cfg.ClearPassword {
					st.unlockUI.unlockModalOpen = false
					st.unlockUI.unlockPassDraft = ""
					r.syncRemoteDesktopNativeInteraction()
				}
			}
		})
	}()
}

func (r *Controller) remoteDesktopLockScreen() {
	st := r.remoteDesktopState()
	if !st.open || st.client == nil {
		return
	}
	gen := st.gen
	client := st.client
	isWindowsHost := strings.EqualFold(st.status.Platform, "windows")
	go func() {
		ctx := context.Background()
		if err := client.Call(ctx, "remotehost.lock", map[string]any{}, nil); err != nil {
			if isWindowsHost {
				return
			}
			// Fallback for older macOS servers without remotehost.lock.
			r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
				r.remoteDesktopSendKeyTap("q", "ctrl", "cmd")
			})
			return
		}
		r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
			st.status.ScreenLocked = true
			st.unlockUI.stayLocked = true
			r.askPrivacy(st, "remotehost.privacy.status", map[string]any{}, nil) // the lock takes the cover's place
		})
	}()
}

// saysLocked reports whether the viewer reads that the computer is locked.
func (st *remoteDesktopState) saysLocked() bool {
	return (st.phase == remoteDesktopStreaming || st.phase == remoteDesktopReady) &&
		(st.status.ScreenLocked || st.unlockUI.autoUnlocking)
}

// rdLockBannerRoom is the room the lock's words take at the lower edge of the
// list of apps, which would otherwise lie over them.
const rdLockBannerRoom = float32(62)

// renderRDLockScreenBanner says that the computer is locked and offers to unlock
// it: over the picture inset from its upper edge, over the list of apps in the
// room kept at its lower edge.
func (r *Controller) renderRDLockScreenBanner(ch rdChromePalette, st *remoteDesktopState, inset float32) {
	live.Show(st.saysLocked, func() {
		words := func(key string) {
			ui.Text(r.hostText(key)).Style(rdWords(kit.FontBody, kit.WeightMedium, ch.fgPrimary))
		}
		ui.Row().Key("rd-lock-banner-row").PassThrough(true).Style(s.Position(s.Absolute), s.Left(12), s.Right(12), s.Justify(s.Center), live.Style(func() s.Attr {
			if r.remoteDesktopShouldShowAppLibrary(st) {
				return s.Bottom(inset)
			}
			return s.Top(inset)
		})).Children(func() {
			ui.Row().Key("rd-lock-banner").Style(s.Height(38), s.Padding(0, 12, 0, 14), s.Gap(10), s.Radius(19), s.Background(s.RGBA(20, 23, 32, 0.90)), rdRim(s.RGBA(255, 255, 255, 0.18)),
				s.Shadow(s.BoxShadow{Y: 8, Blur: 24, Color: s.RGBA(0, 0, 0, 0.55)})).Children(func() {
				kit.RDLockIcon.StandardView(ch.amber).Style(s.NoShrink(true))
				live.Show(func() bool { return st.unlockUI.autoUnlocking }, func() { words("AutoUnlockingBanner") }, func() {
					words("ScreenLockedBanner")
					live.Show(func() bool {
						return st.status.RemoteDesktopControl && !strings.EqualFold(st.status.Platform, "windows")
					}, func() {
						ui.ButtonBase().Key("rd-banner-unlock-btn").Label(r.hostText("UnlockNow")).Style(s.Height(26), s.Padding(0, 12), s.Radius(13), rdCenter(), s.NoShrink(true),
							s.Background(ch.accent), rdInk(kit.FontLabel, kit.WeightStrong, rdWhite)).
							OnClick(func() {
								kit.PlayTouchHapticSelection()
								r.remoteDesktopOpenUnlockModal("unlock")
							}).Children(func() { rdLabel(r.hostText("UnlockNow")) })
					})
				})
			})
		})
	})
}

// renderRDUnlockModal asks for the password that opens the computer, or for the
// one it is to keep and open itself with.
func (r *Controller) renderRDUnlockModal(p kit.Palette, ch rdChromePalette, st *remoteDesktopState) {
	u := &st.unlockUI
	shut := func() {
		u.unlockModalOpen, u.unlockPassDraft, u.unlockErr = false, "", ""
		r.syncRemoteDesktopNativeInteraction()
	}
	kit.Dialog(live.Field(func() *bool { return &u.unlockModalOpen }), rdFormOpts("rd-unlock-modal", r.hostText("UnlockModalTitle"), shut), func(ui.Element, kit.DialogRoom) {
		busy := live.Of(func() bool { return u.unlockBusy })
		title, about, send := r.hostText("UnlockModalTitle"), r.hostText("UnlockModalDesc"), r.hostText("UnlockNow")
		keeps := u.unlockModalMode == "configure"
		if keeps {
			title, about, send = r.hostText("AutoUnlockDialogTitle"), r.hostText("AutoUnlockDialogDesc"), r.hostText("AutoUnlockConfirm")
			if st.status.AutoUnlockEnabled {
				title, send = r.hostText("UnlockPasswordEdit"), r.hostText("UnlockPasswordSave")
			}
		}
		ui.Column().Style(s.Width(s.Fill), s.Gap(4), s.NoShrink(true)).Children(func() {
			ui.Text(title).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text))
			ui.Text(about).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted))
		})
		ui.Column().Style(s.Width(s.Fill), s.Gap(5), s.NoShrink(true)).Children(func() {
			label := r.hostText("UnlockPassword")
			ui.Text(label).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text))
			kit.SettingsTextField("rd-unlock-password-input", live.Field(func() *string { return &u.unlockPassDraft }), label, r.hostText("UnlockPasswordPlaceholder"), 0).
				Password(true).OnSubmit(r.remoteDesktopSubmitUnlockModal).Style(s.Width(s.Fill)).Focus()
		})
		if !keeps {
			ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.NoShrink(true)).Children(func() {
				label := r.hostText("UnlockRemember")
				ui.Text(label).Style(s.Grow(1), s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"))
				kit.SettingsSwitch(live.Field(func() *bool { return &u.unlockModalSave })).Key("rd-unlock-remember").Label(label).Disabled(busy)
			})
		}
		live.Show(func() bool { return u.unlockErr != "" }, func() {
			ui.Text(live.Of(func() string { return u.unlockErr })).Style(s.FontSize(kit.FontLabel), s.TextColor(ch.danger)).Selectable()
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.NoShrink(true)).Children(func() {
			tall := s.MinHeight(kit.WorkspaceControlSize(30))
			if keeps {
				live.Show(func() bool { return st.status.AutoUnlockPasswordSet }, func() {
					kit.SettingsButton("rd-unlock-clear", p, r.hostText("UnlockPasswordClear")).Style(tall).Disabled(busy).OnClick(func() {
						off := false
						r.remoteDesktopToggleHostSecurity(kongproto.RemoteHostUnlockConfig{AutoUnlockEnabled: &off, ClearPassword: true})
					})
				})
			}
			ui.Spacer()
			kit.SettingsButton("rd-unlock-cancel", p, r.hostText("UnlockPasswordCancel")).Style(tall).Disabled(busy).OnClick(shut)
			kit.SettingsPrimaryButton("rd-unlock-submit", p, send).Style(tall).Disabled(live.Of(func() bool { return u.unlockBusy || u.unlockPassDraft == "" })).
				OnClick(r.remoteDesktopSubmitUnlockModal)
		})
	})
}
