package main

import (
	"context"
	"github.com/egoist/mygo/ui"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
	"net/url"
	"strings"
	"time"
)

func normalizeTailscaleTag(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	if len(s) >= 4 && strings.EqualFold(s[:4], "tag:") {
		s = "tag:" + s[4:]
	} else {
		s = "tag:" + s
	}
	if len(s) <= 4 {
		return "", false
	}
	name := s[4:]
	first := name[0]
	if !((first >= 'a' && first <= 'z') || (first >= 'A' && first <= 'Z')) {
		return "", false
	}
	for _, r := range name {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-') {
			return "", false
		}
	}
	return s, true
}

func appendTailscaleTags(existingRaw, rawInput string, onlyOnDelimiter bool) (nextRaw string, remaining string, changed bool, invalid bool) {
	tags := parseDisplayTags(existingRaw)
	seen := make(map[string]struct{}, len(tags))
	for _, tag := range tags {
		seen[tag] = struct{}{}
	}
	hasDelim := strings.ContainsAny(rawInput, ",; \t\n")
	if onlyOnDelimiter && !hasDelim {
		return strings.Join(tags, ","), rawInput, false, false
	}
	var toks []string
	var tail string
	if onlyOnDelimiter {
		// Commit every complete token before the last delimiter; keep any partial token typed after it.
		lastDelim := strings.LastIndexAny(rawInput, ",; \t\n")
		head := rawInput[:lastDelim]
		tail = rawInput[lastDelim+1:]
		toks = strings.FieldsFunc(head, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n' })
	} else {
		toks = strings.FieldsFunc(rawInput, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n' })
	}
	for _, tok := range toks {
		norm, ok := normalizeTailscaleTag(tok)
		if !ok {
			return strings.Join(tags, ","), rawInput, changed, true
		}
		if _, dup := seen[norm]; !dup {
			seen[norm] = struct{}{}
			tags = append(tags, norm)
			changed = true
		}
	}
	return strings.Join(tags, ","), tail, changed, false
}

func removeTailscaleTag(existingRaw, target string) string {
	tags := parseDisplayTags(existingRaw)
	out := make([]string, 0, len(tags))
	for _, tag := range tags {
		if tag != target {
			out = append(out, tag)
		}
	}
	return strings.Join(out, ",")
}

func tailscaleTagsMatch(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	setA := make(map[string]struct{}, len(a))
	for _, item := range a {
		setA[item] = struct{}{}
	}
	for _, item := range b {
		if _, ok := setA[item]; !ok {
			return false
		}
	}
	return true
}

type tailscaleTagControlOpts struct {
	p            kit.Palette
	trackColor   ui.Color
	tx           locales.Messages
	keyPrefix    string
	tags         []string
	input        *string
	fieldWidth   float32
	disabled     bool
	onRemove     func(string)
	onAutoCommit func()
	onSubmit     func()
}

func (a *app) renderTailscaleTagChips(c *ui.Context, o tailscaleTagControlOpts) {
	t := c.Theme()
	if len(o.tags) == 0 {
		return
	}
	ui.Row(c.Key(o.keyPrefix + "-chips")).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
		for _, tag := range o.tags {
			tagVal := tag
			ui.Row(c.Key(o.keyPrefix+"-chip-"+tagVal)).Height(24).Radius(6).Padding(0, 4, 0, 8).Gap(4).
				Background(o.trackColor).Border(1, t.Text.Alpha(.12)).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tagVal).Font(a.monoFontFamily()).FontSize(11.5).TextColor(o.p.Text).SingleLine()
				if !o.disabled && o.onRemove != nil {
					rm := ui.ButtonBase(c.Key(o.keyPrefix+"-rm-"+tagVal)).Size(16, 16).Radius(4).Center().
						Label(o.tx.ServerTagRemoveTooltipFmt(tagVal)).Tooltip(o.tx.ServerTagRemoveTooltipFmt(tagVal))
					if rm.Hovered() {
						rm.Background(t.Text.Alpha(.10))
					}
					rm.Children(func() { kit.CloseIcon.StandardView(c, o.p.Muted) })
					rm.OnClick(func() { o.onRemove(tagVal) })
				}
			})
		}
	})
}

func (a *app) renderTailscaleTagInputRow(c *ui.Context, o tailscaleTagControlOpts) {
	ui.Row(c.Key(o.keyPrefix + "-input-row")).Gap(6).AlignItems(ui.Center).Children(func() {
		in := kit.SettingsTextField(c, o.keyPrefix+"-input", o.input, o.tx.ServerTags(), o.tx.ServerTagInputPlaceholder(), o.fieldWidth).
			Font(a.monoFontFamily()).Disabled(o.disabled).
			OnChange(func() {
				if o.onAutoCommit != nil {
					o.onAutoCommit()
				}
			}).
			OnSubmit(func() {
				if o.onSubmit != nil {
					o.onSubmit()
				}
			})
		if o.fieldWidth <= 0 {
			in.Grow(1).MinWidth(0)
		}
		kit.SettingsButton(c, o.keyPrefix+"-add", o.p, o.tx.ServerTagAdd()).
			Height(28).
			Disabled(o.disabled || strings.TrimSpace(*o.input) == "").
			OnClick(func() {
				if o.onSubmit != nil {
					o.onSubmit()
				}
			})
	})
}

func (a *app) commitMainTailscaleTags(onlyOnDelimiter bool) {
	s := &a.server
	nextRaw, remaining, changed, invalid := appendTailscaleTags(s.prefsSync.draft.AdvertiseTags, s.tsSignIn.tagsInput, onlyOnDelimiter)
	s.tsSignIn.tagsInput = remaining
	if invalid {
		s.tsSignIn.tagsInputErr = a.msg().ServerSignInTagsError()
		a.invalidateAllWindows()
		return
	}
	s.tsSignIn.tagsInputErr = ""
	if !changed {
		a.invalidateAllWindows()
		return
	}
	s.prefsSync.draft.AdvertiseTags = nextRaw
	if nextRaw != "" {
		s.prefsSync.draft.RestrictAccount = false
		s.prefsSync.draft.AllowTailnetMembers = true
	}
	a.applyServerSettings()
}

func (a *app) removeMainTailscaleTag(tag string) {
	s := &a.server
	s.tsSignIn.tagsInputErr = ""
	nextRaw := removeTailscaleTag(s.prefsSync.draft.AdvertiseTags, tag)
	if nextRaw == s.prefsSync.draft.AdvertiseTags && s.status.Network.SignedIn && len(s.status.Network.Tags) > 0 && s.prefsSync.draft.AdvertiseTags == "" {
		// Initialize draft tags from active network tags when editing live node tags for the first time.
		nextRaw = removeTailscaleTag(strings.Join(s.status.Network.Tags, ","), tag)
	}
	s.prefsSync.draft.AdvertiseTags = nextRaw
	if nextRaw != "" {
		s.prefsSync.draft.RestrictAccount = false
		s.prefsSync.draft.AllowTailnetMembers = true
	}
	a.applyServerSettings()
}

func (a *app) tailscaleMainTagsSection(c *ui.Context, p kit.Palette, tx locales.Messages, trackColor ui.Color, disabled bool) {
	s := &a.server
	n := s.status.Network
	tagsDetail := tx.ServerTagsDetailSignedOut()
	if n.SignedIn {
		tagsDetail = tx.ServerTagsDetailSignedIn()
	}
	displayTags := parseDisplayTags(s.prefsSync.draft.AdvertiseTags)
	if len(displayTags) == 0 && !s.prefsSync.draftReady && n.SignedIn && len(n.Tags) > 0 {
		displayTags = n.Tags
	}
	ui.Column(c.Key("server-tags-section")).FillWidth().Padding(9, 0).Gap(8).Children(func() {
		ui.Row(c).FillWidth().Gap(16).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, tx.ServerTags()).FontSize(13).TextColor(p.Text)
				ui.Text(c, tagsDetail).FontSize(11.5).TextColor(p.Muted)
			})
			a.renderTailscaleTagInputRow(c, tailscaleTagControlOpts{
				p: p, tx: tx, keyPrefix: "server-tags", input: &s.tsSignIn.tagsInput,
				disabled: disabled, fieldWidth: 180,
				onAutoCommit: func() { a.commitMainTailscaleTags(true) },
				onSubmit:     func() { a.commitMainTailscaleTags(false) },
			})
		})
		if len(displayTags) == 0 {
			ui.Text(c, tx.ServerNone()).FontSize(11.5).TextColor(p.Muted)
		} else {
			a.renderTailscaleTagChips(c, tailscaleTagControlOpts{
				p: p, trackColor: trackColor, tx: tx, keyPrefix: "server-tags",
				tags: displayTags, disabled: disabled, onRemove: a.removeMainTailscaleTag,
			})
		}
		if s.tsSignIn.tagsInputErr != "" {
			ui.Text(c, s.tsSignIn.tagsInputErr).FontSize(11.5).TextColor(p.Danger).Selectable()
		}
		if n.SignedIn && len(n.Tags) > 0 && !tailscaleTagsMatch(n.Tags, displayTags) {
			ui.Text(c, tx.ServerTagsPendingSyncFmt(strings.Join(n.Tags, ", "))).FontSize(11.5).TextColor(p.Warning).Selectable()
		}
	})
}

func tailscaleActiveAuthURL(s *serverRuntime) string {
	if u := strings.TrimSpace(s.status.Network.AuthURL); u != "" {
		return u
	}
	return strings.TrimSpace(s.tsSignIn.pendingAuthURL)
}

func serverRemoteAddressDetail(tx locales.Messages, s *serverRuntime) string {
	n := s.status.Network
	if n.Address != "" {
		return n.Address
	}
	if !s.connected {
		return tx.ServerAddrWaitingServer()
	}
	if !n.SignedIn {
		return tx.ServerAddrSignInFirst()
	}
	if !s.prefsSync.draft.Serve {
		return tx.ServerAddrNotServing()
	}
	if n.NeedsMachineAuth {
		return tx.ServerTailscaleWaitingApprovalDetail()
	}
	if n.MagicDNSDisabled {
		return tx.ServerAddrMagicDNSDisabled()
	}
	if n.Error == "" {
		return tx.ServerAddrWaitingCert()
	}
	return tx.ServerNotAvailable()
}

func tailscaleStatusPresentation(tx locales.Messages, s *serverRuntime) (title, detail string) {
	n := s.status.Network
	if s.tsSignIn.signingOut {
		return tx.ServerTailscaleSigningOutTitle(), tx.ServerTailscaleSigningOutDetail()
	}
	if n.NeedsMachineAuth {
		return tx.ServerTailscaleWaitingApprovalTitle(), tx.ServerTailscaleWaitingApprovalDetail()
	}
	if n.SignedIn {
		identity := strings.TrimSpace(n.LoginName)
		if identity == "" || len(n.Tags) > 0 {
			if dns := strings.TrimSpace(n.DNSName); dns != "" {
				identity = dns
			}
		}
		if identity != "" {
			return tx.ServerSignedIn(), tx.ServerSignedInAs() + " " + identity
		}
		return tx.ServerSignedIn(), ""
	}
	if tailscaleActiveAuthURL(s) != "" {
		if s.tsSignIn.browserOpenFailed {
			return tx.ServerTailscaleReadyTitle(), tx.ServerTailscaleBrowserOpenFailed()
		}
		return tx.ServerTailscaleReadyTitle(), tx.ServerTailscaleReadyDetail()
	}
	if s.tsSignIn.signingIn || (s.prefsSync.draft.TailscaleEnabled && s.prefsSync.draft.TailscaleMode != "off" && n.State == "starting") {
		return tx.ServerTailscalePreparingTitle(), tx.ServerTailscalePreparingDetail()
	}
	return tx.ServerTailscaleSignInTitle(), tx.ServerTailscaleSignInSubtitle()
}

func validateTailnetSignInFields(hostname, tags, controlURL string) (normHost, normTags, normControl, errKind string) {
	normHost = strings.ToLower(strings.TrimSpace(hostname))
	if len(normHost) == 0 || len(normHost) > 63 || strings.Trim(normHost, "-") != normHost {
		return "", "", "", "hostname"
	}
	for _, r := range normHost {
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-') {
			return "", "", "", "hostname"
		}
	}

	parsedTags := parseDisplayTags(tags)
	normList := make([]string, 0, len(parsedTags))
	for _, tag := range parsedTags {
		norm, ok := normalizeTailscaleTag(tag)
		if !ok {
			return "", "", "", "tags"
		}
		normList = append(normList, norm)
	}
	normTags = strings.Join(normList, ",")

	trimmedControl := strings.TrimRight(strings.TrimSpace(controlURL), "/")
	if trimmedControl == "" {
		normControl = "https://controlplane.tailscale.com"
	} else {
		u, err := url.Parse(trimmedControl)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return "", "", "", "control"
		}
		normControl = trimmedControl
	}
	return normHost, normTags, normControl, ""
}

func (a *app) openTailnetSignInSheet() {
	s := &a.server
	s.tsSignIn.signInOpen = true
	s.tsSignIn.signInHostname = strings.TrimSpace(s.prefsSync.draft.Hostname)
	if s.tsSignIn.signInHostname == "" {
		s.tsSignIn.signInHostname = "kong-mac"
	}
	s.tsSignIn.signInTags = strings.Join(parseDisplayTags(s.prefsSync.draft.AdvertiseTags), ",")
	s.tsSignIn.signInTagInput = ""
	if isDefaultTailscaleControlURL(s.prefsSync.draft.ControlURL) {
		s.tsSignIn.signInControlURL = ""
	} else {
		s.tsSignIn.signInControlURL = strings.TrimSpace(s.prefsSync.draft.ControlURL)
	}
	s.tsSignIn.signInAuthKeyOpen = false
	s.tsSignIn.signInAuthKey = ""
	s.tsSignIn.signInErrKind = ""
	a.invalidateAllWindows()
}

func (a *app) commitSignInTags(onlyOnDelimiter bool) bool {
	s := &a.server
	nextRaw, remaining, _, invalid := appendTailscaleTags(s.tsSignIn.signInTags, s.tsSignIn.signInTagInput, onlyOnDelimiter)
	s.tsSignIn.signInTags = nextRaw
	s.tsSignIn.signInTagInput = remaining
	if invalid {
		s.tsSignIn.signInErrKind = "tags"
		a.invalidateAllWindows()
		return false
	}
	if s.tsSignIn.signInErrKind == "tags" {
		s.tsSignIn.signInErrKind = ""
	}
	a.invalidateAllWindows()
	return true
}

func (a *app) submitTailnetSignIn() {
	s := &a.server
	if strings.TrimSpace(s.tsSignIn.signInTagInput) != "" {
		if !a.commitSignInTags(false) {
			return
		}
	}
	normHost, normTags, normControl, errKind := validateTailnetSignInFields(s.tsSignIn.signInHostname, s.tsSignIn.signInTags, s.tsSignIn.signInControlURL)
	if errKind != "" {
		s.tsSignIn.signInErrKind = errKind
		a.invalidateAllWindows()
		return
	}
	client := s.client
	if !s.connected || client == nil || s.confirmModal.busy {
		return
	}
	authKey := strings.TrimSpace(s.tsSignIn.signInAuthKey)
	s.tsSignIn.signInOpen = false
	s.tsSignIn.signInErrKind = ""
	s.tsSignIn.signInAuthKey = ""
	s.lastErr = ""
	s.lastErrScope = serverErrScopeTailscale
	s.tsSignIn.signingIn = true
	s.tsSignIn.browserOpenFailed = false
	s.tsSignIn.pendingAuthURL = ""

	next := s.prefsSync.draft
	next.TailscaleEnabled = true
	next.TailscaleMode = "tsnet"
	next.Serve = true
	next.Hostname = normHost
	next.AdvertiseTags = normTags
	next.ControlURL = normControl
	next.AuthKey = authKey
	if normTags != "" {
		next.RestrictAccount = false
		next.AllowTailnetMembers = true
	} else if !next.AllowTailnetMembers {
		next.RestrictAccount = true
		next.AllowTailnetMembers = false
	}
	persistedDraft := next
	persistedDraft.AuthKey = ""
	s.prefsSync.draft = persistedDraft
	s.prefsSync.settingsDirty = false
	s.prefsSync.settingsQueued = false

	if s.tsSignIn.signInCancel != nil {
		s.tsSignIn.signInCancel()
	}
	opCtx, opCancel := context.WithTimeout(context.Background(), 30*time.Second)
	s.tsSignIn.signInCancel = opCancel
	s.confirmModal.busy = true
	s.statusSeq++
	gen := s.gen
	a.invalidateAllWindows()
	a.syncTrayMenu()

	go func() {
		defer opCancel()
		st, err := client.UpdateSettings(opCtx, next)
		var authURL string
		var browserErr error
		if err == nil {
			if authKey != "" {
				for i := 0; i < 20 && !st.Network.SignedIn && opCtx.Err() == nil; i++ {
					time.Sleep(150 * time.Millisecond)
					if latest, sErr := client.GetStatus(opCtx); sErr == nil {
						st = latest
					}
				}
			} else if !st.Network.SignedIn {
				authURL, err = client.Login(opCtx)
				if err == nil && authURL != "" {
					browserErr = a.openServerExternalURL(authURL)
				}
			}
		}
		a.runServerMain(func() {
			if a.server.gen != gen {
				return
			}
			a.server.confirmModal.busy = false
			a.server.tsSignIn.signInCancel = nil
			if opCtx.Err() == context.Canceled {
				a.server.tsSignIn.signingIn = false
				a.server.tsSignIn.pendingAuthURL = ""
				a.server.tsSignIn.browserOpenFailed = false
				a.invalidateAllWindows()
				return
			}
			if err != nil {
				a.server.tsSignIn.signingIn = false
				a.server.lastErrScope = serverErrScopeTailscale
				a.server.lastErr = err.Error()
			} else {
				a.acceptServerStatus(st)
				if authURL != "" && !a.server.status.Network.SignedIn {
					a.server.tsSignIn.pendingAuthURL = authURL
					a.server.tsSignIn.browserOpenFailed = browserErr != nil
				}
			}
			a.flushServerEdits()
			a.refreshServerStatus()
			a.invalidateAllWindows()
			a.syncTrayMenu()
		})
	}()
}

func (a *app) reopenTailscaleSignIn() {
	s := &a.server
	u := tailscaleActiveAuthURL(s)
	if u == "" {
		return
	}
	err := a.openServerExternalURL(u)
	s.tsSignIn.browserOpenFailed = err != nil
	if err != nil {
		s.lastErrScope = serverErrScopeTailscale
		s.lastErr = err.Error()
	} else {
		s.lastErr = ""
	}
	a.invalidateAllWindows()
}

func (a *app) cancelTailscaleSignIn() {
	s := &a.server
	if s.tsSignIn.signInCancel != nil {
		s.tsSignIn.signInCancel()
		s.tsSignIn.signInCancel = nil
	}
	s.tsSignIn.signingIn = false
	s.tsSignIn.pendingAuthURL = ""
	s.tsSignIn.browserOpenFailed = false
	s.lastErr = ""
	s.lastErrScope = serverErrScopeTailscale
	client := s.client
	if client == nil || !s.connected {
		a.invalidateAllWindows()
		return
	}
	gen := s.gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err := client.Logout(ctx)
		st, stErr := client.GetStatus(ctx)
		a.runServerMain(func() {
			if a.server.gen != gen {
				return
			}
			a.server.confirmModal.busy = false
			if err != nil {
				a.server.lastErrScope = serverErrScopeTailscale
				a.server.lastErr = err.Error()
			} else if stErr == nil {
				a.acceptServerStatus(st)
			}
			a.invalidateAllWindows()
			a.syncTrayMenu()
		})
	}()
	a.invalidateAllWindows()
}

func (a *app) signOutTailscale() {
	a.server.tsSignIn.signingOut = true
	a.server.lastErrScope = serverErrScopeTailscale
	gen := a.server.gen
	a.runServerOperation(func(ctx context.Context, client *kongrpc.Client) error {
		err := client.Logout(ctx)
		a.runServerMain(func() {
			if a.server.gen == gen {
				a.server.tsSignIn.signingOut = false
			}
		})
		return err
	})
}

func (a *app) retryTailscaleServe() {
	s := &a.server
	s.lastErr = ""
	s.lastErrScope = serverErrScopeServer
	submitted := s.prefsSync.draft
	submitted.TailscaleEnabled = true
	if submitted.TailscaleMode == "" || submitted.TailscaleMode == "off" {
		submitted.TailscaleMode = "tsnet"
	}
	submitted.Serve = true
	s.prefsSync.draft = submitted
	gen := s.gen
	a.runServerOperation(func(ctx context.Context, client *kongrpc.Client) error {
		st, err := client.UpdateSettings(ctx, submitted)
		if err == nil {
			a.runServerMain(func() {
				if a.server.gen == gen {
					a.acceptServerStatus(st)
				}
			})
		}
		return err
	})
}

func (a *app) tailnetSignInErrorText(tx locales.Messages) string {
	switch a.server.tsSignIn.signInErrKind {
	case "hostname":
		return tx.ServerSignInHostnameHint()
	case "tags":
		return tx.ServerSignInTagsError()
	case "control":
		return tx.ServerSignInControlError()
	default:
		return ""
	}
}

func (a *app) tailnetSignInDialog(c *ui.Context, p kit.Palette) {
	s := &a.server
	if !s.tsSignIn.signInOpen {
		return
	}
	tx := a.tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, popupColor := kit.SettingsSurfacesFor(t)

	closeSheet := func() {
		s.tsSignIn.signInOpen = false
		s.tsSignIn.signInErrKind = ""
		s.tsSignIn.signInAuthKey = ""
		s.tsSignIn.signInTagInput = ""
		a.invalidateAllWindows()
	}

	ui.DialogBase(c.Key("tailnet-signin-sheet"), &s.tsSignIn.signInOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.13)
		if t.Dark {
			scrimAlpha = .58
			shadowAlpha = .54
			borderAlpha = .18
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, bodyMaxH := a.configureAdaptiveDialog(c, backdrop, panel, 448)
		panel.Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(14).Clip()
		a.styleAdaptiveDialogPanel(c, panel, adaptiveDialogPanelOpts{sheet: sheet, borderColor: t.Text.Alpha(borderAlpha), desktopRadius: 12, topPad: 18, horizPad: 18, bottomPad: 18})
		if a.bindAdaptiveSheetGesture(c, backdrop, panel, adaptiveSheetGestureArgs{key: "tailnet-signin-sheet", sheet: sheet, open: &s.tsSignIn.signInOpen, onDismiss: closeSheet, baseAlpha: scrimAlpha, borderColor: t.Text.Alpha(borderAlpha)}) {
			return
		}
		btnH := a.touchControlSize(c, 30)
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, closeSheet)

			ui.Column(c).FillWidth().Gap(4).Shrink(0).Children(func() {
				ui.Text(c, tx.ServerTailscaleSignInTitle()).FontSize(14.5).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.ServerSignInSheetDesc()).FontSize(12).TextColor(p.Muted)
			})

			ui.Scroll(c.Key("tailnet-signin-scroll")).FillWidth().MaxHeight(bodyMaxH).Shrink(1).Children(func() {
				ui.Column(c).FillWidth().Gap(14).Children(func() {
					// 1. Hostname
					ui.Column(c).FillWidth().Gap(5).Children(func() {
						ui.Text(c, tx.ServerSignInHostnameLabel()).FontSize(12).FontWeight(500).TextColor(p.Text)
						kit.SettingsTextField(c, "tailnet-signin-hostname", &s.tsSignIn.signInHostname, tx.ServerSignInHostnameLabel(), "kong-mac", 0).
							FillWidth().AutoFocus().
							OnChange(func() {
								if s.tsSignIn.signInErrKind == "hostname" {
									s.tsSignIn.signInErrKind = ""
								}
							}).
							OnSubmit(a.submitTailnetSignIn)
						ui.Text(c, tx.ServerSignInHostnameHint()).FontSize(11).TextColor(p.Muted)
					})

					// 2. Tags (optional, multi-tag chips)
					ui.Column(c).FillWidth().Gap(6).Children(func() {
						ui.Text(c, tx.ServerTags()).FontSize(12).FontWeight(500).TextColor(p.Text)
						signInTagList := parseDisplayTags(s.tsSignIn.signInTags)
						if len(signInTagList) > 0 {
							a.renderTailscaleTagChips(c, tailscaleTagControlOpts{
								p: p, trackColor: trackColor, tx: tx, keyPrefix: "tailnet-signin-tags",
								tags: signInTagList,
								onRemove: func(tag string) {
									s.tsSignIn.signInTags = removeTailscaleTag(s.tsSignIn.signInTags, tag)
									if s.tsSignIn.signInErrKind == "tags" {
										s.tsSignIn.signInErrKind = ""
									}
									a.invalidateAllWindows()
								},
							})
						}
						a.renderTailscaleTagInputRow(c, tailscaleTagControlOpts{
							p: p, tx: tx, keyPrefix: "tailnet-signin-tags", input: &s.tsSignIn.signInTagInput,
							onAutoCommit: func() { a.commitSignInTags(true) },
							onSubmit:     func() { a.commitSignInTags(false) },
						})
						ui.Text(c, tx.ServerSignInTagsHint()).FontSize(11).TextColor(p.Muted)
					})

					// 3. Control server (optional)
					ui.Column(c).FillWidth().Gap(5).Children(func() {
						ui.Text(c, tx.ServerSignInControlLabel()).FontSize(12).FontWeight(500).TextColor(p.Text)
						kit.SettingsTextField(c, "tailnet-signin-control", &s.tsSignIn.signInControlURL, tx.ServerSignInControlLabel(), "https://controlplane.tailscale.com", 0).
							FillWidth().Font(a.monoFontFamily()).
							OnChange(func() {
								if s.tsSignIn.signInErrKind == "control" {
									s.tsSignIn.signInErrKind = ""
								}
							}).
							OnSubmit(a.submitTailnetSignIn)
						ui.Text(c, tx.ServerSignInControlHint()).FontSize(11).TextColor(p.Muted)
					})

					// Optional Auth Key disclosure for pre-authenticated / unattended enrollment
					if !s.tsSignIn.signInAuthKeyOpen {
						ui.Row(c).FillWidth().Children(func() {
							toggle := ui.ButtonBase(c.Key("tailnet-signin-toggle-authkey")).
								MinHeight(a.touchControlSize(c, 22)).Padding(0, 6).Margin(0, -6).Radius(5).Center().
								Label(tx.ServerSignInUseAuthKey())
							if toggle.Hovered() {
								toggle.Background(p.Hover)
							}
							toggle.Children(func() {
								ui.Text(c, tx.ServerSignInUseAuthKey()).FontSize(11.5).TextColor(p.Muted)
							})
							toggle.OnClick(func() {
								s.tsSignIn.signInAuthKeyOpen = true
								a.invalidateAllWindows()
							})
						})
					} else {
						ui.Column(c).FillWidth().Gap(5).Children(func() {
							ui.Text(c, tx.ServerAuthKey()).FontSize(12).FontWeight(500).TextColor(p.Text)
							kit.SettingsTextField(c, "tailnet-signin-authkey", &s.tsSignIn.signInAuthKey, tx.ServerAuthKey(), "tskey-auth-…", 0).
								FillWidth().Password().
								OnSubmit(a.submitTailnetSignIn)
							ui.Text(c, tx.ServerAuthKeyDetail()).FontSize(11).TextColor(p.Muted)
						})
					}

					if errText := a.tailnetSignInErrorText(tx); errText != "" {
						serverErrorRow(c, "tailnet-signin-error", p, tx, errText, func() {
							s.tsSignIn.signInErrKind = ""
							a.invalidateAllWindows()
						})
					}
				})
			})

			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Shrink(0).Children(func() {
				kit.SettingsButton(c, "tailnet-signin-cancel", p, tx.ServerCancel()).MinHeight(btnH).OnClick(closeSheet)
				kit.SettingsPrimaryButton(c, "tailnet-signin-submit", p, tx.ServerSignIn()).
					MinHeight(btnH).
					Disabled(s.confirmModal.busy || strings.TrimSpace(s.tsSignIn.signInHostname) == "").
					OnClick(a.submitTailnetSignIn)
			})
		})
	})
}
