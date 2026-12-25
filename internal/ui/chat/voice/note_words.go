package voice

import (
	"context"
	"strings"
	"time"
	"unicode"

	"kong/internal/mobilevoice"
)

// noteWordsLimit is how long writing down a note may take. The first time, the
// system may still fetch the language.
const noteWordsLimit = 30 * time.Second

// writeDownNote puts what a finished audio note says into the draft, for an
// agent that cannot listen. The recording is the message: when it cannot be
// written down, it goes out alone and nobody is told off.
func (c *Controller) writeDownNote(blockID, path string) {
	locale, ok := c.host.WritesDownNotes(blockID)
	if !ok {
		return
	}
	factory := c.DictationServiceFactory
	if factory == nil {
		factory = mobilevoice.NewService
	}
	terms := c.host.CollectContextualTerms(blockID)
	snapshot := c.captureVoiceDraftSnapshot(blockID)
	gen := c.Dictation.ReqGeneration + 1
	ctx, cancel := context.WithTimeout(context.Background(), noteWordsLimit)

	next := c.Dictation.resetPreservingPrefs(gen)
	next.BlockID = blockID
	next.Phase = PhaseTranscribing
	next.dictationCancel = cancel
	next.dictationSnapshot = snapshot
	c.Dictation = next

	run := func() {
		words, heard := noteWords(ctx, factory, path, locale, terms)
		cancel()
		c.runOnMain(func() {
			if c.Dictation.ReqGeneration != gen {
				return // cancelled, or another recording began
			}
			c.Dictation = c.Dictation.resetPreservingPrefs(gen + 1)
			now := c.host.VoiceDraftSnapshot(blockID)
			if res := ResolveTranscriptCommit(snapshot, now.OwnerKey, now.Text, words, heard); res.Kind == CommitOK {
				c.host.ApplyTranscribedDraft(DraftCommit{BlockID: blockID, PreText: now.Text, Result: res})
			}
			c.invalidateWindows()
		})
	}
	if c.runtimeReady() || c.DictationAsync {
		go run()
	} else {
		run()
	}
}

// noteWords is what a recording says and the locale it was heard in, no words
// when that cannot be told.
func noteWords(ctx context.Context, factory func() (mobilevoice.Service, error), path, locale string, terms []string) (words, heard string) {
	svc, err := factory()
	if err != nil {
		return "", ""
	}
	defer func() { _ = svc.Close() }()
	if can, err := svc.SpeechAvailable(); err != nil || !can.Available {
		return "", ""
	}
	if may, err := svc.SpeechAuthorized(); err != nil || !may {
		if may, err = svc.RequestSpeechPermission(ctx); err != nil || !may {
			return "", ""
		}
	}
	heard, err = svc.PrepareTranscription(ctx, locale)
	if err != nil && locale != "" {
		heard, err = svc.PrepareTranscription(ctx, "")
	}
	if err != nil {
		return "", ""
	}
	words, err = svc.TranscribeFile(ctx, path, heard, terms)
	// Another language than the one listened for can come back as bare commas.
	if err != nil || ctx.Err() != nil || !strings.ContainsFunc(words, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) {
		return "", heard
	}
	return words, heard
}
