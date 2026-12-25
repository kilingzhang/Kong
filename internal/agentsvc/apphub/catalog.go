//go:build !ios && !android

package apphub

import (
	"slices"
	"strings"

	"kong/internal/agentproto"
)

// entry is an app of Kong's own list: the official server of a service.
type entry struct {
	agentproto.BotAppEntry
	// scopes are what a sign-in asks for. Empty takes what the service suggests.
	scopes []string
	// drafts are the tools that send mail or a message, by name.
	drafts map[string]Draft
}

// Draft says which inputs of a sending tool the user reads and edits. An
// empty name means the tool has no such input.
type Draft struct {
	Kind    string // DraftEmail | DraftMessage
	To      string
	Cc      string
	Bcc     string
	Subject string
	Body    string
	// HTML is the input with a formatted copy of the body. An edit drops it.
	HTML  string
	Files string
}

// What a draft sends.
const (
	DraftEmail   = "email"
	DraftMessage = "message"
)

// The apps that work in the browser.
const (
	GmailID    = "gmail"
	CalendarID = "google-calendar"
	DriveID    = "google-drive"
	DocsID     = "google-docs"
	SheetsID   = "google-sheets"
)

const googleScope = "https://www.googleapis.com/auth/"

// catalog is short on purpose: services many people use, and none that asks for
// a key. The public registry and a custom connector serve the rest.
var catalog = []entry{
	// Google's apps work in the browser (bots_web_apps.go). Their scopes and
	// drafts serve who connected them with a client ID before.
	app(GmailID, "Gmail", "Find mail and read whole conversations.", "", "https://mail.google.com", agentproto.BotAppAuthBrowser).
		scoped(googleScope + "gmail.modify").
		drafting(map[string]Draft{
			"send_message": {Kind: DraftEmail, To: "to", Cc: "cc", Bcc: "bcc", Subject: "subject", Body: "body", HTML: "htmlBody", Files: "attachments"},
			"reply":        {Kind: DraftEmail, To: "to", Cc: "cc", Bcc: "bcc", Body: "body", HTML: "htmlBody", Files: "attachments"},
			"forward":      {Kind: DraftEmail, To: "to", Cc: "cc", Bcc: "bcc", Body: "forwardText", HTML: "htmlBody", Files: "attachments"},
		}),
	app(CalendarID, "Google Calendar", "See events and guests, and find a time that suits all.", "", "https://calendar.google.com", agentproto.BotAppAuthBrowser).
		scoped(googleScope+"calendar.events", googleScope+"calendar.readonly"),
	app(DriveID, "Google Drive", "Find and download files, also what they say inside.", "", "https://drive.google.com", agentproto.BotAppAuthBrowser).
		scoped(googleScope + "drive"),
	app(DocsID, "Google Docs", "Find and read documents.", "", "https://docs.google.com", agentproto.BotAppAuthBrowser).
		scoped(googleScope+"documents", googleScope+"drive.readonly"),
	app(SheetsID, "Google Sheets", "Find spreadsheets and read their cells.", "", "https://sheets.google.com", agentproto.BotAppAuthBrowser).
		scoped(googleScope+"spreadsheets", googleScope+"drive.readonly"),
	app("notion", "Notion", "Search, read, and write pages and databases.", "https://mcp.notion.com/mcp", "https://notion.so", agentproto.BotAppAuthAuto),
	app("linear", "Linear", "Find and manage issues, projects, and documents.", "https://mcp.linear.app/mcp", "https://linear.app", agentproto.BotAppAuthAuto),
	app("atlassian", "Jira and Confluence", "Work with Jira issues and Confluence pages.", "https://mcp.atlassian.com/v1/mcp", "https://www.atlassian.com", agentproto.BotAppAuthAuto),
	app("todoist", "Todoist", "Add, find, and finish tasks.", "https://ai.todoist.net/mcp", "https://todoist.com", agentproto.BotAppAuthAuto),
	app("dropbox", "Dropbox", "Find, read, and organize files.", "https://mcp.dropbox.com/mcp", "https://dropbox.com", agentproto.BotAppAuthAuto),
	app("canva", "Canva", "Find, create, and export designs.", "https://mcp.canva.com/mcp", "https://canva.com", agentproto.BotAppAuthAuto),
	app("gitlab", "GitLab", "Work with projects, issues, and merge requests.", "https://gitlab.com/api/v4/mcp", "https://gitlab.com", agentproto.BotAppAuthAuto),
	app("sentry", "Sentry", "Look into errors, issues, and releases.", "https://mcp.sentry.dev/mcp", "https://sentry.io", agentproto.BotAppAuthAuto),
	app("cloudflare", "Cloudflare", "Work with your account through its API.", "https://mcp.cloudflare.com/mcp", "https://cloudflare.com", agentproto.BotAppAuthAuto),
	app("supabase", "Supabase", "Work with your projects and databases.", "https://mcp.supabase.com/mcp", "https://supabase.com", agentproto.BotAppAuthAuto),
	app("stripe", "Stripe", "Look up and manage customers, payments, and invoices.", "https://mcp.stripe.com", "https://stripe.com", agentproto.BotAppAuthAuto),
}

// connectedBefore are apps the list no longer offers. One that is connected
// keeps what Kong knows of it: above all, that a message waits as a draft.
var connectedBefore = []entry{
	app("slack", "Slack", "", "", "", agentproto.BotAppAuthClientID).drafting(map[string]Draft{
		"slack_send_message": {Kind: DraftMessage, To: "channel_id", Body: "message"},
	}),
	app("github", "GitHub", "", "", "", agentproto.BotAppAuthToken).
		scoped("repo", "read:org", "read:user", "notifications", "project"),
}

func app(id, name, what, url, site, auth string) entry {
	return entry{BotAppEntry: agentproto.BotAppEntry{ID: id, Name: name, Description: what, URL: url, Website: site, Auth: auth, Official: true}}
}

func (e entry) scoped(scopes ...string) entry { e.scopes = scopes; return e }

func (e entry) drafting(d map[string]Draft) entry { e.drafts = d; return e }

// Catalog returns Kong's own list of apps.
func Catalog() []agentproto.BotAppEntry {
	out := make([]agentproto.BotAppEntry, len(catalog))
	for i, e := range catalog {
		out[i] = e.BotAppEntry
	}
	return out
}

// listed returns an app one can add from Kong's own list.
func listed(id string) (entry, bool) { return findEntry(catalog, id) }

// curated returns what Kong knows of an app, listed or connected before.
func curated(id string) (entry, bool) {
	if e, ok := listed(id); ok {
		return e, true
	}
	return findEntry(connectedBefore, id)
}

func findEntry(list []entry, id string) (entry, bool) {
	i := slices.IndexFunc(list, func(e entry) bool { return e.ID == id })
	if i < 0 || id == "" {
		return entry{}, false
	}
	return list[i], true
}

// searchCatalog finds entries whose name or description has every word.
func searchCatalog(query string) []agentproto.BotAppEntry {
	words := strings.Fields(strings.ToLower(query))
	return slices.DeleteFunc(Catalog(), func(e agentproto.BotAppEntry) bool {
		hay := strings.ToLower(e.ID + " " + e.Name + " " + e.Description)
		return slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(hay, w) })
	})
}
