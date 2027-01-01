package remotedesktop

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/client/gateway"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/kit"
	"kong/locales"
)

const (
	rdPiPLimitFPS        = 24
	rdPiPLimitBitrateBps = 4_000_000
	rdPiPLimitScale      = 0.75
	rdBgLimitFPS         = 5
	rdBgLimitBitrateBps  = 1_200_000
	rdBgLimitScale       = 0.5
)

func (r *Controller) desiredSessionResidencyTier(st *remoteDesktopState) rdResidencyTier {
	if st == nil || !st.open {
		return rdTierBackground
	}
	if st.appLib.miniMonitor.active || st.appShot.pipActive {
		return rdTierPiP
	}
	if st.residency.parkedInBackground || st.residency.occluded || !r.isActiveSession(st) {
		return rdTierBackground
	}
	return rdTierActive
}

func (r *Controller) effectiveLimitsForTier(tier rdResidencyTier) (maxFPS, maxBps int, scale float64) {
	switch tier {
	case rdTierPiP:
		return rdPiPLimitFPS, rdPiPLimitBitrateBps, rdPiPLimitScale
	case rdTierBackground:
		if r.host.KeepBackgroundFullFPS() {
			return 0, 0, 0
		}
		return rdBgLimitFPS, rdBgLimitBitrateBps, rdBgLimitScale
	default:
		return 0, 0, 0
	}
}

func (r *Controller) applySessionResidencyTier(st *remoteDesktopState) {
	if st == nil || !st.open {
		return
	}
	prevTier := st.residency.appliedTier
	hadTier := st.residency.tierApplied
	tier := r.desiredSessionResidencyTier(st)
	st.residency.tier = tier
	st.syncTelemetryFlags()
	maxFPS, maxBps, scale := r.effectiveLimitsForTier(tier)
	becameVisible := r.syncSessionAudioAndVisibility(st, tier)

	sameLimits := hadTier &&
		st.residency.appliedTier == tier &&
		st.residency.appliedFPS == maxFPS &&
		st.residency.appliedBps == maxBps &&
		st.residency.appliedScale == scale
	if st.stream == nil {
		if becameVisible && st.apple != nil && st.apple.session != nil && st.apple.hpStatus.Active {
			sess := st.apple.session
			go sess.RequestHPKeyframe()
		}
		return
	}
	if sameLimits {
		if becameVisible {
			stream := st.stream
			go func() {
				_ = stream.RequestKeyframe()
				_ = stream.RequestKeyframeReliable()
				_ = stream.ProbeLiveness()
			}()
		}
		return
	}
	st.residency.appliedTier = tier
	st.residency.appliedFPS = maxFPS
	st.residency.appliedBps = maxBps
	st.residency.appliedScale = scale
	st.residency.tierApplied = true

	stream := st.stream
	wantKeyframe := becameVisible || (tier == rdTierActive && hadTier && prevTier != rdTierActive)
	go func() {
		if err := stream.SetStreamLimits(maxFPS, maxBps, scale); err != nil {
			if !errors.Is(err, kongrpc.ErrRemoteHostStreamEnded) {
				stream.AbortStalled(err)
			}
			return
		}
		if wantKeyframe {
			_ = stream.RequestKeyframe()
			_ = stream.RequestKeyframeReliable()
			_ = stream.ProbeLiveness()
		}
	}()
}

func (r *Controller) syncSessionAudioAndVisibility(st *remoteDesktopState, tier rdResidencyTier) bool {
	if st == nil {
		return false
	}
	wantVisible := tier == rdTierActive || st.appLib.miniMonitor.active || st.appShot.pipActive
	if st.stream != nil {
		st.stream.SetBackground(!wantVisible)
	}
	if st.svc == nil {
		return false
	}
	becameVisible := false
	if st.decoder.svcVisible != wantVisible {
		if err := st.svc.SetVisible(wantVisible); err == nil {
			becameVisible = !st.decoder.svcVisible && wantVisible
			st.decoder.svcVisible = wantVisible
		}
	}
	wantAudio := st.avDisplay.audioEnabled && st.phase == remoteDesktopStreaming &&
		(tier != rdTierBackground || r.host.KeepBackgroundFullFPS()) &&
		(!st.isAppleShare() || st.appleShareSupportsAudio())
	_ = st.svc.SetAudioEnabled(wantAudio)
	return becameVisible
}

func (r *Controller) restoreSessionVisibility(st *remoteDesktopState) {
	if st == nil || !st.open {
		return
	}
	wasOccluded := st.residency.occluded || st.appShot.occluded
	st.setParked(rdParkNone)
	st.clearOcclusion()
	if wasOccluded {
		r.recordRDOcclusionChanged(false, "restore_visibility", r.desiredSessionResidencyTier(st).String())
	}
	st.softKB.pausedAt = time.Time{}
	st.softKB.pausedForBackground = false
	// A screen with no place here but a window of its own gets its own app.
	if st.connMeta.embeddedRPBlockID == "" && !st.appLib.miniMonitor.active && r.host.ScreenAppsAvailable() {
		if rec, ok := r.sessionRecord(st); ok && r.openScreenApp(rec) {
			return
		}
	}
	if st.connMeta.embeddedRPBlockID != "" && !r.host.HasDedicatedWindow() && r.embedInPanel(st) {
		r.showMainWindow()
	} else {
		r.leavePanel(st)
		_ = r.host.OpenDedicatedWindow(r.WindowTitle())
	}
	r.bindRemoteDesktopLifecycle()
	r.applySessionResidencyTier(st)
	if r.isActiveSession(st) && st.leaseID == "" && r.remoteDesktopCanAutoAcquire(st) && !st.leaseInput.acquiringLease && !st.busy {
		r.remoteDesktopAcquireControl()
	}
	r.syncRemoteDesktopNativeInteraction()
	r.NotifyNetworkOrHostReady(st.hostID)
	r.host.InvalidateAllWindows()
}

// ParkActiveToBackground hides the dedicated Remote Desktop window (if any) and
// moves the active session into low-bandwidth background residency without disconnecting.
func (r *Controller) ParkActiveToBackground() {
	if r == nil {
		return
	}
	st := r.remoteDesktopState()
	if !st.open {
		return
	}
	if st.leaseID != "" && len(st.softKB.modifiers) > 0 {
		releaseRemoteKeys(st.client, curSessionID(st), st.leaseID, st.softKB.modifiers, st.target.DisplayID)
	}
	st.cursorClip.pointerLock.release()
	st.viewportHUD.pointerLocked = false
	st.viewportHUD.pointerLockHintUntil = time.Time{}
	// Before leaving the mini monitor, which would otherwise take a window
	// that came from full screen back there just to hide it.
	if dw := r.host.DedicatedWindow(); dw != nil && !dw.IsDestroyed() {
		r.mini.hide(dw)
	}
	if st.appLib.miniMonitor.active {
		r.exitRDFloatingPiPStateOnly(st)
	}
	st.setParked(rdParkUser)
	r.applySessionResidencyTier(st)
	r.syncRemoteDesktopNativeInteraction()
	r.host.InvalidateAllWindows()
}

func curSessionID(st *remoteDesktopState) string {
	if st == nil {
		return ""
	}
	return st.sessionID
}

// HandleDedicatedWindowCloseRequest handles closing the dedicated Remote Desktop
// window (red X): by default keeps the session live in background and hides the window.
// Returns true when the native close event should be prevented (window hidden or PiP entered).
func (r *Controller) HandleDedicatedWindowCloseRequest() bool {
	if r == nil {
		return false
	}
	if r.host.AppQuitting() {
		// The app is quitting or relaunching: the session ends with it
		// instead of being parked in a process that is going away.
		r.mini.beforeClose()
		return false
	}
	st := r.remoteDesktopState()
	if !st.open {
		return false
	}
	switch r.host.CloseWindowAction() {
	case "disconnect":
		r.DisconnectSession(st.connMeta.sessionKey, true)
		return false
	case "pip":
		if !st.appLib.miniMonitor.active {
			r.enterRDMiniMonitor(st)
		}
		return true
	default:
		r.ParkActiveToBackground()
		if !st.residency.closeToastShown {
			st.residency.closeToastShown = true
			tx := r.host.Msg()
			r.host.QueueToast("info", tx.RemoteDesktopToastBackgroundedTitle(), tx.RemoteDesktopToastBackgroundedDetail())
		}
		return true
	}
}

// HandleDedicatedWindowMinimize switches to Floating PiP if configured, or
// drops the stream to background tier while minimized.
func (r *Controller) HandleDedicatedWindowMinimize() {
	if r == nil {
		return
	}
	st := r.remoteDesktopState()
	if !st.open {
		return
	}
	if r.host.AutoPiPOnMinimize() && !st.appLib.miniMonitor.active {
		if dw := r.host.DedicatedWindow(); dw != nil && !dw.IsDestroyed() {
			dw.Show()
		}
		r.enterRDMiniMonitor(st)
		return
	}
	st.setParked(rdParkOSBackground)
	r.applySessionResidencyTier(st)
	r.host.InvalidateAllWindows()
}

// rdReconnectBackoff is the wait before the given attempt to get a lost stream
// back. The first one is made at once.
func rdReconnectBackoff(attempt int) time.Duration {
	switch {
	case attempt <= 1:
		return 0
	case attempt == 2:
		return 800 * time.Millisecond
	case attempt == 3:
		return 1500 * time.Millisecond
	case attempt == 4:
		return 3 * time.Second
	case attempt == 5:
		return 6 * time.Second
	case attempt == 6:
		return 10 * time.Second
	default:
		return 15 * time.Second
	}
}

// rdSteadyStream is how long a stream has to last to count as one that worked.
// The attempts after one that ended sooner go on being counted, so that a host
// whose streams all break at once is asked less and less often.
const rdSteadyStream = 5 * time.Second

type rdReconnectWaitArgs struct {
	key    string
	gen    uint64
	seq    uint64
	delay  time.Duration
	wakeCh <-chan struct{}
	rec    kongproto.HostRecord
	// targetGone is set when the host no longer has what was shown.
	targetGone bool
}

func (r *Controller) scheduleSessionReconnect(st *remoteDesktopState, err error) {
	if r == nil || st == nil || !st.open || st.gen == 0 {
		return
	}
	if remoteDesktopLooksPermanentError(err) {
		st.residency.reconnecting = false
		st.residency.reconnectNextAt = time.Time{}
		phase, detail := remoteDesktopPhaseForError(err)
		switch {
		case errors.Is(err, errRemoteDesktopNoEncryptedRoute):
			phase = remoteDesktopNeedsEncryption
		case remoteDesktopIsNotYours(err):
			phase = remoteDesktopNotYours
		}
		st.switching = false
		st.phase = phase
		st.detail = detail
		return
	}
	if at := st.residency.attachedAt; !at.IsZero() && time.Since(at) >= rdSteadyStream {
		st.residency.reconnectAttempt = 0
	}
	st.residency.attachedAt = time.Time{}
	st.residency.reconnecting = true
	st.residency.reconnectAttempt++
	st.residency.reconnectSeq++
	if err != nil {
		st.residency.lastDisconnectErr = err.Error()
	}
	st.switching = false
	if st.surface == nil && st.decoder.videoBitmap == nil && st.decoder.jpeg == nil {
		st.phase = remoteDesktopConnecting
		// The way to a computer that could wake it may open only now.
		if conn, ok := r.host.HostConnSnapshot(st.recordID); ok && conn.Wake == gateway.WakeIdle {
			r.wakeAway(st)
		}
	}
	st.detail = ""
	if st.residency.reconnectWake == nil {
		st.residency.reconnectWake = make(chan struct{}, 1)
	}
	delay := rdReconnectBackoff(st.residency.reconnectAttempt)
	st.residency.reconnectNextAt = time.Now().Add(delay)
	rec := r.remoteHostRecord(st.recordID)
	apiErr, _ := kongproto.AsAPIError(err)
	go r.runSessionReconnectWait(rdReconnectWaitArgs{
		key:        st.connMeta.sessionKey,
		gen:        st.gen,
		seq:        st.residency.reconnectSeq,
		delay:      delay,
		wakeCh:     st.residency.reconnectWake,
		rec:        rec,
		targetGone: apiErr != nil && apiErr.Code == kongproto.ErrCodeTargetNotFound,
	})
}

func (r *Controller) runSessionReconnectWait(args rdReconnectWaitArgs) {
	if args.delay > 0 {
		timer := time.NewTimer(args.delay)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-args.wakeCh:
		}
	}

	var (
		existingClient *kongrpc.Client
		early          *begunStream
		proceed        bool
	)
	checkDone := make(chan struct{})
	r.host.RunHubUIUpdate(func() {
		defer close(checkDone)
		st := r.sessionByGen(args.gen)
		if st == nil || !st.open || st.gen != args.gen || st.residency.reconnectSeq != args.seq || st.stream != nil || st.busy {
			return
		}
		proceed = true
		if existingClient = st.client; existingClient != nil && st.targetValid() && !args.targetGone {
			early = beginStream(existingClient, st.captureWish(st.target, false).options(existingClient))
		}
	})
	<-checkDone
	if !proceed {
		return
	}

	if existingClient != nil {
		if r.reopenStream(args.gen, args.seq, existingClient, early) {
			return
		}
		r.host.RunHubUIUpdate(func() {
			if st := r.sessionByGen(args.gen); st != nil && st.client == existingClient && st.gen == args.gen {
				st.client = nil
			}
		})
		existingClient.Close(context.Background())
	}

	var (
		canDial bool
		plan    connectPlan
	)
	dialDone := make(chan struct{})
	r.host.RunHubUIUpdate(func() {
		defer close(dialDone)
		st := r.sessionByGen(args.gen)
		if st == nil || !st.open || st.gen != args.gen || st.residency.reconnectSeq != args.seq || st.stream != nil {
			return
		}
		dialRec := r.remoteHostRecord(kit.FirstNonEmptyString(st.recordID, st.hostID))
		if dialRec.ID == "" && dialRec.HostID == "" {
			dialRec = args.rec
		}
		plan = r.planConnect(st, "", dialRec)
		canDial = true
	})
	<-dialDone
	if canDial {
		r.connectSession(plan)
	}
}

// reopenStream shows a session again whose stream was lost, over the client that
// is still there. early is its stream, asked for a moment ago. It reports false
// when the host does not answer.
func (r *Controller) reopenStream(gen, seq uint64, client *kongrpc.Client, early *begunStream) bool {
	status, displays, _, _, ok := remoteDesktopProbeHostCapabilities(context.Background(), client)
	if !ok {
		early.discard()
		return false
	}
	resCh := make(chan bool, 1)
	r.host.PostHubUIUpdate(func() {
		defer early.discard()
		st := r.sessionByGen(gen)
		if st == nil || !st.open || st.gen != gen || st.residency.reconnectSeq != seq || st.stream != nil || st.client != client {
			resCh <- true
			return
		}
		// The computer removed the display that the apps were on.
		lost := len(displays) > 0 && virtualDisplayGone(st, displays)
		if lost {
			forgetVirtualDisplay(st)
		}
		if len(displays) > 0 {
			st.displays = displays
			if !r.remoteDesktopIsAppMode(st) && !st.avDisplay.virtualDisplayOn {
				real := slices.DeleteFunc(slices.Clone(displays), kongproto.RemoteHostDisplay.MadeByKong)
				if len(real) > 0 {
					st.displays = real
				}
			}
			gone := st.target.Kind == "display" && !slices.ContainsFunc(st.displays, func(d kongproto.RemoteHostDisplay) bool {
				return d.ID == st.target.DisplayID
			})
			if main, ok := kongproto.MainRemoteHostDisplay(st.displays, 0); gone && ok {
				st.target = kongproto.RemoteHostTarget{Kind: "display", DisplayID: main.ID}
			}
		}
		if st.busy || !st.targetValid() {
			resCh <- false
			return
		}
		st.status = status
		r.unlockByItself(st)
		if lost && r.remoteDesktopIsAppMode(st) && r.isActiveSession(st) && status.RemoteDesktopControl && status.AccessibilityReady {
			r.remoteDesktopEnsureAppModeVirtualDisplayAsync(gen)
			r.showAppAgain(st)
			resCh <- true
			return
		}
		r.startSessionStream(st, st.target, false, early)
		resCh <- true
	})
	return <-resCh
}

// NotifyNetworkOrHostReady immediately wakes reconnecting sessions matching hostID
// (or all reconnecting sessions when hostID is empty).
func (r *Controller) NotifyNetworkOrHostReady(hostID string) {
	if r == nil {
		return
	}
	target := strings.TrimSpace(hostID)
	wakeSession := func(st *remoteDesktopState) {
		if st == nil || !st.open || !st.residency.reconnecting || st.residency.reconnectWake == nil {
			return
		}
		if target != "" && !strings.EqualFold(st.hostID, target) && !strings.EqualFold(st.recordID, target) && !strings.EqualFold(st.connMeta.sessionKey, target) {
			return
		}
		select {
		case st.residency.reconnectWake <- struct{}{}:
		default:
		}
	}
	for _, st := range r.sessions {
		wakeSession(st)
	}
	wakeSession(&r.idle)
}

// TriggerImmediateReconnect resets wait delay for key (or active session) immediately.
func (r *Controller) TriggerImmediateReconnect(key string) {
	if r == nil {
		return
	}
	st := r.sessionByKey(key)
	if st == nil {
		st = r.remoteDesktopState()
	}
	if st == nil || !st.open {
		return
	}
	r.wakeAway(st)
	if st.residency.reconnecting && st.residency.reconnectWake != nil {
		select {
		case st.residency.reconnectWake <- struct{}{}:
			return
		default:
		}
	}
	r.remoteDesktopRetryConnectSession(st)
}

func (r *Controller) renderRDReconnectingPill(c *ui.Context, ch rdChromePalette, tx locales.Messages, st *remoteDesktopState) {
	if st == nil || !st.residency.reconnecting {
		return
	}
	n := max(1, st.residency.reconnectAttempt)
	msg := tx.RemoteDesktopReconnectingAttempt(strconv.Itoa(n))
	mini := st.appLib.miniMonitor.active
	wrap := ui.Row(c.Key("rd-reconnecting-pill-wrap")).Absolute().Left(12).Right(12)
	if mini {
		wrap.Bottom(10).Justify(ui.Center)
	} else {
		wrap.Top(12).Justify(ui.End)
	}
	wrap.PassThrough().Children(func() {
		ui.Row(c.Key("rd-reconnecting-pill")).Padding(6, 10).Gap(8).Radius(16).AlignItems(ui.Center).
			Background(ui.RGBA(17, 19, 27, 0.88)).Border(0.5, ch.amber.Alpha(0.5)).
			Shadow(0, 4, 16, 0, ui.RGBA(0, 0, 0, 0.35)).Children(func() {
			kit.RenderStatusDot(c, 7, ch.amber)
			ui.Text(c, msg).FontSize(kit.FontLabel).FontWeight(kit.WeightMedium).TextColor(ui.Hex("#FFFFFF")).SingleLine()

			retryBtn := ui.ButtonBase(c.Key("rd-reconnect-now-btn")).Height(22).Padding(0, 8).Radius(11).Center().
				Background(ch.accent).Label(tx.RemoteDesktopRetryNow())
			retryBtn.Children(func() {
				ui.Text(c, tx.RemoteDesktopRetryNow()).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(ui.Hex("#FFFFFF")).SingleLine()
			})
			retryBtn.OnClick(func() {
				r.TriggerImmediateReconnect(st.connMeta.sessionKey)
			})
			if mini {
				return
			}

			discBtn := ui.ButtonBase(c.Key("rd-reconnect-disconnect-btn")).Height(22).Padding(0, 8).Radius(11).Center().
				Background(ch.pillBg).Border(0.5, ch.pillBorder).Label(tx.RemoteDesktopDisconnect())
			if discBtn.Hovered() {
				discBtn.Background(ch.dangerBg).Border(0.5, ch.dangerBorder)
			}
			discBtn.Children(func() {
				fg := ui.Hex("#FFFFFF").Alpha(0.85)
				if discBtn.Hovered() {
					fg = ch.danger
				}
				ui.Text(c, tx.RemoteDesktopDisconnect()).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine()
			})
			discBtn.OnClick(func() {
				r.DisconnectSession(st.connMeta.sessionKey, true)
			})
		})
	})
}

func remoteDesktopLooksPermanentError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errRemoteDesktopNoEncryptedRoute) {
		return true
	}
	return remoteDesktopErrorIsTerminal(err) || remoteDesktopIsNotYours(err)
}
