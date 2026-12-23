package bots

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// renderAppEntry is the page of an app that is not added yet.
func (ctl *Controller) renderAppEntry(c *ui.Context, p kit.Palette, tx locales.Messages, e agentproto.BotAppEntry) {
	st := &ctl.apps
	ctl.appAbout(c, p, tx, tx.AppAbout(e.ID, e.Description), e.Website, e.Publisher)
	in := agentproto.BotAppAddInput{CatalogID: e.ID, Name: e.Name}
	ready := true
	if e.Auth == agentproto.BotAppAuthClientID || e.Auth == agentproto.BotAppAuthToken {
		ready = ctl.renderKeyFields(c, p, tx, e.Name, e.Auth, e.SetupURL)
		in.ClientID, in.ClientSecret, in.Token = strings.TrimSpace(st.form.clientID), strings.TrimSpace(st.form.clientSecret), strings.TrimSpace(st.form.token)
	}
	label := tx.BotsAppsConnect()
	if st.busy {
		label = tx.BotsAppsConnecting()
	}
	kit.SettingsPrimaryButton(c, "bots-app-add", p, label).AlignSelf(ui.Start).Disabled(st.busy || !ready).OnClick(func() { ctl.addApp(tx, in) })
}

// appAbout says what an app is and who made it.
func (ctl *Controller) appAbout(c *ui.Context, p kit.Palette, tx locales.Messages, what, website, publisher string) {
	if what == "" && website == "" && publisher == "" {
		return
	}
	ui.Column(c.Key("bots-app-about")).FillWidth().Gap(6).AlignItems(ui.Start).Children(func() {
		if what != "" {
			ui.Text(c, what).FontSize(kit.FontBody).LineHeight(1.5).TextColor(p.Text).Selectable()
		}
		if publisher != "" {
			ui.Text(c, tx.BotsAppsPublisher(publisher)).FontSize(kit.FontLabel).LineHeight(1.4).TextColor(p.Muted)
		}
		if strings.HasPrefix(website, "https://") {
			linkButton(c, p, "bots-app-website", tx.BotsAppsWebsite(), func() { c.Services().OpenURL(website) })
		}
	})
}

func linkButton(c *ui.Context, p kit.Palette, key, label string, run func()) {
	b := ui.ButtonBase(c.Key(key)).MinHeight(22).AlignSelf(ui.Start).Label(label)
	tone := p.Accent
	if kit.TouchHover(c, b) || b.Pressed() {
		tone = p.Text
	}
	b.Children(func() { ui.Text(c, label).FontSize(kit.FontBody).TextColor(tone).SingleLine() })
	b.OnClick(run)
}

// renderKeyFields asks for what the user got from the app: a token, or a
// client ID with its secret. It reports whether that is filled in.
func (ctl *Controller) renderKeyFields(c *ui.Context, p kit.Palette, tx locales.Messages, name, auth, setupURL string) bool {
	f := &ctl.apps.form
	canToken := auth == agentproto.BotAppAuthToken
	why := func(text string) {
		ui.Text(c, text).FontSize(kit.FontBody).LineHeight(1.45).TextColor(p.Muted)
		if setupURL != "" {
			linkButton(c, p, "bots-app-setup", tx.BotsAppsSetup(), func() { c.Services().OpenURL(setupURL) })
		}
	}
	ui.Column(c.Key("bots-app-keys")).FillWidth().Gap(10).AlignItems(ui.Start).Children(func() {
		if canToken && !f.useClient {
			why(tx.BotsAppsTokenWhy(name))
			kit.SettingsTextField(c, "bots-app-token", &f.token, tx.BotsAppsToken(), tx.BotsAppsToken(), 0).FillWidth().Password()
			linkButton(c, p, "bots-app-use-client", tx.BotsAppsUseClient(), func() { f.useClient, f.token = true, "" })
			return
		}
		why(tx.BotsAppsClientWhy(name))
		ctl.copyRow(c, p, tx, "bots-app-redirect", tx.BotsAppsRedirect(), agentproto.BotAppRedirectURL)
		ctl.clientFields(c, tx)
		if canToken {
			linkButton(c, p, "bots-app-use-token", tx.BotsAppsUseToken(), func() { f.useClient, f.clientID, f.clientSecret = false, "", "" })
		}
	})
	return strings.TrimSpace(f.token) != "" || strings.TrimSpace(f.clientID) != ""
}

func (ctl *Controller) clientFields(c *ui.Context, tx locales.Messages) {
	f := &ctl.apps.form
	kit.SettingsTextField(c, "bots-app-client", &f.clientID, tx.BotsAppsClientId(), tx.BotsAppsClientId(), 0).FillWidth()
	kit.SettingsTextField(c, "bots-app-secret", &f.clientSecret, tx.BotsAppsClientSecret(), tx.BotsAppsClientSecret(), 0).FillWidth().Password()
}

// renderApp is the page of an app the bots have.
func (ctl *Controller) renderApp(c *ui.Context, p kit.Palette, tx locales.Messages, a agentproto.BotApp) {
	st := &ctl.apps
	entry := ctl.catalogEntry(a.CatalogID)
	publisher := ""
	if a.CatalogID != "" && entry.ID == "" && st.catalog[st.serverID] != nil {
		publisher, _, _ = strings.Cut(a.CatalogID, "/")
	}
	ctl.appAbout(c, p, tx, tx.AppAbout(a.CatalogID, a.Description), entry.Website, publisher)
	if a.CatalogID == "" {
		address := a.URL
		if a.Type == agentproto.BotAppCommand {
			address = strings.Join(append([]string{a.Command}, a.Args...), " ")
		}
		ui.Text(c, address).FontSize(kit.FontLabel).Font(ctl.host.MonoFontFamily()).LineHeight(1.4).TextColor(p.Muted).MaxLines(3).Ellipsis("…").Selectable()
	}
	if account := ctl.keysFor(a); account != "" {
		ctl.renderAppKeys(c, p, tx, a, account)
	}
	ctl.renderAccounts(c, p, tx, a)
	if acc, ok := a.Account(""); ok && acc.State == agentproto.BotAppReady {
		ctl.renderAppTools(c, p, tx, a)
	}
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

// renderAppKeys asks for the client ID or token an added app still lacks, and signs in with it.
func (ctl *Controller) renderAppKeys(c *ui.Context, p kit.Palette, tx locales.Messages, a agentproto.BotApp, account string) {
	st := &ctl.apps
	ui.Column(c.Key("bots-app-keys-form")).FillWidth().Gap(12).Children(func() {
		ready := ctl.renderKeyFields(c, p, tx, a.Name, a.Auth, ctl.catalogEntry(a.CatalogID).SetupURL)
		kit.SettingsPrimaryButton(c, "bots-app-keys-ok", p, tx.BotsAppsConnect()).AlignSelf(ui.Start).Disabled(!ready || st.busy).OnClick(func() {
			sid, in := st.serverID, agentproto.BotAppSignInInput{AppID: a.ID, AccountID: account, Token: strings.TrimSpace(st.form.token)}
			if in.Token != "" {
				ctl.signInApp(tx, sid, a.Name, in)
				return
			}
			id, secret := strings.TrimSpace(st.form.clientID), strings.TrimSpace(st.form.clientSecret)
			st.busy, st.err = true, ""
			ctl.host.Bots().UpdateAppAsync(sid, agentproto.BotAppUpdateInput{ID: a.ID, ClientID: &id, ClientSecret: &secret}, func(_ agentproto.BotApp, err error) {
				st.busy = false
				if err != nil {
					ctl.appFailed(tx, a.Name, err)
					return
				}
				ctl.signInApp(tx, sid, a.Name, in)
			})
		})
	})
}

// signsIn reports an app that can have accounts.
func signsIn(a agentproto.BotApp) bool {
	return a.Type == agentproto.BotAppRemote && a.Auth != agentproto.BotAppAuthNone
}

func accountName(tx locales.Messages, a agentproto.BotApp, i int) string {
	if label := a.Accounts[i].Label; label != "" {
		return label
	}
	return tx.BotsAppsAccount(i + 1)
}

func (ctl *Controller) renderAccounts(c *ui.Context, p kit.Palette, tx locales.Messages, a agentproto.BotApp) {
	appsSection(c, p, "accounts", tx.BotsAppsAccounts(), func() {
		for i := range a.Accounts {
			ctl.renderAccount(c, p, tx, a, i)
		}
		if !signsIn(a) || a.State() == agentproto.BotAppNeedsAuth || len(a.Accounts) >= agentproto.MaxBotAppAccounts {
			return
		}
		linkButton(c, p, "bots-app-account-add", tx.BotsAppsAddAccount(), func() {
			sid := ctl.apps.serverID
			ctl.askAccountLabel(tx, tx.BotsAppsAddAccount(), "", func(label string) {
				ctl.host.Bots().SaveAppAccountAsync(sid, agentproto.BotAppAccountInput{AppID: a.ID, Label: label}, func(next agentproto.BotApp, err error) {
					if err != nil {
						ctl.appFailed(tx, a.Name, err)
						return
					}
					for _, acc := range next.Accounts {
						if _, had := a.Account(acc.ID); !had {
							ctl.ConnectApp(tx, sid, a.ID, acc.ID)
						}
					}
				})
			})
		})
	})
}

func (ctl *Controller) askAccountLabel(tx locales.Messages, title, value string, save func(string)) {
	ctl.prompt = promptState{open: true, title: title, label: tx.BotsAppsAccountLabel(), value: value, limit: agentproto.MaxBotLabelRunes, save: save}
}

func (ctl *Controller) renderAccount(c *ui.Context, p kit.Palette, tx locales.Messages, a agentproto.BotApp, i int) {
	b, sid, acc := ctl.host.Bots(), ctl.apps.serverID, a.Accounts[i]
	state, tone := appState(c, tx, p, acc.State)
	signIn, busy := b.AppSignIn(sid, a.ID, acc.ID)
	inBrowser := busy && signIn.URL != "" && !signIn.Finishing
	if inBrowser {
		state, tone = tx.BotsAppsInBrowser(), p.Muted
	} else if busy {
		state, tone = tx.BotsAppsConnecting(), p.Muted
	}
	ui.Row(c.Key("bots-app-account-" + acc.ID)).FillWidth().MinWidth(0).MinHeight(ctl.host.TouchControlSize(c, 34)).Gap(10).AlignItems(ui.Center).Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Gap(3).AlignItems(ui.Start).Children(func() {
			if len(a.Accounts) > 1 || acc.Label != "" {
				ui.Text(c, accountName(tx, a, i)).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…")
			}
			renderAppState(c, state, tone)
			if acc.Error != "" && !busy {
				ui.Text(c, acc.Error).FontSize(kit.FontLabel).LineHeight(1.4).TextColor(p.Danger).MaxLines(4).Ellipsis("…").Selectable()
			}
		})
		connect := func() {
			ctl.host.TouchHapticSelection(c)
			ctl.ConnectApp(tx, sid, a.ID, acc.ID)
		}
		switch {
		case inBrowser:
			kit.SettingsButton(c, "bots-app-reopen-"+acc.ID, p, tx.BotsAppsReopen()).OnClick(func() { b.ReopenAppSignIn(sid, a.ID, acc.ID) })
			kit.SettingsButton(c, "bots-app-cancel-"+acc.ID, p, tx.BotsCancel()).OnClick(func() { b.CancelAppSignIn(sid, a.ID, acc.ID) })
		case busy, acc.State == agentproto.BotAppConnecting, acc.ID == ctl.keysFor(a):
		case acc.State == agentproto.BotAppNeedsAuth:
			kit.SettingsPrimaryButton(c, "bots-app-auth-"+acc.ID, p, tx.BotsAppsAuthenticate()).OnClick(connect)
		case acc.State == agentproto.BotAppFailed:
			kit.SettingsButton(c, "bots-app-again-"+acc.ID, p, tx.BotsAppsTryAgain()).OnClick(connect)
		}
		if signsIn(a) && !busy {
			name := accountName(tx, a, i)
			more := kit.SettingsIconButton(c, "bots-app-account-more-"+acc.ID, p, tx.BotsAppsMore(name), kit.RDMoreIcon).Tooltip(tx.BotsAppsMore(name))
			ctl.host.AttachAdaptiveMenuButtonLazy(c, p, more, "bots-app-account-menu-"+acc.ID, name, func() []kit.ActionSheetItem {
				return ctl.accountMenu(tx, sid, a, i)
			})
		}
	})
}

func (ctl *Controller) accountMenu(tx locales.Messages, sid string, a agentproto.BotApp, i int) []kit.ActionSheetItem {
	b, acc := ctl.host.Bots(), a.Accounts[i]
	done := func(_ agentproto.BotApp, err error) { ctl.appFailed(tx, a.Name, err) }
	items := []kit.ActionSheetItem{{Label: tx.BotsAppsAccountRename(), Run: func() {
		ctl.askAccountLabel(tx, tx.BotsAppsAccountRename(), acc.Label, func(label string) {
			b.SaveAppAccountAsync(sid, agentproto.BotAppAccountInput{AppID: a.ID, AccountID: acc.ID, Label: label}, done)
		})
	}}}
	if acc.State != agentproto.BotAppNeedsAuth {
		items = append(items, kit.ActionSheetItem{Label: tx.BotsAppsAccountAgain(), Run: func() {
			if needsClient(a) {
				ctl.apps.form = appForm{account: acc.ID}
				return
			}
			ctl.signInApp(tx, sid, a.Name, agentproto.BotAppSignInInput{AppID: a.ID, AccountID: acc.ID})
		}})
	} else if a.Type == agentproto.BotAppRemote && a.ClientID == "" && !needsClient(a) {
		items = append(items, kit.ActionSheetItem{Label: tx.BotsAppsUseClient(), Run: func() { ctl.apps.form = appForm{account: acc.ID, useClient: true} }})
	}
	return append(items, kit.ActionSheetItem{Separator: true}, kit.ActionSheetItem{Label: tx.BotsAppsAccountRemove(), Destructive: true, Run: func() {
		ctl.confirm = confirmState{open: true, title: tx.BotsAppsRemoveTitle(accountName(tx, a, i)), desc: tx.BotsAppsAccountRemoveDesc(), label: tx.BotsAppsAccountRemove(), danger: true, run: func(closeDialog func()) {
			b.RemoveAppAccountAsync(sid, agentproto.BotAppAccountInput{AppID: a.ID, AccountID: acc.ID}, func(next agentproto.BotApp, err error) {
				closeDialog()
				done(next, err)
			})
		}}
	}})
}

// renderAppTools lists what the app can do.
func (ctl *Controller) renderAppTools(c *ui.Context, p kit.Palette, tx locales.Messages, a agentproto.BotApp) {
	st := &ctl.apps
	key := st.serverID + "/" + a.ID
	if st.toolsFor != key && st.toolsLoading != key {
		st.toolsLoading = key
		ctl.host.Bots().AppToolsAsync(st.serverID, a.ID, "", func(list []agentproto.BotAppTool, err error) {
			if st.toolsLoading != key {
				return
			}
			st.toolsLoading, st.toolsFor, st.tools = "", key, list
			ctl.appFailed(tx, a.Name, err)
		})
	}
	appsSection(c, p, "tools", tx.BotsAppsTools(), func() {
		switch {
		case st.toolsFor != key:
			ui.Text(c, tx.BotsAppsConnecting()).FontSize(kit.FontBody).TextColor(p.Muted)
		case len(st.tools) == 0 && st.err == "":
			ui.Text(c, tx.BotsAppsToolsNone()).FontSize(kit.FontBody).TextColor(p.Muted)
		}
		for _, tool := range st.tools {
			ui.Column(c.Key("bots-app-tool-"+tool.Name)).FillWidth().MinWidth(0).Gap(2).Padding(4, 0).Children(func() {
				ui.Row(c).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
					ui.Text(c, kit.FirstNonEmptyString(tool.Title, tool.Name)).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0)
					if tool.ReadOnly {
						ui.Text(c, tx.BotsAppsToolReads()).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Shrink(0)
					}
				})
				if what := strings.TrimSpace(tool.Description); what != "" {
					ui.Text(c, strings.Join(strings.Fields(what), " ")).FontSize(kit.FontLabel).LineHeight(1.4).TextColor(p.Muted).MaxLines(2).Ellipsis("…")
				}
			})
		}
	})
}

// appMenu is what the user can do with an added app.
func (ctl *Controller) appMenu(c *ui.Context, p kit.Palette, tx locales.Messages, a agentproto.BotApp) {
	sid := ctl.apps.serverID
	more := kit.SettingsIconButton(c, "bots-app-more", p, tx.BotsAppsMore(a.Name), kit.RDMoreIcon).Tooltip(tx.BotsAppsMore(a.Name))
	ctl.host.AttachAdaptiveMenuButtonLazy(c, p, more, "bots-app-menu-"+a.ID, a.Name, func() []kit.ActionSheetItem {
		return []kit.ActionSheetItem{
			{Label: tx.BotsAppsRename(), Run: func() {
				ctl.prompt = promptState{open: true, title: tx.BotsAppsRename(), label: tx.BotsAppsName(), value: a.Name, limit: agentproto.MaxBotNameRunes, save: func(name string) {
					ctl.host.Bots().UpdateAppAsync(sid, agentproto.BotAppUpdateInput{ID: a.ID, Name: &name}, func(_ agentproto.BotApp, err error) { ctl.appFailed(tx, a.Name, err) })
				}}
			}},
			{Separator: true},
			{Label: tx.BotsAppsRemove(), Destructive: true, Run: func() {
				ctl.confirm = confirmState{open: true, title: tx.BotsAppsRemoveTitle(a.Name), desc: tx.BotsAppsRemoveDesc(), label: tx.BotsAppsRemove(), danger: true, run: func(closeDialog func()) {
					ctl.host.Bots().RemoveAppAsync(sid, a.ID, func(err error) {
						closeDialog()
						ctl.appFailed(tx, a.Name, err)
					})
				}}
			}},
		}
	})
}
