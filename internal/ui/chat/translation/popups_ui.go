package translation

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/citation"
	"kong/internal/client/prefs"
	"kong/internal/translate"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// ItemOverlay returns the active translation overlay for item when translation is enabled.
func (ctrl *Controller) ItemOverlay(item ItemSnapshot) *agentproto.TurnItemOverlay {
	if ctrl == nil || ctrl.host == nil || item.ExtensionOverlays == nil {
		return nil
	}
	tp := ctrl.PrefsForServer(item.ServerID)
	if !tp.Enabled {
		return nil
	}
	return item.ExtensionOverlays[PluginID]
}

// PersistedUserOverlay returns any stored user_translation overlay even when currently disabled.
func PersistedUserOverlay(item ItemSnapshot) *agentproto.TurnItemOverlay {
	if item.ExtensionOverlays == nil {
		return nil
	}
	ov := item.ExtensionOverlays[PluginID]
	if ov == nil || ov.OriginalText == "" {
		return nil
	}
	return ov
}

// UserBubbleDisplayText picks the primary user bubble text honoring original-text preservation.
func (ctrl *Controller) UserBubbleDisplayText(item ItemSnapshot) string {
	ov := PersistedUserOverlay(item)
	if ov == nil {
		return citation.RestoreInPrompt(item.Text)
	}
	if ctrl != nil && ctrl.host != nil {
		if tp := ctrl.PrefsForServer(item.ServerID); tp.Enabled && tp.ReadingMode == prefs.TranslationModeEnglish {
			return citation.RestoreInPrompt(item.Text)
		}
	}
	return citation.RestoreInPrompt(ov.OriginalText)
}

// PendingRequestDisplaySummary resolves primary display question/reason prose for compact
// previews (sidebar triage and mobile pulse cards), honoring translation reading mode.
func PendingRequestDisplaySummary(enabled bool, readingMode string, req agentproto.PendingRequest) (question, reason string) {
	if len(req.Questions) > 0 {
		question = strings.TrimSpace(req.Questions[0].Question)
	}
	reason = strings.TrimSpace(req.Reason)
	if !enabled || readingMode == prefs.TranslationModeEnglish || len(req.ExtensionOverlays) == 0 {
		return question, reason
	}
	ov := req.ExtensionOverlays[PluginID]
	if ov == nil || ov.Status != "ready" {
		return question, reason
	}
	if len(ov.Questions) > 0 {
		if zh := strings.TrimSpace(ov.Questions[0].Question); zh != "" {
			question = zh
		}
	}
	if zhReason := strings.TrimSpace(ov.Reason); zhReason != "" {
		reason = zhReason
	}
	return question, reason
}

func isListMarkerOnlyLine(s string) bool {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return true
	}
	switch trimmed {
	case "-", "*", "+":
		return true
	}
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if c >= '0' && c <= '9' {
			continue
		}
		return i > 0 && (c == '.' || c == ')') && i == len(trimmed)-1
	}
	return false
}

// StripPromptReferencesForSubtext strips embedded citation and reference markers before rendering subtext.
func (ctrl *Controller) StripPromptReferencesForSubtext(raw string) string {
	text := citation.RestoreInPrompt(raw)
	if open := strings.LastIndex(text, "\n\n<"+citation.ProviderTag+">"); open >= 0 {
		text = text[:open]
	}
	var refs []TextSpan
	if ctrl != nil && ctrl.host != nil {
		refs = ctrl.host.PromptReferenceSpans(text)
	}
	if len(refs) == 0 {
		return strings.TrimSpace(text)
	}
	hadRefOnLine := make(map[int]bool)
	var b strings.Builder
	b.Grow(len(text))
	cursor := 0
	lineIdx := 0
	for _, ref := range refs {
		seg := text[cursor:ref.Start]
		lineIdx += strings.Count(seg, "\n")
		b.WriteString(seg)
		hadRefOnLine[lineIdx] = true
		cursor = ref.End
	}
	b.WriteString(text[cursor:])

	lines := strings.Split(b.String(), "\n")
	kept := make([]string, 0, len(lines))
	for i, line := range lines {
		if hadRefOnLine[i] && isListMarkerOnlyLine(line) {
			continue
		}
		kept = append(kept, strings.TrimRight(line, " \t\r"))
	}
	out := strings.TrimSpace(strings.Join(kept, "\n"))
	for strings.Contains(out, "\n\n\n") {
		out = strings.ReplaceAll(out, "\n\n\n", "\n\n")
	}
	return out
}

// userSubtextGap is the room between the parts of a user's message.
const userSubtextGap = 7

// showsSubtext reports whether a user's message on serverID may show what it
// was sent as.
func (ctrl *Controller) showsSubtext(serverID string) bool {
	tp := ctrl.PrefsForServer(serverID)
	return tp.Enabled && tp.ReadingMode != prefs.TranslationModeEnglish
}

// sentAs is what a user's message was sent as, "" when it was as they wrote it.
func (ctrl *Controller) sentAs(item ItemSnapshot) string {
	ov := ctrl.ItemOverlay(item)
	if ov == nil || ov.OriginalText == "" {
		return ""
	}
	sent := ctrl.StripPromptReferencesForSubtext(item.Text)
	if sent == ctrl.StripPromptReferencesForSubtext(ov.OriginalText) {
		return ""
	}
	return sent
}

// RenderUserSubtext renders the dimmed secondary translated line beneath a user bubble.
func (ctrl *Controller) RenderUserSubtext(tertiary s.Color, prefix string, item func() ItemSnapshot) {
	if ctrl == nil || ctrl.host == nil {
		return
	}
	sent := live.Memo(func() string { return ctrl.sentAs(item()) })
	live.Show(func() bool { return ctrl.showsSubtext(item().ServerID) }, func() {
		// It comes once the message is sent, in a place that is there before and
		// takes no gap of the column's.
		ui.Column().Style(s.MinWidth(0), s.MarginTop(-userSubtextGap)).Children(func() {
			kit.Reveal("line", kit.MotionContextDisabled(), func() bool { return sent() != "" }, func() {
				kit.ApplyFadeEnter(ui.Column().Style(s.MinWidth(0), s.PaddingTop(userSubtextGap))).Children(func() {
					ui.Text(func() string { return prefix + " · " + sent() }).Style(s.FontSize(kit.FontLabel), s.LineHeight(1.45), s.TextColor(tertiary))
				})
			})
		})
	})
}

// WidenWithSubtext has a user's bubble take the width of the line that
// RenderUserSubtext adds step by step, as the line opens.
func (ctrl *Controller) WidenWithSubtext(bubble ui.Element, item func() ItemSnapshot) {
	if ctrl == nil || ctrl.host == nil || kit.MotionContextDisabled() {
		return
	}
	bubble.Style(s.When(live.Of(func() bool { return ctrl.showsSubtext(item().ServerID) }),
		ui.Animate(&ui.Transition{Animation: kit.MotionDisclosureAnimForMode(kit.MotionContextMode()), Position: true, Width: true})))
}

// ItemAt is an item of a chat, and the agent that wrote it.
type ItemAt struct {
	SessionID string
	Engine    string
	Item      ItemSnapshot
}

// reply reports whether it is a reply that is written to its end.
func (at ItemAt) reply() bool {
	return (at.Item.Kind == "assistant" || at.Item.Kind == "commentary") && at.Item.Completed && at.Item.Status != "running"
}

// HasItemAction reports whether RenderItemAction shows anything: a way to
// translate a reply, or to stop its translation under way.
func (ctrl *Controller) HasItemAction(at ItemAt) bool {
	if ctrl == nil || ctrl.host == nil || !at.reply() {
		return false
	}
	if ctrl.ItemOverlay(at.Item) != nil {
		return ctrl.Translating(at.Item)
	}
	return at.SessionID != "" && ctrl.EnabledFor(at.SessionID, at.Engine) && translate.ShouldTranslateReply(at.Item.Text)
}

// Translating reports whether item's translation is under way, for a reader
// who is to see it.
func (ctrl *Controller) Translating(item ItemSnapshot) bool {
	ov := ctrl.ItemOverlay(item)
	return ov != nil && ov.Status == "translating" && ctrl.PrefsForServer(item.ServerID).ReadingMode != prefs.TranslationModeEnglish
}

// ItemActionOpts configures the button that translates a reply, and how that
// goes.
type ItemActionOpts struct {
	P         kit.Palette
	Secondary s.Color
	Tx        locales.Messages
	Now       func() ItemAt
}

// RenderItemAction renders the button that has a reply translated, and in the
// same place how that goes with a button to stop it.
func (ctrl *Controller) RenderItemAction(o ItemActionOpts) {
	_, height := kit.TurnActionSize()
	action := func(key, label string, act func(ItemAt)) {
		btn := ui.ButtonBase().Key(key).Label(label).Tooltip(label).Style(s.Height(height), s.Padding(0, 7), s.Radius(height/2), s.Align(s.Center), s.Justify(s.Center),
			s.TextColor(o.Secondary), kit.Hovered(s.TextColor(o.P.Text)), s.Pressed(s.TextColor(o.P.Text)))
		kit.StyleTurnAction(btn, o.P, nil)
		btn.Children(func() {
			ui.Text(label).Style(s.FontSize(kit.FontCaption), s.FontWeight(kit.WeightMedium), s.SingleLine(true))
		}).OnClick(func() { act(o.Now()) })
	}
	type kind struct{ shows, going bool }
	live.From(func() kind {
		at := o.Now()
		return kind{ctrl.HasItemAction(at), ctrl.Translating(at.Item)}
	}, func(now kind) {
		switch {
		case !now.shows:
		case !now.going:
			action("translate", o.Tx.ChatTransActionTranslate(), func(at ItemAt) {
				ctrl.RequestItemTranslation(at.SessionID, at.Engine, at.Item.ID, at.Item.Text, false)
			})
		default:
			ui.Row().Style(s.Height(height), s.PaddingLeft(7), s.Gap(6)).Children(func() {
				kit.RenderPixelOrbitSpinner(11, kit.IsDark(), o.P, kit.MotionContextDisabled())
				ui.Text(o.Tx.ChatTransTranslating()).Style(s.FontSize(kit.FontCaption), s.TextColor(o.Secondary), s.SingleLine(true))
				action("stop", o.Tx.AgentStop(), func(at ItemAt) { ctrl.StopItemTranslation(at.SessionID, at.Item.ID) })
			})
		}
	})
}

// AssistantOverlayOpts configures what follows a translated reply.
type AssistantOverlayOpts struct {
	P          kit.Palette
	Secondary  s.Color
	Tertiary   s.Color
	CardBg     s.Color
	CardBorder s.Color
	Tx         locales.Messages
	// Pane keeps which expressions are unfolded, if given.
	Pane *PaneState
	Now  func() ItemAt
}

// replyMore is what follows a translated reply.
type replyMore struct {
	there   bool // its translation is on its way or done
	failed  string
	phrases []agentproto.TranslationPhrase
}

func (ctrl *Controller) replyMore(at ItemAt) replyMore {
	ov := ctrl.ItemOverlay(at.Item)
	if ov == nil || !at.reply() {
		return replyMore{}
	}
	more := replyMore{there: true}
	switch {
	case ov.Status == "error":
		more.failed = strings.TrimSpace(ov.Error) + " "
	case ov.Status == "ready" && ctrl.PrefsForSession(at.SessionID).LearningEnabled:
		more.phrases = ov.Phrases
	}
	return more
}

// RenderAssistantOverlay renders what follows a translated reply: why its
// translation failed, or its expressions to learn.
func (ctrl *Controller) RenderAssistantOverlay(o AssistantOverlayOpts) {
	if ctrl == nil || ctrl.host == nil {
		return
	}
	more := live.Memo(func() replyMore { return ctrl.replyMore(o.Now()) })
	ui.Show(func() bool { return more().there }, func() {
		kit.Reveal("more", kit.MotionContextDisabled(), func() bool { return more().failed != "" || len(more().phrases) > 0 }, func() {
			live.From(func() replyMore { return more() }, func(now replyMore) {
				if now.failed == "" {
					ctrl.expressions(o, now.phrases)
					return
				}
				ctrl.failure(o, strings.TrimSpace(now.failed))
			})
		})
	})
}

// failure says why a reply was not translated, with a button to try again.
func (ctrl *Controller) failure(o AssistantOverlayOpts, why string) {
	ui.Row().Style(s.Width(s.Fill), s.Margin(6, 0, 4, 0), s.Padding(8, 10), s.Radius(10), s.Gap(8), s.Wrap(true),
		s.Background(o.P.Danger.Alpha(0.08)), s.BorderWidth(0.5), s.BorderColor(o.P.Danger.Alpha(0.25))).Children(func() {
		ui.Text(o.Tx.ChatTransInputFailedFmt(why)).Selectable().Style(s.FontSize(kit.FontLabel), s.TextColor(o.P.Danger), s.Grow(1), s.MinWidth(120))
		retryButton(o.P, o.P.SurfaceRaised, o.CardBorder, o.Tx, func() {
			at := o.Now()
			ctrl.RequestItemTranslation(at.SessionID, at.Engine, at.Item.ID, at.Item.Text, true)
		})
	})
}

func retryButton(p kit.Palette, ground, border s.Color, tx locales.Messages, again func()) ui.Element {
	return ui.ButtonBase().Key("retry").Label(tx.ChatTransRetry()).Style(s.Height(24), s.Padding(0, 9), s.Radius(6), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		s.Background(ground), s.BorderWidth(0.5), s.BorderColor(border)).Children(func() {
		ui.Text(tx.ChatTransRetry()).Style(s.FontSize(kit.FontCaption), s.TextColor(p.Text), s.SingleLine(true))
	}).OnClick(again)
}

// expressions are the expressions of a reply to learn: in one line, or
// unfolded with what they mean.
func (ctrl *Controller) expressions(o AssistantOverlayOpts, phrases []agentproto.TranslationPhrase) {
	open := func() bool {
		item := o.Now().Item
		if o.Pane != nil {
			if chosen, ok := o.Pane.ExprExpanded[item.Key]; ok {
				return chosen
			}
		}
		return ctrl.PrefsForServer(item.ServerID).LearningExpanded
	}
	title := o.Tx.ChatTransExpressionsFmt(strconv.Itoa(len(phrases)))
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(10, 0, 6, 0), s.Gap(6)).Children(func() {
		ui.Row().Children(func() {
			ui.ButtonBase().Key("unfold").Label(title).Expanded(live.Of(open)).Style(s.Height(22), s.PaddingRight(6), s.Radius(6), s.Gap(4), s.Align(s.Center), s.Cursor(s.CursorPointer),
				s.TextColor(o.Secondary), kit.Hovered(s.Background(o.P.Hover), s.TextColor(o.P.Text)), s.Pressed(s.Background(o.P.Pressed), s.TextColor(o.P.Text))).Children(func() {
				ui.Text(title).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.SingleLine(true))
				kit.RenderFoldChevron(10, 0.78, live.Of(open), s.Color{})
			}).OnClick(func() {
				if o.Pane == nil {
					return
				}
				if o.Pane.ExprExpanded == nil {
					o.Pane.ExprExpanded = map[string]bool{}
				}
				o.Pane.ExprExpanded[o.Now().Item.Key] = !open()
			})
		})
		live.Show(open, func() {
			ground := o.CardBg.Alpha(kit.MapBoolFloat(kit.IsDark(), 0.72, 0.56))
			ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(10, 14), s.Radius(10), s.Gap(9), s.Background(ground), s.BorderWidth(0.5), s.BorderColor(o.CardBorder.Alpha(0.75))).Children(func() {
				phraseLook{p: o.P, secondary: o.Secondary, tertiary: o.Tertiary, border: o.CardBorder, size: kit.FontBody, gap: 3, between: 6, line: 1.48}.list(phrases)
			})
		}, func() {
			ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Wrap(true), s.Gap(5)).Children(func() {
				for i, phrase := range phrases {
					if i > 0 {
						ui.Text("·").Style(s.FontSize(kit.FontLabel), s.TextColor(o.Tertiary), s.SingleLine(true))
					}
					ui.Text(phrase.Expression).Style(s.FontSize(kit.FontLabel), s.FontWeight(kit.WeightMedium), s.LineHeight(1.45), s.TextColor(o.P.Accent))
				}
			})
		})
	})
}

// phraseLook is how expressions to learn are listed.
type phraseLook struct {
	p                           kit.Palette
	secondary, tertiary, border s.Color
	// size is that of an expression, gap the room over its example, between
	// that before what it means, and line how high the example's lines are.
	size, gap, between, line float32
}

func (l phraseLook) list(phrases []agentproto.TranslationPhrase) {
	for i, phrase := range phrases {
		if i > 0 {
			hairline(l.border.Alpha(0.55))
		}
		ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(l.gap)).Children(func() {
			ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(l.between)).Children(func() {
				ui.Text(phrase.Expression).Style(s.FontSize(l.size), s.FontWeight(kit.WeightStrong), s.LineHeight(1.4), s.TextColor(l.p.Accent))
				if strings.TrimSpace(phrase.Meaning) != "" {
					ui.Text("·").Style(s.FontSize(kit.FontLabel), s.TextColor(l.tertiary), s.SingleLine(true))
					ui.Text(phrase.Meaning).Style(s.FontSize(kit.FontLabel), s.LineHeight(1.45), s.TextColor(l.secondary))
				}
			})
			if strings.TrimSpace(phrase.Example) != "" {
				ui.Text(phrase.Example).Selectable().Style(s.FontSize(kit.FontLabel), s.LineHeight(l.line), s.TextColor(l.tertiary))
			}
		})
	}
}
