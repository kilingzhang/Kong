package bots

import (
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// renderAppEntry is the page of an app that is not added yet.
func (v *appsView) renderAppEntry(e agentproto.BotAppEntry) {
	ctl, p, tx := v.ctl, v.p, v.tx
	v.renderAbout(tx.AppAbout(e.ID, e.Description), e.Website, e.Publisher)
	if e.Auth == agentproto.BotAppAuthBrowser {
		ui.Text(tx.BotsAppsBrowserNote(e.Name)).Style(s.FontSize(kit.FontBody), s.LineHeight(1.45), s.TextColor(p.Muted))
		return
	}
	v.renderDo("bots-app-add", tx.BotsAppsConnect(), tx.BotsAppsConnecting(), nil, func() {
		ctl.addApp(tx, agentproto.BotAppAddInput{CatalogID: e.ID, Name: e.Name})
	})
}

// renderDo is the main button of a part: busy is what it says while it is at
// it. ready, unless nil, tells whether there is enough to go on.
func (v *appsView) renderDo(key, label, busy string, ready func() bool, do func()) {
	live.Else(&ready, true)
	live.From(func() bool { return v.ctl.apps.busy }, func(on bool) {
		says := label
		if on {
			says = busy
		}
		kit.SettingsPrimaryButton(key, v.p, says).Style(s.AlignSelf(s.Start)).Disabled(live.Of(func() bool { return on || !ready() })).OnClick(do)
	})
}

// renderAbout says what an app is and who made it.
func (v *appsView) renderAbout(what, website, publisher string) {
	if what == "" && website == "" && publisher == "" {
		return
	}
	c, p, tx := ui.Current(), v.p, v.tx
	ui.Column().Key("bots-app-about").Style(s.Width(s.Fill), s.Gap(6), s.Align(s.Start)).Children(func() {
		if what != "" {
			ui.Text(what).Style(s.FontSize(kit.FontBody), s.LineHeight(1.5), s.TextColor(p.Text)).Selectable()
		}
		if publisher != "" {
			ui.Text(tx.BotsAppsPublisher(publisher)).Style(s.FontSize(kit.FontLabel), s.LineHeight(1.4), s.TextColor(p.Muted))
		}
		if strings.HasPrefix(website, "https://") {
			linkButton(p, "bots-app-website", tx.BotsAppsWebsite(), func() { c.OpenURL(website) })
		}
	})
}

func linkButton(p kit.Palette, key, label string, run func()) {
	b := ui.ButtonBase().Key(key).Label(label).Style(s.MinHeight(22), s.AlignSelf(s.Start))
	lights(b, p.Accent, p.Text)
	b.Children(func() { ui.Text(label).Style(s.FontSize(kit.FontBody), s.SingleLine(true)) }).OnClick(run)
}

// renderKeyFields asks for what the user got from the app: a token, or a
// client ID with its secret.
func (v *appsView) renderKeyFields(name, auth string) {
	p, tx, f := v.p, v.tx, &v.ctl.apps.form
	canToken := auth == agentproto.BotAppAuthToken
	why := func(text string) {
		ui.Text(text).Style(s.FontSize(kit.FontBody), s.LineHeight(1.45), s.TextColor(p.Muted))
	}
	ui.Column().Key("bots-app-keys").Style(s.Width(s.Fill), s.Gap(10), s.Align(s.Start)).Children(func() {
		live.From(func() bool { return canToken && !f.useClient }, func(token bool) {
			if token {
				why(tx.BotsAppsTokenWhy(name))
				kit.SettingsTextField("bots-app-token", live.Field(func() *string { return &f.token }), tx.BotsAppsToken(), tx.BotsAppsToken(), 0).Password(true).Style(s.Width(s.Fill))
				linkButton(p, "bots-app-use-client", tx.BotsAppsUseClient(), func() { f.useClient, f.token = true, "" })
				return
			}
			why(tx.BotsAppsClientWhy(name))
			v.ctl.copyRow(p, tx, "bots-app-redirect", tx.BotsAppsRedirect(), agentproto.BotAppRedirectURL)
			v.renderClientFields()
			if canToken {
				linkButton(p, "bots-app-use-token", tx.BotsAppsUseToken(), func() { f.useClient, f.clientID, f.clientSecret = false, "", "" })
			}
		})
	})
}

func (v *appsView) renderClientFields() {
	tx, f := v.tx, &v.ctl.apps.form
	kit.SettingsTextField("bots-app-client", live.Field(func() *string { return &f.clientID }), tx.BotsAppsClientId(), tx.BotsAppsClientId(), 0).Style(s.Width(s.Fill))
	kit.SettingsTextField("bots-app-secret", live.Field(func() *string { return &f.clientSecret }), tx.BotsAppsClientSecret(), tx.BotsAppsClientSecret(), 0).Password(true).Style(s.Width(s.Fill))
}

// appPage draws the page of an app the bots have.
type appPage struct {
	*appsView
	serverID, id string
	last         agentproto.BotApp
}

// app is the app as it stands, or as it last did once it is removed.
func (v *appPage) app() agentproto.BotApp {
	if a, ok := v.ctl.host.Bots().App(v.serverID, v.id); ok {
		v.last = a
	}
	return v.last
}

func (v *appPage) failed(err error) { v.ctl.appFailed(v.tx, v.app().Name, err) }

func (v *appPage) saved(_ agentproto.BotApp, err error) { v.failed(err) }

func (v *appPage) renderName() {
	type look struct{ catalog, name string }
	v.renderHeader(func() {
		live.From(func() look { a := v.app(); return look{a.CatalogID, a.Name} }, func(a look) {
			kit.RenderAppTile(a.catalog, a.name, 28)
			v.headerName(a.name)
			more := kit.SettingsIconButton("bots-app-more", v.p, v.tx.BotsAppsMore(a.name), kit.RDMoreIcon).Tooltip(v.tx.BotsAppsMore(a.name))
			v.ctl.host.AttachAdaptiveMenuButtonLazy(v.p, more, "bots-app-menu-"+v.id, a.name, v.menu)
		})
	})
}

func (v *appPage) render() {
	ctl, p, tx := v.ctl, v.p, v.tx
	st := &ctl.apps
	type about struct{ what, website, publisher, address string }
	live.From(func() about {
		a := v.app()
		entry := ctl.catalogEntry(a.CatalogID)
		out := about{what: tx.AppAbout(a.CatalogID, a.Description), website: entry.Website}
		if ns, _, ok := strings.Cut(a.CatalogID, "/"); ok && entry.ID == "" && st.catalog[v.serverID] != nil {
			out.publisher = ns // from the public registry, whose names have a slash
		}
		switch {
		case a.CatalogID != "":
		case a.Type == agentproto.BotAppCommand:
			out.address = strings.Join(append([]string{a.Command}, a.Args...), " ")
		default:
			out.address = a.URL
		}
		return out
	}, func(a about) {
		v.renderAbout(a.what, a.website, a.publisher)
		if a.address != "" {
			ui.Text(a.address).Style(s.FontSize(kit.FontLabel), s.Font(ctl.host.MonoFontFamily()), s.LineHeight(1.4), s.TextColor(p.Muted), s.MaxLines(3), s.Ellipsis("…")).Selectable()
		}
	})
	type keys struct{ account, name, auth string }
	live.From(func() keys { a := v.app(); return keys{ctl.keysFor(a), a.Name, a.Auth} }, func(k keys) {
		if k.account != "" {
			v.renderKeys(k.account, k.name, k.auth)
		}
	})
	v.renderAccounts()
	live.Show(func() bool { acc, ok := v.app().Account(""); return ok && acc.State == agentproto.BotAppReady }, v.renderTools)
}

// keysFor returns the account the page asks a token or a client ID for, or "".
func (ctl *Controller) keysFor(a agentproto.BotApp) string {
	f := ctl.apps.form
	if a.Type != agentproto.BotAppRemote {
		return ""
	}
	if _, ok := a.Account(f.account); ok && f.account != "" {
		return f.account
	}
	if f.useClient || needsClient(a) && a.State() != agentproto.BotAppReady {
		for _, acc := range a.Accounts {
			if acc.State == agentproto.BotAppNeedsAuth {
				return acc.ID
			}
		}
	}
	return ""
}

func (ctl *Controller) catalogEntry(id string) agentproto.BotAppEntry {
	list := ctl.apps.catalog[ctl.apps.serverID]
	if i := slices.IndexFunc(list, func(e agentproto.BotAppEntry) bool { return e.ID == id }); i >= 0 && id != "" {
		return list[i]
	}
	return agentproto.BotAppEntry{}
}

// renderKeys asks for the client ID or token an added app still lacks, and
// signs in with it.
func (v *appPage) renderKeys(account, name, auth string) {
	ctl, tx := v.ctl, v.tx
	st := &ctl.apps
	ready := func() bool {
		return strings.TrimSpace(st.form.token) != "" || strings.TrimSpace(st.form.clientID) != ""
	}
	ui.Column().Key("bots-app-keys-form").Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
		v.renderKeyFields(name, auth)
		v.renderDo("bots-app-keys-ok", tx.BotsAppsConnect(), tx.BotsAppsConnect(), ready, func() {
			in := agentproto.BotAppSignInInput{AppID: v.id, AccountID: account, Token: strings.TrimSpace(st.form.token)}
			if in.Token != "" {
				ctl.signInApp(tx, v.serverID, name, in)
				return
			}
			id, secret := strings.TrimSpace(st.form.clientID), strings.TrimSpace(st.form.clientSecret)
			st.busy, st.err = true, ""
			ctl.host.Bots().UpdateAppAsync(v.serverID, agentproto.BotAppUpdateInput{ID: v.id, ClientID: &id, ClientSecret: &secret}, func(_ agentproto.BotApp, err error) {
				st.busy = false
				if err != nil {
					ctl.appFailed(tx, name, err)
					return
				}
				ctl.signInApp(tx, v.serverID, name, in)
			})
		})
	})
}

// signsIn reports an app that can have accounts.
func signsIn(a agentproto.BotApp) bool {
	return a.Type == agentproto.BotAppRemote && a.Auth != agentproto.BotAppAuthNone
}

// accountName is what the user calls an account, or its number.
func accountName(tx locales.Messages, a agentproto.BotApp, id string) string {
	i := max(0, slices.IndexFunc(a.Accounts, func(acc agentproto.BotAppAccount) bool { return acc.ID == id }))
	if i < len(a.Accounts) && a.Accounts[i].Label != "" {
		return a.Accounts[i].Label
	}
	return tx.BotsAppsAccount(i + 1)
}

func (v *appPage) renderAccounts() {
	appsSection(v.p, "accounts", v.tx.BotsAppsAccounts(), func() {
		live.Each(func() []agentproto.BotAppAccount { return v.app().Accounts }, func(acc agentproto.BotAppAccount) string { return acc.ID },
			func(id string, now func() agentproto.BotAppAccount) {
				live.From(func() accountLine { return v.account(now()) }, func(l accountLine) { v.renderAccount(id, l) })
			})
		live.Show(func() bool {
			a := v.app()
			return signsIn(a) && a.State() != agentproto.BotAppNeedsAuth && len(a.Accounts) < agentproto.MaxBotAppAccounts
		}, func() {
			linkButton(v.p, "bots-app-account-add", v.tx.BotsAppsAddAccount(), v.addAccount)
		})
	})
}

// addAccount asks for a name, and signs in with the account it makes.
func (v *appPage) addAccount() {
	v.askAccountLabel(v.tx.BotsAppsAddAccount(), "", func(label string) {
		before := v.app()
		v.ctl.host.Bots().SaveAppAccountAsync(v.serverID, agentproto.BotAppAccountInput{AppID: v.id, Label: label}, func(next agentproto.BotApp, err error) {
			if err != nil {
				v.failed(err)
				return
			}
			for _, acc := range next.Accounts {
				if _, had := before.Account(acc.ID); !had {
					v.ctl.ConnectApp(v.tx, v.serverID, v.id, acc.ID)
				}
			}
		})
	})
}

func (v *appPage) askAccountLabel(title, value string, save func(string)) {
	v.ctl.prompt = promptState{open: true, title: title, label: v.tx.BotsAppsAccountLabel(), value: value, limit: agentproto.MaxBotLabelRunes, save: save}
}

// accountLine is what the page says of one account.
type accountLine struct {
	name  string // to call it by
	named bool   // the line begins with the name
	state string
	tone  s.Color
	// problem is why it does not work, and do what the button at the end does.
	problem string
	do      accountDo
	menu    bool
}

type accountDo int

const (
	accountNothing accountDo = iota
	accountReopen            // show the sign-in page again, or give up
	accountSignIn
	accountRetry
)

func (v *appPage) account(acc agentproto.BotAppAccount) accountLine {
	a := v.app()
	l := accountLine{name: accountName(v.tx, a, acc.ID), named: len(a.Accounts) > 1 || acc.Label != ""}
	l.state, l.tone = appState(v.tx, v.p, acc.State)
	signIn, busy := v.ctl.host.Bots().AppSignIn(v.serverID, v.id, acc.ID)
	switch {
	case busy && signIn.URL != "" && !signIn.Finishing:
		l.state, l.tone, l.do = v.tx.BotsAppsInBrowser(), v.p.Muted, accountReopen
	case busy:
		l.state, l.tone = v.tx.BotsAppsConnecting(), v.p.Muted
	case acc.ID == v.ctl.keysFor(a):
	case acc.State == agentproto.BotAppNeedsAuth:
		l.do = accountSignIn
	case acc.State == agentproto.BotAppFailed:
		l.do = accountRetry
	}
	if !busy {
		l.problem, l.menu = acc.Error, signsIn(a)
	}
	return l
}

func (v *appPage) renderAccount(id string, l accountLine) {
	b, p, tx := v.ctl.host.Bots(), v.p, v.tx
	ui.Row().Key("bots-app-account-"+id).Style(s.Width(s.Fill), s.MinWidth(0), s.MinHeight(kit.WorkspaceControlSize(34)), s.Gap(10), s.Align(s.Center)).Children(func() {
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(3), s.Align(s.Start)).Children(func() {
			if l.named {
				ui.Text(l.name).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"))
			}
			renderAppState(l.state, l.tone)
			if l.problem != "" {
				ui.Text(l.problem).Style(s.FontSize(kit.FontLabel), s.LineHeight(1.4), s.TextColor(p.Danger), s.MaxLines(4), s.Ellipsis("…")).Selectable()
			}
		})
		connect := func() { v.ctl.ConnectApp(tx, v.serverID, v.id, id) }
		switch l.do {
		case accountReopen:
			kit.SettingsButton("bots-app-reopen-"+id, p, tx.BotsAppsReopen()).OnClick(func() { b.ReopenAppSignIn(v.serverID, v.id, id) })
			kit.SettingsButton("bots-app-cancel-"+id, p, tx.BotsCancel()).OnClick(func() { b.CancelAppSignIn(v.serverID, v.id, id) })
		case accountSignIn:
			press(kit.SettingsPrimaryButton("bots-app-auth-"+id, p, tx.BotsAppsAuthenticate()), connect)
		case accountRetry:
			press(kit.SettingsButton("bots-app-again-"+id, p, tx.BotsAppsTryAgain()), connect)
		}
		if l.menu {
			more := kit.SettingsIconButton("bots-app-account-more-"+id, p, tx.BotsAppsMore(l.name), kit.RDMoreIcon).Tooltip(tx.BotsAppsMore(l.name))
			v.ctl.host.AttachAdaptiveMenuButtonLazy(p, more, "bots-app-account-menu-"+id, l.name, func() []kit.ActionSheetItem { return v.accountMenu(id) })
		}
	})
}

func (v *appPage) accountMenu(id string) []kit.ActionSheetItem {
	ctl, tx, b := v.ctl, v.tx, v.ctl.host.Bots()
	a := v.app()
	acc, _ := a.Account(id)
	items := []kit.ActionSheetItem{{Label: tx.BotsAppsAccountRename(), Run: func() {
		v.askAccountLabel(tx.BotsAppsAccountRename(), acc.Label, func(label string) {
			b.SaveAppAccountAsync(v.serverID, agentproto.BotAppAccountInput{AppID: v.id, AccountID: id, Label: label}, v.saved)
		})
	}}}
	if acc.State != agentproto.BotAppNeedsAuth {
		items = append(items, kit.ActionSheetItem{Label: tx.BotsAppsAccountAgain(), Run: func() {
			if needsClient(a) {
				ctl.apps.form = appForm{account: id}
				return
			}
			ctl.signInApp(tx, v.serverID, a.Name, agentproto.BotAppSignInInput{AppID: v.id, AccountID: id})
		}})
	} else if a.Type == agentproto.BotAppRemote && a.ClientID == "" && !needsClient(a) {
		items = append(items, kit.ActionSheetItem{Label: tx.BotsAppsUseClient(), Run: func() { ctl.apps.form = appForm{account: id, useClient: true} }})
	}
	return append(items, kit.ActionSheetItem{Separator: true}, kit.ActionSheetItem{Label: tx.BotsAppsAccountRemove(), Destructive: true, Run: func() {
		ctl.confirm = confirmState{open: true, title: tx.BotsAppsRemoveTitle(accountName(tx, a, id)), desc: tx.BotsAppsAccountRemoveDesc(), label: tx.BotsAppsAccountRemove(), danger: true, run: func(closeDialog func()) {
			b.RemoveAppAccountAsync(v.serverID, agentproto.BotAppAccountInput{AppID: v.id, AccountID: id}, func(next agentproto.BotApp, err error) {
				closeDialog()
				v.saved(next, err)
			})
		}}
	}})
}

// loadTools asks what the app can do, once for each time its page opens.
func (v *appPage) loadTools() {
	st, key := &v.ctl.apps, v.toolsKey()
	if st.toolsFor == key || st.toolsLoading == key {
		return
	}
	st.toolsLoading = key
	v.ctl.host.Bots().AppToolsAsync(v.serverID, v.id, "", func(list []agentproto.BotAppTool, err error) {
		if st.toolsLoading != key {
			return
		}
		st.toolsLoading, st.toolsFor, st.tools = "", key, list
		v.failed(err)
	})
}

func (v *appPage) toolsKey() string { return v.serverID + "/" + v.id }

// renderTools lists what the app can do.
func (v *appPage) renderTools() {
	st, p, tx := &v.ctl.apps, v.p, v.tx
	live.Sync(func() {
		if st.view == appsApp && st.appID == v.id {
			v.loadTools()
		}
	})
	note := func(text string) {
		ui.Text(text).Style(s.FontSize(kit.FontBody), s.TextColor(p.Muted))
	}
	type known struct {
		loaded, failed bool
		tools          []agentproto.BotAppTool
	}
	appsSection(p, "tools", tx.BotsAppsTools(), func() {
		live.From(func() known {
			if st.toolsFor != v.toolsKey() {
				return known{}
			}
			return known{true, st.err != "", st.tools}
		}, func(k known) {
			switch {
			case !k.loaded:
				note(tx.BotsAppsConnecting())
			case len(k.tools) == 0 && !k.failed:
				note(tx.BotsAppsToolsNone())
			}
			for _, tool := range k.tools {
				renderAppTool(p, tx, tool)
			}
		})
	})
}

func renderAppTool(p kit.Palette, tx locales.Messages, tool agentproto.BotAppTool) {
	ui.Column().Key("bots-app-tool-"+tool.Name).Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(2), s.Padding(4, 0)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(kit.FirstNonEmptyString(tool.Title, tool.Name)).
				Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Shrink(1), s.MinWidth(0))
			if tool.ReadOnly {
				ui.Text(tx.BotsAppsToolReads()).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.SingleLine(true), s.NoShrink(true))
			}
		})
		if what := strings.Join(strings.Fields(tool.Description), " "); what != "" {
			ui.Text(what).Style(s.FontSize(kit.FontLabel), s.LineHeight(1.4), s.TextColor(p.Muted), s.MaxLines(2), s.Ellipsis("…"))
		}
	})
}

// menu is what the user can do with an added app.
func (v *appPage) menu() []kit.ActionSheetItem {
	ctl, tx, name := v.ctl, v.tx, v.app().Name
	return []kit.ActionSheetItem{
		{Label: tx.BotsAppsRename(), Run: func() {
			ctl.prompt = promptState{open: true, title: tx.BotsAppsRename(), label: tx.BotsAppsName(), value: name, limit: agentproto.MaxBotNameRunes, save: func(name string) {
				ctl.host.Bots().UpdateAppAsync(v.serverID, agentproto.BotAppUpdateInput{ID: v.id, Name: &name}, v.saved)
			}}
		}},
		{Separator: true},
		{Label: tx.BotsAppsRemove(), Destructive: true, Run: func() {
			ctl.confirm = confirmState{open: true, title: tx.BotsAppsRemoveTitle(name), desc: tx.BotsAppsRemoveDesc(), label: tx.BotsAppsRemove(), danger: true, run: func(closeDialog func()) {
				ctl.host.Bots().RemoveAppAsync(v.serverID, v.id, func(err error) {
					closeDialog()
					v.failed(err)
				})
			}}
		}},
	}
}
