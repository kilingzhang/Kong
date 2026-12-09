package kongproto

import (
	"fmt"
	"sync/atomic"
)

// A transport error reads as a sentence: which device did not answer and,
// while the link was up, the road it took with that road's delay, such as
// "dev-remote did not answer in time (Relay · 2.7 s)". The code stays on the
// error for programs and journals, and Detail spells it out for logs.

var transportWords atomic.Pointer[func(*APIError) string]

// SetTransportWords sets the words transport errors read in: the app sets
// its language's. A function that returns "" leaves the sentence to
// English; nil restores English.
func SetTransportWords(fn func(*APIError) string) {
	if fn == nil {
		transportWords.Store(nil)
		return
	}
	transportWords.Store(&fn)
}

// TransportText is the sentence of a transport error.
func TransportText(e *APIError) string {
	if fn := transportWords.Load(); fn != nil {
		if s := (*fn)(e); s != "" {
			return s
		}
	}
	return englishTransportText(e)
}

// DelayText is a delay as people read it: "160 ms" below a second, "2.7 s"
// from one.
func DelayText(ms int64) string {
	if ms < 1000 {
		return fmt.Sprintf("%d ms", ms)
	}
	return fmt.Sprintf("%.1f s", float64(ms)/1000)
}

// PauseSeconds is how many whole seconds a pause of ms lasts, at least 1.
func PauseSeconds(ms int64) int64 {
	return max(1, (ms+999)/1000)
}

func englishTransportText(e *APIError) string {
	start, mid := e.Device, e.Device
	if e.Device == "" {
		start, mid = "The other device", "the other device"
	}
	road := englishRoadName(e.Road)
	if road != "" && e.RoadMs > 0 {
		road += " · " + DelayText(e.RoadMs)
	}
	withRoad := func(s string) string {
		if road == "" {
			return s
		}
		return s + " (" + road + ")"
	}
	switch e.Code {
	case ErrCodeDeadlineExceeded:
		return withRoad(start + " did not answer in time")
	case ErrCodeStalled:
		return withRoad("The reply from " + mid + " stopped arriving")
	case ErrCodeOverloaded:
		if e.Paused {
			return fmt.Sprintf("Calls to %s are paused for %d s", mid, PauseSeconds(e.RetryAfterMs))
		}
		return start + " is busy; try again in a moment"
	case ErrCodeLinkLost:
		return "The connection to " + mid + " was lost"
	case ErrCodeRestarting:
		return start + " is restarting"
	case ErrCodeCancelled:
		return "The request was cancelled"
	case ErrCodeUnsupportedByPeer:
		return start + " needs a newer Kong for this"
	case ErrCodeUpdateRequired:
		return start + " and this device run Kong versions that cannot connect; update the older one"
	}
	return e.Detail()
}

// englishRoadName names a link's path; a link on the same machine has no
// road worth naming.
func englishRoadName(path string) string {
	switch path {
	case "lan":
		return "LAN Direct"
	case "direct":
		return "Internet Direct"
	case "tailnet":
		return "Tailscale"
	case "relay":
		return "Relay"
	case "ssh":
		return "SSH"
	}
	return ""
}
