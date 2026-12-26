package bots

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

// What the Connect apps dialog shows.
const (
	appsList   = ""
	appsEntry  = "entry"  // an app one can add
	appsApp    = "app"    // an app that is added
	appsCustom = "custom" // the form for any other app
)

// appSearchDelay is how long typing rests before the public registry is asked.
const appSearchDelay = 350 * time.Millisecond

// appsState is the Connect apps dialog: the apps of one computer's bots.
type appsState struct {
	open     bool
	serverID string
	view     string
	entry    agentproto.BotAppEntry // for appsEntry
	appID    string                 // for appsApp
	busy     bool
	err      string

	query     string
	typedAt   time.Time
	searched  string // the query found is for
	searching string
	found     agentproto.BotAppSearchResult
	catalog   map[string][]agentproto.BotAppEntry // by computer

	tools        []agentproto.BotAppTool
	toolsFor     string
	toolsLoading string

	form appForm
	// listScroll is the list's place, and scroll that of what it opened, which
	// a finger pulled aside by swipe on the phone.
	listScroll, scroll ui.ScrollState
	swipe              ui.Point
}

// appForm holds what the user types about an app.
type appForm struct {
	clientID, clientSecret, token string
	// useClient asks for a client ID where a token or nothing would do.
	useClient bool
	// account is the one the key fields sign in. Empty takes the first that needs it.
	account string

	name, url, command, args string
	kind                     int // 0 remote, 1 command
	headers                  []agentproto.BotAppHeader
}

// OpenApps opens Connect apps for the computer the primary Bot lives on.
func (ctl *Controller) OpenApps() { ctl.openAppsOf(ctl.appsHome()) }

// appsHome is the computer whose apps Connect apps starts with.
func (ctl *Controller) appsHome() string {
	if e, ok := ctl.host.Bots().Primary(); ok && !e.Offline {
		return e.ServerID
	}
	if ids := ctl.appHosts(); len(ids) > 0 {
		return ids[0]
	}
	return ""
}

// appNames are the apps that are added there.
func (ctl *Controller) appNames() []string {
	var names []string
	for _, a := range ctl.host.Bots().Apps(ctl.appsHome()) {
		names = append(names, a.Name)
	}
	return names
}

func (ctl *Controller) openAppsOf(serverID string) {
	catalog := ctl.apps.catalog
	if catalog == nil {
		catalog = map[string][]agentproto.BotAppEntry{}
	}
	ctl.apps = appsState{open: true, serverID: serverID, catalog: catalog}
	ctl.loadCatalog()
}

// OpenApp opens Connect apps on one app.
func (ctl *Controller) OpenApp(serverID, appID string) {
	ctl.openAppsOf(serverID)
	ctl.showApp(appID)
}

func (ctl *Controller) closeApps() {
	ctl.apps = appsState{catalog: ctl.apps.catalog}
}

// appHosts lists the connected computers that have bots, or every connected one.
func (ctl *Controller) appHosts() []string {
	all := ctl.host.ConnectedServerIDs()
	with := slices.DeleteFunc(slices.Clone(all), func(sid string) bool {
		return !slices.ContainsFunc(ctl.host.Bots().All(), func(e agentchat.BotEntry) bool { return e.ServerID == sid })
	})
	if len(with) == 0 {
		return all
	}
	return with
}

func (ctl *Controller) loadCatalog() {
	sid := ctl.apps.serverID
	ctl.host.Bots().AppCatalogAsync(sid, func(list []agentproto.BotAppEntry, err error) {
		if err == nil {
			ctl.apps.catalog[sid] = list
		} else if ctl.apps.serverID == sid {
			ctl.apps.err = ctl.host.FormatError(err)
		}
	})
}

// show moves to another part of the dialog.
func (ctl *Controller) showApps(view string) {
	st := &ctl.apps
	st.view, st.err, st.form, st.scroll = view, "", appForm{}, ui.ScrollState{}
	st.toolsFor, st.toolsLoading, st.tools = "", "", nil
}

func (ctl *Controller) showApp(appID string) {
	ctl.showApps(appsApp)
	ctl.apps.appID = appID
}

// needsClient reports an app that lets in only clients registered with it,
// as long as it has no client ID.
func needsClient(a agentproto.BotApp) bool {
	return a.ClientID == "" && (a.Auth == agentproto.BotAppAuthClientID || a.Auth == agentproto.BotAppAuthToken)
}

// ConnectApp signs in to an app, from its page or a card in a chat. An app
// that needs a client ID or a token first opens on its page.
func (ctl *Controller) ConnectApp(tx locales.Messages, serverID, appID, accountID string) {
	b := ctl.host.Bots()
	a, ok := b.App(serverID, appID)
	if !ok {
		ctl.host.QueueToast("error", tx.BotsAppsSignInFailed(tx.BotsApps()), tx.BotsGone())
		return
	}
	acc, _ := a.Account(accountID)
	if acc.State == agentproto.BotAppFailed {
		b.AppToolsAsync(serverID, appID, accountID, func(_ []agentproto.BotAppTool, err error) { ctl.appFailed(tx, a.Name, err) })
		return
	}
	if needsClient(a) {
		if !ctl.apps.open || ctl.apps.view != appsApp || ctl.apps.appID != appID {
			ctl.OpenApp(serverID, appID)
		}
		ctl.apps.form.account = accountID
		return
	}
	ctl.signInApp(tx, serverID, a.Name, agentproto.BotAppSignInInput{AppID: appID, AccountID: accountID})
}

func (ctl *Controller) signInApp(tx locales.Messages, serverID, name string, in agentproto.BotAppSignInInput) {
	words := agentchat.SignInWords{Done: tx.BotsAppsPageDone(name), Failed: tx.BotsAppsPageFailed(name), Close: tx.BotsAppsPageClose()}
	ctl.apps.err = ""
	ctl.host.Bots().SignInAppAsync(serverID, in, words, func(err error) {
		if err == nil {
			ctl.apps.form = appForm{}
		}
		ctl.appFailed(tx, name, err)
	})
}

// appFailed says what went wrong: in the dialog when it is open, else as a toast.
func (ctl *Controller) appFailed(tx locales.Messages, name string, err error) {
	switch {
	case err == nil, errors.Is(err, agentchat.ErrAppSignInCancelled):
	case ctl.apps.open:
		ctl.apps.err = ctl.host.FormatError(err)
	default:
		ctl.toastError(tx.BotsAppsSignInFailed(name), err)
	}
}

// addApp adds an app and goes on with its sign-in when it needs one.
func (ctl *Controller) addApp(tx locales.Messages, in agentproto.BotAppAddInput) {
	st := &ctl.apps
	if st.busy {
		return
	}
	st.busy, st.err = true, ""
	sid := st.serverID
	ctl.host.Bots().AddAppAsync(sid, in, func(a agentproto.BotApp, err error) {
		st.busy = false
		if err != nil {
			ctl.appFailed(tx, in.Name, err)
			return
		}
		if st.open && st.serverID == sid {
			ctl.showApp(a.ID)
		}
		if a.State() == agentproto.BotAppNeedsAuth && !needsClient(a) {
			ctl.ConnectApp(tx, sid, a.ID, a.Accounts[0].ID)
		}
	})
}

func (ctl *Controller) renderApps(c *ui.Context, p kit.Palette) {
	tx := ctl.host.Tx(c)
	st := &ctl.apps
	ctl.dialog(c, dialogSpec{key: "bots-apps", open: &st.open, width: 640, close: ctl.closeApps, body: func(maxH float32) {
		a, have := ctl.host.Bots().App(st.serverID, st.appID)
		if st.view == appsApp && !have {
			ctl.showApps(appsList)
		}
		back := func() { ctl.showApps(appsList) }
		foot := dialogFoot(c)
		part := func(view string) func() {
			return func() {
				switch view {
				case appsApp:
					ctl.appHeader(c, p, tx, a.CatalogID, a.Name, func() { ctl.appMenu(c, p, tx, a) })
				case appsEntry:
					ctl.appHeader(c, p, tx, st.entry.ID, st.entry.Name, nil)
				case appsCustom:
					ctl.appHeader(c, p, tx, "", tx.BotsAppsCustom(), nil)
				default:
					ctl.renderAppsTop(c, p, tx)
				}
				// One height for every part, with or without an error, keeps the dialog
				// still while moving through it.
				_, winH := c.Size()
				h, scroll := max(240, min(520, winH-220)), &st.scroll
				if view == appsList {
					h -= 62 // its top is taller by this much
					scroll = &st.listScroll
				}
				h = min(maxH, h)
				// The area reaches into the dialog's margins: a row's highlight and the
				// scrollbar have their place there, beside the text, and the list runs
				// on to the dialog's lower edge.
				ui.Column(c.Key("bots-apps-body")).Height(h + foot).FillWidth().MinWidth(0).Gap(14).Children(func() {
					if view == st.view {
						dialogError(c, p, "bots-apps-err", st.err)
					}
					ui.Scroll(c.Key("bots-apps-scroll")).TrackScroll(scroll).Grow(1).MinHeight(0).AlignSelf(ui.Stretch).Margin(0, -14).Children(func() {
						ui.Column(c).FillWidth().MinWidth(0).Gap(18).Padding(0, 14, 6+foot, 14).Children(func() {
							switch view {
							case appsApp:
								ctl.renderApp(c, p, tx, a)
							case appsEntry:
								ctl.renderAppEntry(c, p, tx, st.entry)
							case appsCustom:
								ctl.renderCustomApp(c, p, tx)
							default:
								ctl.renderAppsList(c, p, tx)
							}
						})
					})
				})
			}
		}
		level := kit.SwipeLevel{Key: "bots-apps-part", Name: st.view, Inset: dialogPadX, Foot: foot, Gap: dialogGap}
		if st.view == appsApp {
			level.Name += st.appID
		}
		if st.view != appsList {
			level.Back, level.Under = back, part(appsList)
		}
		kit.BackSwipe{Offset: &st.swipe}.Level(c, level, part(st.view))
	}})
}

// appHeader is the top of a part with a way back to the list.
func (ctl *Controller) appHeader(c *ui.Context, p kit.Palette, tx locales.Messages, catalogID, name string, trailing func()) {
	ui.Row(c.Key("bots-apps-header")).MinWidth(0).Margin(-4, 0, 0, -8).Gap(8).AlignItems(ui.Center).Children(func() {
		kit.SettingsIconButton(c, "bots-apps-back", p, tx.BotsBack(), kit.BackIcon).Tooltip(tx.BotsBack()).OnClick(func() {
			ctl.host.TouchHapticSelection(c)
			ctl.showApps(appsList)
		})
		if ctl.apps.view != appsCustom {
			kit.RenderAppTile(c, catalogID, name, 28)
		}
		ui.Text(c, name).FontSize(kit.FontHeading).FontWeight(kit.WeightStrong).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).MinWidth(0)
		if trailing != nil {
			trailing()
		}
	})
}

func (ctl *Controller) renderAppsTop(c *ui.Context, p kit.Palette, tx locales.Messages) {
	st := &ctl.apps
	dialogTitle(c, p, tx.BotsApps(), tx.BotsAppsDesc(ctl.host.ServerLabel(st.serverID)))
	ui.Row(c.Key("bots-apps-top")).FillWidth().MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
		in := kit.SettingsTextField(c, "bots-apps-search", &st.query, tx.BotsAppsSearch(), tx.BotsAppsSearch(), 0).Grow(1).MinWidth(0).MaxLength(100)
		if !kit.UsesTouchControls(c) {
			in.AutoFocus()
		}
		if in.Changed() {
			st.typedAt = c.Now()
		}
		if len(ctl.appHosts()) > 1 {
			before := st.serverID
			ctl.hostPicker(c, tx, "bots-apps-host", &st.serverID, ctl.appHosts())
			if st.serverID != before {
				st.err, st.searched = "", ""
				ctl.loadCatalog()
			}
		}
	})
}

// searchRegistry asks for more apps once the user stops typing.
func (ctl *Controller) searchRegistry(c *ui.Context, query string) {
	st := &ctl.apps
	if query == st.searched || query == st.searching {
		return
	}
	if left := appSearchDelay - c.Now().Sub(st.typedAt); left > 0 {
		c.After(left)
		return
	}
	st.searching = query
	ctl.host.Bots().SearchAppsAsync(st.serverID, query, func(res agentproto.BotAppSearchResult, err error) {
		if st.searching != query {
			return
		}
		st.searching, st.searched = "", query
		res.RegistryFailed = res.RegistryFailed || err != nil
		st.found = res
	})
}

func (ctl *Controller) renderAppsList(c *ui.Context, p kit.Palette, tx locales.Messages) {
	st := &ctl.apps
	query := strings.Join(strings.Fields(st.query), " ")
	words := strings.Fields(strings.ToLower(query))
	matches := func(texts ...string) bool {
		hay := strings.ToLower(strings.Join(texts, " "))
		return !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(hay, w) })
	}
	installed := ctl.host.Bots().Apps(st.serverID)
	added := func(e agentproto.BotAppEntry) bool {
		return slices.ContainsFunc(installed, func(a agentproto.BotApp) bool { return a.CatalogID == e.ID })
	}
	shown := slices.DeleteFunc(slices.Clone(installed), func(a agentproto.BotApp) bool { return !matches(a.Name, tx.AppAbout(a.CatalogID, a.Description)) })
	own := slices.DeleteFunc(slices.Clone(st.catalog[st.serverID]), func(e agentproto.BotAppEntry) bool {
		return added(e) || !matches(e.ID, e.Name, e.Description, tx.AppAbout(e.ID, ""))
	})
	var more []agentproto.BotAppEntry
	if query != "" {
		ctl.searchRegistry(c, query)
		if st.searched == query {
			more = slices.DeleteFunc(slices.Clone(st.found.Found), func(e agentproto.BotAppEntry) bool { return e.Official || added(e) })
		}
	}
	device := ctl.renderDeviceApps(c, p, tx, matches)
	if len(shown) > 0 {
		appsSection(c, p, "installed", tx.BotsAppsInstalled(), func() {
			for _, a := range shown {
				ctl.renderInstalledRow(c, p, tx, a)
			}
		})
	}
	if len(own) > 0 {
		appsSection(c, p, "all", tx.BotsAppsAll(), func() { ctl.renderEntries(c, p, own) })
	}
	if query != "" {
		switch {
		case st.searched != query:
			ui.Text(c, tx.BotsAppsSearching()).FontSize(kit.FontBody).TextColor(p.Muted)
		case len(more) > 0:
			appsSection(c, p, "more", tx.BotsAppsRegistry(), func() { ctl.renderEntries(c, p, more) })
		case st.found.RegistryFailed:
			ui.Text(c, tx.BotsAppsRegistryFailed()).FontSize(kit.FontBody).LineHeight(1.4).TextColor(p.Muted)
		case len(shown)+len(own) == 0 && !device:
			ui.Text(c, tx.BotsAppsNone()).FontSize(kit.FontBody).LineHeight(1.4).TextColor(p.Muted)
		}
	}
	add := ui.ButtonBase(c.Key("bots-apps-custom")).AlignSelf(ui.Start).MinHeight(ctl.host.TouchControlSize(c, 30)).Margin(0, 0, 0, -8).Padding(0, 8).Radius(7).Gap(7).
		AlignItems(ui.Center).Label(tx.BotsAppsCustom())
	if kit.TouchHover(c, add) || add.Pressed() {
		add.Background(p.Hover)
	}
	add.Children(func() {
		kit.AddIcon.DrawView(c, 12, p.Accent, 0, true)
		ui.Text(c, tx.BotsAppsCustom()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Accent).SingleLine()
	})
	add.OnClick(func() {
		ctl.host.TouchHapticSelection(c)
		ctl.showApps(appsCustom)
	})
}

func appsSection(c *ui.Context, p kit.Palette, key, title string, body func()) {
	ui.Column(c.Key("bots-apps-" + key)).FillWidth().MinWidth(0).Gap(6).Children(func() {
		sectionTitle(c, p, title, "")
		body()
	})
}

// appRow is the surface of an app in the list.
func appRow(c *ui.Context, p kit.Palette, key, label, description string) ui.Element {
	row := ui.ButtonBase(c.Key(key)).Row().MinWidth(0).Padding(8).Gap(10).Radius(9).AlignItems(ui.Center).Label(label).Description(description)
	if row.Pressed() {
		row.Background(p.Pressed)
	} else if kit.TouchHover(c, row) {
		row.Background(p.Hover)
	}
	kit.ApplyHoverColorTransition(c, row)
	return row
}

func (ctl *Controller) renderInstalledRow(c *ui.Context, p kit.Palette, tx locales.Messages, a agentproto.BotApp) {
	state, tone := appState(c, tx, p, a.State())
	if acc, ok := a.Account(""); ok {
		if _, busy := ctl.host.Bots().AppSignIn(ctl.apps.serverID, a.ID, acc.ID); busy {
			state, tone = tx.BotsAppsInBrowser(), p.Muted
		}
	}
	row := appRow(c, p, "bots-app-"+a.ID, a.Name, state).Margin(0, -8)
	row.Children(func() {
		kit.RenderAppTile(c, a.CatalogID, a.Name, 32)
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, a.Name).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…")
			if about := tx.AppAbout(a.CatalogID, a.Description); about != "" {
				ui.Text(c, about).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Ellipsis("…")
			}
		})
		renderAppState(c, state, tone)
		kit.WSChevronRightIcon.DrawView(c, 11, p.Muted.Alpha(.7), 0, true)
	})
	row.OnClick(func() {
		ctl.host.TouchHapticSelection(c)
		ctl.showApp(a.ID)
	})
}

func renderAppState(c *ui.Context, state string, tone ui.Color) {
	ui.Row(c).Gap(6).Shrink(0).AlignItems(ui.Center).Children(func() {
		ui.Box(c).Size(6, 6).Radius(3).Background(tone)
		ui.Text(c, state).FontSize(kit.FontLabel).TextColor(c.Theme().Text.Alpha(.68)).SingleLine()
	})
}

// appState says where an app or an account stands.
func appState(c *ui.Context, tx locales.Messages, p kit.Palette, state string) (string, ui.Color) {
	colors := kit.SidebarSessionStatusColors(c.Theme().Dark)
	switch state {
	case agentproto.BotAppReady:
		return tx.BotsAppsReady(), colors.Completed
	case agentproto.BotAppConnecting:
		return tx.BotsAppsConnecting(), colors.Running
	case agentproto.BotAppFailed:
		return tx.BotsAppsFailed(), colors.Failed
	}
	return tx.BotsAppsNeedsAuth(), p.Warning
}

// renderEntries lists apps one can add, side by side where there is room.
func (ctl *Controller) renderEntries(c *ui.Context, p kit.Palette, entries []agentproto.BotAppEntry) {
	columns := 2
	if w, _ := c.Size(); w < 600 {
		columns = 1
	}
	ui.Column(c).MinWidth(0).Margin(0, -8).Gap(2).Children(func() {
		for line := range slices.Chunk(entries, columns) {
			ui.Row(c.Key("bots-apps-line-" + line[0].ID)).FillWidth().MinWidth(0).Gap(4).Children(func() {
				for _, e := range line {
					ctl.renderEntry(c, p, e)
				}
				for range columns - len(line) {
					ui.Box(c).Grow(1).Basis(0)
				}
			})
		}
	})
}

func (ctl *Controller) renderEntry(c *ui.Context, p kit.Palette, e agentproto.BotAppEntry) {
	about := ctl.host.Tx(c).AppAbout(e.ID, e.Description)
	row := appRow(c, p, "bots-app-entry-"+e.ID, e.Name, about).Grow(1).Basis(0)
	row.Children(func() {
		kit.RenderAppTile(c, e.ID, e.Name, 32)
		ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
			ui.Text(c, e.Name).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Ellipsis("…")
			sub := about
			if e.Publisher != "" {
				sub = e.Publisher + " · " + sub
			}
			if e.Auth == agentproto.BotAppAuthBrowser {
				sub = ctl.host.Tx(c).BotsAppsBrowser() + " · " + sub
			}
			ui.Text(c, sub).FontSize(kit.FontLabel).LineHeight(1.35).TextColor(p.Muted).MaxLines(2).Ellipsis("…")
		})
	})
	row.OnClick(func() {
		ctl.host.TouchHapticSelection(c)
		ctl.showApps(appsEntry)
		ctl.apps.entry = e
	})
}
