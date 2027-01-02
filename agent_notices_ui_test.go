//go:build !ios && !android

package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/kilingzhang/fake-agent-sdk-go/fakeagent"

	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/kongrpc"
	"kong/internal/ui/chat"
	"kong/internal/ui/kit"
)

func TestAgentConversationNoticesDismissIndependently(t *testing.T) {
	h := newFakeChatHarness(t, fakeagent.DefaultCapabilities(), nil)
	a := h.app
	a.prefs.Interface.Language = "zh-Hans"
	a.prefs.Interface.Scheme = 1
	sess := h.CreateSession("Notice dismissal", fakeagent.SessionConfig{})
	tt := newTester(t, a)
	h.BindSession(tt, sess.ID)
	ctrl := a.chatCtrl()
	sv := ctrl.State.EnsureSessionView(sess.ID)
	tx := a.tx()
	const failure = "API Error: 402 OpenAI: You have no credits remaining. Add credits to continue using the API at https://platform.openai.com/settings/organization/billing/."
	const prompt = "Show the current status."
	sv.Items = []*chat.AgentRenderItem{{ID: "prompt", TurnID: "failed-turn", Kind: "user", Text: prompt, Completed: true}}
	sv.ContentSeq++
	ctrl.ApplyAgentSessionEvent(agentproto.SessionEvent{
		SessionID: sess.ID, TurnID: "failed-turn", Type: "turn_completed", Status: "failed", Error: failure, BackgroundTaskCount: 2,
	})
	tt.Frame()

	backgroundLabel := tx.AgentBackgroundTasksRunning(2)
	if !tt.HasText(failure) || !tt.HasText(backgroundLabel) {
		t.Fatal("expected both the turn error and background task notices")
	}
	saveSnapshot(t, tt, "chat-notices-open")
	closeBeside := func(action string) ui.Rect {
		t.Helper()
		ref, ok := tt.AccessByRole(ui.RoleButton, action)
		if !ok {
			t.Fatalf("missing notice action %q", action)
		}
		for _, node := range tt.AccessAll() {
			if node.Role == ui.RoleButton && node.Name == tx.AgentDismissNotice() &&
				node.Bounds.X >= ref.Bounds.X+ref.Bounds.W &&
				node.Bounds.Y < ref.Bounds.Y+ref.Bounds.H && ref.Bounds.Y < node.Bounds.Y+node.Bounds.H {
				return node.Bounds
			}
		}
		t.Fatalf("missing close button beside %q", action)
		return ui.Rect{}
	}

	closeError := closeBeside(tx.AgentCopyError())
	click(t, tt, tx.AgentCopyError())
	if tt.Clipboard() != failure {
		t.Fatal("the copy action should still copy the full error")
	}
	tt.ClickAt(ui.Point{X: closeError.X + closeError.W/2, Y: closeError.Y + closeError.H/2})
	tt.Frame()
	if tt.HasText(failure) || !tt.HasText(backgroundLabel) || !tt.HasText(prompt) || sv.TurnError != failure {
		t.Fatal("closing the error should only hide its banner")
	}

	closeTasks := closeBeside(tx.AgentStop())
	tt.ClickAt(ui.Point{X: closeTasks.X + closeTasks.W/2, Y: closeTasks.Y + closeTasks.H/2})
	tt.Frame()
	if tt.HasText(backgroundLabel) {
		t.Fatal("the background task notice is still visible")
	}
	current, ok := ctrl.AgentFindSession(sess.ID)
	if !ok || current.BackgroundTaskCount != 2 || current.LastError != failure {
		t.Fatal("closing the notices should preserve the session error and background work")
	}
	saveSnapshot(t, tt, "chat-notices-dismissed")

	snapshot := h.indexSnapshot()
	snapshot.Sessions[0] = current
	ctrl.ApplyAgentIndex(snapshot)
	tt.Frame()
	if tt.HasText(failure) || tt.HasText(backgroundLabel) {
		t.Fatal("refreshing the same session state should keep its notices closed")
	}

	ctrl.ApplyAgentSessionEvent(agentproto.SessionEvent{
		SessionID: sess.ID, TurnID: "new-failed-turn", Type: "turn_completed", Status: "failed", Error: failure, BackgroundTaskCount: 3,
	})
	tt.Frame()
	newBackgroundLabel := tx.AgentBackgroundTasksRunning(3)
	if !tt.HasText(failure) || !tt.HasText(newBackgroundLabel) {
		t.Fatal("a later turn failure and an updated task notice should be visible")
	}

	sv.Items = nil
	sv.ContentSeq++
	tt.Frame()
	closeError = closeBeside(tx.AgentCopyError())
	tt.ClickAt(ui.Point{X: closeError.X + closeError.W/2, Y: closeError.Y + closeError.H/2})
	tt.Frame()
	if !tt.HasText(newBackgroundLabel) {
		t.Fatal("closing an error in an empty session should leave its background task notice visible")
	}
}

func TestAgentBackgroundAndStallBannersResponsiveLayout(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	findTopButton := func(tt *ui.Tester, name string) ui.AccessInfo {
		t.Helper()
		var best ui.AccessInfo
		found := false
		for _, node := range tt.AccessAll() {
			if node.Role == ui.RoleButton && node.Name == name && node.Bounds.W > 0 && node.Bounds.H > 0 {
				if !found || node.Bounds.Y < best.Bounds.Y {
					best = node
					found = true
				}
			}
		}
		if !found {
			t.Fatalf("missing button %q", name)
		}
		return best
	}
	verticalOverlap := func(a, b ui.Rect) bool {
		return a.Y < b.Y+b.H && b.Y < a.Y+a.H
	}
	setSess := func(a *app, sessID string, fn func(*agentproto.Session)) {
		for i := range a.chatCtrl().State.Index.Sessions {
			if a.chatCtrl().State.Index.Sessions[i].ID == sessID {
				fn(&a.chatCtrl().State.Index.Sessions[i])
			}
		}
	}

	// 1. Mobile phone viewport (393x852, Warm Clay Light, English).
	a, _, _, sess, blk, _ := newMobileAdaptiveTestApp(t, false)
	a.material = 0
	a.prefs.Interface.Language = "en"
	a.setLanguage("en")
	a.prefs.Interface.Scheme = 1
	a.prefs.Themes.LightID = "warm-clay-light"
	a.invalidateThemeCache()
	tx := a.tx()

	seedLongScrollSession(t, a, sess.ID, t.TempDir(), 4)
	a.chatCtrl().SwitchBlockSession(blk, sess.ID)
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.OpenAtNewest()

	mobilePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(a.inWindow(), 393, 852, ui.TesterOptions{Now: time.Now(), Preferences: mobilePrefs, Dark: false})
	t.Cleanup(tt.Close)
	tt.SetInsets(59, 0, 34, 0)
	tt.Frame()
	tt.Frame()
	restingComposerH := pv.ComposerH

	// Case A: Running background task on mobile -> single-row compact capsule shorter than resting composer.
	setSess(a, sess.ID, func(s *agentproto.Session) {
		s.Status = "running"
		s.BackgroundTaskCount = 1
		s.BackgroundTaskStalledSinceMs = 0
		s.TurnStall = nil
	})
	tt.Frame()
	tt.Frame()

	runningText := tx.AgentBackgroundTasksRunning(1)
	if !tt.HasText(runningText) {
		t.Fatalf("expected running banner text %q", runningText)
	}
	stopBtn := findTopButton(tt, tx.AgentStop())
	closeBtn := findTopButton(tt, tx.AgentDismissNotice())
	if !verticalOverlap(stopBtn.Bounds, closeBtn.Bounds) || closeBtn.Bounds.X < stopBtn.Bounds.X+stopBtn.Bounds.W {
		t.Fatalf("expected single-row running banner controls on mobile: stop=%+v close=%+v", stopBtn.Bounds, closeBtn.Bounds)
	}
	deltaRunning := pv.ComposerH - restingComposerH
	if deltaRunning <= 20 || deltaRunning > 48 {
		t.Fatalf("expected compact running banner deltaH in (20,48], got %.1f (rest=%.1f now=%.1f)", deltaRunning, restingComposerH, pv.ComposerH)
	}
	if bannerH := deltaRunning - 8; bannerH >= restingComposerH {
		t.Fatalf("expected running banner (%.1f) strictly shorter than resting composer (%.1f)", bannerH, restingComposerH)
	}
	saveMobileRenderPNG(t, dir, "bg-banner-mobile-running-warm-clay", tt)

	// Case B: Stalled background task on mobile -> two-row compact card with unclipped text + actions below.
	stalledSince := tt.Now().Add(-10 * time.Minute).UnixMilli()
	setSess(a, sess.ID, func(s *agentproto.Session) {
		s.Status = "running"
		s.BackgroundTaskCount = 1
		s.BackgroundTaskStalledSinceMs = stalledSince
		s.TurnStall = nil
	})
	tt.Frame()
	tt.Frame()

	stalledText := tx.AgentBackgroundTasksNoOutput(1, kit.FormatSidebarDuration(tx, 10*time.Minute))
	if !tt.HasText(stalledText) {
		t.Fatalf("expected stalled banner text %q", stalledText)
	}
	keepBtn := findTopButton(tt, tx.AgentTurnStallContinueButton("30m"))
	stopBtn = findTopButton(tt, tx.AgentStop())
	closeBtn = findTopButton(tt, tx.AgentDismissNotice())
	if keepBtn.Bounds.Y < closeBtn.Bounds.Y+closeBtn.Bounds.H-2 || stopBtn.Bounds.Y < closeBtn.Bounds.Y+closeBtn.Bounds.H-2 {
		t.Fatalf("expected Keep waiting & Stop on row 2 below close on mobile: close=%+v keep=%+v stop=%+v",
			closeBtn.Bounds, keepBtn.Bounds, stopBtn.Bounds)
	}
	if mobileRectsOverlap(keepBtn.Bounds, stopBtn.Bounds) || !verticalOverlap(keepBtn.Bounds, stopBtn.Bounds) {
		t.Fatalf("expected Keep waiting & Stop side-by-side without overlap: keep=%+v stop=%+v", keepBtn.Bounds, stopBtn.Bounds)
	}
	deltaStalled := pv.ComposerH - restingComposerH
	if deltaStalled <= 40 || deltaStalled > 84 {
		t.Fatalf("expected compact stalled banner deltaH in (40,84], got %.1f (rest=%.1f now=%.1f)", deltaStalled, restingComposerH, pv.ComposerH)
	}
	saveMobileRenderPNG(t, dir, "bg-banner-mobile-stalled-warm-clay", tt)

	// Verify Keep waiting (+30m) and close interactions work cleanly on mobile.
	tt.ClickAt(ui.Point{X: keepBtn.Bounds.X + keepBtn.Bounds.W/2, Y: keepBtn.Bounds.Y + keepBtn.Bounds.H/2})
	tt.Frame()
	if !tt.HasText(stalledText) {
		t.Fatalf("expected stalled banner still inspectable immediately after clicking Keep waiting")
	}
	tt.ClickAt(ui.Point{X: closeBtn.Bounds.X + closeBtn.Bounds.W/2, Y: closeBtn.Bounds.Y + closeBtn.Bounds.H/2})
	tt.Frame()
	if tt.HasText(stalledText) {
		t.Fatalf("expected stalled banner dismissed after clicking close button")
	}
	if diff := pv.ComposerH - restingComposerH; diff > 1 || diff < -1 {
		t.Fatalf("expected composer height to return to resting %.1f after dismiss, got %.1f", restingComposerH, pv.ComposerH)
	}

	// Case D: Active turn stall with command on mobile -> two-row card below close, no action overlap.
	turnStall := &agentproto.SessionStallState{
		SinceMs: tt.Now().Add(-6 * time.Minute).UnixMilli(),
		Command: "kubectl rollout status deployment/web",
	}
	setSess(a, sess.ID, func(s *agentproto.Session) {
		s.Status = "running"
		s.BackgroundTaskCount = 0
		s.BackgroundTaskStalledSinceMs = 0
		s.TurnStall = turnStall
	})
	tt.Frame()
	tt.Frame()
	turnStallText := chat.FormatAgentTurnStallText(tx, tt.Now(), turnStall)
	if !tt.HasText(turnStallText) {
		t.Fatalf("expected turn-stall text %q", turnStallText)
	}
	keepBtn = findTopButton(tt, tx.AgentTurnStallContinueButton("30m"))
	stopBtn = findTopButton(tt, tx.AgentStop())
	closeBtn = findTopButton(tt, tx.AgentDismissNotice())
	if keepBtn.Bounds.Y < closeBtn.Bounds.Y+closeBtn.Bounds.H-2 || stopBtn.Bounds.Y < closeBtn.Bounds.Y+closeBtn.Bounds.H-2 {
		t.Fatalf("expected turn-stall Keep waiting & Stop on row 2 below close: close=%+v keep=%+v stop=%+v",
			closeBtn.Bounds, keepBtn.Bounds, stopBtn.Bounds)
	}
	if mobileRectsOverlap(keepBtn.Bounds, stopBtn.Bounds) {
		t.Fatalf("expected turn-stall action buttons not to overlap: keep=%+v stop=%+v", keepBtn.Bounds, stopBtn.Bounds)
	}
	tt.ClickAt(ui.Point{X: stopBtn.Bounds.X + stopBtn.Bounds.W/2, Y: stopBtn.Bounds.Y + stopBtn.Bounds.H/2})
	tt.Frame()

	// Case C: Dark Obsidian Dusk on mobile (393x852), stalled background task.
	ad, _, _, sessD, blkD, _ := newMobileAdaptiveTestApp(t, false)
	ad.material = 0
	ad.prefs.Interface.Language = "en"
	ad.setLanguage("en")
	ad.prefs.Interface.Scheme = 2
	ad.prefs.Themes.DarkID = "obsidian-dusk"
	ad.invalidateThemeCache()
	txD := ad.tx()
	seedLongScrollSession(t, ad, sessD.ID, t.TempDir(), 4)
	ad.chatCtrl().SwitchBlockSession(blkD, sessD.ID)
	pvD := ad.chatCtrl().State.EnsurePaneView(blkD.ID)
	pvD.OpenAtNewest()
	ttD := ui.NewTesterWith(ad.view, 393, 852, ui.TesterOptions{Now: time.Now(), Preferences: mobilePrefs, Dark: true})
	t.Cleanup(ttD.Close)
	ttD.SetInsets(59, 0, 34, 0)
	setSess(ad, sessD.ID, func(s *agentproto.Session) {
		s.Status = "running"
		s.BackgroundTaskCount = 1
		s.BackgroundTaskStalledSinceMs = ttD.Now().Add(-10 * time.Minute).UnixMilli()
	})
	ttD.Frame()
	ttD.Frame()
	if !ttD.HasText(txD.AgentBackgroundTasksNoOutput(1, kit.FormatSidebarDuration(txD, 10*time.Minute))) {
		t.Fatal("expected dark stalled banner text")
	}
	saveMobileRenderPNG(t, dir, "bg-banner-mobile-stalled-dark", ttD)

	// 2. Desktop wide viewport (1360x840, Warm Clay Light) -> stalled background task stays single-row.
	aw, _, _, sessW, blkW, _ := newMobileAdaptiveTestApp(t, true)
	aw.material = 0
	aw.prefs.Interface.Language = "en"
	aw.setLanguage("en")
	aw.prefs.Interface.Scheme = 1
	aw.prefs.Themes.LightID = "warm-clay-light"
	aw.invalidateThemeCache()
	txW := aw.tx()
	seedLongScrollSession(t, aw, sessW.ID, t.TempDir(), 4)
	aw.chatCtrl().SwitchBlockSession(blkW, sessW.ID)
	pvW := aw.chatCtrl().State.EnsurePaneView(blkW.ID)
	ttW := ui.NewTesterWith(aw.view, 1360, 840, ui.TesterOptions{
		Now:         time.Now(),
		Preferences: ui.Preferences{Pointer: ui.PointerFine, ReduceMotion: true}, Dark: false,
	})
	t.Cleanup(ttW.Close)
	ttW.Frame()
	ttW.Frame()
	restingDesktopH := pvW.ComposerH

	setSess(aw, sessW.ID, func(s *agentproto.Session) {
		s.Status = "running"
		s.BackgroundTaskCount = 1
		s.BackgroundTaskStalledSinceMs = ttW.Now().Add(-10 * time.Minute).UnixMilli()
	})
	ttW.Frame()
	ttW.Frame()

	keepW := findTopButton(ttW, txW.AgentTurnStallContinueButton("30m"))
	stopW := findTopButton(ttW, txW.AgentStop())
	closeW := findTopButton(ttW, txW.AgentDismissNotice())
	if !verticalOverlap(keepW.Bounds, stopW.Bounds) || !verticalOverlap(stopW.Bounds, closeW.Bounds) ||
		!(keepW.Bounds.X+keepW.Bounds.W <= stopW.Bounds.X && stopW.Bounds.X+stopW.Bounds.W <= closeW.Bounds.X) {
		t.Fatalf("expected desktop stalled banner single-row order Keep -> Stop -> Close: keep=%+v stop=%+v close=%+v",
			keepW.Bounds, stopW.Bounds, closeW.Bounds)
	}
	if deltaW := pvW.ComposerH - restingDesktopH; deltaW <= 20 || deltaW > 46 {
		t.Fatalf("expected desktop stalled banner height <= 38pt (deltaH <= 46), got deltaH=%.1f", deltaW)
	}
	saveMobileRenderPNG(t, dir, "bg-banner-desktop-stalled-warm-clay", ttW)
}

func TestAgentGlobalBannersMobileHarmony(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	verticalOverlap := func(a, b ui.Rect) bool {
		return a.Y < b.Y+b.H && b.Y < a.Y+a.H
	}
	findBottomButton := func(tt *ui.Tester, name string) ui.AccessInfo {
		t.Helper()
		var best ui.AccessInfo
		found := false
		for _, node := range tt.AccessAll() {
			if node.Role == ui.RoleButton && node.Name == name && node.Bounds.W > 0 && node.Bounds.H > 0 {
				if !found || node.Bounds.Y > best.Bounds.Y {
					best = node
					found = true
				}
			}
		}
		if !found {
			t.Fatalf("missing button %q", name)
		}
		return best
	}

	a, _, proj, sess, blk, sv := newMobileAdaptiveTestApp(t, false)
	a.material = 0
	a.prefs.Interface.Language = "en"
	a.setLanguage("en")
	a.prefs.Interface.Scheme = 1
	a.prefs.Themes.LightID = "warm-clay-light"
	a.prefs.Interface.HideModelServiceTierWarnings = false
	a.invalidateThemeCache()
	tx := a.tx()

	seedLongScrollSession(t, a, sess.ID, t.TempDir(), 4)
	a.chatCtrl().SwitchBlockSession(blk, sess.ID)
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.OpenAtNewest()

	mobilePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(a.inWindow(), 393, 852, ui.TesterOptions{Now: time.Now(), Preferences: mobilePrefs, Dark: false})
	t.Cleanup(tt.Close)
	tt.SetInsets(59, 0, 34, 0)

	// 1. Timeline session notices (ModelReroute + Warning) + TurnError with Verify & Retry on mobile.
	sv.ModelReroute = "gpt-5.4"
	sv.Warnings = []string{"Fast mode fell back to standard capacity for this turn."}
	pv.Draft = "retry prompt"
	sv.SetTurnError("403 Verification required to continue.", "", "https://accounts.google.com/v3/signin/continue?dsh=test123")
	tt.Frame()
	tt.Frame()

	if !tt.HasText(tx.AgentModelReroutedFmt("gpt-5.4")) || !tt.HasText("Fast mode fell back to standard capacity for this turn.") {
		t.Fatal("expected reroute and warning session notices visible")
	}
	verifyBtn := findBottomButton(tt, tx.AgentVerifyGoogleAccount())
	retryBtn := findBottomButton(tt, tx.AgentRetryAction())
	errClose := findBottomButton(tt, tx.AgentDismissNotice())
	if verifyBtn.Bounds.Y < errClose.Bounds.Y+errClose.Bounds.H-2 || retryBtn.Bounds.Y < errClose.Bounds.Y+errClose.Bounds.H-2 {
		t.Fatalf("expected Verify & Retry stacked below error close button: close=%+v verify=%+v retry=%+v",
			errClose.Bounds, verifyBtn.Bounds, retryBtn.Bounds)
	}
	if mobileRectsOverlap(verifyBtn.Bounds, retryBtn.Bounds) || !verticalOverlap(verifyBtn.Bounds, retryBtn.Bounds) {
		t.Fatalf("expected Verify & Retry side-by-side without overlap: verify=%+v retry=%+v", verifyBtn.Bounds, retryBtn.Bounds)
	}
	saveMobileRenderPNG(t, dir, "global-banners-mobile-notices-warm-clay", tt)

	// 2. Sidechat waiting-for-approval banner on mobile.
	sv.ModelReroute = ""
	sv.Warnings = nil
	sv.ClearTurnError()
	pv.Draft = ""
	a.chatCtrl().State.Index.Sessions = append(a.chatCtrl().State.Index.Sessions, agentproto.Session{
		ID:        "side-wait-mobile",
		ProjectID: proj.ID,
		Title:     "Check deploy script",
		Lineage: agentproto.SessionLineage{
			Kind:            agentproto.LineageKindSideChatFleeting,
			ParentSessionID: sess.ID,
		},
		CreatedAt: 100,
	})
	sideSV := a.chatCtrl().State.EnsureSessionView("side-wait-mobile")
	sideSV.PendingRequests = []agentproto.PendingRequest{{
		ID:        "req-side-mobile",
		SessionID: "side-wait-mobile",
		Kind:      agentproto.PendingRequestCommandExecution,
		Command:   "kubectl get pods",
	}}
	tt.Frame()
	tt.Frame()

	if !tt.HasText(tx.AgentSideChatWaitingApproval()) {
		t.Fatal("expected sidechat waiting approval banner")
	}
	sideOpenBtn := findBottomButton(tt, tx.AgentSideChatOpenApproval())
	sideLinkBtn := findBottomButton(tt, "Check deploy script")
	sideCloseBtn := findBottomButton(tt, tx.AgentDismissNotice())
	if sideOpenBtn.Bounds.Y < sideCloseBtn.Bounds.Y+sideCloseBtn.Bounds.H-2 {
		t.Fatalf("expected sidechat action button stacked below close on mobile: close=%+v open=%+v", sideCloseBtn.Bounds, sideOpenBtn.Bounds)
	}
	if mobileRectsOverlap(sideLinkBtn.Bounds, sideOpenBtn.Bounds) {
		t.Fatalf("expected sidechat link pill and open action not to overlap: link=%+v open=%+v", sideLinkBtn.Bounds, sideOpenBtn.Bounds)
	}
	saveMobileRenderPNG(t, dir, "global-banners-mobile-sidechat-warm-clay", tt)
	sideSV.PendingRequests = nil

	// 3. Composer internal ModalityMismatch + MicDenied notices on mobile.
	claudeModels := []agentproto.ModelOption{
		{ID: "claude-text", Model: "claude-text", DisplayName: "Claude Text", InputModalities: []string{"text"}},
		{ID: "claude-vision", Model: "claude-vision", DisplayName: "Claude Vision", IsDefault: true, InputModalities: []string{"text", "image"}},
	}
	a.settingsCtrl().ApplyClaudeStatus(kit.LocalServerID, agentproto.ClaudeStatus{
		Installed: true,
		Probed:    true,
		Models:    claudeModels,
	})
	for i := range a.chatCtrl().State.Index.Sessions {
		if a.chatCtrl().State.Index.Sessions[i].ID == sess.ID {
			a.chatCtrl().State.Index.Sessions[i].UserSelection = agentproto.NewUserSelectionProfile(agentproto.EngineClaude, "claude-text", "", "")
		}
	}
	pv.PickerUI.EngineOverride = agentproto.EngineClaude
	pv.PickerUI.ModelOverride = "claude-text"
	pv.Attachments = []string{filepath.Join(t.TempDir(), "screen.png")}
	pv.TriggerUI.MicDenied = true
	pv.TriggerUI.MicDeniedMsg = "Microphone permission is off in System Settings."
	tt.Frame()
	tt.Frame()

	micSettingsBtn := findBottomButton(tt, tx.AgentVoiceOpenSettings())
	var micCloseBtn ui.AccessInfo
	for _, node := range tt.AccessAll() { // the upper of the two
		if node.Name == tx.AgentDismissNotice() && (micCloseBtn.Name == "" || node.Bounds.Y < micCloseBtn.Bounds.Y) {
			micCloseBtn = node
		}
	}
	if micSettingsBtn.Bounds.Y < micCloseBtn.Bounds.Y+micCloseBtn.Bounds.H-2 {
		t.Fatalf("expected MicDenied Open Settings stacked below close: close=%+v btn=%+v", micCloseBtn.Bounds, micSettingsBtn.Bounds)
	}
	modSwitchBtn := findBottomButton(tt, tx.AgentModalitySwitchModel())
	modCloseBtn := findBottomButton(tt, tx.AgentDismissNotice())
	if modSwitchBtn.Bounds.Y < modCloseBtn.Bounds.Y+modCloseBtn.Bounds.H-2 {
		t.Fatalf("expected ModalityMismatch Switch model stacked below close: close=%+v btn=%+v", modCloseBtn.Bounds, modSwitchBtn.Bounds)
	}
	saveMobileRenderPNG(t, dir, "global-banners-mobile-composer-inner-warm-clay", tt)

	// 4. Provider setup pill notice with 2 actions (Claude Sign in + Refresh) on mobile.
	pv.Attachments = nil
	pv.TriggerUI.MicDenied = false
	pv.TriggerUI.MicDeniedMsg = ""
	pv.Draft = ""
	a.settingsCtrl().ApplyClaudeStatus(kit.LocalServerID, agentproto.ClaudeStatus{
		Installed:  true,
		Probed:     true,
		AuthStatus: agentproto.ClaudeAuthStatusUnauthenticated,
		Models:     claudeModels,
	})
	tt.Frame()
	tt.Frame()

	if !tt.HasText(tx.ClaudeStatusAuthRequired()) {
		t.Fatal("expected Claude sign-in pill notice")
	}
	signInBtn := findBottomButton(tt, tx.ClaudeBannerSignInAction())
	refreshBtn := findBottomButton(tt, tx.ClaudeBannerRefreshAction())
	pillCloseBtn := findBottomButton(tt, tx.AgentDismissNotice())
	if signInBtn.Bounds.Y < pillCloseBtn.Bounds.Y+pillCloseBtn.Bounds.H-2 || refreshBtn.Bounds.Y < pillCloseBtn.Bounds.Y+pillCloseBtn.Bounds.H-2 {
		t.Fatalf("expected pill actions stacked below close on mobile: close=%+v signIn=%+v refresh=%+v",
			pillCloseBtn.Bounds, signInBtn.Bounds, refreshBtn.Bounds)
	}
	if mobileRectsOverlap(signInBtn.Bounds, refreshBtn.Bounds) || !verticalOverlap(signInBtn.Bounds, refreshBtn.Bounds) {
		t.Fatalf("expected Sign in & Refresh side-by-side without overlap: signIn=%+v refresh=%+v", signInBtn.Bounds, refreshBtn.Bounds)
	}
	saveMobileRenderPNG(t, dir, "global-banners-mobile-pill-actions-warm-clay", tt)
}

func TestAgentClaudePoolCooldownBannerRemoteSync(t *testing.T) {
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(t.TempDir(), "preferences.json"))

	const (
		remoteNode1   = "host:remote-1"
		remoteNode2   = "host:remote-2"
		remoteNode3   = "host:remote-3"
		remoteRawProj = "proj-r"
		rawSess1      = "sess-r1"
		rawSess2      = "sess-r2"
	)
	qualSess1 := qualifyServerEntityID(remoteNode1, rawSess1)
	qualSess2 := qualifyServerEntityID(remoteNode2, rawSess2)
	futureReset := time.Now().UTC().Add(3 * time.Minute).Format(time.RFC3339)

	gw := newFakeGateway("hostid:local-dev")
	sess1Meta := agentproto.Session{
		ID:            rawSess1,
		ProjectID:     remoteRawProj,
		Title:         "Remote rate limited",
		Status:        "idle",
		MessageCount:  1,
		LastError:     "Claude API rate limit reached. Try again later.",
		UserSelection: agentproto.NewUserSelectionProfile(agentproto.EngineClaude, "claude-opus-4-6", "", ""),
	}
	sess2Meta := agentproto.Session{
		ID:            rawSess2,
		ProjectID:     remoteRawProj,
		Title:         "Remote ClaudeStatus cooldown",
		Status:        "idle",
		MessageCount:  1,
		UserSelection: agentproto.NewUserSelectionProfile(agentproto.EngineClaude, "claude-opus-4-6", "", ""),
	}
	gw.bootstrap.MeshNodes = []kongrpc.MeshNodeSummary{
		{
			ID:     remoteNode1,
			HostID: "hostid:remote-1",
			Label:  "Remote 1",
			Online: true,
			AgentIndex: agentproto.IndexSnapshot{
				Projects: []agentproto.Project{{ID: remoteRawProj, Name: "Remote1", RootPath: "/srv/r1"}},
				Sessions: []agentproto.Session{sess1Meta},
			},
		},
		{
			ID:     remoteNode2,
			HostID: "hostid:remote-2",
			Label:  "Remote 2",
			Online: true,
			AgentIndex: agentproto.IndexSnapshot{
				Projects: []agentproto.Project{{ID: remoteRawProj, Name: "Remote2", RootPath: "/srv/r2"}},
				Sessions: []agentproto.Session{sess2Meta},
			},
		},
		{
			ID:     remoteNode3,
			HostID: "hostid:remote-3",
			Label:  "Remote 3",
			Online: true,
			AccountLimits: []kongproto.ProviderAccountLimits{{
				Driver:     kongproto.ProviderClaude,
				AccountKey: "claude:r3@example.com",
				CheckedAt:  time.Now().UTC().Format(time.RFC3339),
				Windows:    []kongproto.LimitWindow{{ID: "five_hour", UsedPercent: 100, ResetsAt: futureReset}},
			}},
		},
	}

	var limitsCalls1 atomic.Int32
	var limitsCalls2 atomic.Int32
	gw.Handle("provider.status", func(_ context.Context, _ string, raw json.RawMessage) (any, error) {
		var in struct {
			Driver string `json:"driver"`
		}
		_ = json.Unmarshal(raw, &in)
		if agentproto.NormalizeEngine(in.Driver) == agentproto.EngineClaude {
			return agentproto.BuildClaudeProviderStatusSnapshot("", agentproto.ClaudeStatus{
				Installed: true,
				Probed:    true,
				Models:    []agentproto.ModelOption{{ID: "claude-opus-4-6", Model: "claude-opus-4-6", DisplayName: "Opus 4.6"}},
			}), nil
		}
		return agentproto.ProviderStatusSnapshot{Driver: in.Driver}, nil
	})
	attachOrHydrate := func(_ context.Context, nodeID string, raw json.RawMessage) (any, error) {
		if nodeID == remoteNode2 {
			return agentproto.HydrateResult{Session: sess2Meta}, nil
		}
		return agentproto.HydrateResult{Session: sess1Meta}, nil
	}
	gw.Handle("agent.session.attach", attachOrHydrate)
	gw.Handle("agent.session.hydrate", attachOrHydrate)
	gw.Handle("usage.limits", func(_ context.Context, nodeID string, _ json.RawMessage) (any, error) {
		if nodeID == remoteNode2 {
			limitsCalls2.Add(1)
		} else if nodeID == remoteNode1 {
			limitsCalls1.Add(1)
		}
		return kongproto.LimitsSnapshot{
			HostID: nodeID,
			ReadAt: time.Now().UTC().Format(time.RFC3339),
			Accounts: []kongproto.ProviderAccountLimits{{
				Driver:     kongproto.ProviderClaude,
				AccountKey: "claude:" + nodeID,
				CheckedAt:  time.Now().UTC().Format(time.RFC3339),
				Windows:    []kongproto.LimitWindow{{ID: "five_hour", UsedPercent: 100, ResetsAt: futureReset}},
			}},
		}, nil
	})

	a := newApp()
	a.setTestGateway(gw)
	a.prefs.Interface.Language = "zh-Hans"
	a.motion = int(kit.MotionOff)

	// Bootstrap mesh node limits landed on remoteNode3 immediately.
	if snap, ok := a.usage.Limits[remoteNode3]; !ok || len(snap.Accounts) != 1 || snap.Accounts[0].AccountKey != "claude:r3@example.com" {
		t.Fatalf("expected bootstrap MeshNodes AccountLimits to populate %s, got ok=%v snap=%+v", remoteNode3, ok, snap)
	}

	// 1. Pre-populating remoteNode2 via ApplyClaudeStatus renders the cooldown banner with zero usage.limits RPCs.
	a.settingsCtrl().ApplyClaudeStatus(remoteNode2, agentproto.ClaudeStatus{
		Installed: true,
		Probed:    true,
		Models:    []agentproto.ModelOption{{ID: "claude-opus-4-6", Model: "claude-opus-4-6", DisplayName: "Opus 4.6"}},
		UsageLimits: &kongproto.ProviderAccountLimits{
			Driver:     kongproto.ProviderClaude,
			AccountKey: "claude:r2@example.com",
			CheckedAt:  time.Now().UTC().Format(time.RFC3339),
			Windows:    []kongproto.LimitWindow{{ID: "five_hour", UsedPercent: 100, ResetsAt: futureReset}},
		},
	})
	tt := newTester(t, a)
	a.chatCtrl().BindActivePaneToSession(qualSess2)
	tt.Frame()
	if !tt.HasText("Claude 账号池冷却中") {
		t.Fatalf("expected Claude pool cooldown banner on %s after ApplyClaudeStatus, texts=%v", qualSess2, tt.Texts())
	}
	if limitsCalls2.Load() != 0 {
		t.Fatalf("expected 0 usage.limits RPCs for %s when ClaudeStatus already supplied limits, got %d", remoteNode2, limitsCalls2.Load())
	}

	// Another login with room left does not help this chat, and one that is used up does not hold it back.
	for _, tc := range []struct {
		mine, other float64
		banner      bool
	}{{100, 5, true}, {5, 100, false}} {
		account := func(login string, used float64) kongproto.ProviderAccountLimits {
			return kongproto.ProviderAccountLimits{
				Driver: kongproto.ProviderClaude, AccountKey: "claude:" + login + "@example.com", Email: login + "@example.com", InstanceIDs: []string{login},
				CheckedAt: time.Now().UTC().Format(time.RFC3339),
				Windows:   []kongproto.LimitWindow{{ID: "five_hour", UsedPercent: used, ResetsAt: futureReset}},
			}
		}
		a.usage.Limits[remoteNode2] = kongproto.LimitsSnapshot{Accounts: []kongproto.ProviderAccountLimits{account("default", tc.mine), account("work", tc.other)}}
		tt.Frame()
		if tt.HasText("Claude 账号池冷却中") != tc.banner {
			t.Fatalf("this login %v%%, the other %v%%: banner=%v, texts=%v", tc.mine, tc.other, !tc.banner, tt.Texts())
		}
	}

	// 2. When remoteNode1 shows a Claude rate-limit turn error with empty usage.Limits, rendering triggers EnsureLimitsForServer and displays the banner.
	a.chatCtrl().BindActivePaneToSession(qualSess1)
	sv1 := a.chatCtrl().State.EnsureSessionView(qualSess1)
	sv1.SetTurnError("Claude API rate limit reached. Try again later.", "", "")
	tt.Frame()
	if limitsCalls1.Load() != 1 {
		t.Fatalf("expected 1 usage.limits fallback RPC for %s, got %d", remoteNode1, limitsCalls1.Load())
	}
	tt.Frame()
	if !tt.HasText("Claude 账号池冷却中") {
		t.Fatalf("expected Claude pool cooldown banner on %s after fallback fetch, texts=%v", qualSess1, tt.Texts())
	}
}

func TestAgentSessionWarningReadsAsCard(t *testing.T) {
	dir := os.Getenv("KONG_RENDER_DIR")
	raw := "MCP client for `codingspace-prod` timed out after 30 seconds. Add or adjust `startup_timeout_sec` in your config.toml:\n[mcp_servers.codingspace-prod]\nstartup_timeout_sec = XX"
	for _, tc := range []struct {
		name, lang string
		width      float32
		dark       bool
	}{
		{"desktop-light", "en", 1100, false},
		{"desktop-dark-zh", "zh-Hans", 1100, true},
		{"phone", "en", 393, false},
	} {
		a, _, _, sess, blk, sv := newMobileAdaptiveTestApp(t, false)
		a.prefs.Interface.Language = tc.lang
		a.setLanguage(tc.lang)
		a.prefs.Interface.Scheme = 1
		if tc.dark {
			a.prefs.Interface.Scheme = 2
		}
		a.prefs.Interface.HideModelServiceTierWarnings = false
		a.invalidateThemeCache()
		tx := a.tx()
		seedLongScrollSession(t, a, sess.ID, t.TempDir(), 2)
		a.chatCtrl().SwitchBlockSession(blk, sess.ID)
		a.chatCtrl().State.EnsurePaneView(blk.ID).OpenAtNewest()
		sv.Warnings = []string{raw, "Fast mode fell back to standard capacity for this turn."}

		prefs := ui.Preferences{ReduceMotion: true}
		if tc.width < 500 {
			prefs.Pointer, prefs.NoHover = ui.PointerCoarse, true
		}
		tt := ui.NewTesterWith(a.inWindow(), tc.width, 800, ui.TesterOptions{Now: time.Now(), Preferences: prefs, Dark: tc.dark})
		t.Cleanup(tt.Close)
		tt.Frame()
		tt.Frame()
		if !tt.HasText(tx.AgentMcpNotStartedFmt("codingspace-prod")) || !tt.HasText(tx.AgentMcpTimedOutFmt("30")) || tt.HasText(raw) {
			t.Fatalf("%s: expected the rewritten warning", tc.name)
		}
		saveMobileRenderPNG(t, dir, "session-warning-"+tc.name, tt)
		if err := tt.Click(tx.AgentMcpCopySetting()); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		tt.Frame()
		if !tt.HasText(tx.AgentCopiedMessage()) {
			t.Fatalf("%s: expected copy confirmation", tc.name)
		}
	}
}
