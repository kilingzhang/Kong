package remotedesktop

import (
	"context"
	"fmt"
	"math"
	"strings"

	"kong/internal/kongproto"
	"kong/locales"
)

// MARK: - Desktop Mode WindowSpot & Bring / Put Back (Snug WindowSpot + Desk.bring)

type rdWindowSpotKind int

const (
	rdSpotHidden rdWindowSpotKind = iota
	rdSpotOnThisDisplay
	rdSpotOtherDisplay
	rdSpotFullScreen
)

// rdWindowSpot implements Snug WindowSpot.init(frame:shown:displays:): classifies
// where a window lives relative to the currently streamed display using its center
// point in global display coordinates.
func rdWindowSpot(w kongproto.RemoteHostWindow, displays []kongproto.RemoteHostDisplay, currentDisplayID uint32) (rdWindowSpotKind, string) {
	if w.Minimized || w.Width <= 0 || w.Height <= 0 {
		return rdSpotHidden, ""
	}
	cx := w.X + float64(w.Width)*0.5
	cy := w.Y + float64(w.Height)*0.5
	var host *kongproto.RemoteHostDisplay
	for i := range displays {
		d := &displays[i]
		if d.Width <= 0 || d.Height <= 0 {
			continue
		}
		if cx >= d.X && cx < d.X+float64(d.Width) && cy >= d.Y && cy < d.Y+float64(d.Height) {
			host = d
			break
		}
	}
	if host == nil {
		return rdSpotHidden, ""
	}
	if w.IsOnScreen {
		if currentDisplayID != 0 && host.ID == currentDisplayID {
			return rdSpotOnThisDisplay, host.Name
		}
		return rdSpotOtherDisplay, host.Name
	}
	if math.Abs(w.X-host.X) <= 2 && math.Abs(w.Y-host.Y) <= 2 &&
		math.Abs(float64(w.Width-host.Width)) <= 2 && math.Abs(float64(w.Height-host.Height)) <= 2 {
		return rdSpotFullScreen, host.Name
	}
	return rdSpotHidden, ""
}

func rdWindowSpotLabel(tx locales.Messages, spot rdWindowSpotKind, displayName string) string {
	switch spot {
	case rdSpotOnThisDisplay:
		return tx.RemoteDesktopWindowSpotHere()
	case rdSpotFullScreen:
		return tx.RemoteDesktopWindowSpotFullScreen()
	case rdSpotOtherDisplay:
		if strings.TrimSpace(displayName) != "" {
			return strings.TrimSpace(displayName)
		}
		return tx.RemoteDesktopWindowSpotOther()
	default:
		return tx.RemoteDesktopWindowSpotHidden()
	}
}

// remoteDesktopBringDesktopWindow implements Snug Desk.bring: centers a window
// from another display/Space onto the currently streamed Desktop Mode display
// without resizing or zooming, recording it for one-tap Put Back or disconnect restore.
func (r *Controller) remoteDesktopBringDesktopWindow(win kongproto.RemoteHostWindow, displayID uint32) {
	st := r.remoteDesktopState()
	if st.appStage.desktopBroughtWinIDs == nil {
		st.appStage.desktopBroughtWinIDs = map[uint32]bool{}
	}
	st.appStage.desktopBroughtWinIDs[win.ID] = true
	r.host.InvalidateAllWindows()
	if st.client == nil || win.PID <= 0 || win.ID == 0 {
		return
	}
	client := st.client
	gen := st.gen
	action := "bring"
	if displayID != 0 {
		action = fmt.Sprintf("bring:%d", displayID)
	}
	go func() {
		ctx := context.Background()
		err := client.Call(ctx, "remotehost.window.action", map[string]any{
			"pid":       win.PID,
			"window_id": win.ID,
			"action":    action,
		}, nil)
		if err != nil {
			r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				delete(cur.appStage.desktopBroughtWinIDs, win.ID)
			})
			return
		}
		var winOut struct {
			Windows []kongproto.RemoteHostWindow `json:"windows"`
		}
		rCtx := context.Background()
		if wErr := client.Call(rCtx, "remotehost.windows", map[string]any{"on_screen_only": false}, &winOut); wErr == nil {
			r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				cur.windows = winOut.Windows
			})
		}
	}()
}

// remoteDesktopPutBackDesktopWindow implements Snug Desk.putBackBrought: returns
// a previously brought Desktop Mode window to its original display/position.
func (r *Controller) remoteDesktopPutBackDesktopWindow(win kongproto.RemoteHostWindow) {
	st := r.remoteDesktopState()
	delete(st.appStage.desktopBroughtWinIDs, win.ID)
	r.host.InvalidateAllWindows()
	if st.client == nil || win.PID <= 0 || win.ID == 0 {
		return
	}
	client := st.client
	gen := st.gen
	go func() {
		ctx := context.Background()
		err := client.Call(ctx, "remotehost.window.action", map[string]any{
			"pid":       win.PID,
			"window_id": win.ID,
			"action":    "put_back",
		}, nil)
		if err != nil {
			r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				if cur.appStage.desktopBroughtWinIDs == nil {
					cur.appStage.desktopBroughtWinIDs = map[uint32]bool{}
				}
				cur.appStage.desktopBroughtWinIDs[win.ID] = true
			})
			return
		}
		r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
			r.remoteDesktopShowToast(r.host.Tx().RemoteDesktopAppToastRestored())
		})
		var winOut struct {
			Windows []kongproto.RemoteHostWindow `json:"windows"`
		}
		rCtx := context.Background()
		if wErr := client.Call(rCtx, "remotehost.windows", map[string]any{"on_screen_only": false}, &winOut); wErr == nil {
			r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
				cur.windows = winOut.Windows
			})
		}
	}()
}
