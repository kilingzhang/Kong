package kit

// BotDoes is what a bot does in its chat right now.
type BotDoes uint8

const (
	BotIdle BotDoes = iota
	BotThinks
	BotLooks
	BotWorks
	// BotWrites is a bot whose answer is on its way.
	BotWrites
)

// BotNow is what goes on in a bot's chat, for its face and the lists. It is
// empty for a chat this app has not loaded.
type BotNow struct {
	Does BotDoes
	// Step is what it is at, in a few words.
	Step string
	// Typing says that the user is writing to it.
	Typing bool
	// Heard is the last thing the user said, Said what the bot said since.
	Heard, Said BotWords
	// Failed says that its last turn broke off.
	Failed bool
}

// BotWords is something said in a bot's chat.
type BotWords struct{ ID, Text string }
