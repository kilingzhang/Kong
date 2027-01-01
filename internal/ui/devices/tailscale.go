package devices

import (
	"context"
	"net/url"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// An auth key signs in on its own: its status is checked every
// tailscaleSignInPoll for up to tailscaleSignInWait.
const (
	tailscaleSignInPoll = 150 * time.Millisecond
	tailscaleSignInWait = 3 * time.Second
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
	trackColor   style.Color
	tx           locales.Messages
	keyPrefix    string
	tags         func() []string
	input        *string
	fieldWidth   float32
	disabled     func() bool
	onRemove     func(string)
	onAutoCommit func()
	onSubmit     func()
}

func (d *Controller) renderTailscaleTagChips(o tailscaleTagControlOpts) {
	live.Show(func() bool { return len(o.tags()) != 0 }, func() {
		ui.Row().Key(o.keyPrefix+"-chips").Style(style.Width(style.Fill), style.Wrap(true), style.Gap(6), style.Align(style.Center)).Children(func() {
			live.View(func() {
				for _, tag := range live.Read(o.tags) {
					tagVal := tag
					ui.Row().Key(o.keyPrefix+"-chip-"+tagVal).Style(style.Height(24), style.Radius(6), style.Padding(0, 4, 0, 8), style.Gap(4), style.Background(o.trackColor), style.BorderWidth(1), style.BorderColor(style.Palette.
						Text.Alpha(.12)), style.Align(style.Center)).Children(func() {
						ui.Text(tagVal).Style(live.Style(func() style.Attr { return style.Font(d.host.MonoFontFamily()) }), style.FontSize(kit.FontLabel), style.TextColor(o.p.Text), style.SingleLine(true))
						live.Show(func() bool { return !o.disabled() && o.onRemove != nil }, func() {
							rm := ui.ButtonBase().Key(o.keyPrefix+"-rm-"+tagVal).Style(style.Width(16), style.Height(16), style.Radius(4), style.Align(style.Center), style.Justify(style.Center)).
								Label(o.tx.ServerTagRemoveTooltipFmt(tagVal)).Tooltip(o.tx.ServerTagRemoveTooltipFmt(tagVal))
							rm.Style(style.Hover(style.Background(style.Palette.Text.Alpha(.10))))
							rm.Children(func() { kit.CloseIcon.StandardView(o.p.Muted) })
							rm.OnClick(func() { o.onRemove(tagVal) })
						})
					})
				}
			})
		})
	})
}

func (d *Controller) renderTailscaleTagInputRow(o tailscaleTagControlOpts) {
	ui.Row().Key(o.keyPrefix+"-input-row").Style(style.Gap(6), style.Align(style.Center)).Children(func() {
		in := kit.SettingsTextField(o.keyPrefix+"-input", live.Field(func() *string { return o.input }), o.tx.ServerTags(), o.tx.ServerTagInputPlaceholder(), o.fieldWidth).
			OnSubmit(func() {
				if o.onSubmit != nil {
					o.onSubmit()
				}
			}).
			Style(live.Style(func() style.Attr { return style.Font(d.host.MonoFontFamily()) })).Disabled(o.disabled).
			OnChange(func() {
				if o.onAutoCommit != nil {
					o.onAutoCommit()
				}
			})
		if o.fieldWidth <= 0 {
			in.Style(style.Grow(1), style.MinWidth(0))
		}
		kit.SettingsButton(o.keyPrefix+"-add", o.p, o.tx.ServerTagAdd()).
			Style(style.Height(28)).
			Disabled(live.Of(func() bool { return o.disabled() || strings.TrimSpace(*o.input) == "" })).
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
		d.Tailscale.TagsInputErr = d.host.Tx().ServerSignInTagsError()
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
		nextRaw, remaining, changed, invalid := appendTailscaleTags(m.draft().AdvertiseTags, d.Tailscale.RemoteTagsInput[m.serverID], onlyOnDelimiter)
		d.Tailscale.RemoteTagsInput[m.serverID] = remaining
		if invalid {
			d.Tailscale.RemoteTagsInputErr[m.serverID] = d.host.Tx().ServerSignInTagsError()
			d.host.InvalidateAllWindows()
			return
		}
		d.Tailscale.RemoteTagsInputErr[m.serverID] = ""
		if !changed {
			d.host.InvalidateAllWindows()
			return
		}
		next := m.draft()
		next.AdvertiseTags = nextRaw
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
		nextRaw := removeTailscaleTag(m.draft().AdvertiseTags, tag)
		if nextRaw == m.draft().AdvertiseTags && m.status.Network.SignedIn && len(m.status.Network.Tags) > 0 && m.draft().AdvertiseTags == "" {
			nextRaw = removeTailscaleTag(strings.Join(m.status.Network.Tags, ","), tag)
		}
		next := m.draft()
		next.AdvertiseTags = nextRaw
		m.onApplySettings(next)
		return
	}
	d.RemoveMainTailscaleTag(tag)
}

func (d *Controller) tailscaleNodeTagsSection(p kit.Palette, tx locales.Messages, trackColor style.Color, m deviceNodeView) {
	live.View(func() {
		n := m.status.Network
		tagsDetail := tx.ServerTagsDetailSignedOut()
		if n.SignedIn {
			tagsDetail = tx.ServerTagsDetailSignedIn()
		}
		var tagsInput *string
		if !m.isIngress {
			live.Sync(func() {
				if d.Tailscale.RemoteTagsInput == nil {
					d.Tailscale.RemoteTagsInput = make(map[string]string)
				}
			})
			cur := live.Read(func() string { return d.Tailscale.RemoteTagsInput[m.serverID] })
			tagsInput = live.Read(func() *string { return &cur })
		} else {
			tagsInput = &d.Tailscale.TagsInput
		}
		tagsErr := live.Of(func() string {
			var tagsErr string
			if !m.isIngress {
				if d.Tailscale.RemoteTagsInputErr != nil {
					tagsErr = d.Tailscale.RemoteTagsInputErr[m.serverID]
				}
			} else {
				tagsErr = d.Tailscale.TagsInputErr
			}
			return tagsErr
		})
		displayTags := live.Of(func() []string {
			draftReady := d.host.LocalServerSnapshot().DraftReady
			if !m.isIngress {
				draftReady = m.draft().AdvertiseTags != ""
			}
			displayTags := parseDisplayTags(m.draft().AdvertiseTags)
			if len(displayTags) == 0 && !draftReady && n.SignedIn && len(n.Tags) > 0 {
				displayTags = n.Tags
			}
			return displayTags
		})
		ui.Column().Key("server-tags-section-"+m.serverID).Style(style.Width(style.Fill), style.Padding(9, 0), style.Gap(8)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Gap(16), style.Align(style.Center)).Children(func() {
				ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(2)).Children(func() {
					ui.Text(tx.ServerTags()).Style(style.FontSize(kit.FontBody), style.TextColor(p.Text))
					ui.Text(tagsDetail).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted))
				})
				d.renderTailscaleTagInputRow(tailscaleTagControlOpts{
					tags: live.Just([]string(nil)),
					p:    p, tx: tx, keyPrefix: "server-tags-" + m.serverID, input: live.Read(func() *string { return tagsInput }),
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
			live.Sync(func() {
				if !m.isIngress {
					d.Tailscale.RemoteTagsInput[m.serverID] = *tagsInput
				}
			})
			live.Show(func() bool { return len(displayTags()) == 0 }, func() {
				ui.Text(tx.ServerNone()).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted))
			}, func() {
				d.renderTailscaleTagChips(tailscaleTagControlOpts{
					p: p, trackColor: trackColor, tx: tx, keyPrefix: "server-tags-" + m.serverID,
					tags: displayTags, disabled: m.disabled,
					onRemove: func(tag string) { d.removeTailscaleNodeTag(m, tag) },
				})
			})
			live.Show(func() bool { return tagsErr() != "" }, func() {
				ui.Text(tagsErr).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Danger)).Selectable()
			})
			live.Show(func() bool { return n.SignedIn && len(n.Tags) > 0 && !tailscaleTagsMatch(n.Tags, displayTags()) }, func() {
				ui.Text(tx.ServerTagsPendingSyncFmt(strings.Join(n.Tags, ", "))).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Warning)).Selectable()
			})
		})
	})
}

func (d *Controller) tailscaleActiveAuthURL(s LocalServerSnapshot) string {
	if u := strings.TrimSpace(s.Status.Network.AuthURL); u != "" {
		return u
	}
	return strings.TrimSpace(d.Tailscale.PendingAuthURL)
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
			if authKey != "" && !st.Network.SignedIn {
				// The auth key signs in on its own; wait briefly for it.
				// PollUntil returns after its last check, so st is ours again.
				kongrpc.PollUntil(opCtx, "devices.tailscale_sign_in", tailscaleSignInPoll, tailscaleSignInWait, func(ctx context.Context) (bool, error) {
					latest, sErr := client.GetStatus(ctx)
					if sErr != nil {
						return false, sErr
					}
					st = latest
					return latest.Network.SignedIn, nil
				})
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
func (d *Controller) RenderTailnetSignInDialog(p kit.Palette) {
	ts := &d.Tailscale
	s := live.Of(func() LocalServerSnapshot { return d.host.LocalServerSnapshot() })
	tx := d.host.Tx()
	t := kit.Theme()
	_, _, _, _, _, trackColor, _, popupColor := kit.SettingsSurfacesFor(t)

	closeSheet := func() {
		ts.SignInOpen = false
		ts.SignInErrKind = ""
		ts.SignInAuthKey = ""
		ts.SignInTagInput = ""
		d.host.InvalidateAllWindows()
	}

	scrimAlpha := float32(.30)
	shadowAlpha := float32(.26)
	borderAlpha := float32(.13)
	if t.Dark {
		scrimAlpha = .58
		shadowAlpha = .54
		borderAlpha = .18
	}
	kit.Dialog(live.Field(func() *bool { return &ts.SignInOpen }), kit.DialogOpts{
		Key:   "tailnet-signin-room.Sheet",
		Width: 448, Radius: 12, Top: 18, Side: 18, Bottom: 18, Gap: 14,
		Ground: popupColor, Edge: style.Palette.Text.Alpha(borderAlpha), Shade: scrimAlpha, Shadow: style.BoxShadow{X: 0, Y: 20, Blur: 52, Spread: 0, Color: style.Hex("#000000").Alpha(shadowAlpha)},
		Shut: closeSheet,
	}, func(_ ui.Element, room kit.DialogRoom) {
		btnH := kit.WorkspaceControlSize(30)
		ui.Shortcut(0, ui.KeyEscape, closeSheet)

		ui.Column().Style(style.Width(style.Fill), style.Gap(4), style.NoShrink(true)).Children(func() {
			ui.Text(tx.ServerTailscaleSignInTitle()).Style(style.FontSize(kit.FontHeading), style.FontWeight(kit.WeightStrong), style.TextColor(p.Text))
			ui.Text(tx.ServerSignInSheetDesc()).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted))
		})

		ui.ScrollView().Key("tailnet-signin-scroll").Style(style.Width(style.Fill), live.Style(func() style.Attr { return style.MaxHeight(room.Height()) }), style.Shrink(1)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Gap(14)).Children(func() {
				ui.Column().Style(style.Width(style.Fill), style.Gap(5)).Children(func() {
					ui.Text(tx.ServerSignInHostnameLabel()).Style(style.FontSize(kit.FontLabel), style.FontWeight(kit.WeightMedium), style.TextColor(p.Text))
					kit.SettingsTextField("tailnet-signin-hostname", live.Field(func() *string { return &ts.SignInHostname }), tx.ServerSignInHostnameLabel(), "kong-mac", 0).
						OnSubmit(d.SubmitTailnetSignIn).
						Style(style.Width(style.Fill)).AutoFocus().
						OnChange(func() {
							if ts.SignInErrKind == "hostname" {
								ts.SignInErrKind = ""
							}
						})
					ui.Text(tx.ServerSignInHostnameHint()).Style(style.FontSize(kit.FontCaption), style.TextColor(p.Muted))
				})

				ui.Column().Style(style.Width(style.Fill), style.Gap(6)).Children(func() {
					ui.Text(tx.ServerTags()).Style(style.FontSize(kit.FontLabel), style.FontWeight(kit.WeightMedium), style.TextColor(p.Text))
					signInTagList := live.Of(func() []string { return parseDisplayTags(ts.SignInTags) })
					live.Show(func() bool { return len(signInTagList()) > 0 }, func() {
						d.renderTailscaleTagChips(tailscaleTagControlOpts{
							disabled: live.Just(false),
							p:        p, trackColor: trackColor, tx: tx, keyPrefix: "tailnet-signin-tags",
							tags: signInTagList,
							onRemove: func(tag string) {
								ts.SignInTags = removeTailscaleTag(ts.SignInTags, tag)
								if ts.SignInErrKind == "tags" {
									ts.SignInErrKind = ""
								}
								d.host.InvalidateAllWindows()
							},
						})
					})
					d.renderTailscaleTagInputRow(tailscaleTagControlOpts{
						disabled: live.Just(false),
						tags:     live.Just([]string(nil)),
						p:        p, tx: tx, keyPrefix: "tailnet-signin-tags", input: &ts.SignInTagInput,
						onAutoCommit: func() { d.CommitSignInTags(true) },
						onSubmit:     func() { d.CommitSignInTags(false) },
					})
					ui.Text(tx.ServerSignInTagsHint()).Style(style.FontSize(kit.FontCaption), style.TextColor(p.Muted))
				})

				ui.Column().Style(style.Width(style.Fill), style.Gap(5)).Children(func() {
					ui.Text(tx.ServerSignInControlLabel()).Style(style.FontSize(kit.FontLabel), style.FontWeight(kit.WeightMedium), style.TextColor(p.Text))
					kit.SettingsTextField("tailnet-signin-control", live.Field(func() *string { return &ts.SignInControlURL }), tx.ServerSignInControlLabel(), "https://controlplane.tailscale.com", 0).
						OnSubmit(d.SubmitTailnetSignIn).
						Style(style.Width(style.Fill), live.Style(func() style.Attr { return style.Font(d.host.MonoFontFamily()) })).
						OnChange(func() {
							if ts.SignInErrKind == "control" {
								ts.SignInErrKind = ""
							}
						})
					ui.Text(tx.ServerSignInControlHint()).Style(style.FontSize(kit.FontCaption), style.TextColor(p.Muted))
				})

				live.Show(func() bool { return !ts.SignInAuthKeyOpen }, func() {
					ui.Row().Style(style.Width(style.Fill)).Children(func() {
						toggle := ui.ButtonBase().Key("tailnet-signin-toggle-authkey").
							Style(style.MinHeight(kit.WorkspaceControlSize(22)), style.Padding(0, 6), style.Margin(0, -6), style.Radius(5), style.Align(style.Center), style.Justify(style.Center)).
							Label(tx.ServerSignInUseAuthKey())
						toggle.Style(style.Hover(style.Background(p.Hover)))
						toggle.Children(func() {
							ui.Text(tx.ServerSignInUseAuthKey()).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted))
						})
						toggle.OnClick(func() {
							ts.SignInAuthKeyOpen = true
							d.host.InvalidateAllWindows()
						})
					})
				}, func() {
					ui.Column().Style(style.Width(style.Fill), style.Gap(5)).Children(func() {
						ui.Text(tx.ServerAuthKey()).Style(style.FontSize(kit.FontLabel), style.FontWeight(kit.WeightMedium), style.TextColor(p.Text))
						kit.SettingsTextField("tailnet-signin-authkey", live.Field(func() *string { return &ts.SignInAuthKey }), tx.ServerAuthKey(), "tskey-auth-…", 0).Password(true).
							OnSubmit(d.SubmitTailnetSignIn).
							Style(style.Width(style.Fill))
						ui.Text(tx.ServerAuthKeyDetail()).Style(style.FontSize(kit.FontCaption), style.TextColor(p.Muted))
					})
				})

				live.View(func() {
					if errText := live.Read(func() string { return d.tailnetSignInErrorText(tx) }); errText != "" {
						kit.ServerErrorRow("tailnet-signin-error", p, tx, errText, func() {
							ts.SignInErrKind = ""
							d.host.InvalidateAllWindows()
						})
					}
				})
			})
		})

		ui.Row().Style(style.Width(style.Fill), style.Gap(8), style.Justify(style.End), style.NoShrink(true)).Children(func() {
			kit.SettingsButton("tailnet-signin-cancel", p, tx.ServerCancel()).Style(style.MinHeight(btnH)).OnClick(closeSheet)
			kit.SettingsPrimaryButton("tailnet-signin-submit", p, tx.ServerSignIn()).
				Style(style.MinHeight(btnH)).
				Disabled(live.Of(func() bool { return s().Ops.Busy || strings.TrimSpace(ts.SignInHostname) == "" })).
				OnClick(d.SubmitTailnetSignIn)
		})
	})

}

func isDefaultTailscaleControlURL(raw string) bool {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	return trimmed == "" || strings.EqualFold(trimmed, "https://controlplane.tailscale.com")
}

func parseDisplayTags(raw string) []string {
	var out []string
	seen := make(map[string]struct{})
	for _, item := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n' }) {
		if t := strings.TrimSpace(item); t != "" {
			if _, ok := seen[t]; !ok {
				seen[t] = struct{}{}
				out = append(out, t)
			}
		}
	}
	return out
}
