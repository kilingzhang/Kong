//go:build !ios && !android

package agentsvc

import (
	"kong/internal/agentproto"
	"net/http"
	"strings"
)

// maxBotWebhookText caps how much of a request a run is told about.
const maxBotWebhookText = 64 * 1024

// TriggerBotWebhook starts the routine a webhook request names. found is
// false when no bot routine has this address, so the request may be for a
// scheduled task. status is the HTTP status to answer with.
func (s *Service) TriggerBotWebhook(hookID, key string, req WebhookRequest) (status int, found bool) {
	if s == nil || s.bots == nil {
		return 0, false
	}
	m := s.bots
	m.mu.Lock()
	r := m.routines[strings.TrimSpace(hookID)]
	if r == nil || !r.hasWebhook() {
		m.mu.Unlock()
		return 0, false
	}
	ok := r.WebhookKey != "" && ConstantTimeTokenEquals(key, r.WebhookKey)
	enabled, id, filter := r.Routine.Enabled, r.Routine.ID, ""
	for _, t := range r.Routine.Triggers {
		if t.Type == agentproto.BotTriggerWebhook {
			filter = t.Filter
		}
	}
	m.mu.Unlock()
	switch {
	case !ok:
		return http.StatusUnauthorized, true
	case !enabled:
		return http.StatusConflict, true
	}
	text := agentproto.TruncateUTF8Bytes(formatWebhookRequest(req), maxBotWebhookText)
	start := func() error {
		said := "A request came in on its webhook:\n\n" + text + "\n"
		if filter != "" {
			said += "\n  The trigger only wants: " + filter + ". If this is not that, end quietly."
		}
		return s.startBotRun(id, botRunCause{kind: agentproto.BotTriggerWebhook, text: said, outside: true})
	}
	if filter != "" {
		// Judging the filter takes a moment, so the sender does not wait for it.
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			if s.passesBotFilter(filter, text) {
				_ = start()
			}
		}()
		return http.StatusAccepted, true
	}
	if err := start(); err != nil {
		return http.StatusTooManyRequests, true
	}
	return http.StatusAccepted, true
}
