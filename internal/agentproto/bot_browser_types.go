package agentproto

import (
	"encoding/json"
	"strings"
)

// BotScreen is what a bot has open in the browser of its computer. Each chat
// and each piece of work has a screen of its own, named by its session.
type BotScreen struct {
	SessionID string         `json:"session_id"`
	BotID     string         `json:"bot_id,omitempty"`
	Open      bool           `json:"open,omitempty"`
	URL       string         `json:"url,omitempty"`
	Title     string         `json:"title,omitempty"`
	Loading   bool           `json:"loading,omitempty"`
	Tabs      []BotScreenTab `json:"tabs,omitempty"`
	// User is set while the user has taken over.
	User bool `json:"user,omitempty"`
	// Elsewhere is set when they took over in the browser itself. Kong can
	// then only take the page back.
	Elsewhere bool `json:"elsewhere,omitempty"`
	// Browser names the browser the page is open in, such as "Keel".
	Browser string `json:"browser,omitempty"`
	// Question is what the page asks in a box of its own, and waits for.
	Question string `json:"question,omitempty"`
	Prompts  bool   `json:"prompts,omitempty"` // it wants text as the answer
	// Ask is what the bot wants the user to do here.
	Ask        string `json:"ask,omitempty"`
	LastUsedMs int64  `json:"last_used_ms,omitempty"`
}

// BotScreenTab is an open page.
type BotScreenTab struct {
	Title  string `json:"title,omitempty"`
	URL    string `json:"url,omitempty"`
	Active bool   `json:"active,omitempty"`
}

// BotScreensResult is the agent.bots.screens.list result, the last used first.
type BotScreensResult struct {
	Screens []BotScreen `json:"screens"`
}

// BotScreenFrameInput asks for a picture newer than After, and waits for one.
type BotScreenFrameInput struct {
	SessionID string `json:"session_id"`
	After     uint64 `json:"after,omitempty"`
	WaitMs    int    `json:"wait_ms,omitempty"`
}

// BotScreenFrame is a picture of a screen.
type BotScreenFrame struct {
	JPEG   []byte    `json:"jpeg,omitempty"` // empty when nothing changed
	Seq    uint64    `json:"seq"`
	Width  int       `json:"width"`
	Height int       `json:"height"`
	Screen BotScreen `json:"screen"`
	// Pointer is where the bot points, nil on a page it has not touched.
	Pointer *BotPointer `json:"pointer,omitempty"`
}

// BotPointer is where a bot points on a page. Clicks counts up.
type BotPointer struct {
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Clicks int     `json:"clicks,omitempty"`
}

// BotScreenTakeInput gives a screen to the user, or back to the bot.
type BotScreenTakeInput struct {
	SessionID string `json:"session_id"`
	User      bool   `json:"user"`
	// Decline is set when the user will not do the step the bot asked for.
	Decline bool `json:"decline,omitempty"`
}

// BotScreenEvent is one thing the user does on a screen they took over.
type BotScreenEvent struct {
	Do     string  `json:"do"` // move, down, up, wheel, key, text, open, back, forward, reload, tab, close, answer
	X      float64 `json:"x,omitempty"`
	Y      float64 `json:"y,omitempty"`
	DX     float64 `json:"dx,omitempty"`
	DY     float64 `json:"dy,omitempty"`
	Button string  `json:"button,omitempty"`
	Clicks int     `json:"clicks,omitempty"`
	Text   string  `json:"text,omitempty"`
	Alt    bool    `json:"alt,omitempty"`
	Ctrl   bool    `json:"ctrl,omitempty"`
	Meta   bool    `json:"meta,omitempty"`
	Shift  bool    `json:"shift,omitempty"`
	Tab    int     `json:"tab,omitempty"`
	Yes    bool    `json:"yes,omitempty"`
}

// BotScreenInput sends what the user did, oldest first.
type BotScreenInput struct {
	SessionID string           `json:"session_id"`
	Events    []BotScreenEvent `json:"events"`
	// Copy asks for the selected text.
	Copy bool `json:"copy,omitempty"`
}

// BotScreenInputResult answers with what was selected, and whether the page
// waits for text after a click.
type BotScreenInputResult struct {
	Copied string `json:"copied,omitempty"`
	Typing bool   `json:"typing,omitempty"`
}

// What the id of something a bot asked the user for begins with. Once the user
// has answered, the bot goes on with a message that carries this id.
const (
	BotHandoverIDPrefix = "hand_"
	BotSecretIDPrefix   = "secret_"
	BotDeviceIDPrefix   = "device_"
	BotConnectIDPrefix  = "connect_"
	BotOKIDPrefix       = "ok_"
)

// BotAnswerIDPrefix begins the id of a message with what the user answered to
// a bot's question on a card. The chat shows it as any message of theirs.
const BotAnswerIDPrefix = "answer_"

// IsBotAskID reports the id of something a bot asked the user for.
func IsBotAskID(id string) bool {
	for _, prefix := range []string{BotHandoverIDPrefix, BotSecretIDPrefix, BotDeviceIDPrefix, BotConnectIDPrefix, BotOKIDPrefix} {
		if strings.HasPrefix(id, prefix) {
			return true
		}
	}
	return false
}

// How a hand over stands.
const (
	BotAskOpen   = "open"
	BotAskDone   = "done"
	BotAskClosed = "closed" // a newer one took its place, or the user ended the work
)

// BotHandover asks the user to do one step in the bot's browser themselves.
type BotHandover struct {
	ID          string `json:"id"`
	SessionID   string `json:"session_id"`
	Reason      string `json:"reason"`
	Site        string `json:"site,omitempty"`
	State       string `json:"state"`
	CreatedAtMs int64  `json:"created_at_ms,omitempty"`
}

// SiteName is a website as the user knows it: without its scheme and "www.".
func SiteName(site string) string {
	_, host, ok := strings.Cut(site, "://")
	if !ok {
		host = site
	}
	host, _, _ = strings.Cut(host, "/")
	return strings.TrimPrefix(host, "www.")
}

// BrowserStep is a step in a page, as Auto Review and the approval card see it.
type BrowserStep struct {
	Do       string   `json:"do"` // click, type, "key Enter", upload, agree, open
	Element  string   `json:"element,omitempty"`
	Page     string   `json:"page,omitempty"`
	LeadsTo  string   `json:"leads_to,omitempty"`
	SendsTo  string   `json:"sends_form_to,omitempty"`
	Form     string   `json:"form,omitempty"`
	Types    string   `json:"types,omitempty"`
	Files    []string `json:"files,omitempty"`
	Question string   `json:"page_asks,omitempty"`
	Around   string   `json:"text_around,omitempty"`
	Reason   string   `json:"reason,omitempty"`
}

// ParseBrowserStep reads a step back from its JSON.
func ParseBrowserStep(raw string) (st BrowserStep, ok bool) {
	return st, json.Unmarshal([]byte(raw), &st) == nil && st.Do != ""
}

// Detail names the website and what the step sends there.
func (st BrowserStep) Detail() string {
	parts := []string{SiteName(st.Page)}
	for _, p := range []string{st.Question, st.Types, st.Form, strings.Join(st.Files, "\n")} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, "\n")
}
