package voice

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo/plugins/permissionflow"
	"kong/internal/mobilevoice"
	"kong/internal/ui/kit"
	"kong/locales"
)

// DictationSupported reports whether on-device mobile voice dictation is available.
func (c *Controller) DictationSupported() bool {
	if c == nil {
		return false
	}
	if c.DictationServiceFactory != nil {
		return true
	}
	return c.host != nil && !c.host.IsDesktopPlatform()
}

// DictationPhase returns the active dictation phase for blockID (or any block when empty).
func (c *Controller) DictationPhase(blockID string) Phase {
	if c == nil {
		return PhaseIdle
	}
	ph := c.Dictation.Phase
	if ph == "" || ph == PhaseIdle {
		return PhaseIdle
	}
	if blockID != "" && c.Dictation.BlockID != blockID {
		return PhaseIdle
	}
	return ph
}

// IsDictating reports whether dictation is preparing, recording, or transcribing.
func (c *Controller) IsDictating(blockID string) bool {
	switch c.DictationPhase(blockID) {
	case PhasePreparing, PhaseRecording, PhaseTranscribing:
		return true
	default:
		return false
	}
}

// BlocksSubmission reports whether active dictation or recording should lock sending.
func (c *Controller) BlocksSubmission(blockID string) bool {
	return c.IsDictating(blockID) || c.VoiceIsRecording(blockID)
}

// IsActive reports whether audio-note recording or dictation is active.
func (c *Controller) IsActive(blockID string) bool {
	return c.VoiceIsRecording(blockID) || c.IsDictating(blockID)
}

// HasError reports whether blockID currently has a surfaced dictation error.
func (c *Controller) HasError(blockID string) bool {
	return c.DictationPhase(blockID) == PhaseError
}

// MobileVoiceLabel returns the accessible label for the mobile composer microphone button.
func (c *Controller) MobileVoiceLabel(tx locales.Messages) string {
	if c != nil && c.DictationSupported() {
		return tx.AgentVoiceDictate()
	}
	return tx.AgentVoiceRecord()
}

// ToggleMobileVoice handles tapping the mobile composer microphone button.
func (c *Controller) ToggleMobileVoice(blockID string) {
	if c == nil || blockID == "" {
		return
	}
	if c.DictationSupported() {
		c.ToggleVoiceDictation(blockID)
		return
	}
	c.ToggleVoiceRecord(blockID)
}

// ToggleVoiceDictation starts or finishes dictation based on current phase.
func (c *Controller) ToggleVoiceDictation(blockID string) {
	if c == nil || blockID == "" {
		return
	}
	switch c.DictationPhase(blockID) {
	case PhaseRecording:
		c.FinishVoiceDictation(blockID)
	case PhasePreparing, PhaseTranscribing:
	default:
		c.StartVoiceDictation(blockID)
	}
}

var voiceSpacelessLanguages = map[string]bool{
	"zh":  true,
	"ja":  true,
	"yue": true,
	"th":  true,
	"lo":  true,
	"km":  true,
	"my":  true,
}

func voiceLocaleLanguage(locale string) string {
	clean := strings.TrimSpace(strings.ToLower(locale))
	if clean == "" {
		return "auto"
	}
	for i, r := range clean {
		if r == '-' || r == '_' {
			return clean[:i]
		}
	}
	return clean
}

func mapRunePosition(before, current []rune, pos int, suffixFirst bool) int {
	shared := min(len(before), len(current))
	prefix := 0
	suffix := 0
	if suffixFirst {
		for suffix < shared && before[len(before)-1-suffix] == current[len(current)-1-suffix] {
			suffix++
		}
	}
	for prefix < shared-suffix && before[prefix] == current[prefix] {
		prefix++
	}
	if !suffixFirst {
		for suffix < shared-prefix && before[len(before)-1-suffix] == current[len(current)-1-suffix] {
			suffix++
		}
	}
	if pos < prefix {
		return pos
	}
	if pos >= len(before)-suffix {
		return pos + len(current) - len(before)
	}
	return len(current) - suffix
}

func isLatinWordOrNumber(r rune) bool {
	return unicode.Is(unicode.Latin, r) || (r >= '0' && r <= '9')
}

func isASCIILeftEdge(r rune) bool {
	return isLatinWordOrNumber(r) || strings.ContainsRune(".!?,:;)]}'\"", r)
}

func isASCIIRightEdge(r rune) bool {
	return isLatinWordOrNumber(r) || strings.ContainsRune("([{'\"", r)
}

func isSpacelessScriptRune(r rune) bool {
	return unicode.Is(unicode.Han, r) ||
		unicode.Is(unicode.Hiragana, r) ||
		unicode.Is(unicode.Katakana, r) ||
		unicode.Is(unicode.Thai, r) ||
		unicode.Is(unicode.Lao, r) ||
		unicode.Is(unicode.Khmer, r) ||
		unicode.Is(unicode.Myanmar, r)
}

// ResolveTranscriptCommit merges a finalized transcript into the live draft
// at the captured caret/selection without clobbering external edits, applying
// locale/script-aware boundary spacing.
func ResolveTranscriptCommit(
	captured DraftSnapshot,
	currentOwnerKey, currentText, transcript, locale string,
) CommitResult {
	if currentOwnerKey == "" || currentOwnerKey != captured.OwnerKey {
		return CommitResult{Kind: CommitStale}
	}
	replacement := strings.TrimSpace(transcript)
	if replacement == "" {
		return CommitResult{Kind: CommitEmpty}
	}

	curRunes := []rune(currentText)
	capRunes := []rune(captured.Text)
	capStart := max(0, min(captured.SelStart, len(capRunes)))
	capEnd := max(capStart, min(captured.SelEnd, len(capRunes)))

	var start, end int
	if currentText == captured.Text {
		start = capStart
		end = capEnd
	} else {
		end = max(
			mapRunePosition(capRunes, curRunes, capEnd, false),
			mapRunePosition(capRunes, curRunes, capEnd, true),
		)
		end = max(0, min(end, len(curRunes)))
		start = end
	}

	replacement = padTranscriptBoundaries(curRunes, start, end, replacement, locale)
	insRunes := []rune(replacement)
	out := make([]rune, 0, len(curRunes)-(end-start)+len(insRunes))
	out = append(out, curRunes[:start]...)
	out = append(out, insRunes...)
	out = append(out, curRunes[end:]...)

	return CommitResult{
		Kind:       CommitOK,
		Text:       string(out),
		StartRune:  start,
		EndRune:    end,
		Insertion:  replacement,
		CursorRune: start + len(insRunes),
	}
}

func padTranscriptBoundaries(curRunes []rune, start, end int, replacement, locale string) string {
	repRunes := []rune(replacement)
	if start != end || len(repRunes) == 0 {
		return replacement
	}
	spacelessLocale := voiceSpacelessLanguages[voiceLocaleLanguage(locale)]
	firstRep := repRunes[0]
	lastRep := repRunes[len(repRunes)-1]
	hasLeft := start > 0
	hasRight := end < len(curRunes)

	needLeftSpace := false
	if hasLeft {
		left := curRunes[start-1]
		if !unicode.IsSpace(left) {
			rightOK := !hasRight || unicode.IsSpace(curRunes[end])
			if rightOK && !isSpacelessScriptRune(left) && !isSpacelessScriptRune(firstRep) {
				if !spacelessLocale {
					if isASCIILeftEdge(left) || unicode.IsLetter(left) || unicode.IsDigit(left) {
						needLeftSpace = true
					}
				} else if isASCIILeftEdge(left) && isLatinWordOrNumber(firstRep) {
					needLeftSpace = true
				}
			}
		}
	}

	needRightSpace := false
	if hasRight {
		right := curRunes[end]
		if !unicode.IsSpace(right) {
			leftOK := !hasLeft || unicode.IsSpace(curRunes[start-1])
			if leftOK && !isSpacelessScriptRune(lastRep) && !isSpacelessScriptRune(right) {
				if !spacelessLocale {
					if isASCIIRightEdge(right) || unicode.IsLetter(right) || unicode.IsDigit(right) {
						needRightSpace = true
					}
				} else if isLatinWordOrNumber(lastRep) && isASCIIRightEdge(right) {
					needRightSpace = true
				}
			}
		}
	}

	if needLeftSpace {
		replacement = " " + replacement
	}
	if needRightSpace {
		replacement = replacement + " "
	}
	return replacement
}

// OpenVoiceSettings routes speech-permission denials to native app settings
// and microphone denials to Kong's microphone permission guide.
func (c *Controller) OpenVoiceSettings(code ErrorCode) {
	if c == nil || c.host == nil {
		return
	}
	if code == ErrSpeechDenied {
		factory := c.DictationServiceFactory
		if factory == nil {
			factory = mobilevoice.NewService
		}
		if svc, err := factory(); err == nil && svc != nil {
			openErr := svc.OpenAppSettings()
			_ = svc.Close()
			if openErr == nil {
				return
			}
		}
	}
	c.OpenMicSettings()
}

func (c *Controller) voiceDraftOwnerKey(blockID string) string {
	if c == nil || c.host == nil || blockID == "" {
		return ""
	}
	return c.host.VoiceDraftOwnerKey(blockID)
}

func (c *Controller) captureVoiceDraftSnapshot(blockID string) DraftSnapshot {
	if c == nil || c.host == nil {
		return DraftSnapshot{BlockID: blockID}
	}
	return c.host.VoiceDraftSnapshot(blockID)
}

func (c *Controller) voiceDictationTempWAVPath(blockID string) string {
	stateDir := ""
	if c != nil && c.host != nil {
		stateDir = c.host.StateDir()
	}
	dir := filepath.Join(stateDir, "voice-dictation")
	seq := c.tempFileSeq.Add(1)
	return filepath.Join(dir, fmt.Sprintf("dictate-%s-%d-%d.wav", kit.SanitizeOwnerKey(blockID), time.Now().UnixNano(), seq))
}

func (c *Controller) clearRetryVoiceRecording() {
	if c == nil {
		return
	}
	if p := c.Dictation.RetryWAVPath; p != "" {
		_ = os.Remove(p)
	}
	c.Dictation.RetryWAVPath = ""
	c.Dictation.retryLocale = ""
	c.Dictation.retryOwnerKey = ""
	c.Dictation.retryBlockID = ""
}

func (c *Controller) setVoiceDictationError(blockID string, gen uint64, code ErrorCode, action ErrorAction, detail string) {
	if c == nil || c.Dictation.ReqGeneration != gen {
		return
	}
	retryPath := c.Dictation.RetryWAVPath
	retryLocale := c.Dictation.retryLocale
	retryOwner := c.Dictation.retryOwnerKey
	retryBlock := c.Dictation.retryBlockID

	next := c.Dictation.resetPreservingPrefs(gen)
	next.BlockID = blockID
	next.Phase = PhaseError
	next.ErrorCode = code
	next.ErrorAction = action
	next.ErrorDetail = strings.TrimSpace(detail)
	next.RetryWAVPath = retryPath
	next.retryLocale = retryLocale
	next.retryOwnerKey = retryOwner
	next.retryBlockID = retryBlock
	c.Dictation = next
	c.invalidateWindows()
}

// DismissVoiceError clears a surfaced dictation error and deletes any retained retry WAV.
func (c *Controller) DismissVoiceError(blockID string) {
	if c == nil || c.Dictation.Phase != PhaseError {
		return
	}
	if blockID != "" && c.Dictation.BlockID != blockID {
		return
	}
	c.clearRetryVoiceRecording()
	c.Dictation.cancelGuide()
	c.Dictation = c.Dictation.resetPreservingPrefs(c.Dictation.ReqGeneration + 1)
	c.invalidateWindows()
}

// StartVoiceDictation starts speech-to-text dictation on blockID, or retries a
// retained WAV transcription when matching the same owner session.
func (c *Controller) StartVoiceDictation(blockID string) {
	if c == nil || c.host == nil || blockID == "" || !c.DictationSupported() {
		return
	}
	if c.Dictation.RetryWAVPath != "" {
		curOwner := c.voiceDraftOwnerKey(blockID)
		if c.Dictation.retryBlockID == blockID && c.Dictation.retryOwnerKey == curOwner {
			if _, statErr := os.Stat(c.Dictation.RetryWAVPath); statErr == nil {
				c.retryVoiceTranscription(blockID)
				return
			}
		}
		c.clearRetryVoiceRecording()
	}

	if c.Dictation.Recorder != nil {
		c.CancelVoiceRecord(c.Dictation.BlockID)
	}
	if c.IsDictating("") {
		c.CancelVoiceDictation(c.Dictation.BlockID)
	}

	c.host.ClearMicDenied(blockID)
	c.StopAudioPlayback()

	snapshot := c.captureVoiceDraftSnapshot(blockID)
	gen := c.Dictation.ReqGeneration + 1
	ctx, cancel := context.WithCancel(context.Background())

	c.Dictation.cancelGuide()
	next := c.Dictation.resetPreservingPrefs(gen)
	next.BlockID = blockID
	next.Phase = PhasePreparing
	next.dictationCancel = cancel
	next.dictationSnapshot = snapshot
	c.Dictation = next
	c.invalidateWindows()

	if c.DictationServiceFactory != nil {
		c.startVoiceDictationPrepared(blockID, gen, ctx, c.DictationServiceFactory)
		return
	}

	st, err := permissionflow.Check(permissionflow.Microphone)
	if err != nil || st == permissionflow.Denied {
		detail := ""
		if err != nil {
			detail = err.Error()
		}
		cancel()
		c.setVoiceDictationError(blockID, gen, ErrMicDenied, ErrActionSettings, detail)
		return
	}
	if st == permissionflow.Granted {
		c.startVoiceDictationPrepared(blockID, gen, ctx, mobilevoice.NewService)
		return
	}

	go func() {
		res, reqErr := permissionflow.Request(context.Background(), permissionflow.Microphone)
		c.runOnMain(func() {
			if c.Dictation.ReqGeneration != gen || ctx.Err() != nil {
				return
			}
			if reqErr == nil && res == permissionflow.Granted {
				c.startVoiceDictationPrepared(blockID, gen, ctx, mobilevoice.NewService)
				return
			}
			detail := ""
			if reqErr != nil {
				detail = reqErr.Error()
			}
			cancel()
			c.setVoiceDictationError(blockID, gen, ErrMicDenied, ErrActionSettings, detail)
		})
	}()
}
