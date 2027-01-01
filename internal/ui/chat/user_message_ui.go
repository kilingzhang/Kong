package chat

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	citpkg "kong/internal/citation"
	"kong/internal/client/agentchat"
	"kong/internal/client/prefs"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/internal/workbench"
)

// userMessage draws what the user said in a message.
type userMessage struct {
	look
	Pv *PaneView
	// Sv keeps whether a long message is open. Without one all of it shows.
	Sv   *SessionView
	At   UserMessageLocation
	Item *AgentRenderItem
	// Low is a message in a row of a list, which has one line for it.
	Low bool
	// HideSteerBadge drops the Steered badge where every message steers, as in a
	// bot chat.
	HideSteerBadge bool
	ToBot          bool // it was said to a bot
	// PicturesInText leaves pictures as chips in the text, where a row is low.
	PicturesInText bool
}

func (m userMessage) place() textPlace {
	return textPlace{Pv: m.Pv, Block: m.At.BlockID, Root: m.At.ProjectRoot}
}

func (m userMessage) key() string { return agentchat.ItemKey(m.Item) }

func (m userMessage) snapshot() translationui.ItemSnapshot {
	return m.TranslationSnapshotForBlock(m.At.BlockID, m.Item)
}

// userSaid is what there is to draw of a message.
type userSaid struct {
	Words string
	// Silent says that the words are only the name of what was sent.
	Silent bool
	// Other is the message in the other of its two languages. WordsEnglish says
	// that the words are the English ones.
	Other                 string
	WordsEnglish          bool
	Steered               bool
	Images, Sounds, Files []agentproto.MediaInput
	Mentions              []agentproto.MentionInput
	Skills                []agentproto.SkillInput
}

func (m userMessage) said() userSaid {
	item := m.Item
	media, _ := AgentNormalizeMediaAndAttachments(item.Media, item.Attachments)
	media = m.agentUserMediaWithoutMentionFiles(m.At, item, media)
	said := userSaid{
		Words:    m.Host.Translation().UserBubbleDisplayText(m.snapshot()),
		Steered:  item.Phase == "steer" && !m.HideSteerBadge,
		Mentions: agentUnmatchedUserMentions(item.Text, m.At.ProjectRoot, item.Mentions),
		Skills:   m.agentUnmatchedUserSkills(m.At.BlockID, m.Pv, item),
	}
	for _, one := range media {
		switch one.Kind {
		case agentproto.MediaKindLocalImage, agentproto.MediaKindImage:
			said.Images = append(said.Images, one)
		case agentproto.MediaKindLocalAudio, agentproto.MediaKindAudio:
			said.Sounds = append(said.Sounds, one)
		default:
			said.Files = append(said.Files, one)
		}
	}
	written := strings.TrimSpace(item.Text)
	said.Silent = written == "" || len(media) > 0 && written == AgentOptimisticMediaLabel("", item.Media, item.Attachments)
	if ov := m.Host.Translation().ItemOverlay(m.snapshot()); ov != nil && ov.OriginalText != "" && !m.Low {
		said.WordsEnglish = m.translationPrefsForBlock(m.At.BlockID).ReadingMode == prefs.TranslationModeEnglish
		said.Other = item.Text
		if said.WordsEnglish {
			said.Other = ov.OriginalText
		}
		said.Other = citpkg.RestoreInPrompt(said.Other)
	}
	return said
}

// render draws the message into the bubble being filled.
func (m userMessage) render() {
	live.From(m.said, func(said userSaid) {
		pics := &messagePictures{items: said.Images, words: said.Words}
		if !m.PicturesInText {
			pics = collectMessagePictures(said.Words, said.Images)
		}
		ui.Column().Style(s.MinWidth(0), s.Gap(7)).Children(func() {
			if said.Steered {
				m.steered()
			}
			m.unmatched(said)
			m.pictures(pics)
			m.sounds(m.voiceNotes(said.Sounds))
			m.files(said.Files)
			if said.Silent || strings.TrimSpace(pics.words) == "" {
				return
			}
			m.words(said, pics)
			m.Host.Translation().RenderUserSubtext(m.Tones.Tertiary, m.Tx.ChatTransEnglishPrefix(), m.snapshot)
		})
	})
}

func (m userMessage) steered() {
	ui.Row().Children(func() {
		ui.Box().Style(s.Padding(2, 7), s.Radius(99), s.Background(m.P.Accent.Alpha(0.12))).Children(func() {
			ui.Text(m.Tx.AgentSteeredBadge()).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightStrong), s.TextColor(m.P.Accent), s.SingleLine(true))
		})
	})
}

func (m userMessage) words(said userSaid, pics *messagePictures) {
	size, line, text := m.Host.ContentFontSize(), m.Host.ProseLineHeight(), pics.words
	switch refs := CollectAgentPromptReferences(text); {
	case len(refs) > 0:
		m.citedWords(said, pics, refs)
	case m.Low:
		ui.Text(strings.Join(strings.Fields(text), " ")).Style(s.FontSize(size), s.LineHeight(line), s.TextColor(m.P.Text), s.SingleLine(true))
	case m.Sv == nil || !agentUserMessageMeasureCandidate(text):
		m.prose(text, !pics.first)
	default:
		m.longWords(text, !pics.first, float32(agentUserBubbleMaxLines(size, line))*size*line)
	}
}

// prose draws a text of the user as replies are drawn, so lists, emphasis, code
// and links read as they were written. A command is only one where the message
// begins.
func (m userMessage) prose(text string, begins bool) ui.Element {
	return workbench.ShowMarkdown(live.Just(text), m.userMarkdown(m.place(), func() sentWords {
		return sentWords{Text: text, Mentions: m.Item.Mentions, Skills: m.Item.Skills, Inner: !begins}
	}))
}

// longWords shows the beginning of a long message, and all of it on a click.
func (m userMessage) longWords(text string, begins bool, high float32) {
	open := live.Of(func() bool { return userMessageOpen(m.Sv, m.Item) })
	toggle := func() {
		kit.PlayTouchHapticSelection()
		openUserMessage(m.Sv, m.Item, !userMessageOpen(m.Sv, m.Item))
	}
	var whole ui.Element
	// The view knows how high all of it is once it is laid out.
	long := ui.NewMemo(func() bool { return whole.Valid() && whole.Size().Get().Height > high+0.5 })
	ui.Column().Style(s.MinWidth(0), s.When(func() bool { return !open() }, s.MaxHeight(high), s.Overflow(s.Clip))).Children(func() {
		whole = m.prose(text, begins)
		whole.Style(s.NoShrink(true)).IgnoreInput(func() bool { return long.Get() && !open() })
		ui.Show(func() bool { return long.Get() && !open() }, func() {
			ui.ButtonBase().Style(s.Position(s.Absolute), s.Insets(0)).Label(m.Tx.AgentMessageShowMore()).OnClick(toggle)
		})
	})
	ui.Show(long.Get, func() { m.toggle(open, toggle) })
}

func (m userMessage) toggle(open func() bool, toggle func()) {
	label := func() string {
		if open() {
			return m.Tx.AgentMessageShowLess()
		}
		return m.Tx.AgentMessageShowMore()
	}
	btn := ui.ButtonBase().Style(
		s.Height(kit.MapBoolFloat(kit.UsesTouchControls(), 38, 20)), s.Padding(0, 6), s.Radius(7), s.Gap(4), s.Justify(s.Start), s.AlignSelf(s.Start),
		kit.Hovered(s.Background(m.P.Hover)), s.Pressed(s.Background(m.P.Pressed)),
	).Label(label)
	kit.ApplyTouchPressScale(btn, 0.96, kit.MotionContextDisabled())
	over, down := kit.Over(btn), kit.Down(btn)
	tone := func() s.Color {
		if over() || down() {
			return m.P.Text
		}
		return m.Tones.Secondary
	}
	btn.Children(func() {
		ui.Text(label).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.TextColor(tone), s.SingleLine(true))
		kit.RenderDisclosureChevron(12, 1, 90, tone).Style(s.Rotate(func() float32 {
			if open() {
				return -90
			}
			return 90
		}))
	})
	btn.OnClick(toggle)
}

func userMessageOpen(sv *SessionView, item *AgentRenderItem) bool {
	open := sv.Disclosures.ExpandedUserMsgs
	return open[agentchat.ItemKey(item)] || item.ID != "" && open[item.ID]
}

func openUserMessage(sv *SessionView, item *AgentRenderItem, open bool) {
	if sv.Disclosures.ExpandedUserMsgs == nil {
		sv.Disclosures.ExpandedUserMsgs = make(map[string]bool)
	}
	key := agentchat.ItemKey(item)
	sv.Disclosures.ExpandedUserMsgs[key] = open
	if item.ID != "" && item.ID != key {
		delete(sv.Disclosures.ExpandedUserMsgs, item.ID)
	}
}

// agentUserMediaWithoutMentionFiles keeps files and media already present inline
// inside the message text (as @mention or inline citation cards) out of the top
// attachment strip so they are shown only once. Pictures in the text join the
// strip through collectMessagePictures.
func (a *Controller) agentUserMediaWithoutMentionFiles(
	location UserMessageLocation, item *AgentRenderItem, media []agentproto.MediaInput,
) []agentproto.MediaInput {
	if item == nil || len(media) == 0 {
		return media
	}
	if strings.ContainsRune(item.Text, '[') {
		restored := citpkg.RestoreInPrompt(item.Text)
		media, _ = AgentFilterMediaNotInPrompt(restored, media, nil)
		if len(media) == 0 {
			return nil
		}
	}
	mentions := item.Mentions
	if strings.ContainsRune(item.Text, '@') {
		var fileExists func(string) bool
		if location.ProjectRoot != "" && a != nil && a.gwMgr != nil {
			fileExists = func(absPath string) bool {
				exists, _ := a.gwMgr.AgentCachedFileExistsForServer(a.FileServerID(location.BlockID, absPath), absPath)
				return exists
			}
		}
		if inlineToks := agentScanInlineMentionTokens(item.Text, location.ProjectRoot, item.Mentions, fileExists); len(inlineToks) > 0 {
			combined := make([]agentproto.MentionInput, len(mentions), len(mentions)+len(inlineToks))
			copy(combined, mentions)
			for _, tok := range inlineToks {
				combined = append(combined, tok.Mention)
			}
			mentions = combined
		}
	}
	return agentFilterMediaByMentions(media, mentions)
}

func agentFilterMediaByMentions(media []agentproto.MediaInput, mentions []agentproto.MentionInput) []agentproto.MediaInput {
	if len(media) == 0 || len(mentions) == 0 {
		return media
	}
	var out []agentproto.MediaInput
	for i, m := range media {
		if m.Kind == agentproto.MediaKindFile && agentMediaMatchesMention(m, mentions) {
			if out == nil {
				out = make([]agentproto.MediaInput, i, len(media))
				copy(out, media[:i])
			}
			continue
		}
		if out != nil {
			out = append(out, m)
		}
	}
	if out == nil {
		return media
	}
	return out
}

func agentMediaMatchesMention(media agentproto.MediaInput, mentions []agentproto.MentionInput) bool {
	mediaPath := strings.TrimSpace(media.Path)
	mediaName := strings.TrimSpace(media.Name)
	for _, mention := range mentions {
		mentionPath := strings.TrimSpace(mention.Path)
		if mediaPath != "" && mentionPath != "" {
			if mediaPath == mentionPath {
				return true
			}
			if !strings.Contains(mediaPath, "://") && !strings.Contains(mentionPath, "://") &&
				kit.CleanRemoteOrLocalPath(mediaPath) == kit.CleanRemoteOrLocalPath(mentionPath) {
				return true
			}
			continue
		}
		mentionName := strings.TrimSpace(mention.Name)
		if mediaName != "" && mediaName == mentionName {
			return true
		}
	}
	return false
}

// agentUserMessageMeasureCandidate reports whether a user message is long enough
// to be cut to a few lines. The threshold is low enough for narrow panes.
func agentUserMessageMeasureCandidate(text string) bool {
	if strings.Count(text, "\n") >= 2 {
		return true
	}
	return len([]rune(text)) > 80
}

func agentUserBubbleMaxLines(fontSize, lineHeight float32) int {
	if fontSize <= 0 || lineHeight <= 1 {
		return 5
	}
	return max(3, min(8, int((9*fontSize)/(fontSize*lineHeight))))
}

// agentFollowUp names what a message to a working agent does: it waits in the
// queue, or steers the turn.
func (l look) agentFollowUp(blk *kit.UIBlock) (label, tooltip string, steer bool) {
	steer = l.gwMgr.DefaultFollowUpSteer()
	if sv := l.State.Sessions[blk.SessionID]; sv != nil && len(agentchat.RedirectableApprovals(blk.SessionID, sv.PendingRequests)) > 0 {
		steer = true
	}
	if steer {
		return l.Tx.AgentSteerButton(), l.Tx.AgentSteerTooltip(), true
	}
	return l.Tx.AgentQueueButton(), l.Tx.AgentQueueTooltip(), false
}

// userBubble is a message of the user in its bubble.
func (cp chatPane) userBubble(item *AgentRenderItem) {
	p, dark := cp.P, cp.T.Dark
	ground, edge, shade := cp.Tones.UserBubbleBg, p.Text.Alpha(0.08), float32(0.045)
	switch {
	case dark:
		edge, shade = p.Text.Alpha(0.11), 0.16
	case cp.Host.Material() == 0:
		ground = s.RGBA(255, 255, 255, 0.78)
	case p.SurfaceRaised.A > 0:
		ground = p.SurfaceRaised
	}
	bubble := ui.Box().Style(s.MaxWidth(cp.userBubbleMax()), s.MinWidth(0), s.Shrink(1), s.Padding(10, 16), s.Radius(16),
		s.Background(ground), s.BorderWidth(0.75), s.BorderColor(edge))
	if !kit.UsesTouchControls() {
		bubble.Style(s.Shadow(s.BoxShadow{Y: 1, Blur: 3, Color: s.RGBA(0, 0, 0, shade)}))
	}
	cp.Host.Translation().WidenWithSubtext(bubble, func() translationui.ItemSnapshot { return cp.TranslationSnapshotForBlock(cp.Blk.ID, item) })
	bubble.Children(func() {
		userMessage{look: cp.look, Pv: cp.Pv, Sv: cp.Sv, At: cp.AgentMessageLocation(cp.Blk.ID, cp.Root), Item: item}.render()
	})
}
