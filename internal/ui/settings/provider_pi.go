package settings

import (
	"context"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// PiProviderUIState holds the last Pi account/model status loaded from a server.
type PiProviderUIState struct {
	Status      agentproto.PiStatus
	Loaded      bool
	Loading     bool
	Busy        bool
	Err         string
	LastAttempt time.Time
	UpdatedAt   time.Time
}

func (s *Controller) piProviderStateFor(serverID string) *PiProviderUIState {
	sid := kit.NormalizeServerID(serverID)
	if s.PiProviders == nil {
		s.PiProviders = make(map[string]*PiProviderUIState)
	}
	st := s.PiProviders[sid]
	if st == nil {
		st = &PiProviderUIState{}
		s.PiProviders[sid] = st
	}
	return st
}

func (s *Controller) ensurePiProviderStatusFor(serverID string) {
	sid := kit.NormalizeServerID(serverID)
	st := s.piProviderStateFor(sid)
	retryReady := st.Err == "" || time.Since(st.LastAttempt) >= 15*time.Second
	if s.host.HasControlBackendFor(sid) && !st.Loaded && !st.Loading && retryReady {
		s.refreshPiProviderStatusFor(sid, false)
	}
}

func (s *Controller) refreshPiProviderStatusFor(serverID string, refresh bool) {
	sid := kit.NormalizeServerID(serverID)
	gw := s.host.GWMgr()
	if gw == nil || !gw.HasControlBackendFor(sid) {
		return
	}
	st := s.piProviderStateFor(sid)
	if st.Loading {
		return
	}
	st.Loading = true
	st.Busy = true
	st.Err = ""
	st.LastAttempt = time.Now()
	s.host.InvalidateAllWindows()

	gen := gw.ServerGenFor(sid)
	method := "provider.status"
	payload := map[string]any{"driver": agentproto.EnginePi}
	if refresh {
		method = "provider.refresh"
		payload["force"] = true
		payload["refresh_models"] = true
	}
	gw.RunAgentRPC(func() {
		var snap agentproto.ProviderStatusSnapshot
		err := gw.CallServerNode(context.Background(), sid, method, payload, &snap)
		s.host.PostHubUIUpdate(func() {
			st.Loading = false
			st.Busy = false
			if gw.ServerGenFor(sid) != gen {
				s.host.InvalidateAllWindows()
				return
			}
			if err != nil {
				st.Err = err.Error()
				s.host.InvalidateAllWindows()
				return
			}
			next, ok := agentproto.DecodeProviderStatusDetail[agentproto.PiStatus](snap)
			if !ok {
				st.Err = "Pi returned an empty status snapshot"
				s.host.InvalidateAllWindows()
				return
			}
			st.Status = agentproto.ClonePiStatus(next)
			st.Loaded = true
			st.UpdatedAt = time.Now()
			if rt := s.host.ProviderRuntime(); rt.ProviderStat != nil {
				rt.ProviderStat.Catalog.ApplyStatusSnapshot(sid, snap)
			}
			s.host.InvalidateAllWindows()
		})
	})
}

func (s *page) piAccountSettingsSection(p kit.Palette, card style.Color) {
	c, tx := ui.Current(), s.host.Tx()
	pi := s.piProviderStateFor(s.target)
	st := func() agentproto.PiStatus { return pi.Status }
	loaded := live.Of(func() bool { return pi.Loaded })
	copies := func(key, label string, text func() string) ui.Element {
		return kit.SettingsButton(key, p, label).OnClick(func() {
			c.WriteClipboard(text())
			s.host.QueueToast("success", tx.ServerCopied(), "")
		})
	}
	live.Sync(func() { s.ensurePiProviderStatusFor(s.target) })

	kit.SettingsHeading(p, tx.PiAccountHeading())
	kit.SettingsCard(card, func() {
		kit.SettingsRow(p, tx.PiAccountStatusTitle(), func() string { return piAccountStatusText(tx, st(), pi) }, func() {
			kit.SettingsButton("pi-account-refresh", p, tx.CodexAccountRefreshAction()).
				Disabled(live.Of(func() bool { return !s.host.HasControlBackendFor(s.target) || pi.Busy })).
				OnClick(func() { s.refreshPiProviderStatusFor(s.target, true) })
		})
		noted(p, p.Danger, func() string { return pi.Err })
		ui.Show(loaded, func() {
			noted(p, p.Muted, func() string {
				if st().Installed {
					return ""
				}
				return tx.PiAccountInstallHint()
			})
			live.Show(func() bool { return len(st().AuthProviders) > 0 }, func() {
				kit.SettingsRule(p)
				kit.SettingsRow(p, tx.PiAccountAuthProvidersTitle(), func() string { return piAuthProviderList(tx, st().AuthProviders) }, nil)
			})
			kit.SettingsRule(p)
			kit.SettingsRow(p, tx.PiAccountModelsTitle(), func() string { return piModelsSummary(tx, st()) }, nil)
			kit.SettingsRule(p)
			kit.SettingsRow(p, tx.PiAccountDefaultModelTitle(), func() string { return piDefaultModelSummary(tx, st()) }, nil)
			live.Each(func() []agentproto.PiModelProvider { return st().ModelProviders }, func(by agentproto.PiModelProvider) string { return by.Name },
				func(name string, by func() agentproto.PiModelProvider) {
					kit.SettingsRule(p)
					kit.SettingsRow(p, name, func() string { return piModelProviderSummary(tx, by()) }, nil)
				})
			live.Each(func() []string { return st().Warnings }, func(line string) string { return line }, func(line string, _ func() string) {
				noted(p, p.Warning, func() string { return line })
			})
		})
	})

	ui.Show(loaded, func() {
		kit.SettingsHeading(p, tx.PiConfigHeading())
		kit.SettingsCard(card, func() {
			dir := live.Of(func() string { return st().ConfigDir })
			kit.SettingsRow(p, tx.PiConfigDirTitle(), func() string { return pathfmt.ShortenHome(dir()) }, func() {
				copies("pi-config-copy-dir", tx.PiAccountCopyPathAction(), dir).Disabled(func() bool { return strings.TrimSpace(dir()) == "" })
			})
			kit.SettingsRule(p)
			kit.SettingsRow(p, tx.PiConfigFilesTitle(), tx.PiConfigFilesDesc(), nil)
			kit.SettingsRule(p)
			kit.SettingsRow(p, tx.PiConfigCommandTitle(), tx.PiConfigCommandDesc(), func() {
				copies("pi-config-copy-command", tx.PiAccountCopyCommandAction(), live.Just("pi config"))
			})
		})
	})
}

func piAccountStatusText(tx locales.Messages, st agentproto.PiStatus, state *PiProviderUIState) string {
	if !state.Loaded {
		if state.Loading {
			return tx.PiAccountStatusLoading()
		}
		return tx.PiAccountStatusUnknown()
	}
	if st.AuthStatus != agentproto.ExternalCLIAuthAuthenticated {
		return tx.PiAccountStatusSignedOut()
	}
	if len(st.AuthProviders) > 0 {
		names := make([]string, 0, len(st.AuthProviders))
		for _, provider := range st.AuthProviders {
			names = append(names, provider.Provider)
		}
		return tx.PiAccountStatusSignedInFmt(strings.Join(names, ", "))
	}
	if len(st.ModelProviders) > 0 {
		names := make([]string, 0, len(st.ModelProviders))
		for _, provider := range st.ModelProviders {
			names = append(names, provider.Name)
		}
		return tx.PiAccountStatusConfiguredFmt(strings.Join(names, ", "))
	}
	return tx.PiAccountStatusConfigured()
}

func piAuthProviderList(tx locales.Messages, providers []agentproto.PiAuthProvider) string {
	values := make([]string, 0, len(providers))
	for _, provider := range providers {
		if provider.Type == "" {
			values = append(values, provider.Provider)
			continue
		}
		values = append(values, tx.PiAuthProviderFmt(provider.Provider, strings.ToUpper(provider.Type)))
	}
	return strings.Join(values, " · ")
}

func piModelsSummary(tx locales.Messages, st agentproto.PiStatus) string {
	if len(st.Models) == 0 {
		return tx.PiAccountModelsNone()
	}
	names := make([]string, 0, len(st.ModelProviders))
	for _, provider := range st.ModelProviders {
		names = append(names, provider.Name)
	}
	if len(names) == 0 {
		return tx.PiAccountModelsCountFmt(len(st.Models))
	}
	return tx.PiAccountModelsCountFmt(len(st.Models)) + " · " + strings.Join(names, ", ")
}

func piDefaultModelSummary(tx locales.Messages, st agentproto.PiStatus) string {
	model := strings.TrimSpace(st.DefaultModel)
	if model == "" {
		return tx.PiAccountDefaultModelUnset()
	}
	if provider := strings.TrimSpace(st.DefaultProvider); provider != "" {
		model = provider + " · " + model
	}
	if thinking := strings.TrimSpace(st.DefaultThinking); thinking != "" {
		model += " · " + tx.PiAccountThinkingFmt(thinking)
	}
	return model
}

func piModelProviderSummary(tx locales.Messages, provider agentproto.PiModelProvider) string {
	parts := []string{tx.PiAccountModelsCountFmt(provider.ModelCount)}
	if provider.API != "" {
		parts = append(parts, provider.API)
	}
	if provider.BaseURL != "" {
		parts = append(parts, provider.BaseURL)
	}
	return strings.Join(parts, " · ")
}
