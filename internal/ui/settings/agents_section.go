package settings

import (
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

const agentPagePrefix = "agent_"

// mainAgents are always offered first. The rest join the list once installed.
var (
	mainAgents = []string{agentproto.EngineCodex, agentproto.EngineClaude, agentproto.EngineAntigravity}
	moreAgents = []string{agentproto.EnginePi, agentproto.EngineOpenCode, agentproto.EngineGrok, agentproto.EngineCursor, agentproto.EngineKimi}
)

// agentAccount is what the computer knows about the account an agent works with.
type agentAccount struct {
	label     string // empty when unknown
	expired   bool
	signedOut bool
	signingIn bool
	canSignIn bool // Kong can start the sign-in
}

type agentRowAction uint8

const (
	agentRowManage agentRowAction = iota
	agentRowSignIn
	agentRowRetry
)

// agentRowView is one row of the list: whether the agent can be used, with
// which account, and the one thing the user has to do, if any.
type agentRowView struct {
	detail string
	danger bool
	action agentRowAction
	label  string // of the action
}

func agentRowViewOf(tx locales.Messages, st agentproto.ProviderBinaryState, acct agentAccount) agentRowView {
	manage := func(detail string) agentRowView { return agentRowView{detail: detail} }
	usable := acct.label
	if usable == "" {
		usable = tx.AgentRowInstalled()
	}
	switch st.Phase {
	case agentproto.BinaryPhaseRemoving:
		return manage(tx.AgentRowRemoving())
	case agentproto.BinaryPhaseDownloading, agentproto.BinaryPhaseExtracting, agentproto.BinaryPhaseVerifying, agentproto.BinaryPhaseUpdating:
		if !st.Installed {
			return manage(tx.AgentRowInstalling())
		}
		return manage(usable + " · " + tx.AgentRowUpdating())
	}
	failed := kit.BinaryInstallFailed(st)
	switch {
	case !st.Installed && !failed:
		return manage(tx.AgentRowChecking())
	case !st.Installed:
		return agentRowView{detail: tx.AgentRowInstallFailed(), danger: true, action: agentRowRetry, label: tx.CodexBinRetryAction()}
	case acct.signingIn:
		return manage(tx.AgentRowWaitingSignIn())
	case acct.expired:
		return agentRowView{detail: tx.AgentLoginExpiredHint(), danger: true, action: agentRowSignIn, label: tx.AgentRowSignInAgain()}
	case acct.signedOut:
		if !acct.canSignIn {
			return manage(tx.CodexAccountSignedOut())
		}
		return agentRowView{detail: tx.CodexAccountSignedOut(), action: agentRowSignIn, label: tx.ClaudeBannerSignInAction()}
	case failed && st.UpdateAvailable && st.CanUpdate:
		return agentRowView{detail: usable + " · " + tx.AgentRowUpdateFailed(), danger: true, action: agentRowRetry, label: tx.CodexBinRetryAction()}
	case st.UpdateAvailable && (!st.CanUpdate || st.Config.UpdatePolicy == agentproto.BinaryUpdatePolicyManual):
		return manage(usable + " · " + tx.AgentRowUpdateAvailable())
	default:
		return manage(usable)
	}
}

// loadAgentAccount asks a computer for the account of an agent it has, unless
// it told already.
func (s *Controller) loadAgentAccount(sid, driver string) {
	if !s.cliRuntime(sid, driver).State.Installed || !s.host.HasControlBackendFor(sid) {
		return
	}
	switch driver {
	case agentproto.EngineCodex:
		if _, loaded := s.host.CodexStatusForServer(sid); !loaded {
			s.host.RefreshCodexStatusForServerAsync(sid)
		}
	case agentproto.EngineClaude:
		if _, loaded := s.ClaudeStatusForServer(sid); !loaded {
			s.followClaude(sid)
		}
	case agentproto.EngineAntigravity:
		if _, loaded := s.host.AntigravityStatusForServer(sid); !loaded && !s.host.AntigravityLoadingForServer(sid) {
			s.host.RefreshAntigravityStatusForServerAsync(sid)
		}
	}
}

// agentAccountFor is the account of an installed agent, as far as its computer
// has told.
func (s *Controller) agentAccountFor(tx locales.Messages, sid, driver string, st agentproto.ProviderBinaryState) agentAccount {
	switch driver {
	case agentproto.EngineCodex:
		cst, loaded := s.host.CodexStatusForServer(sid)
		if !loaded {
			return agentAccount{}
		}
		return codexAgentAccount(cst)
	case agentproto.EngineClaude:
		cst, loaded := s.ClaudeStatusForServer(sid)
		if !loaded {
			return agentAccount{}
		}
		return s.claudeAgentAccount(tx, sid, cst)
	case agentproto.EngineAntigravity:
		ast, loaded := s.host.AntigravityStatusForServer(sid)
		if !loaded {
			return agentAccount{}
		}
		phase := ast.AuthState.Phase
		return agentAccount{
			label:     strings.TrimSpace(ast.Account.AccountLabel),
			expired:   ast.Account.LoginExpired,
			signedOut: !ast.Account.SignedIn,
			signingIn: phase == agentproto.AntigravityAuthPhaseStarting || phase == agentproto.AntigravityAuthPhaseWaiting || phase == agentproto.AntigravityAuthPhaseVerifying,
			canSignIn: true,
		}
	case agentproto.EnginePi:
		pi := s.piProviderStateFor(sid)
		if pi.Loaded && pi.Status.AuthStatus == agentproto.ExternalCLIAuthAuthenticated && len(pi.Status.AuthProviders) > 0 {
			return agentAccount{label: strings.TrimSpace(pi.Status.AuthProviders[0].Provider)}
		}
	}
	switch st.AuthStatus {
	case agentproto.ExternalCLIAuthAuthenticated:
		return agentAccount{label: tx.ClaudeAccountStatusSignedIn()}
	case agentproto.ExternalCLIAuthUnauthenticated:
		return agentAccount{signedOut: true}
	}
	return agentAccount{}
}

func codexAgentAccount(st agentproto.DaemonStatus) agentAccount {
	phase := st.AuthState.Phase
	out := agentAccount{
		expired:   st.Account.LoginExpired,
		signingIn: phase == agentproto.CodexAuthPhaseStarting || phase == agentproto.CodexAuthPhaseWaiting,
		canSignIn: true,
		// Codex set up with another model service needs no OpenAI account.
		signedOut: !st.Account.SignedIn && st.Account.RequiresOpenaiAuth,
	}
	if plan := codexPlanDisplayName(st.Account.PlanType); plan != "" {
		out.label = "ChatGPT " + plan
	} else {
		out.label = strings.TrimSpace(st.Account.AccountLabel)
	}
	return out
}

func (s *Controller) claudeAgentAccount(tx locales.Messages, sid string, st agentproto.ClaudeStatus) agentAccount {
	phase := st.AuthState.Phase
	out := agentAccount{
		signedOut: st.AuthStatus == agentproto.ClaudeAuthStatusUnauthenticated,
		signingIn: phase == agentproto.ClaudeAuthPhaseStarting || phase == agentproto.ClaudeAuthPhaseWaiting,
		canSignIn: true,
	}
	if st.AuthStatus != agentproto.ClaudeAuthStatusAuthenticated {
		return out
	}
	switch {
	case st.CustomEndpoint != "":
		out.label = s.modelServiceLabel(tx, sid, st.CustomEndpoint)
	case strings.TrimSpace(st.PlanLabel) != "":
		out.label = strings.TrimSpace(st.PlanLabel)
	case strings.TrimSpace(st.Account.AccountLabel) != "":
		out.label = strings.TrimSpace(st.Account.AccountLabel)
	default:
		out.label = tx.ClaudeAccountStatusSignedIn()
	}
	return out
}

// modelServiceLabel names the service behind an address: as the user named it
// in Kong, or else by its host.
func (s *Controller) modelServiceLabel(tx locales.Messages, sid, endpoint string) string {
	host := func(raw string) string {
		u, err := url.Parse(strings.TrimSpace(raw))
		if err != nil {
			return ""
		}
		return strings.Replace(strings.ToLower(u.Host), "localhost", "127.0.0.1", 1)
	}
	want := host(endpoint)
	if want == "" {
		return tx.AgentRowThroughFmt(endpoint)
	}
	if nc, ok := s.host.NodeConfigFor(sid); ok {
		for _, svc := range nc.AI.Providers {
			if name := strings.TrimSpace(svc.Name); name != "" && host(svc.BaseURL) == want {
				return tx.AgentRowThroughFmt(name)
			}
		}
	}
	name := want
	if h, _, err := net.SplitHostPort(want); err == nil {
		name = h
	}
	if ip := net.ParseIP(name); ip != nil && ip.IsLoopback() {
		return tx.AgentRowThroughOnFmt(s.SettingsTargetLabel(tx, sid))
	}
	return tx.AgentRowThroughFmt(name)
}

// signInAgent starts an agent's sign-in and opens its page, which shows the
// link or code the user needs.
func (s *Controller) signInAgent(sid, driver string) {
	payload := map[string]any{"driver": driver}
	switch driver {
	case agentproto.EngineCodex:
		s.RunCodexAuthRPCForServer(sid, "provider.auth.login", payload, 30*time.Second)
	case agentproto.EngineClaude:
		s.RunClaudeRPCForServer(sid, "provider.auth.login", payload, 20*time.Second)
	case agentproto.EngineAntigravity:
		s.RunAntigravityAuthRPCForServer(sid, "provider.auth.login", payload, 20*time.Second)
	}
	s.NavigateSubpage(agentPagePrefix + driver)
}

// agentsSection lists the agents this computer has, offers the others, and
// holds the one setting that keeps them up to date.
func (s *page) agentsSection(p kit.Palette, card style.Color) {
	tx := s.host.Tx()
	live.Sync(func() { s.ensurePiProviderStatusFor(s.target) })
	agents := append(append([]string(nil), mainAgents...), moreAgents...)
	listed, offered := live.Two(func() (listed, offered []string) {
		for i, driver := range agents {
			snap := s.cliRuntime(s.target, driver)
			waiting := i < len(mainAgents) && !snap.Loaded
			changing := kit.BinaryPhaseActive(snap.State.Phase) && snap.State.Phase != agentproto.BinaryPhaseChecking
			if snap.State.Installed || waiting || changing || kit.BinaryInstallFailed(snap.State) {
				listed = append(listed, driver)
			} else {
				offered = append(offered, driver)
			}
		}
		return listed, offered
	})
	none := live.Of(func() bool { return len(listed()) == 0 })
	name := func(driver string) string { return driver }

	kit.SettingsHeading(p, tx.AgentsMainHeading(), true)
	kit.SettingsCard(card, func() {
		live.Each(listed, name, func(driver string, _ func() string) {
			live.Show(func() bool { l := listed(); return len(l) > 0 && l[0] != driver }, func() { kit.SettingsRule(p) })
			s.agentRow(p, driver)
		})
		live.Show(func() bool { return len(offered()) != 0 }, func() {
			live.From(none, func(first bool) {
				if !first {
					kit.SettingsRule(p)
				}
				s.addAgentRows(p, offered, first)
			})
		})
	})

	kit.SettingsCardGap()
	kit.SettingsCard(card, func() { s.keepAgentsUpdatedRow(p) })
}

func agentLogo(p kit.Palette, icon kit.IconRef) {
	_, _, _, _, _, track, _, _ := kit.SettingsSurfacesFor(kit.Theme())
	ui.Box().Style(style.Width(30), style.Height(30), style.Radius(8), style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center),
		style.Background(track), style.BorderWidth(1), style.BorderColor(style.Palette.Text.Alpha(.08))).Children(func() { icon.StandardView(p.Text) })
}

func (s *page) agentRow(p kit.Palette, driver string) {
	tx := s.host.Tx()
	w := runtimeWords(tx, driver)
	snap := live.Memo(func() CLIRuntimeBinarySnapshot { return s.cliRuntime(s.target, driver) })
	st := func() agentproto.ProviderBinaryState { return snap().State }
	name := live.Of(func() string { return s.EngineDisplayLabel(tx, driver) })
	connected := live.Of(func() bool { return s.host.HasControlBackendFor(s.target) })
	openPage := func() { s.NavigateSubpage(agentPagePrefix + driver) }
	live.Sync(func() { s.loadAgentAccount(s.target, driver) })
	view := live.Memo(func() agentRowView {
		switch {
		case snap().Loaded || st().Installed:
			return agentRowViewOf(tx, st(), s.agentAccountFor(tx, s.target, driver, st()))
		case connected():
			return agentRowView{detail: tx.AgentRowChecking()}
		}
		return agentRowView{detail: tx.ServerDisconnected()}
	})

	ui.Row().Key("agent-row-"+driver).Style(style.Padding(10, 0), style.Gap(10)).Children(func() {
		agentLogo(p, w.icon)
		// The text opens the page too, which a row with its own action needs.
		ui.ButtonBase().Key("agent-open-"+driver).Label(name).Style(style.Grow(1), style.MinWidth(0), style.Justify(style.Start)).OnClick(openPage).Children(func() {
			ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(3)).Children(func() {
				ui.Text(name).Style(style.FontSize(kit.FontBody), style.FontWeight(kit.WeightMedium), style.TextColor(p.Text), style.SingleLine(true))
				ui.Text(func() string { return view().detail }).Style(style.FontSize(kit.FontLabel), style.SingleLine(true), style.TextColor(func() style.Color {
					if view().danger {
						return p.Danger
					}
					return p.Muted
				}))
				ui.Show(func() bool { return st().Phase == agentproto.BinaryPhaseDownloading && st().TotalBytes > 0 }, func() {
					kit.RenderHD2DDitherProgressBar(w.key+"-progress-bar", p, pixelart.DitherProgressBarSpec{
						Height: 5, Dark: kit.IsDark(), DisableMotion: kit.MotionContextDisabled(),
						Frac: func() float32 { return clamp01(float32(st().DownloadedBytes) / float32(max(1, st().TotalBytes))) },
					})
				})
			})
		})
		type does struct {
			action agentRowAction
			label  string
		}
		live.From(func() does { return does{view().action, view().label} }, func(do does) {
			switch do.action {
			case agentRowSignIn:
				kit.SettingsPrimaryButton("agent-signin-"+driver, p, do.label).
					Disabled(func() bool { return !connected() }).OnClick(func() { s.signInAgent(s.target, driver) })
			case agentRowRetry:
				kit.SettingsPrimaryButton("agent-retry-"+driver, p, do.label).
					Disabled(func() bool { return !connected() || snap().ReqBusy }).OnClick(func() {
					action := "install"
					if st().Installed {
						action = "update"
					}
					s.runBinaryRPC(driver, action, 15*time.Second)
				})
			default:
				agentManageButton(p, driver, tx.AgentsManageAction(), openPage).Label(func() string { return tx.AgentRowManageFmt(name()) })
			}
		})
	})
}

// agentManageButton is a quiet text button, so that a row asking for something
// stands out.
func agentManageButton(p kit.Palette, driver, label string, onClick func()) ui.Element {
	h := kit.WorkspaceControlSize(26)
	if kit.UsesTouchControls() {
		h = max(h, 34)
	}
	b := ui.ButtonBase().Key("agent-manage-"+driver).Label(label).Style(style.Height(h), style.Padding(0, 8), style.Margin(0, -8, 0, 0), style.Radius(7), style.NoShrink(true),
		kit.Hovered(style.Background(p.Hover)), style.Pressed(style.Background(p.Pressed)))
	kit.ApplyHoverColorTransition(b)
	return b.OnClick(onClick).Children(func() {
		ui.Text(label).Style(style.FontSize(kit.FontBody), style.TextColor(p.Muted), style.SingleLine(true))
	})
}

// addAgentRows offers the agents the computer does not have. They are folded
// away, unless it has none at all (first).
func (s *page) addAgentRows(p kit.Palette, offered func() []string, first bool) {
	tx := s.host.Tx()
	title := func(detail func() string) {
		agentLogo(p, kit.AddIcon)
		ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Gap(3)).Children(func() {
			ui.Text(tx.AgentsAddTitle()).Style(style.FontSize(kit.FontBody), style.FontWeight(kit.WeightMedium), style.TextColor(p.Text), style.SingleLine(true))
			ui.Text(detail).Style(style.FontSize(kit.FontLabel), style.TextColor(p.Muted), style.SingleLine(true))
		})
	}
	open := live.Of(func() bool { return first || s.CLIRuntimes.AddExpanded })
	if first {
		ui.Row().Style(style.Padding(10, 0), style.Gap(10)).Children(func() { title(tx.AgentsAddFirst) })
	} else {
		kit.SettingsExpandCustomRow("agents-add", p, tx.AgentsAddTitle(), open, func() { s.CLIRuntimes.AddExpanded = !s.CLIRuntimes.AddExpanded },
			func() { title(func() string { return tx.AgentsAddMoreFmt(len(offered())) }) })
	}
	live.Show(open, func() {
		live.Each(offered, func(driver string) string { return driver }, func(driver string, _ func() string) {
			w := runtimeWords(tx, driver)
			snap := live.Memo(func() CLIRuntimeBinarySnapshot { return s.cliRuntime(s.target, driver) })
			kit.SettingsRule(p)
			ui.Row().Key("agent-offer-"+driver).Style(style.Padding(10, 0), style.Gap(10)).Children(func() {
				agentLogo(p, w.icon)
				ui.Text(live.Of(func() string { return s.EngineDisplayLabel(tx, driver) })).
					Style(style.FontSize(kit.FontBody), style.FontWeight(kit.WeightMedium), style.TextColor(p.Text), style.SingleLine(true), style.Grow(1), style.MinWidth(0))
				kit.SettingsButton("agent-install-"+driver, p, tx.AgentRowInstall()).Label(w.install).
					Disabled(live.Of(func() bool {
						return !s.host.HasControlBackendFor(s.target) || snap().ReqBusy || snap().Loading || !snap().State.CanInstallManaged
					})).
					OnClick(func() { s.runBinaryRPC(driver, "install", 15*time.Second) })
			})
		})
	})
}

func (s *page) keepAgentsUpdatedRow(p kit.Palette) {
	tx := s.host.Tx()
	on := live.Copy(func() bool {
		policy, _ := s.cliRuntimeUpdatePolicyForServer(s.target)
		return policy != agentproto.BinaryUpdatePolicyManual
	})
	kit.SettingsRow(p, tx.AgentsKeepUpdated(), func() string {
		if on.Get() {
			return tx.AgentsKeepUpdatedOn()
		}
		return tx.AgentsKeepUpdatedOff()
	}, func() {
		kit.SettingsSwitch(on).Key("agents-keep-updated").Label(tx.AgentsKeepUpdated()).OnChange(func() {
			policy := agentproto.BinaryUpdatePolicyManual
			if on.Peek() {
				policy = agentproto.BinaryUpdatePolicyAuto
			}
			_, interval := s.cliRuntimeUpdatePolicyForServer(s.target)
			if interval <= 0 {
				interval = agentproto.DefaultBinaryCheckIntervalHours
			}
			s.ConfigureRuntimeUpdatePolicyForTargets(policy, interval)
		})
	})
}
