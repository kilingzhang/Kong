package agentproto

// What comes to the user from outside also comes to their primary Bot, as in
// Alma: new mail, and the notifications other apps show on a Mac. The Bot
// sorts it, takes up what is work, and tells the user what matters.

// How the watching of a Mac's notifications goes.
const (
	NoticesOff         = "off"
	NoticesOK          = "ok"
	NoticesNeedAccess  = "needs_access" // Full Disk Access is missing
	NoticesUnsupported = "unsupported"
	NoticesFailed      = "error"
)

// Where a message came from.
const (
	InboundMail   = "email"
	InboundNotice = "notification"
)

// InboxSettings says what of a computer goes to the Bot.
type InboxSettings struct {
	Notices    bool     `json:"notices"`               // the notifications of this Mac
	MutedApps  []string `json:"muted_apps,omitempty"`  // app IDs
	MutedChats []string `json:"muted_chats,omitempty"` // "app ID:chat name", lower case
	IgnoreFrom []string `json:"ignore_from,omitempty"` // chats or people, or a part of their name
	OnlyFrom   []string `json:"only_from,omitempty"`   // when it has any, nobody else
	MailOff    bool     `json:"mail_off,omitempty"`
	// JustTell keeps the Bot from starting work on a message by itself.
	JustTell bool `json:"just_tell,omitempty"`
}

// NoticeChat is a chat an app showed notifications of.
type NoticeChat struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// NoticeApp is an app that showed notifications.
type NoticeApp struct {
	ID     string       `json:"id"`
	Name   string       `json:"name"`
	Count  int          `json:"count"`
	LastMs int64        `json:"last_ms,omitempty"`
	Chats  []NoticeChat `json:"chats,omitempty"`
}

// MailAccount is a mailbox the Bot reads, without its password.
type MailAccount struct {
	ID       string `json:"id"`
	Address  string `json:"address"`
	IMAPHost string `json:"imap_host"`
	IMAPPort int    `json:"imap_port"`
	SMTPHost string `json:"smtp_host"`
	SMTPPort int    `json:"smtp_port"`
	User     string `json:"user,omitempty"` // when it is not the address
	State    string `json:"state,omitempty"`
	Problem  string `json:"problem,omitempty"`
}

// How the connection to a mailbox stands.
const (
	MailConnecting = "connecting"
	MailConnected  = "connected"
	MailFailed     = "error"
)

// MailRemoveInput forgets a mailbox.
type MailRemoveInput struct {
	ID string `json:"id"`
}

// InboxCheckInput looks for notifications now, and opens the page of the
// system's settings with Full Disk Access first when asked to.
type InboxCheckInput struct {
	OpenSettings bool `json:"open_settings,omitempty"`
}

// MailAccountInput adds a mailbox or, with an ID, changes it. What is left out
// is found from the address, or stays.
type MailAccountInput struct {
	MailAccount
	Password string `json:"password,omitempty"`
}

// BotInbox is the agent.bots.inbox.get result.
type BotInbox struct {
	InboxSettings
	Status string        `json:"notices_status"`
	Apps   []NoticeApp   `json:"apps,omitempty"`
	Mail   []MailAccount `json:"mail,omitempty"`
}

// InboxSetInput changes the fields it names.
type InboxSetInput struct {
	Notices    *bool     `json:"notices,omitempty"`
	MutedApps  *[]string `json:"muted_apps,omitempty"`
	MutedChats *[]string `json:"muted_chats,omitempty"`
	IgnoreFrom *[]string `json:"ignore_from,omitempty"`
	OnlyFrom   *[]string `json:"only_from,omitempty"`
	MailOff    *bool     `json:"mail_off,omitempty"`
	JustTell   *bool     `json:"just_tell,omitempty"`
}

// PeerNoteInbound brings a message to the computer of the primary Bot.
const PeerNoteInbound = "bot_inbound"

// Inbound is a message for the user from outside.
type Inbound struct {
	Source  string `json:"source"`
	From    string `json:"from,omitempty"`
	Subject string `json:"subject,omitempty"`
	Text    string `json:"text,omitempty"`
	// Thread is the conversation it belongs to; without one, the sender and
	// the subject say.
	Thread string `json:"thread,omitempty"`
	// Self is the user's own address there.
	Self     string `json:"self,omitempty"`
	JustTell bool   `json:"just_tell,omitempty"`
}
