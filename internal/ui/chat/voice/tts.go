// Active spec: docs/specs/extensions.md

package voice

import (
	"regexp"
	"strings"
	"unicode"

	"github.com/egoist/mygo/ui"
	"kong/internal/speech"
)

const maxSpeechChars = 8000

var (
	reSpeechCitationBlock  = regexp.MustCompile(`(?s)<assistant_citations>.*?</assistant_citations>`)
	reSpeechSessionRef     = regexp.MustCompile(`(?s)<session_reference>.*?</session_reference>`)
	reSpeechMarkdownLink   = regexp.MustCompile(`!?\[([^\]]*)\]\([^)\n]+\)`)
	reSpeechHeadingMarkers = regexp.MustCompile(`(?m)^[ \t]{0,3}#{1,6}[ \t]+`)
	reSpeechQuoteMarkers   = regexp.MustCompile(`(?m)^[ \t]{0,3}>[ \t]?`)
)

// CleanTextForSpeech strips Markdown formatting and Kong citation markup so
// AVSpeechSynthesizer reads natural prose cleanly without reading punctuation tokens.
func CleanTextForSpeech(raw string) string {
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

// HasSpeakableText reports whether raw yields at least one letter or digit after cleanup.
func HasSpeakableText(raw string) bool {
	for _, r := range CleanTextForSpeech(raw) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return true
		}
	}
	return false
}

func (c *Controller) ensureSpeechServiceLocked() (speech.Service, error) {
	if c.Speech.svc != nil {
		return c.Speech.svc, nil
	}
	factory := c.Speech.Factory
	if factory == nil {
		factory = speech.NewService
	}
	svc, err := factory()
	if err != nil {
		return nil, err
	}
	c.Speech.svc = svc
	return svc, nil
}

// IsSpeakingText reports whether TTS is actively speaking the normalized text.
func (c *Controller) IsSpeakingText(raw string) bool {
	if c == nil {
		return false
	}
	clean := CleanTextForSpeech(raw)
	if clean == "" {
		return false
	}
	c.Speech.mu.Lock()
	defer c.Speech.mu.Unlock()
	return c.Speech.active && c.Speech.activeText == clean
}

// StopSpeech stops any active text-to-speech utterance.
func (c *Controller) StopSpeech(ctx *ui.Context) {
	if c == nil {
		return
	}
	c.Speech.mu.Lock()
	c.Speech.seq++
	c.Speech.active = false
	c.Speech.activeText = ""
	svc := c.Speech.svc
	c.Speech.mu.Unlock()

	if svc != nil {
		_ = svc.Stop()
	}
	if ctx != nil {
		ctx.Services().Invalidate()
	}
	c.invalidateWindows()
}

// CloseSpeechRuntime stops and disposes the underlying speech service on exit.
func (c *Controller) CloseSpeechRuntime() {
	if c == nil {
		return
	}
	c.Speech.mu.Lock()
	c.Speech.seq++
	c.Speech.active = false
	c.Speech.activeText = ""
	svc := c.Speech.svc
	c.Speech.svc = nil
	c.Speech.mu.Unlock()

	if svc != nil {
		_ = svc.Stop()
		_ = svc.Close()
	}
}

// ToggleSpeakText starts speaking raw (or stops it if already speaking the same text).
func (c *Controller) ToggleSpeakText(ctx *ui.Context, raw, langHint string) {
	if c == nil {
		return
	}
	clean := CleanTextForSpeech(raw)
	if !HasSpeakableText(clean) {
		return
	}

	c.Speech.mu.Lock()
	if c.Speech.active && c.Speech.activeText == clean {
		c.Speech.mu.Unlock()
		c.StopSpeech(ctx)
		return
	}
	svc, err := c.ensureSpeechServiceLocked()
	if err != nil || svc == nil {
		c.Speech.mu.Unlock()
		return
	}
	c.Speech.seq++
	mySeq := c.Speech.seq
	c.Speech.active = true
	c.Speech.activeText = clean
	c.Speech.mu.Unlock()

	var services ui.Services
	hasServices := false
	if ctx != nil {
		services = ctx.Services()
		hasServices = true
		services.Invalidate()
	}
	c.invalidateWindows()

	sErr := svc.Speak(clean, langHint, func() {
		c.Speech.mu.Lock()
		changed := c.Speech.seq == mySeq && c.Speech.active
		if changed {
			c.Speech.active = false
			c.Speech.activeText = ""
		}
		c.Speech.mu.Unlock()
		if changed {
			if hasServices {
				services.Invalidate()
			}
			c.invalidateWindows()
		}
	})
	if sErr != nil {
		c.Speech.mu.Lock()
		if c.Speech.seq == mySeq {
			c.Speech.active = false
			c.Speech.activeText = ""
		}
		c.Speech.mu.Unlock()
		if hasServices {
			services.Invalidate()
		}
		c.invalidateWindows()
	}
}
