//go:build !ios && !android

package agentsvc

import (
	"path"
	"strconv"
	"strings"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botaction"
	"kong/locales"
)

// The words on a Bot's approval card, and on the line it leaves in the chat.

// maxCardNameRunes keeps a line short enough that how the card ended still fits.
const maxCardNameRunes = 48

// botMessages speaks the language of the bot a session belongs to.
func (s *Service) botMessages(sessionID string) locales.Messages {
	lang := ""
	if sess, _, ok := s.store.FindSession(sessionID); ok {
		if b, ok := s.Bot(sess.BotID); ok {
			lang = b.Language
		} else if sess.BotHost != "" {
			s.bots.mu.Lock()
			lang = s.bots.meta.Guests[sess.BotID].Language
			s.bots.mu.Unlock()
		}
	}
	return locales.In(lang)
}

// botCardTitle asks what a card is about in one line. It is empty for a request
// that brings its own words, as Kong's own tools do.
func botCardTitle(tx locales.Messages, req agentproto.PendingRequest) string {
	if fromKongTools(req) {
		return ""
	}
	switch req.Kind {
	case agentproto.PendingRequestCommandExecution:
		if req.NetworkHost != "" {
			return tx.BotsCardConnectTitle(req.NetworkHost)
		}
		return tx.BotsCardRunTitle()
	case agentproto.PendingRequestFileChange:
		n := len(req.Changes)
		if n == 0 || req.GrantRoot != "" {
			return tx.BotsCardAccessTitle()
		}
		deletes := true
		for _, f := range req.Changes {
			deletes = deletes && f.Kind == "delete"
		}
		switch {
		case n == 1 && deletes:
			return tx.BotsCardDeleteTitle(baseName(req.Changes[0].Path))
		case n == 1:
			return tx.BotsCardChangeTitle(baseName(req.Changes[0].Path))
		case deletes:
			return tx.BotsCardDeleteManyTitle(n)
		}
		return tx.BotsCardChangeManyTitle(n)
	case agentproto.PendingRequestPermissions:
		return tx.BotsCardAccessTitle()
	}
	server := cardServer(req)
	switch tool := strings.TrimSpace(req.ToolName); {
	case tool != "" && server != "":
		return tx.BotsCardServerToolTitle(agentproto.PlainName(tool), server)
	case tool != "":
		return tx.BotsCardToolTitle(agentproto.PlainName(tool))
	case server != "":
		return tx.BotsCardAppTitle(server)
	}
	return ""
}

// botCardName names what a card was about, for the line it leaves. It is empty
// when only the card's own title can say it.
func botCardName(a botaction.Action, req agentproto.PendingRequest) string {
	short := func(text string) string {
		return agentproto.TruncateRunes(firstLine(text), maxCardNameRunes)
	}
	switch {
	case fromKongTools(req):
		return short(cardDetail(a, req))
	case a.Command != "":
		return short(a.Command)
	case len(a.Files) > 0:
		name := short(baseName(a.Files[0].Path))
		if more := len(a.Files) - 1; more > 0 {
			name += " +" + strconv.Itoa(more)
		}
		return name
	case req.NetworkHost != "":
		return short(req.NetworkHost)
	case a.Kind == botaction.KindTool && req.ToolName != "":
		name := agentproto.PlainName(req.ToolName)
		if server := cardServer(req); server != "" {
			name = server + " · " + name
		}
		return short(name)
	}
	return ""
}

// cardServer is the name of the app a tool belongs to, when it says something.
func cardServer(req agentproto.PendingRequest) string {
	server := strings.TrimSpace(req.ServerName)
	// Codex keeps every connector behind one server of its own.
	if server == "codex_apps" || server == strings.TrimSpace(req.ToolName) {
		return ""
	}
	return server
}

// baseName is the last part of a path of this computer or a Windows one.
func baseName(file string) string {
	return path.Base(strings.ReplaceAll(file, `\`, "/"))
}
