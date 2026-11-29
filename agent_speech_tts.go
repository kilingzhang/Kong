// Active spec: docs/specs/extensions.md

package main

import (
	"regexp"
	"strings"
	"sync"
	"unicode"

	"github.com/egoist/mygo/ui"
	"kong/internal/speech"
	"kong/internal/ui/kit"
	"kong/locales"
)

const maxSpeechChars = 8000

type speechRuntime struct {
	mu         sync.Mutex
	svc        speech.Service
	factory    func() (speech.Service, error)
	active     bool
	activeText string
	seq        uint64
}

var (
	reSpeechCitationBlock  = regexp.MustCompile(`(?s)<assistant_citations>.*?</assistant_citations>`)
	reSpeechSessionRef     = regexp.MustCompile(`(?s)<session_reference>.*?</session_reference>`)
	reSpeechMarkdownLink   = regexp.MustCompile(`!?\[([^\]]*)\]\([^)\n]+\)`)
	reSpeechHeadingMarkers = regexp.MustCompile(`(?m)^[ \t]{0,3}#{1,6}[ \t]+`)
	reSpeechQuoteMarkers   = regexp.MustCompile(`(?m)^[ \t]{0,3}>[ \t]?`)
)

// cleanTextForSpeech strips Markdown formatting and Kong citation markup so
// AVSpeechSynthesizer reads natural prose cleanly without reading punctuation tokens.
func cleanTextForSpeech(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = reSpeechCitationBlock.ReplaceAllString(s, " ")
	s = reSpeechSessionRef.ReplaceAllString(s, " ")
	s = reSpeechMarkdownLink.ReplaceAllString(s, "$1")
	s = reSpeechHeadingMarkers.ReplaceAllString(s, "")
	s = reSpeechQuoteMarkers.ReplaceAllString(s, "")

	var lines []string
	for _, ln := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(ln)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			continue
		}
		lines = append(lines, ln)
	}
	s = strings.Join(lines, " ")
	s = strings.ReplaceAll(s, "**", "")
	s = strings.ReplaceAll(s, "__", "")
	s = strings.ReplaceAll(s, "`", "")
	s = strings.Join(strings.Fields(s), " ")
	runes := []rune(s)
	if len(runes) > maxSpeechChars {
		s = string(runes[:maxSpeechChars])
	}
	return strings.TrimSpace(s)
}

func hasSpeakableText(raw string) bool {
	for _, r := range cleanTextForSpeech(raw) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

func (a *app) ensureSpeechServiceLocked() (speech.Service, error) {
	if a.subsystems.speech.svc != nil {
		return a.subsystems.speech.svc, nil
	}
	factory := a.subsystems.speech.factory
	if factory == nil {
		factory = speech.NewService
	}
	svc, err := factory()
	if err != nil {
		return nil, err
	}
	a.subsystems.speech.svc = svc
	return svc, nil
}

func (a *app) isSpeakingText(raw string) bool {
	if a == nil {
		return false
	}
	clean := cleanTextForSpeech(raw)
	if clean == "" {
		return false
	}
	a.subsystems.speech.mu.Lock()
	defer a.subsystems.speech.mu.Unlock()
	return a.subsystems.speech.active && a.subsystems.speech.activeText == clean
}

func (a *app) stopSpeech(c *ui.Context) {
	if a == nil {
		return
	}
	a.subsystems.speech.mu.Lock()
	a.subsystems.speech.seq++
	a.subsystems.speech.active = false
	a.subsystems.speech.activeText = ""
	svc := a.subsystems.speech.svc
	a.subsystems.speech.mu.Unlock()

	if svc != nil {
		_ = svc.Stop()
	}
	if c != nil {
		c.Services().Invalidate()
	}
	a.invalidateAllWindows()
}

func (a *app) closeSpeechRuntime() {
	if a == nil {
		return
	}
	a.subsystems.speech.mu.Lock()
	a.subsystems.speech.seq++
	a.subsystems.speech.active = false
	a.subsystems.speech.activeText = ""
	svc := a.subsystems.speech.svc
	a.subsystems.speech.svc = nil
	a.subsystems.speech.mu.Unlock()

	if svc != nil {
		_ = svc.Stop()
		_ = svc.Close()
	}
}

func (a *app) toggleSpeakText(c *ui.Context, raw string, langHint string) {
	if a == nil {
		return
	}
	clean := cleanTextForSpeech(raw)
	if !hasSpeakableText(clean) {
		return
	}

	a.subsystems.speech.mu.Lock()
	if a.subsystems.speech.active && a.subsystems.speech.activeText == clean {
		a.subsystems.speech.mu.Unlock()
		a.stopSpeech(c)
		return
	}
	svc, err := a.ensureSpeechServiceLocked()
	if err != nil || svc == nil {
		a.subsystems.speech.mu.Unlock()
		return
	}
	a.subsystems.speech.seq++
	mySeq := a.subsystems.speech.seq
	a.subsystems.speech.active = true
	a.subsystems.speech.activeText = clean
	a.subsystems.speech.mu.Unlock()

	var services ui.Services
	hasServices := false
	if c != nil {
		services = c.Services()
		hasServices = true
		services.Invalidate()
	}
	a.invalidateAllWindows()

	sErr := svc.Speak(clean, langHint, func() {
		a.subsystems.speech.mu.Lock()
		changed := a.subsystems.speech.seq == mySeq && a.subsystems.speech.active
		if changed {
			a.subsystems.speech.active = false
			a.subsystems.speech.activeText = ""
		}
		a.subsystems.speech.mu.Unlock()
		if changed {
			if hasServices {
				services.Invalidate()
			}
			a.invalidateAllWindows()
		}
	})
	if sErr != nil {
		a.subsystems.speech.mu.Lock()
		if a.subsystems.speech.seq == mySeq {
			a.subsystems.speech.active = false
			a.subsystems.speech.activeText = ""
		}
		a.subsystems.speech.mu.Unlock()
		if hasServices {
			services.Invalidate()
		}
		a.invalidateAllWindows()
	}
}

// builtInSpeakSelectionAction registers the on-device "Speak" / "Stop" action
// into Kong's floating text-selection toolbar without clearing the selection.
func builtInSpeakSelectionAction(a *app, tx locales.Messages, _ *UIBlock, _ *agentPaneView, sel chatSelectionContext) *chatSelectionAction {
	if a == nil || !hasSpeakableText(sel.Text) {
		return nil
	}
	if a.isSpeakingText(sel.Text) {
		lbl := tx.ChatSelectionStopSpeaking()
		return &chatSelectionAction{
			ID:      "speak",
			Label:   lbl,
			Tooltip: tx.ChatSelectionStopSpeakingTip(),
			Icon:    &kit.SpeakerMutedIcon,
			Accent:  true,
			Order:   25,
			OnInvoke: func(c *ui.Context, _ *UIBlock, _ *agentPaneView, _ chatSelectionContext) {
				a.stopSpeech(c)
			},
		}
	}
	lbl := tx.ChatSelectionSpeak()
	return &chatSelectionAction{
		ID:      "speak",
		Label:   lbl,
		Tooltip: lbl,
		Icon:    &kit.SpeakerLoudIcon,
		Accent:  false,
		Order:   25,
		OnInvoke: func(c *ui.Context, _ *UIBlock, _ *agentPaneView, selCtx chatSelectionContext) {
			a.toggleSpeakText(c, selCtx.Text, "")
		},
	}
}
