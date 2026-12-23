package settings

import (
	"context"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/pathfmt"
	"kong/internal/ui/kit"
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

func (s *Controller) piAccountSettingsSection(c *ui.Context, p kit.Palette, card ui.Color) {
	tx := s.host.Tx(c)
	sid := s.SettingsPreviewServerID()
	state := s.piProviderStateFor(sid)
	hasControl := s.host.HasControlBackendFor(sid)
	s.ensurePiProviderStatusFor(sid)
	st := state.Status

	kit.SettingsHeading(c, p, tx.PiAccountHeading())
	kit.SettingsCard(c, card, func() {
		kit.SettingsRow(c, p, tx.PiAccountStatusTitle(), piAccountStatusText(tx, st, state), func() {
			kit.SettingsButton(c, "pi-account-refresh", p, tx.CodexAccountRefreshAction()).
				Disabled(!hasControl || state.Busy).
				OnClick(func() { s.refreshPiProviderStatusFor(sid, true) })
		})

		if state.Err != "" {
			kit.SettingsRule(c, p)
			ui.Text(c, state.Err).FontSize(kit.FontLabel).TextColor(p.Danger).Selectable().FillWidth()
		}
		if !state.Loaded {
			return
		}
		if !st.Installed {
			kit.SettingsRule(c, p)
			ui.Text(c, tx.PiAccountInstallHint()).FontSize(kit.FontLabel).TextColor(p.Muted).FillWidth()
		}
		if len(st.AuthProviders) > 0 {
			kit.SettingsRule(c, p)
			kit.SettingsRow(c, p, tx.PiAccountAuthProvidersTitle(), piAuthProviderList(tx, st.AuthProviders), nil)
		}

		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.PiAccountModelsTitle(), piModelsSummary(tx, st), nil)
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.PiAccountDefaultModelTitle(), piDefaultModelSummary(tx, st), nil)

		for _, provider := range st.ModelProviders {
			kit.SettingsRule(c, p)
			kit.SettingsRow(c, p, provider.Name, piModelProviderSummary(tx, provider), nil)
		}
		for _, warning := range st.Warnings {
			kit.SettingsRule(c, p)
			ui.Text(c, warning).FontSize(kit.FontLabel).TextColor(p.Warning).Selectable().FillWidth()
		}
	})

	if !state.Loaded {
		return
	}
	kit.SettingsHeading(c, p, tx.PiConfigHeading())
	kit.SettingsCard(c, card, func() {
		kit.SettingsRow(c, p, tx.PiConfigDirTitle(), pathfmt.ShortenHome(st.ConfigDir), func() {
			kit.SettingsButton(c, "pi-config-copy-dir", p, tx.PiAccountCopyPathAction()).
				Disabled(strings.TrimSpace(st.ConfigDir) == "").
				OnClick(func() {
					c.Services().WriteClipboard(st.ConfigDir)
					s.host.QueueToast("success", tx.ServerCopied(), "")
				})
		})
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.PiConfigFilesTitle(), tx.PiConfigFilesDesc(), nil)
		kit.SettingsRule(c, p)
		kit.SettingsRow(c, p, tx.PiConfigCommandTitle(), tx.PiConfigCommandDesc(), func() {
			kit.SettingsButton(c, "pi-config-copy-command", p, tx.PiAccountCopyCommandAction()).
				OnClick(func() {
					c.Services().WriteClipboard("pi config")
					s.host.QueueToast("success", tx.ServerCopied(), "")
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
