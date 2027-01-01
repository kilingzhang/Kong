package remotedesktop

import (
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// Opening the screen of a computer that sleeps wakes it, says so, and says it
// plainly when the computer stays asleep.
func TestOpeningASleepingComputerWakesIt(t *testing.T) {
	r, h := newTestController(t)
	h.desktop, h.phone = false, true
	rec := kongproto.HostRecord{ID: "pc", HostID: "pc-host", Label: "Studio PC", RemoteDesktopMode: kongproto.RemoteDesktopModeKong}
	h.hosts = []kongproto.HostRecord{rec}
	h.conns["pc"] = HostConnInfo{LastSeenMs: time.Now().Add(-2 * time.Hour).UnixMilli()}
	r.startRemoteDesktopHostSession(rec, false, "", "", false)
	if !slices.Equal(h.woken, []string{"pc"}) {
		t.Fatalf("opening it woke %v, want pc", h.woken)
	}

	// The rest needs no connection.
	r, h = newTestController(t)
	h.desktop, h.phone, h.hosts = false, true, []kongproto.HostRecord{rec}
	st := r.remoteDesktopState()
	st.open, st.gen, st.recordID, st.label, st.phase = true, 1, "pc", rec.Label, remoteDesktopConnecting
	tx := locales.In("en")
	tt := ui.NewTester(func(c *ui.Context) { r.remoteDesktopDialog(c, kit.Colors(true)) }, 393, 852)
	for _, s := range []struct {
		conn  HostConnInfo
		want  string
		again bool
	}{
		{conn: HostConnInfo{LastSeenMs: time.Now().Add(-2 * time.Hour).UnixMilli()}, want: tx.RemoteDesktopStageOfflineSeen(tx.RemoteLastSeenHoursFmt(2))},
		{conn: HostConnInfo{}, want: tx.RemoteDesktopStageOffline()},
		{conn: HostConnInfo{Wake: gateway.WakeTrying, Connecting: true}, want: tx.RemoteDesktopStageWaking()},
		{conn: HostConnInfo{Wake: gateway.WakeFailed}, want: tx.DevicesWakeFailedSentence(), again: true},
		{conn: HostConnInfo{Connected: true, Wake: gateway.WakeFailed}, want: tx.RemoteDesktopStageConnecting()},
	} {
		h.conns["pc"] = s.conn
		tt.Frame()
		if !tt.HasText(s.want) || tt.HasText(tx.RemoteDesktopRetry()) != s.again {
			t.Fatalf("%+v: texts %v, want %q and Try again %v", s.conn, tt.Texts(), s.want, s.again)
		}
	}
	h.conns["pc"], h.woken = HostConnInfo{Wake: gateway.WakeFailed}, nil
	tt.Frame()
	if err := tt.Click(tx.RemoteDesktopRetry()); err != nil || !slices.Equal(h.woken, []string{"pc"}) {
		t.Fatalf("Try again woke %v (%v), want pc", h.woken, err)
	}

	// A computer that is there is left alone.
	h.conns["pc"], h.woken = HostConnInfo{Connected: true}, nil
	r.wakeAway(st)
	if len(h.woken) != 0 {
		t.Fatalf("woke %v, which is on", h.woken)
	}
}
