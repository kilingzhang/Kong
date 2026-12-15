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

const (
	googleScope = "https://www.googleapis.com/auth/"
	googleSetup = "https://developers.google.com/workspace/guides/configure-mcp-servers"
)

var catalog = []entry{
	app("gmail", "Gmail", "Search and read mail, draft and send, and apply labels.", "https://gmailmcp.googleapis.com/mcp/v1", "https://mail.google.com", agentproto.BotAppAuthClientID).setup(googleSetup).
		scoped(googleScope + "gmail.modify").
		drafting(map[string]Draft{
			"send_message": {Kind: DraftEmail, To: "to", Cc: "cc", Bcc: "bcc", Subject: "subject", Body: "body", HTML: "htmlBody", Files: "attachments"},
			"reply":        {Kind: DraftEmail, To: "to", Cc: "cc", Bcc: "bcc", Body: "body", HTML: "htmlBody", Files: "attachments"},
			"forward":      {Kind: DraftEmail, To: "to", Cc: "cc", Bcc: "bcc", Body: "forwardText", HTML: "htmlBody", Files: "attachments"},
		}),
	app("google-calendar", "Google Calendar", "Read calendars, find free time, create events, and answer invitations.", "https://calendarmcp.googleapis.com/mcp/v1", "https://calendar.google.com", agentproto.BotAppAuthClientID).setup(googleSetup).
		scoped(googleScope+"calendar.events", googleScope+"calendar.readonly"),
	app("google-drive", "Google Drive", "Find, read, create, and share files.", "https://drivemcp.googleapis.com/mcp/v1", "https://drive.google.com", agentproto.BotAppAuthClientID).setup(googleSetup).
		scoped(googleScope + "drive"),
	app("google-docs", "Google Docs", "Read and edit documents in place.", "https://docsmcp.googleapis.com/mcp/v1", "https://docs.google.com", agentproto.BotAppAuthClientID).setup(googleSetup).
		scoped(googleScope+"documents", googleScope+"drive.readonly"),
	app("google-sheets", "Google Sheets", "Read and edit cells in spreadsheets.", "https://sheetsmcp.googleapis.com/mcp/v1", "https://sheets.google.com", agentproto.BotAppAuthClientID).setup(googleSetup).
		scoped(googleScope+"spreadsheets", googleScope+"drive.readonly"),
	app("slack", "Slack", "Read channels and threads, search, and post as you.", "https://mcp.slack.com/mcp", "https://slack.com", agentproto.BotAppAuthClientID).setup("https://docs.slack.dev/ai/slack-mcp-server/").
		drafting(map[string]Draft{
			"slack_send_message": {Kind: DraftMessage, To: "channel_id", Body: "message"},
		}),
	app("github", "GitHub", "Work with repositories, issues, pull requests, and checks.", "https://api.githubcopilot.com/mcp/", "https://github.com", agentproto.BotAppAuthToken).setup("https://github.com/settings/personal-access-tokens/new").
		scoped("repo", "read:org", "read:user", "notifications", "project"),
	app("notion", "Notion", "Search, read, and write pages and databases.", "https://mcp.notion.com/mcp", "https://notion.so", agentproto.BotAppAuthAuto),
	app("linear", "Linear", "Find and manage issues, projects, and documents.", "https://mcp.linear.app/mcp", "https://linear.app", agentproto.BotAppAuthAuto),
	app("sentry", "Sentry", "Look into errors, issues, and releases.", "https://mcp.sentry.dev/mcp", "https://sentry.io", agentproto.BotAppAuthAuto),
	app("atlassian", "Jira and Confluence", "Work with Jira issues and Confluence pages.", "https://mcp.atlassian.com/v1/mcp", "https://www.atlassian.com", agentproto.BotAppAuthAuto),
	app("asana", "Asana", "Work in your workspaces, projects, and tasks.", "https://mcp.asana.com/v2/mcp", "https://asana.com", agentproto.BotAppAuthClientID).setup("https://developers.asana.com/docs/integrating-with-asanas-mcp-server"),
	app("todoist", "Todoist", "Add, find, and finish tasks.", "https://ai.todoist.net/mcp", "https://todoist.com", agentproto.BotAppAuthAuto),
	app("clickup", "ClickUp", "Work with tasks, lists, and docs.", "https://mcp.clickup.com/mcp", "https://clickup.com", agentproto.BotAppAuthAuto),
	app("monday", "monday.com", "Work with boards and items.", "https://mcp.monday.com/mcp", "https://monday.com", agentproto.BotAppAuthAuto),
	app("airtable", "Airtable", "Read and change records in your bases.", "https://mcp.airtable.com/mcp", "https://airtable.com", agentproto.BotAppAuthAuto),
	app("calendly", "Calendly", "See and manage scheduling links and meetings.", "https://mcp.calendly.com", "https://calendly.com", agentproto.BotAppAuthAuto),
	app("cal-com", "Cal.com", "See and manage bookings and availability.", "https://mcp.cal.com/mcp", "https://cal.com", agentproto.BotAppAuthAuto),
	app("granola", "Granola", "Search your meeting notes.", "https://mcp.granola.ai/mcp", "https://granola.ai", agentproto.BotAppAuthAuto),
	app("fireflies", "Fireflies", "Search meeting recordings and summaries.", "https://api.fireflies.ai/mcp", "https://fireflies.ai", agentproto.BotAppAuthAuto),
	app("dropbox", "Dropbox", "Find, read, and organize files.", "https://mcp.dropbox.com/mcp", "https://dropbox.com", agentproto.BotAppAuthAuto),
	app("box", "Box", "Search and read files.", "https://mcp.box.com", "https://box.com", agentproto.BotAppAuthClientID).setup("https://developer.box.com/guides/box-mcp/remote"),
	app("canva", "Canva", "Find, create, and export designs.", "https://mcp.canva.com/mcp", "https://canva.com", agentproto.BotAppAuthAuto),
	app("miro", "Miro", "Read and add to boards.", "https://mcp.miro.com/", "https://miro.com", agentproto.BotAppAuthAuto),
	app("gamma", "Gamma", "Make presentations and documents.", "https://mcp.gamma.app/mcp", "https://gamma.app", agentproto.BotAppAuthAuto),
	app("webflow", "Webflow", "Work on sites, pages, and collections.", "https://mcp.webflow.com/mcp", "https://webflow.com", agentproto.BotAppAuthAuto),
	app("gitlab", "GitLab", "Work with projects, issues, and merge requests.", "https://gitlab.com/api/v4/mcp", "https://gitlab.com", agentproto.BotAppAuthAuto),
	app("supabase", "Supabase", "Work with your projects and databases.", "https://mcp.supabase.com/mcp", "https://supabase.com", agentproto.BotAppAuthAuto),
	app("neon", "Neon", "Work with Postgres projects and branches.", "https://mcp.neon.tech/mcp", "https://neon.com", agentproto.BotAppAuthAuto),
	app("cloudflare", "Cloudflare", "Work with your account through its API.", "https://mcp.cloudflare.com/mcp", "https://cloudflare.com", agentproto.BotAppAuthAuto),
	app("posthog", "PostHog", "Query product analytics and manage flags.", "https://mcp.posthog.com/mcp", "https://posthog.com", agentproto.BotAppAuthAuto),
	app("datadog", "Datadog", "Look into metrics, logs, and monitors.", "https://mcp.datadoghq.com/api/unstable/mcp-server/mcp", "https://datadoghq.com", agentproto.BotAppAuthAuto),
	app("pagerduty", "PagerDuty", "See and manage incidents and schedules.", "https://mcp.pagerduty.com/mcp", "https://pagerduty.com", agentproto.BotAppAuthClientID).setup("https://support.pagerduty.com/main/docs/pagerduty-mcp-server"),
	app("hubspot", "HubSpot", "Work with contacts, companies, and deals.", "https://mcp.hubspot.com", "https://hubspot.com", agentproto.BotAppAuthClientID).setup("https://developers.hubspot.com/mcp"),
	app("intercom", "Intercom", "Search conversations and contacts.", "https://mcp.intercom.com/mcp", "https://intercom.com", agentproto.BotAppAuthAuto),
	app("stripe", "Stripe", "Look up and manage customers, payments, and invoices.", "https://mcp.stripe.com", "https://stripe.com", agentproto.BotAppAuthAuto),
	app("paypal", "PayPal", "Work with invoices, orders, and transactions.", "https://mcp.paypal.com/mcp", "https://paypal.com", agentproto.BotAppAuthAuto),
	app("square", "Square", "Work with orders, customers, and catalog.", "https://mcp.squareup.com/mcp", "https://squareup.com", agentproto.BotAppAuthAuto),
	app("ramp", "Ramp", "Look into spending, cards, and bills.", "https://mcp.ramp.com/mcp", "https://ramp.com", agentproto.BotAppAuthAuto),
	app("zapier", "Zapier", "Run actions in the apps you connected to Zapier.", "https://mcp.zapier.com/api/mcp/mcp", "https://zapier.com", agentproto.BotAppAuthAuto),
	app("hugging-face", "Hugging Face", "Search models, datasets, papers, and Spaces.", "https://huggingface.co/mcp", "https://huggingface.co", agentproto.BotAppAuthAuto),
	app("context7", "Context7", "Look up current documentation of code libraries.", "https://mcp.context7.com/mcp", "https://context7.com", agentproto.BotAppAuthNone),
	app("deepwiki", "DeepWiki", "Ask questions about public GitHub repositories.", "https://mcp.deepwiki.com/mcp", "https://deepwiki.com", agentproto.BotAppAuthNone),
}

func app(id, name, what, url, site, auth string) entry {
	return entry{BotAppEntry: agentproto.BotAppEntry{ID: id, Name: name, Description: what, URL: url, Website: site, Auth: auth, Official: true}}
}

func (e entry) setup(page string) entry { e.SetupURL = page; return e }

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

func curated(id string) (entry, bool) {
	i := slices.IndexFunc(catalog, func(e entry) bool { return e.ID == id })
	if i < 0 || id == "" {
		return entry{}, false
	}
	return catalog[i], true
}

// searchCatalog finds entries whose name or description has every word.
func searchCatalog(query string) []agentproto.BotAppEntry {
	words := strings.Fields(strings.ToLower(query))
	return slices.DeleteFunc(Catalog(), func(e agentproto.BotAppEntry) bool {
		hay := strings.ToLower(e.ID + " " + e.Name + " " + e.Description)
		return slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(hay, w) })
	})
}
