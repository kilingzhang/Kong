package devices

import (
	"context"
	"net/url"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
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

func (d *Controller) renderTailscaleTagChips(c *ui.Context, o tailscaleTagControlOpts) {
	t := c.Theme()
	if len(o.tags) == 0 {
		return
	}
	ui.Row(c.Key(o.keyPrefix + "-chips")).FillWidth().Wrap().Gap(6).AlignItems(ui.Center).Children(func() {
		for _, tag := range o.tags {
			tagVal := tag
			ui.Row(c.Key(o.keyPrefix+"-chip-"+tagVal)).Height(24).Radius(6).Padding(0, 4, 0, 8).Gap(4).
				Background(o.trackColor).Border(1, t.Text.Alpha(.12)).AlignItems(ui.Center).Children(func() {
				ui.Text(c, tagVal).Font(d.host.MonoFontFamily()).FontSize(11.5).TextColor(o.p.Text).SingleLine()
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

func (d *Controller) renderTailscaleTagInputRow(c *ui.Context, o tailscaleTagControlOpts) {
	ui.Row(c.Key(o.keyPrefix + "-input-row")).Gap(6).AlignItems(ui.Center).Children(func() {
		in := kit.SettingsTextField(c, o.keyPrefix+"-input", o.input, o.tx.ServerTags(), o.tx.ServerTagInputPlaceholder(), o.fieldWidth).
			Font(d.host.MonoFontFamily()).Disabled(o.disabled).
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

// CommitMainTailscaleTags parses pending tag tokens into the server settings draft.
func (d *Controller) CommitMainTailscaleTags(onlyOnDelimiter bool) {
	s := d.host.LocalServerSnapshot()
	nextRaw, remaining, changed, invalid := appendTailscaleTags(s.Draft.AdvertiseTags, d.Tailscale.TagsInput, onlyOnDelimiter)
	d.Tailscale.TagsInput = remaining
	if invalid {
		d.Tailscale.TagsInputErr = d.host.Msg().ServerSignInTagsError()
		d.host.InvalidateAllWindows()
		return
	}
	d.Tailscale.TagsInputErr = ""
	if !changed {
		d.host.InvalidateAllWindows()
		return
	}
	d.host.UpdateLocalServerDraft(func(draft *kongproto.ServerSettings) {
		draft.AdvertiseTags = nextRaw
		if nextRaw != "" {
			draft.RestrictAccount = false
			draft.AllowTailnetMembers = true
		}
	})
	d.host.ApplyServerSettings()
}

// RemoveMainTailscaleTag deletes one tag from the server settings draft and applies it.
func (d *Controller) RemoveMainTailscaleTag(tag string) {
	s := d.host.LocalServerSnapshot()
	d.Tailscale.TagsInputErr = ""
	nextRaw := removeTailscaleTag(s.Draft.AdvertiseTags, tag)
	if nextRaw == s.Draft.AdvertiseTags && s.Status.Network.SignedIn && len(s.Status.Network.Tags) > 0 && s.Draft.AdvertiseTags == "" {
		nextRaw = removeTailscaleTag(strings.Join(s.Status.Network.Tags, ","), tag)
	}
	d.host.UpdateLocalServerDraft(func(draft *kongproto.ServerSettings) {
		draft.AdvertiseTags = nextRaw
		if nextRaw != "" {
			draft.RestrictAccount = false
			draft.AllowTailnetMembers = true
		}
	})
	d.host.ApplyServerSettings()
}

func (d *Controller) commitTailscaleNodeTags(m deviceNodeView, onlyOnDelimiter bool) {
	if !m.isIngress {
		if d.Tailscale.RemoteTagsInput == nil {
			d.Tailscale.RemoteTagsInput = make(map[string]string)
		}
		if d.Tailscale.RemoteTagsInputErr == nil {
			d.Tailscale.RemoteTagsInputErr = make(map[string]string)
		}
		nextRaw, remaining, changed, invalid := appendTailscaleTags(m.draft.AdvertiseTags, d.Tailscale.RemoteTagsInput[m.serverID], onlyOnDelimiter)
		d.Tailscale.RemoteTagsInput[m.serverID] = remaining
		if invalid {
			d.Tailscale.RemoteTagsInputErr[m.serverID] = d.host.Msg().ServerSignInTagsError()
			d.host.InvalidateAllWindows()
			return
		}
		d.Tailscale.RemoteTagsInputErr[m.serverID] = ""
		if !changed {
			d.host.InvalidateAllWindows()
			return
		}
		next := m.draft
		next.AdvertiseTags = nextRaw
		if nextRaw != "" {
			next.RestrictAccount = false
			next.AllowTailnetMembers = true
		}
		m.onApplySettings(next)
		return
	}
	d.CommitMainTailscaleTags(onlyOnDelimiter)
}

func (d *Controller) removeTailscaleNodeTag(m deviceNodeView, tag string) {
	if !m.isIngress {
		if d.Tailscale.RemoteTagsInputErr != nil {
			d.Tailscale.RemoteTagsInputErr[m.serverID] = ""
		}
		nextRaw := removeTailscaleTag(m.draft.AdvertiseTags, tag)
		if nextRaw == m.draft.AdvertiseTags && m.status.Network.SignedIn && len(m.status.Network.Tags) > 0 && m.draft.AdvertiseTags == "" {
			nextRaw = removeTailscaleTag(strings.Join(m.status.Network.Tags, ","), tag)
		}
		next := m.draft
		next.AdvertiseTags = nextRaw
		if nextRaw != "" {
			next.RestrictAccount = false
			next.AllowTailnetMembers = true
		}
		m.onApplySettings(next)
		return
	}
	d.RemoveMainTailscaleTag(tag)
}

func (d *Controller) tailscaleNodeTagsSection(c *ui.Context, p kit.Palette, tx locales.Messages, trackColor ui.Color, m deviceNodeView) {
	n := m.status.Network
	tagsDetail := tx.ServerTagsDetailSignedOut()
	if n.SignedIn {
		tagsDetail = tx.ServerTagsDetailSignedIn()
	}
	var tagsInput *string
	var tagsErr string
	draftReady := d.host.LocalServerSnapshot().DraftReady
	if !m.isIngress {
		if d.Tailscale.RemoteTagsInput == nil {
			d.Tailscale.RemoteTagsInput = make(map[string]string)
		}
		cur := d.Tailscale.RemoteTagsInput[m.serverID]
		tagsInput = &cur
		if d.Tailscale.RemoteTagsInputErr != nil {
			tagsErr = d.Tailscale.RemoteTagsInputErr[m.serverID]
		}
		draftReady = m.draft.AdvertiseTags != ""
	} else {
		tagsInput = &d.Tailscale.TagsInput
		tagsErr = d.Tailscale.TagsInputErr
	}
	displayTags := parseDisplayTags(m.draft.AdvertiseTags)
	if len(displayTags) == 0 && !draftReady && n.SignedIn && len(n.Tags) > 0 {
		displayTags = n.Tags
	}
	ui.Column(c.Key("server-tags-section-"+m.serverID)).FillWidth().Padding(9, 0).Gap(8).Children(func() {
		ui.Row(c).FillWidth().Gap(16).AlignItems(ui.Center).Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
				ui.Text(c, tx.ServerTags()).FontSize(13).TextColor(p.Text)
				ui.Text(c, tagsDetail).FontSize(11.5).TextColor(p.Muted)
			})
			d.renderTailscaleTagInputRow(c, tailscaleTagControlOpts{
				p: p, tx: tx, keyPrefix: "server-tags-" + m.serverID, input: tagsInput,
				disabled: m.disabled, fieldWidth: 180,
				onAutoCommit: func() {
					if !m.isIngress {
						d.Tailscale.RemoteTagsInput[m.serverID] = *tagsInput
					}
					d.commitTailscaleNodeTags(m, true)
				},
				onSubmit: func() {
					if !m.isIngress {
						d.Tailscale.RemoteTagsInput[m.serverID] = *tagsInput
					}
					d.commitTailscaleNodeTags(m, false)
				},
			})
		})
		if !m.isIngress {
			d.Tailscale.RemoteTagsInput[m.serverID] = *tagsInput
		}
		if len(displayTags) == 0 {
			ui.Text(c, tx.ServerNone()).FontSize(11.5).TextColor(p.Muted)
		} else {
			d.renderTailscaleTagChips(c, tailscaleTagControlOpts{
				p: p, trackColor: trackColor, tx: tx, keyPrefix: "server-tags-" + m.serverID,
				tags: displayTags, disabled: m.disabled,
				onRemove: func(tag string) { d.removeTailscaleNodeTag(m, tag) },
			})
		}
		if tagsErr != "" {
			ui.Text(c, tagsErr).FontSize(11.5).TextColor(p.Danger).Selectable()
		}
		if n.SignedIn && len(n.Tags) > 0 && !tailscaleTagsMatch(n.Tags, displayTags) {
			ui.Text(c, tx.ServerTagsPendingSyncFmt(strings.Join(n.Tags, ", "))).FontSize(11.5).TextColor(p.Warning).Selectable()
		}
	})
}

func (d *Controller) tailscaleActiveAuthURL(s LocalServerSnapshot) string {
	if u := strings.TrimSpace(s.Status.Network.AuthURL); u != "" {
		return u
	}
	return strings.TrimSpace(d.Tailscale.PendingAuthURL)
}

func (d *Controller) serverRemoteAddressDetail(tx locales.Messages, s LocalServerSnapshot) string {
	n := s.Status.Network
	if n.Address != "" {
		return n.Address
	}
	if !s.Ops.Connected {
		return tx.ServerAddrWaitingServer()
	}
	if !n.SignedIn {
		return tx.ServerAddrSignInFirst()
	}
	if !s.Draft.Serve {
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

func (d *Controller) tailscaleStatusPresentation(tx locales.Messages, s LocalServerSnapshot) (title, detail string) {
	n := s.Status.Network
	if d.Tailscale.SigningOut {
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
	if d.tailscaleActiveAuthURL(s) != "" {
		if d.Tailscale.BrowserOpenFailed {
			return tx.ServerTailscaleReadyTitle(), tx.ServerTailscaleBrowserOpenFailed()
		}
		return tx.ServerTailscaleReadyTitle(), tx.ServerTailscaleReadyDetail()
	}
	if d.Tailscale.SigningIn || (s.Draft.TailscaleEnabled && s.Draft.TailscaleMode != "off" && n.State == "starting") {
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

// OpenTailnetSignInSheet initializes and opens the Tailscale sign-in sheet for the local node.
func (d *Controller) OpenTailnetSignInSheet() {
	d.OpenTailnetSignInSheetFor(localServerID)
}

// OpenTailnetSignInSheetFor initializes and opens the Tailscale sign-in sheet for serverID.
func (d *Controller) OpenTailnetSignInSheetFor(serverID string) {
	sid := kit.NormalizeServerID(serverID)
	draft := d.host.LocalServerSnapshot().Draft
	if sid != localServerID {
		if st, ok := d.host.RemoteDeviceSnapshot(sid); ok {
			draft = st.Draft
		}
	}
	d.Tailscale.SignInTargetServerID = sid
	d.Tailscale.SignInOpen = true
	d.Tailscale.SignInHostname = strings.TrimSpace(draft.Hostname)
	if d.Tailscale.SignInHostname == "" {
		if sid == localServerID && runtime.GOOS == "darwin" {
			d.Tailscale.SignInHostname = "kong-mac"
		} else {
			d.Tailscale.SignInHostname = "kong-node"
		}
	}
	d.Tailscale.SignInTags = strings.Join(parseDisplayTags(draft.AdvertiseTags), ",")
	d.Tailscale.SignInTagInput = ""
	if isDefaultTailscaleControlURL(draft.ControlURL) {
		d.Tailscale.SignInControlURL = ""
	} else {
		d.Tailscale.SignInControlURL = strings.TrimSpace(draft.ControlURL)
	}
	d.Tailscale.SignInAuthKeyOpen = false
	d.Tailscale.SignInAuthKey = ""
	d.Tailscale.SignInErrKind = ""
	d.host.InvalidateAllWindows()
}

// CommitSignInTags validates and appends tag tokens in the Tailscale sign-in sheet.
func (d *Controller) CommitSignInTags(onlyOnDelimiter bool) bool {
	nextRaw, remaining, _, invalid := appendTailscaleTags(d.Tailscale.SignInTags, d.Tailscale.SignInTagInput, onlyOnDelimiter)
	d.Tailscale.SignInTags = nextRaw
	d.Tailscale.SignInTagInput = remaining
	if invalid {
		d.Tailscale.SignInErrKind = "tags"
		d.host.InvalidateAllWindows()
		return false
	}
	if d.Tailscale.SignInErrKind == "tags" {
		d.Tailscale.SignInErrKind = ""
	}
	d.host.InvalidateAllWindows()
	return true
}

// SubmitTailnetSignIn validates inputs, applies Tailscale settings, and starts sign-in.
func (d *Controller) SubmitTailnetSignIn() {
	if strings.TrimSpace(d.Tailscale.SignInTagInput) != "" {
		if !d.CommitSignInTags(false) {
			return
		}
	}
	normHost, normTags, normControl, errKind := validateTailnetSignInFields(d.Tailscale.SignInHostname, d.Tailscale.SignInTags, d.Tailscale.SignInControlURL)
	if errKind != "" {
		d.Tailscale.SignInErrKind = errKind
		d.host.InvalidateAllWindows()
		return
	}
	authKey := strings.TrimSpace(d.Tailscale.SignInAuthKey)
	target := kit.NormalizeServerID(d.Tailscale.SignInTargetServerID)
	if target != localServerID {
		d.Tailscale.SignInOpen = false
		d.Tailscale.SignInErrKind = ""
		d.Tailscale.SignInAuthKey = ""
		d.Tailscale.SignInTargetServerID = ""
		d.host.RemoteServerSubmitTailnetSignIn(target, normHost, normTags, normControl, authKey)
		return
	}
	s := d.host.LocalServerSnapshot()
	client := d.host.ActiveKongdClient()
	if !s.Ops.Connected || client == nil || s.Ops.Busy {
		return
	}
	d.Tailscale.SignInOpen = false
	d.Tailscale.SignInErrKind = ""
	d.Tailscale.SignInAuthKey = ""
	d.Tailscale.SignInTargetServerID = ""
	d.host.SetLocalServerErr(kit.ServerErrScopeTailscale, "")
	d.Tailscale.SigningIn = true
	d.Tailscale.BrowserOpenFailed = false
	d.Tailscale.PendingAuthURL = ""

	next := s.Draft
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
	d.host.SetLocalServerDraft(persistedDraft, false)
	d.host.ClearLocalServerSettingsQueue()

	if d.Tailscale.SignInCancel != nil {
		d.Tailscale.SignInCancel()
	}
	opCtx, opCancel := context.WithTimeout(context.Background(), 30*time.Second)
	d.Tailscale.SignInCancel = opCancel
	d.host.SetLocalServerOpsBusy(true)
	d.host.BumpLocalServerStatusSeq()
	gen := s.Gen
	d.host.InvalidateAllWindows()
	d.host.SyncTrayMenu()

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
					browserErr = d.host.OpenServerExternalURL(authURL)
				}
			}
		}
		d.host.RunServerMain(func() {
			cur := d.host.LocalServerSnapshot()
			if cur.Gen != gen {
				return
			}
			d.host.SetLocalServerOpsBusy(false)
			d.Tailscale.SignInCancel = nil
			if opCtx.Err() == context.Canceled {
				d.Tailscale.SigningIn = false
				d.Tailscale.PendingAuthURL = ""
				d.Tailscale.BrowserOpenFailed = false
				d.host.InvalidateAllWindows()
				return
			}
			if err != nil {
				d.Tailscale.SigningIn = false
				d.host.SetLocalServerErr(kit.ServerErrScopeTailscale, err.Error())
			} else {
				d.host.AcceptServerStatus(st)
				if authURL != "" && !d.host.LocalServerSnapshot().Status.Network.SignedIn {
					d.Tailscale.PendingAuthURL = authURL
					d.Tailscale.BrowserOpenFailed = browserErr != nil
				}
			}
			d.host.FlushServerEdits()
			d.host.RefreshServerStatus()
			d.host.InvalidateAllWindows()
			d.host.SyncTrayMenu()
		})
	}()
}

// ReopenTailscaleSignIn re-opens the pending Tailscale authentication URL in the browser.
func (d *Controller) ReopenTailscaleSignIn() {
	s := d.host.LocalServerSnapshot()
	u := d.tailscaleActiveAuthURL(s)
	if u == "" {
		return
	}
	err := d.host.OpenServerExternalURL(u)
	d.Tailscale.BrowserOpenFailed = err != nil
	if err != nil {
		d.host.SetLocalServerErr(kit.ServerErrScopeTailscale, err.Error())
	} else {
		d.host.ClearLocalServerErr()
	}
	d.host.InvalidateAllWindows()
}

// CancelTailscaleSignIn cancels any in-flight Tailscale login flow and logs out.
func (d *Controller) CancelTailscaleSignIn() {
	s := d.host.LocalServerSnapshot()
	if d.Tailscale.SignInCancel != nil {
		d.Tailscale.SignInCancel()
		d.Tailscale.SignInCancel = nil
	}
	d.Tailscale.SigningIn = false
	d.Tailscale.PendingAuthURL = ""
	d.Tailscale.BrowserOpenFailed = false
	d.host.SetLocalServerErr(kit.ServerErrScopeTailscale, "")
	client := d.host.ActiveKongdClient()
	if client == nil || !s.Ops.Connected {
		d.host.InvalidateAllWindows()
		return
	}
	gen := s.Gen
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err := client.Logout(ctx)
		st, stErr := client.GetStatus(ctx)
		d.host.RunServerMain(func() {
			if d.host.LocalServerSnapshot().Gen != gen {
				return
			}
			d.host.SetLocalServerOpsBusy(false)
			if err != nil {
				d.host.SetLocalServerErr(kit.ServerErrScopeTailscale, err.Error())
			} else if stErr == nil {
				d.host.AcceptServerStatus(st)
			}
			d.host.InvalidateAllWindows()
			d.host.SyncTrayMenu()
		})
	}()
	d.host.InvalidateAllWindows()
}

// SignOutTailscale signs the active ingress server out of Tailscale.
func (d *Controller) SignOutTailscale() {
	d.Tailscale.SigningOut = true
	d.host.SetLocalServerErr(kit.ServerErrScopeTailscale, "")
	gen := d.host.LocalServerSnapshot().Gen
	d.host.RunServerOperation(func(ctx context.Context, client *kongrpc.Client) error {
		err := client.Logout(ctx)
		d.host.RunServerMain(func() {
			if d.host.LocalServerSnapshot().Gen == gen {
				d.Tailscale.SigningOut = false
			}
		})
		return err
	})
}

// RetryTailscaleServe re-submits Tailscale serve settings on the ingress server.
func (d *Controller) RetryTailscaleServe() {
	s := d.host.LocalServerSnapshot()
	d.host.SetLocalServerErr(kit.ServerErrScopeServer, "")
	submitted := s.Draft
	submitted.TailscaleEnabled = true
	if submitted.TailscaleMode == "" || submitted.TailscaleMode == "off" {
		submitted.TailscaleMode = "tsnet"
	}
	submitted.Serve = true
	d.host.SetLocalServerDraft(submitted, false)
	gen := s.Gen
	d.host.RunServerOperation(func(ctx context.Context, client *kongrpc.Client) error {
		st, err := client.UpdateSettings(ctx, submitted)
		if err == nil {
			d.host.RunServerMain(func() {
				if d.host.LocalServerSnapshot().Gen == gen {
					d.host.AcceptServerStatus(st)
				}
			})
		}
		return err
	})
}

// SyncTailscaleStatus reconciles transient Tailscale sign-in/out UI flags with ServerStatus.
func (d *Controller) SyncTailscaleStatus(st kongproto.ServerStatus, opsBusy bool) {
	if st.Network.SignedIn {
		d.Tailscale.SigningIn = false
		d.Tailscale.SigningOut = false
		d.Tailscale.PendingAuthURL = ""
		d.Tailscale.BrowserOpenFailed = false
		return
	}
	if (!st.Settings.TailscaleEnabled || st.Network.State == "disabled") && !opsBusy {
		d.Tailscale.SigningIn = false
		d.Tailscale.SigningOut = false
		d.Tailscale.PendingAuthURL = ""
		d.Tailscale.BrowserOpenFailed = false
	}
}

// IsTailscaleBusy reports whether a Tailscale sign-in or sign-out is active.
func (d *Controller) IsTailscaleBusy() bool {
	return d.Tailscale.SigningIn || d.Tailscale.SigningOut
}

func (d *Controller) tailnetSignInErrorText(tx locales.Messages) string {
	switch d.Tailscale.SignInErrKind {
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

// RenderTailnetSignInDialog renders the interactive Tailscale sign-in dialog when open.
func (d *Controller) RenderTailnetSignInDialog(c *ui.Context, p kit.Palette) {
	ts := &d.Tailscale
	if !ts.SignInOpen {
		return
	}
	s := d.host.LocalServerSnapshot()
	tx := d.host.Tx(c)
	t := c.Theme()
	_, _, _, _, _, trackColor, _, popupColor := kit.SettingsSurfacesFor(t)

	closeSheet := func() {
		ts.SignInOpen = false
		ts.SignInErrKind = ""
		ts.SignInAuthKey = ""
		ts.SignInTagInput = ""
		d.host.InvalidateAllWindows()
	}

	ui.DialogBase(c.Key("tailnet-signin-sheet"), &ts.SignInOpen, func(backdrop, panel ui.Element) {
		scrimAlpha := float32(.30)
		shadowAlpha := float32(.26)
		borderAlpha := float32(.13)
		if t.Dark {
			scrimAlpha = .58
			shadowAlpha = .54
			borderAlpha = .18
		}
		backdrop.Background(ui.Hex("#000000").Alpha(scrimAlpha))
		sheet, bodyMaxH := d.host.ConfigureAdaptiveDialog(c, backdrop, panel, 448)
		panel.Background(popupColor).Shadow(0, 20, 52, 0, ui.Hex("#000000").Alpha(shadowAlpha)).Gap(14).Clip()
		d.host.StyleAdaptiveDialogPanel(c, panel, kit.AdaptiveDialogPanelOpts{Sheet: sheet, BorderColor: t.Text.Alpha(borderAlpha), DesktopRadius: 12, TopPad: 18, HorizPad: 18, BottomPad: 18})
		if d.host.BindAdaptiveSheetGesture(c, backdrop, panel, kit.AdaptiveSheetGestureOpts{Key: "tailnet-signin-sheet", Sheet: sheet, Open: &ts.SignInOpen, OnDismiss: closeSheet, BaseAlpha: scrimAlpha, BorderColor: t.Text.Alpha(borderAlpha)}) {
			return
		}
		btnH := d.host.TouchControlSize(c, 30)
		panel.Children(func() {
			c.OnShortcut(0, ui.KeyEscape, closeSheet)

			ui.Column(c).FillWidth().Gap(4).Shrink(0).Children(func() {
				ui.Text(c, tx.ServerTailscaleSignInTitle()).FontSize(14.5).FontWeight(600).TextColor(p.Text)
				ui.Text(c, tx.ServerSignInSheetDesc()).FontSize(12).TextColor(p.Muted)
			})

			ui.Scroll(c.Key("tailnet-signin-scroll")).FillWidth().MaxHeight(bodyMaxH).Shrink(1).Children(func() {
				ui.Column(c).FillWidth().Gap(14).Children(func() {
					ui.Column(c).FillWidth().Gap(5).Children(func() {
						ui.Text(c, tx.ServerSignInHostnameLabel()).FontSize(12).FontWeight(500).TextColor(p.Text)
						kit.SettingsTextField(c, "tailnet-signin-hostname", &ts.SignInHostname, tx.ServerSignInHostnameLabel(), "kong-mac", 0).
							FillWidth().AutoFocus().
							OnChange(func() {
								if ts.SignInErrKind == "hostname" {
									ts.SignInErrKind = ""
								}
							}).
							OnSubmit(d.SubmitTailnetSignIn)
						ui.Text(c, tx.ServerSignInHostnameHint()).FontSize(11).TextColor(p.Muted)
					})

					ui.Column(c).FillWidth().Gap(6).Children(func() {
						ui.Text(c, tx.ServerTags()).FontSize(12).FontWeight(500).TextColor(p.Text)
						signInTagList := parseDisplayTags(ts.SignInTags)
						if len(signInTagList) > 0 {
							d.renderTailscaleTagChips(c, tailscaleTagControlOpts{
								p: p, trackColor: trackColor, tx: tx, keyPrefix: "tailnet-signin-tags",
								tags: signInTagList,
								onRemove: func(tag string) {
									ts.SignInTags = removeTailscaleTag(ts.SignInTags, tag)
									if ts.SignInErrKind == "tags" {
										ts.SignInErrKind = ""
									}
									d.host.InvalidateAllWindows()
								},
							})
						}
						d.renderTailscaleTagInputRow(c, tailscaleTagControlOpts{
							p: p, tx: tx, keyPrefix: "tailnet-signin-tags", input: &ts.SignInTagInput,
							onAutoCommit: func() { d.CommitSignInTags(true) },
							onSubmit:     func() { d.CommitSignInTags(false) },
						})
						ui.Text(c, tx.ServerSignInTagsHint()).FontSize(11).TextColor(p.Muted)
					})

					ui.Column(c).FillWidth().Gap(5).Children(func() {
						ui.Text(c, tx.ServerSignInControlLabel()).FontSize(12).FontWeight(500).TextColor(p.Text)
						kit.SettingsTextField(c, "tailnet-signin-control", &ts.SignInControlURL, tx.ServerSignInControlLabel(), "https://controlplane.tailscale.com", 0).
							FillWidth().Font(d.host.MonoFontFamily()).
							OnChange(func() {
								if ts.SignInErrKind == "control" {
									ts.SignInErrKind = ""
								}
							}).
							OnSubmit(d.SubmitTailnetSignIn)
						ui.Text(c, tx.ServerSignInControlHint()).FontSize(11).TextColor(p.Muted)
					})

					if !ts.SignInAuthKeyOpen {
						ui.Row(c).FillWidth().Children(func() {
							toggle := ui.ButtonBase(c.Key("tailnet-signin-toggle-authkey")).
								MinHeight(d.host.TouchControlSize(c, 22)).Padding(0, 6).Margin(0, -6).Radius(5).Center().
								Label(tx.ServerSignInUseAuthKey())
							if toggle.Hovered() {
								toggle.Background(p.Hover)
							}
							toggle.Children(func() {
								ui.Text(c, tx.ServerSignInUseAuthKey()).FontSize(11.5).TextColor(p.Muted)
							})
							toggle.OnClick(func() {
								ts.SignInAuthKeyOpen = true
								d.host.InvalidateAllWindows()
							})
						})
					} else {
						ui.Column(c).FillWidth().Gap(5).Children(func() {
							ui.Text(c, tx.ServerAuthKey()).FontSize(12).FontWeight(500).TextColor(p.Text)
							kit.SettingsTextField(c, "tailnet-signin-authkey", &ts.SignInAuthKey, tx.ServerAuthKey(), "tskey-auth-…", 0).
								FillWidth().Password().
								OnSubmit(d.SubmitTailnetSignIn)
							ui.Text(c, tx.ServerAuthKeyDetail()).FontSize(11).TextColor(p.Muted)
						})
					}

					if errText := d.tailnetSignInErrorText(tx); errText != "" {
						kit.ServerErrorRow(c, "tailnet-signin-error", p, tx, errText, func() {
							ts.SignInErrKind = ""
							d.host.InvalidateAllWindows()
						})
					}
				})
			})

			ui.Row(c).FillWidth().Gap(8).Justify(ui.End).Shrink(0).Children(func() {
				kit.SettingsButton(c, "tailnet-signin-cancel", p, tx.ServerCancel()).MinHeight(btnH).OnClick(closeSheet)
				kit.SettingsPrimaryButton(c, "tailnet-signin-submit", p, tx.ServerSignIn()).
					MinHeight(btnH).
					Disabled(s.Ops.Busy || strings.TrimSpace(ts.SignInHostname) == "").
					OnClick(d.SubmitTailnetSignIn)
			})
		})
	})
}
