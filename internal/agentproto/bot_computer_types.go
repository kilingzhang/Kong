package agentproto

import "slices"

// How bots may use a computer. Every computer keeps its own setting, and
// the computer a bot lives on looks it up before the bot works there.
const (
	BotsFree  = "free"  // a bot computer: they work there by themselves, and Auto Review applies
	BotsAsk   = "ask"   // they ask each time
	BotsNever = "never" // they do not work there
)

// ValidBotsAccess reports whether access is one of the three.
func ValidBotsAccess(access string) bool {
	return slices.Contains([]string{BotsFree, BotsAsk, BotsNever}, access)
}

// BotComputerAccess is how bots may use this computer.
type BotComputerAccess struct {
	Access string `json:"access"`
	// Home says bots live on this computer. It is a bot computer until the
	// user says otherwise; any other computer asks.
	Home bool `json:"home,omitempty"`
}

// BotComputerAccessInput changes the setting, or only asks for it when empty.
type BotComputerAccessInput struct {
	Access string `json:"access,omitempty"`
}

// BotComputer is what a computer keeps for bots.
type BotComputer struct {
	BotComputerAccess
	Browser        string `json:"browser,omitempty"`        // its name, empty when there is none yet
	BrowserShared  bool   `json:"browser_shared,omitempty"` // the user's own, with their sign-ins
	Running        bool   `json:"running,omitempty"`
	BrowserBytes   int64  `json:"browser_bytes,omitempty"` // sign-ins and history
	Folder         string `json:"folder,omitempty"`        // the folder all bots share
	FolderBytes    int64  `json:"folder_bytes,omitempty"`
	InstallDone    int64  `json:"install_done,omitempty"`
	InstallTotal   int64  `json:"install_total,omitempty"` // set while the browser is downloaded
	InstallProblem string `json:"install_problem,omitempty"`
}

// BotComputerResetInput clears what a computer keeps for bots.
type BotComputerResetInput struct {
	Browser bool `json:"browser,omitempty"`
	Folder  bool `json:"folder,omitempty"`
}

// ReviewComputer is the computer a card asks about, when bots may use it
// only after the user said so.
type ReviewComputer struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Here bool   `json:"here,omitempty"` // the computer the bot lives on
}
