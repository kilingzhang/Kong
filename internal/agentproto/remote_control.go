package agentproto

// What the user said when a chat first wanted to use remote control
// (docs/specs/remote-desktop-and-permissions.md 2.7).
const (
	RemoteControlAllowed  = "allowed"
	RemoteControlDeclined = "declined"
)

// What the remote_control tool can do.
const (
	RemoteControlLook     = "look"
	RemoteControlClick    = "click"
	RemoteControlMove     = "move"
	RemoteControlDrag     = "drag"
	RemoteControlScroll   = "scroll"
	RemoteControlType     = "type"
	RemoteControlKey      = "key"
	RemoteControlPassword = "password"
	RemoteControlWait     = "wait"
)

// RemoteControlPictureLine begins the line of a remote_control result that says
// where its picture is saved. The chat shows the picture from there.
const RemoteControlPictureLine = "Picture saved at "
