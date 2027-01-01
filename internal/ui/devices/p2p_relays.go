package devices

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
	"kong/internal/transport/p2p"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// PersonalIrohRelaysSnapshot returns the owner's relays and whether the
// default relays are turned off.
func (d *Controller) PersonalIrohRelaysSnapshot() ([]kongproto.CustomIrohRelay, bool) {
	prefs := d.host.Prefs()
	if len(prefs.Network.IrohRelays) > 0 || prefs.Network.IrohRelaysUpdatedAtUnix > 0 {
		return append([]kongproto.CustomIrohRelay(nil), prefs.Network.IrohRelays...), prefs.Network.IrohDisableDefaultRelays
	}
	fromDraft := func(draft kongproto.ServerSettings) ([]kongproto.CustomIrohRelay, bool, bool) {
		if len(draft.IrohRelays) > 0 {
			return append([]kongproto.CustomIrohRelay(nil), draft.IrohRelays...), draft.IrohDisableDefaultRelays, true
		}
		if strings.TrimSpace(draft.IrohRelayURL) != "" {
			if parsed, err := meshconn.ParseLegacyIrohRelayCSV(draft.IrohRelayURL); err == nil && len(parsed) > 0 {
				return parsed, draft.IrohDisableDefaultRelays, true
			}
		}
		return nil, false, false
	}
	if sid := d.host.EffectiveSettingsTarget(); sid != localServerID {
		if r, ok := d.host.RemoteDeviceSnapshot(sid); ok {
			if relays, disableDef, ok := fromDraft(r.Draft); ok {
				return relays, disableDef
			}
		}
	}
	if relays, disableDef, ok := fromDraft(d.host.LocalServerSnapshot().Draft); ok {
		return relays, disableDef
	}
	return nil, prefs.Network.IrohDisableDefaultRelays
}

// FormatIrohRelayDisplay returns the user-facing name or shortened host label for an Iroh relay URL.
func (d *Controller) FormatIrohRelayDisplay(rawURL string) string {
	relays, _ := d.PersonalIrohRelaysSnapshot()
	return meshconn.FormatIrohRelayLabel(rawURL, relays)
}

// ApplyPersonalIrohRelaysToClient gives the app's link endpoint the relays
// from preferences and the server draft.
func (d *Controller) ApplyPersonalIrohRelaysToClient() {
	relays, disableDef := d.PersonalIrohRelaysSnapshot()
	draft := d.host.LocalServerSnapshot().Draft
	meshconn.SetClientLinkRelays(meshconn.EffectiveIrohRelayDialCSV(relays, draft.IrohRelayURL), draft.IrohDisablePublicDiscovery, disableDef)
}

// AdoptServerIrohRelaysIfPrefsEmpty imports server relay config into empty local preferences once.
func (d *Controller) AdoptServerIrohRelaysIfPrefsEmpty(st kongproto.ServerSettings) {
	if d.host.Gateway() != nil && !d.host.MeshProfileLoaded() {
		return
	}
	prefs := d.host.Prefs()
	if prefs.Network.IrohRelaysUpdatedAtUnix > 0 || len(prefs.Network.IrohRelays) > 0 || prefs.Network.IrohDisableDefaultRelays {
		return
	}
	relays, _, err := meshconn.NormalizeCustomIrohRelays(st.IrohRelays, st.IrohRelayURL)
	if err != nil || (len(relays) == 0 && !st.IrohDisableDefaultRelays) {
		return
	}
	prefs.Network.IrohRelays = relays
	prefs.Network.IrohDisableDefaultRelays = st.IrohDisableDefaultRelays
	d.host.PreferencesChanged()
}

// SyncPersonalIrohRelaysToServer pushes personal relay settings to the connected local desktop daemon.
func (d *Controller) SyncPersonalIrohRelaysToServer() {
	snap := d.host.LocalServerSnapshot()
	if !kit.PlatformDesktop || !snap.DraftReady {
		return
	}
	prefs := d.host.Prefs()
	if prefs.Network.IrohRelaysUpdatedAtUnix == 0 && len(prefs.Network.IrohRelays) == 0 &&
		!prefs.Network.IrohDisableDefaultRelays {
		return
	}
	wantRelays := append([]kongproto.CustomIrohRelay(nil), prefs.Network.IrohRelays...)
	wantCSV := meshconn.EffectiveIrohRelayCSV(wantRelays, "")
	wantDisableDef := prefs.Network.IrohDisableDefaultRelays

	if !slices.Equal(snap.Draft.IrohRelays, wantRelays) ||
		strings.TrimSpace(snap.Draft.IrohRelayURL) != wantCSV ||
		snap.Draft.IrohDisableDefaultRelays != wantDisableDef {
		d.host.UpdateLocalServerDraft(func(draft *kongproto.ServerSettings) {
			draft.IrohRelays = wantRelays
			draft.IrohRelayURL = wantCSV
			draft.IrohDisableDefaultRelays = wantDisableDef
		})
	}
	if !snap.Ops.Connected || d.host.Gateway() == nil || snap.Ops.Connecting || snap.Ops.Stopping {
		return
	}
	cur := snap.Status.Settings
	if slices.Equal(cur.IrohRelays, wantRelays) &&
		strings.TrimSpace(cur.IrohRelayURL) == wantCSV &&
		cur.IrohDisableDefaultRelays == wantDisableDef {
		return
	}
	d.host.ApplyServerSettings()
}

// CommitPersonalIrohRelays normalizes and persists the personal Iroh relay list.
func (d *Controller) CommitPersonalIrohRelays(relays []kongproto.CustomIrohRelay, disableDefaultRelays bool) error {
	norm, csv, err := meshconn.NormalizeCustomIrohRelays(relays, "")
	if err != nil {
		return err
	}
	prefs := d.host.Prefs()
	nowUnix := time.Now().Unix()
	if nowUnix <= prefs.Network.IrohRelaysUpdatedAtUnix {
		nowUnix = prefs.Network.IrohRelaysUpdatedAtUnix + 1
	}
	prefs.Network.IrohRelays = norm
	prefs.Network.IrohDisableDefaultRelays = disableDefaultRelays
	prefs.Network.IrohRelaysUpdatedAtUnix = nowUnix
	d.host.PreferencesChanged()

	d.host.UpdateLocalServerDraft(func(draft *kongproto.ServerSettings) {
		draft.IrohRelays = append([]kongproto.CustomIrohRelay(nil), norm...)
		draft.IrohRelayURL = csv
		draft.IrohDisableDefaultRelays = disableDefaultRelays
	})
	d.ApplyPersonalIrohRelaysToClient()
	d.SyncPersonalIrohRelaysToServer()
	d.host.InvalidateAllWindows()
	return nil
}

// OpenAddPersonalIrohRelay opens the inline custom relay form in add mode.
func (d *Controller) OpenAddPersonalIrohRelay() {
	d.P2PDiag.P2PRelayEditorOpen = true
	d.P2PDiag.P2PRelayEditID = ""
	d.P2PDiag.P2PRelayDraftName = ""
	d.P2PDiag.P2PRelayDraftURL = ""
	d.P2PDiag.P2PRelayDraftToken = ""
	d.P2PDiag.P2PRelayDraftErr = ""
	d.P2PDiag.P2PRelayTesting = false
	d.P2PDiag.P2PRelayTestResult = nil
	d.host.InvalidateAllWindows()
}

// OpenEditPersonalIrohRelay opens the inline custom relay form for editing r.
func (d *Controller) OpenEditPersonalIrohRelay(r kongproto.CustomIrohRelay) {
	d.P2PDiag.P2PRelayEditorOpen = true
	d.P2PDiag.P2PRelayEditID = r.ID
	d.P2PDiag.P2PRelayDraftName = r.Name
	d.P2PDiag.P2PRelayDraftURL = r.URL
	d.P2PDiag.P2PRelayDraftToken = r.Token
	d.P2PDiag.P2PRelayDraftErr = ""
	d.P2PDiag.P2PRelayTesting = false
	d.P2PDiag.P2PRelayTestResult = nil
	d.host.InvalidateAllWindows()
}

// ClosePersonalIrohRelayEditor dismisses the inline custom relay form.
func (d *Controller) ClosePersonalIrohRelayEditor() {
	d.P2PDiag.P2PRelayEditorOpen = false
	d.P2PDiag.P2PRelayEditID = ""
	d.P2PDiag.P2PRelayDraftName = ""
	d.P2PDiag.P2PRelayDraftURL = ""
	d.P2PDiag.P2PRelayDraftToken = ""
	d.P2PDiag.P2PRelayDraftErr = ""
	d.P2PDiag.P2PRelayTesting = false
	d.P2PDiag.P2PRelayTestResult = nil
	d.host.InvalidateAllWindows()
}

// SavePersonalIrohRelayDraft validates and saves the current custom relay draft.
func (d *Controller) SavePersonalIrohRelayDraft() {
	normURL, err := meshconn.ValidateIrohRelayURL(d.P2PDiag.P2PRelayDraftURL)
	if err != nil {
		d.P2PDiag.P2PRelayDraftErr = err.Error()
		d.host.InvalidateAllWindows()
		return
	}
	name := strings.TrimSpace(d.P2PDiag.P2PRelayDraftName)
	token := strings.TrimSpace(d.P2PDiag.P2PRelayDraftToken)
	relays, disableDef := d.PersonalIrohRelaysSnapshot()
	if d.P2PDiag.P2PRelayEditID != "" {
		updated := false
		for i := range relays {
			if relays[i].ID == d.P2PDiag.P2PRelayEditID {
				relays[i].Name = name
				relays[i].URL = normURL
				relays[i].Token = token
				updated = true
				break
			}
		}
		if !updated {
			relays = append(relays, kongproto.CustomIrohRelay{
				Name:    name,
				URL:     normURL,
				Token:   token,
				Enabled: true,
			})
		}
	} else {
		relays = append(relays, kongproto.CustomIrohRelay{
			Name:    name,
			URL:     normURL,
			Token:   token,
			Enabled: true,
		})
	}
	if cErr := d.CommitPersonalIrohRelays(relays, disableDef); cErr != nil {
		d.P2PDiag.P2PRelayDraftErr = cErr.Error()
		d.host.InvalidateAllWindows()
		return
	}
	d.ClosePersonalIrohRelayEditor()
}

// TogglePersonalIrohRelay enables or disables one custom relay by ID.
func (d *Controller) TogglePersonalIrohRelay(id string, enabled bool) {
	relays, disableDef := d.PersonalIrohRelaysSnapshot()
	changed := false
	for i := range relays {
		if relays[i].ID == id && relays[i].Enabled != enabled {
			relays[i].Enabled = enabled
			changed = true
			break
		}
	}
	if !changed {
		return
	}
	_ = d.CommitPersonalIrohRelays(relays, disableDef)
}

// DeletePersonalIrohRelay removes one custom relay by ID.
func (d *Controller) DeletePersonalIrohRelay(id string) {
	relays, disableDef := d.PersonalIrohRelaysSnapshot()
	next := make([]kongproto.CustomIrohRelay, 0, len(relays))
	for _, r := range relays {
		if r.ID != id {
			next = append(next, r)
		}
	}
	if len(next) == len(relays) {
		return
	}
	if d.P2PDiag.P2PRelayEditID == id {
		d.ClosePersonalIrohRelayEditor()
	}
	if len(next) == 0 {
		disableDef = false
	}
	_ = d.CommitPersonalIrohRelays(next, disableDef)
}

// SetPersonalIrohMergeGlobal sets whether default relays remain enabled alongside custom relays.
func (d *Controller) SetPersonalIrohMergeGlobal(mergeGlobal bool) {
	relays, disableDef := d.PersonalIrohRelaysSnapshot()
	wantDisable := !mergeGlobal
	if disableDef == wantDisable {
		return
	}
	_ = d.CommitPersonalIrohRelays(relays, wantDisable)
}

// TestPersonalIrohRelayDraftAsync tests reachability of the draft custom relay URL.
func (d *Controller) TestPersonalIrohRelayDraftAsync() {
	if d.P2PDiag.P2PRelayTesting {
		return
	}
	normURL, err := meshconn.ValidateIrohRelayURL(d.P2PDiag.P2PRelayDraftURL)
	if err != nil {
		d.P2PDiag.P2PRelayDraftErr = err.Error()
		d.P2PDiag.P2PRelayTestResult = nil
		d.host.InvalidateAllWindows()
		return
	}
	d.P2PDiag.P2PRelayDraftErr = ""
	d.P2PDiag.P2PRelayTesting = true
	d.P2PDiag.P2PRelayTestResult = nil
	token := strings.TrimSpace(d.P2PDiag.P2PRelayDraftToken)
	d.host.InvalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		res := meshconn.ProbeSingleIrohRelayWithToken(ctx, normURL, token)
		cancel()
		apply := func() {
			d.P2PDiag.P2PRelayTesting = false
			cp := res
			d.P2PDiag.P2PRelayTestResult = &cp
			d.host.InvalidateAllWindows()
		}
		if d.host.RuntimeReady() {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

func (d *Controller) relayProbeForURL(rawURL string) (p2p.RelayProbeResult, bool) {
	targetHost := meshconn.FormatIrohRelayHost(rawURL)
	if targetHost == "" {
		return p2p.RelayProbeResult{}, false
	}
	for _, pr := range d.P2PDiag.P2PProbe.RelayProbes {
		if strings.EqualFold(meshconn.FormatIrohRelayHost(pr.URL), targetHost) {
			return pr, true
		}
	}
	return p2p.RelayProbeResult{}, false
}

type personalIrohRelayRowOpts struct {
	KeyPrefix string
	Connected func() bool
	Relay     kongproto.CustomIrohRelay
	Disabled  bool
	ShowSep   bool
}

func (d *Controller) renderPersonalIrohRelayRow(p kit.Palette, o personalIrohRelayRowOpts) {
	tx := d.host.Tx()

	r := o.Relay
	keyPrefix, disabled := o.KeyPrefix, o.Disabled
	if o.ShowSep {
		ui.Box().Style(s.Width(s.Fill), s.Height(1), s.Background(s.Palette.Text.Alpha(.07)))
	}
	host := live.Of(func() string { return meshconn.FormatIrohRelayHost(r.URL) })
	title := live.Of(func() string {
		title := strings.TrimSpace(r.Name)
		if title == "" {
			title = host()
		}
		return title
	})
	isActive := live.Of(func() bool { return r.Enabled && o.Connected() })
	pr, probed := live.Two(func() (p2p.RelayProbeResult, bool) { return d.relayProbeForURL(r.URL) })
	dotColor := live.Of(func() s.Color {
		dotColor := p.Muted.Alpha(.45)
		switch {
		case !r.Enabled:
			dotColor = p.Muted.Alpha(.30)
		case probed():
			if pr().Reachable {
				switch {
				case pr().RTTMs < 100:
					dotColor = p.Success
				case pr().RTTMs < 250:
					dotColor = p.Warning
				default:
					dotColor = p.Danger
				}
			} else {
				dotColor = p.Danger
			}
		case isActive():
			dotColor = p.Success
		}
		return dotColor
	})
	rttText := live.Of(func() string {
		rttText := ""
		if !r.Enabled {
		} else if probed() {
			if pr().Reachable {
				rttText = fmt.Sprintf("%d ms", pr().RTTMs)
			} else {
				rttText = tx.ServerP2PProbeRelayUnreachable()
			}
		}
		return rttText
	})
	rttColor := live.Of(func() s.Color {
		rttColor := p.Muted
		if !r.Enabled {
		} else if probed() {
			if pr().Reachable {
				switch {
				case pr().RTTMs < 100:
					rttColor = p.Success
				case pr().RTTMs < 250:
					rttColor = p.Warning
				default:
					rttColor = p.Danger
				}
			} else {
				rttColor = p.Danger
			}
		}
		return rttColor
	})

	ui.Row().Key(keyPrefix+"-relay-item-"+r.ID).Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
		kit.RenderStatusDot(7, dotColor)
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(2)).Children(func() {
			ui.Row().Style(s.Gap(6), s.Align(s.Center)).Children(func() {
				ui.Text(title).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightStrong), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"))
				live.Show(isActive, func() {
					ui.Box().Style(s.Height(16), s.Padding(0, 5), s.Radius(4), s.Background(p.Accent.Alpha(.16)), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
						ui.Text(tx.ServerP2PDiagConnectedTag()).Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightStrong), s.TextColor(p.Accent), s.SingleLine(true))
					})
				})
				if strings.TrimSpace(r.Token) != "" {
					ui.Box().Style(s.Height(16), s.Padding(0, 5), s.Radius(4), s.Background(p.Success.Alpha(.14)), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
						ui.Text(tx.ServerIrohRelayTokenTag()).Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightStrong), s.TextColor(p.Success), s.SingleLine(true))
					})
				}
				if !r.Enabled {
					ui.Box().Style(s.Height(16), s.Padding(0, 5), s.Radius(4), s.Background(s.Palette.Text.Alpha(.08)), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true)).Children(func() {
						ui.Text(tx.ServerIrohRelayDisabledTag()).Style(s.FontSize(kit.FontMicro), s.FontWeight(kit.WeightStrong), s.TextColor(p.Muted), s.SingleLine(true))
					})
				}
			})
			ui.Text(r.URL).Style(s.FontSize(kit.FontCaption), live.Style(func() s.Attr { return s.Font(d.host.MonoFontFamily()) }), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"))
		})
		live.Show(func() bool { return rttText() != "" }, func() {
			ui.Text(rttText).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightStrong), live.Style(func() s.Attr { return s.Font(d.host.MonoFontFamily()) }), s.TextColor(rttColor), s.SingleLine(true), s.NoShrink(true))
		})
		kit.SettingsButton(keyPrefix+"-relay-edit-"+r.ID, p, tx.ServerIrohRelayEdit()).
			Style(s.Height(24)).
			Disabled(disabled).
			OnClick(func() { d.OpenEditPersonalIrohRelay(r) })
		kit.SettingsButton(keyPrefix+"-relay-del-"+r.ID, p, tx.ServerIrohRelayDelete()).
			Style(s.Height(24)).
			Disabled(disabled).
			OnClick(func() { d.DeletePersonalIrohRelay(r.ID) })
		enabledVal := live.Copy(func() bool { return r.Enabled })
		kit.SettingsSwitch(enabledVal).Key(keyPrefix + "-relay-toggle-" + r.ID).
			Label(title).
			Disabled(disabled).
			OnChange(func() { d.TogglePersonalIrohRelay(r.ID, enabledVal.Get()) })
	})
}

func (d *Controller) renderPersonalIrohRelayEditor(p kit.Palette, trackColor s.Color, keyPrefix string, disabled func() bool) {
	tx := d.host.Tx()
	ui.Column().Key(keyPrefix+"-relay-editor").Style(s.Width(s.Fill), s.Padding(10, 12), s.Radius(10), s.Background(trackColor), s.BorderWidth(1), s.BorderColor(p.Accent.Alpha(.30)), s.Gap(8)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(tx.ServerIrohRelayNameLabel()).Style(s.Width(64), s.NoShrink(true), s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.SingleLine(true))
			kit.SettingsTextField(keyPrefix+"-relay-draft-name", live.Field(func() *string { return &d.P2PDiag.P2PRelayDraftName }), tx.ServerIrohRelayNameLabel(), tx.ServerIrohRelayNamePlaceholder(), 0).
				OnSubmit(d.SavePersonalIrohRelayDraft).
				Style(s.Grow(1), s.MinWidth(0)).
				Disabled(disabled)
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(tx.ServerIrohRelayURLLabel()).Style(s.Width(64), s.NoShrink(true), s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.SingleLine(true))
			kit.SettingsTextField(keyPrefix+"-relay-draft-url", live.Field(func() *string { return &d.P2PDiag.P2PRelayDraftURL }), tx.ServerIrohRelayURLLabel(), tx.ServerIrohRelayURLPlaceholder(), 0).
				OnSubmit(d.SavePersonalIrohRelayDraft).
				Style(s.Grow(1), s.MinWidth(0)).
				Disabled(disabled).
				OnChange(func() {
					d.P2PDiag.P2PRelayDraftErr = ""
					d.P2PDiag.P2PRelayTestResult = nil
				})
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(tx.ServerIrohRelayTokenLabel()).Style(s.Width(64), s.NoShrink(true), s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.SingleLine(true))
			kit.SettingsTextField(keyPrefix+"-relay-draft-token", live.Field(func() *string { return &d.P2PDiag.P2PRelayDraftToken }), tx.ServerIrohRelayTokenLabel(), tx.ServerIrohRelayTokenPlaceholder(), 0).
				OnSubmit(d.SavePersonalIrohRelayDraft).
				Style(s.Grow(1), s.MinWidth(0)).
				Disabled(disabled).
				OnChange(func() {
					d.P2PDiag.P2PRelayTestResult = nil
				})
		})
		live.View(func() {
			if live.Read(func() bool { return d.P2PDiag.P2PRelayDraftErr != "" }) {
				ui.Text(live.Of(func() string { return d.P2PDiag.P2PRelayDraftErr })).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Danger)).Selectable()
			} else if res := live.Read(func() *p2p.RelayProbeResult { return d.P2PDiag.P2PRelayTestResult }); res != nil {
				live.Show(func() bool { return res.Reachable }, func() {
					ui.Text(live.Of(func() string { return tx.ServerIrohRelayTestOKFmt(strconv.FormatInt(res.RTTMs, 10)) })).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Success))
				}, func() {
					reason := live.Of(func() string {
						reason := res.Error
						if reason == "" {
							reason = tx.ServerP2PProbeRelayUnreachable()
						}
						return reason
					})
					ui.Text(live.Of(func() string { return tx.ServerIrohRelayTestFailFmt(reason()) })).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Danger)).Selectable()
				})
			}
		})
		ui.Row().Style(s.Width(s.Fill), s.Gap(8), s.Align(s.Center)).Children(func() {
			testLbl := live.Of(func() string {
				if d.P2PDiag.P2PRelayTesting {
					return tx.ServerIrohRelayTesting()
				}
				return tx.ServerIrohRelayTest()
			})
			live.View(func() {
				kit.SettingsButton(keyPrefix+"-relay-test", p, live.Read(testLbl)).
					Style(s.Height(26)).
					Disabled(live.Of(func() bool { return disabled() || d.P2PDiag.P2PRelayTesting })).
					OnClick(d.TestPersonalIrohRelayDraftAsync)
			})
			ui.Box().Style(s.Grow(1))
			kit.SettingsButton(keyPrefix+"-relay-cancel", p, tx.ServerIrohRelayCancel()).
				Style(s.Height(26)).
				OnClick(d.ClosePersonalIrohRelayEditor)
			kit.SettingsPrimaryButton(keyPrefix+"-relay-save", p, tx.ServerRelaySave()).
				Style(s.Height(26)).
				Disabled(disabled).
				OnClick(d.SavePersonalIrohRelayDraft)
		})
	})
}

// connectedRelayHosts is the lowercased hosts of the connected relays.
func connectedRelayHosts(relays []kongproto.IrohRelayStatus) map[string]bool {
	out := make(map[string]bool, len(relays))
	for _, r := range relays {
		if r.Connected {
			out[strings.ToLower(meshconn.FormatIrohRelayHost(r.URL))] = true
		}
	}
	return out
}
