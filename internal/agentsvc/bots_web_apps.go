//go:build !ios && !android

package agentsvc

import (
	"cmp"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/apphub"
	"kong/internal/botbrowser"
)

// Google's apps as apps of Kong's own, which work in the browser the bots use,
// with the user's sign-in there. So nobody has to register with Google or enter
// a key. They only read: a bot writes a mail in the mailbox app, and changes a
// file or an event on its page.

//go:embed webapps/gmail.js
var gmailScript string

// googleScript makes the proof of the sign-in for the scripts that need one.
//
//go:embed webapps/google.js
var googleScript string

//go:embed webapps/drive.js
var driveScript string

//go:embed webapps/calendar.js
var calendarScript string

//go:embed webapps/sheets.js
var sheetsScript string

// webAppTimeout covers a browser that starts, a page that loads, and a file.
const webAppTimeout = 3 * time.Minute

// webApp is an app that works in the browser.
type webApp struct {
	id    string // in the catalog, and of the app
	tools []agentproto.BotAppTool
	// step says which script does what for a tool.
	step func(tool string, in webAppArgs) (webAppStep, error)
}

type webAppArgs struct {
	Account  int      `json:"account"`
	Calendar string   `json:"calendar_id"`
	From     string   `json:"from"`
	To       string   `json:"to"`
	People   []string `json:"people"`
	Document string   `json:"document_id"`
	Sheet    string   `json:"spreadsheet_id"`
	Tab      string   `json:"tab"`
	FirstRow int      `json:"first_row"`
	Query    string   `json:"query"`
	ThreadID string   `json:"thread_id"`
	FolderID string   `json:"folder_id"`
	FileID   string   `json:"file_id"`
	Token    string   `json:"token"`
	NameOnly bool     `json:"name_only"`
	Type     string   `json:"type"`
	OrderBy  string   `json:"order_by"`
	Format   string   `json:"format"`
	Limit    int      `json:"limit"`
	Page     string   `json:"page"`
}

// webAppStep is a page, and a command of the script there.
type webAppStep struct {
	script   string
	site     botbrowser.Site
	home     string // where a sign-in leads, when that is not the site
	cmd, arg string
	opt      map[string]any
	download bool // the answer names a file to fetch
}

const accountInput = `"account":{"type":"integer","minimum":0,"maximum":9,"description":"Which Google account, when the browser is signed in to several. 0 unless given."}`

var webApps = []webApp{
	{id: apphub.GmailID, step: gmailStep, tools: []agentproto.BotAppTool{
		{Name: "find_threads", Title: "Find mail", ReadOnly: true, Description: "List conversations, the newest first. This list does not say who wrote last or what is settled: read a conversation before you tell the user anything about it.", InputSchema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"As in Gmail's search box, such as is:unread newer_than:7d or from:amy invoice. The inbox when left out."},"limit":{"type":"integer","minimum":1,"maximum":50},` + accountInput + `}}`)},
		{Name: "read_thread", Title: "Read a conversation", ReadOnly: true, Description: "Read a conversation message by message, with who wrote each. The user's own messages are from ME: when the last one is theirs, the others have to answer, not they. This marks it as read, as opening it does.", InputSchema: json.RawMessage(`{"type":"object","properties":{"thread_id":{"type":"string"},` + accountInput + `},"required":["thread_id"]}`)},
	}},
	{id: apphub.DriveID, step: driveStep, tools: []agentproto.BotAppTool{
		{Name: "list_files", Title: "Look into a folder", ReadOnly: true, Description: "List what is in a folder.", InputSchema: json.RawMessage(`{"type":"object","properties":{"folder_id":{"type":"string","description":"My Drive when left out."},` + driveListInputs + `}}`)},
		{Name: "search_files", Title: "Search files", ReadOnly: true, Description: "Find files by their name and by what documents and PDFs say inside.", InputSchema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"},"name_only":{"type":"boolean"},"type":{"type":"string","description":"A MIME type, such as application/pdf or application/vnd.google-apps.document."},` + driveListInputs + `},"required":["query"]}`)},
		{Name: "recent_files", Title: "Recent files", ReadOnly: true, Description: "List the files used last.", InputSchema: json.RawMessage(`{"type":"object","properties":{` + driveListInputs + `}}`)},
		{Name: "query_files", Title: "Search with a Drive query", ReadOnly: true, Description: "Find files with a query of the Drive API, such as modifiedTime > '2026-11-01T00:00:00' and mimeType = 'application/pdf'.", InputSchema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"},"order_by":{"type":"string","description":"Such as modifiedTime desc."},` + driveListInputs + `},"required":["query"]}`)},
		{Name: "download_file", Title: "Download a file", ReadOnly: true, Description: "Save a file on this computer to read it. Google Docs come as Markdown, Sheets as xlsx, Slides as pptx. Take only files the task needs.", InputSchema: json.RawMessage(`{"type":"object","properties":{"file_id":{"type":"string"},"format":{"type":"string","description":"For Google's own files: md, pdf, docx, or txt; xlsx, csv, or pdf; pptx or pdf."},` + accountInput + `},"required":["file_id"]}`)},
		{Name: "list_changes", Title: "What changed", ReadOnly: true, Description: "List what changed in Drive since a token. Without a token you get one to ask with later.", InputSchema: json.RawMessage(`{"type":"object","properties":{"token":{"type":"string"},` + accountInput + `}}`)},
	}},
	{id: apphub.CalendarID, step: calendarStep, tools: []agentproto.BotAppTool{
		{Name: "list_events", Title: "Look at the calendar", ReadOnly: true, Description: "List events of all calendars the user shows, in order, with place, guests, their answers, and the user's own answer. To add, change, or answer one, use its link, or https://calendar.google.com/calendar/r/eventedit, in your browser.", InputSchema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","description":"Only events with these words."},"calendar_id":{"type":"string","description":"Only this calendar, by its ID or name."},"limit":{"type":"integer","minimum":1,"maximum":250},` + calendarSpanInputs + `}}`)},
		{Name: "list_calendars", Title: "Calendars", ReadOnly: true, Description: "List the calendars of the user, also those they hide.", InputSchema: json.RawMessage(`{"type":"object","properties":{` + accountInput + `}}`)},
		{Name: "busy_times", Title: "Who is busy when", ReadOnly: true, Description: "Say when people are busy, to find a time that suits all.", InputSchema: json.RawMessage(`{"type":"object","properties":{"people":{"type":"array","items":{"type":"string"},"maxItems":50,"description":"Mail addresses. The user's own is primary, and stands for this when left out."},` + calendarSpanInputs + `}}`)},
	}},
	{id: apphub.DocsID, step: docsStep, tools: []agentproto.BotAppTool{
		{Name: "find_documents", Title: "Find documents", ReadOnly: true, Description: "Find documents by name and by what they say inside, or list those used last.", InputSchema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"},` + driveListInputs + `}}`)},
		{Name: "read_document", Title: "Read a document", ReadOnly: true, Description: "Read a document as Markdown, without its pictures. To change one, use its link in your browser.", InputSchema: json.RawMessage(`{"type":"object","properties":{"document_id":{"type":"string","description":"The ID or the link."},` + accountInput + `},"required":["document_id"]}`)},
	}},
	{id: apphub.SheetsID, step: sheetsStep, tools: []agentproto.BotAppTool{
		{Name: "find_spreadsheets", Title: "Find spreadsheets", ReadOnly: true, Description: "Find spreadsheets by name and by what they say inside, or list those used last.", InputSchema: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"},` + driveListInputs + `}}`)},
		{Name: "read_spreadsheet", Title: "Read a spreadsheet", ReadOnly: true, Description: "Read the cells of a tab as the user sees them, and the names of all tabs. Empty rows are left out. To work with all of it or with the formulas, get it as xlsx with download_file of Google Drive. To change it, use it in your browser.", InputSchema: json.RawMessage(`{"type":"object","properties":{"spreadsheet_id":{"type":"string","description":"The ID or the link."},"tab":{"type":"string","description":"Its name. The first when left out."},"first_row":{"type":"integer","minimum":1,"description":"next_row of the answer before."},"limit":{"type":"integer","minimum":1,"maximum":1000},` + accountInput + `},"required":["spreadsheet_id"]}`)},
	}},
}

const driveListInputs = `"limit":{"type":"integer","minimum":1,"maximum":200},"page":{"type":"string","description":"next_page of the answer before."},` + accountInput

const calendarSpanInputs = `"from":{"type":"string","description":"A day such as 2026-12-31, or a time such as 2026-12-31T09:00:00+08:00. Now when left out."},"to":{"type":"string","description":"The last day, or a time. A week after from when left out."},` + accountInput

const (
	documentType    = "application/vnd.google-apps.document"
	spreadsheetType = "application/vnd.google-apps.spreadsheet"
)

func gmailStep(tool string, in webAppArgs) (webAppStep, error) {
	at := func(view string) botbrowser.Site {
		return botbrowser.Site{Address: fmt.Sprintf("https://mail.google.com/mail/u/%d/#%s", in.Account, view)}
	}
	if tool == "read_thread" {
		if strings.TrimSpace(in.ThreadID) == "" {
			return webAppStep{}, errors.New("give the thread_id from find_threads")
		}
		return webAppStep{script: gmailScript, site: at("all/" + url.PathEscape(strings.TrimSpace(in.ThreadID))), cmd: "read"}, nil
	}
	view := "inbox"
	if q := strings.TrimSpace(in.Query); q != "" {
		view = "search/" + url.QueryEscape(q)
	}
	return webAppStep{script: gmailScript, site: at(view), cmd: "find", opt: map[string]any{"limit": in.Limit}}, nil
}

func driveStep(tool string, in webAppArgs) (webAppStep, error) {
	st := webAppStep{
		script: driveScript,
		site: botbrowser.Site{
			Address: fmt.Sprintf("https://drive.google.com/drive/u/%d/my-drive", in.Account),
			Stay:    func(address string) bool { return driveAccount(address) == in.Account },
		},
		opt: map[string]any{"limit": in.Limit, "page": in.Page, "name_only": in.NameOnly, "type": in.Type, "order_by": in.OrderBy, "format": in.Format},
	}
	need := ""
	switch tool {
	case "list_files":
		st.cmd, st.arg = "list", googleFileID(in.FolderID)
	case "recent_files":
		st.cmd = "recent"
	case "list_changes":
		st.cmd, st.arg = "changes", in.Token
	case "search_files":
		st.cmd, st.arg, need = "search", in.Query, "query"
	case "query_files":
		st.cmd, st.arg, need = "query", in.Query, "query"
	case "download_file":
		st.cmd, st.arg, st.download, need = "info", googleFileID(in.FileID), true, "file_id"
	case "read_document":
		st.cmd, st.arg, need = "text", googleFileID(in.Document), "document_id"
	}
	if need != "" && strings.TrimSpace(st.arg) == "" {
		return st, errors.New(need + " is missing")
	}
	return st, nil
}

// findOfType lists files of one kind: those with the words, or the ones used last.
func findOfType(kind string, in webAppArgs) (webAppStep, error) {
	in.Type = kind
	if strings.TrimSpace(in.Query) != "" {
		return driveStep("search_files", in)
	}
	in.Query, in.OrderBy = "mimeType = '"+kind+"' and trashed = false", "recency desc"
	return driveStep("query_files", in)
}

func docsStep(tool string, in webAppArgs) (webAppStep, error) {
	if tool == "find_documents" {
		return findOfType(documentType, in)
	}
	return driveStep(tool, in)
}

func sheetsStep(tool string, in webAppArgs) (webAppStep, error) {
	if tool == "find_spreadsheets" {
		return findOfType(spreadsheetType, in)
	}
	id := googleFileID(in.Sheet)
	if id == "" {
		return webAppStep{}, errors.New("spreadsheet_id is missing")
	}
	return webAppStep{
		script: sheetsScript, cmd: "read",
		site: botbrowser.Site{Address: fmt.Sprintf("https://docs.google.com/spreadsheets/u/%d/d/%s/htmlview", in.Account, url.PathEscape(id))},
		opt:  map[string]any{"tab": in.Tab, "first_row": in.FirstRow, "limit": in.Limit},
	}, nil
}

// calendarPage is the smallest page of Calendar that carries what its
// interface asks for. It shows a public calendar, so it needs no address.
const calendarPage = "https://calendar.google.com/calendar/embed?src=en.usa%23holiday%40group.v.calendar.google.com"

func calendarStep(tool string, in webAppArgs) (webAppStep, error) {
	st := webAppStep{
		script: calendarScript,
		site:   botbrowser.Site{Address: calendarPage, Stay: func(address string) bool { return address == calendarPage }},
		home:   fmt.Sprintf("https://calendar.google.com/calendar/u/%d/r", in.Account),
		opt:    map[string]any{"account": in.Account, "from": in.From, "to": in.To, "query": in.Query, "people": in.People, "limit": in.Limit},
	}
	switch tool {
	case "list_events":
		st.cmd, st.arg = "events", strings.TrimSpace(in.Calendar)
	case "list_calendars":
		st.cmd = "calendars"
	case "busy_times":
		st.cmd = "busy"
	}
	return st, nil
}

var googleFileLink = regexp.MustCompile(`/(?:d|folders)/([\w-]{10,})`)

// googleFileID takes the ID out of a link the user pasted.
func googleFileID(s string) string {
	if m := googleFileLink.FindStringSubmatch(s); m != nil {
		return m[1]
	}
	return strings.TrimSpace(s)
}

// driveAccount is the account a page of Drive shows, or -1 for another page.
func driveAccount(address string) int {
	u, err := url.Parse(address)
	if err != nil || u.Host != "drive.google.com" || !strings.HasPrefix(u.Path, "/drive/") {
		return -1
	}
	n := 0
	_, _ = fmt.Sscanf(u.Path, "/drive/u/%d/", &n)
	return n
}

func findWebApp(id string) (webApp, bool) {
	i := slices.IndexFunc(webApps, func(a webApp) bool { return a.id == id })
	if i < 0 {
		return webApp{}, false
	}
	return webApps[i], true
}

// withWebApps adds the apps that work in the browser. One the user connected
// in another way takes the place of Kong's.
func withWebApps(apps []agentproto.BotApp) []agentproto.BotApp {
	out := slices.Clone(apps)
	for _, e := range apphub.Catalog() {
		if e.Auth != agentproto.BotAppAuthBrowser || slices.ContainsFunc(apps, func(a agentproto.BotApp) bool { return a.CatalogID == e.ID }) {
			continue
		}
		out = append(out, agentproto.BotApp{
			ID: e.ID, CatalogID: e.ID, Name: e.Name, Description: e.Description + " It works in your browser, with the user's sign-in there.",
			Type: agentproto.BotAppCommand, Auth: e.Auth, Accounts: []agentproto.BotAppAccount{{ID: e.ID, State: agentproto.BotAppReady}},
		})
	}
	return out
}

// callWebApp runs a tool of an app that works in the browser. Without a
// session, as for a watch, it works in a tab nobody sees.
func (s *Service) callWebApp(ctx context.Context, sessionID string, app webApp, tool string, args map[string]any) (apphub.Result, error) {
	raw, err := json.Marshal(args)
	if err != nil {
		return apphub.Result{}, err
	}
	var in webAppArgs
	if err := json.Unmarshal(raw, &in); err != nil {
		return apphub.Result{}, &agentproto.BotInvalidError{Field: "arguments", Reason: err.Error()}
	}
	st, err := app.step(tool, in)
	if err != nil {
		return apphub.Result{}, &agentproto.BotInvalidError{Field: "arguments", Reason: err.Error()}
	}
	if st.download && sessionID == "" {
		return apphub.Result{}, errors.New("a file is not for watching. Watch search_files or list_files instead")
	}
	ctx, cancel := context.WithTimeout(ctx, webAppTimeout)
	defer cancel()
	if err := s.readyBotBrowser(ctx); err != nil {
		return apphub.Result{}, err
	}
	out, err := s.runWebApp(ctx, sessionID, st)
	if err == nil {
		return out, nil
	}
	if errors.Is(err, botbrowser.ErrUserHasIt) {
		err = errors.New(userHasBrowser)
	}
	return apphub.Result{Text: err.Error(), Error: true}, nil
}

func (s *Service) runWebApp(ctx context.Context, sessionID string, st webAppStep) (apphub.Result, error) {
	engine := s.bots.browser.engine
	input, err := json.Marshal([]any{st.cmd, st.arg, st.opt})
	if err != nil {
		return apphub.Result{}, err
	}
	var got struct {
		Value     json.RawMessage `json:"value"`
		Error     string          `json:"error"`
		SignedOut bool            `json:"signedOut"`
	}
	script := "((a) => { const google = " + strings.TrimSpace(googleScript) + "; return (" + strings.TrimSpace(st.script) + ")(a[0], a[1], a[2] || {}); })(" + string(input) + ")"
	var scr *botbrowser.Screen
	if sessionID == "" {
		err = engine.GlanceIn(ctx, st.site, script, &got)
	} else {
		scr = engine.Screen(sessionID)
		err = scr.RunIn(ctx, st.site, script, &got)
	}
	var landed *botbrowser.LandedError
	switch {
	case errors.As(err, &landed), err == nil && got.SignedOut:
		return apphub.Result{}, s.webAppSignIn(ctx, scr, cmp.Or(st.home, st.site.Address))
	case err != nil:
		return apphub.Result{}, err
	case got.Error != "":
		return apphub.Result{}, errors.New(got.Error)
	case !st.download:
		return apphub.Result{Text: string(got.Value)}, nil
	}
	var file struct{ Name, Download string }
	if err := json.Unmarshal(got.Value, &file); err != nil {
		return apphub.Result{}, err
	}
	if file.Download == "" {
		return apphub.Result{}, errors.New(file.Name + " is a folder or a page of Google's, so there is no file. Look into a folder with list_files")
	}
	saved, err := scr.Fetch(ctx, file.Download)
	if err != nil {
		return apphub.Result{}, err
	}
	if saved.Path == "" {
		return apphub.Result{Text: saved.Name + " was saved in the user's Downloads folder."}, nil
	}
	return apphub.Result{Text: "Saved " + saved.Name, Files: []string{saved.Path}}, nil
}

// webAppSignIn leaves the sign-in page open for the user, and says so.
func (s *Service) webAppSignIn(ctx context.Context, scr *botbrowser.Screen, address string) error {
	if scr == nil {
		return errors.New("the browser is not signed in to Google")
	}
	if _, err := scr.Open(ctx, botbrowser.GoogleSignIn(address), false); err != nil {
		return err
	}
	return errors.New("your browser is not signed in to Google. Its sign-in page is open now: ask the user with hand_over to sign in there, which is needed only once. " + workOnWithout)
}
