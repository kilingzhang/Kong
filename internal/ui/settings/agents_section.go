package settings

import (
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pixelart"
	"kong/internal/ui/kit"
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

// agentAccountFor reads the account of an installed agent, and asks for it when
// the computer has not said yet.
func (s *Controller) agentAccountFor(tx locales.Messages, sid, driver string, st agentproto.ProviderBinaryState) agentAccount {
	reachable := st.Installed && s.host.HasControlBackendFor(sid)
	switch driver {
	case agentproto.EngineCodex:
		cst, loaded := s.host.CodexStatusForServer(sid)
		if !loaded {
			if reachable {
				s.host.RefreshCodexStatusForServerAsync(sid)
			}
			return agentAccount{}
		}
		return codexAgentAccount(cst)
	case agentproto.EngineClaude:
		cst, loaded := s.ClaudeStatusForServer(sid)
		if !loaded {
			if reachable {
				s.syncClaudeSettingsForm(sid)
			}
			return agentAccount{}
		}
		return s.claudeAgentAccount(tx, sid, cst)
	case agentproto.EngineAntigravity:
		ast, loaded := s.host.AntigravityStatusForServer(sid)
		if !loaded {
			if reachable && !s.host.AntigravityLoadingForServer(sid) {
				s.host.RefreshAntigravityStatusForServerAsync(sid)
			}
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
func (s *Controller) agentsSection(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	sid := s.SettingsPreviewServerID()
	s.ensurePiProviderStatusFor(sid)

	var listed, offered []string
	for i, driver := range append(append([]string(nil), mainAgents...), moreAgents...) {
		st := s.cliRowSpec(tx, driver).state
		waiting := i < len(mainAgents) && !s.cliRuntimeBinarySnapshotForServer(sid, driver).Loaded
		changing := kit.BinaryPhaseActive(st.Phase) && st.Phase != agentproto.BinaryPhaseChecking
		if st.Installed || waiting || changing || kit.BinaryInstallFailed(st) {
			listed = append(listed, driver)
		} else {
			offered = append(offered, driver)
		}
	}

	kit.SettingsHeadingRow(c, p, tx.AgentsMainHeading(), nil, true)
	kit.SettingsCard(c, card, func() {
		for i, driver := range listed {
			if i > 0 {
				kit.SettingsRule(c, p)
			}
			s.agentRow(c, p, sid, driver)
		}
		if len(offered) == 0 {
			return
		}
		if len(listed) > 0 {
			kit.SettingsRule(c, p)
		}
		s.addAgentRows(c, p, offered, len(listed) == 0)
	})

	kit.SettingsCardGap(c)
	kit.SettingsCard(c, card, func() { s.keepAgentsUpdatedRow(c, p, sid) })
}

func agentLogo(c *ui.Context, p kit.Palette, icon kit.IconRef) {
	t := c.Theme()
	_, _, _, _, _, trackColor, _, _ := kit.SettingsSurfacesFor(t)
	ui.Box(c).Size(30, 30).Radius(8).Background(trackColor).Border(1, t.Text.Alpha(.08)).Shrink(0).Center().Children(func() {
		icon.StandardView(c, p.Text)
	})
}

func (s *Controller) agentRow(c *ui.Context, p kit.Palette, sid, driver string) {
	tx := s.host.Tx(c)
	spec := s.cliRowSpec(tx, driver)
	st := spec.state
	name := s.EngineDisplayLabel(tx, driver)
	connected := s.host.HasControlBackendFor(sid)
	openPage := func() { s.NavigateSubpage(agentPagePrefix + driver) }

	var view agentRowView
	switch {
	case s.cliRuntimeBinarySnapshotForServer(sid, driver).Loaded || st.Installed:
		view = agentRowViewOf(tx, st, s.agentAccountFor(tx, sid, driver, st))
	case connected:
		view.detail = tx.AgentRowChecking()
	default:
		view.detail = tx.ServerDisconnected()
	}

	ui.Row(c.Key("agent-row-"+driver)).Padding(10, 0).Gap(10).AlignItems(ui.Center).Children(func() {
		agentLogo(c, p, spec.icon)
		// The text opens the page too, which a row with its own action needs.
		info := ui.ButtonBase(c.Key("agent-open-" + driver)).Label(name).
			Grow(1).MinWidth(0).AlignItems(ui.Center).Justify(ui.Start).OnClick(openPage)
		info.Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
				ui.Text(c, name).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
				color := p.Muted
				if view.danger {
					color = p.Danger
				}
				ui.Text(c, view.detail).FontSize(kit.FontLabel).TextColor(color).SingleLine().Ellipsis("…")
				if st.Phase == agentproto.BinaryPhaseDownloading && st.TotalBytes > 0 {
					frac := clamp01(float32(st.DownloadedBytes) / float32(st.TotalBytes))
					kit.RenderHD2DDitherProgressBar(c, spec.keyPrefix+"-progress-bar", p, pixelart.DitherProgressBarSpec{
						Height: 5, Frac: frac, Dark: c.Theme().Dark, DisableMotion: s.host.MotionDisabled(c),
					})
				}
			})
		})
		switch view.action {
		case agentRowSignIn:
			kit.SettingsPrimaryButton(c, "agent-signin-"+driver, p, view.label).
				Disabled(!connected).OnClick(func() { s.signInAgent(sid, driver) })
		case agentRowRetry:
			run := spec.onUpdate
			if !st.Installed {
				run = spec.onInstall
			}
			kit.SettingsPrimaryButton(c, "agent-retry-"+driver, p, view.label).
				Disabled(!connected || spec.reqBusy).OnClick(run)
		default:
			agentManageButton(c, p, driver, tx.AgentsManageAction(), openPage).Label(tx.AgentRowManageFmt(name))
		}
	})
}

// agentManageButton is a quiet text button, so that a row asking for something
// stands out.
func agentManageButton(c *ui.Context, p kit.Palette, driver, label string, onClick func()) ui.Element {
	h := kit.WorkspaceControlSize(c, 26)
	if kit.UsesTouchControls(c) {
		h = max(h, 34)
	}
	b := ui.ButtonBase(c.Key("agent-manage-"+driver)).Label(label).Height(h).Padding(0, 8).Margin(0, -8, 0, 0).Radius(7).Center().Shrink(0)
	if b.Pressed() {
		b.Background(p.Pressed)
	} else if kit.TouchHover(c, b) {
		b.Background(p.Hover)
	}
	kit.ApplyHoverColorTransition(c, b)
	b.Children(func() { ui.Text(c, label).FontSize(kit.FontBody).TextColor(p.Muted).SingleLine() })
	b.OnClick(onClick)
	return b
}

func (s *Controller) addAgentRows(c *ui.Context, p kit.Palette, offered []string, first bool) {
	tx := s.host.Tx(c)
	title := func(detail string) {
		agentLogo(c, p, kit.AddIcon)
		ui.Column(c).Grow(1).MinWidth(0).Gap(3).Children(func() {
			ui.Text(c, tx.AgentsAddTitle()).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine()
			ui.Text(c, detail).FontSize(kit.FontLabel).TextColor(p.Muted).SingleLine()
		})
	}
	open := first || s.CLIRuntimes.AddExpanded
	if first {
		ui.Row(c).Padding(10, 0).Gap(10).AlignItems(ui.Center).Children(func() { title(tx.AgentsAddFirst()) })
	} else {
		kit.SettingsExpandCustomRow(c, "agents-add", p, tx.AgentsAddTitle(), open, func() {
			s.CLIRuntimes.AddExpanded = !s.CLIRuntimes.AddExpanded
			s.host.InvalidateAllWindows()
		}, func() { title(tx.AgentsAddMoreFmt(len(offered))) })
	}
	if !open {
		return
	}
	connected := s.host.HasControlBackendFor(s.SettingsPreviewServerID())
	for _, driver := range offered {
		spec := s.cliRowSpec(tx, driver)
		kit.SettingsRule(c, p)
		ui.Row(c.Key("agent-offer-"+driver)).Padding(10, 0).Gap(10).AlignItems(ui.Center).Children(func() {
			agentLogo(c, p, spec.icon)
			ui.Text(c, s.EngineDisplayLabel(tx, driver)).FontSize(kit.FontBody).FontWeight(kit.WeightMedium).TextColor(p.Text).SingleLine().Grow(1).MinWidth(0)
			kit.SettingsButton(c, "agent-install-"+driver, p, tx.AgentRowInstall()).Label(spec.installLabel).
				Disabled(!connected || spec.reqBusy || spec.loading || !spec.state.CanInstallManaged).
				OnClick(spec.onInstall)
		})
	}
}

func (s *Controller) keepAgentsUpdatedRow(c *ui.Context, p kit.Palette, sid string) {
	tx := s.host.Tx(c)
	policy, interval := s.cliRuntimeUpdatePolicyForServer(sid)
	if interval <= 0 {
		interval = agentproto.DefaultBinaryCheckIntervalHours
	}
	on := policy != agentproto.BinaryUpdatePolicyManual
	detail := tx.AgentsKeepUpdatedOn()
	if !on {
		detail = tx.AgentsKeepUpdatedOff()
	}
	kit.SettingsRow(c, p, tx.AgentsKeepUpdated(), detail, func() {
		kit.SettingsSwitchKeyed(c.Key("agents-keep-updated"), &on).Label(tx.AgentsKeepUpdated()).OnChange(func() {
			policy := agentproto.BinaryUpdatePolicyManual
			if on {
				policy = agentproto.BinaryUpdatePolicyAuto
			}
			s.ConfigureRuntimeUpdatePolicyForTargets(policy, interval)
		})
	})
}
