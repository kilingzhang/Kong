package main

import (
	"context"
	"fmt"
	"github.com/egoist/mygo/plugins/permissionflow"
	"kong/internal/mobilevoice"
	"kong/locales"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	voiceToolbarFlipDuration = 220 * time.Millisecond
	voicePillMorphDuration   = 220 * time.Millisecond
	voiceWatchdogInterval    = 120 * time.Millisecond
)

// MARK: - Capabilities & Phase Queries

func (a *app) agentVoiceDictationSupported() bool {
	if a == nil {
		return false
	}
	if a.agent.mediaModals.voice.dictationServiceFactory != nil {
		return true
	}
	return !a.isDesktopPlatform()
}

func (a *app) agentVoiceDictationPhase(blockID string) agentVoicePhase {
	if a == nil {
		return voicePhaseIdle
	}
	ph := a.agent.mediaModals.voice.phase
	if ph == "" || ph == voicePhaseIdle {
		return voicePhaseIdle
	}
	if blockID != "" && a.agent.mediaModals.voice.blockID != blockID {
		return voicePhaseIdle
	}
	return ph
}

func (a *app) agentVoiceIsDictating(blockID string) bool {
	switch a.agentVoiceDictationPhase(blockID) {
	case voicePhasePreparing, voicePhaseRecording, voicePhaseTranscribing:
		return true
	default:
		return false
	}
}

func (a *app) agentVoiceBlocksSubmission(blockID string) bool {
	return a.agentVoiceIsDictating(blockID) || a.agentVoiceIsRecording(blockID)
}

func (a *app) agentVoiceIsActive(blockID string) bool {
	return a.agentVoiceIsRecording(blockID) || a.agentVoiceIsDictating(blockID)
}

func (a *app) agentVoiceHasError(blockID string) bool {
	return a.agentVoiceDictationPhase(blockID) == voicePhaseError
}

// agentMobileVoiceLabel returns the accessible label for the mobile composer
// microphone button (single-purpose speech-to-text dictation).
func (a *app) agentMobileVoiceLabel(tx locales.Messages) string {
	if a != nil && a.agentVoiceDictationSupported() {
		return tx.AgentVoiceDictate()
	}
	return tx.AgentVoiceRecord()
}

// agentToggleMobileVoice handles the mobile composer microphone action.
// Mobile mic is single-purpose dictation (raw voice notes live in the '+' sheet).
func (a *app) agentToggleMobileVoice(blockID string) {
	if a == nil || blockID == "" {
		return
	}
	if a.agentVoiceDictationSupported() {
		a.agentToggleVoiceDictation(blockID)
		return
	}
	a.agentToggleVoiceRecord(blockID)
}

func (a *app) agentToggleVoiceDictation(blockID string) {
	if a == nil || blockID == "" {
		return
	}
	switch a.agentVoiceDictationPhase(blockID) {
	case voicePhaseRecording:
		a.agentFinishVoiceDictation(blockID)
	case voicePhasePreparing, voicePhaseTranscribing:
		// Already starting or transcribing — ignore duplicate taps on mic button.
	default:
		a.agentStartVoiceDictation(blockID)
	}
}

// MARK: - Draft-Safe Cursor Insertion & Smart CJK/Latin Spacing

type voiceCommitKind int

const (
	voiceCommitOK voiceCommitKind = iota
	voiceCommitEmpty
	voiceCommitStale
)

type voiceCommitResult struct {
	kind       voiceCommitKind
	text       string
	startRune  int
	endRune    int
	insertion  string
	cursorRune int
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

// mapRunePosition maps a rune index in `before` onto `current`, preserving any
// external edit (paste / citation insertion) made while voice input was running.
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

// resolveVoiceTranscriptCommit merges a finalized transcript into the live draft
// at the captured caret/selection without clobbering concurrent external edits,
// and applies locale/script-aware boundary spacing (never inserting stray spaces
// between Chinese/Japanese phrases while keeping English word boundaries clean).
func resolveVoiceTranscriptCommit(
	captured voiceDraftSnapshot,
	currentOwnerKey string,
	currentText string,
	transcript string,
	locale string,
) voiceCommitResult {
	if currentOwnerKey == "" || currentOwnerKey != captured.ownerKey {
		return voiceCommitResult{kind: voiceCommitStale}
	}
	replacement := strings.TrimSpace(transcript)
	if replacement == "" {
		return voiceCommitResult{kind: voiceCommitEmpty}
	}

	curRunes := []rune(currentText)
	capRunes := []rune(captured.text)
	capStart := max(0, min(captured.selStart, len(capRunes)))
	capEnd := max(capStart, min(captured.selEnd, len(capRunes)))

	unchanged := currentText == captured.text
	var start, end int
	if unchanged {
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

	repRunes := []rune(replacement)
	lang := voiceLocaleLanguage(locale)
	spacelessLocale := voiceSpacelessLanguages[lang]

	if start == end && len(repRunes) > 0 {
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
	}

	insRunes := []rune(replacement)
	out := make([]rune, 0, len(curRunes)-(end-start)+len(insRunes))
	out = append(out, curRunes[:start]...)
	out = append(out, insRunes...)
	out = append(out, curRunes[end:]...)

	return voiceCommitResult{
		kind:       voiceCommitOK,
		text:       string(out),
		startRune:  start,
		endRune:    end,
		insertion:  replacement,
		cursorRune: start + len(insRunes),
	}
}

// collectVoiceContextualTerms extracts up to 48 high-signal in-memory coding
// vocabulary terms (project name, branch, mentioned/attached filenames, skills,
// and CamelCase/snake_case/file identifiers from title and draft) to boost
// on-device Apple SpeechAnalyzer / SFSpeechRecognizer accuracy with zero I/O.
func (a *app) collectVoiceContextualTerms(blockID string) []string {
	if a == nil || blockID == "" {
		return nil
	}
	const maxTerms = 48
	out := make([]string, 0, 16)
	seen := make(map[string]bool, 32)
	add := func(raw string) {
		if len(out) >= maxTerms {
			return
		}
		term := strings.TrimSpace(raw)
		term = strings.Trim(term, "`'\"()[]{}<>.,;:!?")
		if len(term) < 2 || len(term) > 64 {
			return
		}
		key := strings.ToLower(term)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, term)
	}
	extractCodeTokens := func(text string) {
		if text == "" || len(out) >= maxTerms {
			return
		}
		fields := strings.FieldsFunc(text, func(r rune) bool {
			return unicode.IsSpace(r) || strings.ContainsRune(",;()[]{}<>\"'`!?，。；、（）【】", r)
		})
		for _, tok := range fields {
			if len(out) >= maxTerms {
				return
			}
			clean := strings.Trim(tok, ".:/\\-_")
			if len(clean) < 3 || len(clean) > 64 {
				continue
			}
			hasDot := strings.ContainsRune(clean, '.')
			hasUnderscore := strings.ContainsRune(clean, '_')
			hasSlash := strings.ContainsRune(clean, '/')
			hasInnerUpper := false
			for i, r := range clean {
				if i > 0 && unicode.IsUpper(r) && unicode.Is(unicode.Latin, r) {
					hasInnerUpper = true
					break
				}
			}
			if hasSlash {
				add(filepath.Base(clean))
				continue
			}
			if hasDot || hasUnderscore || hasInnerUpper {
				add(clean)
			}
		}
	}

	blk := a.ensureLayout().Blocks[blockID]
	if blk != nil {
		if proj, ok := a.agentPaneProject(blk); ok {
			add(proj.Name)
			if proj.RootPath != "" {
				add(filepath.Base(proj.RootPath))
			}
			if branch, isRepo := a.agentGitBranchForProject(proj); isRepo {
				add(branch)
			}
		}
		if blk.SessionID != "" {
			if sess, ok := a.agentFindSession(blk.SessionID); ok {
				extractCodeTokens(sess.Title)
			}
		}
	}
	if pv := a.agent.panes[blockID]; pv != nil {
		for _, m := range pv.mentions {
			add(m.Name)
			if m.Path != "" {
				add(filepath.Base(m.Path))
			}
		}
		for _, att := range pv.attachments {
			add(filepath.Base(att))
		}
		for _, sk := range pv.selectedSkills {
			add(sk.Name)
		}
		extractCodeTokens(pv.draft)
	}
	return out
}

func (a *app) agentOpenVoiceSettings(code agentVoiceErrorCode) {
	if a == nil {
		return
	}
	if code == voiceErrSpeechDenied {
		factory := a.agent.mediaModals.voice.dictationServiceFactory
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
	a.agentOpenMicSettings()
}

// MARK: - State Machine Lifecycle

func (a *app) voiceDraftOwnerKey(blockID string) string {
	if a == nil || blockID == "" {
		return ""
	}
	if blk := a.ensureLayout().Blocks[blockID]; blk != nil && blk.SessionID != "" {
		return blockID + ":" + blk.SessionID
	}
	return blockID + ":draft"
}

func (a *app) captureVoiceDraftSnapshot(blockID string) voiceDraftSnapshot {
	pv := a.agent.ensurePaneView(blockID)
	nRunes := utf8.RuneCountInString(pv.draft)
	selStart, selEnd := nRunes, nRunes
	if pv.triggerUI.composerSelTracked {
		selStart = max(0, min(pv.triggerUI.composerSelStart, nRunes))
		selEnd = max(selStart, min(pv.triggerUI.composerSelEnd, nRunes))
	}
	return voiceDraftSnapshot{
		blockID:  blockID,
		ownerKey: a.voiceDraftOwnerKey(blockID),
		text:     pv.draft,
		selStart: selStart,
		selEnd:   selEnd,
	}
}

func (a *app) voiceDictationTempWAVPath(blockID string) string {
	dir := filepath.Join(a.agentStateDir(), "voice-dictation")
	seq := agentTempFileSeq.Add(1)
	return filepath.Join(dir, fmt.Sprintf("dictate-%s-%d-%d.wav", sanitizeAgentPastedOwnerKey(blockID), time.Now().UnixNano(), seq))
}

func (a *app) clearRetryVoiceRecording() {
	if a == nil {
		return
	}
	if p := a.agent.mediaModals.voice.retryWAVPath; p != "" {
		_ = os.Remove(p)
	}
	a.agent.mediaModals.voice.retryWAVPath = ""
	a.agent.mediaModals.voice.retryLocale = ""
	a.agent.mediaModals.voice.retryOwnerKey = ""
	a.agent.mediaModals.voice.retryBlockID = ""
}

func (a *app) setVoiceDictationError(blockID string, gen uint64, code agentVoiceErrorCode, action agentVoiceErrorAction, detail string) {
	if a == nil || a.agent.mediaModals.voice.reqGeneration != gen {
		return
	}
	retryPath := a.agent.mediaModals.voice.retryWAVPath
	retryLocale := a.agent.mediaModals.voice.retryLocale
	retryOwner := a.agent.mediaModals.voice.retryOwnerKey
	retryBlock := a.agent.mediaModals.voice.retryBlockID

	next := a.agent.mediaModals.voice.resetPreservingPrefs(gen)
	next.blockID = blockID
	next.phase = voicePhaseError
	next.errorCode = code
	next.errorAction = action
	next.errorDetail = strings.TrimSpace(detail)
	next.retryWAVPath = retryPath
	next.retryLocale = retryLocale
	next.retryOwnerKey = retryOwner
	next.retryBlockID = retryBlock
	a.agent.mediaModals.voice = next
	a.agentInvalidateWindows()
}

func (a *app) agentDismissVoiceError(blockID string) {
	if a == nil {
		return
	}
	if a.agent.mediaModals.voice.phase != voicePhaseError {
		return
	}
	if blockID != "" && a.agent.mediaModals.voice.blockID != blockID {
		return
	}
	a.clearRetryVoiceRecording()
	a.agent.mediaModals.voice.cancelGuide()
	a.agent.mediaModals.voice = a.agent.mediaModals.voice.resetPreservingPrefs(a.agent.mediaModals.voice.reqGeneration + 1)
	a.agentInvalidateWindows()
}

func (a *app) agentStartVoiceDictation(blockID string) {
	if a == nil || blockID == "" || !a.agentVoiceDictationSupported() {
		return
	}
	// If we retained a failed recording for the exact same block/session, retry
	// transcribing it immediately instead of forcing the user to re-speak.
	if a.agent.mediaModals.voice.retryWAVPath != "" {
		curOwner := a.voiceDraftOwnerKey(blockID)
		if a.agent.mediaModals.voice.retryBlockID == blockID && a.agent.mediaModals.voice.retryOwnerKey == curOwner {
			if _, statErr := os.Stat(a.agent.mediaModals.voice.retryWAVPath); statErr == nil {
				a.agentRetryVoiceTranscription(blockID)
				return
			}
		}
		a.clearRetryVoiceRecording()
	}

	// Recording and dictation share the microphone exclusively.
	if a.agent.mediaModals.voice.recorder != nil {
		a.agentCancelVoiceRecord(a.agent.mediaModals.voice.blockID)
	}
	if a.agentVoiceIsDictating("") {
		a.agentCancelVoiceDictation(a.agent.mediaModals.voice.blockID)
	}

	pv := a.agent.ensurePaneView(blockID)
	pv.triggerUI.micDenied = false
	pv.triggerUI.micDeniedMsg = ""
	a.agentStopAudioPlayback()

	snapshot := a.captureVoiceDraftSnapshot(blockID)
	gen := a.agent.mediaModals.voice.reqGeneration + 1
	ctx, cancel := context.WithCancel(context.Background())

	a.agent.mediaModals.voice.cancelGuide()
	next := a.agent.mediaModals.voice.resetPreservingPrefs(gen)
	next.blockID = blockID
	next.phase = voicePhasePreparing
	next.dictationCancel = cancel
	next.dictationSnapshot = snapshot
	a.agent.mediaModals.voice = next
	a.agentInvalidateWindows()

	// Test factory bypasses OS permissionflow for deterministic headless testing.
	if a.agent.mediaModals.voice.dictationServiceFactory != nil {
		a.agentStartVoiceDictationPrepared(blockID, gen, ctx, a.agent.mediaModals.voice.dictationServiceFactory)
		return
	}

	st, err := permissionflow.Check(permissionflow.Microphone)
	if err != nil || st == permissionflow.Denied {
		detail := ""
		if err != nil {
			detail = err.Error()
		}
		cancel()
		a.setVoiceDictationError(blockID, gen, voiceErrMicDenied, voiceErrActionSettings, detail)
		return
	}
	if st == permissionflow.Granted {
		a.agentStartVoiceDictationPrepared(blockID, gen, ctx, mobilevoice.NewService)
		return
	}

	go func() {
		res, reqErr := permissionflow.Request(context.Background(), permissionflow.Microphone)
		a.agentRunOnMain(func() {
			if a.agent.mediaModals.voice.reqGeneration != gen || ctx.Err() != nil {
				return
			}
			if reqErr == nil && res == permissionflow.Granted {
				a.agentStartVoiceDictationPrepared(blockID, gen, ctx, mobilevoice.NewService)
				return
			}
			detail := ""
			if reqErr != nil {
				detail = reqErr.Error()
			}
			cancel()
			a.setVoiceDictationError(blockID, gen, voiceErrMicDenied, voiceErrActionSettings, detail)
		})
	}()
}
