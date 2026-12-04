//go:build !ios && !android

package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/kilingzhang/fake-agent-sdk-go/fakeagent"

	"kong/internal/agentproto"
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
	tx := a.msg()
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
	tt.ClickAt(closeError.X+closeError.W/2, closeError.Y+closeError.H/2)
	tt.Frame()
	if tt.HasText(failure) || !tt.HasText(backgroundLabel) || !tt.HasText(prompt) || sv.TurnError != failure {
		t.Fatal("closing the error should only hide its banner")
	}

	closeTasks := closeBeside(tx.AgentStop())
	tt.ClickAt(closeTasks.X+closeTasks.W/2, closeTasks.Y+closeTasks.H/2)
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
	tt.ClickAt(closeError.X+closeError.W/2, closeError.Y+closeError.H/2)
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
	tx := a.msg()

	seedLongScrollSession(t, a, sess.ID, t.TempDir(), 4)
	a.chatCtrl().SwitchBlockSession(blk, sess.ID)
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.Creating.PinnedBottom = true

	mobilePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: mobilePrefs, Dark: false})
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
	keepBtn := findTopButton(tt, tx.AgentTurnStallContinueButton())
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
	tt.ClickAt(keepBtn.Bounds.X+keepBtn.Bounds.W/2, keepBtn.Bounds.Y+keepBtn.Bounds.H/2)
	tt.Frame()
	if !tt.HasText(stalledText) {
		t.Fatalf("expected stalled banner still inspectable immediately after clicking Keep waiting")
	}
	tt.ClickAt(closeBtn.Bounds.X+closeBtn.Bounds.W/2, closeBtn.Bounds.Y+closeBtn.Bounds.H/2)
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
	keepBtn = findTopButton(tt, tx.AgentTurnStallContinueButton())
	stopBtn = findTopButton(tt, tx.AgentStop())
	closeBtn = findTopButton(tt, tx.AgentDismissNotice())
	if keepBtn.Bounds.Y < closeBtn.Bounds.Y+closeBtn.Bounds.H-2 || stopBtn.Bounds.Y < closeBtn.Bounds.Y+closeBtn.Bounds.H-2 {
		t.Fatalf("expected turn-stall Keep waiting & Stop on row 2 below close: close=%+v keep=%+v stop=%+v",
			closeBtn.Bounds, keepBtn.Bounds, stopBtn.Bounds)
	}
	if mobileRectsOverlap(keepBtn.Bounds, stopBtn.Bounds) {
		t.Fatalf("expected turn-stall action buttons not to overlap: keep=%+v stop=%+v", keepBtn.Bounds, stopBtn.Bounds)
	}
	tt.ClickAt(stopBtn.Bounds.X+stopBtn.Bounds.W/2, stopBtn.Bounds.Y+stopBtn.Bounds.H/2)
	tt.Frame()

	// Case C: Dark Obsidian Dusk on mobile (393x852), stalled background task.
	ad, _, _, sessD, blkD, _ := newMobileAdaptiveTestApp(t, false)
	ad.material = 0
	ad.prefs.Interface.Language = "en"
	ad.setLanguage("en")
	ad.prefs.Interface.Scheme = 2
	ad.prefs.Themes.DarkID = "obsidian-dusk"
	ad.invalidateThemeCache()
	txD := ad.msg()
	seedLongScrollSession(t, ad, sessD.ID, t.TempDir(), 4)
	ad.chatCtrl().SwitchBlockSession(blkD, sessD.ID)
	pvD := ad.chatCtrl().State.EnsurePaneView(blkD.ID)
	pvD.Creating.PinnedBottom = true
	ttD := ui.NewTesterWith(ad.view, 393, 852, ui.TesterOptions{Preferences: mobilePrefs, Dark: true})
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
	txW := aw.msg()
	seedLongScrollSession(t, aw, sessW.ID, t.TempDir(), 4)
	aw.chatCtrl().SwitchBlockSession(blkW, sessW.ID)
	pvW := aw.chatCtrl().State.EnsurePaneView(blkW.ID)
	ttW := ui.NewTesterWith(aw.view, 1360, 840, ui.TesterOptions{
		Preferences: ui.Preferences{Pointer: ui.PointerFine, ReduceMotion: true}, Dark: false,
	})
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

	keepW := findTopButton(ttW, txW.AgentTurnStallContinueButton())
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
	tx := a.msg()

	seedLongScrollSession(t, a, sess.ID, t.TempDir(), 4)
	a.chatCtrl().SwitchBlockSession(blk, sess.ID)
	pv := a.chatCtrl().State.EnsurePaneView(blk.ID)
	pv.Creating.PinnedBottom = true

	mobilePrefs := ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}
	tt := ui.NewTesterWith(a.view, 393, 852, ui.TesterOptions{Preferences: mobilePrefs, Dark: false})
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
	micCloseBtn := findBottomButton(tt, tx.AgentRemoveChip())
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
