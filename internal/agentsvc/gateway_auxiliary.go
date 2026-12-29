//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/aiprovider"
	"kong/internal/citation"
	"kong/internal/kongproto"
)

const (
	// gatewayAuxTimeout bounds one background completion, which nobody waits
	// for. A thinking model measured 34 seconds for one title before it was
	// asked not to think.
	gatewayAuxTimeout = 45 * time.Second
	// gatewayAuxMaxTokens leaves reasoning models room to answer. A thinking
	// model spends part of the budget before it writes the answer.
	gatewayAuxMaxTokens = 2048
	// gatewayMessageMaxRunes caps each conversation message a sample reads.
	gatewayMessageMaxRunes = 1200
	// gatewayTitleContextBytes caps the conversation a title sample reads.
	gatewayTitleContextBytes = 4000
	// gatewayReplyMaxRunes caps the assistant reply a suggestion sample reads.
	gatewayReplyMaxRunes = 1500
	// promptSuggestionMaxRunes caps a predicted prompt.
	promptSuggestionMaxRunes = 200
)

var errNoGatewayAuxSource = errors.New("no AI provider is configured for background generation")

// gatewayAuxSource is an AI provider gateway that generates background text.
type gatewayAuxSource struct {
	chat aiprovider.ChatCompleter
	// model is the provider's background model, or its default model when
	// none is named.
	model string
	// dedicated reports that the provider names a background model, which
	// makes the gateway preferred over every engine's own generator.
	dedicated bool
}

// gatewayAuxSource resolves the default AI provider for background text
// generation such as session titles and prompt suggestions.
func (s *Service) gatewayAuxSource() (gatewayAuxSource, bool) {
	if s == nil || s.aiProviders == nil {
		return gatewayAuxSource{}, false
	}
	chat, cfg, err := s.aiProviders.Chat(kongproto.TranslationProviderDefault)
	if err != nil || chat == nil {
		return gatewayAuxSource{}, false
	}
	model := strings.TrimSpace(cfg.BackgroundModel)
	dedicated := model != ""
	if !dedicated {
		model = strings.TrimSpace(cfg.DefaultModel)
	}
	if model == "" {
		return gatewayAuxSource{}, false
	}
	return gatewayAuxSource{chat: chat, model: model, dedicated: dedicated}, true
}

// complete runs one background completion and returns the model's trimmed text.
func (g gatewayAuxSource) complete(ctx context.Context, prompt string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, gatewayAuxTimeout)
	defer cancel()
	return g.ask(ctx, prompt, gatewayAuxMaxTokens, false)
}

// ask is complete for a longer answer, which the user waits for. A model that
// thinks before it answers does so only when think is set: it takes a minute
// where it else takes seconds, and four times the room.
func (g gatewayAuxSource) ask(ctx context.Context, prompt string, maxTokens int, think bool) (string, error) {
	if g.chat == nil {
		return "", errNoGatewayAuxSource
	}
	if think {
		maxTokens *= 4
	}
	res, err := g.chat.Complete(ctx, aiprovider.ChatRequest{
		Quick:     !think,
		Model:     g.model,
		MaxTokens: maxTokens,
		Messages:  []aiprovider.ChatMessage{{Role: "user", Content: prompt}},
	})
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(res.Text), nil
}

// gatewaySessionTitle titles a session on the gateway with the same
// instructions the native title samples use.
func gatewaySessionTitle(ctx context.Context, instructions string, conv []auxMessage, gw gatewayAuxSource) (string, error) {
	if len(conv) == 0 {
		return "", errors.New("session has no completed turns to title yet")
	}
	var prompt strings.Builder
	prompt.WriteString(instructions)
	prompt.WriteString("\n\nConversation:\n")
	for _, message := range conv {
		prompt.WriteString(message.Role)
		prompt.WriteString(": ")
		prompt.WriteString(message.Text)
		prompt.WriteString("\n")
	}
	text, err := gw.complete(ctx, prompt.String())
	if err != nil {
		return "", err
	}
	title := SanitizeGeneratedSessionTitle(text)
	if title == "" {
		return "", errors.New("empty generated title")
	}
	return title, nil
}

// gatewayPromptSuggestion predicts the user's next message on the gateway. An
// empty result means the model saw no clear next step.
func gatewayPromptSuggestion(ctx context.Context, conv []auxMessage, gw gatewayAuxSource) (string, error) {
	lastUser, lastReply := lastAuxExchange(conv)
	if lastUser == "" {
		return "", errors.New("session has no user message to predict from")
	}
	var prompt strings.Builder
	prompt.WriteString(PromptSuggestionPrompt)
	prompt.WriteString("\n\nLatest user message:\n")
	prompt.WriteString(lastUser)
	prompt.WriteString("\n\nLatest assistant reply:\n")
	if lastReply == "" {
		lastReply = "(none)"
	}
	prompt.WriteString(truncateRunes(lastReply, gatewayReplyMaxRunes))
	text, err := gw.complete(ctx, prompt.String())
	if err != nil {
		return "", err
	}
	return sanitizePromptSuggestion(text), nil
}

// sanitizePromptSuggestion keeps a predicted prompt to one unquoted line of
// display text.
func sanitizePromptSuggestion(raw string) string {
	line := ""
	for _, candidate := range strings.Split(raw, "\n") {
		if candidate = strings.TrimSpace(candidate); candidate != "" {
			line = candidate
			break
		}
	}
	line = strings.TrimSpace(strings.Trim(line, "\"'“”‘’"))
	line = strings.Join(strings.Fields(citation.PromptDisplayText(line)), " ")
	return truncateRunes(line, promptSuggestionMaxRunes)
}

// auxMessage is one conversation message offered to a background sample.
type auxMessage struct {
	Role string // "USER" or "ASSISTANT"
	Text string
}

// lastAuxExchange returns the latest user message and the latest assistant
// reply of conv.
func lastAuxExchange(conv []auxMessage) (user, reply string) {
	for i := len(conv) - 1; i >= 0 && (user == "" || reply == ""); i-- {
		switch conv[i].Role {
		case "USER":
			if user == "" {
				user = conv[i].Text
			}
		case "ASSISTANT":
			if reply == "" {
				reply = conv[i].Text
			}
		}
	}
	return user, reply
}

// auxUserText reduces a stored user message to what the user wrote. Injected
// conversation context and wire references are removed and whitespace is
// collapsed; a scheduler-only message becomes empty.
func auxUserText(sess agentproto.Session, raw string) string {
	return strings.Join(strings.Fields(citation.PromptDisplayText(agentproto.StripConversationContext(raw, sess))), " ")
}

// auxReplyText reduces a stored assistant reply to display text.
func auxReplyText(raw string) string {
	return strings.Join(strings.Fields(citation.PromptDisplayText(raw)), " ")
}

// auxConversationFromTurns lists the user messages and final replies of stored
// turns, oldest first.
func auxConversationFromTurns(sess agentproto.Session, turns []agentproto.HydrateTurn) []auxMessage {
	var conv []auxMessage
	for _, turn := range turns {
		for _, item := range turn.Items {
			if item.Kind != "user" {
				continue
			}
			if text := auxUserText(sess, item.Text); text != "" {
				conv = append(conv, auxMessage{Role: "USER", Text: text})
			}
		}
		if text := auxReplyText(agentproto.FinalAssistantReply(turn.Items)); text != "" {
			conv = append(conv, auxMessage{Role: "ASSISTANT", Text: text})
		}
	}
	return trimAuxConversation(conv)
}

// auxConversationFromSettledTurn builds the conversation for an engine whose
// history is not stored locally, such as Codex. While the title is still the
// first-prompt placeholder it carries the start of the user's first message,
// and the settled turn supplies the latest exchange.
func (s *Service) auxConversationFromSettledTurn(sess agentproto.Session, outcome TurnOutcome) []auxMessage {
	lastUser := s.lastTurnUserPrompt(sess.ID)
	if lastUser == "" {
		for _, item := range outcome.TurnItems {
			if item.Kind != "user" {
				continue
			}
			if lastUser = auxUserText(sess, item.Text); lastUser != "" {
				break
			}
		}
	}
	var conv []auxMessage
	first := ""
	if sess.TitleAuto {
		first = auxUserText(sess, sess.Title)
	}
	if first != "" && !strings.HasPrefix(lastUser, first) {
		conv = append(conv,
			auxMessage{Role: "USER", Text: first},
			auxMessage{Role: "ASSISTANT", Text: "(earlier reply omitted)"},
		)
	}
	if lastUser != "" {
		conv = append(conv, auxMessage{Role: "USER", Text: lastUser})
	}
	reply := firstNonEmptyTrimmed(outcome.AssistantItemText, outcome.AssistantText, agentproto.FinalAssistantReply(outcome.TurnItems))
	if text := auxReplyText(reply); text != "" {
		conv = append(conv, auxMessage{Role: "ASSISTANT", Text: text})
	}
	return trimAuxConversation(conv)
}

// lastTurnUserPrompt returns the latest prompt the user sent to sessionID.
func (s *Service) lastTurnUserPrompt(sessionID string) string {
	s.turnRT.runtimeMu.Lock()
	rec := s.turnRT.lastTurnPromptBySession[sessionID]
	s.turnRT.runtimeMu.Unlock()
	return rec.Text
}

// backgroundConversation lists the messages a background sample may read.
// Engines with a local history supply their stored turns. The settled turn is
// used when no stored user message exists.
func (s *Service) backgroundConversation(sess agentproto.Session, outcome TurnOutcome) []auxMessage {
	if ns, ok := s.localHistoryNamespaceForSession(sess); ok {
		if conv := auxConversationFromTurns(sess, s.loadSharedLocalHistory(ns, sess.ID).Turns); len(conv) > 0 {
			return conv
		}
	}
	return s.auxConversationFromSettledTurn(sess, outcome)
}

// manualTitleConversation collects the conversation for a regeneration the user
// asked for. After a restart the messages may only exist in the provider's
// history, so that history is read when nothing else is available.
func (s *Service) manualTitleConversation(ctx context.Context, sess agentproto.Session, proj agentproto.Project) []auxMessage {
	if conv := s.backgroundConversation(sess, TurnOutcome{}); len(conv) > 0 {
		return conv
	}
	snap, handled, err := s.loadPersistedHistory(ctx, sess, proj, HistoryLoadOptions{})
	if err != nil || !handled {
		return nil
	}
	return auxConversationFromTurns(sess, snap.Turns)
}

// trimAuxConversation bounds what a sample reads: every message is capped, and
// the oldest middle messages are dropped first. The message that started the
// session and the latest exchange, from the last user message on, are always
// kept, so a suggestion never reads an earlier question as the latest one.
func trimAuxConversation(conv []auxMessage) []auxMessage {
	for i := range conv {
		conv[i].Text = truncateRunes(conv[i].Text, gatewayMessageMaxRunes)
	}
	total := 0
	for _, message := range conv {
		total += len(message.Text)
	}
	latestStart := len(conv) - 1
	for i := len(conv) - 1; i >= 0; i-- {
		if conv[i].Role == "USER" {
			latestStart = i
			break
		}
	}
	start := 1
	for total > gatewayTitleContextBytes && start < latestStart {
		total -= len(conv[start].Text)
		start++
	}
	if start == 1 {
		return conv
	}
	kept := make([]auxMessage, 0, len(conv)-start+1)
	kept = append(kept, conv[0])
	return append(kept, conv[start:]...)
}
