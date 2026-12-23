//go:build !ios && !android

package codex

import (
	"context"
	"kong/internal/agentproto"
	"strings"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
)

const maxModelListPages = 10

// ListModels returns available Codex models from the shared app-server or cached status.
func (d *Driver) ListModels(ctx context.Context, _ string) ([]agentproto.ModelOption, error) {
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		if d.svc != nil {
			if cached := d.CachedDaemonStatus().Models; len(cached) > 0 {
				return cached, nil
			}
		}
		d.mu.RLock()
		cached := agentproto.CloneModelOptions(d.catalog.cachedModels)
		d.mu.RUnlock()
		if len(cached) > 0 {
			return cached, nil
		}
		return nil, err
	}
	models, err := listAllModels(ctx, proc.Client)
	if err != nil {
		return nil, err
	}
	d.setCachedModels(models)
	return models, nil
}

func (d *Driver) setCachedModels(models []agentproto.ModelOption) {
	d.mu.Lock()
	d.catalog.cachedModels = agentproto.CloneModelOptions(models)
	d.catalog.modelsLoaded = true
	d.mu.Unlock()
	if d.svc != nil {
		d.svc.SetCachedCodexModels(models)
	}
}

func (d *Driver) defaultReasoningEffortForModel(modelID string) string {
	target := strings.TrimSpace(modelID)
	if target == "" {
		return ""
	}
	if d.svc != nil {
		models, _, _, _ := d.svc.CachedCodexCatalogSnapshot()
		if len(models) > 0 {
			if m, ok := agentproto.FindModelOption(models, target); ok {
				return strings.TrimSpace(m.DefaultReasoningEffort)
			}
		}
	}
	d.mu.RLock()
	cached := agentproto.CloneModelOptions(d.catalog.cachedModels)
	d.mu.RUnlock()
	if m, ok := agentproto.FindModelOption(cached, target); ok {
		return strings.TrimSpace(m.DefaultReasoningEffort)
	}
	return ""
}

// effectiveCodexEffort resolves an explicit reasoning effort or falls back to the model's advertised default (#47811/#45953).
func (d *Driver) effectiveCodexEffort(modelID, explicit string) string {
	if eff := strings.TrimSpace(explicit); eff != "" {
		return eff
	}
	return d.defaultReasoningEffortForModel(modelID)
}

func (d *Driver) agentModelSupportsFast(ctx context.Context, proc *appserver.Process, modelID string) bool {
	if d.svc != nil {
		models, _, _, _ := d.svc.CachedCodexCatalogSnapshot()
		if len(models) > 0 {
			if m, ok := agentproto.FindModelOption(models, modelID); ok {
				return m.SupportsFast()
			}
			return true
		}
	} else {
		d.mu.RLock()
		loaded := d.catalog.modelsLoaded
		cached := agentproto.CloneModelOptions(d.catalog.cachedModels)
		d.mu.RUnlock()
		if loaded {
			if m, ok := agentproto.FindModelOption(cached, modelID); ok {
				return m.SupportsFast()
			}
			return true
		}
	}
	if proc != nil && proc.Client != nil {
		listCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		models, err := listAllModels(listCtx, proc.Client)
		cancel()
		if err == nil {
			d.setCachedModels(models)
			if m, ok := agentproto.FindModelOption(models, modelID); ok {
				return m.SupportsFast()
			}
		}
	}
	return true
}

func listAllModels(ctx context.Context, client *protocol.Client) ([]agentproto.ModelOption, error) {
	var all []agentproto.ModelOption
	var cursor *string
	for page := 0; page < maxModelListPages; page++ {
		resp, err := client.Model.List(ctx, protocol.ModelListParams{Cursor: cursor})
		if err != nil {
			return all, err
		}
		for _, m := range resp.Data {
			if m.Hidden {
				continue
			}
			opt := agentproto.ModelOption{
				ID:                     m.ID,
				Model:                  m.Model,
				DisplayName:            m.DisplayName,
				IsDefault:              m.IsDefault,
				DefaultReasoningEffort: string(m.DefaultReasoningEffort),
			}
			for _, re := range m.SupportedReasoningEfforts {
				opt.SupportedEfforts = append(opt.SupportedEfforts, string(re.ReasoningEffort))
			}
			if m.InputModalities == nil {
				opt.InputModalities = []string{string(protocol.InputModalityText), string(protocol.InputModalityImage)}
			} else {
				opt.InputModalities = make([]string, len(m.InputModalities))
				for i, mod := range m.InputModalities {
					opt.InputModalities[i] = string(mod)
				}
			}
			if m.ServiceTiers != nil || m.AdditionalSpeedTiers != nil {
				seenTiers := make(map[string]bool, len(m.ServiceTiers)+len(m.AdditionalSpeedTiers))
				tiers := make([]string, 0, len(m.ServiceTiers)+len(m.AdditionalSpeedTiers))
				for _, st := range m.ServiceTiers {
					id := strings.ToLower(strings.TrimSpace(st.ID))
					if id != "" && !seenTiers[id] {
						seenTiers[id] = true
						tiers = append(tiers, id)
					}
				}
				for _, raw := range m.AdditionalSpeedTiers {
					id := strings.ToLower(strings.TrimSpace(raw))
					if id != "" && !seenTiers[id] {
						seenTiers[id] = true
						tiers = append(tiers, id)
					}
				}
				opt.ServiceTiers = tiers
			}
			all = append(all, opt)
		}
		if resp.NextCursor == nil || *resp.NextCursor == "" {
			break
		}
		cursor = resp.NextCursor
	}
	return all, nil
}

func summarizeAccount(resp protocol.GetAccountResponse) agentproto.AccountStatus {
	out := agentproto.AccountStatus{RequiresOpenaiAuth: resp.RequiresOpenaiAuth}
	if resp.Account == nil || resp.Account.Value == nil {
		return out
	}
	switch acc := resp.Account.Value.(type) {
	case *protocol.ChatgptAccount:
		out.SignedIn = true
		out.AuthMode = "chatgpt"
		out.PlanType = string(acc.PlanType)
		if acc.WorkspaceName != nil {
			out.WorkspaceName = strings.TrimSpace(*acc.WorkspaceName)
		}
		if acc.Email != nil && *acc.Email != "" {
			out.AccountLabel = strings.TrimSpace(*acc.Email)
		} else if out.WorkspaceName != "" {
			out.AccountLabel = out.WorkspaceName
		}
	case *protocol.ApiKeyAccount:
		out.SignedIn = true
		out.AuthMode = "apiKey"
	case *protocol.AmazonBedrockAccount:
		out.SignedIn = true
		out.AuthMode = "bedrock"
	case *protocol.GcpAccount:
		out.SignedIn = true
		out.AuthMode = "gcp"
	}
	return out
}

// CachedDaemonStatus builds a zero-subprocess Codex daemon status snapshot.
func (d *Driver) CachedDaemonStatus() agentproto.DaemonStatus {
	d.mu.RLock()
	running := d.procState.proc != nil
	binPath := d.procState.binPath
	localModels := agentproto.CloneModelOptions(d.catalog.cachedModels)
	localAccount := d.catalog.lastAccount
	loginExpired := d.catalog.loginExpired
	authState := d.authState
	d.mu.RUnlock()

	profile := d.ProtocolProfile()
	ver := profile.Version.Raw
	if d.svc != nil {
		models, acct, cachedBin, cachedVer := d.svc.CachedCodexCatalogSnapshot()
		if len(models) > 0 {
			localModels = models
		}
		if acct.SignedIn || acct.AuthMode != "" || acct.RequiresOpenaiAuth {
			localAccount = acct
		}
		if binPath == "" {
			binPath = cachedBin
		}
		if ver == "" {
			ver = cachedVer
		}
	}
	localAccount.LoginExpired = loginExpired && !localAccount.SignedIn
	return agentproto.DaemonStatus{
		Running:       running,
		CodexPath:     binPath,
		ServerVersion: ver,
		ProtocolMode:  profile.Mode,
		Account:       localAccount,
		AuthState:     authState,
		Models:        localModels,
	}
}

// DaemonStatus queries live account and model state from the shared codex app-server.
func (d *Driver) DaemonStatus(ctx context.Context) agentproto.DaemonStatus {
	st := d.CachedDaemonStatus()
	proc, binPath, _, err := d.ensureProcess(ctx)
	profile := d.ProtocolProfile()
	ver := profile.Version.Raw
	if ver == "" {
		ver = st.ServerVersion
	}
	if err != nil {
		st.Running = false
		st.Error = err.Error()
		st.ServerVersion = ver
		st.ProtocolMode = profile.Mode
		return st
	}
	st.Running = true
	st.CodexPath = binPath
	st.ServerVersion = ver
	st.ProtocolMode = profile.Mode

	rpcCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if accResp, err := proc.Client.Account.Get(rpcCtx, protocol.GetAccountParams{}); err == nil {
		st.Account = summarizeAccount(accResp)
		if st.Account.SignedIn {
			st.AuthState = d.settleSignedInAuthState()
			if d.svc != nil {
				d.svc.ClearCodexAuthFailure()
			}
		}
		d.mu.Lock()
		d.catalog.loginExpired = d.catalog.loginExpired && !st.Account.SignedIn
		st.Account.LoginExpired = d.catalog.loginExpired
		d.catalog.lastAccount = st.Account
		d.mu.Unlock()
	} else {
		st.Error = err.Error()
		if isCodexAuthError(err) {
			// The app-server rejected the stored sign-in. Stop reporting the
			// cached account as valid; definitive revocations also remove the
			// unusable credentials instead of retrying them on every refresh.
			st.Account = agentproto.AccountStatus{RequiresOpenaiAuth: true}
			d.handleAuthFailure(err, isCodexCredentialRevoked(err))
		}
	}
	if models, mErr := listAllModels(rpcCtx, proc.Client); mErr == nil {
		st.Models = models
		d.setCachedModels(models)
	} else if st.Error == "" {
		st.Error = mErr.Error()
	}
	if d.svc != nil {
		if len(st.Models) > 0 || st.Account.SignedIn || st.Account.AuthMode != "" || st.Account.RequiresOpenaiAuth {
			d.svc.RecordCodexStatusCache(st.CodexPath, st.ServerVersion, st.Account, st.Models)
		}
		d.svc.MaybeBroadcastCodexStatus(st)
	}
	return st
}
