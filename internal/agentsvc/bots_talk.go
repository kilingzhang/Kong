//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botpersona"
	"kong/internal/citation"
)

// How a bot talks: it runs on its character instead of an engine's coding
// instructions, answers on the side while it works, and keeps its promises.
// Modeled on Alma (docs/specs/bot-companion.md).

const (
	// What a side reply is given of the conversation: Alma's numbers.
	maxBotTalkLines    = 8
	maxBotTalkRunes    = 400
	maxBotTalkSoul     = 4_000
	botSmallTalkLimit  = 25 * time.Second
	botSmallTalkEffort = "low"
)

// botTalk is the end of a conversation, for the small questions beside it.
type botTalk struct {
	lines []string
	wrote int // how often the user wrote
	rows  int // how many messages there were
	// What the user wrote last that the bot itself deals with, and before it.
	asked, askedBefore string
	// What the bot said last, "" once the user has written after it.
	said    string
	saidAt  time.Time
	byVoice bool   // what the user wrote last was a voice message
	aloud   string // what the bot has said with bot_voice in this turn
}

// BotCharacter is what a bot's own session runs on in place of the engine's
// instructions, "" for any other session.
func (s *Service) BotCharacter(sess agentproto.Session) string {
	if s == nil || s.bots == nil || sess.BotID == "" || !sess.IsBotChat() {
		return ""
	}
	b, ok := s.Bot(sess.BotID)
	if !ok {
		return ""
	}
	return botpersona.Character(b.Name)
}

// botCharacterApart is the character for a turn on an engine that keeps its
// own instructions, "" where the character is the system prompt.
func (s *Service) botCharacterApart(sess agentproto.Session) string {
	if drv, ok := s.DriverForProfile(sess.EffectiveUserSelection()); ok && CapabilitiesForDriver(drv).SupportsBaseInstructions {
		return ""
	}
	return s.BotCharacter(sess)
}

// noteBotTalk keeps what was said last in a bot's chat.
func (s *Service) noteBotTalk(chatID, who, text string) {
	line := botTalkLine(who, text)
	text = strings.Join(strings.Fields(citation.PromptDisplayText(text)), " ")
	if text == "" {
		return
	}
	m := s.bots
	m.mu.Lock()
	fresh := m.talks[chatID] == nil
	m.mu.Unlock()
	var kept []string
	if fresh {
		kept = s.talkKept(chatID)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.talks[chatID]
	if t == nil {
		t = &botTalk{lines: kept}
		m.talks[chatID] = t
	}
	s.keepForMemoryLocked(chatID, who, text)
	t.said, t.saidAt = text, s.currentTime()
	if who == botTalkUser {
		t.wrote++
		t.askedBefore, t.asked = t.asked, text
		t.said = ""
	}
	t.rows++
	t.lines = append(t.lines, line)
	t.lines = t.lines[max(0, len(t.lines)-maxBotTalkLines):]
}

// botTalkLine is a message as the small questions read it.
func botTalkLine(who, text string) string {
	return who + ": " + agentproto.TruncateRunes(strings.Join(strings.Fields(citation.PromptDisplayText(text)), " "), maxBotTalkRunes)
}

func (s *Service) botTalkOf(chatID string) (lines []string, wrote int) {
	s.bots.mu.Lock()
	defer s.bots.mu.Unlock()
	if t := s.bots.talks[chatID]; t != nil {
		return slices.Clone(t.lines), t.wrote
	}
	return nil, 0
}

// repeatsItself reports that a bot is about to say again what it just said.
func (s *Service) repeatsItself(chatID, text string) bool {
	s.bots.mu.Lock()
	defer s.bots.mu.Unlock()
	t := s.bots.talks[chatID]
	return t != nil && t.said != "" && s.currentTime().Sub(t.saidAt) <= agentproto.BotRepeatWindow && agentproto.RepeatsReply(t.said, text)
}

// HandleBotReact runs a bot_react tool call. The chat reads the emoji from the
// call and puts it on the message above it.
func (s *Service) HandleBotReact(sessionID string, args json.RawMessage) (json.RawMessage, error) {
	if _, err := s.botOfChat(sessionID, agentproto.CtrlMCPToolBotReact); err != nil {
		return nil, err
	}
	var in struct {
		Emoji string `json:"emoji"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return nil, &agentproto.BotInvalidError{Field: "emoji", Reason: err.Error()}
	}
	in.Emoji = strings.TrimSpace(in.Emoji)
	if !agentproto.IsReactionEmoji(in.Emoji) {
		return nil, &agentproto.BotInvalidError{Field: "emoji", Reason: "give one emoji and nothing else"}
	}
	return json.Marshal(in)
}

// ReactToMessage puts an emoji of the user on a message of a bot's chat, on all
// their devices, or takes it back.
func (s *Service) ReactToMessage(in agentproto.BotReactInput) error {
	b, ok := s.Bot(strings.TrimSpace(in.ID))
	if !ok {
		return agentproto.ErrBotNotFound
	}
	m := s.bots
	m.mu.Lock()
	next, err := agentproto.ApplyReaction(m.meta.Reactions[b.ID], in)
	if err == nil {
		if m.meta.Reactions == nil {
			m.meta.Reactions = map[string][]agentproto.BotReaction{}
		}
		m.meta.Reactions[b.ID] = next
		s.saveBotsNoteLocked("reaction")
	}
	m.mu.Unlock()
	if err != nil {
		return &agentproto.BotInvalidError{Field: "reaction", Reason: err.Error()}
	}
	s.notifyBotsChanged()
	return nil
}

// botTextGenerator is the engine that answers a bot's small questions: the
// one its chat runs on, so nothing goes to a service the bot does not use.
func (s *Service) botTextGenerator(sess agentproto.Session) (TextGeneratorProvider, bool) {
	drv, ok := s.DriverForProfile(sess.EffectiveUserSelection())
	if !ok {
		return nil, false
	}
	gen, ok := drv.(TextGeneratorProvider)
	return gen, ok
}

// askSmall asks a bot's engine one short question beside its conversation.
func (s *Service) askSmall(sess agentproto.Session, prompt string) (string, error) {
	return s.askBot(sess, prompt, botSmallTalkEffort, botSmallTalkLimit)
}

// askBot asks a bot's engine one question beside its conversation.
func (s *Service) askBot(sess agentproto.Session, prompt, effort string, limit time.Duration) (string, error) {
	return s.askBotFor(sess, agentproto.ProviderTextGenRequest{Prompt: prompt, Effort: effort}, limit)
}

// askBotWeb asks it a question it has to look things up for.
func (s *Service) askBotWeb(sess agentproto.Session, prompt, effort string, limit time.Duration) (string, error) {
	return s.askBotFor(sess, agentproto.ProviderTextGenRequest{Prompt: prompt, Effort: effort, WebSearch: true}, limit)
}

func (s *Service) askBotFor(sess agentproto.Session, req agentproto.ProviderTextGenRequest, limit time.Duration) (string, error) {
	gen, ok := s.botTextGenerator(sess)
	if !ok {
		return "", errors.New("the bot's engine answers no single questions")
	}
	ctx, cancel := context.WithTimeout(s.bots.ctx, limit)
	defer cancel()
	// The bot's own model answers: it is the one known to work for this bot,
	// while the default of an engine may be slow or missing behind a gateway.
	own := sess.EffectiveUserSelection()
	req.Kind, req.Cwd, req.InstanceID, req.Model = "talk", os.TempDir(), own.ProviderInstanceID, own.Model
	res, err := gen.GenerateText(ctx, req)
	s.addBotUsage(sess.BotID, agentproto.BotUsageClerk, "", res.Use)
	return strings.TrimSpace(res.Text), err
}

// keepBotPromise looks at the reply a turn ended with. When it promises work
// nobody started, a hidden turn does it.
func (s *Service) keepBotPromise(b agentproto.Bot, sess agentproto.Session, outcome TurnOutcome, said string) {
	if outcome.Status != "completed" || said == "" || handedOff(outcome.TurnItems) {
		return
	}
	if _, ok := s.botTextGenerator(sess); !ok || !s.startBotTalk() {
		return
	}
	_, wrote := s.botTalkOf(sess.ID)
	go func() {
		defer s.bots.wg.Done()
		answer, err := s.askSmall(sess, botpersona.CommitmentPrompt(said))
		if err != nil {
			s.diagEvent("agent", "bots.promise_check_failed", map[string]any{"bot_id": b.ID, "error": err.Error()})
			return
		}
		// Whatever the user wrote meanwhile comes first.
		if _, now := s.botTalkOf(sess.ID); now != wrote || !botpersona.IsYes(answer) || s.hasActiveOrStartingTurn(sess.ID) {
			return
		}
		_ = s.wakeBot(b, wakeFollowUp, botpersona.Followup)
	}()
}

// handedOff reports a turn that gave work away, to a helper or a hive: the
// two ways a bot's chat has. A promise it ends with is about that work, and
// Kong brings the outcome back by itself.
func handedOff(items []agentproto.TurnItem) bool {
	return slices.ContainsFunc(items, func(it agentproto.TurnItem) bool {
		// An engine may put the server's name before the tool's.
		name := it.ToolName[strings.LastIndex(it.ToolName, "__")+1:]
		return it.Status != "failed" && slices.Contains(handOffTools, strings.TrimPrefix(name, "_"))
	})
}

var handOffTools = []string{agentproto.CtrlMCPToolBotWork, agentproto.CtrlMCPToolRoomOpen, agentproto.CtrlMCPToolRoomSay}

// startBotTalk counts a small question that Kong waits for when it closes.
func (s *Service) startBotTalk() bool {
	m := s.bots
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return false
	}
	m.wg.Add(1)
	return true
}

var errNoUsableAnswer = errors.New("no usable answer")

func errorText(err error) string {
	if err == nil {
		err = errNoUsableAnswer
	}
	return err.Error()
}
