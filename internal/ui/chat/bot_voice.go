package chat

import (
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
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

func (b *botTurn) voice(key string, s agentproto.BotSpoken) {
	b.lines = append(b.lines, botLine{kind: botLineBot, draw: func(c *ui.Context, after, before bool) {
		a, rc := b.a, b.rc
		_, tone := kit.BubbleColors(c.Theme().Dark, false)
		bubble := kit.RenderChatBubble(c, "bot-voice-"+key, kit.ChatBubble{After: after, Before: before, Glass: a.botChatGlass(c)}).Gap(6)
		kit.PopIn(c, bubble, c.Now().Sub(rc.Pv.botBusyAt) < botPopsWithin, a.Host.AgentMotionDisabled(c))
		bubble.Children(func() {
			a.renderVoiceNote(c, kit.VoiceNote{
				Key: key, Levels: s.Levels, Length: time.Duration(s.DurationMs) * time.Millisecond, Tone: tone,
				Play: rc.Tx.AgentAudioPlay(), Stop: rc.Tx.AgentAudioStop(), Problem: rc.Tx.BotsVoiceGone(),
			}, kit.AgentSessionServerID(rc.Sess), s.Path)
			if s.Words != "" {
				ui.Text(c, s.Words).FontSize(a.Host.ContentFontSize()).LineHeight(a.Host.ProseLineHeight()).TextColor(tone).Selectable()
			}
		})
	}})
}

// renderVoiceNote draws a voice message at path on a computer. n.Problem is
// what it says when that cannot be played.
func (a *Controller) renderVoiceNote(c *ui.Context, n kit.VoiceNote, server, path string) {
	v := a.Host.Voice()
	source := v.ResolvedAudioSource(server, path)
	var length time.Duration
	var problem string
	n.Active, n.Playing, n.At, length, problem = v.AudioPlaybackState(source)
	if n.Length <= 0 {
		n.Length = length
	}
	if problem == "" {
		n.Problem = ""
	}
	n.Loading = v.RemoteAudioLoading(server, path)
	n.OnToggle = func() {
		a.Host.TouchHapticSelection(c)
		v.ToggleAudioPlaybackForServer(server, path)
	}
	kit.RenderVoiceNote(c, n)
}

// renderUserVoiceNotes draws the voice messages in something the user said to a
// bot and returns the other audio files.
func (a *Controller) renderUserVoiceNotes(c *ui.Context, mc userMessageBodyRenderCtx, audio []agentproto.MediaInput) []agentproto.MediaInput {
	if !mc.toBot {
		return audio
	}
	var rest []agentproto.MediaInput
	for _, m := range audio {
		if !agentproto.IsVoiceNote(m) {
			rest = append(rest, m)
			continue
		}
		src := AgentMediaItemSource(m)
		length := a.agentMediaDuration(m)
		a.renderVoiceNote(c, kit.VoiceNote{
			Key: mc.itemKey + "-" + src, Length: length, Tone: mc.P.Text,
			Play: mc.Tx.AgentAudioPlay(), Stop: mc.Tx.AgentAudioStop(), Problem: mc.Tx.BotsVoiceGone(),
		}, mc.location.ServerID, src)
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
