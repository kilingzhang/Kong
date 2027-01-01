package remotedesktop

import (
	"context"
	"slices"
	"sync"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
)

func remoteDesktopProbeHostCapabilities(ctx context.Context, client *kongrpc.Client) (kongproto.RemoteHostStatus, []kongproto.RemoteHostDisplay, remoteDesktopPhase, string, bool) {
	// Fetch status and displays in parallel (1 RTT instead of 2), and defer
	// expensive SCShareableContent window enumeration to the background once
	// the primary display stream is already launching.
	var (
		status    kongproto.RemoteHostStatus
		statusErr error
		displays  struct {
			Displays []kongproto.RemoteHostDisplay `json:"displays"`
		}
		displaysErr error
		bootWG      sync.WaitGroup
	)
	bootWG.Add(2)
	go func() {
		defer bootWG.Done()
		statusErr = client.Call(ctx, "remotehost.status", map[string]any{}, &status)
	}()
	go func() {
		defer bootWG.Done()
		displaysErr = client.Call(ctx, "remotehost.displays", map[string]any{}, &displays)
	}()
	bootWG.Wait()
	if statusErr != nil {
		phase, detail := remoteDesktopPhaseForError(statusErr)
		return status, nil, phase, detail, false
	}
	if displaysErr != nil {
		phase, detail := remoteDesktopPhaseForError(displaysErr)
		return status, nil, phase, detail, false
	}
	if !status.RemoteDesktopControl {
		return status, nil, remoteDesktopNotYours, "", false
	}
	if status.NeedsRestart {
		return status, nil, remoteDesktopNeedsRestart, "", false
	}
	if status.ScreenRecording != kongproto.RemoteHostPermissionGranted {
		return status, nil, remoteDesktopPermissionNeeded, "", false
	}
	return status, displays.Displays, 0, "", true
}

// startsInAppMode reports whether st shows the apps of its host first, as it
// does on a phone, instead of a display.
func (r *Controller) startsInAppMode(st *remoteDesktopState) bool {
	if r.host.IsDesktopPlatform() {
		return false
	}
	mode := st.appLib.viewMode
	return mode == rdViewModeApp || mode == "" && r.remoteDesktopDefaultViewModeFor(st, r.host.PhoneWorkspace()) == rdViewModeApp
}

// showAppAgain shows what app mode showed before the road broke: the open app,
// whose window comes back by itself, or else the list of all apps.
func (r *Controller) showAppAgain(st *remoteDesktopState) {
	if open := st.appLib.activeAppWindow; open != nil && !st.appLib.appModeHome && r.isActiveSession(st) {
		r.remoteDesktopFocusAppWindow(*open)
		return
	}
	r.remoteDesktopOpenAppLibrary(st)
}

// virtualDisplayGone reports whether the display that Kong made for st is no
// longer among the computer's displays.
func virtualDisplayGone(st *remoteDesktopState, displays []kongproto.RemoteHostDisplay) bool {
	id := st.avDisplay.virtualDisplayID
	return id != 0 && !slices.ContainsFunc(displays, func(d kongproto.RemoteHostDisplay) bool { return d.ID == id })
}

func (r *Controller) remoteDesktopApplyConnectedHostState(gen uint64, client *kongrpc.Client, status kongproto.RemoteHostStatus, displays []kongproto.RemoteHostDisplay, windows []kongproto.RemoteHostWindow, defaultTarget kongproto.RemoteHostTarget, early *begunStream) {
	r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
		st.client = client
		st.status = status
		st.displays = displays
		st.windows = windows
		st.label = kit.DisplayHostLabel(st.label)
		if st.label == "" {
			if lbl := r.remoteDesktopHostLabelFromSnapshots(st); lbl != "" {
				st.label = lbl
			}
		}
		st.phase = remoteDesktopReady
		st.detail = ""
		if virtualDisplayGone(st, displays) {
			forgetVirtualDisplay(st)
		}
		if st.target.Kind == "display" && st.target.DisplayID != 0 {
			foundTarget := false
			for _, d := range displays {
				if d.ID == st.target.DisplayID {
					foundTarget = true
					break
				}
			}
			if !foundTarget {
				st.target = kongproto.RemoteHostTarget{}
			}
		}
		r.unlockByItself(st)
		if r.startsInAppMode(st) {
			if st.appLib.viewMode == "" {
				st.appLib.viewMode = rdViewModeApp
				st.cursorClip.trackpadMode = false
				if st.appLib.appTab == "" {
					st.appLib.appTab = "running"
				}
				st.appLib.appModeHome = true
			}
			// In mobile App Mode, immediately create and stream the mobile-proportioned
			// virtual display (Snug ScreenPlan) instead of starting on the Mac's 16:9 monitor.
			if status.RemoteDesktopControl && status.AccessibilityReady && !st.avDisplay.virtualDisplayOn && !st.appStage.appVirtualEnsuring {
				if !st.targetValid() && defaultTarget.Kind != "" {
					st.target = defaultTarget
				}
				r.remoteDesktopEnsureAppModeVirtualDisplayAsync(gen)
			} else {
				if !st.targetValid() && defaultTarget.Kind != "" {
					st.target = defaultTarget
				}
				if st.targetValid() && st.stream == nil && !st.busy {
					r.startSessionStream(st, st.target, false, early)
				}
			}
			r.showAppAgain(st)
			return
		}
		if hasKongVirtualDisplay(st.displays) {
			cleaned := make([]kongproto.RemoteHostDisplay, 0, len(st.displays))
			for _, d := range st.displays {
				if !d.MadeByKong() {
					cleaned = append(cleaned, d)
				}
			}
			if len(cleaned) > 0 {
				st.displays = cleaned
				if phys, ok := kongproto.MainRemoteHostDisplay(st.displays, 0); ok {
					targetWasVirtual := false
					if st.target.Kind == "display" {
						for _, d := range displays {
							if d.ID == st.target.DisplayID && d.MadeByKong() {
								targetWasVirtual = true
								break
							}
						}
					}
					if !st.targetValid() || targetWasVirtual {
						st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: phys.ID}
					}
				}
			}
			go func() {
				dCtx := context.Background()
				_ = client.Call(dCtx, "remotehost.display.virtual.destroy", map[string]any{}, nil)
			}()
		}
		if !st.targetValid() && defaultTarget.Kind != "" {
			st.target = defaultTarget
		}
		if st.targetValid() && st.stream == nil && !st.busy {
			r.startSessionStream(st, st.target, false, early)
		}
		if !r.host.IsDesktopPlatform() {
			r.remoteDesktopRefreshAppLibrarySession(st)
		}
	})
	if len(displays) > 0 {
		go func() {
			wCtx := context.Background()
			var bgWins struct {
				Windows []kongproto.RemoteHostWindow `json:"windows"`
			}
			if wErr := client.Call(wCtx, "remotehost.windows", map[string]any{"on_screen_only": false}, &bgWins); wErr == nil {
				r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
					if st.client == client && !r.remoteDesktopIsAppMode(st) {
						st.windows = bgWins.Windows
					}
				})
			}
		}()
	}
}
