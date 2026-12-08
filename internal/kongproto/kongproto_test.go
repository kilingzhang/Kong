package kongproto

import "testing"

func TestAPIErrorFormatting(t *testing.T) {
	err := NewAPIError(ErrCodeRefused, 403, "local unix required")
	if got := err.Error(); got != "refused (403): local unix required" {
		t.Fatalf("unexpected error string: %q", got)
	}
	var nilErr *APIError
	if nilErr.Error() != "" {
		t.Fatalf("expected empty string for nil APIError")
	}
}
