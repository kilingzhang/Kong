package remotedesktop

import (
	"context"
	"sync"
	"time"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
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
		_, statusErr = client.Call(ctx, "remotehost.status", map[string]any{}, &status)
	}()
	go func() {
		defer bootWG.Done()
		_, displaysErr = client.Call(ctx, "remotehost.displays", map[string]any{}, &displays)
	}()
	bootWG.Wait()
	if statusErr != nil {
		phase, detail := remoteDesktopPhaseForError(statusErr)
		return status, nil, phase, detail, false
	}
	if status.DesktopDeviceID == "" && !status.RemoteScreenView {
		if displaysErr != nil {
			phase, detail := remoteDesktopPhaseForError(displaysErr)
			return status, nil, phase, detail, false
		}
	} else if !status.RemoteScreenView {
		return status, nil, remoteDesktopRemoteDisabled, "", false
	}
	if status.NeedsRestart {
		return status, nil, remoteDesktopNeedsRestart, "", false
	}
	if status.ScreenRecording != kongproto.RemoteHostPermissionGranted {
		return status, nil, remoteDesktopPermissionNeeded, "", false
	}
	return status, displays.Displays, 0, "", true
}

func (r *Controller) remoteDesktopApplyConnectedHostState(gen uint64, client *kongrpc.Client, status kongproto.RemoteHostStatus, displays []kongproto.RemoteHostDisplay, windows []kongproto.RemoteHostWindow, defaultTarget kongproto.RemoteHostTarget) {
	r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
		st.client = client
		st.status = status
		st.displays = displays
		st.windows = windows
		st.phase = remoteDesktopReady
		st.detail = ""
		if status.ScreenLocked && status.AutoUnlockEnabled && status.AutoUnlockPasswordSet && !st.unlockUI.autoUnlocking {
			st.unlockUI.autoUnlocking = true
			go r.remoteDesktopAutoUnlockAsync(gen, client)
		}
		wantAppMode := !r.host.IsDesktopPlatform() && (st.appLib.viewMode == rdViewModeApp || (st.appLib.viewMode == "" && r.remoteDesktopDefaultViewMode(nil) == rdViewModeApp))
		if wantAppMode {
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
					r.startRemoteDesktopTargetSession(st, st.target, false)
				}
			}
			r.remoteDesktopOpenAppLibrary(st)
			return
		}
		if !st.targetValid() && defaultTarget.Kind != "" {
			st.target = defaultTarget
		}
		if st.targetValid() && st.stream == nil && !st.busy {
			r.startRemoteDesktopTargetSession(st, st.target, false)
		}
		if !r.host.IsDesktopPlatform() {
			r.remoteDesktopRefreshAppLibrary()
		}
	})
	if len(displays) > 0 {
		go func() {
			wCtx, wCancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer wCancel()
			var bgWins struct {
				Windows []kongproto.RemoteHostWindow `json:"windows"`
			}
			if _, wErr := client.Call(wCtx, "remotehost.windows", map[string]any{"on_screen_only": false}, &bgWins); wErr == nil {
				r.remoteDesktopApply(gen, func(st *remoteDesktopState) {
					if st.client == client && !r.remoteDesktopIsAppMode(st) {
						st.windows = bgWins.Windows
					}
				})
			}
		}()
	}
}
