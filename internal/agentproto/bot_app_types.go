package agentproto

import (
	"errors"
	"net/netip"
	"net/url"
	"slices"
	"strings"
)

// How Kong reaches an app.
const (
	BotAppRemote  = "remote"  // over HTTPS
	BotAppCommand = "command" // a program on the home host
)

// Where an app's account stands.
const (
	BotAppConnecting = "connecting" // being reached for the first time; a program may download itself first
	BotAppReady      = "ready"      // signed in, or needs no sign-in
	BotAppNeedsAuth  = "needs_auth" // the user has to sign in
	BotAppFailed     = "failed"     // signed in or not needed, but the app does not answer
)

// How an app in the catalog signs in.
const (
	BotAppAuthNone = "none"
	BotAppAuthAuto = "auto" // the service registers Kong by itself
	// None in the list any more, but in apps connected before.
	BotAppAuthClientID = "client_id" // the user has a client ID and secret from the service
	BotAppAuthToken    = "token"     // an access token, or a client ID
	BotAppAuthBrowser  = "browser"   // nothing to add: Kong uses its page in the browser of the bots
)

// Limits on apps.
const (
	MaxBotApps        = 100
	MaxBotAppAccounts = 10
)

// BotAppRedirectURL is where a sign-in comes back to on the user's device.
// The port is fixed because some services want it registered.
const BotAppRedirectURL = "http://127.0.0.1:33418/callback"

// BotAppAccount is one sign-in to an app.
type BotAppAccount struct {
	ID    string `json:"id"`
	Label string `json:"label,omitempty"` // such as work; empty for an only account
	State string `json:"state"`
	Error string `json:"error,omitempty"`
}

// BotApp is an app the bots of a computer can use. Secrets never appear in it.
type BotApp struct {
	ID          string `json:"id"`
	CatalogID   string `json:"catalog_id,omitempty"` // curated ID or registry name; empty for one the user described
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Type        string `json:"type"` // BotAppRemote | BotAppCommand
	// Remote.
	URL             string   `json:"url,omitempty"`
	HeaderNames     []string `json:"header_names,omitempty"`
	ClientID        string   `json:"client_id,omitempty"`
	HasClientSecret bool     `json:"has_client_secret,omitempty"`
	Auth            string   `json:"auth,omitempty"` // BotAppAuth*
	// Command.
	Command string   `json:"command,omitempty"`
	Args    []string `json:"args,omitempty"`

	Accounts  []BotAppAccount `json:"accounts"`
	AddedAtMs int64           `json:"added_at_ms"`
}

// State sums up an app's accounts: ready when one works.
func (a BotApp) State() string {
	state := BotAppNeedsAuth
	for _, acc := range a.Accounts {
		if acc.State == BotAppReady {
			return BotAppReady
		}
		state = acc.State
	}
	return state
}

// Account returns an app's account by ID. An empty ID means the first one that works, or the first.
func (a BotApp) Account(id string) (BotAppAccount, bool) {
	for _, acc := range a.Accounts {
		if acc.ID == id || (id == "" && acc.State == BotAppReady) {
			return acc, true
		}
	}
	if id == "" && len(a.Accounts) > 0 {
		return a.Accounts[0], true
	}
	return BotAppAccount{}, false
}

// BotAppEntry is an app one can add.
type BotAppEntry struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	URL         string `json:"url"`
	Website     string `json:"website,omitempty"`
	Auth        string `json:"auth,omitempty"`     // BotAppAuth*; empty when unknown until tried
	Official    bool   `json:"official,omitempty"` // from Kong's own list
	// Publisher is the domain that put an app into the public registry.
	Publisher string `json:"publisher,omitempty"`
}

// BotAppHeader is an HTTP header Kong sends to an app.
type BotAppHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// BotAppAddInput adds an app from the catalog, or one the user describes.
type BotAppAddInput struct {
	CatalogID    string         `json:"catalog_id,omitempty"`
	Name         string         `json:"name,omitempty"`
	Type         string         `json:"type,omitempty"`
	URL          string         `json:"url,omitempty"`
	Headers      []BotAppHeader `json:"headers,omitempty"`
	ClientID     string         `json:"client_id,omitempty"`
	ClientSecret string         `json:"client_secret,omitempty"`
	Token        string         `json:"token,omitempty"`
	Command      string         `json:"command,omitempty"`
	Args         []string       `json:"args,omitempty"`
}

// Check reports what is wrong with an app the user describes.
func (in BotAppAddInput) Check() error {
	if strings.TrimSpace(in.Name) == "" {
		return &BotInvalidError{Field: "name", Reason: "give the app a name"}
	}
	switch in.Type {
	case BotAppCommand:
		if strings.TrimSpace(in.Command) == "" {
			return &BotInvalidError{Field: "command", Reason: "say which command starts the app"}
		}
	case BotAppRemote:
		u, err := url.Parse(strings.TrimSpace(in.URL))
		if err != nil || u.Host == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
			return &BotInvalidError{Field: "url", Reason: "use an https address"}
		}
		if u.Scheme == "http" && !IsPrivateHost(u.Hostname()) {
			return &BotInvalidError{Field: "url", Reason: "use https for an address on the internet"}
		}
		for _, h := range in.Headers {
			if !validHeaderName(strings.TrimSpace(h.Name)) || strings.ContainsAny(h.Value, "\r\n") {
				return &BotInvalidError{Field: "headers", Reason: "a header needs a name of letters, digits, and dashes, and a value on one line"}
			}
		}
		if in.ClientSecret != "" && strings.TrimSpace(in.ClientID) == "" {
			return &BotInvalidError{Field: "client_id", Reason: "a client secret needs its client ID"}
		}
	default:
		return &BotInvalidError{Field: "type", Reason: "use remote or command"}
	}
	return nil
}

// IsPrivateHost reports a host name or address that only this computer or its network can reach.
func IsPrivateHost(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() || netip.MustParsePrefix("100.64.0.0/10").Contains(ip)
	}
	return !strings.Contains(host, ".") || slices.ContainsFunc([]string{".localhost", ".local", ".lan", ".internal", ".home.arpa", ".ts.net"}, func(suffix string) bool { return strings.HasSuffix(host, suffix) })
}

func validHeaderName(s string) bool {
	return s != "" && !strings.ContainsFunc(s, func(r rune) bool {
		return !(r == '-' || r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z')
	})
}

// BotAppListResult is what a computer's bots can use, and Kong's own catalog.
type BotAppListResult struct {
	Apps    []BotApp      `json:"apps"`
	Catalog []BotAppEntry `json:"catalog"`
}

// BotAppSearchInput looks for apps beyond Kong's own catalog.
type BotAppSearchInput struct {
	Query string `json:"query"`
}

// BotAppSearchResult is what a search found.
type BotAppSearchResult struct {
	Found []BotAppEntry `json:"found"`
	// RegistryFailed is set when only Kong's own list was searched.
	RegistryFailed bool `json:"registry_failed,omitempty"`
}

// BotAppToolsResult lists an app's tools.
type BotAppToolsResult struct {
	Tools []BotAppTool `json:"tools"`
}

// BotAppIDInput names an app, and one of its accounts.
type BotAppIDInput struct {
	ID        string `json:"id"`
	AccountID string `json:"account_id,omitempty"`
}

// BotAppAccountInput adds an account to an app, or names one.
type BotAppAccountInput struct {
	AppID     string `json:"app_id"`
	AccountID string `json:"account_id,omitempty"` // empty adds one
	Label     string `json:"label"`
}

// BotAppUpdateInput changes how Kong signs in to an app. Nil leaves a value as it is.
type BotAppUpdateInput struct {
	ID           string  `json:"id"`
	Name         *string `json:"name,omitempty"`
	ClientID     *string `json:"client_id,omitempty"`
	ClientSecret *string `json:"client_secret,omitempty"`
}

// BotAppSignInInput starts a sign-in. RedirectURL is where this device waits for it.
type BotAppSignInInput struct {
	AppID       string `json:"app_id"`
	AccountID   string `json:"account_id,omitempty"`
	RedirectURL string `json:"redirect_url,omitempty"`
	// Token signs in with an access token instead of the browser.
	Token string `json:"token,omitempty"`
}

// BotAppSignIn is a sign-in the user finishes in a browser. Without a URL the account is ready.
type BotAppSignIn struct {
	ID  string `json:"id,omitempty"`
	URL string `json:"url,omitempty"`
}

// BotAppSignInResult is what the browser brought back.
type BotAppSignInResult struct {
	ID    string `json:"id"`
	Code  string `json:"code,omitempty"`
	State string `json:"state,omitempty"`
	Iss   string `json:"iss,omitempty"`
	Error string `json:"error,omitempty"` // the user said no, or closed the page
}

// BotAppTool is a tool of an app.
type BotAppTool struct {
	Name        string `json:"name"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	ReadOnly    bool   `json:"read_only,omitempty"` // the app says it only reads
	InputSchema any    `json:"input_schema,omitempty"`
}

// ErrBotAppNotFound reports an app that is not on this computer.
var ErrBotAppNotFound = errors.New("app not found")

// BotAppNeedsSignInError reports a call to an app the user has to sign in to.
type BotAppNeedsSignInError struct{ AppID, AccountID, Name string }

func (e *BotAppNeedsSignInError) Error() string {
	return e.Name + " needs the user to sign in. Show them the Connect card with the apps tool, action connect, and go on with what does not need it."
}

// FindBotApp returns the app a bot or the user names: by ID, catalog ID, or name.
func FindBotApp(apps []BotApp, name string) (BotApp, bool) {
	name = strings.TrimSpace(name)
	for _, match := range []func(BotApp) bool{
		func(a BotApp) bool { return a.ID == name },
		func(a BotApp) bool { return a.CatalogID != "" && strings.EqualFold(a.CatalogID, name) },
		func(a BotApp) bool { return strings.EqualFold(a.Name, name) },
	} {
		if i := slices.IndexFunc(apps, match); i >= 0 && name != "" {
			return apps[i], true
		}
	}
	return BotApp{}, false
}

// BotConnectCard asks the user to sign in to an app, in a bot's chat. Whether
// it is done is the app's state, not the card's.
type BotConnectCard struct {
	AppID     string `json:"app_id"`
	AccountID string `json:"account_id,omitempty"`
	Name      string `json:"name"`
	CatalogID string `json:"catalog_id,omitempty"`
}

// What a draft is and where it stands.
const (
	BotDraftEmail   = "email"
	BotDraftMessage = "message"

	BotDraftOpen      = "open"
	BotDraftSent      = "sent"
	BotDraftDiscarded = "discarded"
)

// Limits on drafts.
const (
	MaxBotDrafts         = 100 // kept per bot
	MaxBotDraftBodyRunes = 50000
)

// BotDraft is mail or a message a bot wrote that waits for the user. Each
// change adds an event with the same ID; the newest one counts.
type BotDraft struct {
	ID        string   `json:"id"`
	Kind      string   `json:"kind"`
	State     string   `json:"state"`
	App       string   `json:"app"` // its name
	CatalogID string   `json:"catalog_id,omitempty"`
	Account   string   `json:"account,omitempty"` // its label, when the app has several
	To        []string `json:"to,omitempty"`
	// ToName is a channel or person as the user knows it, when To is an ID.
	ToName  string   `json:"to_name,omitempty"`
	Cc      []string `json:"cc,omitempty"`
	Bcc     []string `json:"bcc,omitempty"`
	Subject string   `json:"subject,omitempty"`
	Body    string   `json:"body"`
	Files   []string `json:"files,omitempty"` // names of what goes with it
	// Reply is set when recipients or the subject come from the mail it answers.
	Reply bool `json:"reply,omitempty"`
	// Edited is set when the user changed it before sending.
	Edited bool `json:"edited,omitempty"`
}

// BotDraftAnswerInput sends a draft as the user edited it, or discards it.
type BotDraftAnswerInput struct {
	BotID   string `json:"bot_id"`
	DraftID string `json:"draft_id"`
	Send    bool   `json:"send"`
	// What the user changed. Nil leaves a part as the bot wrote it.
	To      *[]string `json:"to,omitempty"`
	Cc      *[]string `json:"cc,omitempty"`
	Bcc     *[]string `json:"bcc,omitempty"`
	Subject *string   `json:"subject,omitempty"`
	Body    *string   `json:"body,omitempty"`
}
