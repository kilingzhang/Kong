package remotedesktop

import (
	"time"

	"kong/internal/client/gateway"
	"kong/internal/ui/kit"
	"kong/locales"
)

// wakeAway wakes the session's computer when it is out of reach: whoever opens
// its screen wants it on.
func (r *Controller) wakeAway(st *remoteDesktopState) {
	if conn, ok := r.host.HostConnSnapshot(st.recordID); ok && !conn.Connected {
		r.host.WakeHost(st.recordID)
	}
}

// hostAwayText says that a computer is out of reach and what Kong does about
// it, or "" for one that is not.
func hostAwayText(tx locales.Messages, conn HostConnInfo) string {
	switch {
	case conn.Connected:
		return ""
	case conn.Wake == gateway.WakeTrying:
		return tx.RemoteDesktopStageWaking()
	case conn.Wake == gateway.WakeFailed:
		return tx.DevicesWakeFailedSentence()
	case conn.Connecting:
		return ""
	case conn.LastSeenMs > 0:
		return tx.RemoteDesktopStageOfflineSeen(kit.LastSeenStamp(tx, time.Now(), conn.LastSeenMs))
	}
	return tx.RemoteDesktopStageOffline()
}
