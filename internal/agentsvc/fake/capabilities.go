//go:build !ios && !android

package fake

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/agentsvc"

	"github.com/kilingzhang/fake-agent-sdk-go/fakeagent"
)

var (
	_ agentsvc.ProviderDriver            = (*Driver)(nil)
	_ agentsvc.ProviderSession           = (*Session)(nil)
	_ agentsvc.CapabilitiesProvider      = (*Driver)(nil)
	_ agentsvc.StatusProvider            = (*Driver)(nil)
	_ agentsvc.HistoryProvider           = (*Driver)(nil)
	_ agentsvc.SessionForkDriver         = (*Driver)(nil)
	_ agentsvc.SessionInterruptDriver    = (*Driver)(nil)
	_ agentsvc.CompactableDriver         = (*Driver)(nil)
	_ agentsvc.BackgroundTaskController  = (*Driver)(nil)
	_ agentsvc.SessionMCPController      = (*Driver)(nil)
	_ agentsvc.RuntimeModeLimitsProvider = (*Driver)(nil)
	_ agentsvc.CachedUsageLimitsProvider = (*Driver)(nil)
)

func toProtoCapabilities(c fakeagent.Capabilities) agentproto.ProviderCapabilities {
	return agentproto.ProviderCapabilities{
		SupportsNonDestructiveSteer:     c.SupportsNonDestructiveSteer,
		SupportsSelectionSwitchViaSteer: c.SupportsNonDestructiveSteer && c.SupportsInSessionModelSwitch,
		SupportsInSessionModelSwitch:    c.SupportsInSessionModelSwitch,
		SupportsDynamicMCP:              c.SupportsDynamicMCP,
		SupportsNativeFork:              c.SupportsNativeFork,
		SupportsManualCompact:           c.SupportsManualCompact,
		SupportsNativeReview:            c.SupportsNativeReview,
		SupportsTurnRollback:            c.SupportsTurnRollback,
		SupportsBackgroundTasks:         c.SupportsBackgroundTasks,
		SupportsStopTask:                c.SupportsStopTask,
		SupportsExternalHistoryImport:   c.SupportsExternalHistoryImport,
		SupportsRuntimeModeLimits:       c.SupportsRuntimeModeLimits,
		SupportsMCPOAuth:                c.SupportsMCPOAuth,
		SupportsFastMode:                c.SupportsFastMode,
		SupportsPromptUltrathink:        c.SupportsPromptUltrathink,
		PreserveBackgroundOnIdle:        c.PreserveBackgroundOnIdle,
	}
}

func toModelOptions(models []fakeagent.ModelInfo) []agentproto.ModelOption {
	out := make([]agentproto.ModelOption, 0, len(models))
	for _, m := range models {
		out = append(out, agentproto.ModelOption{
			ID:                     m.ID,
			Model:                  m.Model,
			DisplayName:            m.DisplayName,
			IsDefault:              m.IsDefault,
			DefaultReasoningEffort: m.DefaultEffort,
			SupportedEfforts:       slices.Clone(m.SupportedEfforts),
			ContextWindows:         slices.Clone(m.ContextWindows),
			DefaultContextWindow:   m.DefaultContextWindow,
			ServiceTiers:           slices.Clone(m.ServiceTiers),
			InputModalities:        slices.Clone(m.InputModalities),
			SupportsThinkingToggle: m.SupportsThinkingToggle,
			SupportsUltracode:      m.SupportsUltracode,
		})
	}
	return out
}

// Capabilities maps the configured fakeagent.Capabilities into Kong's ProviderCapabilities.
func (d *Driver) Capabilities() agentproto.ProviderCapabilities {
	if d == nil || d.client == nil {
		return agentproto.DefaultCapabilitiesForEngine(agentproto.EngineFake)
	}
	return toProtoCapabilities(d.client.Capabilities())
}

// Status returns an always-ready unified ProviderStatusSnapshot backed by fakeagent.
func (d *Driver) Status(_ context.Context, opts agentproto.ProviderStatusOptions) (agentproto.ProviderStatusSnapshot, error) {
	if d == nil || d.client == nil {
		return agentproto.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	inst := strings.TrimSpace(opts.InstanceID)
	if inst == "" {
		inst = "fake:default"
	}
	sdkCmds := d.client.SlashCommands()
	slashCmds := make([]agentproto.ProviderSlashCommand, 0, len(sdkCmds))
	for _, cmd := range sdkCmds {
		slashCmds = append(slashCmds, agentproto.ProviderSlashCommand{
			Name:         cmd.Name,
			Description:  cmd.Description,
			ArgumentHint: cmd.ArgumentHint,
		})
	}
	return agentproto.ProviderStatusSnapshot{
		Driver:                agentproto.EngineFake,
		InstanceID:            inst,
		Running:               true,
		Installed:             true,
		Authenticated:         true,
		Ready:                 true,
		Version:               "fake-1.0.0",
		HasCapabilities:       true,
		Capabilities:          d.Capabilities(),
		Models:                toModelOptions(d.client.Models()),
		SlashCommands:         slashCmds,
		SupportedRuntimeModes: slices.Clone(d.client.SupportedRuntimeModes()),
	}, nil
}

// RefreshStatus returns Status without launching external probes.
func (d *Driver) RefreshStatus(ctx context.Context, opts agentproto.ProviderStatusOptions) (agentproto.ProviderStatusSnapshot, error) {
	return d.Status(ctx, opts)
}

// Configure updates fake capabilities, locale, or stream pacing from JSON and returns updated status.
func (d *Driver) Configure(ctx context.Context, raw json.RawMessage) (agentproto.ProviderStatusSnapshot, error) {
	if d == nil || d.client == nil {
		return agentproto.ProviderStatusSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	if len(raw) > 0 {
		var patch struct {
			Capabilities *fakeagent.Capabilities `json:"capabilities,omitempty"`
			Locale       string                  `json:"locale,omitempty"`
			StreamTickMs *int64                  `json:"stream_tick_ms,omitempty"`
		}
		if err := json.Unmarshal(raw, &patch); err != nil {
			return agentproto.ProviderStatusSnapshot{}, err
		}
		if patch.Capabilities != nil {
			d.client.SetCapabilities(*patch.Capabilities)
		}
		if loc := strings.TrimSpace(patch.Locale); loc != "" && d.setLocale != nil {
			d.setLocale(loc)
		}
		if patch.StreamTickMs != nil && d.setStreamTick != nil {
			ms := max(*patch.StreamTickMs, int64(0))
			d.setStreamTick(time.Duration(ms) * time.Millisecond)
		}
	}
	return d.Status(ctx, agentproto.ProviderStatusOptions{})
}

// HydrateSession delegates session hydration to Kong's localHistoryNamespaceFake store when wired to Service.
func (d *Driver) HydrateSession(ctx context.Context, sess agentproto.Session, _ agentproto.Project, _ []agentproto.KnownTurnFingerprint) (agentproto.HydrateResult, error) {
	if d == nil || d.svc == nil {
		return agentproto.HydrateResult{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.HydrateLocalSession(ctx, sess, agentsvc.LocalHistoryNamespaceFake)
}

// LoadPersistedTurns loads persisted turns from Kong's localHistoryNamespaceFake store when wired to Service.
func (d *Driver) LoadPersistedTurns(ctx context.Context, sess agentproto.Session, _ agentproto.Project, _ agentsvc.HistoryLoadOptions) (agentsvc.HistorySnapshot, error) {
	if d == nil || d.svc == nil {
		return agentsvc.HistorySnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	return d.svc.LoadLocalHistorySnapshot(agentsvc.LocalHistoryNamespaceFake, sess, agentproto.EngineFake), nil
}

// ForkSession forks an EngineFake session when SupportsNativeFork is enabled.
func (d *Driver) ForkSession(ctx context.Context, sess agentproto.Session, proj agentproto.Project, opts agentproto.ForkSessionOptions) (agentproto.Session, agentproto.IndexSnapshot, error) {
	if !d.Capabilities().SupportsNativeFork || d.svc == nil {
		return agentproto.Session{}, agentproto.IndexSnapshot{}, agentsvc.ErrUnsupportedCapability
	}
	nativeForkFn := func(ctx context.Context, srcNativeID, effModel, effEffort, effRuntime string) string {
		ps := d.svc.ActiveProviderSession(sess.ID)
		if ps == nil || !ps.Alive() {
			return ""
		}
		if forkedID, err := ps.ForkSession(ctx, agentsvc.ProviderForkOptions{
			SourceNativeThreadID: srcNativeID,
			Cwd:                  proj.RootPath,
			Model:                effModel,
			Effort:               effEffort,
			RuntimeMode:          effRuntime,
		}); err == nil {
			return strings.TrimSpace(forkedID)
		}
		return ""
	}
	return d.svc.ForkLocalHistorySession(ctx, sess, proj, agentsvc.LocalHistoryNamespaceFake, opts, nativeForkFn)
}

// InterruptSession interrupts any matching active fakeagent session when no live handle is cached in Service.
func (d *Driver) InterruptSession(_ context.Context, sess agentproto.Session) error {
	if d == nil || d.client == nil {
		return nil
	}
	if sdkSess := d.client.Session(sess.ID); sdkSess != nil {
		_ = sdkSess.InterruptTurn("")
		if sdkSess.RunningBackgroundCount() > 0 {
			sdkSess.StopBackgroundTask("", "Stopped from UI.")
		}
	}
	return nil
}

// CompactSession delegates manual compaction to fakeagent and persists/emits a compaction timeline item.
func (d *Driver) CompactSession(_ context.Context, sess agentproto.Session, _ agentproto.Project) error {
	if d == nil || d.client == nil {
		return agentsvc.ErrUnsupportedCapability
	}
	if err := d.client.RecordCompact(sess.ID); err != nil {
		if errors.Is(err, fakeagent.ErrUnsupported) {
			return agentsvc.ErrUnsupportedCapability
		}
		return err
	}
	if d.svc != nil {
		d.svc.AppendLocalCompactionItem(agentsvc.LocalHistoryNamespaceFake, sess.ID, 18400, 4600)
	}
	return nil
}

// StopTask delegates background task cancellation to fakeagent.
func (d *Driver) StopTask(_ context.Context, sessionID, taskID string) error {
	if d == nil || d.client == nil {
		return agentsvc.ErrUnsupportedCapability
	}
	if err := d.client.StopTask(sessionID, taskID, ""); err != nil {
		if errors.Is(err, fakeagent.ErrUnsupported) {
			return agentsvc.ErrUnsupportedCapability
		}
		return err
	}
	return nil
}

// ReconnectMCPServer delegates MCP server reconnect to fakeagent.Client.
func (d *Driver) ReconnectMCPServer(_ context.Context, sessionID, serverName string) error {
	if d == nil || d.client == nil {
		return agentsvc.ErrUnsupportedCapability
	}
	return d.client.ReconnectMCPServer(sessionID, serverName)
}

// AuthenticateMCPServer starts an OAuth sign-in URL for serverName when SupportsMCPOAuth is enabled.
func (d *Driver) AuthenticateMCPServer(_ context.Context, sessionID, serverName string) (string, error) {
	if d == nil || d.client == nil {
		return "", agentsvc.ErrUnsupportedCapability
	}
	authURL, err := d.client.AuthenticateMCPServer(sessionID, serverName)
	if errors.Is(err, fakeagent.ErrUnsupported) {
		return "", agentsvc.ErrUnsupportedCapability
	}
	return authURL, err
}

// SubmitMCPOAuthCallback completes an OAuth callback for serverName when SupportsMCPOAuth is enabled.
func (d *Driver) SubmitMCPOAuthCallback(_ context.Context, sessionID, serverName, callbackURL string) error {
	if d == nil || d.client == nil {
		return agentsvc.ErrUnsupportedCapability
	}
	err := d.client.SubmitMCPOAuthCallback(sessionID, serverName, callbackURL)
	if errors.Is(err, fakeagent.ErrUnsupported) {
		return agentsvc.ErrUnsupportedCapability
	}
	return err
}

// RuntimeModeLimits reports the dynamically configured Fake Agent runtime modes.
func (d *Driver) RuntimeModeLimits(_ context.Context, _, _ string) (agentproto.RuntimeModeLimitsResponse, error) {
	if d == nil || d.client == nil {
		return agentproto.RuntimeModeLimitsResponse{}, agentsvc.ErrUnsupportedCapability
	}
	if !d.Capabilities().SupportsRuntimeModeLimits {
		return agentproto.RuntimeModeLimitsResponse{
			Driver:         agentproto.EngineFake,
			SupportedModes: slices.Clone(d.client.SupportedRuntimeModes()),
		}, nil
	}
	return agentproto.RuntimeModeLimitsResponse{
		Driver:         agentproto.EngineFake,
		SupportedModes: slices.Clone(d.client.SupportedRuntimeModes()),
	}, nil
}
