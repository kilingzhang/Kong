//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"kong/internal/agentproto"
	"kong/internal/agentsvc/botvoice"
)

// The voice of a bot. The computer it lives on reads a message out into a
// recording, which joins the chat a moment after the text. Nothing leaves the
// computer for it (docs/specs/bot-companion.md 4.8).

const (
	botVoiceLimit    = time.Minute
	maxBotVoicesKept = 300   // the oldest go
	maxBotVoiceWords = 1_000 // characters of one bot_voice
)

var (
	botVoiceName = regexp.MustCompile(`^voice-\d{8}-\d{6}(-\d+)?\.(m4a|wav)$`)

	errNotAloud = errors.New("that cannot be said aloud: use plain words, no code, no list, no address, and not that long")
)

// noteBotHeard keeps whether the user's last message was a voice message.
func (s *Service) noteBotHeard(chatID string, voice bool) {
	s.bots.mu.Lock()
	defer s.bots.mu.Unlock()
	t := s.bots.talks[chatID]
	if t == nil {
		t = &botTalk{}
		s.bots.talks[chatID] = t
	}
	t.byVoice = voice
}

// takeBotAloud returns what a bot said with bot_voice in the turn that ended.
func (s *Service) takeBotAloud(chatID string) string {
	s.bots.mu.Lock()
	defer s.bots.mu.Unlock()
	t := s.bots.talks[chatID]
	if t == nil {
		return ""
	}
	said := t.aloud
	t.aloud = ""
	return said
}

// BotSpeaks reports whether a chat is that of a bot whose computer has a voice,
// which has the tool bot_voice.
func (s *Service) BotSpeaks(sess *agentproto.Session) bool {
	if s == nil || s.bots == nil || sess == nil || !sess.IsBotChat() || s.bots.record == nil {
		return false
	}
	_, ok := s.Bot(sess.BotID)
	return ok
}

// botVoiceParts is what a turn is told of the bot's voice.
func (s *Service) botVoiceParts(b agentproto.Bot) []string {
	if s.bots.record == nil {
		return nil
	}
	return []string{botvoice.HowTo(b.Speaks())}
}

// speakBotMessage reads a message of a turn out when the user wants that. The
// text is there already, so nothing waits for it, and nothing is said when it
// does not work out.
func (s *Service) speakBotMessage(b agentproto.Bot, sess agentproto.Session, turnID, text string) {
	m := s.bots
	if m.record == nil {
		return
	}
	m.mu.Lock()
	voice := m.talks[sess.ID] != nil && m.talks[sess.ID].byVoice
	m.mu.Unlock()
	speak, ask := botvoice.Wants(b.Speaks(), voice)
	words, ok := botvoice.Words(text)
	if !speak && !ask || !ok || !s.startBotTalk() {
		return
	}
	before, _ := s.botTalkOf(sess.ID)
	go func() {
		defer m.wg.Done()
		if ask {
			prompt := botvoice.FitPrompt(b.Name, words, strings.Join(before, "\n"))
			if prompt == "" {
				return
			}
			answer, err := s.askSmall(sess, prompt)
			if err != nil {
				s.voiceFailed(b.ID, err)
			}
			if err != nil || !botvoice.Fits(answer) {
				return
			}
		}
		spoken, err := s.recordBot(b.ID, words)
		if err != nil {
			s.voiceFailed(b.ID, err)
			return
		}
		s.EmitSchedulerEvent(sess.ID, agentproto.SchedulerEventMeta{
			Module: agentproto.SchedulerModuleBot, EventKind: agentproto.BotEventVoice, TargetTurnID: turnID,
			CreatedAtMs: s.currentTime().UnixMilli(),
			Bot:         &agentproto.BotEventDetail{BotID: b.ID, Text: text, Voice: &spoken},
		})
	}()
}

func (s *Service) voiceFailed(botID string, err error) {
	s.diagEvent("agent", "bots.voice_failed", map[string]any{"bot_id": botID, "error": errorText(err)})
}

// recordBot reads words out into a file in the bot's folder.
func (s *Service) recordBot(botID, words string) (agentproto.BotSpoken, error) {
	m := s.bots
	ctx, cancel := context.WithTimeout(m.ctx, botVoiceLimit)
	defer cancel()
	rec, err := m.record(ctx, words)
	if err != nil {
		return agentproto.BotSpoken{}, err
	}
	m.files.mu.Lock()
	defer m.files.mu.Unlock()
	name := agentproto.BotVoiceDir + "/voice-" + s.botNow().Format("20060102-150405")
	file := name + rec.Ext
	if m.files.has(botID, file) { // two in one second
		file = name + "-2" + rec.Ext
	}
	if err := m.files.write(botID, file, string(rec.Data)); err != nil {
		return agentproto.BotSpoken{}, err
	}
	s.dropOldVoices(botID)
	path, err := m.files.path(botID, file)
	return agentproto.BotSpoken{File: file, Path: path, DurationMs: rec.DurationMs, Levels: rec.Levels}, err
}

func (s *Service) dropOldVoices(botID string) {
	dir, err := s.bots.files.path(botID, agentproto.BotVoiceDir)
	if err != nil {
		return
	}
	entries, _ := os.ReadDir(dir) // by name, so the oldest come first
	var mine []string
	for _, e := range entries {
		if e.Type().IsRegular() && botVoiceName.MatchString(e.Name()) {
			mine = append(mine, e.Name())
		}
	}
	for _, old := range mine[:max(0, len(mine)-maxBotVoicesKept)] {
		if path, err := s.bots.files.path(botID, agentproto.BotVoiceDir+"/"+old); err == nil {
			_ = os.Remove(path)
		}
	}
}

// HandleBotVoice runs a bot_voice tool call. The chat plays what was said from
// the answer of say.
func (s *Service) HandleBotVoice(ctx context.Context, sessionID string, args json.RawMessage) (json.RawMessage, error) {
	b, err := s.botOfChat(sessionID, agentproto.CtrlMCPToolBotVoice)
	if err != nil {
		return nil, err
	}
	var in struct {
		Action string `json:"action"`
		Text   string `json:"text"`
		When   string `json:"when"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return nil, &agentproto.BotInvalidError{Field: "action", Reason: err.Error()}
	}
	switch in.Action {
	case "say":
		if s.bots.record == nil {
			return nil, botvoice.ErrNoVoice
		}
		words, ok := botvoice.Words(in.Text)
		if !ok || utf8.RuneCountInString(words) > maxBotVoiceWords {
			return nil, errNotAloud
		}
		spoken, err := s.recordBot(b.ID, words)
		if err != nil {
			return nil, err
		}
		spoken.Words = strings.TrimSpace(in.Text)
		s.bots.mu.Lock()
		if t := s.bots.talks[sessionID]; t != nil {
			t.aloud = strings.TrimSpace(t.aloud + "\n" + words)
		} else {
			s.bots.talks[sessionID] = &botTalk{aloud: words}
		}
		s.bots.mu.Unlock()
		return json.Marshal(spoken)
	case "when":
		if _, err := s.UpsertBot(ctx, agentproto.BotUpsertInput{ID: b.ID, Voice: &in.When}); err != nil {
			return nil, err
		}
		return json.Marshal(map[string]string{"when": in.When})
	}
	return nil, &agentproto.BotInvalidError{Field: "action", Reason: "it is say or when"}
}
