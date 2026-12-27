package agentproto

// BotPresenceInput is what an open Kong app tells every computer with bots
// about itself, so one of them can decide who hears about a bot's message.
// Apps send it when it changes and every BotPresenceEvery.
type BotPresenceInput struct {
	ClientID string `json:"client_id"` // of this launch of the app
	Platform string `json:"platform"`  // "darwin", "windows", "linux", "ios", or "android"
	// Seq grows with every report of a launch, since two can overtake each other.
	Seq uint64 `json:"seq,omitempty"`
	// Focused says Kong is in front: its window has the focus, or the phone shows it.
	Focused bool `json:"focused,omitempty"`
	// BotID is the bot whose chat the window in front shows, if it lives on this computer.
	BotID string `json:"bot_id,omitempty"`
	// InUse says someone is at this desktop and would see a notification there.
	InUse bool `json:"in_use,omitempty"`
	// IdleSeconds is how long ago the desktop last had keyboard or mouse input.
	IdleSeconds int64 `json:"idle_seconds,omitempty"`
	// Language is the language tag this app shows. The bots write in that of
	// the app in front.
	Language string `json:"language,omitempty"`
	// Device is this device's name, and Apps where its own apps stand.
	Device string     `json:"device,omitempty"`
	Apps   DeviceApps `json:"apps,omitzero"`
	// Here says somebody is at this device: it is unlocked and had input
	// lately. Unlike InUse it does not depend on notifications being allowed.
	Here bool `json:"here,omitempty"`
	// Front is what Kong shows in front here.
	Front UserFront `json:"front,omitzero"`
	// Pace is how steadily the user types and clicks, one of the UserPace values.
	Pace int `json:"pace,omitempty"`
	// Outside is the app in front outside Kong, where screen memory is on.
	Outside UserOutside `json:"outside,omitzero"`
	// SameComputer says the app runs on the computer it reports to, whose
	// screen memory then knows what is in front outside Kong.
	SameComputer bool `json:"same_computer,omitempty"`
	// Gone says the app is closing.
	Gone bool `json:"gone,omitempty"`
}

// IsPhone reports whether the app runs on a phone or tablet.
func (p BotPresenceInput) IsPhone() bool { return p.Platform == "ios" || p.Platform == "android" }

const (
	// BotPresenceEverySeconds is how often an app repeats its presence.
	BotPresenceEverySeconds = 30
	// BotPresenceKeepSeconds is how long a computer trusts the last one.
	BotPresenceKeepSeconds = 75
)

// BotNotice is the agent_bot_notice payload: a bot has something for the
// user, or with Clear they have seen it. A bot has one notice at a time.
type BotNotice struct {
	BotID         string `json:"bot_id"`
	ChatSessionID string `json:"chat_session_id"`
	Title         string `json:"title,omitempty"` // the bot's name
	Text          string `json:"text,omitempty"`  // empty only when the bot waits for an approval that names nothing
	NeedsYou      bool   `json:"needs_you,omitempty"`
	AtMs          int64  `json:"at_ms,omitempty"`
	Clear         bool   `json:"clear,omitempty"`
	// ClientIDs are the apps that show it. The others ignore it.
	ClientIDs []string `json:"client_ids,omitempty"`
}
