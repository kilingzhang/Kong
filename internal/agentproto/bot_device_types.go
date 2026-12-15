package agentproto

import "encoding/json"

// The apps of the user's own devices that bots can use through an open Kong
// app there: the first three on a Mac, the others on a phone or tablet. No app
// is on both, so the user allows each only once.
const (
	DeviceCalendar  = "calendar"
	DeviceContacts  = "contacts"
	DeviceReminders = "reminders"
	DeviceHealth    = "health"
	DeviceLocation  = "location"
	DeviceAlarms    = "alarms"
	DeviceHome      = "home"
)

// Where an app stands with the device's permission for it.
const (
	DeviceAllowed = "allowed"
	DeviceAsk     = "ask"
	DeviceDenied  = "denied"
)

// DeviceAppNames lists the apps in the order the user sees them.
var DeviceAppNames = []string{DeviceCalendar, DeviceContacts, DeviceReminders, DeviceHealth, DeviceLocation, DeviceAlarms, DeviceHome}

// DeviceApps says where each app of a device stands. One the device does not
// have is empty.
type DeviceApps struct {
	Calendar  string `json:"calendar,omitempty"`
	Contacts  string `json:"contacts,omitempty"`
	Reminders string `json:"reminders,omitempty"`
	Health    string `json:"health,omitempty"`
	Location  string `json:"location,omitempty"`
	Alarms    string `json:"alarms,omitempty"`
	Home      string `json:"home,omitempty"`
}

func (a *DeviceApps) field(app string) *string {
	switch app {
	case DeviceCalendar:
		return &a.Calendar
	case DeviceContacts:
		return &a.Contacts
	case DeviceReminders:
		return &a.Reminders
	case DeviceHealth:
		return &a.Health
	case DeviceLocation:
		return &a.Location
	case DeviceAlarms:
		return &a.Alarms
	case DeviceHome:
		return &a.Home
	}
	return nil
}

// Access returns where an app stands, "" when the device does not have it.
func (a DeviceApps) Access(app string) string {
	if f := a.field(app); f != nil {
		return *f
	}
	return ""
}

// DeviceActionLooks reports an action of personal_apps that changes nothing.
func DeviceActionLooks(action string) bool {
	switch action {
	case "list", "lists", "calendars", "find", "where", "numbers", "latest", "sleep", "workouts":
		return true
	}
	return false
}

// DeviceAppsOf reads what the device says about its apps.
func DeviceAppsOf(access map[string]string) DeviceApps {
	var a DeviceApps
	for app, v := range access {
		if f := a.field(app); f != nil {
			*f = v
		}
	}
	return a
}

// BotDeviceCall is the agent_bot_device_call payload: a bot uses an app of
// the device whose Kong app has this client ID. The others ignore it.
type BotDeviceCall struct {
	ID       string          `json:"id"`
	ClientID string          `json:"client_id"`
	App      string          `json:"app"`
	Action   string          `json:"action"`
	Args     json.RawMessage `json:"args,omitempty"`
}

// BotDeviceAnswerInput is what came of a BotDeviceCall.
type BotDeviceAnswerInput struct {
	ID      string          `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Problem string          `json:"problem,omitempty"` // in English, for the bot
}

// BotDeviceAsk is the card that asks the user to let Kong use an app of one
// of their devices.
type BotDeviceAsk struct {
	ID          string `json:"id"`
	App         string `json:"app"`
	ClientID    string `json:"client_id"`
	Device      string `json:"device"` // its name
	Platform    string `json:"platform"`
	Allowed     bool   `json:"allowed,omitempty"`
	CreatedAtMs int64  `json:"created_at_ms,omitempty"`
}
