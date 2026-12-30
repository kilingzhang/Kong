package agentproto

import "strings"

// WantsPlaceholderTitle reports whether the next message names the chat: it has
// no title yet, or the one it has belongs to messages a rewind removed.
func (s Session) WantsPlaceholderTitle() bool {
	return s.TitleOutdated || strings.TrimSpace(s.Title) == ""
}

// SetPlaceholderTitle names a chat that wants it after its first message, until
// a real title is written.
func (s *Session) SetPlaceholderTitle(title string) {
	if title != "" && s.WantsPlaceholderTitle() {
		s.Title, s.TitleAuto, s.TitleWritten, s.TitleOutdated = title, true, false, false
	}
}

// SetTitle gives the chat a title to keep. written says that it was made from
// the conversation, not chosen by the user or an agent.
func (s *Session) SetTitle(title string, written bool) {
	s.Title, s.TitleWritten = title, written
	s.TitleAuto, s.TitlePending, s.TitleOutdated = false, false, false
}

// SetUpstreamTitle takes the name the agent's own app reports. A written title
// comes back this way too and stays a written one.
func (s *Session) SetUpstreamTitle(title string) {
	s.SetTitle(title, s.TitleWritten && s.Title == title)
}
