package settings

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/kongproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// agentsHost is a computer with the three main agents, all signed in.
func agentsHost() *fakeHost {
	host := newFakeHost()
	installed := func(driver, version string) agentproto.ProviderBinaryState {
		return agentproto.ProviderBinaryState{
			Driver: driver, Installed: true, InstalledVersion: version, CanUpdate: true, Phase: agentproto.BinaryPhaseIdle,
			Config: agentproto.ProviderBinaryConfig{UpdatePolicy: agentproto.BinaryUpdatePolicyAuto},
		}
	}
	host.codexBin.Binary, host.codexBin.BinaryLoaded = installed(agentproto.EngineCodex, "0.179.0"), true
	host.agyBinary, host.agyBin.AgyBinaryLoaded = installed(agentproto.EngineAntigravity, "1.5.11"), true
	host.codexStatus.Account = agentproto.AccountStatus{SignedIn: true, PlanType: "pro", AccountLabel: "a@example.com"}
	host.agyStatus.Account = agentproto.AccountStatus{SignedIn: true, AccountLabel: "Google AI Ultra"}
	host.codexLoaded, host.agyLoaded, host.providerStat.ClaudeLoaded = true, true, true
	host.claude = agentproto.ClaudeStatus{
		Installed: true, AuthStatus: agentproto.ClaudeAuthStatusAuthenticated, CustomEndpoint: "http://127.0.0.1:3425",
	}
	nc := kongproto.NodeConfig{}
	nc.AI.Providers = []kongproto.AIProviderConfig{{Name: "Magpie", BaseURL: "http://localhost:3425/v1"}}
	host.nodeConfigs = map[string]kongproto.NodeConfig{kit.LocalServerID: nc}
	for _, driver := range agentproto.ExternalCLIDrivers {
		host.extBin.ExtBinaryLoaded[driver] = true
		host.extBin.ExtBinaries[driver] = agentproto.ProviderBinaryState{Driver: driver, Phase: agentproto.BinaryPhaseIdle, CanInstallManaged: true}
	}
	host.extBin.ExtBinaries[agentproto.EngineClaude] = installed(agentproto.EngineClaude, "2.1.355")
	return host
}

func openAgents(t *testing.T, host *fakeHost, picture string) (*ui.Tester, *Controller) {
	t.Helper()
	s := New(host)
	s.Navigate(CategoryIndex("agents"))
	tt := settingsBodyTester(host, s)
	tt.Frame()
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" && picture != "" {
		writeTesterPNG(t, dir, "agents-"+picture+"-light.png", tt)
		tt.SetDark(true)
		tt.Frame()
		writeTesterPNG(t, dir, "agents-"+picture+"-dark.png", tt)
		tt.SetDark(false)
		tt.Frame()
	}
	return tt, s
}

func click(t *testing.T, tt *ui.Tester, role ui.AccessRole, label string) {
	t.Helper()
	b, ok := tt.AccessByRole(role, label)
	if !ok {
		t.Fatalf("no %q to click, texts=%v", label, tt.Texts())
	}
	tt.ClickAt(ui.Point{X: b.Bounds.X + b.Bounds.W/2, Y: b.Bounds.Y + b.Bounds.H/2})
	tt.Frame()
}

func TestAgentRowsShowTheAccountAndNothingElse(t *testing.T) {
	host := agentsHost()
	tx := host.Tx()
	tt, s := openAgents(t, host, "normal")
	for _, want := range []string{"Codex", "ChatGPT Pro", "Claude Code", tx.AgentRowThroughFmt("Magpie"), "Antigravity", "Google AI Ultra", tx.AgentsAddTitle(), tx.AgentsAddMoreFmt(5), tx.AgentsKeepUpdatedOn()} {
		if !tt.HasText(want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, hidden := range []string{"a@example.com", tx.CodexBinStatusReadyFmt("0.179.0"), "Grok", tx.AgentRowInstall()} {
		if tt.HasText(hidden) {
			t.Errorf("%q belongs to the agent's page or the list of agents to add", hidden)
		}
	}
	click(t, tt, ui.RoleButton, tx.AgentRowManageFmt("Codex"))
	if s.Nav.Subpage != "agent_codex" || !tt.HasText(tx.CodexBinStatusReadyFmt("0.179.0")) {
		t.Fatalf("page %q without the version, texts=%v", s.Nav.Subpage, tt.Texts())
	}
}

func TestAddAnAgentOffersOnlyWhatIsMissing(t *testing.T) {
	host := agentsHost()
	host.extBin.ExtBinaries[agentproto.EngineGrok] = agentproto.ProviderBinaryState{Driver: agentproto.EngineGrok, Installed: true, AuthStatus: agentproto.ExternalCLIAuthUnauthenticated}
	tx := host.Tx()
	tt, s := openAgents(t, host, "")
	if !tt.HasText("Grok") || !tt.HasText(tx.AgentsAddMoreFmt(4)) {
		t.Fatalf("an installed agent belongs to the list, texts=%v", tt.Texts())
	}
	click(t, tt, ui.RoleButton, tx.AgentsAddTitle())
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		writeTesterPNG(t, dir, "agents-add-light.png", tt)
	}
	installs := 0
	for _, text := range tt.Texts() {
		if text == tx.AgentRowInstall() {
			installs++
		}
	}
	if installs != 4 {
		t.Fatalf("%d agents to install, want 4, texts=%v", installs, tt.Texts())
	}
	s.NavigateSubpage("agent_grok")
	tt.Frame()
	if got := s.pageTitle(tx, s.currentPage()); got != tx.GrokBinTitle() || !tt.HasText(tx.GrokBinTitle()) {
		t.Fatalf("Grok has no page of its own: title %q, texts=%v", got, tt.Texts())
	}
}

func TestFirstAgentIsOfferedOpenly(t *testing.T) {
	host := agentsHost()
	host.codexBin.Binary = agentproto.ProviderBinaryState{Driver: agentproto.EngineCodex, CanInstallManaged: true}
	host.agyBinary = agentproto.ProviderBinaryState{Driver: agentproto.EngineAntigravity, CanInstallManaged: true}
	host.extBin.ExtBinaries[agentproto.EngineClaude] = agentproto.ProviderBinaryState{Driver: agentproto.EngineClaude, CanInstallManaged: true}
	tx := host.Tx()
	tt, _ := openAgents(t, host, "first")
	texts := tt.Texts()
	if !tt.HasText(tx.AgentsAddFirst()) || !slices.Contains(texts, "Codex") || !slices.Contains(texts, "Kimi") {
		t.Fatalf("a new computer should show every agent to install, texts=%v", texts)
	}
}

func TestAgentRowAsksOnlyWhenTheUserIsNeeded(t *testing.T) {
	host := agentsHost()
	host.agyStatus.Account = agentproto.AccountStatus{LoginExpired: true}
	tx := host.Tx()
	tt, s := openAgents(t, host, "needs-you")
	if !tt.HasText(tx.AgentLoginExpiredHint()) {
		t.Fatalf("the expired login is not shown, texts=%v", tt.Texts())
	}
	click(t, tt, ui.RoleButton, tx.AgentRowSignInAgain())
	if s.Nav.Subpage != "agent_antigravity" {
		t.Fatalf("signing in opened %q, want the page with the link", s.Nav.Subpage)
	}

	st := host.codexBin.Binary
	st.UpdateAvailable, st.LatestVersion = true, "0.180.0"
	plan := agentAccount{label: "ChatGPT Pro"}
	with := func(change func(*agentproto.ProviderBinaryState)) agentproto.ProviderBinaryState {
		next := st
		change(&next)
		return next
	}
	for _, tc := range []struct {
		name   string
		st     agentproto.ProviderBinaryState
		acct   agentAccount
		detail string
		action agentRowAction
	}{
		{"installs itself", st, plan, "ChatGPT Pro", agentRowManage},
		{"checking", with(func(s *agentproto.ProviderBinaryState) { s.Phase = agentproto.BinaryPhaseChecking }), plan, "ChatGPT Pro", agentRowManage},
		{"updating", with(func(s *agentproto.ProviderBinaryState) { s.Phase = agentproto.BinaryPhaseUpdating }), plan, "ChatGPT Pro · " + tx.AgentRowUpdating(), agentRowManage},
		{"manual", with(func(s *agentproto.ProviderBinaryState) { s.Config.UpdatePolicy = agentproto.BinaryUpdatePolicyManual }), plan, "ChatGPT Pro · " + tx.AgentRowUpdateAvailable(), agentRowManage},
		{"cannot update itself", with(func(s *agentproto.ProviderBinaryState) { s.CanUpdate = false }), plan, "ChatGPT Pro · " + tx.AgentRowUpdateAvailable(), agentRowManage},
		{"update failed", with(func(s *agentproto.ProviderBinaryState) { s.Phase = agentproto.BinaryPhaseFailed }), plan, "ChatGPT Pro · " + tx.AgentRowUpdateFailed(), agentRowRetry},
		{"install failed", with(func(s *agentproto.ProviderBinaryState) { s.Phase, s.Installed = agentproto.BinaryPhaseFailed, false }), agentAccount{}, tx.AgentRowInstallFailed(), agentRowRetry},
		{"check failed", with(func(s *agentproto.ProviderBinaryState) {
			s.Phase, s.ErrorKind = agentproto.BinaryPhaseFailed, "check_failed"
		}), plan, "ChatGPT Pro", agentRowManage},
		{"install could not reach the release", with(func(s *agentproto.ProviderBinaryState) {
			s.Phase, s.ErrorKind, s.OperationID, s.Installed = agentproto.BinaryPhaseFailed, "check_failed", "op", false
		}), agentAccount{}, tx.AgentRowInstallFailed(), agentRowRetry},
		{"signed out", st, agentAccount{signedOut: true, canSignIn: true}, tx.CodexAccountSignedOut(), agentRowSignIn},
		{"signed out, only in its own app", st, agentAccount{signedOut: true}, tx.CodexAccountSignedOut(), agentRowManage},
		{"signing in", st, agentAccount{expired: true, signingIn: true, canSignIn: true}, tx.AgentRowWaitingSignIn(), agentRowManage},
		{"account unknown", host.codexBin.Binary, agentAccount{}, tx.AgentRowInstalled(), agentRowManage},
	} {
		if got := agentRowViewOf(tx, tc.st, tc.acct); got.detail != tc.detail || got.action != tc.action {
			t.Errorf("%s: %q with action %d, want %q with %d", tc.name, got.detail, got.action, tc.detail, tc.action)
		}
	}
}

func TestKeepAgentsUpToDateSwitch(t *testing.T) {
	host := agentsHost()
	tx := host.Tx()
	tt, _ := openAgents(t, host, "")
	click(t, tt, ui.RoleSwitch, tx.AgentsKeepUpdated())
	if got := host.prefs.Integrations.RuntimeUpdatePolicy; got != agentproto.BinaryUpdatePolicyManual || !tt.HasText(tx.AgentsKeepUpdatedOff()) {
		t.Fatalf("switched off: policy %q, texts=%v", got, tt.Texts())
	}
	click(t, tt, ui.RoleSwitch, tx.AgentsKeepUpdated())
	if got := host.prefs.Integrations.RuntimeUpdatePolicy; got != agentproto.BinaryUpdatePolicyAuto {
		t.Fatalf("switched on: policy %q", got)
	}
}

func TestServiceNames(t *testing.T) {
	host := agentsHost()
	s, tx := New(host), host.Tx()
	for endpoint, want := range map[string]string{
		"http://127.0.0.1:3425":     tx.AgentRowThroughFmt("Magpie"),
		"http://127.0.0.1:9000":     tx.AgentRowThroughOnFmt(s.SettingsTargetLabel(tx, kit.LocalServerID)),
		"https://gateway.example":   tx.AgentRowThroughFmt("gateway.example"),
		"https://gateway.example:8": tx.AgentRowThroughFmt("gateway.example"),
	} {
		if got := s.modelServiceLabel(tx, kit.LocalServerID, endpoint); got != want {
			t.Errorf("%s is shown as %q, want %q", endpoint, got, want)
		}
	}
}

// On a phone in Chinese every row keeps its name, its account and a button
// large enough to tap.
func TestAgentRowsFitAPhone(t *testing.T) {
	host := agentsHost()
	host.prefs.Interface.Language = "zh-Hans"
	host.desktop = false
	host.viewport = kit.ViewportProfile{WindowW: 390, WindowH: 844, UsableW: 390, UsableH: 844, SinglePane: true, PhoneLayout: true}
	host.codexStatus.Account = agentproto.AccountStatus{LoginExpired: true}
	host.agyBinary.Phase, host.agyBinary.DownloadedBytes, host.agyBinary.TotalBytes = agentproto.BinaryPhaseDownloading, 35_300_000, 112_900_000
	s := New(host)
	s.Navigate(CategoryIndex("agents"))
	tt := ui.NewTesterWith(func() {
		c := ui.Current()
		_, p, _ := host.WindowTheme()
		_, content, card, _, _, _, _, _ := kit.AppSettingsSurfaces(c.Theme().Dark, p)
		c.Root().Style(style.Background(content))
		ui.ScrollView().Style(style.Width(style.Fill), style.Height(style.Fill)).Children(func() {
			ui.Column().Style(style.Width(style.Fill), style.Padding(16)).Children(func() { s.showPage(p, card) })
		})
	}, 390, 844, ui.TesterOptions{Preferences: ui.Preferences{Pointer: ui.PointerCoarse, NoHover: true, ReduceMotion: true}})
	tt.Frame()
	if dir := os.Getenv("KONG_RENDER_DIR"); dir != "" {
		writeTesterPNG(t, dir, "agents-phone-zh.png", tt)
	}
	tx := host.Tx()
	for _, want := range []string{tx.AgentLoginExpiredHint(), "Google AI Ultra · " + tx.AgentRowUpdating(), tx.AgentRowThroughFmt("Magpie")} {
		if !tt.HasText(want) {
			t.Errorf("missing %q, texts=%v", want, tt.Texts())
		}
	}
	for _, label := range []string{tx.AgentRowSignInAgain(), tx.AgentRowManageFmt("Antigravity")} {
		b, ok := tt.AccessByRole(ui.RoleButton, label)
		if !ok || b.Bounds.H < 34 || b.Bounds.X+b.Bounds.W > 390 {
			t.Errorf("%q: found %v at %+v", label, ok, b.Bounds)
		}
	}
}

// Looking for versions touches agents that are not installed as well. They stay
// among the ones to add.
func TestCheckingAMissingAgentIsNotAFailedInstall(t *testing.T) {
	for name, st := range map[string]agentproto.ProviderBinaryState{
		"checking":     {Phase: agentproto.BinaryPhaseChecking},
		"check failed": {Phase: agentproto.BinaryPhaseFailed, ErrorKind: "check_failed"},
	} {
		host := agentsHost()
		st.Driver, st.CanInstallManaged = agentproto.EngineCodex, true
		host.codexBin.Binary = st
		tt, _ := openAgents(t, host, "missing-"+strings.ReplaceAll(name, " ", "-"))
		tx := host.Tx()
		if tt.HasText(tx.AgentRowInstallFailed()) || tt.HasText("Codex") {
			t.Errorf("%s: a missing agent is listed as if it had been installed, texts=%v", name, tt.Texts())
		}
	}
}

func TestSettingsSearchFindsAgentUpdates(t *testing.T) {
	_, s := openAgents(t, agentsHost(), "search")
	for _, loc := range []string{"en", "zh-Hans"} {
		tx := locales.In(loc)
		for _, q := range []string{tx.AgentsKeepUpdated(), tx.AgentsAddTitle(), tx.AgentRowSignInAgain()} {
			s.Nav.Query = q
			if !s.Matches(Categories[CategoryIndex("agents")], tx) {
				t.Errorf("%s: searching %q does not find the agents page", loc, q)
			}
		}
	}
}
