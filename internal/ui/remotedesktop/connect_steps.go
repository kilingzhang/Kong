package remotedesktop

import (
	"context"
	"sync"
	"time"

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
		st.label = kit.DisplayHostLabel(st.label)
		if st.label == "" || kit.IsSyntheticHostLabel(st.label) {
			if lbl := r.remoteDesktopHostLabelFromSnapshots(st); lbl != "" {
				st.label = lbl
			}
		}
		st.phase = remoteDesktopReady
		st.detail = ""
		if st.avDisplay.virtualDisplayID != 0 {
			foundVD := false
			for _, d := range displays {
				if d.ID == st.avDisplay.virtualDisplayID {
					foundVD = true
					break
				}
			}
			if !foundVD {
				st.avDisplay.virtualDisplayOn = false
				st.avDisplay.virtualDisplayID = 0
				st.avDisplay.virtualDisplayW = 0
				st.avDisplay.virtualDisplayH = 0
				st.avDisplay.virtualBaseW = 0
				st.avDisplay.virtualBaseH = 0
			}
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
		if status.ScreenLocked && status.AutoUnlockEnabled && status.AutoUnlockPasswordSet && !st.unlockUI.autoUnlocking {
			st.unlockUI.autoUnlocking = true
			go r.remoteDesktopAutoUnlockAsync(gen, client)
		}
		wantAppMode := !r.host.IsDesktopPlatform() && (st.appLib.viewMode == rdViewModeApp || (st.appLib.viewMode == "" && r.remoteDesktopDefaultViewModeFor(nil, st) == rdViewModeApp))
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
		if hasKongVirtualDisplay(st.displays) {
			cleaned := make([]kongproto.RemoteHostDisplay, 0, len(st.displays))
			for _, d := range st.displays {
				if !isKongVirtualDisplay(d) {
					cleaned = append(cleaned, d)
				}
			}
			if len(cleaned) > 0 {
				st.displays = cleaned
				if phys, ok := pickPreferredPhysicalDisplay(st.displays, 0); ok {
					targetWasVirtual := false
					if st.target.Kind == "display" {
						for _, d := range displays {
							if d.ID == st.target.DisplayID && isKongVirtualDisplay(d) {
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
				dCtx, dCancel := context.WithTimeout(context.Background(), 6*time.Second)
				defer dCancel()
				_, _ = client.Call(dCtx, "remotehost.display.virtual.destroy", map[string]any{}, nil)
			}()
		}
		if !st.targetValid() && defaultTarget.Kind != "" {
			st.target = defaultTarget
		}
		if st.targetValid() && st.stream == nil && !st.busy {
			r.startRemoteDesktopTargetSession(st, st.target, false)
		}
		if !r.host.IsDesktopPlatform() {
			r.remoteDesktopRefreshAppLibrarySession(st)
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
