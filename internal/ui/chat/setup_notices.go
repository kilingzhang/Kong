package chat

import (
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

// setup is what the agent of the next message needs before it can work, on the
// computer where it will.
type setup struct {
	chatPane
}

// setupNotices show what the agent still needs. They block the next message, so
// they stand over the message box, where the user reads and acts.
func (cp chatPane) setupNotices() {
	u := setup{cp}
	u.notices("setup-"+cp.Blk.ID, u.all)
	u.mcpSignIns()
	u.antigravitySignIn()
}

func (u setup) server() string {
	return pathfmt.NormalizeServerID(u.paneExecutionServerID(u.Blk, u.Pv))
}

func (u setup) driver() string { return agentproto.NormalizeEngine(u.engine()) }

func (u setup) model() string {
	model, _, _, _ := u.AgentResolvePaneTurnOptions(u.Blk, u.Pv)
	return model
}

// all are the notices that say one thing.
func (u setup) all() []notice {
	driver, sid := u.driver(), u.server()
	switch {
	case driver == agentproto.EngineClaude:
		return some(u.claude(sid))
	case driver == agentproto.EngineFake || len(u.mcpPrompts()) > 0:
		return nil
	case kit.IsSecondaryOptionalCLIDriver(driver):
		return some(u.cli(sid, driver))
	case driver == agentproto.EngineCodex:
		return append(u.codex(sid), some(u.daemon())...)
	case driver == agentproto.EngineAntigravity:
		return some(u.antigravity(sid))
	}
	return nil
}

// some are the notices that say something.
func some(all ...notice) []notice {
	var out []notice
	for _, n := range all {
		if n.Text != "" {
			n.Stacked = n.Stacked && len(n.Actions) > 0
			out = append(out, n)
		}
	}
	return out
}

// auth has sid sign in to an agent, or stop waiting for it, as method says.
func (u setup) auth(run func(sid, method string, params any, timeout time.Duration), sid, driver, method string, timeout time.Duration) func() {
	return func() { run(sid, "provider.auth."+method, map[string]any{"driver": driver}, timeout) }
}

func (u setup) claude(sid string) notice {
	st, loaded := u.Host.ClaudeStatusForServer(sid)
	here := sid == gateway.LocalServerID
	if !loaded && !(here && u.State.BinExtB.ExtBinaryLoaded[agentproto.EngineClaude]) {
		return notice{}
	}
	bin := u.gwMgr.CurrentExternalCLIBinaryState(agentproto.EngineClaude)
	installed := st.Installed
	if !loaded {
		installed = bin.Installed
	}
	if !installed && here {
		n := notice{Key: "claude-missing", Status: "warning", Text: u.Tx.ClaudeStatusMissingBinary(), About: string(bin.Phase) + "|", Stacked: u.noticesStack()}
		if kit.BinaryPhaseActive(bin.Phase) {
			if line := strings.TrimSpace(bin.ProgressLine); line != "" {
				n.Text += " · " + line
			}
			return n
		}
		n.Actions = []noticeAction{{Label: u.Tx.ClaudeBannerInstallAction(), Variant: kit.NoticeActionAccentTint, Run: func() {
			u.gwMgr.InstallExternalCLIBinaryAsync(agentproto.EngineClaude)
		}}}
		return n
	}
	if !loaded {
		return notice{}
	}
	if phase := st.AuthState.Phase; phase == agentproto.ClaudeAuthPhaseStarting || phase == agentproto.ClaudeAuthPhaseWaiting {
		return u.claudeSigningIn(sid, st)
	}
	if st.AuthStatus == agentproto.ClaudeAuthStatusUnauthenticated {
		return notice{Key: "claude-sign-in", Status: "warning", Text: u.Tx.ClaudeStatusAuthRequired(), Stacked: u.noticesStack(), Actions: []noticeAction{
			{Label: u.Tx.ClaudeBannerSignInAction(), Variant: kit.NoticeActionAccentTint, Run: u.auth(u.Host.RunClaudeRPCForServer, sid, agentproto.EngineClaude, "login", 20*time.Second)},
			{Label: u.Tx.ClaudeBannerRefreshAction(), Run: func() { u.Host.RefreshClaudeStatusForServerAsync(sid, true) }},
		}}
	}
	if reason := u.Host.ClaudeSendBlockReason(u.Tx, sid, agentproto.EngineClaude, u.model()); reason != "" {
		return notice{Key: "claude-blocked", Status: "warning", Text: reason}
	}
	if len(u.mcpPrompts()) == 0 && st.Config.IdleCompactionMode != agentproto.ClaudeIdleCompactionNever {
		return u.claudeCompacts(st)
	}
	return notice{}
}

func (u setup) claudeSigningIn(sid string, st agentproto.ClaudeStatus) notice {
	link := strings.TrimSpace(st.AuthState.AuthorizationURL)
	n := notice{Key: "claude-signing-in", Status: "info", Text: u.Tx.ClaudeStatusStartingAuth(), About: string(st.AuthState.Phase) + "|" + st.AuthState.AuthorizationURL, Stacked: u.noticesStack()}
	if st.AuthState.Phase == agentproto.ClaudeAuthPhaseWaiting {
		n.Text = u.Tx.ClaudeStatusWaitingAuth()
	}
	if link != "" {
		n.Actions = append(n.Actions, u.opens(u.Tx.AgyBannerOpenLinkAction(), sid, link))
	}
	n.Actions = append(n.Actions, noticeAction{Label: u.Tx.CodexBinCancelAction(), Run: u.auth(u.Host.RunClaudeRPCForServer, sid, agentproto.EngineClaude, "cancel", 10*time.Second)})
	return n
}

// opens is the button that opens a page to sign in on.
func (u setup) opens(label, sid, link string) noticeAction {
	return noticeAction{Label: label, Variant: kit.NoticeActionAccentTint, Run: func() { u.AgentOpenInternalURL(u.Blk.ID, sid, link) }}
}

// claudeCompacts offers to compact a long chat that Claude would read anew in
// full, now that its cache of it ran out.
func (u setup) claudeCompacts(st agentproto.ClaudeStatus) notice {
	id, sv := u.sid(), u.Sv
	if id == "" || sv == nil || sv.Compacting {
		return notice{}
	}
	sess := u.Sess()
	if sess.EffectiveEngine() != agentproto.EngineClaude || sess.HasActiveWork() {
		return notice{}
	}
	tokens, at := agentSnapshotContextTokens(sv.TokenUsage), sess.UpdatedAt
	if tokens < agentproto.ClaudeCompactionSuggestionMinTokens || at <= 0 || u.State.ClaudePrompts.dismissedCompact[id] == at ||
		time.Since(time.UnixMilli(at)) < u.Host.ClaudePromptCacheTTL(st) || lastContextActionWasCompaction(sv.Items) {
		return notice{}
	}
	answered := func() {
		if u.State.ClaudePrompts.dismissedCompact == nil {
			u.State.ClaudePrompts.dismissedCompact = make(map[string]int64)
		}
		u.State.ClaudePrompts.dismissedCompact[id] = u.Sess().UpdatedAt
	}
	return notice{Key: "claude-compact", Status: "info", Lasts: true, Stacked: u.noticesStack(),
		Text: u.Tx.ClaudeBannerStaleCompactFmt(u.Host.FormatClaudeCompactTokenCount(tokens)),
		Actions: []noticeAction{
			{Label: u.Tx.ClaudeBannerCompactAction(), Variant: kit.NoticeActionAccentTint, Run: func() {
				answered()
				u.agentCompactSession(id)
			}},
			{Label: u.Tx.ClaudeBannerKeepAction(), Run: answered},
		}}
}

func secondaryCLILoginCommand(engine string) string {
	switch agentproto.NormalizeEngine(engine) {
	case agentproto.EngineCursor:
		return "cursor-agent login"
	case agentproto.EngineGrok:
		return "grok login"
	case agentproto.EngineOpenCode:
		return "opencode auth login"
	case agentproto.EnginePi:
		return "pi (/login)"
	case agentproto.EngineKimi:
		return "kimi login"
	default:
		return ""
	}
}

// settings opens the page of the agents of sid.
func (u setup) settings(sid string) noticeAction {
	return noticeAction{Label: u.Tx.AgyBannerSettingsAction(), Run: func() { u.Host.OpenDeviceSettingsForHost(sid, "agents") }}
}

func (u setup) cli(sid, driver string) notice {
	st, loaded := u.gwMgr.ExternalCLIBinaryStateForServer(sid, driver)
	if !loaded || !st.Installed || st.AuthStatus != agentproto.ExternalCLIAuthUnauthenticated {
		return notice{}
	}
	return notice{Key: "cli-sign-in-" + driver, Status: "warning", Stacked: u.noticesStack(),
		Text: u.Tx.ExtCliAuthRequiredBannerFmt(u.Host.EngineDisplayLabel(u.Tx, driver), secondaryCLILoginCommand(driver)),
		Actions: []noticeAction{{Label: u.Tx.ClaudeBannerRefreshAction(), Run: func() {
			u.gwMgr.RefreshExternalCLIBinariesForServerAsync(sid)
			u.gwMgr.RefreshExternalEngineModelsAsync(sid, driver, true)
		}}, u.settings(sid)}}
}

// daemon says that Kong lost the program that runs Codex.
func (u setup) daemon() notice {
	return notice{Key: "daemon", Status: "error", Text: u.State.ProviderStat.DaemonErr, Stacked: u.noticesStack(), Actions: []noticeAction{
		{Label: u.Tx.AgentDaemonErrorRetry(), Variant: kit.NoticeActionDangerTint, Run: u.agentReconnectDaemon},
	}}
}

func (u setup) codex(sid string) []notice {
	st, loaded := u.CodexStatusForServer(sid)
	if !loaded {
		return nil
	}
	if strings.TrimSpace(st.CodexPath) == "" && !st.Running && strings.TrimSpace(st.ServerVersion) == "" {
		if sid == gateway.LocalServerID {
			return some(u.codexMissing())
		}
		return some(notice{Key: "codex-missing", Status: "warning", Text: u.Tx.CodexStatusMissingBinary()})
	}
	phase := st.AuthState.Phase
	switch {
	case phase == agentproto.CodexAuthPhaseStarting, phase == agentproto.CodexAuthPhaseWaiting:
		return some(u.codexSigningIn(sid, st))
	case phase == agentproto.CodexAuthPhaseFailed, phase == agentproto.CodexAuthPhaseCancelled, st.Account.RequiresOpenaiAuth && !st.Account.SignedIn:
		return some(u.codexSignIn(sid, st), u.codexStarts())
	}
	return some(u.codexStarts())
}

func (u setup) codexMissing() notice {
	bin, missing := u.Host.CurrentCodexBinaryState(), u.Tx.CodexStatusMissingBinary()
	active := kit.BinaryPhaseActive(bin.Phase)
	if !u.gwMgr.HasControlBackendFor(gateway.LocalServerID) || !bin.CanInstallManaged && !active {
		return notice{Key: "codex-missing", Status: "warning", Text: missing}
	}
	n := notice{Key: "codex-install", Status: "warning", Text: missing, About: string(bin.Phase) + "|", Stacked: u.noticesStack()}
	if active {
		n.Text += " · " + kit.CodexBinStatusSummary(u.Tx, bin)
	} else if problem := kit.CodexBinErrorMessage(u.Tx, bin); problem != "" && bin.Phase == agentproto.BinaryPhaseFailed {
		n.Text, n.About = problem, problem
	}
	n.Actions = []noticeAction{u.installs(bin, u.State.BinCodex.BinaryReqBusy, u.Tx.CodexBinInstallAction(), func() { u.Host.InstallCodexBinaryAsync(false) }, u.Host.CancelCodexBinaryInstallAsync)}
	return n
}

// installs is the button that fetches an agent's program, tries it again, or
// stops it.
func (u setup) installs(bin agentproto.ProviderBinaryState, busy bool, label string, install, cancel func()) noticeAction {
	switch bin.Phase {
	case agentproto.BinaryPhaseDownloading, agentproto.BinaryPhaseUpdating:
		return noticeAction{Label: u.Tx.CodexBinCancelAction(), Off: busy, Run: cancel}
	case agentproto.BinaryPhaseFailed, agentproto.BinaryPhaseCancelled:
		label = u.Tx.CodexBinRetryAction()
	}
	return noticeAction{Label: label, Variant: kit.NoticeActionAccentTint, Off: busy || kit.BinaryPhaseActive(bin.Phase), Run: install}
}

// codexStarts tells what Codex waits for as it takes up a chat.
func (u setup) codexStarts() notice {
	if u.sid() == "" || u.Sv == nil || u.Sv.Startup.Phase == "" {
		return notice{}
	}
	at := u.Sv.Startup
	n := notice{Key: "codex-starts", Status: "info", Text: u.Tx.CodexStartingResume(), About: at.Phase + "|" + at.Detail}
	if detail := strings.TrimSpace(at.Detail); at.Phase == "mcp" && detail != "" {
		n.Text = u.Tx.CodexStartingMcpFmt(detail)
	}
	return n
}

func (u setup) codexSignIn(sid string, st agentproto.DaemonStatus) notice {
	text, label := u.Tx.CodexStatusAuthRequired(), u.Tx.CodexAccountSignInAction()
	switch st.AuthState.Phase {
	case agentproto.CodexAuthPhaseFailed:
		text, label = kit.CodexAuthErrorMessage(u.Tx, st.AuthState.Message), u.Tx.CodexAccountRetryAction()
	case agentproto.CodexAuthPhaseCancelled:
		text, label = u.Tx.CodexAccountSignInCancelled(), u.Tx.CodexAccountRetryAction()
	}
	return notice{Key: "codex-sign-in", Status: "warning", Text: text, About: st.AuthState.Phase, Stacked: u.noticesStack(), Actions: []noticeAction{
		{Label: label, Variant: kit.NoticeActionAccentTint, Run: u.auth(u.Host.RunCodexAuthRPCForServer, sid, agentproto.EngineCodex, "login", 30*time.Second)},
		{Label: u.Tx.CodexAccountRefreshAction(), Run: func() { u.RefreshCodexStatusForServerAsync(sid) }},
	}}
}

func (u setup) codexSigningIn(sid string, st agentproto.DaemonStatus) notice {
	link, code := strings.TrimSpace(st.AuthState.VerificationURL), strings.TrimSpace(st.AuthState.UserCode)
	n := notice{Key: "codex-signing-in", Status: "info", Text: u.Tx.CodexAccountStarting(), About: st.AuthState.Phase + "|" + link + "|" + code, Stacked: u.noticesStack()}
	if st.AuthState.Phase == agentproto.CodexAuthPhaseWaiting {
		n.Text = u.Tx.CodexAccountWaiting()
		if code != "" {
			n.Text = u.Tx.CodexAccountWaitingCodeFmt(code)
		}
	}
	if link != "" {
		n.Actions = append(n.Actions, u.opens(u.Tx.CodexAccountOpenPageAction(), sid, link))
	}
	if code != "" {
		n.Actions = append(n.Actions, noticeAction{Label: u.Tx.CodexAccountCopyCodeAction(), Run: copies(code)})
	}
	n.Actions = append(n.Actions, noticeAction{Label: u.Tx.CodexBinCancelAction(), Run: u.auth(u.Host.RunCodexAuthRPCForServer, sid, agentproto.EngineCodex, "cancel", 10*time.Second)})
	return n
}

// antigravity is what it needs besides the page to sign in on, which has a card
// of its own.
func (u setup) antigravity(sid string) notice {
	st, loaded := u.AntigravityStatusForServer(sid)
	switch {
	case !loaded:
		return notice{}
	case !st.Installed && sid == gateway.LocalServerID:
		return u.antigravityMissing()
	case !st.Installed:
		return notice{Key: "agy-missing", Status: "warning", Text: u.Tx.AgyStatusMissingBinary()}
	case antigravitySignsIn(st):
		return notice{}
	case !st.Account.SignedIn:
		text := u.Tx.AgyStatusAuthRequired()
		if st.AuthState.Phase == agentproto.AntigravityAuthPhaseFailed && strings.TrimSpace(st.AuthState.Message) != "" {
			text = st.AuthState.Message
		}
		return notice{Key: "agy-sign-in", Status: "warning", Text: text, Stacked: u.noticesStack(), Actions: []noticeAction{
			{Label: u.Tx.AgyBannerSignInAction(), Variant: kit.NoticeActionAccentTint, Off: u.State.ProviderStat.AgySettings.Busy,
				Run: u.auth(u.Host.RunAntigravityAuthRPCForServer, sid, agentproto.EngineAntigravity, "login", 20*time.Second)},
			u.settings(sid),
		}}
	case st.Error != "":
		return notice{Key: "agy-error", Status: "warning", Text: st.Error}
	}
	return notice{Key: "agy-blocked", Status: "warning", Text: u.Host.AntigravitySendBlockReason(u.Tx, sid, u.engine(), u.model())}
}

func (u setup) antigravityMissing() notice {
	bin := u.Host.CurrentAntigravityBinaryState()
	n := notice{Key: "agy-install", Status: "warning", Text: u.Tx.AgyStatusMissingBinary(), About: string(bin.Phase) + "|", Stacked: u.noticesStack()}
	active := kit.BinaryPhaseActive(bin.Phase)
	if active {
		n.Text += " · " + kit.AgyBinStatusSummary(u.Tx, bin)
	} else if problem := kit.AgyBinErrorMessage(u.Tx, bin); problem != "" && bin.Phase == agentproto.BinaryPhaseFailed {
		n.Text, n.About = problem, problem
	}
	act := u.installs(bin, u.State.BinExtA.AgyBinaryReqBusy, u.Tx.AgyBinInstallAction(), func() { u.gwMgr.InstallAntigravityBinaryAsync(false) }, u.gwMgr.CancelAntigravityBinaryInstallAsync)
	if bin.Phase == agentproto.BinaryPhaseDownloading || bin.Phase == agentproto.BinaryPhaseUpdating {
		n.Actions = []noticeAction{act}
		return n
	}
	if bin.CanInstallManaged && u.gwMgr.HasControlBackendFor(gateway.LocalServerID) {
		n.Actions = []noticeAction{act}
	}
	n.Actions = append(n.Actions, noticeAction{Label: u.Tx.AgyBannerSettingsAction(), Run: func() { u.Host.OpenSettingsCategory("agents") }})
	return n
}

func antigravitySignsIn(st agentproto.AntigravityStatus) bool {
	switch st.AuthState.Phase {
	case agentproto.AntigravityAuthPhaseStarting, agentproto.AntigravityAuthPhaseWaiting, agentproto.AntigravityAuthPhaseVerifying:
		return true
	}
	return false
}

// antigravitySignIn is the card that waits while the user signs in on a page,
// and takes the address that page ends on.
func (u setup) antigravitySignIn() {
	waits := func() agentproto.AntigravityStatus {
		if u.driver() != agentproto.EngineAntigravity || u.sid() != "" && len(u.mcpPrompts()) > 0 {
			return agentproto.AntigravityStatus{}
		}
		if st, loaded := u.AntigravityStatusForServer(u.server()); loaded && st.Installed && antigravitySignsIn(st) {
			return st
		}
		return agentproto.AntigravityStatus{}
	}
	stat, closed := &u.State.ProviderStat, live.Keep[string]("agy-closed-"+u.Blk.ID)
	about := func() string {
		st := waits()
		if st.AuthState.Phase == "" {
			return ""
		}
		return string(st.AuthState.Phase) + "|" + strings.TrimSpace(st.AuthState.AuthorizationURL)
	}
	live.Sync(func() {
		if about() != *closed {
			*closed = ""
		}
		if link := strings.TrimSpace(waits().AuthState.AuthorizationURL); link != "" && u.Host.RuntimeReady() && stat.AntigravityAutoOpened != link {
			stat.AntigravityAutoOpened = link
			u.AgentOpenInternalURL(u.Blk.ID, u.server(), link)
		}
	})
	live.Show(func() bool { return about() != *closed }, func() {
		u.antigravityCard(func() string { return waits().AuthState.Phase },
			func() string { return strings.TrimSpace(waits().AuthState.AuthorizationURL) }, func() { *closed = about() })
	})
}
