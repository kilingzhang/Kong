package main

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
	"kong/internal/transport/p2p"
	"kong/internal/ui/kit"
)

func (a *app) personalIrohRelaysSnapshot() ([]kongproto.CustomIrohRelay, bool) {
	if len(a.prefs.Network.IrohRelays) > 0 || a.prefs.Network.IrohRelaysUpdatedAtUnix > 0 {
		return append([]kongproto.CustomIrohRelay(nil), a.prefs.Network.IrohRelays...), a.prefs.Network.IrohDisableDefaultRelays
	}
	tryDraft := func(draft kongproto.ServerSettings) ([]kongproto.CustomIrohRelay, bool, bool) {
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
	if sid := a.effectiveSettingsTarget(); sid != localServerID {
		if r := a.remoteDeviceSettings(sid); r != nil {
			if relays, disableDef, ok := tryDraft(r.formState.draft); ok {
				return relays, disableDef
			}
		}
	}
	if relays, disableDef, ok := tryDraft(a.server.prefsSync.draft); ok {
		return relays, disableDef
	}
	return nil, a.prefs.Network.IrohDisableDefaultRelays
}

func (a *app) formatIrohRelayDisplay(rawURL string) string {
	relays, _ := a.personalIrohRelaysSnapshot()
	return meshconn.FormatIrohRelayLabel(rawURL, relays)
}

func (a *app) applyPersonalIrohRelaysToClient() {
	relays, disableDef := a.personalIrohRelaysSnapshot()
	effCSV := meshconn.EffectiveIrohRelayDialCSV(relays, a.server.prefsSync.draft.IrohRelayURL)
	meshconn.SetSharedIrohClientOptions(effCSV, a.server.prefsSync.draft.IrohDisablePublicDiscovery, disableDef)
}

// adoptServerIrohRelaysIfPrefsEmpty performs a one-time migration from an
// existing desktop kongd settings.json when preferences.json has never stored
// personal Iroh relays yet.
func (a *app) adoptServerIrohRelaysIfPrefsEmpty(st kongproto.ServerSettings) {
	if a.gateway() != nil {
		a.gw.mu.RLock()
		loaded := a.gw.meshProfileLoaded
		a.gw.mu.RUnlock()
		if !loaded {
			return
		}
	}
	if a.prefs.Network.IrohRelaysUpdatedAtUnix > 0 || len(a.prefs.Network.IrohRelays) > 0 || a.prefs.Network.IrohDisableDefaultRelays {
		return
	}
	relays, _, err := meshconn.NormalizeCustomIrohRelays(st.IrohRelays, st.IrohRelayURL)
	if err != nil || (len(relays) == 0 && !st.IrohDisableDefaultRelays) {
		return
	}
	a.prefs.Network.IrohRelays = relays
	a.prefs.Network.IrohDisableDefaultRelays = st.IrohDisableDefaultRelays
	a.preferencesChanged()
}

// syncPersonalIrohRelaysToServer applies this device's personal Iroh relay list
// to its local desktop kongd daemon when running on desktop.
func (a *app) syncPersonalIrohRelaysToServer() {
	if !kit.PlatformDesktop || !a.server.prefsSync.draftReady {
		return
	}
	if a.prefs.Network.IrohRelaysUpdatedAtUnix == 0 && len(a.prefs.Network.IrohRelays) == 0 && !a.prefs.Network.IrohDisableDefaultRelays {
		return
	}
	wantRelays := append([]kongproto.CustomIrohRelay(nil), a.prefs.Network.IrohRelays...)
	wantCSV := meshconn.EffectiveIrohRelayCSV(wantRelays, "")
	wantDisableDef := a.prefs.Network.IrohDisableDefaultRelays

	if !slices.Equal(a.server.prefsSync.draft.IrohRelays, wantRelays) ||
		strings.TrimSpace(a.server.prefsSync.draft.IrohRelayURL) != wantCSV ||
		a.server.prefsSync.draft.IrohDisableDefaultRelays != wantDisableDef {
		a.server.prefsSync.draft.IrohRelays = wantRelays
		a.server.prefsSync.draft.IrohRelayURL = wantCSV
		a.server.prefsSync.draft.IrohDisableDefaultRelays = wantDisableDef
	}
	if !a.server.connected || a.gateway() == nil ||
		a.server.connecting || a.server.confirmModal.stopping || a.server.connLife.stopRequested {
		return
	}
	cur := a.server.status.Settings
	if slices.Equal(cur.IrohRelays, wantRelays) &&
		strings.TrimSpace(cur.IrohRelayURL) == wantCSV &&
		cur.IrohDisableDefaultRelays == wantDisableDef {
		return
	}
	a.applyServerSettings()
}

func (a *app) commitPersonalIrohRelays(relays []kongproto.CustomIrohRelay, disableDefaultRelays bool) error {
	norm, csv, err := meshconn.NormalizeCustomIrohRelays(relays, "")
	if err != nil {
		return err
	}
	nowUnix := time.Now().Unix()
	if nowUnix <= a.prefs.Network.IrohRelaysUpdatedAtUnix {
		nowUnix = a.prefs.Network.IrohRelaysUpdatedAtUnix + 1
	}
	a.prefs.Network.IrohRelays = norm
	a.prefs.Network.IrohDisableDefaultRelays = disableDefaultRelays
	a.prefs.Network.IrohRelaysUpdatedAtUnix = nowUnix
	a.preferencesChanged()

	a.server.prefsSync.draft.IrohRelays = append([]kongproto.CustomIrohRelay(nil), norm...)
	a.server.prefsSync.draft.IrohRelayURL = csv
	a.server.prefsSync.draft.IrohDisableDefaultRelays = disableDefaultRelays
	a.applyPersonalIrohRelaysToClient()
	a.syncPersonalIrohRelaysToServer()
	a.invalidateAllWindows()
	return nil
}

func (a *app) openAddPersonalIrohRelay() {
	s := &a.server
	s.p2pDiag.p2pRelayEditorOpen = true
	s.p2pDiag.p2pRelayEditID = ""
	s.p2pDiag.p2pRelayDraftName = ""
	s.p2pDiag.p2pRelayDraftURL = ""
	s.p2pDiag.p2pRelayDraftToken = ""
	s.p2pDiag.p2pRelayDraftErr = ""
	s.p2pDiag.p2pRelayTesting = false
	s.p2pDiag.p2pRelayTestResult = nil
	a.invalidateAllWindows()
}

func (a *app) openEditPersonalIrohRelay(r kongproto.CustomIrohRelay) {
	s := &a.server
	s.p2pDiag.p2pRelayEditorOpen = true
	s.p2pDiag.p2pRelayEditID = r.ID
	s.p2pDiag.p2pRelayDraftName = r.Name
	s.p2pDiag.p2pRelayDraftURL = r.URL
	s.p2pDiag.p2pRelayDraftToken = r.Token
	s.p2pDiag.p2pRelayDraftErr = ""
	s.p2pDiag.p2pRelayTesting = false
	s.p2pDiag.p2pRelayTestResult = nil
	a.invalidateAllWindows()
}

func (a *app) closePersonalIrohRelayEditor() {
	s := &a.server
	s.p2pDiag.p2pRelayEditorOpen = false
	s.p2pDiag.p2pRelayEditID = ""
	s.p2pDiag.p2pRelayDraftName = ""
	s.p2pDiag.p2pRelayDraftURL = ""
	s.p2pDiag.p2pRelayDraftToken = ""
	s.p2pDiag.p2pRelayDraftErr = ""
	s.p2pDiag.p2pRelayTesting = false
	s.p2pDiag.p2pRelayTestResult = nil
	a.invalidateAllWindows()
}

func (a *app) savePersonalIrohRelayDraft() {
	s := &a.server
	normURL, err := meshconn.ValidateIrohRelayURL(s.p2pDiag.p2pRelayDraftURL)
	if err != nil {
		s.p2pDiag.p2pRelayDraftErr = err.Error()
		a.invalidateAllWindows()
		return
	}
	name := strings.TrimSpace(s.p2pDiag.p2pRelayDraftName)
	token := strings.TrimSpace(s.p2pDiag.p2pRelayDraftToken)
	relays, disableDef := a.personalIrohRelaysSnapshot()
	if s.p2pDiag.p2pRelayEditID != "" {
		updated := false
		for i := range relays {
			if relays[i].ID == s.p2pDiag.p2pRelayEditID {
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
	if cErr := a.commitPersonalIrohRelays(relays, disableDef); cErr != nil {
		s.p2pDiag.p2pRelayDraftErr = cErr.Error()
		a.invalidateAllWindows()
		return
	}
	a.closePersonalIrohRelayEditor()
}

func (a *app) togglePersonalIrohRelay(id string, enabled bool) {
	relays, disableDef := a.personalIrohRelaysSnapshot()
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
	_ = a.commitPersonalIrohRelays(relays, disableDef)
}

func (a *app) deletePersonalIrohRelay(id string) {
	relays, disableDef := a.personalIrohRelaysSnapshot()
	next := make([]kongproto.CustomIrohRelay, 0, len(relays))
	for _, r := range relays {
		if r.ID != id {
			next = append(next, r)
		}
	}
	if len(next) == len(relays) {
		return
	}
	if a.server.p2pDiag.p2pRelayEditID == id {
		a.closePersonalIrohRelayEditor()
	}
	// If no personal relays remain, re-enable default global relays so the user
	// cannot accidentally strand themselves with zero relays.
	if len(next) == 0 {
		disableDef = false
	}
	_ = a.commitPersonalIrohRelays(next, disableDef)
}

func (a *app) setPersonalIrohMergeGlobal(mergeGlobal bool) {
	relays, disableDef := a.personalIrohRelaysSnapshot()
	wantDisable := !mergeGlobal
	if disableDef == wantDisable {
		return
	}
	_ = a.commitPersonalIrohRelays(relays, wantDisable)
}

func (a *app) testPersonalIrohRelayDraftAsync() {
	s := &a.server
	if s.p2pDiag.p2pRelayTesting {
		return
	}
	normURL, err := meshconn.ValidateIrohRelayURL(s.p2pDiag.p2pRelayDraftURL)
	if err != nil {
		s.p2pDiag.p2pRelayDraftErr = err.Error()
		s.p2pDiag.p2pRelayTestResult = nil
		a.invalidateAllWindows()
		return
	}
	s.p2pDiag.p2pRelayDraftErr = ""
	s.p2pDiag.p2pRelayTesting = true
	s.p2pDiag.p2pRelayTestResult = nil
	token := strings.TrimSpace(s.p2pDiag.p2pRelayDraftToken)
	a.invalidateAllWindows()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		res := meshconn.ProbeSingleIrohRelayWithToken(ctx, normURL, token)
		cancel()
		apply := func() {
			s.p2pDiag.p2pRelayTesting = false
			cp := res
			s.p2pDiag.p2pRelayTestResult = &cp
			a.invalidateAllWindows()
		}
		if a.winLifecycle.runtimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	}()
}

func (a *app) relayProbeForURL(rawURL string) (p2p.RelayProbeResult, bool) {
	targetHost := meshconn.FormatIrohRelayHost(rawURL)
	if targetHost == "" {
		return p2p.RelayProbeResult{}, false
	}
	for _, pr := range a.server.p2pDiag.p2pProbe.RelayProbes {
		if strings.EqualFold(meshconn.FormatIrohRelayHost(pr.URL), targetHost) {
			return pr, true
		}
	}
	return p2p.RelayProbeResult{}, false
}

func (a *app) renderPersonalIrohRelayRow(c *ui.Context, p kit.Palette, keyPrefix, activeHost string, relay kongproto.CustomIrohRelay, disabled, showSep bool) {
	tx := a.tx(c)
	t := c.Theme()
	r := relay
	if showSep {
		ui.Box(c).FillWidth().Height(1).Background(t.Text.Alpha(.07))
	}
	host := meshconn.FormatIrohRelayHost(r.URL)
	title := strings.TrimSpace(r.Name)
	if title == "" {
		title = host
	}
	isActive := r.Enabled && activeHost != "" && strings.EqualFold(host, activeHost)
	pr, probed := a.relayProbeForURL(r.URL)
	dotColor := p.Muted.Alpha(.45)
	rttText := ""
	rttColor := p.Muted
	if !r.Enabled {
		dotColor = p.Muted.Alpha(.30)
	} else if probed {
		if pr.Reachable {
			rttText = fmt.Sprintf("%d ms", pr.RTTMs)
			switch {
			case pr.RTTMs < 100:
				dotColor = p.Success
				rttColor = p.Success
			case pr.RTTMs < 250:
				dotColor = p.Warning
				rttColor = p.Warning
			default:
				dotColor = p.Danger
				rttColor = p.Danger
			}
		} else {
			dotColor = p.Danger
			rttText = tx.ServerP2PProbeRelayUnreachable()
			rttColor = p.Danger
		}
	} else if isActive {
		dotColor = p.Success
	}

	ui.Row(c.Key(keyPrefix + "-relay-item-" + r.ID)).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Size(7, 7).Radius(3.5).Background(dotColor).Shrink(0)
		ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, title).FontSize(12.5).FontWeight(600).TextColor(p.Text).SingleLine().Ellipsis("…")
				if isActive {
					ui.Box(c).Height(16).Padding(0, 5).Radius(4).Background(p.Accent.Alpha(.16)).Center().Shrink(0).Children(func() {
						ui.Text(c, tx.ServerP2PDiagActiveTag()).FontSize(10).FontWeight(600).TextColor(p.Accent).SingleLine()
					})
				}
				if strings.TrimSpace(r.Token) != "" {
					ui.Box(c).Height(16).Padding(0, 5).Radius(4).Background(p.Success.Alpha(.14)).Center().Shrink(0).Children(func() {
						ui.Text(c, tx.ServerIrohRelayTokenTag()).FontSize(10).FontWeight(600).TextColor(p.Success).SingleLine()
					})
				}
				if !r.Enabled {
					ui.Box(c).Height(16).Padding(0, 5).Radius(4).Background(t.Text.Alpha(.08)).Center().Shrink(0).Children(func() {
						ui.Text(c, tx.ServerIrohRelayDisabledTag()).FontSize(10).FontWeight(600).TextColor(p.Muted).SingleLine()
					})
				}
			})
			ui.Text(c, r.URL).FontSize(10.5).Font(a.monoFontFamily()).TextColor(p.Muted).SingleLine().Ellipsis("…")
		})
		if rttText != "" {
			ui.Text(c, rttText).FontSize(11.5).FontWeight(600).Font(a.monoFontFamily()).TextColor(rttColor).SingleLine().Shrink(0)
		}
		kit.SettingsButton(c, keyPrefix+"-relay-edit-"+r.ID, p, tx.ServerIrohRelayEdit()).
			Height(24).
			Disabled(disabled).
			OnClick(func() { a.openEditPersonalIrohRelay(r) })
		kit.SettingsButton(c, keyPrefix+"-relay-del-"+r.ID, p, tx.ServerIrohRelayDelete()).
			Height(24).
			Disabled(disabled).
			OnClick(func() { a.deletePersonalIrohRelay(r.ID) })
		enabledVal := r.Enabled
		kit.SettingsSwitchKeyed(c.Key(keyPrefix+"-relay-toggle-"+r.ID), &enabledVal).
			Label(title).
			Disabled(disabled).
			OnChange(func() { a.togglePersonalIrohRelay(r.ID, enabledVal) })
	})
}

func (a *app) renderPersonalIrohRelayEditor(c *ui.Context, p kit.Palette, trackColor ui.Color, keyPrefix string, disabled bool) {
	tx := a.tx(c)
	s := &a.server
	ui.Column(c.Key(keyPrefix+"-relay-editor")).FillWidth().Padding(10, 12).Radius(10).
		Background(trackColor).Border(1, p.Accent.Alpha(.30)).Gap(8).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.ServerIrohRelayNameLabel()).Width(64).Shrink(0).FontSize(12).TextColor(p.Muted).SingleLine()
			kit.SettingsTextField(c, keyPrefix+"-relay-draft-name", &s.p2pDiag.p2pRelayDraftName, tx.ServerIrohRelayNameLabel(), tx.ServerIrohRelayNamePlaceholder(), 0).
				Grow(1).MinWidth(0).
				Disabled(disabled).
				OnSubmit(a.savePersonalIrohRelayDraft)
		})
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.ServerIrohRelayURLLabel()).Width(64).Shrink(0).FontSize(12).TextColor(p.Muted).SingleLine()
			kit.SettingsTextField(c, keyPrefix+"-relay-draft-url", &s.p2pDiag.p2pRelayDraftURL, tx.ServerIrohRelayURLLabel(), tx.ServerIrohRelayURLPlaceholder(), 0).
				Grow(1).MinWidth(0).
				Disabled(disabled).
				OnChange(func() {
					s.p2pDiag.p2pRelayDraftErr = ""
					s.p2pDiag.p2pRelayTestResult = nil
				}).
				OnSubmit(a.savePersonalIrohRelayDraft)
		})
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.ServerIrohRelayTokenLabel()).Width(64).Shrink(0).FontSize(12).TextColor(p.Muted).SingleLine()
			kit.SettingsTextField(c, keyPrefix+"-relay-draft-token", &s.p2pDiag.p2pRelayDraftToken, tx.ServerIrohRelayTokenLabel(), tx.ServerIrohRelayTokenPlaceholder(), 0).
				Grow(1).MinWidth(0).
				Disabled(disabled).
				OnChange(func() {
					s.p2pDiag.p2pRelayTestResult = nil
				}).
				OnSubmit(a.savePersonalIrohRelayDraft)
		})
		if s.p2pDiag.p2pRelayDraftErr != "" {
			ui.Text(c, s.p2pDiag.p2pRelayDraftErr).FontSize(11.5).TextColor(p.Danger).Selectable()
		} else if res := s.p2pDiag.p2pRelayTestResult; res != nil {
			if res.Reachable {
				ui.Text(c, tx.ServerIrohRelayTestOKFmt(strconv.FormatInt(res.RTTMs, 10))).FontSize(11.5).TextColor(p.Success)
			} else {
				reason := res.Error
				if reason == "" {
					reason = tx.ServerP2PProbeRelayUnreachable()
				}
				ui.Text(c, tx.ServerIrohRelayTestFailFmt(reason)).FontSize(11.5).TextColor(p.Danger).Selectable()
			}
		}
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			testLbl := tx.ServerIrohRelayTest()
			if s.p2pDiag.p2pRelayTesting {
				testLbl = tx.ServerIrohRelayTesting()
			}
			kit.SettingsButton(c, keyPrefix+"-relay-test", p, testLbl).
				Height(26).
				Disabled(disabled || s.p2pDiag.p2pRelayTesting).
				OnClick(a.testPersonalIrohRelayDraftAsync)
			ui.Box(c).Grow(1)
			kit.SettingsButton(c, keyPrefix+"-relay-cancel", p, tx.ServerIrohRelayCancel()).
				Height(26).
				OnClick(a.closePersonalIrohRelayEditor)
			kit.SettingsPrimaryButton(c, keyPrefix+"-relay-save", p, tx.ServerRelaySave()).
				Height(26).
				Disabled(disabled).
				OnClick(a.savePersonalIrohRelayDraft)
		})
	})
}

func (a *app) renderPersonalIrohRelaysSection(c *ui.Context, p kit.Palette, keyPrefix string, disabled bool) {
	tx := a.tx(c)
	t := c.Theme()
	s := &a.server
	_, _, _, _, _, trackColor, _, _ := kit.SettingsSurfacesFor(t)
	relays, disableDef := a.personalIrohRelaysSnapshot()
	probe := a.effectiveP2PProbeSnapshot()
	activeHost := strings.ToLower(meshconn.FormatIrohRelayHost(probe.IrohRelayURL))
	services := c.Services()

	a.subsystems.cloudMesh.mu.Lock()
	cloudAvailable := a.subsystems.cloudMesh.status.State == "available"
	a.subsystems.cloudMesh.mu.Unlock()

	ui.Column(c.Key(keyPrefix+"-relay-section")).FillWidth().Gap(8).Padding(10, 0).Children(func() {
		// Section header + quick actions
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, tx.ServerIrohRelayLabel()).FontSize(13).TextColor(p.Text)
				ui.Text(c, tx.ServerIrohRelayDetail()).FontSize(11.5).TextColor(p.Muted)
			})
			if len(relays) > 0 {
				copyLbl := tx.ServerIrohRelayCopyAll()
				if time.Now().Before(s.p2pDiag.p2pRelaysCopiedUntil) {
					copyLbl = tx.ServerCopied()
				}
				kit.SettingsButton(c, keyPrefix+"-relay-copy-all", p, copyLbl).Height(26).OnClick(func() {
					csv := meshconn.EffectiveIrohRelayCSV(relays, "")
					if csv == "" {
						var all []string
						for _, r := range relays {
							all = append(all, r.URL)
						}
						csv = strings.Join(all, ", ")
					}
					services.WriteClipboard(csv)
					s.p2pDiag.p2pRelaysCopiedUntil = time.Now().Add(2 * time.Second)
					a.invalidateAllWindows()
				})
			}
			kit.SettingsButton(c, keyPrefix+"-relay-add", p, "+ "+tx.ServerIrohRelayAdd()).
				Height(26).
				Disabled(disabled).
				OnClick(a.openAddPersonalIrohRelay)
		})

		// Relay list
		if len(relays) == 0 && !s.p2pDiag.p2pRelayEditorOpen {
			ui.Text(c, tx.ServerIrohRelayEmpty()).FontSize(11.5).TextColor(p.Muted)
		} else if len(relays) > 0 {
			ui.Column(c.Key(keyPrefix+"-relay-list")).FillWidth().Padding(8, 10).Radius(10).
				Background(trackColor).Border(1, t.Text.Alpha(.08)).Gap(8).Children(func() {
				for idx, relay := range relays {
					a.renderPersonalIrohRelayRow(c, p, keyPrefix, activeHost, relay, disabled, idx > 0)
				}
			})
		}

		// Inline Add / Edit form
		if s.p2pDiag.p2pRelayEditorOpen {
			a.renderPersonalIrohRelayEditor(c, p, trackColor, keyPrefix, disabled)
		}

		// Merge with default global relays toggle (only meaningful when user has personal relays)
		if len(relays) > 0 {
			mergeGlobal := !disableDef
			kit.SettingsRow(c, p, tx.ServerIrohRelayMergeGlobalLabel(), tx.ServerIrohRelayMergeGlobalDetail(), func() {
				kit.SettingsSwitchKeyed(c.Key(keyPrefix+"-relay-merge-global"), &mergeGlobal).
					Label(tx.ServerIrohRelayMergeGlobalLabel()).
					Disabled(disabled).
					OnChange(func() { a.setPersonalIrohMergeGlobal(mergeGlobal) })
			})
		}

		// Subtle privacy & sync note
		syncNote := tx.ServerIrohRelaySyncLocal()
		if cloudAvailable {
			syncNote = tx.ServerIrohRelaySyncICloud()
		}
		ui.Text(c, syncNote).FontSize(11).TextColor(p.Muted)
	})
}
