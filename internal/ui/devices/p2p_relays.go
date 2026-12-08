package devices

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

// PersonalIrohRelaysSnapshot returns the user's configured custom Iroh relays and default-relay disable flag.
func (d *Controller) PersonalIrohRelaysSnapshot() ([]kongproto.CustomIrohRelay, bool) {
	relays, disableDef, _ := d.personalIrohConfigSnapshot()
	return relays, disableDef
}

// PersonalIrohFixedRelaySnapshot returns this machine's pinned Iroh home relay,
// or an empty string when automatic selection is active.
func (d *Controller) PersonalIrohFixedRelaySnapshot() string {
	_, _, fixed := d.personalIrohConfigSnapshot()
	return fixed
}

func (d *Controller) personalIrohConfigSnapshot() ([]kongproto.CustomIrohRelay, bool, string) {
	prefs := d.host.Prefs()
	fixed := strings.TrimSpace(prefs.Network.IrohFixedRelayURL)
	if sid := d.host.EffectiveSettingsTarget(); sid != localServerID {
		if r, ok := d.host.RemoteDeviceSnapshot(sid); ok {
			fixed = strings.TrimSpace(r.Draft.IrohFixedRelayURL)
		}
	} else if snap := d.host.LocalServerSnapshot(); snap.DraftReady {
		fixed = strings.TrimSpace(snap.Draft.IrohFixedRelayURL)
	}
	if len(prefs.Network.IrohRelays) > 0 || prefs.Network.IrohRelaysUpdatedAtUnix > 0 || prefs.Network.IrohFixedRelayURL != "" {
		return append([]kongproto.CustomIrohRelay(nil), prefs.Network.IrohRelays...),
			prefs.Network.IrohDisableDefaultRelays, fixed
	}
	tryDraft := func(draft kongproto.ServerSettings) ([]kongproto.CustomIrohRelay, bool, string, bool) {
		if len(draft.IrohRelays) > 0 {
			return append([]kongproto.CustomIrohRelay(nil), draft.IrohRelays...),
				draft.IrohDisableDefaultRelays, fixed, true
		}
		if strings.TrimSpace(draft.IrohRelayURL) != "" {
			if parsed, err := meshconn.ParseLegacyIrohRelayCSV(draft.IrohRelayURL); err == nil && len(parsed) > 0 {
				return parsed, draft.IrohDisableDefaultRelays, fixed, true
			}
		}
		if fixed != "" {
			return nil, draft.IrohDisableDefaultRelays, fixed, true
		}
		return nil, false, "", false
	}
	if sid := d.host.EffectiveSettingsTarget(); sid != localServerID {
		if r, ok := d.host.RemoteDeviceSnapshot(sid); ok {
			if relays, disableDef, resolvedFixed, ok := tryDraft(r.Draft); ok {
				return relays, disableDef, resolvedFixed
			}
		}
	}
	if relays, disableDef, resolvedFixed, ok := tryDraft(d.host.LocalServerSnapshot().Draft); ok {
		return relays, disableDef, resolvedFixed
	}
	return nil, prefs.Network.IrohDisableDefaultRelays, fixed
}

// FormatIrohRelayDisplay returns the user-facing name or shortened host label for an Iroh relay URL.
func (d *Controller) FormatIrohRelayDisplay(rawURL string) string {
	relays, _ := d.PersonalIrohRelaysSnapshot()
	return meshconn.FormatIrohRelayLabel(rawURL, relays)
}

// ApplyPersonalIrohRelaysToClient gives the app's link endpoint the relays
// from preferences and the server draft.
func (d *Controller) ApplyPersonalIrohRelaysToClient() {
	relays, disableDef, fixed := d.personalIrohConfigSnapshot()
	draft := d.host.LocalServerSnapshot().Draft
	effCSV, pinDefaults := meshconn.IrohRelayDialConfig(relays, draft.IrohRelayURL, fixed, disableDef)
	meshconn.SetClientLinkRelays(effCSV, draft.IrohDisablePublicDiscovery, pinDefaults)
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
	fixedCleared := false
	if fixed := d.PersonalIrohFixedRelaySnapshot(); fixed != "" {
		if match, ok := meshconn.MatchCustomIrohRelay(fixed, norm); ok && !match.Enabled {
			prefs.Network.IrohFixedRelayURL = ""
			fixedCleared = true
		}
	}
	prefs.Network.IrohRelaysUpdatedAtUnix = nowUnix
	d.host.PreferencesChanged()

	d.host.UpdateLocalServerDraft(func(draft *kongproto.ServerSettings) {
		draft.IrohRelays = append([]kongproto.CustomIrohRelay(nil), norm...)
		draft.IrohRelayURL = csv
		draft.IrohDisableDefaultRelays = disableDefaultRelays
		if fixedCleared {
			draft.IrohFixedRelayURL = ""
		}
	})
	d.ApplyPersonalIrohRelaysToClient()
	d.SyncPersonalIrohRelaysToServer()
	if fixedCleared {
		snap := d.host.LocalServerSnapshot()
		if snap.DraftReady && snap.Ops.Connected && !snap.Ops.Connecting && !snap.Ops.Stopping &&
			strings.TrimSpace(snap.Status.Settings.IrohFixedRelayURL) != "" {
			d.host.ApplyServerSettings()
		}
	}
	d.host.InvalidateAllWindows()
	return nil
}

// SetPersonalIrohFixedRelay pins this machine's Iroh home relay. An empty
// value restores automatic lowest-latency selection.
func (d *Controller) SetPersonalIrohFixedRelay(raw string) error {
	fixed := strings.TrimSpace(raw)
	if fixed != "" {
		normalized, err := meshconn.ValidateIrohRelayURL(fixed)
		if err != nil {
			return err
		}
		fixed = normalized
	}
	prefs := d.host.Prefs()
	if strings.EqualFold(strings.TrimSpace(d.PersonalIrohFixedRelaySnapshot()), fixed) &&
		strings.EqualFold(strings.TrimSpace(prefs.Network.IrohFixedRelayURL), fixed) {
		return nil
	}
	prefs.Network.IrohFixedRelayURL = fixed
	d.host.UpdateLocalServerDraft(func(draft *kongproto.ServerSettings) {
		draft.IrohFixedRelayURL = fixed
	})
	d.ApplyPersonalIrohRelaysToClient()
	snap := d.host.LocalServerSnapshot()
	if snap.DraftReady && snap.Ops.Connected && !snap.Ops.Connecting && !snap.Ops.Stopping &&
		strings.TrimSpace(snap.Status.Settings.IrohFixedRelayURL) != fixed {
		d.host.ApplyServerSettings()
	}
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
	fixedWasDeleted := false
	if fixed := d.PersonalIrohFixedRelaySnapshot(); fixed != "" {
		if match, ok := meshconn.MatchCustomIrohRelay(fixed, relays); ok && match.ID == id {
			fixedWasDeleted = true
		}
	}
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
	if fixedWasDeleted {
		_ = d.SetPersonalIrohFixedRelay("")
	}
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

func sameIrohRelayURL(a, b string) bool {
	if strings.TrimSpace(a) == "" || strings.TrimSpace(b) == "" {
		return false
	}
	na, errA := meshconn.ValidateIrohRelayURL(a)
	nb, errB := meshconn.ValidateIrohRelayURL(b)
	if errA == nil && errB == nil {
		return strings.EqualFold(na, nb)
	}
	return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b))
}

// renderPersonalIrohRelayPickRow renders one radio-style choice for this
// machine's Iroh home relay. Auto and a single fixed relay are the only modes.
type personalIrohRelayPickRowOpts struct {
	Key      string
	Label    string
	Detail   string
	Active   bool
	Disabled bool
	OnSelect func()
}

func (d *Controller) renderPersonalIrohRelayPickRow(c *ui.Context, p kit.Palette, o personalIrohRelayPickRowOpts) {
	t := c.Theme()
	row := ui.ButtonBase(c.Key(o.Key)).FillWidth().Padding(6, 10).Radius(8).Gap(8).
		AlignItems(ui.Center).Justify(ui.Start).Label(o.Label).AccessSelected(o.Active).
		Disabled(o.Disabled)
	if o.Active {
		row.Background(p.Accent.Alpha(.14)).Border(1, p.Accent.Alpha(.30))
	} else if !o.Disabled {
		if row.Pressed() {
			row.Background(p.Pressed)
		} else if kit.TouchHover(c, row) {
			row.Background(t.Text.Alpha(.06))
		}
	}
	row.OnClick(func() {
		if o.Disabled {
			return
		}
		kit.PlayTouchHapticSelection(c)
		o.OnSelect()
	})
	row.Children(func() {
		ui.Box(c).Size(14, 14).Center().Shrink(0).Draw(func(pt *ui.Painter, r ui.Rect) {
			ring := ui.Rect{X: r.X + 1.5, Y: r.Y + 1.5, W: 11, H: 11}
			pt.Stroke(ring, p.Muted.Alpha(.55), ring.W/2, 1.4)
			if o.Active {
				pt.Fill(ui.Rect{X: r.X + 4.5, Y: r.Y + 4.5, W: 5, H: 5}, p.Accent, 2.5)
			}
		})
		ui.Column(c).MinWidth(0).Grow(1).Gap(1).Children(func() {
			col := p.Text
			if o.Active {
				col = p.Accent
			}
			ui.Text(c, o.Label).FontSize(12.5).FontWeight(500).TextColor(col).SingleLine()
			if o.Detail != "" {
				ui.Text(c, o.Detail).FontSize(10.5).TextColor(p.Muted).SingleLine().Ellipsis("…")
			}
		})
	})
}

type personalIrohRelayRowOpts struct {
	KeyPrefix  string
	ActiveHost string
	FixedURL   string
	Relay      kongproto.CustomIrohRelay
	Disabled   bool
	ShowSep    bool
}

func (d *Controller) renderPersonalIrohRelayRow(c *ui.Context, p kit.Palette, o personalIrohRelayRowOpts) {
	tx := d.host.Tx(c)
	t := c.Theme()
	r := o.Relay
	keyPrefix, activeHost, fixedURL, disabled := o.KeyPrefix, o.ActiveHost, o.FixedURL, o.Disabled
	if o.ShowSep {
		ui.Box(c).FillWidth().Height(1).Background(t.Text.Alpha(.07))
	}
	host := meshconn.FormatIrohRelayHost(r.URL)
	title := strings.TrimSpace(r.Name)
	if title == "" {
		title = host
	}
	isActive := r.Enabled && activeHost != "" && strings.EqualFold(host, activeHost)
	isFixed := r.Enabled && sameIrohRelayURL(fixedURL, r.URL)
	pr, probed := d.relayProbeForURL(r.URL)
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
			ui.Text(c, r.URL).FontSize(10.5).Font(d.host.MonoFontFamily()).TextColor(p.Muted).SingleLine().Ellipsis("…")
		})
		if rttText != "" {
			ui.Text(c, rttText).FontSize(11.5).FontWeight(600).Font(d.host.MonoFontFamily()).TextColor(rttColor).SingleLine().Shrink(0)
		}
		if isFixed {
			ui.Box(c).Height(20).Padding(0, 7).Radius(5).Background(p.Accent.Alpha(.16)).
				Border(1, p.Accent.Alpha(.32)).Center().Shrink(0).Children(func() {
				ui.Text(c, tx.ServerIrohRelayFixedTag()).FontSize(10.5).FontWeight(600).TextColor(p.Accent).SingleLine()
			})
		} else {
			kit.SettingsButton(c, keyPrefix+"-relay-fix-"+r.ID, p, tx.ServerIrohRelayUseFixed()).
				Height(24).
				Disabled(disabled || !r.Enabled).
				OnClick(func() { _ = d.SetPersonalIrohFixedRelay(r.URL) })
		}
		kit.SettingsButton(c, keyPrefix+"-relay-edit-"+r.ID, p, tx.ServerIrohRelayEdit()).
			Height(24).
			Disabled(disabled).
			OnClick(func() { d.OpenEditPersonalIrohRelay(r) })
		kit.SettingsButton(c, keyPrefix+"-relay-del-"+r.ID, p, tx.ServerIrohRelayDelete()).
			Height(24).
			Disabled(disabled).
			OnClick(func() { d.DeletePersonalIrohRelay(r.ID) })
		enabledVal := r.Enabled
		kit.SettingsSwitchKeyed(c.Key(keyPrefix+"-relay-toggle-"+r.ID), &enabledVal).
			Label(title).
			Disabled(disabled).
			OnChange(func() { d.TogglePersonalIrohRelay(r.ID, enabledVal) })
	})
}

func (d *Controller) renderPersonalIrohRelayEditor(c *ui.Context, p kit.Palette, trackColor ui.Color, keyPrefix string, disabled bool) {
	tx := d.host.Tx(c)
	ui.Column(c.Key(keyPrefix+"-relay-editor")).FillWidth().Padding(10, 12).Radius(10).
		Background(trackColor).Border(1, p.Accent.Alpha(.30)).Gap(8).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.ServerIrohRelayNameLabel()).Width(64).Shrink(0).FontSize(12).TextColor(p.Muted).SingleLine()
			kit.SettingsTextField(c, keyPrefix+"-relay-draft-name", &d.P2PDiag.P2PRelayDraftName, tx.ServerIrohRelayNameLabel(), tx.ServerIrohRelayNamePlaceholder(), 0).
				Grow(1).MinWidth(0).
				Disabled(disabled).
				OnSubmit(d.SavePersonalIrohRelayDraft)
		})
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.ServerIrohRelayURLLabel()).Width(64).Shrink(0).FontSize(12).TextColor(p.Muted).SingleLine()
			kit.SettingsTextField(c, keyPrefix+"-relay-draft-url", &d.P2PDiag.P2PRelayDraftURL, tx.ServerIrohRelayURLLabel(), tx.ServerIrohRelayURLPlaceholder(), 0).
				Grow(1).MinWidth(0).
				Disabled(disabled).
				OnChange(func() {
					d.P2PDiag.P2PRelayDraftErr = ""
					d.P2PDiag.P2PRelayTestResult = nil
				}).
				OnSubmit(d.SavePersonalIrohRelayDraft)
		})
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.ServerIrohRelayTokenLabel()).Width(64).Shrink(0).FontSize(12).TextColor(p.Muted).SingleLine()
			kit.SettingsTextField(c, keyPrefix+"-relay-draft-token", &d.P2PDiag.P2PRelayDraftToken, tx.ServerIrohRelayTokenLabel(), tx.ServerIrohRelayTokenPlaceholder(), 0).
				Grow(1).MinWidth(0).
				Disabled(disabled).
				OnChange(func() {
					d.P2PDiag.P2PRelayTestResult = nil
				}).
				OnSubmit(d.SavePersonalIrohRelayDraft)
		})
		if d.P2PDiag.P2PRelayDraftErr != "" {
			ui.Text(c, d.P2PDiag.P2PRelayDraftErr).FontSize(11.5).TextColor(p.Danger).Selectable()
		} else if res := d.P2PDiag.P2PRelayTestResult; res != nil {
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
			if d.P2PDiag.P2PRelayTesting {
				testLbl = tx.ServerIrohRelayTesting()
			}
			kit.SettingsButton(c, keyPrefix+"-relay-test", p, testLbl).
				Height(26).
				Disabled(disabled || d.P2PDiag.P2PRelayTesting).
				OnClick(d.TestPersonalIrohRelayDraftAsync)
			ui.Box(c).Grow(1)
			kit.SettingsButton(c, keyPrefix+"-relay-cancel", p, tx.ServerIrohRelayCancel()).
				Height(26).
				OnClick(d.ClosePersonalIrohRelayEditor)
			kit.SettingsPrimaryButton(c, keyPrefix+"-relay-save", p, tx.ServerRelaySave()).
				Height(26).
				Disabled(disabled).
				OnClick(d.SavePersonalIrohRelayDraft)
		})
	})
}

func (d *Controller) renderPersonalIrohRelaysSection(c *ui.Context, p kit.Palette, keyPrefix string, disabled bool) {
	tx := d.host.Tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, _ := kit.SettingsSurfacesFor(t)
	relays, disableDef := d.PersonalIrohRelaysSnapshot()
	fixedURL := d.PersonalIrohFixedRelaySnapshot()
	probe := d.effectiveP2PProbeSnapshot()
	activeHost := strings.ToLower(meshconn.FormatIrohRelayHost(probe.IrohRelayURL))
	services := c.Services()

	cloudAvailable := d.host.AppleCloudStatusSnapshot().Status.State == "available"

	ui.Column(c.Key(keyPrefix+"-relay-section")).FillWidth().Gap(8).Padding(10, 0).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, tx.ServerIrohRelayLabel()).FontSize(13).TextColor(p.Text)
				ui.Text(c, tx.ServerIrohRelayDetail()).FontSize(11.5).TextColor(p.Muted)
			})
			if len(relays) > 0 {
				copyLbl := tx.ServerIrohRelayCopyAll()
				if time.Now().Before(d.P2PDiag.P2PRelaysCopiedUntil) {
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
					d.P2PDiag.P2PRelaysCopiedUntil = time.Now().Add(2 * time.Second)
					d.host.InvalidateAllWindows()
				})
			}
			kit.SettingsButton(c, keyPrefix+"-relay-add", p, "+ "+tx.ServerIrohRelayAdd()).
				Height(26).
				Disabled(disabled).
				OnClick(d.OpenAddPersonalIrohRelay)
		})

		ui.Column(c.Key(keyPrefix + "-relay-mode")).FillWidth().Gap(4).Children(func() {
			d.renderPersonalIrohRelayPickRow(
				c, p, personalIrohRelayPickRowOpts{
					Key:      keyPrefix + "-relay-mode-auto",
					Label:    tx.ServerIrohRelayAutoSelect(),
					Detail:   tx.ServerIrohRelayAutoDetail(),
					Active:   fixedURL == "",
					Disabled: disabled,
					OnSelect: func() { _ = d.SetPersonalIrohFixedRelay("") },
				},
			)
			if fixedURL != "" {
				ui.Text(c, tx.ServerIrohRelayFixedNoteFmt(d.FormatIrohRelayDisplay(fixedURL))).
					FontSize(10.5).TextColor(p.Muted).Padding(2, 10).SingleLine().Ellipsis("…")
			}
		})

		if len(relays) == 0 && !d.P2PDiag.P2PRelayEditorOpen {
			ui.Text(c, tx.ServerIrohRelayEmpty()).FontSize(11.5).TextColor(p.Muted)
		} else if len(relays) > 0 {
			ui.Column(c.Key(keyPrefix+"-relay-list")).FillWidth().Padding(8, 10).Radius(10).
				Background(trackColor).Border(1, t.Text.Alpha(.08)).Gap(8).Children(func() {
				for idx, relay := range relays {
					d.renderPersonalIrohRelayRow(c, p, personalIrohRelayRowOpts{
						KeyPrefix:  keyPrefix,
						ActiveHost: activeHost,
						FixedURL:   fixedURL,
						Relay:      relay,
						Disabled:   disabled,
						ShowSep:    idx > 0,
					})
				}
			})
		}

		if d.P2PDiag.P2PRelayEditorOpen {
			d.renderPersonalIrohRelayEditor(c, p, trackColor, keyPrefix, disabled)
		}

		if len(relays) > 0 && fixedURL == "" {
			mergeGlobal := !disableDef
			kit.SettingsRow(c, p, tx.ServerIrohRelayMergeGlobalLabel(), tx.ServerIrohRelayMergeGlobalDetail(), func() {
				kit.SettingsSwitchKeyed(c.Key(keyPrefix+"-relay-merge-global"), &mergeGlobal).
					Label(tx.ServerIrohRelayMergeGlobalLabel()).
					Disabled(disabled).
					OnChange(func() { d.SetPersonalIrohMergeGlobal(mergeGlobal) })
			})
		} else if fixedURL != "" {
			ui.Text(c, tx.ServerIrohRelayFixedMergeNote()).FontSize(11).TextColor(p.Muted)
		}

		syncNote := tx.ServerIrohRelaySyncLocal()
		if cloudAvailable {
			syncNote = tx.ServerIrohRelaySyncICloud()
		}
		ui.Text(c, syncNote).FontSize(11).TextColor(p.Muted)
	})
}
