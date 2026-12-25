//go:build !ios && !android

package agentsvc

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
)

const testDriveKey = "AIzaGoodGoodGoodGoodGoodGoodGoodGood123"

// fakeGoogle stands in for Google's apps and the sign-in: every website the
// browser of the test asks for ends here.
type fakeGoogle struct {
	mu      sync.Mutex
	queries []string      // Drive's
	asked   []string      // Calendar's
	came    chan struct{} // somebody signed in in the window
}

func (g *fakeGoogle) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	html := func(body string) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, body)
	}
	cookie, _ := r.Cookie("SAPISID")
	in := cookie != nil
	next := "https://accounts.google.com/v3/signin/identifier?" + url.Values{"continue": {"https://" + r.Host + r.URL.Path}}.Encode()
	switch r.Host {
	case "accounts.google.com":
		// The browser Kong drives hides that it has no window; the one it only
		// opens says so. There the user signs in at once.
		if strings.Contains(r.UserAgent(), "Headless") {
			defer func() { g.came <- struct{}{} }()
			in = true
		}
		if in {
			http.SetCookie(w, &http.Cookie{Name: "SAPISID", Value: "sap", Domain: "google.com", Path: "/", Secure: true, MaxAge: 9999})
			http.Redirect(w, r, r.URL.Query().Get("continue"), http.StatusFound)
			return
		}
		html(`<title>Sign in</title><h1>Sign in</h1>`)
	case "mail.google.com":
		if !in {
			http.Redirect(w, r, next, http.StatusFound)
			return
		}
		html(gmailPage)
	case "drive.google.com":
		if !in {
			http.Redirect(w, r, next, http.StatusFound)
			return
		}
		html(`<title>My Drive</title><script>var a="AIzaBadBadBadBadBadBadBadBadBadBadBad4567",b="` + testDriveKey + `"</script>My Drive`)
	case "calendar.google.com":
		html(`<title>Calendar</title><script>var k="` + testDriveKey + `"</script>Calendar`)
	case "clients6.google.com":
		if strings.HasPrefix(r.URL.Path, "/calendar/") {
			g.calendar(w, r)
			return
		}
		g.drive(w, r)
	case "docs.google.com":
		switch r.URL.Path {
		case "/spreadsheets/u/0/d/sheet12345/htmlview":
			w.Header().Set("Content-Security-Policy", "require-trusted-types-for 'script'")
			html(sheetPage)
			return
		case "/spreadsheets/u/0/d/sheet12345/htmlview/sheet":
			html(sheetTabs[r.URL.Query().Get("gid")])
			return
		case "/spreadsheets/u/0/d/gone123456/htmlview":
			html(`<title>Not found</title>`)
			return
		}
		fallthrough
	case "drive.usercontent.google.com":
		w.Header().Set("Content-Disposition", `attachment; filename="Plan.md"`)
		fmt.Fprint(w, "# Plan "+r.URL.Query().Get("format"))
	default:
		http.NotFound(w, r)
	}
}

const sheetPage = `<title>Budget</title><div id="doc-title"><span class="name">Budget</span></div><script>var items=[];
items.push({name: "Plan \x26 costs", pageUrl: "https:\/\/docs.google.com\/x\/sheet?headers\x3dtrue&gid=0", gid: "0",initialSheet: true});items.push({name: "Done", pageUrl: "https:\/\/docs.google.com\/y", gid: "77",initialSheet: false});</script>`

var sheetTabs = map[string]string{
	"0": `<table class="waffle"><thead><tr><th class="row-header"></th><th id="0C0">A</th><th id="0C1">B</th><th id="0C2">C</th></tr></thead><tbody>
<tr><th id="0R0"><div>1</div></th><td colspan="2">Trip<br>to Kyoto</td><td>EUR</td></tr>
<tr><th class="freezebar-cell"></th><td class="freezebar-cell"></td><td class="freezebar-cell"></td><td class="freezebar-cell"></td></tr>
<tr><th id="0R1"><div>2</div></th><td rowspan="2">Train</td><td>12/30/2026</td><td>1,200.50</td></tr>
<tr><th id="0R2"><div>3</div></th><td>paid</td><td><svg><use href="#checkedCheckboxId"/></svg></td></tr>
<tr><th id="0R3"><div>4</div></th><td></td><td></td><td></td></tr>
<tr><th id="0R4"><div>5</div></th><td>Total</td><td></td><td></td></tr></tbody></table>`,
	"77": `<div>a chart</div>`,
}

func (g *fakeGoogle) calendar(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", "https://calendar.google.com")
	h.Set("Access-Control-Allow-Credentials", "true")
	h.Set("Access-Control-Allow-Headers", "authorization,x-goog-authuser,content-type")
	if r.Method == http.MethodOptions {
		return
	}
	q := r.URL.Query()
	if q.Get("key") != testDriveKey || !strings.HasPrefix(r.Header.Get("Authorization"), "SAPISIDHASH ") || r.Header.Get("X-Goog-AuthUser") != "0" {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprint(w, `{"error":{"message":"who are you"}}`)
		return
	}
	body, _ := io.ReadAll(r.Body)
	path := strings.TrimPrefix(r.URL.Path, "/calendar/v3/")
	g.mu.Lock()
	g.asked = append(g.asked, path+" "+q.Get("timeMin")+" "+q.Get("timeMax")+" "+q.Get("q")+string(body))
	g.mu.Unlock()
	switch path {
	case "users/me/calendarList":
		fmt.Fprint(w, `{"items":[{"id":"me@example.com","summary":"me@example.com","summaryOverride":"Me","primary":true,"accessRole":"owner"},{"id":"team","summary":"Team","selected":true,"accessRole":"reader"},{"id":"broken","summary":"Broken","selected":true,"accessRole":"reader"},{"id":"old","summary":"Old","accessRole":"reader"}]}`)
	case "calendars/me@example.com/events":
		fmt.Fprint(w, `{"items":[{"summary":"Dinner","status":"confirmed","start":{"dateTime":"2026-12-30T19:00:00+08:00"},"end":{"dateTime":"2026-12-30T21:00:00+08:00"},"location":"Noma","description":"Bring<br><b>wine</b>","organizer":{"email":"amy@example.com","displayName":"Amy"},"attendees":[{"email":"amy@example.com","displayName":"Amy","responseStatus":"accepted"},{"email":"me@example.com","self":true,"responseStatus":"needsAction"}],"htmlLink":"https://www.google.com/calendar/event?eid=1"}]}`)
	case "calendars/team/events":
		fmt.Fprint(w, `{"items":[{"summary":"Holidays","start":{"date":"2026-12-29"},"end":{"date":"2027-01-01"}}]}`)
	case "freeBusy":
		fmt.Fprint(w, `{"calendars":{"primary":{"busy":[{"start":"2026-12-30T11:00:00Z","end":"2026-12-30T13:00:00Z"}]},"bob@example.com":{"errors":[{"reason":"notFound"}]}}}`)
	default:
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"error":{"message":"Not Found"}}`)
	}
}

func (g *fakeGoogle) drive(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Access-Control-Allow-Origin", "https://drive.google.com")
	h.Set("Access-Control-Allow-Credentials", "true")
	h.Set("Access-Control-Allow-Headers", "authorization,x-goog-authuser")
	if r.Method == http.MethodOptions {
		return
	}
	q := r.URL.Query()
	if q.Get("key") != testDriveKey || !strings.HasPrefix(r.Header.Get("Authorization"), "SAPISIDHASH ") {
		w.WriteHeader(http.StatusForbidden)
		fmt.Fprint(w, `{"error":{"message":"this key may not"}}`)
		return
	}
	plan := `{"id":"f1","name":"Plan","mimeType":"application/vnd.google-apps.document","modifiedTime":"2026-12-20T10:00:00Z"}`
	switch path := strings.TrimPrefix(r.URL.Path, "/drive/v3/"); path {
	case "about":
		fmt.Fprint(w, `{}`)
	case "files":
		g.mu.Lock()
		g.queries = append(g.queries, q.Get("q"))
		g.mu.Unlock()
		fmt.Fprint(w, `{"files":[`+plan+`]}`)
	case "files/f1":
		fmt.Fprint(w, plan)
	case "files/f1/export":
		h.Set("Content-Type", "text/markdown")
		fmt.Fprint(w, "# Plan "+q.Get("mimeType")+"\n\n![][image1]\n\n[image1]: <data:image/png;base64,iVBORw0KGgo=>\n")
	case "files/short":
		fmt.Fprint(w, `{"id":"short","mimeType":"application/vnd.google-apps.shortcut","shortcutDetails":{"targetId":"f1"}}`)
	case "files/dir":
		fmt.Fprint(w, `{"id":"dir","name":"Trips","mimeType":"application/vnd.google-apps.folder"}`)
	default:
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"error":{"message":"File not found"}}`)
	}
}

// gmailPage draws what its address names, a moment later, as Gmail does.
const gmailPage = `<title>Gmail</title><div role="main" id="m">Loading</div><script>
const row = (id, who, mail, subject, unread) => '<table><tr class="zA ' + (unread ? 'zE' : '') + '"><td class="yX"><div class="yW"><span email="' + mail + '" name="' + who + '">' + who + '</span></div></td>' +
  '<td><div class="bog"><span data-legacy-thread-id="' + id + '">' + subject + '</span></div><span class="y2"> - Hello there</span></td><td class="xW"><span title="Thu, Dec 24, 2026, 10:00 AM">10:00</span></td></tr></table>';
const mail = (who, mail, at, body) => '<div class="adn"><span class="gD" email="' + mail + '" name="' + who + '">' + who + '</span><span class="g3" title="' + at + '"></span><div class="a3s">' + body + '</div></div>';
const show = () => {
  const m = document.getElementById('m'), h = decodeURIComponent(location.hash.replace(/\+/g, ' '));
  if (h === '#inbox') { document.title = 'Inbox (1) - me@example.com - Gmail'; m.innerHTML = row('t1', 'Amy', 'amy@example.com', 'Dinner', true) + row('t2', 'me', 'me@example.com', 'Old', false); }
  else if (h === '#search/from:amy dinner') { document.title = 'Search results - me@example.com - Gmail'; m.innerHTML = row('t1', 'Amy', 'amy@example.com', 'Dinner', true); }
  else if (h === '#all/t1') { document.title = 'Dinner with boss@example.com - me@example.com - Gmail';
    m.innerHTML = '<h2 class="hP">Dinner</h2>' + mail('Amy', 'amy@example.com', '9:00', 'Shall we say 7?') + '<span class="adx">3</span>' + mail('Me', 'me@example.com', '10:00', '7 it is.<br>On Thu, Dec 24, 2026 at 9:00 AM Amy wrote:<br>Shall we say 7?'); }
  else { document.title = 'Search results - me@example.com - Gmail'; m.textContent = 'No messages matched your search.'; }
};
setTimeout(show, 600);
</script>`

type webAppEnv struct {
	*browserEnv
	google *fakeGoogle
}

func newWebAppEnv(t *testing.T) *webAppEnv {
	t.Helper()
	exe := os.Getenv("KONG_TEST_BROWSER")
	if exe == "" {
		t.Skip("KONG_TEST_BROWSER is not set")
	}
	e := &webAppEnv{browserEnv: &browserEnv{cardEnv: newCardEnv(t)}, google: &fakeGoogle{came: make(chan struct{}, 9)}}
	srv := httptest.NewTLSServer(e.google)
	t.Cleanup(srv.Close)
	// The window of a sign-in stays out of sight here.
	e.svc.openBotBrowser(exe, "--headless", "--ignore-certificate-errors", "--host-resolver-rules=MAP * "+srv.Listener.Addr().String())
	return e
}

func (e *webAppEnv) app(t *testing.T, app, tool, args string) (out struct {
	Text  string
	Files []string
	Error bool
}) {
	t.Helper()
	raw, err := e.svc.HandleBotAppCall(t.Context(), e.bot.ChatSessionID, json.RawMessage(fmt.Sprintf(`{"app":%q,"tool":%q,"arguments":%s}`, app, tool, args)))
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestWebAppsUseTheBrowser(t *testing.T) {
	e := newWebAppEnv(t)
	// Signed out, the sign-in page waits in the bot's browser.
	out := e.app(t, "Google Drive", "recent_files", `{}`)
	if !out.Error || !strings.Contains(out.Text, "hand_over") {
		t.Fatalf("signed out: %+v", out)
	}
	mustContain(t, "the page", e.must(t, "browser", `{"action":"look"}`), "Sign in", "accounts.google.com")
	e.must(t, "hand_over", `{"reason":"Sign in to Google."}`)

	// The user signs in in a window Kong does not drive, and gives it back.
	chat := e.bot.ChatSessionID
	if err := e.svc.TakeBotScreen(t.Context(), agentproto.BotScreenTakeInput{SessionID: chat, User: true}); err != nil {
		t.Fatal(err)
	}
	if scr, _ := e.svc.botScreen(chat); !scr.User || !scr.Elsewhere || !strings.Contains(scr.URL, "ServiceLogin?continue=") {
		t.Fatalf("while signing in: %+v", scr)
	}
	if out := e.app(t, "gmail", "find_threads", `{}`); !out.Error || !strings.Contains(out.Text, "taken over") {
		t.Fatalf("while signing in: %+v", out)
	}
	select {
	case <-e.google.came:
	case <-time.After(20 * time.Second):
		t.Fatal("the window did not open the sign-in")
	}
	if err := e.svc.TakeBotScreen(t.Context(), agentproto.BotScreenTakeInput{SessionID: chat}); err != nil {
		t.Fatal(err)
	}
	e.settled(t)
	if scr, _ := e.svc.botScreen(chat); scr.User || scr.Elsewhere {
		t.Fatalf("given back: %+v", scr)
	}

	out = e.app(t, "Google Drive", "search_files", `{"query":"Amy's plan","name_only":true}`)
	if out.Error || !strings.Contains(out.Text, `"type":"google-document"`) {
		t.Fatalf("search: %+v", out)
	}
	e.app(t, "google-drive", "list_files", `{}`)
	if want := []string{`name contains 'Amy\'s plan' and trashed = false`, `'root' in parents and trashed = false`}; !slices.Equal(e.google.queries, want) {
		t.Fatalf("queries = %q", e.google.queries)
	}
	out = e.app(t, "Google Drive", "download_file", `{"file_id":"short"}`)
	if out.Error || len(out.Files) != 1 {
		t.Fatalf("download: %+v", out)
	}
	if raw, err := os.ReadFile(out.Files[0]); err != nil || string(raw) != "# Plan md" {
		t.Fatalf("the file has %q, %v", raw, err)
	}
	if out = e.app(t, "Google Drive", "download_file", `{"file_id":"dir"}`); !out.Error || !strings.Contains(out.Text, "Trips is a folder") {
		t.Fatalf("a folder: %+v", out)
	}
	if out = e.app(t, "Google Drive", "download_file", `{"file_id":"gone"}`); !out.Error || !strings.Contains(out.Text, "Drive error 404: File not found") {
		t.Fatalf("a missing file: %+v", out)
	}

	e.otherGoogleApps(t)

	out = e.app(t, "Gmail", "find_threads", `{}`)
	mustContain(t, "the inbox", out.Text, `"thread_id":"t1"`, `"unread":true`, "Amy <amy@example.com>", "ME (the user)", `"begins":"Hello there"`)
	out = e.app(t, "Gmail", "find_threads", `{"query":"from:amy dinner"}`)
	mustContain(t, "the search", out.Text, `"thread_id":"t1"`)
	if strings.Contains(out.Text, "t2") {
		t.Fatalf("the search shows the inbox: %s", out.Text)
	}
	mustContain(t, "nothing found", e.app(t, "Gmail", "find_threads", `{"query":"nobody"}`).Text, `"threads":[]`)
	out = e.app(t, "Gmail", "read_thread", `{"thread_id":"t1"}`)
	mustContain(t, "the conversation", out.Text, `"me":"me@example.com"`, `"text":"7 it is."`, `"from":"ME (the user)"`, "3 messages in the middle are folded")

	// A watch looks in a tab of its own.
	before := e.svc.BotScreens(e.bot.ID)
	text, err := e.svc.askBotWatchApp(t.Context(), agentproto.BotTrigger{App: "Gmail", AppTool: "find_threads"})
	if err != nil || !strings.Contains(text, "t1") {
		t.Fatalf("the watch: %q, %v", text, err)
	}
	if after := e.svc.BotScreens(e.bot.ID); len(after.Screens) != len(before.Screens) || len(after.Screens[0].Tabs) != len(before.Screens[0].Tabs) {
		t.Fatalf("the watch shows: %+v", after)
	}
}

// otherGoogleApps uses Calendar, Docs, and Sheets with the sign-in made above.
func (e *webAppEnv) otherGoogleApps(t *testing.T) {
	t.Helper()
	g := e.google
	out := e.app(t, "Google Calendar", "list_events", `{"from":"2026-12-29","to":"2026-12-30","query":"d"}`)
	mustContain(t, "the events", out.Text, `"title":"Holidays","calendar":"Team","start":"2026-12-29","end":"2026-12-31","all_day":true`,
		`"title":"Dinner","calendar":"Me"`, `"where":"Noma"`, `"my_answer":"needsAction"`, `"organizer":"Amy"`, `"guests":["Amy <amy@example.com>: accepted"]`, `"notes":"Bring\nwine"`, `"missing":["Broken: Calendar error 404: Not Found"]`)
	if strings.Index(out.Text, "Holidays") > strings.Index(out.Text, "Dinner") {
		t.Fatalf("the events are out of order: %s", out.Text)
	}
	// Both days count whole, where the user is.
	utc := func(y int, m time.Month, d int) string {
		return time.Date(y, m, d, 0, 0, 0, 0, time.Local).UTC().Format("2006-01-02T15:04:05.000Z")
	}
	if want := "calendars/team/events " + utc(2026, 12, 29) + " " + utc(2026, 12, 31) + " d"; !slices.Contains(g.asked, want) || slices.ContainsFunc(g.asked, func(s string) bool { return strings.HasPrefix(s, "calendars/old") }) {
		t.Fatalf("asked %q, want %q", g.asked, want)
	}
	if out = e.app(t, "google-calendar", "list_events", `{"calendar_id":"Nobody"}`); !out.Error || !strings.Contains(out.Text, "no such calendar") {
		t.Fatalf("a calendar that is not there: %+v", out)
	}
	if out = e.app(t, "google-calendar", "list_events", `{"from":"tomorrow"}`); !out.Error || !strings.Contains(out.Text, "tomorrow is not a time") {
		t.Fatalf("no time: %+v", out)
	}
	mustContain(t, "the calendars", e.app(t, "google-calendar", "list_calendars", `{}`).Text, `"id":"old","name":"Old"`)
	out = e.app(t, "google-calendar", "busy_times", `{"people":["primary","bob@example.com"]}`)
	mustContain(t, "who is busy", out.Text, `"who":"primary","busy":[{"start":"2026-12-30T11:00:00Z"`, `"who":"bob@example.com","unknown"`)

	g.queries = nil
	e.app(t, "Google Docs", "find_documents", `{}`)
	e.app(t, "Google Sheets", "find_spreadsheets", `{"query":"budget"}`)
	if want := []string{"mimeType = '" + documentType + "' and trashed = false", "fullText contains 'budget' and trashed = false and mimeType = '" + spreadsheetType + "'"}; !slices.Equal(g.queries, want) {
		t.Fatalf("queries = %q", g.queries)
	}
	out = e.app(t, "Google Docs", "read_document", `{"document_id":"short"}`)
	mustContain(t, "the document", out.Text, `"title":"Plan"`, "# Plan text/markdown", "[image1]: picture")
	if out = e.app(t, "Google Docs", "read_document", `{"document_id":"dir"}`); !out.Error || !strings.Contains(out.Text, "Trips is not a Google document") {
		t.Fatalf("a folder: %+v", out)
	}

	out = e.app(t, "Google Sheets", "read_spreadsheet", `{"spreadsheet_id":"https://docs.google.com/spreadsheets/d/sheet12345/edit#gid=0","limit":3}`)
	mustContain(t, "the cells", out.Text, `"title":"Budget"`, `"tabs":["Plan & costs","Done"]`, `"columns":["A","B","C"]`,
		`{"row":1,"cells":["Trip\nto Kyoto","","EUR"]},{"row":2,"cells":["Train","12/30/2026","1,200.50"]},{"row":3,"cells":["","paid","TRUE"]}]`, `"next_row":5`)
	mustContain(t, "the rest", e.app(t, "Google Sheets", "read_spreadsheet", `{"spreadsheet_id":"sheet12345","first_row":5}`).Text, `"rows":[{"row":5,"cells":["Total"]}]}`)
	mustContain(t, "a chart", e.app(t, "Google Sheets", "read_spreadsheet", `{"spreadsheet_id":"sheet12345","tab":"Done"}`).Text, "no cells")
	if out = e.app(t, "Google Sheets", "read_spreadsheet", `{"spreadsheet_id":"sheet12345","tab":"Nope"}`); !out.Error || !strings.Contains(out.Text, "Plan & costs, Done") {
		t.Fatalf("no such tab: %+v", out)
	}
	if out = e.app(t, "Google Sheets", "read_spreadsheet", `{"spreadsheet_id":"gone123456"}`); !out.Error || !strings.Contains(out.Text, "none with this ID") {
		t.Fatalf("a missing spreadsheet: %+v", out)
	}
}

func TestWebAppsNeedNoKeys(t *testing.T) {
	e := newCardEnv(t)
	apps := e.svc.knownApps(nil)
	for _, name := range []string{"Gmail", "google-drive", "Google Calendar", "Google Docs", "Google Sheets"} {
		a, ok := agentproto.FindBotApp(apps, name)
		if !ok || a.State() != agentproto.BotAppReady {
			t.Fatalf("%s: %+v", name, a)
		}
	}
	// One connected before stays the one in use.
	mine := agentproto.BotApp{ID: "app_1", CatalogID: "gmail", Name: "Gmail"}
	apps = e.svc.knownApps([]agentproto.BotApp{mine})
	if a, _ := agentproto.FindBotApp(apps, "Gmail"); a.ID != "app_1" || len(apps) != len(webApps) {
		t.Fatalf("apps = %+v", apps)
	}
	for _, app := range webApps {
		for _, tool := range app.tools {
			if raw, ok := tool.InputSchema.(json.RawMessage); !ok || !json.Valid(raw) {
				t.Errorf("%s has no valid inputs", tool.Name)
			}
		}
	}
	if got := driveAccount("https://drive.google.com/drive/u/2/folders/x"); got != 2 || driveAccount("https://drive.google.com/drive/my-drive") != 0 || driveAccount("https://drive.google.com/file/d/x") != -1 {
		t.Errorf("account = %d", got)
	}
}
