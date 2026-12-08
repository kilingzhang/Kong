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

// The close and quit watchers check the remote host every
// rdCloseWatchEvery and rdQuitWatchEvery. An app that shows no dialog gets
// rdCloseWatchFor or rdQuitWatchFor to finish; once a dialog it showed is
// answered, rdDialogSettle passes before the watch ends. A stalled quit is
// then followed every rdQuitFollowEvery for rdQuitFollowFor.
const (
	rdCloseWatchEvery = 250 * time.Millisecond
	rdCloseWatchFor   = 5 * time.Second
	rdQuitWatchEvery  = 300 * time.Millisecond
	rdQuitWatchFor    = 10 * time.Second
	rdDialogSettle    = 2 * time.Second
	rdQuitFollowEvery = time.Second
	rdQuitFollowFor   = 60 * time.Second
)

// rdDialogWatch follows a close or quit through a dialog the app may show.
type rdDialogWatch struct {
	r          *Controller
	m          rdWindowActionMeta
	deadline   time.Time
	askedID    uint32
	answeredAt time.Time
	timedOut   bool
}

// failed handles a round whose check failed: it ends the watch when the
// session is gone or, without a dialog, when the time is up.
func (w *rdDialogWatch) failed(err error) error {
	if !w.r.remoteDesktopIsSessionLive(w.m.gen, w.m.client) {
		return kongrpc.ErrJobDone
	}
	if w.askedID == 0 && time.Now().After(w.deadline) {
		w.timedOut = true
		return kongrpc.ErrJobDone
	}
	return err
}

// pending handles a round where the window or app is still there: it
// reports a new dialog, settles an answered one, and ends the watch when
// the time is up without one. settled runs when an answered dialog has
// settled.
func (w *rdDialogWatch) pending(asking *kongproto.RemoteHostWindow, settled func(cur *remoteDesktopState)) error {
	if asking != nil {
		w.answeredAt = time.Time{}
		if asking.ID != w.askedID {
			w.askedID = asking.ID
			w.r.remoteDesktopApply(w.m.gen, func(cur *remoteDesktopState) {
				if cur.appLib.appModeHome {
					cur.appLib.appModeHome = false
					w.r.syncRemoteDesktopNativeInteraction()
				}
				w.r.remoteDesktopShowToast(fmt.Sprintf(w.m.tx.RemoteDesktopAppDialogToast(), w.m.appName))
			})
		}
		return nil
	}
	if w.askedID != 0 {
		if w.answeredAt.IsZero() {
			w.answeredAt = time.Now()
		}
		if time.Since(w.answeredAt) >= rdDialogSettle {
			w.r.remoteDesktopApply(w.m.gen, settled)
			return kongrpc.ErrJobDone
		}
		return nil
	}
	if time.Now().After(w.deadline) {
		w.timedOut = true
		return kongrpc.ErrJobDone
	}
	return nil
}

func rdListWindows(ctx context.Context, client *kongrpc.Client) ([]kongproto.RemoteHostWindow, error) {
	cCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var out struct {
		Windows []kongproto.RemoteHostWindow `json:"windows"`
	}
	err := client.Call(cCtx, "remotehost.windows", map[string]any{"on_screen_only": false}, &out)
	return out.Windows, err
}

// rdAppRunning reports whether the app with pid still runs on the remote
// host.
func rdAppRunning(ctx context.Context, client *kongrpc.Client, pid int) (bool, error) {
	cCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var out struct {
		Apps []kongproto.RemoteHostApp `json:"apps"`
	}
	if err := client.Call(cCtx, "remotehost.apps", map[string]any{"include_icons": false}, &out); err != nil {
		return false, err
	}
	for _, ap := range out.Apps {
		if ap.Running && ap.PID == pid {
			return true, nil
		}
	}
	return false, nil
}

func (r *Controller) watchRDWindowCloseDialog(m rdWindowActionMeta) {
	w := &rdDialogWatch{r: r, m: m, deadline: time.Now().Add(rdCloseWatchFor)}
	job := kongrpc.Schedule(kongrpc.Job{
		Feature: "remotedesktop.window_close",
		Every:   rdCloseWatchEvery,
		Run: func(ctx context.Context) error {
			windows, err := rdListWindows(ctx, m.client)
			if err != nil {
				return w.failed(err)
			}
			stillOpen := false
			var asking *kongproto.RemoteHostWindow
			for i := range windows {
				win := windows[i]
				if win.ID == m.windowID && (!m.wasOnScreen || win.IsOnScreen) {
					stillOpen = true
				}
				if win.PID == m.pid && win.Asking && asking == nil {
					asking = &windows[i]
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
				return kongrpc.ErrJobDone
			}
			return w.pending(asking, func(cur *remoteDesktopState) {
				delete(cur.appStage.appClosingWinIDs, m.windowID)
			})
		},
	})
	<-job.Done()
	if !w.timedOut || !r.remoteDesktopIsSessionLive(m.gen, m.client) {
		return
	}
	r.remoteDesktopApply(m.gen, func(cur *remoteDesktopState) {
		delete(cur.appStage.appClosingWinIDs, m.windowID)
		if w.askedID == 0 {
			remoteDesktopSetAppNotice(cur, "error", fmt.Sprintf(m.tx.RemoteDesktopAppNoticeWindowUnresponsive(), m.appName), "", 0, "")
		}
	})
}

func (r *Controller) watchRDAppQuitDialog(m rdWindowActionMeta) {
	quit := func(cur *remoteDesktopState) {
		delete(cur.appStage.appQuittingPIDs, m.pid)
		if cur.appStage.appNoticeKind == "quit_stalled" && cur.appStage.appNoticePID == m.pid {
			remoteDesktopClearAppNotice(cur)
		}
	}
	w := &rdDialogWatch{r: r, m: m, deadline: time.Now().Add(rdQuitWatchFor)}
	job := kongrpc.Schedule(kongrpc.Job{
		Feature: "remotedesktop.app_quit",
		Every:   rdQuitWatchEvery,
		Run: func(ctx context.Context) error {
			running, err := rdAppRunning(ctx, m.client, m.pid)
			if err != nil {
				return w.failed(err)
			}
			if !running {
				r.remoteDesktopApply(m.gen, func(cur *remoteDesktopState) {
					quit(cur)
					if cur.appLib.activeAppWindow != nil && cur.appLib.activeAppWindow.PID == m.pid {
						cur.appStage.activeAppZoom = 0
						cur.appStage.activeAppZoomable = false
						cur.appStage.activeAppWidth = 0
					}
					remoteDesktopForgetApp(cur, m.pid)
				})
				return kongrpc.ErrJobDone
			}
			var asking *kongproto.RemoteHostWindow
			if windows, wErr := rdListWindows(ctx, m.client); wErr == nil {
				for i := range windows {
					if windows[i].PID == m.pid && windows[i].Asking {
						asking = &windows[i]
						break
					}
				}
			}
			return w.pending(asking, func(cur *remoteDesktopState) {
				delete(cur.appStage.appQuittingPIDs, m.pid)
			})
		},
	})
	<-job.Done()
	if !w.timedOut || !r.remoteDesktopIsSessionLive(m.gen, m.client) {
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
	// Keep following a stalled quit so its notice clears once the app ends.
	kongrpc.Schedule(kongrpc.Job{
		Feature: "remotedesktop.app_quit_follow",
		Every:   rdQuitFollowEvery,
		Until:   time.Now().Add(rdQuitFollowFor),
		Run: func(ctx context.Context) error {
			running, err := rdAppRunning(ctx, m.client, m.pid)
			if err != nil {
				if !r.remoteDesktopIsSessionLive(m.gen, m.client) {
					return kongrpc.ErrJobDone
				}
				return err
			}
			if running {
				return nil
			}
			r.remoteDesktopApply(m.gen, func(cur *remoteDesktopState) {
				quit(cur)
				remoteDesktopForgetApp(cur, m.pid)
			})
			return kongrpc.ErrJobDone
		},
	})
}
