//go:build !ios && !android

// Package macnotices reads the notifications other apps show on a Mac, for the
// user's Bot. macOS keeps each one in the database of Notification Center,
// which only an app with Full Disk Access can read. Its owner writes to it all
// the time, so every look works on a private copy. After Alma's
// server-go/internal/macnotify.
package macnotices

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Notice is one notification.
type Notice struct {
	ID       int64
	BundleID string // lower case
	App      string
	Title    string
	Subtitle string
	Body     string
	At       time.Time // zero when unknown
}

// Batch is the new notifications of one app, oldest first.
type Batch struct {
	BundleID string
	App      string
	Items    []Notice
}

// systemApps never reach the Bot: Kong's own notices, which are about the Bot
// already, and the system's plumbing.
var systemApps = regexp.MustCompile(`^(app\.kong|com\.github\.electron$|_system_center_:|com\.apple\.(screentime|wifi|bluetooth|btusernotifications|controlcenter|tccd|timezoneupdates|replaykit|cmio|universalcontrol))`)

var appNames = map[string]string{
	"com.apple.mobilesms":        "Messages",
	"com.apple.ichat":            "Messages",
	"com.apple.ical":             "Calendar",
	"com.apple.facetime":         "FaceTime",
	"com.apple.mobilephone":      "Phone",
	"com.apple.findmy":           "Find My",
	"com.apple.passbook":         "Wallet",
	"com.apple.testflight":       "TestFlight",
	"com.apple.appstore":         "App Store",
	"company.thebrowser.browser": "Arc",
	"com.tinyspeck.slackmacgap":  "Slack",
	"ru.keepcoder.telegram":      "Telegram",
	"org.telegram.desktop":       "Telegram",
	"com.tencent.xinwechat":      "WeChat",
	"net.whatsapp.whatsapp":      "WhatsApp",
	"com.microsoft.teams2":       "Teams",
	"us.zoom.xos":                "Zoom",
	"com.raycast.macos":          "Raycast",
	"com.electron.lark":          "Lark",
	"com.bytedance.lark":         "Feishu",
}

// AppName is what people call an app: its known name, or the last part of its
// ID.
func AppName(bundleID string) string {
	id := strings.ToLower(bundleID)
	if name, ok := appNames[id]; ok {
		return name
	}
	parts := strings.FieldsFunc(id, func(r rune) bool { return r == '.' || r == ':' })
	if len(parts) == 0 {
		return bundleID
	}
	last := parts[len(parts)-1]
	r, size := utf8.DecodeRuneInString(last)
	return strings.ToUpper(string(r)) + last[size:]
}

// decode reads one record. It reports false for one without words.
func decode(id int64, bundleID string, data []byte) (Notice, bool) {
	root, err := parsePlist(data)
	if err != nil {
		return Notice{}, false
	}
	record, _ := root.(map[string]any)
	request, _ := record["req"].(map[string]any)
	text := func(v any) string {
		s, _ := v.(string)
		return strings.TrimSpace(s)
	}
	n := Notice{ID: id, Title: text(request["titl"]), Subtitle: text(request["subt"]), Body: text(request["body"])}
	if n.Title == "" && n.Body == "" {
		return Notice{}, false
	}
	app := text(record["app"])
	if app == "" {
		app = bundleID
	}
	n.BundleID, n.App = strings.ToLower(app), AppName(app)
	switch at := record["date"].(type) {
	case time.Time:
		n.At = at
	case float64:
		n.At = macTime(at)
	}
	return n, true
}

// batches groups notifications by app, the newest perApp of each.
func batches(list []Notice, perApp int) []Batch {
	list = slices.Clone(list)
	slices.SortStableFunc(list, func(a, b Notice) int { return int(a.ID - b.ID) })
	var out []Batch
	for _, n := range list {
		i := slices.IndexFunc(out, func(b Batch) bool { return b.BundleID == n.BundleID })
		if i < 0 {
			i = len(out)
			out = append(out, Batch{BundleID: n.BundleID, App: n.App})
		}
		out[i].Items = append(out[i].Items, n)
	}
	for i := range out {
		out[i].Items = out[i].Items[max(0, len(out[i].Items)-perApp):]
	}
	return out
}

// sender is who wrote a message of a group, whose text starts with "Name:".
func sender(body string) string {
	body = strings.TrimSpace(body)
	i := strings.IndexAny(body, ":：\n")
	if i <= 0 || body[i] == '\n' || utf8.RuneCountInString(body[:i]) > 40 {
		return ""
	}
	return strings.TrimSpace(body[:i])
}

// from reports whether a part of the name of the chat or of the sender is one
// of names.
func (n Notice) from(names []string) bool {
	for _, have := range []string{n.Title, n.Subtitle, sender(n.Body)} {
		for _, want := range names {
			want = strings.ToLower(strings.TrimSpace(want))
			if want != "" && strings.Contains(strings.ToLower(have), want) {
				return true
			}
		}
	}
	return false
}

// ChatKey names a chat of an app in the list of muted chats.
func ChatKey(bundleID, chat string) string {
	return strings.ToLower(strings.TrimSpace(bundleID)) + ":" + strings.ToLower(strings.TrimSpace(chat))
}

// Filter says which notifications a Bot gets.
type Filter struct {
	MutedApps  []string // bundle IDs
	MutedChats []string // see ChatKey
	IgnoreFrom []string // chats or people, or a part of their name
	OnlyFrom   []string // when it has any, nobody else
}

// Keep is a batch without what the filter leaves out.
func (f Filter) Keep(b Batch) Batch {
	only := slices.ContainsFunc(f.OnlyFrom, func(s string) bool { return strings.TrimSpace(s) != "" })
	b.Items = slices.DeleteFunc(slices.Clone(b.Items), func(n Notice) bool {
		return systemApps.MatchString(n.BundleID) ||
			slices.ContainsFunc(f.MutedApps, func(id string) bool { return strings.EqualFold(id, n.BundleID) }) ||
			n.Title != "" && slices.ContainsFunc(f.MutedChats, func(k string) bool { return strings.EqualFold(k, ChatKey(n.BundleID, n.Title)) }) ||
			n.from(f.IgnoreFrom) || only && !n.from(f.OnlyFrom)
	})
	return b
}

// Words is what a batch says, and the conversation it belongs to: the chat
// when all of it comes from one, else the app.
func (b Batch) Words() (subject, text, thread string) {
	if len(b.Items) == 0 {
		return "", "", b.BundleID
	}
	chat := strings.ToLower(b.Items[0].Title)
	lines := make([]string, len(b.Items))
	for i, n := range b.Items {
		if strings.ToLower(n.Title) != chat {
			chat = ""
		}
		lines[i] = "- " + n.line()
	}
	thread = b.BundleID
	if chat != "" {
		thread += ":" + chat
	}
	if len(b.Items) > 1 {
		return strconv.Itoa(len(b.Items)) + " notifications", strings.Join(lines, "\n"), thread
	}
	n := b.Items[0]
	if text = strings.TrimSpace(n.Subtitle + "\n" + n.Body); text == "" {
		text = n.Title
	}
	return n.Title, text, thread
}

func (n Notice) line() string {
	out := n.Title
	if n.Subtitle != "" && n.Subtitle != n.Title {
		out += " (" + n.Subtitle + ")"
	}
	if n.Body != "" {
		out += ": " + n.Body
	}
	return strings.TrimSpace(out)
}
