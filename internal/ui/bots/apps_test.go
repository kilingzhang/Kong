package bots

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/deviceapps"
	"kong/internal/ui/kit"
)

// testCatalog is a part of Kong's own list.
var testCatalog = []agentproto.BotAppEntry{
	{ID: "gmail", Name: "Gmail", Description: "Find mail and read whole conversations.", Auth: agentproto.BotAppAuthBrowser, Official: true},
	{ID: "google-calendar", Name: "Google Calendar", Description: "See events and guests, and find a time that suits all.", Auth: agentproto.BotAppAuthBrowser, Official: true},
	{ID: "notion", Name: "Notion", Description: "Search, read, and write pages and databases.", Auth: agentproto.BotAppAuthAuto, Official: true},
	{ID: "linear", Name: "Linear", Description: "Find and manage issues, projects, and documents.", Website: "https://linear.app", Auth: agentproto.BotAppAuthAuto, Official: true},
	{ID: "sentry", Name: "Sentry", Description: "Look into errors, issues, and releases.", Auth: agentproto.BotAppAuthAuto, Official: true},
	{ID: "todoist", Name: "Todoist", Description: "Add, find, and finish tasks.", Auth: agentproto.BotAppAuthAuto, Official: true},
}

// callApps keeps apps the way the home computer does.
func (a *fakeApp) callApps(method string, params, out any) error {
	raw, _ := json.Marshal(params)
	if method != "apps.list" && method != "apps.tools" {
		a.calls = append(a.calls, method+" "+string(raw))
	}
	if err := a.fail[method]; err != nil {
		return err
	}
	ready := func(id, account string) agentproto.BotApp {
		i := slices.IndexFunc(a.list.Apps, func(app agentproto.BotApp) bool { return app.ID == id })
		app := a.list.Apps[i]
		app.Accounts = slices.Clone(app.Accounts)
		for j := range app.Accounts {
			if app.Accounts[j].ID == account {
				app.Accounts[j].State = agentproto.BotAppReady
			}
		}
		a.list.Apps = slices.Clone(a.list.Apps)
		a.list.Apps[i] = app
		return app
	}
	switch in := params.(type) {
	case nil:
		*out.(*agentproto.BotAppListResult) = agentproto.BotAppListResult{Apps: a.list.Apps, Catalog: testCatalog}
	case agentproto.BotAppSearchInput:
		*out.(*agentproto.BotAppSearchResult) = agentproto.BotAppSearchResult{Found: []agentproto.BotAppEntry{{ID: "io.acme/crm", Name: "Acme CRM", Description: "Customers", URL: "https://crm.acme.io/mcp", Publisher: "acme.io"}}}
	case agentproto.BotAppAddInput:
		app := agentproto.BotApp{ID: "new-" + in.CatalogID, CatalogID: in.CatalogID, Name: in.Name, Type: agentproto.BotAppRemote, ClientID: in.ClientID, Accounts: []agentproto.BotAppAccount{{ID: "1", State: agentproto.BotAppNeedsAuth}}}
		for _, e := range testCatalog {
			if e.ID == in.CatalogID {
				app.Name, app.Auth, app.Description = e.Name, e.Auth, e.Description
			}
		}
		if in.CatalogID == "" {
			app.Type, app.URL, app.Command, app.Args = in.Type, in.URL, in.Command, in.Args
			app.Accounts[0].State = agentproto.BotAppReady
		}
		a.list.Apps = append(slices.Clone(a.list.Apps), app)
		*out.(*agentproto.BotApp) = app
	case agentproto.BotAppSignInInput:
		if in.Token != "" {
			*out.(*agentproto.BotAppSignIn) = agentproto.BotAppSignIn{}
			ready(in.AppID, in.AccountID)
			a.bots.ApplyList("", a.list)
			return nil
		}
		a.signing, a.redirect = in, in.RedirectURL
		*out.(*agentproto.BotAppSignIn) = agentproto.BotAppSignIn{ID: "s", URL: "https://example.com/authorize?state=s"}
	case agentproto.BotAppSignInResult:
		*out.(*agentproto.BotApp) = ready(a.signing.AppID, a.signing.AccountID)
	case agentproto.BotAppIDInput:
		if method == "apps.tools" {
			*out.(*agentproto.BotAppToolsResult) = agentproto.BotAppToolsResult{Tools: []agentproto.BotAppTool{{Name: "list_issues", Title: "List issues", Description: "Lists issues\nin a team.", ReadOnly: true}, {Name: "create_issue"}}}
			return nil
		}
		a.list.Apps = slices.DeleteFunc(slices.Clone(a.list.Apps), func(app agentproto.BotApp) bool { return app.ID == in.ID })
	case agentproto.BotAppAccountInput:
		i := slices.IndexFunc(a.list.Apps, func(app agentproto.BotApp) bool { return app.ID == in.AppID })
		app := a.list.Apps[i]
		if in.AccountID == "" {
			app.Accounts = append(slices.Clone(app.Accounts), agentproto.BotAppAccount{ID: "2", Label: in.Label, State: agentproto.BotAppNeedsAuth})
		}
		a.list.Apps = slices.Clone(a.list.Apps)
		a.list.Apps[i] = app
		*out.(*agentproto.BotApp) = app
	}
	return nil
}

// browser finishes every sign-in page at once, as a user who is signed in there.
func (a *fakeApp) browser(t *testing.T) *int {
	opened := 0
	a.bots.OnSignInPage = func(string, func()) {
		opened++
		go func() {
			resp, err := http.Get(a.redirect + "?code=c&state=s")
			if err != nil {
				t.Error(err)
				return
			}
			resp.Body.Close()
		}()
	}
	return &opened
}

func appsTester(t *testing.T, a *fakeApp, ctl *Controller, dark bool) *ui.Tester {
	t.Helper()
	tt := show(t, a, ctl, "chat-a1")
	tt.SetSize(900, 800)
	tt.SetDark(dark)
	frames(tt)
	return tt
}

func typeInto(t *testing.T, tt *ui.Tester, label, text string) {
	t.Helper()
	click(t, tt, ui.RoleTextField, label)
	tt.Type(text)
	frames(tt)
}

func mustShow(t *testing.T, tt *ui.Tester, texts ...string) {
	t.Helper()
	for _, text := range texts {
		if !tt.HasText(text) {
			t.Fatalf("%q is missing, texts=%v", text, tt.Texts())
		}
	}
}

func TestConnectAppsAddsAndSignsIn(t *testing.T) {
	a := newFakeApp(bot("a1", "Assistant", primary))
	a.list.Apps = []agentproto.BotApp{{ID: "s", CatalogID: "sentry", Name: "Sentry", Description: "Look into errors", Type: agentproto.BotAppRemote, Accounts: []agentproto.BotAppAccount{{ID: "1", State: agentproto.BotAppFailed, Error: "The app does not answer"}}}}
	ctl := New(a)
	opened := a.browser(t)
	ctl.OpenApps()
	tt := appsTester(t, a, ctl, false)
	shot(tt, "bots-apps-list.png")
	mustShow(t, tt, "Sentry", "Disconnected", "Linear", "Gmail", "Add a custom connector")
	if tt.HasText("Look into errors, issues, and releases.") {
		t.Fatal("an added app is still on offer")
	}

	click(t, tt, ui.RoleButton, "Linear")
	click(t, tt, ui.RoleButton, "Connect")
	if got := a.takeCalls(); *opened != 1 || len(got) != 3 || !strings.HasPrefix(got[0], `apps.add {"catalog_id":"linear"`) || !strings.HasPrefix(got[2], "apps.sign_in.finish") {
		t.Fatalf("opened %d, calls = %q", *opened, got)
	}
	mustShow(t, tt, "Connected")
	mustShow(t, tt, "List issues")
	mustShow(t, tt, "create_issue")
	shot(tt, "bots-apps-page.png")

	// A second account has a label, and signs in on its own.
	click(t, tt, ui.RoleButton, "Add another account")
	typeInto(t, tt, "Label, such as Work", "Work")
	click(t, tt, ui.RoleButton, "Save")
	mustShow(t, tt, "Work")
	mustShow(t, tt, "Account 1")
	if got := a.takeCalls(); *opened != 2 || len(got) != 3 || got[0] != `apps.accounts.save {"app_id":"new-linear","label":"Work"}` {
		t.Fatalf("opened %d, calls = %q", *opened, got)
	}

	// Removing asks first.
	menu := a.menus["bots-app-menu-new-linear"]()
	menu[len(menu)-1].Run()
	frames(tt)
	click(t, tt, ui.RoleButton, "Remove app")
	if got := a.takeCalls(); len(got) != 1 || got[0] != `apps.remove {"id":"new-linear"}` {
		t.Fatalf("calls = %q", got)
	}
	mustShow(t, tt, "Installed")
}

// Gmail works in the browser of the bots, so its page asks for nothing.
func TestConnectAppsInTheBrowser(t *testing.T) {
	a := newFakeApp(bot("a1", "Assistant", primary))
	ctl := New(a)
	ctl.OpenApps()
	tt := appsTester(t, a, ctl, false)
	mustShow(t, tt, tx.BotsAppsBrowser()+" · Find mail and read whole conversations.")
	click(t, tt, ui.RoleButton, "Gmail")
	mustShow(t, tt, tx.BotsAppsBrowserNote("Gmail"))
	if _, ok := tt.AccessByRole(ui.RoleButton, tx.BotsAppsConnect()); ok {
		t.Fatal("there is something to connect")
	}
	shot(tt, "bots-apps-browser.png")
}

// No app of the list asks for a key. One connected before that wants its own
// client or a token still does, on its page.
func TestConnectAppsAsksForKeys(t *testing.T) {
	a := newFakeApp(bot("a1", "Assistant", primary))
	ctl := New(a)
	opened := a.browser(t)
	needs := []agentproto.BotAppAccount{{ID: "1", State: agentproto.BotAppNeedsAuth}}
	a.list.Apps = append(a.list.Apps,
		agentproto.BotApp{ID: "sl", CatalogID: "slack", Name: "Slack", Type: agentproto.BotAppRemote, Auth: agentproto.BotAppAuthClientID, Accounts: needs},
		agentproto.BotApp{ID: "gh", CatalogID: "github", Name: "GitHub", Type: agentproto.BotAppRemote, Auth: agentproto.BotAppAuthToken, Accounts: slices.Clone(needs)})
	a.bots.ApplyList("", a.list)
	ctl.OpenApps()
	tt := appsTester(t, a, ctl, true)
	ctl.ConnectApp(tx, kit.LocalServerID, "sl", "1")
	frames(tt)
	mustShow(t, tt, agentproto.BotAppRedirectURL)
	if tt.HasText(tx.BotsAppsPublisher("slack")) {
		t.Fatal("Slack is taken for an app of the public registry")
	}
	shot(tt, "bots-apps-client.png")
	typeInto(t, tt, "Client ID", " id1 ")
	typeInto(t, tt, "Client secret", "shh")
	click(t, tt, ui.RoleButton, "Connect")
	if got := a.takeCalls(); len(got) == 0 || !strings.Contains(got[0], `"client_id":"id1","client_secret":"shh"`) {
		t.Fatalf("calls = %q", got)
	}
	ctl.closeApps()
	a.takeCalls()
	before := *opened
	ctl.ConnectApp(tx, kit.LocalServerID, "gh", "1")
	frames(tt)
	typeInto(t, tt, "Access token", "ghp_1")
	shot(tt, "bots-apps-token.png")
	click(t, tt, ui.RoleButton, "Connect")
	if got := a.takeCalls(); *opened != before || len(got) != 1 || got[0] != `apps.sign_in.start {"app_id":"gh","account_id":"1","token":"ghp_1"}` {
		t.Fatalf("opened %d, calls = %q", *opened, got)
	}
	mustShow(t, tt, "Connected")
}

func TestConnectAppsSearchAndCustom(t *testing.T) {
	a := newFakeApp(bot("a1", "Assistant", primary))
	ctl := New(a)
	ctl.OpenApps()
	tt := appsTester(t, a, ctl, false)
	typeInto(t, tt, "Search apps", "crm")
	if got := a.takeCalls(); len(got) != 0 {
		t.Fatalf("asked while typing: %q", got)
	}
	tt.Advance(appSearchDelay + 50*time.Millisecond)
	if got := a.takeCalls(); len(got) != 1 || got[0] != `apps.search {"query":"crm"}` {
		t.Fatalf("calls = %q", got)
	}
	mustShow(t, tt, "Acme CRM")
	shot(tt, "bots-apps-search.png")

	click(t, tt, ui.RoleButton, "Add a custom connector")
	shot(tt, "bots-apps-custom.png")
	typeInto(t, tt, "Name", "Notes")
	ctl.apps.form.kind = 1
	frames(tt)
	typeInto(t, tt, "Command", "npx")
	ctl.apps.form.args = "-y\n\nnotes server\n"
	click(t, tt, ui.RoleButton, "Add")
	if got := a.takeCalls(); len(got) != 1 || got[0] != `apps.add {"name":"Notes","type":"command","command":"npx","args":["-y","notes server"]}` {
		t.Fatalf("calls = %q", got)
	}
	mustShow(t, tt, "npx -y notes server")
	f := appForm{name: "Home", url: " http://10.0.0.2/mcp ", headers: []agentproto.BotAppHeader{{Name: "X-Key", Value: "1"}, {}}}
	if in := f.customInput(); in.URL != "http://10.0.0.2/mcp" || len(in.Headers) != 1 || in.Check() != nil {
		t.Fatalf("input = %+v", in)
	}
}

// ownDevice is this device, whose user allows what they are asked for.
type ownDevice struct {
	access map[string]string
	opened string
}

func (d *ownDevice) Access() map[string]string { return maps.Clone(d.access) }
func (d *ownDevice) Ask(_ context.Context, app string) (string, error) {
	d.access[app] = agentproto.DeviceAllowed
	return agentproto.DeviceAllowed, nil
}
func (d *ownDevice) OpenSettings(app string) error { d.opened = app; return nil }
func (d *ownDevice) Run(context.Context, string, string, string) (deviceapps.Answer, error) {
	return deviceapps.Answer{}, nil
}
func (d *ownDevice) WatchHealth(func()) io.Closer { return io.NopCloser(nil) }

func (d *ownDevice) ReportsData() bool { return true }

func TestConnectAppsAllowsThisDevicesApps(t *testing.T) {
	a := newFakeApp(bot("a1", "Assistant", primary))
	ctl := New(a)
	device := &ownDevice{access: map[string]string{"calendar": "allowed", "contacts": "ask", "reminders": "denied"}}
	a.bots.UseDevice(func() string { return "Studio" }, device)
	a.bots.ReadDeviceApps()
	ctl.OpenApps()
	tt := appsTester(t, a, ctl, false)
	mustShow(t, tt, "Calendar", tx.DeviceAllowed(), "Contacts", tx.DeviceAllow(), "Reminders", tx.DeviceDenied(), tx.DeviceOpenSettings())
	if tt.HasText(tx.DeviceAppLocation()) {
		t.Fatal("shows an app this device does not have")
	}
	shot(tt, "bots-apps-device.png")
	click(t, tt, ui.RoleButton, tx.DeviceAllow())
	click(t, tt, ui.RoleButton, tx.DeviceOpenSettings())
	if _, asks := tt.AccessByRole(ui.RoleButton, tx.DeviceAllow()); asks || device.opened != "reminders" || a.bots.DeviceApps().Contacts != agentproto.DeviceAllowed {
		t.Fatalf("after allowing: opened %q, apps %+v", device.opened, a.bots.DeviceApps())
	}

	// The search finds them too.
	typeInto(t, tt, "Search apps", "look people")
	tt.Advance(appSearchDelay + 50*time.Millisecond)
	frames(tt)
	mustShow(t, tt, "Contacts")
	if tt.HasText("Reminders") || tt.HasText(tx.BotsAppsNone()) {
		t.Fatalf("searched: %v", tt.Texts())
	}

	for _, id := range agentproto.DeviceAppNames {
		if tx.DeviceApp(id) == id || tx.DeviceAppWhy(id) == "" {
			t.Errorf("%s has no name", id)
		}
	}
	tt.SetSize(390, 844)
	tt.SetDark(true)
	ctl.OpenApps()
	device.access = map[string]string{"health": "ask", "location": "denied", "alarms": "allowed"}
	a.bots.ReadDeviceApps()
	frames(tt)
	shot(tt, "bots-apps-device-phone.png")
}
