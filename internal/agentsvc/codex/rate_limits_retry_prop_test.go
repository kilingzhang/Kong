//go:build !ios && !android

package codex

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// Real-world shapes of the two classes the classifier separates.
var (
	transientRateLimitErrors = []string{
		"error sending request for url (https://chatgpt.com/backend-api/wham/usage)",
		"read tcp 10.0.0.2:51234->1.2.3.4:443: connection reset by peer",
		"dial tcp 1.2.3.4:443: connect: connection refused",
		"write: broken pipe", "unexpected EOF", "net/http: TLS handshake timeout",
		"request timed out", "upstream returned HTTP 503", "status 504 gateway timeout",
	}
	authRateLimitErrors = []string{
		"authentication required", "HTTP 401 Unauthorized", "403 Forbidden",
		"invalid_token: token expired", "method not found: account/rateLimits/read",
	}
)

func rateLimitMessage() *rapid.Generator[string] {
	return rapid.Custom(func(t *rapid.T) string {
		parts := []string{rapid.StringOf(rapid.SampledFrom([]rune("abc :/-"))).Draw(t, "filler")}
		if rapid.Bool().Draw(t, "transient") {
			parts = append(parts, rapid.SampledFrom(transientRateLimitErrors).Draw(t, "transientMsg"))
		}
		if rapid.Bool().Draw(t, "auth") {
			parts = append(parts, rapid.SampledFrom(authRateLimitErrors).Draw(t, "authMsg"))
		}
		parts = rapid.Permutation(parts).Draw(t, "order")
		return strings.Join(parts, ": ")
	})
}

// TestProp_RateLimitRetryClassification is the rule behind 26a597eb: a failed
// Codex rate-limit read is retried once only when the failure is a transient
// transport problem. Checked as relations rather than a copy of the lists:
//   - every known transport failure is transient, every auth failure is not;
//   - an auth failure anywhere in the message wins over transport words;
//   - letter case and wrapping with %w under a neutral prefix change nothing;
//   - anything that wraps context.Canceled is never retried.
func TestProp_RateLimitRetryClassification(t *testing.T) {
	for _, msg := range transientRateLimitErrors {
		if !isTransientRateLimitsError(errors.New(msg)) {
			t.Errorf("%q should be retried", msg)
		}
	}
	for _, msg := range authRateLimitErrors {
		if isTransientRateLimitsError(errors.New(msg)) {
			t.Errorf("%q must not be retried", msg)
		}
	}
	rapid.Check(t, func(rt *rapid.T) {
		msg := rateLimitMessage().Draw(rt, "msg")
		err := errors.New(msg)
		got := isTransientRateLimitsError(err)
		auth := rapid.SampledFrom(authRateLimitErrors).Draw(rt, "extraAuth")
		if isTransientRateLimitsError(errors.New(msg + ": " + auth)) {
			rt.Fatalf("%q with auth failure %q classified as transient", msg, auth)
		}
		if isTransientRateLimitsError(errors.New(strings.ToUpper(msg))) != got || isTransientRateLimitsError(errors.New(strings.ToLower(msg))) != got {
			rt.Fatalf("classification of %q depends on letter case", msg)
		}
		if isTransientRateLimitsError(fmt.Errorf("probe rate limits: %w", err)) != got {
			rt.Fatalf("wrapping %q changed its classification", msg)
		}
		if canceled := fmt.Errorf("%s: %w", msg, context.Canceled); isTransientRateLimitsError(canceled) {
			rt.Fatalf("canceled request %q classified as transient", canceled)
		}
	})
}
