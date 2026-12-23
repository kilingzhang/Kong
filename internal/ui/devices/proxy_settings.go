package devices

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/kongproto"
	"kong/internal/transport/netproxy"
	"kong/internal/ui/kit"
	"kong/locales"
)

type deviceProxyDraft struct {
	URL     string
	NoProxy string
	LastURL string
	LastNP  string
	Err     string
}

// renderDeviceProxyRows are the proxy's rows in This Mac on the Network
// page: its mode, and in manual mode its address and what bypasses it.
func (d *Controller) renderDeviceProxyRows(c *ui.Context, p kit.Palette, tx locales.Messages, m deviceNodeView) {
	nc, _ := d.host.NodeConfigFor(m.serverID)
	cfg := nc.Proxy
	mode := strings.ToLower(strings.TrimSpace(cfg.Mode))
	if mode != kongproto.ProxyModeOff && mode != kongproto.ProxyModeManual {
		mode = kongproto.ProxyModeSystem
	}

	draft := ui.Local(c.Root(), "device-proxy-draft-"+m.serverID, func() deviceProxyDraft {
		return deviceProxyDraft{URL: cfg.URL, NoProxy: cfg.NoProxy, LastURL: cfg.URL, LastNP: cfg.NoProxy}
	})
	if draft.LastURL != cfg.URL {
		if draft.URL == draft.LastURL {
			draft.URL = cfg.URL
		}
		draft.LastURL = cfg.URL
	}
	if draft.LastNP != cfg.NoProxy {
		if draft.NoProxy == draft.LastNP {
			draft.NoProxy = cfg.NoProxy
		}
		draft.LastNP = cfg.NoProxy
	}

	proxySt := m.status.Proxy
	if proxySt == nil && m.isLocalUnix {
		live := netproxy.EffectiveStatus()
		proxySt = &live
	}

	isActive := proxySt != nil && proxySt.Active && proxySt.Mode == mode
	detail := deviceProxyDetailText(tx, mode, cfg, proxySt)
	if draft.Err != "" {
		detail = draft.Err
	}

	saveConfig := func(nextMode, rawURL, rawNoProxy string) {
		trimmedURL := strings.TrimSpace(rawURL)
		trimmedNP := strings.TrimSpace(rawNoProxy)
		if nextMode == kongproto.ProxyModeManual && trimmedURL != "" {
			norm, err := netproxy.ValidateManualURL(trimmedURL)
			if err != nil {
				draft.Err = err.Error()
				d.host.InvalidateAllWindows()
				return
			}
			trimmedURL = norm
			draft.URL = norm
		}
		draft.Err = ""
		d.host.SaveNodeProxyConfig(m.serverID, kongproto.NodeProxyConfig{
			Mode:    nextMode,
			URL:     trimmedURL,
			NoProxy: trimmedNP,
		}, func(err error) {
			draft.Err = d.host.FormatAppError(err)
		})
	}

	{
		isPhone := kit.IsPhoneWorkspace(c)
		selMode := mode
		renderModeSelect := func(minW float32) {
			sel := kit.SettingsSelect(c.Key("device-proxy-mode-"+m.serverID), &selMode, []kit.SelectOption{
				{Value: kongproto.ProxyModeOff, Label: tx.ProxyModeOff()},
				{Value: kongproto.ProxyModeSystem, Label: tx.ProxyModeSystem()},
				{Value: kongproto.ProxyModeManual, Label: tx.ProxyModeManual()},
			}).Label(tx.ProxySettingsTitle()).MinWidth(minW).Disabled(m.disabled)
			sel.OnChange(func() {
				saveConfig(selMode, draft.URL, draft.NoProxy)
			})
		}
		detailCol := p.Muted
		if draft.Err != "" || (proxySt != nil && proxySt.Error != "") {
			detailCol = p.Danger
		}
		if isPhone {
			ui.Column(c.Key("device-proxy-row-"+m.serverID)).FillWidth().Padding(10, 0).Gap(5).Children(func() {
				ui.Row(c).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, tx.ProxySettingsTitle()).FontSize(kit.FontReading).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Shrink(0)
					statusDotCol := p.Muted.Alpha(0.45)
					statusTxt := tx.ProxyStatusDisabled()
					statusFg := p.Muted
					if isActive {
						statusDotCol = p.Success
						statusTxt = tx.ProxyStatusEnabled()
						statusFg = p.Accent
					}
					ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
						ui.Box(c).Size(6, 6).Radius(3).Background(statusDotCol)
						ui.Text(c, statusTxt).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(statusFg).SingleLine()
					})
					ui.Spacer(c)
					renderModeSelect(104)
				})
				if detail != "" {
					ui.Text(c, detail).FontSize(kit.FontLabel).TextColor(detailCol).SingleLine().Ellipsis("…")
				}
			})
		} else {
			ui.Row(c.Key("device-proxy-row-"+m.serverID)).FillWidth().MinHeight(kit.Metrics(false).SettingsRowHeight).Padding(9, 0).Gap(12).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
					ui.Text(c, tx.ProxySettingsTitle()).FontSize(kit.FontBody).TextColor(p.Text).SingleLine().Ellipsis("…")
					if detail != "" {
						ui.Text(c, detail).FontSize(kit.FontLabel).TextColor(detailCol).SingleLine().Ellipsis("…")
					}
				})

				ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
					renderDeviceProxyStatusBadge(c, p, tx, isActive)
					renderModeSelect(132)
				})
			})
		}

		if mode == kongproto.ProxyModeManual {
			kit.SettingsRule(c, p)
			dirty := strings.TrimSpace(draft.URL) != strings.TrimSpace(cfg.URL) ||
				strings.TrimSpace(draft.NoProxy) != strings.TrimSpace(cfg.NoProxy)
			submitManual := func() {
				saveConfig(kongproto.ProxyModeManual, draft.URL, draft.NoProxy)
			}
			if isPhone {
				ui.Column(c).FillWidth().Padding(10, 0).Gap(6).Children(func() {
					ui.Text(c, tx.ProxyManualURLLabel()).FontSize(kit.FontBody).TextColor(p.Text)
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						kit.SettingsTextField(c, "device-proxy-url-"+m.serverID, &draft.URL, tx.ProxyManualURLLabel(), tx.ProxyManualURLPlaceholder(), 0).
							Grow(1).MinWidth(0).Disabled(m.disabled).
							OnChange(func() { draft.Err = "" }).
							OnSubmit(submitManual)
						renderMobileCompactGhostAction(c, mobileCompactActionOpts{
							key: "device-proxy-save-" + m.serverID, p: p, label: tx.ProxyManualSave(),
							accent: true, softFill: true, disabled: m.disabled || !dirty, onClick: submitManual,
						})
					})
				})
				kit.SettingsRule(c, p)
				ui.Column(c).FillWidth().Padding(10, 0).Gap(6).Children(func() {
					ui.Text(c, tx.ProxyManualNoProxyLabel()).FontSize(kit.FontBody).TextColor(p.Text)
					ui.Text(c, tx.ProxyManualNoProxyDesc()).FontSize(kit.FontLabel).TextColor(p.Muted)
					kit.SettingsTextField(c, "device-proxy-noproxy-"+m.serverID, &draft.NoProxy, tx.ProxyManualNoProxyLabel(), "localhost, 127.0.0.1, *.local", 0).
						FillWidth().Disabled(m.disabled).
						OnChange(func() { draft.Err = "" }).
						OnSubmit(submitManual)
				})
			} else {
				kit.SettingsRow(c, p, tx.ProxyManualURLLabel(), "", func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
						kit.SettingsTextField(c, "device-proxy-url-"+m.serverID, &draft.URL, tx.ProxyManualURLLabel(), tx.ProxyManualURLPlaceholder(), 240).
							Disabled(m.disabled).
							OnChange(func() { draft.Err = "" }).
							OnSubmit(submitManual)
						kit.SettingsPrimaryButton(c, "device-proxy-save-"+m.serverID, p, tx.ProxyManualSave()).
							Disabled(m.disabled || !dirty).
							OnClick(submitManual)
					})
				})
				kit.SettingsRule(c, p)
				kit.SettingsRow(c, p, tx.ProxyManualNoProxyLabel(), tx.ProxyManualNoProxyDesc(), func() {
					kit.SettingsTextField(c, "device-proxy-noproxy-"+m.serverID, &draft.NoProxy, tx.ProxyManualNoProxyLabel(), "localhost, 127.0.0.1, *.local", 240).
						Disabled(m.disabled).
						OnChange(func() { draft.Err = "" }).
						OnSubmit(submitManual)
				})
			}
		}
	}
}

func renderDeviceProxyStatusBadge(c *ui.Context, p kit.Palette, tx locales.Messages, active bool) {
	if active {
		ui.Row(c).Padding(4, 10).Radius(8).Gap(5).AlignItems(ui.Center).Shrink(0).
			Background(p.Accent.Alpha(.14)).Children(func() {
			kit.CopiedIcon.View(c, 12, p.Accent)
			ui.Text(c, tx.ProxyStatusEnabled()).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(p.Accent).SingleLine()
		})
		return
	}
	ui.Row(c).Padding(4, 10).Radius(8).AlignItems(ui.Center).Shrink(0).
		Background(p.SurfaceSubtle).Children(func() {
		ui.Text(c, tx.ProxyStatusDisabled()).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine()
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
