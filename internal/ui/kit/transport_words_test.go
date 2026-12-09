package kit

import (
	"strings"
	"testing"
	"time"

	"kong/internal/kongproto"
	"kong/locales"
)

// TestTransportErrorTextReadsAsSentences checks that a transport error
// reads as a sentence with the device, road and delay in each language,
// and never as its code and status.
func TestTransportErrorTextReadsAsSentences(t *testing.T) {
	paused := kongproto.ErrOverloaded("paused", 10*time.Second)
	paused.Paused, paused.Device = true, "dev-remote"
	cases := []struct {
		e      *kongproto.APIError
		en, zh string
	}{
		{&kongproto.APIError{Code: kongproto.ErrCodeDeadlineExceeded, Status: 504, Device: "dev-remote", Road: "relay", RoadMs: 2700},
			"dev-remote did not answer in time (Relay · 2.7 s)", "dev-remote 没有及时回应（中继 · 2.7 s）"},
		{&kongproto.APIError{Code: kongproto.ErrCodeStalled, Status: 504, Device: "dev-remote"},
			"The reply from dev-remote stopped arriving", "dev-remote 的回复中途停了"},
		{paused, "Calls to dev-remote are paused for 10 s", "对 dev-remote 的调用暂停 10 秒"},
		{&kongproto.APIError{Code: kongproto.ErrCodeDeadlineExceeded, Status: 504, Road: "local"},
			"The other device did not answer in time", "对方设备 没有及时回应"},
	}
	for _, tc := range cases {
		if got := transportErrorText(locales.In("en"), tc.e); got != tc.en {
			t.Errorf("en %s: got %q, want %q", tc.e.Code, got, tc.en)
		}
		if got := transportErrorText(locales.In("zh-Hans"), tc.e); got != tc.zh {
			t.Errorf("zh %s: got %q, want %q", tc.e.Code, got, tc.zh)
		}
	}
	for _, code := range []string{
		kongproto.ErrCodeDeadlineExceeded, kongproto.ErrCodeStalled, kongproto.ErrCodeCancelled, kongproto.ErrCodeLinkLost,
		kongproto.ErrCodeRestarting, kongproto.ErrCodeOverloaded, kongproto.ErrCodeUnsupportedByPeer, kongproto.ErrCodeUpdateRequired,
	} {
		e := &kongproto.APIError{Code: code, Status: 503, Message: "detail", Device: "game"}
		for _, loc := range []string{"en", "zh-Hans"} {
			got := transportErrorText(locales.In(loc), e)
			if got == "" || strings.Contains(got, "503") || strings.Contains(code, "_") && strings.Contains(got, code) {
				t.Errorf("%s %s reads %q", loc, code, got)
			}
		}
	}
}
