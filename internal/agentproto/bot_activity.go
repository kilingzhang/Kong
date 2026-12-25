package agentproto

// Screen memory, as in Alma: a Mac remembers what its user does on the screen,
// and the primary Bot makes sense of it. Pictures stay on the Mac they were
// taken on. The words go to the Bot's computer, a span at a time.

// How the watching of a screen goes.
const (
	ActivityOff         = "off"
	ActivityOK          = "ok"
	ActivityNeedsAccess = "needs_access" // Screen Recording is missing
	ActivityUnsupported = "unsupported"
)

// ActivitySettings says what a Mac remembers of its screen.
type ActivitySettings struct {
	On bool `json:"on"`
	// HiddenApps are the IDs of apps Kong never looks at.
	HiddenApps []string `json:"hidden_apps"`
	// HideWords are words or patterns that never get into the Bot's memory.
	HideWords []string `json:"hide_words,omitempty"`
	// MaxGB is how much room the pictures may take.
	MaxGB int `json:"max_gb"`
}

// ActivityApp is an app and how long it was in front.
type ActivityApp struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Ms   int64  `json:"ms,omitempty"`
}

// BotActivity is the agent.bots.activity.get result.
type BotActivity struct {
	ActivitySettings
	Status string `json:"status"`
	// Apps were in front lately.
	Apps         []ActivityApp `json:"apps,omitempty"`
	PictureBytes int64         `json:"picture_bytes"`
	Pictures     int           `json:"pictures"`
}

// ActivitySetInput changes the fields it names.
type ActivitySetInput struct {
	On         *bool     `json:"on,omitempty"`
	HiddenApps *[]string `json:"hidden_apps,omitempty"`
	HideWords  *[]string `json:"hide_words,omitempty"`
	MaxGB      *int      `json:"max_gb,omitempty"`
}

// ActivityCheckInput looks at the permission again, and has macOS ask for it
// and opens its page of the system's settings first when asked to.
type ActivityCheckInput struct {
	OpenSettings bool `json:"open_settings,omitempty"`
}

// PeerNoteActivity brings a span to the computer of the primary Bot, and
// PeerNoteActivityGone says that a Mac forgot all of its own.
const (
	PeerNoteActivity     = "bot_activity"
	PeerNoteActivityGone = "bot_activity_gone"
)

// ActivityGone names the Mac that forgot its spans.
type ActivityGone struct {
	Device string `json:"device"`
}

// ActivityLine is something seen at a time.
type ActivityLine struct {
	AtMs int64  `json:"at_ms"`
	App  string `json:"app,omitempty"`
	Text string `json:"text"`
	URL  string `json:"url,omitempty"`
}

// ActivitySpan is what the user did on a Mac from when they came until they
// went idle.
type ActivitySpan struct {
	ID         string `json:"id"`
	Device     string `json:"device,omitempty"` // host ID
	DeviceName string `json:"device_name,omitempty"`
	StartMs    int64  `json:"start_ms"`
	EndMs      int64  `json:"end_ms"`
	// Apps in the order they first came to the front.
	Apps     []ActivityApp  `json:"apps,omitempty"`
	Events   []ActivityLine `json:"events,omitempty"` // Text is focus, click, key, or hidden
	Titles   []ActivityLine `json:"titles,omitempty"`
	Visits   []ActivityLine `json:"visits,omitempty"`
	Words    []ActivityLine `json:"words,omitempty"` // what the screen said
	Clicks   int            `json:"clicks,omitempty"`
	Keys     int            `json:"keys,omitempty"`
	Pictures int            `json:"pictures,omitempty"`
}

// ActivityRef is a pull request, an issue, or a commit.
type ActivityRef struct {
	Label string `json:"label"`
	Ref   string `json:"ref,omitempty"`
	Repo  string `json:"repo,omitempty"`
	URL   string `json:"url,omitempty"`
}

// ActivityPerson is somebody the user had to do with.
type ActivityPerson struct {
	Handle string `json:"handle"`
	Name   string `json:"name,omitempty"`
}

// ActivityEntities are the things a span was about, by name.
type ActivityEntities struct {
	PRs         []ActivityRef    `json:"prs,omitempty"`
	Issues      []ActivityRef    `json:"issues,omitempty"`
	Commits     []ActivityRef    `json:"commits,omitempty"`
	People      []ActivityPerson `json:"people,omitempty"`
	Identifiers []string         `json:"identifiers,omitempty"`
	Repos       []string         `json:"repos,omitempty"`
	Versions    []string         `json:"versions,omitempty"`
	Events      []string         `json:"events,omitempty"`
	Decisions   []string         `json:"decisions,omitempty"`
	URLs        []string         `json:"urls,omitempty"`
}

// How far a span was made sense of.
const (
	ActivityPending  = "pending"
	ActivityAnalyzed = "analyzed"
	ActivityNotWorth = "not_worth"
	ActivitySkipped  = "skipped"
	ActivityFailed   = "failed"
)

// ActivitySense is what the Bot made of a span.
type ActivitySense struct {
	Status      string           `json:"status"`
	Title       string           `json:"title,omitempty"`
	Description string           `json:"description,omitempty"`
	Project     string           `json:"project,omitempty"`
	Topics      []string         `json:"topics,omitempty"`
	Highlights  []string         `json:"highlights,omitempty"`
	Entities    ActivityEntities `json:"entities"`
	Meeting     bool             `json:"meeting,omitempty"`
}

// ActivitySession is a span with what the Bot made of it.
type ActivitySession struct {
	ActivitySpan
	ActivitySense
}

// ActivityAskInput asks what the user did. A question uses the fields it needs.
type ActivityAskInput struct {
	Query   string `json:"query,omitempty"`   // words to look for on the screen
	ID      string `json:"id,omitempty"`      // a session
	Minutes int    `json:"minutes,omitempty"` // how far a digest looks back, 120 unless given
	Limit   int    `json:"limit,omitempty"`
	Day     string `json:"day,omitempty"` // of a report: today, yesterday, or 2026-12-25
	Force   bool   `json:"force,omitempty"`
}

// ActivityAnswer is a text about what the user did.
type ActivityAnswer struct {
	Text string `json:"text"`
}
