package devices

import (
	"strings"

	"kong/internal/kongproto"
	"kong/internal/transport/netproxy"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type deviceProxyDraft struct {
	URL     string
	NoProxy string
	LastURL string
	LastNP  string
	Err     string
}

// proxyRows are the proxy's rows of a computer on the Network page: its mode,
// and in manual mode its address and what goes past it.
type proxyRows struct {
	*Controller
	p     kit.Palette
	tx    locales.Messages
	m     deviceNodeView
	draft *deviceProxyDraft
}

func (d *Controller) renderDeviceProxyRows(p kit.Palette, tx locales.Messages, m deviceNodeView) {
	r := proxyRows{Controller: d, p: p, tx: tx, m: m}
	r.draft = live.Keep("device-proxy-draft-"+m.serverID, func() deviceProxyDraft {
		now := r.config()
		return deviceProxyDraft{URL: now.URL, NoProxy: now.NoProxy, LastURL: now.URL, LastNP: now.NoProxy}
	})
	live.Sync(r.followConfig)
	if kit.IsPhoneWorkspace() {
		r.modeOnAPhone()
	} else {
		r.modeOnADesk()
	}
	live.Show(func() bool { return r.mode() == kongproto.ProxyModeManual }, func() {
		kit.SettingsRule(p)
		if kit.IsPhoneWorkspace() {
			r.manualOnAPhone()
		} else {
			r.manualOnADesk()
		}
	})
}

func (r proxyRows) config() kongproto.NodeProxyConfig {
	nc, _ := r.host.NodeConfigFor(r.m.serverID)
	return nc.Proxy
}

func (r proxyRows) mode() string {
	switch mode := strings.ToLower(strings.TrimSpace(r.config().Mode)); mode {
	case kongproto.ProxyModeOff, kongproto.ProxyModeManual:
		return mode
	}
	return kongproto.ProxyModeSystem
}

// followConfig takes what was changed elsewhere, but not over what the user types.
func (r proxyRows) followConfig() {
	follow := func(typed, last *string, now string) {
		if *last == now {
			return
		}
		if *typed == *last {
			*typed = now
		}
		*last = now
	}
	now := r.config()
	follow(&r.draft.URL, &r.draft.LastURL, now.URL)
	follow(&r.draft.NoProxy, &r.draft.LastNP, now.NoProxy)
}

func (r proxyRows) status() *kongproto.ProxyStatus {
	if r.m.status.Proxy == nil && r.m.isLocalUnix() {
		now := netproxy.EffectiveStatus()
		return &now
	}
	return r.m.status.Proxy
}

func (r proxyRows) active() bool {
	st := r.status()
	return st != nil && st.Active && st.Mode == r.mode()
}

// detail is the line under the title: what is wrong, or what the proxy is.
func (r proxyRows) detail() string {
	if r.draft.Err != "" {
		return r.draft.Err
	}
	return deviceProxyDetailText(r.tx, r.mode(), r.config(), r.status())
}

func (r proxyRows) detailColor() s.Color {
	if st := r.status(); r.draft.Err != "" || st != nil && st.Error != "" {
		return r.p.Danger
	}
	return r.p.Muted
}

func (r proxyRows) save(mode string) {
	address := strings.TrimSpace(r.draft.URL)
	if mode == kongproto.ProxyModeManual && address != "" {
		clean, err := netproxy.ValidateManualURL(address)
		if err != nil {
			r.draft.Err = err.Error()
			r.host.InvalidateAllWindows()
			return
		}
		address, r.draft.URL = clean, clean
	}
	r.draft.Err = ""
	r.host.SaveNodeProxyConfig(r.m.serverID, kongproto.NodeProxyConfig{
		Mode: mode, URL: address, NoProxy: strings.TrimSpace(r.draft.NoProxy),
	}, func(err error) { r.draft.Err = r.host.FormatAppError(err) })
}

func (r proxyRows) saveManual() { r.save(kongproto.ProxyModeManual) }

// dirty reports whether what is typed differs from what is saved.
func (r proxyRows) dirty() bool {
	now := r.config()
	return strings.TrimSpace(r.draft.URL) != strings.TrimSpace(now.URL) || strings.TrimSpace(r.draft.NoProxy) != strings.TrimSpace(now.NoProxy)
}

func (r proxyRows) modeSelect(width float32) {
	live.From(live.Of(r.mode), func(mode string) {
		kit.SettingsSelect(live.Field(func() *string { return &mode }), func() []kit.SelectOption {
			return []kit.SelectOption{
				{Value: kongproto.ProxyModeOff, Label: r.tx.ProxyModeOff()},
				{Value: kongproto.ProxyModeSystem, Label: r.tx.ProxyModeSystem()},
				{Value: kongproto.ProxyModeManual, Label: r.tx.ProxyModeManual()},
			}
		}).Key("device-proxy-mode-" + r.m.serverID).Label(r.tx.ProxySettingsTitle()).Style(s.MinWidth(width)).Disabled(r.m.disabled).
			OnChange(func() { r.save(mode) })
	})
}

func (r proxyRows) detailLine() {
	detail := live.Of(r.detail)
	live.Show(func() bool { return detail() != "" }, func() {
		ui.Text(detail).Style(s.FontSize(kit.FontLabel), s.TextColor(live.Of(r.detailColor)), s.SingleLine(true), s.Ellipsis("…"))
	})
}

func (r proxyRows) modeOnAPhone() {
	p, tx := r.p, r.tx
	ui.Column().Key("device-proxy-row-"+r.m.serverID).Style(s.Width(s.Fill), s.Padding(10, 0), s.Gap(5)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(tx.ProxySettingsTitle()).Style(s.FontSize(kit.FontReading), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.NoShrink(true))
			live.From(live.Of(r.active), func(active bool) {
				dot, ink, word := p.Muted.Alpha(0.45), p.Muted, tx.ProxyStatusDisabled()
				if active {
					dot, ink, word = p.Success, p.Accent, tx.ProxyStatusEnabled()
				}
				ui.Row().Style(s.Gap(4), s.Align(s.Center), s.NoShrink(true)).Children(func() {
					kit.RenderStatusDot(6, dot)
					ui.Text(word).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(ink), s.SingleLine(true))
				})
			})
			ui.Spacer()
			r.modeSelect(104)
		})
		r.detailLine()
	})
}

func (r proxyRows) modeOnADesk() {
	ui.Row().Key("device-proxy-row-"+r.m.serverID).Style(s.Width(s.Fill), s.MinHeight(kit.Metrics(false).SettingsRowHeight), s.Padding(9, 0), s.Gap(12), s.Align(s.Center)).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Text(r.tx.ProxySettingsTitle()).Style(s.FontSize(kit.FontBody), s.TextColor(r.p.Text), s.SingleLine(true), s.Ellipsis("…"))
			r.detailLine()
		})
		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			live.From(live.Of(r.active), func(active bool) { renderDeviceProxyStatusBadge(r.p, r.tx, active) })
			r.modeSelect(132)
		})
	})
}

// addressField and pastField take the proxy's address, and what goes past it.
func (r proxyRows) addressField(width float32) ui.Element {
	return r.field("device-proxy-url-", func() *string { return &r.draft.URL }, r.tx.ProxyManualURLLabel(), r.tx.ProxyManualURLPlaceholder(), width)
}

func (r proxyRows) pastField(width float32) ui.Element {
	return r.field("device-proxy-noproxy-", func() *string { return &r.draft.NoProxy }, r.tx.ProxyManualNoProxyLabel(), "localhost, 127.0.0.1, *.local", width)
}

func (r proxyRows) field(key string, at func() *string, label, hint string, width float32) ui.Element {
	return kit.SettingsTextField(key+r.m.serverID, live.Field(at), label, hint, width).
		OnSubmit(r.saveManual).Disabled(r.m.disabled).OnChange(func() { r.draft.Err = "" })
}

func (r proxyRows) manualOnAPhone() {
	p, tx := r.p, r.tx
	ui.Column().Style(s.Width(s.Fill), s.Padding(10, 0), s.Gap(6)).Children(func() {
		ui.Text(tx.ProxyManualURLLabel()).Style(s.FontSize(kit.FontBody), s.TextColor(p.Text))
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			r.addressField(0).Style(s.Grow(1), s.MinWidth(0))
			renderMobileCompactGhostAction(mobileCompactActionOpts{
				key: "device-proxy-save-" + r.m.serverID, p: p, label: tx.ProxyManualSave(),
				accent: true, softFill: true, disabled: live.Of(r.staysAsItIs), onClick: r.saveManual,
			})
		})
	})
	kit.SettingsRule(p)
	ui.Column().Style(s.Width(s.Fill), s.Padding(10, 0), s.Gap(6)).Children(func() {
		ui.Text(tx.ProxyManualNoProxyLabel()).Style(s.FontSize(kit.FontBody), s.TextColor(p.Text))
		ui.Text(tx.ProxyManualNoProxyDesc()).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted))
		r.pastField(0).Style(s.Width(s.Fill))
	})
}

func (r proxyRows) manualOnADesk() {
	p, tx := r.p, r.tx
	kit.SettingsRow(p, tx.ProxyManualURLLabel(), "", func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center), s.NoShrink(true)).Children(func() {
			r.addressField(240)
			kit.SettingsPrimaryButton("device-proxy-save-"+r.m.serverID, p, tx.ProxyManualSave()).Disabled(live.Of(r.staysAsItIs)).OnClick(r.saveManual)
		})
	})
	kit.SettingsRule(p)
	kit.SettingsRow(p, tx.ProxyManualNoProxyLabel(), tx.ProxyManualNoProxyDesc(), func() { r.pastField(240) })
}

// staysAsItIs reports whether there is nothing to save.
func (r proxyRows) staysAsItIs() bool { return r.m.disabled() || !r.dirty() }

func renderDeviceProxyStatusBadge(p kit.Palette, tx locales.Messages, active bool) {
	if active {
		ui.Row().Style(s.Padding(4, 10), s.Radius(8), s.Gap(5), s.Align(s.Center), s.NoShrink(true), s.Background(p.Accent.Alpha(.14))).Children(func() {
			kit.CopiedIcon.View(12, p.Accent)
			ui.Text(tx.ProxyStatusEnabled()).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(p.Accent), s.SingleLine(true))
		})
		return
	}
	ui.Row().Style(s.Padding(4, 10), s.Radius(8), s.Align(s.Center), s.NoShrink(true), s.Background(p.SurfaceSubtle)).Children(func() {
		ui.Text(tx.ProxyStatusDisabled()).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.SingleLine(true))
	})
}

func deviceProxyDetailText(tx locales.Messages, mode string, cfg kongproto.NodeProxyConfig, st *kongproto.ProxyStatus) string {
	if st != nil && st.Error != "" && st.Mode == mode {
		return st.Error
	}
	if st != nil && st.Active && st.Mode == mode && st.ProxyURL != "" {
		return tx.ProxyStatusUsingFmt(st.ProxyURL)
	}
	switch mode {
	case kongproto.ProxyModeOff:
		return tx.ProxyStatusOffDetail()
	case kongproto.ProxyModeManual:
		if strings.TrimSpace(cfg.URL) == "" {
			return tx.ProxyStatusManualEmpty()
		}
		return tx.ProxyStatusUsingFmt(strings.TrimSpace(cfg.URL))
	default:
		return tx.ProxyStatusSystemDirect()
	}
}
