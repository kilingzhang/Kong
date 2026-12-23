package settings

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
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
		s.setCodexAuthError(sid, s.host.Msg().ServerDisconnected())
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

func (s *Controller) codexAccountSettingsSection(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	sid := s.SettingsPreviewServerID()
	st, loaded := s.host.CodexStatusForServer(sid)
	if !loaded {
		s.host.RefreshCodexStatusForServerAsync(sid)
	}
	bin := s.cliRuntimeBinarySnapshotForServer(sid, agentproto.EngineCodex).State
	installed := st.Running || strings.TrimSpace(st.CodexPath) != "" || strings.TrimSpace(st.ServerVersion) != "" || bin.Installed
	hasControl := s.host.HasControlBackendFor(sid)
	busy := s.codexAuthBusyForServer(sid)
	phase := st.AuthState.Phase
	waiting := phase == agentproto.CodexAuthPhaseStarting || phase == agentproto.CodexAuthPhaseWaiting

	kit.SettingsHeading(c, p, tx.CodexAccountHeading())
	kit.SettingsCard(c, card, func() {
		kit.SettingsRow(c, p, tx.CodexAccountStatusTitle(), codexAccountDetail(tx, st, loaded), func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
				if waiting {
					authURL := strings.TrimSpace(st.AuthState.VerificationURL)
					if authURL != "" {
						kit.SettingsPrimaryButton(c, "codex-acct-open-page", p, tx.CodexAccountOpenPageAction()).
							OnClick(func() {
								s.host.OpenInternalBrowserURL(sid, authURL)
							})
					}
					if code := strings.TrimSpace(st.AuthState.UserCode); code != "" {
						kit.SettingsButton(c, "codex-acct-copy-code", p, tx.CodexAccountCopyCodeAction()).
							OnClick(func() {
								c.Services().WriteClipboard(code)
								s.host.QueueToast("success", tx.CodexAccountCodeCopied(), "")
							})
					}
					kit.SettingsButton(c, "codex-acct-cancel-login", p, tx.CodexBinCancelAction()).
						Disabled(busy || !hasControl).
						OnClick(func() {
							s.RunCodexAuthRPCForServer(sid, "provider.auth.cancel", map[string]any{"driver": agentproto.EngineCodex}, 10*time.Second)
						})
					return
				}
				if loaded && st.Account.SignedIn {
					kit.SettingsButton(c, "codex-acct-refresh", p, tx.CodexAccountRefreshAction()).
						Disabled(busy || !hasControl).
						OnClick(func() {
							s.host.RefreshCodexStatusForServerAsync(sid)
						})
					kit.SettingsDangerButton(c, "codex-acct-signout", p, tx.CodexAccountSignOutAction()).
						Disabled(busy || !hasControl).
						OnClick(func() {
							s.RunCodexAuthRPCForServer(sid, "provider.auth.logout", map[string]any{"driver": agentproto.EngineCodex}, 20*time.Second)
						})
					return
				}
				label := tx.CodexAccountSignInAction()
				if phase == agentproto.CodexAuthPhaseFailed || phase == agentproto.CodexAuthPhaseCancelled {
					label = tx.CodexAccountRetryAction()
				}
				kit.SettingsPrimaryButton(c, "codex-acct-signin", p, label).
					Disabled(busy || !hasControl || !installed).
					OnClick(func() {
						s.RunCodexAuthRPCForServer(sid, "provider.auth.login", map[string]any{"driver": agentproto.EngineCodex}, 30*time.Second)
					})
				kit.SettingsButton(c, "codex-acct-refresh", p, tx.CodexAccountRefreshAction()).
					Disabled(busy || !hasControl).
					OnClick(func() {
						s.host.RefreshCodexStatusForServerAsync(sid)
					})
			})
		})

		if errText := s.codexAuthErrorForServer(sid); errText != "" {
			kit.SettingsRule(c, p)
			ui.Text(c, kit.CodexAuthErrorMessage(tx, errText)).FontSize(kit.FontLabel).TextColor(p.Danger)
		}
		if loaded && !installed {
			kit.SettingsRule(c, p)
			ui.Text(c, tx.CodexAccountInstallHint()).FontSize(kit.FontLabel).TextColor(p.Muted)
		}
	})
}

func (s *Controller) codexAccountAdvancedSection(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	kit.SettingsHeading(c, p, tx.SettingsAdvancedOptions())
	kit.SettingsCard(c, card, func() {
		s.renderAgentRuntimeRestartRow(c, p, agentproto.EngineCodex)
	})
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
		st.Err = s.host.Msg().ServerDisconnected()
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

func (s *Controller) codexHooksSettingsSection(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	sid := s.SettingsPreviewServerID()
	stCodex, loadedCodex := s.host.CodexStatusForServer(sid)
	bin := s.cliRuntimeBinarySnapshotForServer(sid, agentproto.EngineCodex).State
	installed := stCodex.Running || strings.TrimSpace(stCodex.CodexPath) != "" || strings.TrimSpace(stCodex.ServerVersion) != "" || bin.Installed
	hasControl := s.host.HasControlBackendFor(sid)
	var gen uint64
	if gw := s.host.GWMgr(); gw != nil {
		gen = gw.ServerGenFor(sid)
	}
	hooksState := s.ensureCodexHooksState(sid, gen)
	if installed && hasControl && !hooksState.Loaded && !hooksState.Loading && hooksState.Err == "" {
		s.runCodexHooksRPCForServer(codexHooksRPCRequest{serverID: sid, method: "provider.hooks.list", isList: true})
	}

	hooks := agentchat.UniqueHooks(hooksState.Result)
	pending := agentchat.PendingTrustTargets(hooksState.Result)
	warnings, loadErrs := agentchat.UniqueHookWarningsAndErrors(hooksState.Result)
	busy := hooksState.Loading || hooksState.Mutating

	summary := tx.AgentHooksEmpty()
	if (!loadedCodex && hasControl && !hooksState.Loaded) || (hooksState.Loading && !hooksState.Loaded) {
		summary = tx.AgentHooksLoading()
	} else if len(hooks) > 0 {
		if len(pending) > 0 {
			summary = tx.CodexHooksSummaryPending(strconv.Itoa(len(pending)), strconv.Itoa(len(hooks)))
		} else {
			summary = tx.CodexHooksSummaryAllTrusted(strconv.Itoa(len(hooks)))
		}
	}

	kit.SettingsHeading(c, p, tx.CodexHooksHeading())
	kit.SettingsCard(c, card, func() {
		kit.SettingsRow(c, p, summary, tx.AgentHooksDesc(), func() {
			ui.Row(c).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
				if len(pending) > 0 {
					label := tx.AgentHooksTrustAll()
					if hooksState.Mutating {
						label = tx.AgentHooksTrusting()
					}
					kit.SettingsPrimaryButton(c, "codex-hooks-trust-all", p, label).
						Disabled(busy || !hasControl || !installed).
						OnClick(func() {
							s.runCodexHooksRPCForServer(codexHooksRPCRequest{
								serverID: sid, method: "provider.hooks.trust", targets: pending, all: true,
							})
						})
				}
				kit.SettingsButton(c, "codex-hooks-refresh", p, tx.AgentHooksRefresh()).
					Disabled(busy || !hasControl || !installed).
					OnClick(func() {
						s.runCodexHooksRPCForServer(codexHooksRPCRequest{serverID: sid, method: "provider.hooks.list", isList: true})
					})
			})
		})

		if errText := strings.TrimSpace(hooksState.Err); errText != "" {
			kit.SettingsRule(c, p)
			ui.Text(c, pathfmt.ShortenHomeInText(errText)).FontSize(kit.FontLabel).TextColor(p.Danger)
		}
		for _, msg := range loadErrs {
			kit.SettingsRule(c, p)
			ui.Text(c, pathfmt.ShortenHomeInText(msg)).FontSize(kit.FontLabel).TextColor(p.Danger)
		}
		for _, warn := range warnings {
			kit.SettingsRule(c, p)
			ui.Text(c, pathfmt.ShortenHomeInText(warn)).FontSize(kit.FontLabel).TextColor(p.Warning)
		}
		for idx, hook := range hooks {
			h := hook
			rowKey := strconv.Itoa(idx) + "-" + h.Key
			kit.SettingsRule(c, p)
			badgeLbl, badgeFg, badgeBg, badgeBorder := kit.HookTrustBadgeSpec(tx, p, h.TrustStatus)
			detail := kit.HookDetailLine(tx, "", h)
			ui.Row(c.Key("settings-codex-hook-"+rowKey)).FillWidth().MinHeight(kit.Metrics(false).SettingsRowHeight).
				Padding(9, 0).Gap(12).AlignItems(ui.Center).Children(func() {
				ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
					ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
						ui.Text(c, h.EventName).FontSize(kit.FontBody).TextColor(p.Text).SingleLine()
						kit.AgentReqPillBadge(c, badgeBg, badgeBorder, badgeFg, badgeLbl, false)
						if !h.Enabled {
							kit.AgentReqPillBadge(c, p.SurfaceSubtle, p.Border, p.Muted, tx.AgentHooksDisabledBadge(), false)
						}
					})
					if detail != "" {
						ui.Text(c, detail).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine().Ellipsis("…").FillWidth().MinWidth(0)
					}
				})
				ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
					if agentchat.HookNeedsTrust(h) {
						kit.SettingsPrimaryButton(c, "codex-hook-trust-"+rowKey, p, tx.AgentHooksTrustAction()).
							Disabled(busy || !hasControl).
							OnClick(func() {
								s.runCodexHooksRPCForServer(codexHooksRPCRequest{
									serverID: sid, method: "provider.hooks.trust",
									targets: []agentproto.HookTrustTarget{{Key: h.Key, CurrentHash: h.CurrentHash}},
								})
							})
					}
					if !h.IsManaged {
						enabledVal := h.Enabled
						kit.SettingsSwitchKeyed(c.Key("codex-hook-en-"+rowKey), &enabledVal).
							Label(tx.AgentHooksEnabledLabel()).
							Disabled(busy || !hasControl).
							OnChange(func() {
								s.runCodexHooksRPCForServer(codexHooksRPCRequest{
									serverID: sid, method: "provider.hooks.set_enabled",
									toggleKey: h.Key, toggleEnabled: enabledVal,
								})
							})
					}
				})
			})
		}
	})
}
