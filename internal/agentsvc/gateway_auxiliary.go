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
	// titleContextBytes caps the conversation a title sample reads.
	titleContextBytes = 8000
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
	reply := firstNonEmptyTrimmed(outcome.AssistantItemText, outcome.AssistantText, agentproto.FinalAssistantReply(outcome.TurnItems))
	return openingAndLatest(sess, lastUser, auxReplyText(reply))
}

// openingAndLatest builds a conversation from the latest exchange, behind the
// start of the first message while the placeholder title still carries it.
func openingAndLatest(sess agentproto.Session, lastUser, reply string) []auxMessage {
	var conv []auxMessage
	first := ""
	if sess.TitleAuto {
		first = auxUserText(sess, sess.Title)
	}
	// A long first message is cut in the placeholder and ends in "…".
	if first != "" && !strings.HasPrefix(lastUser, strings.TrimSuffix(first, "…")) {
		conv = append(conv,
			auxMessage{Role: "USER", Text: first},
			auxMessage{Role: "ASSISTANT", Text: "(earlier reply omitted)"},
		)
	}
	return trimAuxConversation(appendExchange(conv, lastUser, reply))
}

// appendExchange adds one exchange to conv. A user message that conv already
// ends with, because the history holds the running turn, is not repeated.
func appendExchange(conv []auxMessage, user, reply string) []auxMessage {
	last, _ := lastAuxExchange(conv)
	if user != "" && user != last {
		conv = append(conv, auxMessage{Role: "USER", Text: user})
	}
	if reply != "" && (len(conv) == 0 || conv[len(conv)-1].Role == "USER" || user != last) {
		conv = append(conv, auxMessage{Role: "ASSISTANT", Text: reply})
	}
	return conv
}

// turnExchange is what one turn holds so far.
type turnExchange struct {
	user, reply string
}

// runningExchange returns what the user asked in the running turn, messages
// sent into it included, and what the agent has written so far. It reports
// false when no turn runs.
func (s *Service) runningExchange(sess agentproto.Session) (turnExchange, bool) {
	s.sched.schedMu.Lock()
	tr := s.sched.turnTrackBySess[sess.ID]
	if tr == nil {
		s.sched.schedMu.Unlock()
		return turnExchange{}, false
	}
	asked := []string{tr.prompt}
	for _, item := range tr.steeredUsers {
		asked = append(asked, item.Text)
	}
	reply := tr.assistantText.String()
	s.sched.schedMu.Unlock()
	for i := range asked {
		asked[i] = auxUserText(sess, asked[i])
	}
	return turnExchange{
		user:  strings.TrimSpace(strings.Join(asked, " ")),
		reply: auxReplyText(shown(s, sess.ID, reply)),
	}, true
}

// conversationSoFar lists the stored messages of sess, then the running turn.
func (s *Service) conversationSoFar(sess agentproto.Session, running turnExchange) []auxMessage {
	if conv := s.storedConversation(sess); len(conv) > 0 {
		return trimAuxConversation(appendExchange(conv, running.user, running.reply))
	}
	return openingAndLatest(sess, running.user, running.reply)
}

// lastTurnUserPrompt returns the latest prompt the user sent to sessionID.
func (s *Service) lastTurnUserPrompt(sessionID string) string {
	s.turnRT.runtimeMu.Lock()
	rec := s.turnRT.lastTurnPromptBySession[sessionID]
	s.turnRT.runtimeMu.Unlock()
	return rec.Text
}

// storedConversation lists the messages of the turns Kong stores itself. It is
// empty for an engine that keeps its own history.
func (s *Service) storedConversation(sess agentproto.Session) []auxMessage {
	ns, ok := s.localHistoryNamespaceForSession(sess)
	if !ok {
		return nil
	}
	return auxConversationFromTurns(sess, s.loadSharedLocalHistory(ns, sess.ID).Turns)
}

// backgroundConversation lists the messages a sample may read once a turn has
// settled. The settled turn is used when no stored user message exists.
func (s *Service) backgroundConversation(sess agentproto.Session, outcome TurnOutcome) []auxMessage {
	if conv := s.storedConversation(sess); len(conv) > 0 {
		return conv
	}
	return s.auxConversationFromSettledTurn(sess, outcome)
}

// wholeConversation collects the messages for a regeneration the user asked
// for: the stored turns or the provider's own history, then the running turn.
func (s *Service) wholeConversation(ctx context.Context, sess agentproto.Session, proj agentproto.Project) []auxMessage {
	conv := s.storedConversation(sess)
	if len(conv) == 0 {
		if snap, handled, err := s.loadPersistedHistory(ctx, sess, proj, HistoryLoadOptions{AllowSpawn: true}); err == nil && handled {
			conv = auxConversationFromTurns(sess, snap.Turns)
		}
	}
	if running, ok := s.runningExchange(sess); ok {
		conv = trimAuxConversation(appendExchange(conv, running.user, running.reply))
	}
	if len(conv) == 0 {
		return s.auxConversationFromSettledTurn(sess, TurnOutcome{})
	}
	return conv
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
	for total > titleContextBytes && start < latestStart {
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
