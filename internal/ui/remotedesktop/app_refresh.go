package remotedesktop

import (
	"context"
	"fmt"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

type rdAppRefreshTickDecision struct {
	live   bool
	action string // "", "verify_placed"
	client *kongrpc.Client
}

// rdAppRefreshEvery is how often App Mode refreshes the App Library and
// checks the placed window.
const rdAppRefreshEvery = 1500 * time.Millisecond

// rdComputerRefreshTicks is how many of these pass between two looks at the
// apps while the phone shows the whole computer: they only keep the bar and
// its red dot up to date there.
const rdComputerRefreshTicks = 4

// appsMatter reports whether the screen shows something that follows the
// computer's apps: App Mode, or the phone's bar.
func (r *Controller) appsMatter(st *remoteDesktopState) bool {
	return r.remoteDesktopIsAppMode(st) || r.phoneBarShows(st)
}

// phoneBarShows reports whether the phone's own screen for a computer is up.
func (r *Controller) phoneBarShows(st *remoteDesktopState) bool {
	return !r.host.IsDesktopPlatform() && !st.isAppleShare() && phoneHasBar(st) &&
		!st.appLib.miniMonitor.active && !st.residency.parkedInBackground && st.residency.parkMode == rdParkNone
}

func (r *Controller) remoteDesktopEnsureAppLibraryRefreshLoopSession(st *remoteDesktopState) {
	if st == nil || st.client == nil || st.appLib.appRefresh != nil || !st.open || !r.appsMatter(st) {
		return
	}
	gen := st.gen
	tickCount := 0
	var job *kongrpc.Scheduled
	job = kongrpc.Schedule(kongrpc.Job{
		Feature: "remotedesktop.app_library",
		Every:   rdAppRefreshEvery,
		Run: func(context.Context) error {
			tickCount++
			wantVerify := tickCount%2 == 0
			done := make(chan rdAppRefreshTickDecision, 1)
			r.host.PostHubUIUpdate(func() {
				cur := r.sessionByGen(gen)
				if cur == nil || !cur.open || cur.gen != gen || cur.client == nil || !r.appsMatter(cur) {
					done <- rdAppRefreshTickDecision{}
					return
				}
				mutated := false
				now := time.Now()
				for wid, ts := range cur.appStage.appClosingWinIDs {
					if now.Sub(ts) > 6*time.Second {
						delete(cur.appStage.appClosingWinIDs, wid)
						mutated = true
					}
				}
				for pid, ts := range cur.appStage.appQuittingPIDs {
					if now.Sub(ts) > 60*time.Second {
						delete(cur.appStage.appQuittingPIDs, pid)
						mutated = true
					}
				}
				if mutated && r.isActiveSession(cur) {
					r.invalidateRemoteDesktopWindow()
				}
				if r.isActiveSession(cur) && r.phoneBarShows(cur) {
					r.keepCovered(cur)
				}
				if !r.remoteDesktopIsAppMode(cur) {
					if tickCount%rdComputerRefreshTicks == 0 && !cur.busy && !cur.appLib.appsLoading {
						r.remoteDesktopRefreshAppLibrarySession(cur)
					}
					done <- rdAppRefreshTickDecision{live: true}
					return
				}
				if !cur.busy && cur.appStage.appReplacePID > 0 && now.Before(cur.appStage.appReplaceUntil) {
					done <- rdAppRefreshTickDecision{live: true, action: "verify_placed", client: cur.client}
					return
				}
				if cur.appLib.appModeHome {
					if !cur.busy && !cur.appLib.appsLoading {
						r.remoteDesktopRefreshAppLibrarySession(cur)
					}
					done <- rdAppRefreshTickDecision{live: true}
					return
				}
				if !cur.busy && cur.appLib.activeAppWindow != nil && wantVerify {
					done <- rdAppRefreshTickDecision{live: true, action: "verify_placed", client: cur.client}
					return
				}
				done <- rdAppRefreshTickDecision{live: true}
			})

			var dec rdAppRefreshTickDecision
			timer := time.NewTimer(5 * time.Second)
			select {
			case dec = <-done:
				timer.Stop()
			case <-timer.C:
				return kongrpc.ErrJobDone
			}
			if !dec.live || (dec.action != "" && dec.client == nil) {
				return kongrpc.ErrJobDone
			}
			if dec.action == "verify_placed" {
				r.remoteDesktopVerifyPlacedWindow(gen, dec.client)
			}
			return nil
		},
	})
	st.appLib.appRefresh = job
	go func() {
		<-job.Done()
		if r.host == nil {
			return
		}
		r.host.PostHubUIUpdate(func() {
			if cur := r.sessionByGen(gen); cur != nil && cur.gen == gen && cur.appLib.appRefresh == job {
				cur.appLib.appRefresh = nil
			}
		})
	}()
}

// remoteDesktopVerifyPlacedWindow checks whether the placed window was closed
// or minimized outside Kong and either follows a newly opened replacement
// window for the same PID or returns to App Library.
func (r *Controller) remoteDesktopVerifyPlacedWindow(gen uint64, client *kongrpc.Client) {
	if client == nil {
		return
	}
	ctx := context.Background()
	var winOut struct {
		Windows []kongproto.RemoteHostWindow `json:"windows"`
	}
	if err := client.Call(ctx, "remotehost.windows", map[string]any{"on_screen_only": false}, &winOut); err != nil {
		return
	}
	r.remoteDesktopApply(gen, func(cur *remoteDesktopState) {
		if !cur.open || cur.client != client || !r.remoteDesktopIsAppMode(cur) {
			return
		}
		cur.windows = winOut.Windows

		if cur.appStage.appReplacePID > 0 {
			if time.Now().After(cur.appStage.appReplaceUntil) {
				cur.appStage.appReplacePID = 0
				cur.appStage.appReplaceKnown = nil
				return
			}
			for _, w := range winOut.Windows {
				if w.PID == cur.appStage.appReplacePID && w.IsOnScreen && !w.Minimized && w.Width >= 80 && w.Height >= 60 {
					if _, known := cur.appStage.appReplaceKnown[w.ID]; !known {
						cur.appStage.appReplacePID = 0
						cur.appStage.appReplaceKnown = nil
						r.remoteDesktopFocusAppWindow(w)
						return
					}
				}
			}
			return
		}

		if cur.appLib.appModeHome || cur.appLib.activeAppWindow == nil {
			return
		}
		activeID := cur.appLib.activeAppWindow.ID
		activePID := cur.appLib.activeAppWindow.PID
		for _, w := range winOut.Windows {
			if w.ID == activeID {
				if w.Minimized || !w.IsOnScreen {
					r.remoteDesktopOpenAppLibrary(cur)
				}
				return
			}
		}

		closedApp := cur.appLib.activeAppWindow.AppName
		closedBundle := cur.appLib.activeAppWindow.BundleID
		closedZoom := cur.appStage.activeAppZoom
		known := make(map[uint32]struct{})
		for _, w := range winOut.Windows {
			if w.PID == activePID {
				known[w.ID] = struct{}{}
			}
		}
		known[activeID] = struct{}{}
		cur.appLib.activeAppWindow = nil
		cur.appStage.activeAppZoom = 0
		cur.appStage.activeAppZoomable = false
		cur.appStage.activeAppWidth = 0
		r.remoteDesktopOpenAppLibrary(cur)
		cur.appStage.appReplacePID = activePID
		cur.appStage.appReplaceKnown = known
		cur.appStage.appReplaceUntil = time.Now().Add(10 * time.Second)
		if closedZoom > 0 && rdIsWorkspaceZoomApp(closedBundle) {
			tx := r.host.Msg()
			remoteDesktopSetAppNotice(
				cur,
				"zoom_left_behind",
				fmt.Sprintf(tx.RemoteDesktopAppNoticeZoomLeftBehindTitle(), closedApp),
				fmt.Sprintf(tx.RemoteDesktopAppNoticeZoomLeftBehindDetail(), closedZoom),
				0,
				closedApp,
			)
		}
	})
}
