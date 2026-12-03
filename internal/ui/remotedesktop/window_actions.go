package remotedesktop

import (
	"context"
	"fmt"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/locales"
	"time"
)

type rdWindowActionMeta struct {
	gen          uint64
	pid          int
	windowID     uint32
	action       string
	appName      string
	wasOnScreen  bool
	tx           locales.Messages
	client       *kongrpc.Client
	prevActive   *kongproto.RemoteHostWindow
	prevZoom     int
	prevZoomable bool
	prevWidth    int
}

func applyOptimisticRDWindowAction(st *remoteDesktopState, pid int, windowID uint32, action string) {
	switch action {
	case "put_back":
		if st.appLib.activeAppWindow != nil && (windowID == 0 || st.appLib.activeAppWindow.ID == windowID) {
			st.appLib.activeAppWindow = nil
			st.appStage.activeAppZoom = 0
			st.appStage.activeAppZoomable = false
			st.appStage.activeAppWidth = 0
		}
	case "zoom_in":
		if st.appStage.activeAppZoom < 8 {
			st.appStage.activeAppZoom++
		}
	case "zoom_out":
		if st.appStage.activeAppZoom > -4 {
			st.appStage.activeAppZoom--
		}
	case "zoom_reset":
		st.appStage.activeAppZoom = 0
	case "close":
		if st.appStage.appClosingWinIDs == nil {
			st.appStage.appClosingWinIDs = map[uint32]time.Time{}
		}
		if windowID != 0 {
			st.appStage.appClosingWinIDs[windowID] = time.Now()
		}
	case "quit":
		if st.appStage.appQuittingPIDs == nil {
			st.appStage.appQuittingPIDs = map[int]time.Time{}
		}
		if pid > 0 {
			st.appStage.appQuittingPIDs[pid] = time.Now()
		}
	case "force_quit":
		delete(st.appStage.appQuittingPIDs, pid)
	}
}

func (r *Controller) finishOfflineRDWindowAction(st *remoteDesktopState, pid int, windowID uint32, action string, tx locales.Messages) {
	switch action {
	case "close":
		if windowID != 0 {
			delete(st.appStage.appClosingWinIDs, windowID)
			remoteDesktopForgetWindow(st, windowID)
		}
	case "quit", "force_quit":
		delete(st.appStage.appQuittingPIDs, pid)
		remoteDesktopForgetApp(st, pid)
	case "put_back":
		r.remoteDesktopShowToast(tx.RemoteDesktopAppToastRestored())
	}
}

func (r *Controller) rollbackFailedRDWindowAction(m rdWindowActionMeta, err error) {
	r.remoteDesktopApply(m.gen, func(cur *remoteDesktopState) {
		switch m.action {
		case "close":
			delete(cur.appStage.appClosingWinIDs, m.windowID)
		case "quit":
			delete(cur.appStage.appQuittingPIDs, m.pid)
		case "zoom_in", "zoom_out", "zoom_reset":
			cur.appStage.activeAppZoom = m.prevZoom
		case "put_back":
			if m.prevActive != nil && cur.appLib.activeAppWindow == nil {
				cur.appLib.activeAppWindow = m.prevActive
				cur.appStage.activeAppZoom = m.prevZoom
				cur.appStage.activeAppZoomable = m.prevZoomable
				cur.appStage.activeAppWidth = m.prevWidth
			}
		}
		head, det := rdFormatAppErrorNotice(m.tx, m.appName, err)
		remoteDesktopSetAppNotice(cur, "error", head, det, 0, "")
	})
}

func (r *Controller) remoteDesktopIsSessionLive(gen uint64, client *kongrpc.Client) bool {
	if r == nil || r.host == nil || client == nil {
		return false
	}
	done := make(chan bool, 1)
	r.host.PostHubUIUpdate(func() {
		cur := r.sessionByGen(gen)
		done <- cur != nil && cur.open && cur.gen == gen && cur.client == client
	})
	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	select {
	case ok := <-done:
		return ok
	case <-timer.C:
		return false
	}
}

func (r *Controller) watchRDWindowCloseDialog(m rdWindowActionMeta) {
	deadline := time.Now().Add(5 * time.Second)
	var askedID uint32
	var answeredAt time.Time
	for {
		time.Sleep(250 * time.Millisecond)
		pCtx, pCancel := context.WithTimeout(context.Background(), 3*time.Second)
		var winOut struct {
			Windows []kongproto.RemoteHostWindow `json:"windows"`
		}
		_, wErr := m.client.Call(pCtx, "remotehost.windows", map[string]any{"on_screen_only": false}, &winOut)
		pCancel()
		if wErr != nil {
			if !r.remoteDesktopIsSessionLive(m.gen, m.client) {
				return
			}
			if askedID == 0 && time.Now().After(deadline) {
				break
			}
			continue
		}
		stillOpen := false
		var askingWin *kongproto.RemoteHostWindow
		for i := range winOut.Windows {
			w := winOut.Windows[i]
			if w.ID == m.windowID && (!m.wasOnScreen || w.IsOnScreen) {
				stillOpen = true
			}
			if w.PID == m.pid && w.Asking && askingWin == nil {
				wCopy := w
				askingWin = &wCopy
			}
		}
		if !stillOpen {
			r.remoteDesktopApply(m.gen, func(cur *remoteDesktopState) {
				delete(cur.appStage.appClosingWinIDs, m.windowID)
				wasActive := cur.appLib.activeAppWindow != nil && cur.appLib.activeAppWindow.ID == m.windowID
				remoteDesktopForgetWindow(cur, m.windowID)
				if wasActive {
					cur.appStage.activeAppZoom = 0
					cur.appStage.activeAppZoomable = false
					cur.appStage.activeAppWidth = 0
				}
			})
			return
		}
		if askingWin != nil {
			answeredAt = time.Time{}
			if askingWin.ID != askedID {
				askedID = askingWin.ID
				r.remoteDesktopApply(m.gen, func(cur *remoteDesktopState) {
					if cur.appLib.appModeHome {
						cur.appLib.appModeHome = false
						r.syncRemoteDesktopNativeInteraction()
					}
					r.remoteDesktopShowToast(fmt.Sprintf(m.tx.RemoteDesktopAppDialogToast(), m.appName))
				})
			}
			continue
		}
		if askedID != 0 {
			if answeredAt.IsZero() {
				answeredAt = time.Now()
			}
			if time.Since(answeredAt) >= 2*time.Second {
				r.remoteDesktopApply(m.gen, func(cur *remoteDesktopState) {
					delete(cur.appStage.appClosingWinIDs, m.windowID)
				})
				return
			}
			continue
		}
		if time.Now().After(deadline) {
			break
		}
	}
	if !r.remoteDesktopIsSessionLive(m.gen, m.client) {
		return
	}
	r.remoteDesktopApply(m.gen, func(cur *remoteDesktopState) {
		delete(cur.appStage.appClosingWinIDs, m.windowID)
		if askedID == 0 {
			remoteDesktopSetAppNotice(cur, "error", fmt.Sprintf(m.tx.RemoteDesktopAppNoticeWindowUnresponsive(), m.appName), "", 0, "")
		}
	})
}

func (r *Controller) watchRDAppQuitDialog(m rdWindowActionMeta) {
	deadline := time.Now().Add(10 * time.Second)
	var askedID uint32
	var answeredAt time.Time
	for {
		time.Sleep(300 * time.Millisecond)
		pCtx, pCancel := context.WithTimeout(context.Background(), 3*time.Second)
		var appOut struct {
			Apps []kongproto.RemoteHostApp `json:"apps"`
		}
		_, aErr := m.client.Call(pCtx, "remotehost.apps", map[string]any{"include_icons": false}, &appOut)
		var winOut struct {
			Windows []kongproto.RemoteHostWindow `json:"windows"`
		}
		_, wErr := m.client.Call(pCtx, "remotehost.windows", map[string]any{"on_screen_only": false}, &winOut)
		pCancel()
		if aErr != nil {
			if !r.remoteDesktopIsSessionLive(m.gen, m.client) {
				return
			}
			if askedID == 0 && time.Now().After(deadline) {
				break
			}
			continue
		}
		stillRunning := false
		for _, ap := range appOut.Apps {
			if ap.Running && ap.PID == m.pid {
				stillRunning = true
				break
			}
		}
		if !stillRunning {
			r.remoteDesktopApply(m.gen, func(cur *remoteDesktopState) {
				delete(cur.appStage.appQuittingPIDs, m.pid)
				if cur.appStage.appNoticeKind == "quit_stalled" && cur.appStage.appNoticePID == m.pid {
					remoteDesktopClearAppNotice(cur)
				}
				if cur.appLib.activeAppWindow != nil && cur.appLib.activeAppWindow.PID == m.pid {
					cur.appStage.activeAppZoom = 0
					cur.appStage.activeAppZoomable = false
					cur.appStage.activeAppWidth = 0
				}
				remoteDesktopForgetApp(cur, m.pid)
			})
			return
		}
		var askingWin *kongproto.RemoteHostWindow
		if wErr == nil {
			for i := range winOut.Windows {
				if winOut.Windows[i].PID == m.pid && winOut.Windows[i].Asking {
					wCopy := winOut.Windows[i]
					askingWin = &wCopy
					break
				}
			}
		}
		if askingWin != nil {
			answeredAt = time.Time{}
			if askingWin.ID != askedID {
				askedID = askingWin.ID
				r.remoteDesktopApply(m.gen, func(cur *remoteDesktopState) {
					if cur.appLib.appModeHome {
						cur.appLib.appModeHome = false
						r.syncRemoteDesktopNativeInteraction()
					}
					r.remoteDesktopShowToast(fmt.Sprintf(m.tx.RemoteDesktopAppDialogToast(), m.appName))
				})
			}
			continue
		}
		if askedID != 0 {
			if answeredAt.IsZero() {
				answeredAt = time.Now()
			}
			if time.Since(answeredAt) >= 2*time.Second {
				r.remoteDesktopApply(m.gen, func(cur *remoteDesktopState) {
					delete(cur.appStage.appQuittingPIDs, m.pid)
				})
				return
			}
			continue
		}
		if time.Now().After(deadline) {
			break
		}
	}
	if !r.remoteDesktopIsSessionLive(m.gen, m.client) {
		return
	}
	r.remoteDesktopApply(m.gen, func(cur *remoteDesktopState) {
		delete(cur.appStage.appQuittingPIDs, m.pid)
		remoteDesktopSetAppNotice(
			cur, "quit_stalled",
			fmt.Sprintf(m.tx.RemoteDesktopAppNoticeQuitStalled(), m.appName),
			m.tx.RemoteDesktopAppNoticeQuitStalledDetail(),
			m.pid, m.appName,
		)
	})
	followUntil := time.Now().Add(60 * time.Second)
	for time.Now().Before(followUntil) {
		time.Sleep(1 * time.Second)
		pCtx, pCancel := context.WithTimeout(context.Background(), 3*time.Second)
		var appOut struct {
			Apps []kongproto.RemoteHostApp `json:"apps"`
		}
		_, aErr := m.client.Call(pCtx, "remotehost.apps", map[string]any{"include_icons": false}, &appOut)
		pCancel()
		if aErr != nil {
			if !r.remoteDesktopIsSessionLive(m.gen, m.client) {
				return
			}
			continue
		}
		stillRunning := false
		for _, ap := range appOut.Apps {
			if ap.Running && ap.PID == m.pid {
				stillRunning = true
				break
			}
		}
		if !stillRunning {
			r.remoteDesktopApply(m.gen, func(cur *remoteDesktopState) {
				delete(cur.appStage.appQuittingPIDs, m.pid)
				if cur.appStage.appNoticeKind == "quit_stalled" && cur.appStage.appNoticePID == m.pid {
					remoteDesktopClearAppNotice(cur)
				}
				remoteDesktopForgetApp(cur, m.pid)
			})
			return
		}
	}
}
