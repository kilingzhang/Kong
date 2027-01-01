package chat

import (
	"slices"
	"strings"
	"time"
	"unicode"

	s "github.com/egoist/mygo/style"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// What a bot says aloud stands in the chat as a voice message: under the reply
// it reads out, or, when the bot spoke of its own accord, with its words.

// botVoiceSource is a reply read aloud, which the projection of the chat puts
// under that reply.
const botVoiceSource = "bot_voice_note"

// botVoiceRow is the recording an event brings, nil when it has none.
func botVoiceRow(it *AgentRenderItem) *AgentRenderItem {
	if d := it.SchedulerEvent.Bot; d == nil || d.Voice == nil || d.Voice.Path == "" {
		return nil
	}
	return &AgentRenderItem{
		ID: "bot-voice-" + agentchat.ItemKey(it), TurnID: botReportTurnID(it), Kind: agentproto.TurnItemKindNotification,
		Source: botVoiceSource, Status: "completed", Completed: true, SchedulerEvent: it.SchedulerEvent,
	}
}

// voicesUnderAnswers puts recordings under the messages they read out. The
// recording is ready a moment later, when more may have been said.
func voicesUnderAnswers(items, voices []*AgentRenderItem) []*AgentRenderItem {
	for _, v := range voices {
		at := -1
		for i, it := range items {
			if it.TurnID != v.TurnID || !isBotAnswer(it) {
				continue
			}
			if at < 0 || it.Text == v.SchedulerEvent.Bot.Text || items[at].Text != v.SchedulerEvent.Bot.Text {
				at = i
			}
		}
		if at >= 0 { // a turn that is not loaded keeps its recordings to itself
			items = slices.Insert(items, at+1, v)
		}
	}
	return items
}

// botSpoken is what a step said aloud, nil for a step that did not.
func botSpoken(it *AgentRenderItem) *agentproto.BotSpoken {
	if it == nil || it.Kind != "mcp_tool" || !it.Completed || it.Status == "failed" || it.Status == "declined" {
		return nil
	}
	if name, kong := NormalizeControlMCPToolName(it.ToolServer, it.ToolName); !kong || name != agentproto.CtrlMCPToolBotVoice {
		return nil
	}
	return spokenFrom(parseControlMCPJSONMap(controlMCPResult(it)))
}

func spokenFrom(m map[string]any) *agentproto.BotSpoken {
	s := &agentproto.BotSpoken{Path: jsonMapString(m, "path"), Words: jsonMapString(m, "words")}
	if s.Path == "" {
		return nil
	}
	if ms, ok := m["duration_ms"].(float64); ok {
		s.DurationMs = int64(ms)
	}
	levels, _ := m["levels"].([]any)
	for _, l := range levels {
		n, _ := l.(float64)
		s.Levels = append(s.Levels, int(n))
	}
	return s
}

// botVoice draws what the bot said aloud, with its words where it said them of
// its own accord.
func (cp chatPane) botVoice(key string, spoken agentproto.BotSpoken, line func() botLine) {
	_, tone := kit.BubbleColors(cp.T.Dark, false)
	bubble := cp.botBubble(false, line).Style(s.Gap(6))
	kit.PopIn(bubble, cp.justCame(), false)
	bubble.Children(func() {
		cp.voiceNote(voiceNote{
			Key: key, Server: kit.AgentSessionServerID(cp.Sess()), Path: spoken.Path, Levels: spoken.Levels, Tone: tone,
			Length: live.Just(time.Duration(spoken.DurationMs) * time.Millisecond),
		})
		if spoken.Words != "" {
			cp.botWords(spoken.Words, tone)
		}
	})
}

// voiceNote is a recording that stands in the chat as a voice message.
type voiceNote struct {
	Key          string
	Server, Path string // where it is
	Levels       []int
	// Length is how long it is, 0 while nobody has measured it.
	Length func() time.Duration
	Tone   s.Color
}

func (l look) voiceNote(n voiceNote) {
	voice := l.Host.Voice()
	source := func() string { return voice.ResolvedAudioSource(n.Server, n.Path) }
	now := live.Memo(func() kit.VoiceNotePlay {
		play := kit.VoiceNotePlay{Length: n.Length(), Loading: voice.RemoteAudioLoading(n.Server, n.Path)}
		active, playing, _, length, problem := voice.AudioPlaybackState(source())
		play.Active, play.Playing = active, playing
		if play.Length <= 0 {
			play.Length = length
		}
		if problem != "" {
			play.Problem = l.Tx.BotsVoiceGone()
		}
		return play
	})
	tick := live.Every(75*time.Millisecond, func() bool { return now().Playing })
	kit.RenderVoiceNote(kit.VoiceNote{
		Key: n.Key, Levels: n.Levels, Tone: n.Tone, Play: l.Tx.AgentAudioPlay(), Stop: l.Tx.AgentAudioStop(),
		Now: func() kit.VoiceNotePlay {
			tick()
			play := now()
			_, _, play.At, _, _ = voice.AudioPlaybackState(source())
			return play
		},
		OnToggle: func() {
			kit.PlayTouchHapticSelection()
			voice.ToggleAudioPlaybackForServer(n.Server, n.Path)
		},
	})
}

// voiceNotes draws the voice messages in something the user said to a Bot and
// returns the other recordings.
func (m userMessage) voiceNotes(sounds []agentproto.MediaInput) []agentproto.MediaInput {
	if !m.ToBot {
		return sounds
	}
	var rest []agentproto.MediaInput
	for _, one := range sounds {
		if !agentproto.IsVoiceNote(one) {
			rest = append(rest, one)
			continue
		}
		source := AgentMediaItemSource(one)
		m.voiceNote(voiceNote{
			Key: m.key() + "-" + source, Server: m.At.ServerID, Path: source, Tone: m.P.Text,
			Length: func() time.Duration { return m.agentMediaDuration(one) },
		})
	}
	return rest
}

// BotNoteLocale reports whether an audio note recorded in blk is also written
// down, as in a bot's chat, where not every agent can listen. The locale is the
// language the user writes there, "" for the system's.
func (a *Controller) BotNoteLocale(blk *kit.UIBlock) (string, bool) {
	if !a.isBotChatBlock(blk) {
		return "", false
	}
	var said []*AgentRenderItem
	if sv := a.State.Sessions[blk.SessionID]; sv != nil {
		said = sv.Items
	}
	return noteLocale(said, a.Host.CurrentLocale()), true
}

// noteLocale goes by the script of the user's last few messages, then by the
// language of the app. Latin letters settle nothing: every script mixes them in.
func noteLocale(items []*AgentRenderItem, app string) string {
	const lately = 6
	seen := 0
	for _, it := range slices.Backward(items) {
		if it.Kind != "user" || it.Text == "" {
			continue
		}
		if loc := scriptLocale(it.Text); loc != "" {
			return loc
		}
		if seen++; seen == lately {
			break
		}
	}
	if strings.HasPrefix(app, "zh") {
		return "zh-CN"
	}
	return ""
}

func scriptLocale(text string) string {
	han := false
	for _, r := range text {
		switch {
		case unicode.In(r, unicode.Hiragana, unicode.Katakana):
			return "ja-JP"
		case unicode.Is(unicode.Hangul, r):
			return "ko-KR"
		case unicode.Is(unicode.Han, r):
			han = true
		}
	}
	if han {
		return "zh-CN"
	}
	return ""
}
