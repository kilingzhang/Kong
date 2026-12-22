package agentproto

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// HandledByKong marks an approval Kong answered for a Bot, where
// HandlerAttribution says who did.
const HandledByKong = "kong"

// How an approval card of a Bot, or a question it asked, ended.
const (
	BotCardAllowed = "allowed"
	BotCardSaved   = "saved" // allowed, and the computer is open to Bots from now on
	BotCardDenied  = "denied"
	BotCardExpired = "expired" // nobody answered, so the bot did not do it
	BotCardClosed  = "closed"  // the work that wanted it will not go on
	// BotCardAnswered is a question the user answered in the chat for work
	// the bot does elsewhere.
	BotCardAnswered = "answered"
)

// RequestCard is what a Bot's approval card says.
type RequestCard struct {
	Title string `json:"title,omitempty"` // what the bot wants to do, in the user's language
	Why   string `json:"why,omitempty"`   // why it asks
	// Computer is set on a card that asks whether bots may use a computer.
	Computer *CardComputer `json:"computer,omitempty"`
}

// BotCardRecord is how one card ended, as the chat keeps it.
type BotCardRecord struct {
	Outcome string `json:"outcome"` // BotCardAllowed and its siblings
	Title   string `json:"title,omitempty"`
	Detail  string `json:"detail,omitempty"` // the command, the files, or the operation
	Why     string `json:"why,omitempty"`
	// Computer is the one the user opened to bots, or closed, with the answer.
	Computer *CardComputer `json:"computer,omitempty"`
}

// CloneRequestCard returns a deep copy of r or nil.
func CloneRequestCard(r *RequestCard) *RequestCard {
	if r == nil {
		return nil
	}
	cp := *r
	if r.Computer != nil {
		computer := *r.Computer
		cp.Computer = &computer
	}
	return &cp
}

// PlainName writes the name of a tool or of an input as words: "send_email"
// and "sendEmail" are "Send email".
func PlainName(name string) string {
	var words []rune
	for _, r := range name {
		switch last := len(words) - 1; {
		case r == '_' || r == '-':
			r = ' '
		case last >= 0 && unicode.IsUpper(r) && unicode.IsLower(words[last]):
			words, r = append(words, ' '), unicode.ToLower(r)
		}
		words = append(words, r)
	}
	plain := strings.Join(strings.Fields(string(words)), " ")
	if plain == "" {
		return name
	}
	first, size := utf8.DecodeRuneInString(plain)
	return string(unicode.ToUpper(first)) + plain[size:]
}
