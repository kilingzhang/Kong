package settings

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

type CodexAuthUIState struct {
	Busy map[string]bool
	Err  map[string]string
}

func (s *Controller) codexAuthBusyForServer(serverID string) bool {
	if s == nil || s.CodexAuth.Busy == nil {
		return false
	}
	return s.CodexAuth.Busy[kit.NormalizeServerID(serverID)]
}

func (s *Controller) setCodexAuthBusy(serverID string, busy bool) {
	if s.CodexAuth.Busy == nil {
		s.CodexAuth.Busy = make(map[string]bool)
	}
	sid := kit.NormalizeServerID(serverID)
	if busy {
		s.CodexAuth.Busy[sid] = true
		return
	}
	delete(s.CodexAuth.Busy, sid)
}

func (s *Controller) codexAuthErrorForServer(serverID string) string {
	if s == nil || s.CodexAuth.Err == nil {
		return ""
	}
	return s.CodexAuth.Err[kit.NormalizeServerID(serverID)]
}

func (s *Controller) setCodexAuthError(serverID, message string) {
	if s.CodexAuth.Err == nil {
		s.CodexAuth.Err = make(map[string]string)
	}
	sid := kit.NormalizeServerID(serverID)
	if strings.TrimSpace(message) == "" {
		delete(s.CodexAuth.Err, sid)
		return
	}
	s.CodexAuth.Err[sid] = message
}

func codexPlanDisplayName(plan string) string {
	switch strings.ToLower(strings.TrimSpace(plan)) {
	case "":
		return ""
	case "free":
		return "Free"
	case "go":
		return "Go"
	case "plus":
		return "Plus"
	case "pro":
		return "Pro"
	case "promax", "pro_max":
		return "Pro Max"
	case "prolite", "pro_lite":
		return "Pro Lite"
	case "team":
		return "Team"
	case "business":
		return "Business"
	case "enterprise":
		return "Enterprise"
	case "edu":
		return "Edu"
	case "edu_plus":
		return "Edu Plus"
	case "edu_pro":
		return "Edu Pro"
	case "self_serve_business_usage_based":
		return "Business usage-based"
	case "enterprise_cbp_usage_based":
		return "Enterprise usage-based"
	case "unknown":
		return ""
	default:
		return strings.ToUpper(plan[:1]) + plan[1:]
	}
}

func codexAccountDetail(tx locales.Messages, st agentproto.DaemonStatus, loaded bool) string {
	if !loaded {
		return tx.CodexAccountChecking()
	}
	switch st.AuthState.Phase {
	case agentproto.CodexAuthPhaseStarting:
		return tx.CodexAccountStarting()
	case agentproto.CodexAuthPhaseWaiting:
		if code := strings.TrimSpace(st.AuthState.UserCode); code != "" {
			return tx.CodexAccountWaitingCodeFmt(code)
		}
		return tx.CodexAccountWaiting()
	case agentproto.CodexAuthPhaseFailed:
		return kit.CodexAuthErrorMessage(tx, st.AuthState.Message)
	case agentproto.CodexAuthPhaseCancelled:
		return tx.CodexAccountSignInCancelled()
	}
	if !st.Account.SignedIn {
		return tx.CodexAccountSignedOut()
	}
	label := strings.TrimSpace(st.Account.AccountLabel)
	summary := tx.CodexAccountSignedIn()
	if label != "" {
		summary = tx.CodexAccountSignedInAsFmt(label)
	}
	meta := make([]string, 0, 2)
	if plan := codexPlanDisplayName(st.Account.PlanType); plan != "" {
		meta = append(meta, plan)
	}
	if workspace := strings.TrimSpace(st.Account.WorkspaceName); workspace != "" && workspace != label {
		meta = append(meta, workspace)
	}
	if len(meta) > 0 {
		summary += " · " + strings.Join(meta, " · ")
	}
	return summary
}

func (s *Controller) RunCodexAuthRPCForServer(serverID, method string, payload any, timeout time.Duration) {
	sid := kit.NormalizeServerID(serverID)
	if s.codexAuthBusyForServer(sid) {
		return
	}
	s.setCodexAuthBusy(sid, true)
	s.setCodexAuthError(sid, "")
	s.host.InvalidateAllWindows()

	gw := s.host.GWMgr()
	if gw == nil || !gw.HasControlBackendFor(sid) {
		s.setCodexAuthBusy(sid, false)
		s.setCodexAuthError(sid, s.host.Tx().ServerDisconnected())
		s.host.InvalidateAllWindows()
		return
	}
	gen := gw.ServerGenFor(sid)
	gw.RunAgentRPC(func() {
		ctx := context.Background()
		var snap agentproto.ProviderStatusSnapshot
		err := gw.CallServerNode(ctx, sid, method, payload, &snap)
		st, decoded := agentproto.DecodeProviderStatusDetail[agentproto.DaemonStatus](snap)
		apply := func() {
			if gw.ServerGenFor(sid) != gen || !gw.HasControlBackendFor(sid) {
				s.setCodexAuthBusy(sid, false)
				return
			}
			s.setCodexAuthBusy(sid, false)
			if err != nil {
				s.setCodexAuthError(sid, err.Error())
				s.host.InvalidateAllWindows()
				return
			}
			if !decoded {
				s.setCodexAuthError(sid, "empty Codex provider status")
				s.host.InvalidateAllWindows()
				return
			}
			s.setCodexAuthError(sid, "")
			s.host.ApplyCodexStatus(sid, st)
			if method == "provider.auth.login" &&
				st.AuthState.Phase == agentproto.CodexAuthPhaseWaiting &&
				strings.TrimSpace(st.AuthState.VerificationURL) != "" {
				s.host.OpenInternalBrowserURL(sid, strings.TrimSpace(st.AuthState.VerificationURL))
			}
			s.host.InvalidateAllWindows()
		}
		s.RunOnCodexBinaryMain(apply)
	})
}

// codexInstalled reports whether a device has Codex.
func (s *Controller) codexInstalled(sid string) bool {
	st, _ := s.host.CodexStatusForServer(sid)
	return st.Running || strings.TrimSpace(st.CodexPath) != "" || strings.TrimSpace(st.ServerVersion) != "" ||
		s.cliRuntimeBinarySnapshotForServer(sid, agentproto.EngineCodex).State.Installed
}

func (s *page) codexAccountSettingsSection(p kit.Palette, card style.Color) {
	c, tx := ui.Current(), s.host.Tx()
	status := func() agentproto.DaemonStatus { st, _ := s.host.CodexStatusForServer(s.target); return st }
	loaded := func() bool { _, loaded := s.host.CodexStatusForServer(s.target); return loaded }
	refresh := func() { s.host.RefreshCodexStatusForServerAsync(s.target) }
	live.Sync(func() {
		if !loaded() {
			refresh()
		}
	})
	stopped := live.Of(func() bool { return s.codexAuthBusyForServer(s.target) || !s.host.HasControlBackendFor(s.target) })
	auth := func(method string, timeout time.Duration) func() {
		return func() {
			s.RunCodexAuthRPCForServer(s.target, "provider.auth."+method, map[string]any{"driver": agentproto.EngineCodex}, timeout)
		}
	}
	url := func() string { return strings.TrimSpace(status().AuthState.VerificationURL) }
	code := func() string { return strings.TrimSpace(status().AuthState.UserCode) }

	kit.SettingsHeading(p, tx.CodexAccountHeading())
	kit.SettingsCard(card, func() {
		kit.SettingsRow(p, tx.CodexAccountStatusTitle(), func() string { return codexAccountDetail(tx, status(), loaded()) }, func() {
			ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
				live.Show(func() bool {
					phase := status().AuthState.Phase
					return phase == agentproto.CodexAuthPhaseStarting || phase == agentproto.CodexAuthPhaseWaiting
				}, func() {
					live.Show(func() bool { return url() != "" }, func() {
						kit.SettingsPrimaryButton("codex-acct-open-page", p, tx.CodexAccountOpenPageAction()).OnClick(func() { s.host.OpenInternalBrowserURL(s.target, url()) })
					})
					live.Show(func() bool { return code() != "" }, func() {
						kit.SettingsButton("codex-acct-copy-code", p, tx.CodexAccountCopyCodeAction()).OnClick(func() {
							c.WriteClipboard(code())
							s.host.QueueToast("success", tx.CodexAccountCodeCopied(), "")
						})
					})
					kit.SettingsButton("codex-acct-cancel-login", p, tx.CodexBinCancelAction()).Disabled(stopped).OnClick(auth("cancel", 10*time.Second))
				}, func() {
					again := func() {
						kit.SettingsButton("codex-acct-refresh", p, tx.CodexAccountRefreshAction()).Disabled(stopped).OnClick(refresh)
					}
					live.Show(func() bool { return loaded() && status().Account.SignedIn }, func() {
						again()
						kit.SettingsDangerButton("codex-acct-signout", p, tx.CodexAccountSignOutAction()).Disabled(stopped).OnClick(auth("logout", 20*time.Second))
					}, func() {
						kit.SettingsPrimaryButton("codex-acct-signin", p, func() string {
							if phase := status().AuthState.Phase; phase == agentproto.CodexAuthPhaseFailed || phase == agentproto.CodexAuthPhaseCancelled {
								return tx.CodexAccountRetryAction()
							}
							return tx.CodexAccountSignInAction()
						}).Disabled(live.Of(func() bool { return stopped() || !s.codexInstalled(s.target) })).OnClick(auth("login", 30*time.Second))
						again()
					})
				})
			})
		})
		noted(p, p.Danger, func() string {
			if err := s.codexAuthErrorForServer(s.target); err != "" {
				return kit.CodexAuthErrorMessage(tx, err)
			}
			return ""
		})
		noted(p, p.Muted, func() string {
			if loaded() && !s.codexInstalled(s.target) {
				return tx.CodexAccountInstallHint()
			}
			return ""
		})
	})
}

func (s *page) codexAccountAdvancedSection(p kit.Palette, card style.Color) {
	kit.SettingsHeading(p, s.host.Tx().SettingsAdvancedOptions())
	kit.SettingsCard(card, func() { s.renderAgentRuntimeRestartRow(p, agentproto.EngineCodex) })
}

func (s *Controller) ensureCodexHooksState(serverID string, gen uint64) *agentchat.HooksTargetState {
	if s.CodexHooks == nil {
		s.CodexHooks = make(map[string]*agentchat.HooksTargetState)
	}
	sid := kit.NormalizeServerID(serverID)
	st := s.CodexHooks[sid]
	if st == nil {
		st = &agentchat.HooksTargetState{ServerGen: gen}
		s.CodexHooks[sid] = st
		return st
	}
	if st.ServerGen != gen {
		st.ServerGen = gen
		st.Loaded = false
		st.Loading = false
		st.Mutating = false
		st.Err = ""
		st.Result = agentproto.HooksListResult{}
	}
	return st
}

type codexHooksRPCRequest struct {
	serverID      string
	method        string
	targets       []agentproto.HookTrustTarget
	all           bool
	toggleKey     string
	toggleEnabled bool
	isList        bool
}

func (s *Controller) runCodexHooksRPCForServer(req codexHooksRPCRequest) {
	sid := kit.NormalizeServerID(req.serverID)
	gw := s.host.GWMgr()
	var gen uint64
	if gw != nil {
		gen = gw.ServerGenFor(sid)
	}
	st := s.ensureCodexHooksState(sid, gen)
	if (req.isList && st.Loading) || (!req.isList && st.Mutating) {
		return
	}
	if gw == nil || !gw.HasControlBackendFor(sid) {
		st.Err = s.host.Tx().ServerDisconnected()
		s.host.InvalidateAllWindows()
		return
	}
	if req.isList {
		st.Loading = true
	} else {
		st.Mutating = true
	}
	st.Err = ""
	s.host.InvalidateAllWindows()

	payload := map[string]any{"driver": agentproto.EngineCodex}
	switch req.method {
	case "provider.hooks.trust":
		payload["targets"] = req.targets
		payload["all"] = req.all
	case "provider.hooks.set_enabled":
		payload["key"] = req.toggleKey
		payload["enabled"] = req.toggleEnabled
	}

	gw.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var res agentproto.HooksListResult
		err := gw.CallServerNode(ctx, sid, req.method, payload, &res)
		s.RunOnCodexBinaryMain(func() {
			if gw.ServerGenFor(sid) != gen {
				return
			}
			cur := s.ensureCodexHooksState(sid, gen)
			if req.isList {
				cur.Loading = false
			} else {
				cur.Mutating = false
			}
			if err != nil {
				cur.Err = err.Error()
				s.host.InvalidateAllWindows()
				return
			}
			cur.Loaded = true
			cur.Err = ""
			cur.Result = res
			cur.UpdatedAt = time.Now()
			s.host.InvalidateAllWindows()
		})
	})
}

func (s *page) codexHooksSettingsSection(p kit.Palette, card style.Color) {
	tx := s.host.Tx()
	reaches := live.Of(func() bool { return s.host.HasControlBackendFor(s.target) })
	// hooks is what the device said of its hooks when it was last asked.
	hooks := func() *agentchat.HooksTargetState {
		return s.ensureCodexHooksState(s.target, s.host.ServerGenFor(s.target))
	}
	list := func() {
		s.runCodexHooksRPCForServer(codexHooksRPCRequest{serverID: s.target, method: "provider.hooks.list", isList: true})
	}
	live.Sync(func() {
		if st := hooks(); s.codexInstalled(s.target) && reaches() && !st.Loaded && !st.Loading && st.Err == "" {
			list()
		}
	})
	all := live.Memo(func() []agentproto.HookInfo { return agentchat.UniqueHooks(hooks().Result) })
	pending := live.Memo(func() []agentproto.HookTrustTarget { return agentchat.PendingTrustTargets(hooks().Result) })
	busy := live.Of(func() bool { return hooks().Loading || hooks().Mutating || !reaches() })
	stopped := live.Of(func() bool { return busy() || !s.codexInstalled(s.target) })

	kit.SettingsHeading(p, tx.CodexHooksHeading())
	kit.SettingsCard(card, func() {
		kit.SettingsRow(p, func() string {
			_, known := s.host.CodexStatusForServer(s.target)
			switch n := len(all()); {
			case !hooks().Loaded && (hooks().Loading || !known && reaches()):
				return tx.AgentHooksLoading()
			case n == 0:
				return tx.AgentHooksEmpty()
			case len(pending()) > 0:
				return tx.CodexHooksSummaryPending(strconv.Itoa(len(pending())), strconv.Itoa(n))
			default:
				return tx.CodexHooksSummaryAllTrusted(strconv.Itoa(n))
			}
		}, tx.AgentHooksDesc(), func() {
			ui.Row().Style(style.Gap(6), style.Wrap(true)).Children(func() {
				ui.Show(func() bool { return len(pending()) > 0 }, func() {
					kit.SettingsPrimaryButton("codex-hooks-trust-all", p, func() string {
						if hooks().Mutating {
							return tx.AgentHooksTrusting()
						}
						return tx.AgentHooksTrustAll()
					}).Disabled(stopped).OnClick(func() {
						s.runCodexHooksRPCForServer(codexHooksRPCRequest{serverID: s.target, method: "provider.hooks.trust", targets: pending(), all: true})
					})
				})
				kit.SettingsButton("codex-hooks-refresh", p, tx.AgentHooksRefresh()).Disabled(stopped).OnClick(list)
			})
		})

		noted(p, p.Danger, func() string { return pathfmt.ShortenHomeInText(strings.TrimSpace(hooks().Err)) })
		warnings, errs := live.Two(func() ([]string, []string) { return agentchat.UniqueHookWarningsAndErrors(hooks().Result) })
		each := func(said func() []string, color style.Color) {
			live.Each(said, func(line string) string { return line }, func(line string, _ func() string) {
				noted(p, color, func() string { return pathfmt.ShortenHomeInText(line) })
			})
		}
		each(errs, p.Danger)
		each(warnings, p.Warning)
		live.Each(all, func(h agentproto.HookInfo) string { return h.Key }, func(_ string, hook func() agentproto.HookInfo) {
			kit.SettingsRule(p)
			s.codexHookRow(p, tx, hook, busy)
		})
	})
}

// codexHookRow is a hook: what it runs at, whether it is trusted, and a switch
// for the hooks that nobody else manages.
func (s *page) codexHookRow(p kit.Palette, tx locales.Messages, hook func() agentproto.HookInfo, stopped func() bool) {
	ui.Row().Style(style.Width(style.Fill), style.MinHeight(kit.Metrics(false).SettingsRowHeight), style.Padding(9, 0), style.Gap(12)).Children(func() {
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(3)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Gap(6), style.Wrap(true)).Children(func() {
				ui.Text(func() string { return hook().EventName }).Style(style.FontSize(kit.FontBody), style.TextColor(p.Text), style.SingleLine(true))
				ui.DynamicOn(func() string { return string(hook().TrustStatus) }, func(string) {
					label, fg, bg, border := kit.HookTrustBadgeSpec(tx, p, ui.Untrack(hook).TrustStatus)
					kit.AgentReqPillBadge(bg, border, fg, label, false)
				})
				ui.Show(func() bool { return !hook().Enabled }, func() {
					kit.AgentReqPillBadge(p.SurfaceSubtle, p.Border, p.Muted, tx.AgentHooksDisabledBadge(), false)
				})
			})
			detail := func() string { return kit.HookDetailLine(tx, "", hook()) }
			ui.Show(func() bool { return detail() != "" }, func() {
				ui.Text(detail).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted), style.SingleLine(true), style.Width(style.Fill), style.MinWidth(0))
			})
		})
		ui.Row().Style(style.Gap(8), style.NoShrink(true)).Children(func() {
			ui.Show(func() bool { return agentchat.HookNeedsTrust(hook()) }, func() {
				kit.SettingsPrimaryButton("codex-hook-trust", p, tx.AgentHooksTrustAction()).Disabled(stopped).OnClick(func() {
					s.runCodexHooksRPCForServer(codexHooksRPCRequest{
						serverID: s.target, method: "provider.hooks.trust",
						targets: []agentproto.HookTrustTarget{{Key: hook().Key, CurrentHash: hook().CurrentHash}},
					})
				})
			})
			ui.Show(func() bool { return !hook().IsManaged }, func() {
				on := live.Copy(func() bool { return hook().Enabled })
				kit.SettingsSwitch(on).Label(tx.AgentHooksEnabledLabel()).Disabled(stopped).OnChange(func() {
					s.runCodexHooksRPCForServer(codexHooksRPCRequest{
						serverID: s.target, method: "provider.hooks.set_enabled", toggleKey: hook().Key, toggleEnabled: on.Peek(),
					})
				})
			})
		})
	})
}
