package kit

import (
	"strconv"

	"github.com/egoist/mygo/i18n"

	"kong/internal/kongproto"
	"kong/locales"
)

// TransportErrorText is the sentence of a transport error in the app's
// language, such as "dev-remote did not answer in time (Relay · 2.7 s)".
// The app installs it with kongproto.SetTransportWords, so every screen
// that shows such an error shows the sentence; the code stays on the error.
func TransportErrorText(e *kongproto.APIError) string {
	return transportErrorText(locales.In(i18n.Locale()), e)
}

func transportErrorText(tx locales.Messages, e *kongproto.APIError) string {
	start, mid := e.Device, e.Device
	if e.Device == "" {
		start, mid = tx.NetErrOtherDeviceStart(), tx.NetErrOtherDevice()
	}
	road := ""
	if e.Road != "local" {
		road = LinkSummaryText(tx, e.Road, e.RoadMs, 0)
	}
	switch e.Code {
	case kongproto.ErrCodeDeadlineExceeded:
		if road != "" {
			return tx.NetErrNoAnswerRoadFmt(start, road)
		}
		return tx.NetErrNoAnswerFmt(start)
	case kongproto.ErrCodeStalled:
		if road != "" {
			return tx.NetErrStalledRoadFmt(mid, road)
		}
		return tx.NetErrStalledFmt(mid)
	case kongproto.ErrCodeOverloaded:
		if e.Paused {
			return tx.NetErrPausedFmt(mid, strconv.FormatInt(kongproto.PauseSeconds(e.RetryAfterMs), 10))
		}
		return tx.NetErrBusyFmt(start)
	case kongproto.ErrCodeLinkLost:
		return tx.NetErrLinkLostFmt(mid)
	case kongproto.ErrCodeRestarting:
		return tx.NetErrRestartingFmt(start)
	case kongproto.ErrCodeCancelled:
		return tx.NetErrCancelled()
	case kongproto.ErrCodeUnsupportedByPeer:
		return tx.NetErrNeedsNewerFmt(start)
	case kongproto.ErrCodeUpdateRequired:
		return tx.NetErrVersionMismatchFmt(start)
	}
	return ""
}
