package bots

import (
	"errors"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
	// listScroll is the list's place, and scroll that of what it opened.
	listScroll, scroll *ui.ScrollState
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
	ctl.apps = appsState{open: true, serverID: serverID, catalog: ctl.apps.catalog, listScroll: ui.NewScrollState(), scroll: ui.NewScrollState()}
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
			// Another map, for what shows the list to notice.
			next := map[string][]agentproto.BotAppEntry{sid: list}
			for id, list := range ctl.apps.catalog {
				if id != sid {
					next[id] = list
				}
			}
			ctl.apps.catalog = next
		} else if ctl.apps.serverID == sid {
			ctl.apps.err = ctl.host.FormatError(err)
		}
	})
}

// showApps moves to another part of the dialog.
func (ctl *Controller) showApps(view string) {
	st := &ctl.apps
	st.view, st.err, st.form, st.scroll = view, "", appForm{}, ui.NewScrollState()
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

// appsView draws the Connect apps dialog.
type appsView struct {
	ctl *Controller
	p   kit.Palette
	tx  locales.Messages
}

func (ctl *Controller) renderApps(p kit.Palette, tx locales.Messages) {
	ctl.dialog(dialogSpec{key: "bots-apps", open: func() *bool { return &ctl.apps.open }, width: 640, close: ctl.closeApps, body: func(maxH func() float32) {
		v := &appsView{ctl: ctl, p: p, tx: tx}
		live.Sync(func() {
			st := &ctl.apps
			if _, have := ctl.host.Bots().App(st.serverID, st.appID); st.view == appsApp && !have {
				ctl.showApps(appsList)
			}
		})
		kit.SwipeLevels[string]{
			At: func() string {
				if st := &ctl.apps; st.view == appsApp {
					return appsApp + "/" + st.appID
				}
				return ctl.apps.view
			},
			From:  func(name string) (string, bool) { return appsList, name != appsList },
			Draw:  func(name string) { v.renderPart(name, maxH) },
			Back:  func() { ctl.showApps(appsList) },
			Inset: dialogPadX, Gap: dialogGap, Foot: dialogFoot,
		}.Show()
	}})
}

// renderPart draws the list, or what was opened from it.
func (v *appsView) renderPart(name string, maxH func() float32) {
	ctl, c := v.ctl, ui.Current()
	st := &ctl.apps
	less, scroll := float32(0), st.scroll
	var body func()
	switch view, id, _ := strings.Cut(name, "/"); view {
	case appsApp:
		page := &appPage{appsView: v, serverID: st.serverID, id: id}
		page.renderName()
		body = page.render
	case appsEntry:
		entry := st.entry
		v.renderHeader(func() {
			kit.RenderAppTile(entry.ID, entry.Name, 28)
			v.headerName(entry.Name)
		})
		body = func() { v.renderAppEntry(entry) }
	case appsCustom:
		v.renderHeader(func() { v.headerName(v.tx.BotsAppsCustom()) })
		body = v.renderCustomApp
	default:
		v.renderTop()
		less, scroll, body = 62, st.listScroll, v.renderList // its top is taller by this much
	}
	// One height for every part, with or without an error, keeps the dialog
	// still while moving through it. The area reaches into the dialog's margins:
	// a row's highlight and the scrollbar have their place there, beside the
	// text, and the list runs on to the dialog's lower edge.
	height := func() float32 {
		return min(maxH(), max(240, min(520, c.Size().Get().Height-220))-less) + dialogFoot()
	}
	ui.Column().Key("bots-apps-body").Style(s.Height(height), s.Width(s.Fill), s.MinWidth(0), s.Gap(14)).Children(func() {
		dialogError(v.p, "bots-apps-err", func() string {
			if st.view != name && !strings.HasPrefix(name, st.view+"/") {
				return ""
			}
			return st.err
		})
		ui.ScrollView().Key("bots-apps-scroll").TrackScroll(scroll).Style(s.Grow(1), s.MinHeight(0), s.AlignSelf(s.Stretch), s.Margin(0, -14)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(18), s.Dynamic(func() s.Attr { return s.Padding(0, 14, 6+dialogFoot(), 14) })).Children(body)
		})
	})
}

// renderHeader is the top of a part with a way back to the list.
func (v *appsView) renderHeader(content func()) {
	ui.Row().Key("bots-apps-header").Style(s.MinWidth(0), s.Margin(-4, 0, 0, -8), s.Gap(8), s.Align(s.Center)).Children(func() {
		back := kit.SettingsIconButton("bots-apps-back", v.p, v.tx.BotsBack(), kit.BackIcon).Tooltip(v.tx.BotsBack())
		press(back, func() { v.ctl.showApps(appsList) })
		content()
	})
}

func (v *appsView) headerName(name string) {
	ui.Text(name).Style(s.FontSize(kit.FontHeading), s.FontWeight(kit.WeightStrong), s.TextColor(v.p.Text), s.SingleLine(true), s.Ellipsis("…"), s.Grow(1), s.MinWidth(0))
}

// renderTop heads the list, with the search and the computer.
func (v *appsView) renderTop() {
	ctl, p, tx, c := v.ctl, v.p, v.tx, ui.Current()
	st := &ctl.apps
	live.From(func() string { return ctl.host.ServerLabel(st.serverID) }, func(home string) {
		dialogTitle(p, tx.BotsApps(), tx.BotsAppsDesc(home))
	})
	ui.Row().Key("bots-apps-top").Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(8), s.Align(s.Center)).Children(func() {
		in := kit.SettingsTextField("bots-apps-search", live.Field(func() *string { return &st.query }), tx.BotsAppsSearch(), tx.BotsAppsSearch(), 0).
			MaxLength(100).OnChange(func() { st.typedAt = c.Now() }).Style(s.Grow(1), s.MinWidth(0))
		if !kit.UsesTouchControls() {
			in.AutoFocus()
		}
		live.Show(func() bool { return len(ctl.appHosts()) > 1 }, func() {
			home := live.Via(func() string { return st.serverID }, func(sid string) {
				st.serverID, st.err, st.searched = sid, "", ""
				ctl.loadCatalog()
			})
			kit.SettingsSelect(home, func() []kit.SelectOption { return ctl.computers(ctl.appHosts()) }).Key("bots-apps-host").Label(tx.BotsFieldHome())
		})
	})
}

// wanted is what the user searches for.
func (st *appsState) wanted() string { return strings.Join(strings.Fields(st.query), " ") }

// searchRegistry asks for more apps once the user stops typing.
func (ctl *Controller) searchRegistry(now time.Time) {
	st := &ctl.apps
	query := st.wanted()
	if query == "" || query == st.searched || query == st.searching {
		return
	}
	if left := appSearchDelay - now.Sub(st.typedAt); left > 0 {
		live.Again(left)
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

// appsFound is what the list has for the words in the search field.
type appsFound struct {
	device    []deviceApp
	installed []agentproto.BotApp
	own, more []agentproto.BotAppEntry
	// note stands where more apps would: they are looked for, or there are none.
	note string
}

func (v *appsView) find() appsFound {
	ctl, tx := v.ctl, v.tx
	st := &ctl.apps
	query := st.wanted()
	words := strings.Fields(strings.ToLower(query))
	matches := func(texts ...string) bool {
		hay := strings.ToLower(strings.Join(texts, " "))
		return !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(hay, w) })
	}
	installed := ctl.host.Bots().Apps(st.serverID)
	added := func(e agentproto.BotAppEntry) bool {
		return slices.ContainsFunc(installed, func(a agentproto.BotApp) bool { return a.CatalogID == e.ID })
	}
	out := appsFound{
		device:    ctl.deviceApps(tx, matches),
		installed: slices.DeleteFunc(slices.Clone(installed), func(a agentproto.BotApp) bool { return !matches(a.Name, tx.AppAbout(a.CatalogID, a.Description)) }),
		own: slices.DeleteFunc(slices.Clone(st.catalog[st.serverID]), func(e agentproto.BotAppEntry) bool {
			return added(e) || !matches(e.ID, e.Name, e.Description, tx.AppAbout(e.ID, ""))
		}),
	}
	if query == "" {
		return out
	}
	if st.searched != query {
		out.note = tx.BotsAppsSearching()
		return out
	}
	out.more = slices.DeleteFunc(slices.Clone(st.found.Found), func(e agentproto.BotAppEntry) bool { return e.Official || added(e) })
	switch {
	case len(out.more) > 0:
	case st.found.RegistryFailed:
		out.note = tx.BotsAppsRegistryFailed()
	case len(out.installed)+len(out.own)+len(out.device) == 0:
		out.note = tx.BotsAppsNone()
	}
	return out
}

func (v *appsView) renderList() {
	ctl, p, tx, c := v.ctl, v.p, v.tx, ui.Current()
	live.Sync(func() { ctl.searchRegistry(c.Now()) })
	found := live.Memo(v.find)
	v.renderDeviceApps(func() []deviceApp { return found().device })
	live.Show(func() bool { return len(found().installed) > 0 }, func() {
		appsSection(p, "installed", tx.BotsAppsInstalled(), func() {
			live.Each(func() []agentproto.BotApp { return found().installed }, func(a agentproto.BotApp) string { return a.ID }, v.renderInstalled)
		})
	})
	v.renderEntries("all", tx.BotsAppsAll(), func() []agentproto.BotAppEntry { return found().own })
	v.renderEntries("more", tx.BotsAppsRegistry(), func() []agentproto.BotAppEntry { return found().more })
	live.From(func() string { return found().note }, func(note string) {
		if note != "" {
			ui.Text(note).Style(s.FontSize(kit.FontBody), s.LineHeight(1.4), s.TextColor(p.Muted))
		}
	})
	add := ui.ButtonBase().Key("bots-apps-custom").Label(tx.BotsAppsCustom()).
		Style(s.AlignSelf(s.Start), s.MinHeight(kit.WorkspaceControlSize(30)), s.Margin(0, 0, 0, -8), s.Padding(0, 8), s.Radius(7), s.Gap(7), s.Align(s.Center))
	fills(add, p.Hover, p.Hover)
	add.Children(func() {
		kit.AddIcon.DrawView(12, p.Accent, 0, true)
		ui.Text(tx.BotsAppsCustom()).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Accent), s.SingleLine(true))
	})
	press(add, func() { ctl.showApps(appsCustom) })
}

func appsSection(p kit.Palette, key, title string, body func()) {
	ui.Column().Key("bots-apps-"+key).Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(6)).Children(func() {
		sectionTitle(p, title, "")
		body()
	})
}

// appRow is the surface of an app in the list.
func appRow(p kit.Palette, key, label, description string) ui.Element {
	row := ui.ButtonBase().Key(key).Label(label).Description(description).Style(s.MinWidth(0), s.Padding(8), s.Gap(10), s.Radius(9), s.Align(s.Center))
	fills(row, p.Hover, p.Pressed)
	kit.ApplyHoverColorTransition(row)
	return row
}

func (v *appsView) renderInstalled(id string, app func() agentproto.BotApp) {
	ctl, p, tx := v.ctl, v.p, v.tx
	type line struct {
		catalog, name, about, state string
		tone                        s.Color
	}
	live.From(func() line {
		a := app()
		l := line{catalog: a.CatalogID, name: a.Name, about: tx.AppAbout(a.CatalogID, a.Description)}
		l.state, l.tone = appState(tx, p, a.State())
		if acc, ok := a.Account(""); ok {
			if _, busy := ctl.host.Bots().AppSignIn(ctl.apps.serverID, a.ID, acc.ID); busy {
				l.state, l.tone = tx.BotsAppsInBrowser(), p.Muted
			}
		}
		return l
	}, func(l line) {
		row := appRow(p, "bots-app-"+id, l.name, l.state).Style(s.Margin(0, -8))
		row.Children(func() {
			kit.RenderAppTile(l.catalog, l.name, 32)
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
				ui.Text(l.name).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(p.Text), s.SingleLine(true), s.Ellipsis("…"))
				if l.about != "" {
					ui.Text(l.about).Style(s.FontSize(kit.FontLabel), s.TextColor(p.Muted), s.SingleLine(true), s.Ellipsis("…"))
				}
			})
			renderAppState(l.state, l.tone)
			kit.WSChevronRightIcon.DrawView(11, p.Muted.Alpha(.7), 0, true)
		})
		press(row, func() { ctl.showApp(id) })
	})
}

func renderAppState(state string, tone s.Color) {
	ui.Row().Style(s.Gap(6), s.NoShrink(true), s.Align(s.Center)).Children(func() {
		kit.RenderStatusDot(6, tone)
		ui.Text(state).Style(s.FontSize(kit.FontLabel), s.TextColor(kit.Theme().Text.Alpha(.68)), s.SingleLine(true))
	})
}

// appState says where an app or an account stands.
func appState(tx locales.Messages, p kit.Palette, state string) (string, s.Color) {
	colors := kit.SidebarSessionStatusColors(kit.IsDark())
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
func (v *appsView) renderEntries(key, title string, entries func() []agentproto.BotAppEntry) {
	c := ui.Current()
	live.Show(func() bool { return len(entries()) > 0 }, func() {
		appsSection(v.p, key, title, func() {
			columns := func() s.TrackList {
				if c.Size().Get().Width < 600 {
					return s.Repeat(1, s.Fr(1))
				}
				return s.Repeat(2, s.Fr(1))
			}
			ui.Box().Style(s.Columns(columns), s.MinWidth(0), s.Margin(0, -8), s.GapX(4), s.GapY(2)).Children(func() {
				live.Each(entries, func(e agentproto.BotAppEntry) string { return e.ID }, func(_ string, entry func() agentproto.BotAppEntry) {
					live.From(entry, v.renderEntry)
				})
			})
		})
	})
}

func (v *appsView) renderEntry(e agentproto.BotAppEntry) {
	about := v.tx.AppAbout(e.ID, e.Description)
	sub := about
	if e.Publisher != "" {
		sub = e.Publisher + " · " + sub
	}
	if e.Auth == agentproto.BotAppAuthBrowser {
		sub = v.tx.BotsAppsBrowser() + " · " + sub
	}
	row := appRow(v.p, "bots-app-entry-"+e.ID, e.Name, about)
	row.Children(func() {
		kit.RenderAppTile(e.ID, e.Name, 32)
		ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(1)).Children(func() {
			ui.Text(e.Name).Style(s.FontSize(kit.FontBody), s.FontWeight(kit.WeightMedium), s.TextColor(v.p.Text), s.SingleLine(true), s.Ellipsis("…"))
			ui.Text(sub).Style(s.FontSize(kit.FontLabel), s.LineHeight(1.35), s.TextColor(v.p.Muted), s.MaxLines(2), s.Ellipsis("…"))
		})
	})
	press(row, func() {
		v.ctl.showApps(appsEntry)
		v.ctl.apps.entry = e
	})
}
