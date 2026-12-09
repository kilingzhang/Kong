package kongproto

import (
	"strings"
	"testing"
	"time"
)

// TestTransportErrorsReadAsSentences checks the English sentence of each
// transport error and that the code stays in Detail, not in Error.
func TestTransportErrorsReadAsSentences(t *testing.T) {
	paused := ErrOverloaded("paused", 9500*time.Millisecond)
	paused.Paused, paused.Device = true, "dev-remote"
	cases := []struct {
		e    *APIError
		want string
	}{
		{&APIError{Code: ErrCodeDeadlineExceeded, Status: 504, Device: "dev-remote", Road: "relay", RoadMs: 2700},
			"dev-remote did not answer in time (Relay · 2.7 s)"},
		{&APIError{Code: ErrCodeDeadlineExceeded, Status: 504, Road: "lan", RoadMs: 4},
			"The other device did not answer in time (LAN Direct · 4 ms)"},
		{&APIError{Code: ErrCodeStalled, Status: 504, Device: "dev-remote"}, "The reply from dev-remote stopped arriving"},
		{paused, "Calls to dev-remote are paused for 10 s"},
		{&APIError{Code: ErrCodeLinkLost, Status: 502, Device: "game"}, "The connection to game was lost"},
	}
	for _, tc := range cases {
		if got := tc.e.Error(); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.e.Code, got, tc.want)
		}
	}
	for _, code := range []string{
		ErrCodeDeadlineExceeded, ErrCodeStalled, ErrCodeCancelled, ErrCodeLinkLost,
		ErrCodeRestarting, ErrCodeOverloaded, ErrCodeUnsupportedByPeer, ErrCodeUpdateRequired,
	} {
		e := &APIError{Code: code, Status: 503, Message: "detail"}
		if got := e.Error(); bareCode(got, code) {
			t.Errorf("%s reads %q", code, got)
		}
		if got := e.Text(); got != e.Error() {
			t.Errorf("%s Text %q differs from Error %q", code, got, e.Error())
		}
		if !strings.Contains(e.Detail(), code) {
			t.Errorf("%s Detail %q lost the code", code, e.Detail())
		}
	}
	other := NewAPIError(ErrCodeNotFound, 404, "no such session")
	if other.Error() != "not_found (404): no such session" || other.Text() != "no such session" {
		t.Errorf("a handler error reads %q / %q", other.Error(), other.Text())
	}
}

// TestSetTransportWordsReplacesEnglish checks that installed words win and
// that a function returning "" falls back to English.
func TestSetTransportWordsReplacesEnglish(t *testing.T) {
	t.Cleanup(func() { SetTransportWords(nil) })
	e := &APIError{Code: ErrCodeRestarting, Status: 503, Device: "game"}
	SetTransportWords(func(*APIError) string { return "game 正在重启" })
	if got := e.Error(); got != "game 正在重启" {
		t.Fatalf("installed words: got %q", got)
	}
	SetTransportWords(func(*APIError) string { return "" })
	if got := e.Error(); got != "game is restarting" {
		t.Fatalf("empty words: got %q", got)
	}
}

// bareCode reports whether text shows an error the way a program names it:
// its status, or a code with an underscore such as deadline_exceeded.
func bareCode(text, code string) bool {
	return text == "" || strings.Contains(text, "503") || strings.Contains(code, "_") && strings.Contains(text, code)
}
