package settings

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"kong/internal/agentproto"
	"kong/internal/client/agentchat"
	"kong/internal/ui/kit"
	"kong/locales"
)

func formatClaudeEnvText(env map[string]string) string {
	if len(env) == 0 {
		return ""
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+env[k])
	}
	return strings.Join(parts, " ")
}

func parseClaudeEnvText(raw string) map[string]string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	out := make(map[string]string)
	fields := strings.FieldsFunc(trimmed, func(r rune) bool {
		return r == ',' || r == ';' || r == '\n' || r == ' ' || r == '\t'
	})
	for _, f := range fields {
		k, v, ok := strings.Cut(strings.TrimSpace(f), "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			continue
		}
		out[k] = strings.TrimSpace(v)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func parseClaudeCustomModelsText(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	seen := make(map[string]bool)
	for _, part := range strings.Split(raw, ",") {
		m := strings.TrimSpace(part)
		if m == "" || seen[strings.ToLower(m)] {
			continue
		}
		seen[strings.ToLower(m)] = true
		out = append(out, m)
	}
	return out
}

func claudeAccountInstanceEqual(a, b agentproto.ClaudeAccountInstance) bool {
	return a.ID == b.ID &&
		a.Name == b.Name &&
		a.ConfigDir == b.ConfigDir &&
		a.AutoCompactWindow == b.AutoCompactWindow &&
		a.DefaultEffort == b.DefaultEffort &&
		a.LaunchArgs == b.LaunchArgs &&
		a.IdleCompactionMode == b.IdleCompactionMode &&
		slices.Equal(a.CustomModels, b.CustomModels) &&
		maps.Equal(a.Env, b.Env)
}

func claudeConfigEqual(a, b agentproto.ClaudeConfig) bool {
	if a.ActiveInstanceID != b.ActiveInstanceID ||
		a.ConfigDir != b.ConfigDir ||
		a.AutoCompactWindow != b.AutoCompactWindow ||
		a.DefaultEffort != b.DefaultEffort ||
		a.LaunchArgs != b.LaunchArgs ||
		a.IdleCompactionMode != b.IdleCompactionMode ||
		!slices.Equal(a.CustomModels, b.CustomModels) ||
		!maps.Equal(a.Env, b.Env) ||
		len(a.Instances) != len(b.Instances) {
		return false
	}
	for i := range a.Instances {
		if !claudeAccountInstanceEqual(a.Instances[i], b.Instances[i]) {
			return false
		}
	}
	return true
}

func ClaudePromptCacheTTL(st agentproto.ClaudeStatus) time.Duration {
	// Aligns with T3 Code: ~1h on first-party Claude OAuth subscriptions, ~5m on API keys / Bedrock / Vertex / gateways.
	if st.CustomEndpoint != "" || (st.APIProvider != "" && st.APIProvider != "firstParty") || st.Account.AuthMode == "apiKey" {
		return 5 * time.Minute
	}
	return time.Hour
}

func FormatClaudeCompactTokenCount(tokens int64) string {
	if tokens >= 1_000_000 {
		return fmt.Sprintf("%.1fM", float64(tokens)/1_000_000)
	}
	if tokens >= 1_000 {
		return fmt.Sprintf("%dK", tokens/1_000)
	}
	return strconv.FormatInt(tokens, 10)
}

func (s *Controller) ApplyClaudeStatus(serverID string, st agentproto.ClaudeStatus) {
	sid := kit.NormalizeServerID(serverID)
	rt := s.host.ProviderRuntime()
	if rt.ProviderStat != nil {
		rt.ProviderStat.Catalog.ApplyStatusSnapshot(sid, agentproto.BuildClaudeProviderStatusSnapshot("", st))
	}
	if sid == kit.LocalServerID {
		if rt.Claude != nil {
			*rt.Claude = st
		}
		if rt.ProviderStat != nil {
			rt.ProviderStat.ClaudeLoaded = true
		}
	} else if rt.GW != nil {
		rt.GW.Mu.Lock()
		if cur := rt.GW.Nodes[sid]; cur != nil {
			cur.Providers.ClaudeStatus = st
			cur.Providers.ClaudeLoaded = true
		}
		rt.GW.Mu.Unlock()
	}
	if st.UsageLimits != nil && s.host != nil {
		s.host.ApplyUsageRateLimitsEvent(sid, *st.UsageLimits)
	}
}

func (s *Controller) ClaudeStatusForServer(serverID string) (agentproto.ClaudeStatus, bool) {
	sid := kit.NormalizeServerID(serverID)
	rt := s.host.ProviderRuntime()
	if sid == kit.LocalServerID {
		var st agentproto.ClaudeStatus
		var loaded bool
		if rt.Claude != nil {
			st = *rt.Claude
		}
		if rt.ProviderStat != nil {
			loaded = rt.ProviderStat.ClaudeLoaded
		}
		return st, loaded
	}
	if rt.GW == nil {
		return agentproto.ClaudeStatus{}, false
	}
	rt.GW.Mu.RLock()
	defer rt.GW.Mu.RUnlock()
	if cur := rt.GW.Nodes[sid]; cur != nil {
		return cur.Providers.ClaudeStatus, cur.Providers.ClaudeLoaded
	}
	return agentproto.ClaudeStatus{}, false
}

func (s *Controller) RefreshClaudeStatusAsync() {
	s.RefreshClaudeStatusForServerAsync(kit.LocalServerID, false)
}

func (s *Controller) claudeFormForServer(sid string) *agentchat.ClaudeSettingsFormState {
	rt := s.host.ProviderRuntime()
	if sid == kit.LocalServerID {
		if rt.ProviderStat != nil {
			return &rt.ProviderStat.ClaudeSettings
		}
		return &agentchat.ClaudeSettingsFormState{}
	}
	if r := s.RemoteDeviceSettings(sid); r != nil {
		return &r.ClaudeForm
	}
	return &agentchat.ClaudeSettingsFormState{}
}

func (s *Controller) ClaudeLoadingForServer(serverID string) bool {
	sid := kit.NormalizeServerID(serverID)
	form := s.claudeFormForServer(sid)
	if form == nil {
		return false
	}
	if form.Busy {
		return true
	}
	gw := s.host.GWMgr()
	if gw == nil {
		return false
	}
	q := form.StatusQuery
	return q != nil && q.Err == nil && q.Generation == gw.ServerGenFor(sid)
}

func (s *Controller) RefreshClaudeStatusForServerAsync(serverID string, force bool) {
	gw := s.host.GWMgr()
	if gw == nil {
		return
	}
	sid := kit.NormalizeServerID(serverID)
	if !gw.HasControlBackendFor(sid) {
		return
	}

	form := s.claudeFormForServer(sid)
	gen := gw.ServerGenFor(sid)
	if q := form.StatusQuery; q.Matches(gen, false) && q.Err == nil {
		return
	}
	query := &agentchat.ClaudeStatusQuery{Generation: gen, Fallback: false}
	form.StatusQuery = query
	fastTimeout := 4 * time.Second
	liveTimeout := 25 * time.Second
	if sid != kit.LocalServerID {
		fastTimeout = 10 * time.Second
		liveTimeout = 35 * time.Second
	}
	go func() {
		var st agentproto.ClaudeStatus
		var err error
		// Two-stage SWR: fetch zero-subprocess cached snapshot immediately (~1ms)
		// so the model picker populates right away, then run live claude.refresh
		// only when forced or when the cached snapshot is not yet probed / missing models.
		var cached agentproto.ClaudeStatus
		haveCached := false
		if !force {
			fastCtx, fastCancel := context.WithTimeout(context.Background(), fastTimeout)
			var cachedSnap agentproto.ProviderStatusSnapshot
			_, cacheErr := gw.CallServerNode(fastCtx, sid, "provider.status", map[string]any{"driver": agentproto.EngineClaude}, &cachedSnap)
			fastCancel()
			if cacheErr == nil {
				cached, _ = agentproto.DecodeProviderStatusDetail[agentproto.ClaudeStatus](cachedSnap)
				haveCached = true
				snap := cached
				s.RunOnCodexBinaryMain(func() {
					if gw.ServerGenFor(sid) != gen || !gw.HasControlBackendFor(sid) {
						return
					}
					s.ApplyClaudeStatus(sid, snap)
					s.host.InvalidateAllWindows()
				})
				if !cached.Installed || (cached.Probed && len(cached.Models) > 0) {
					st = cached
					s.RunOnCodexBinaryMain(func() {
						if form.StatusQuery == query {
							form.StatusQuery = nil
							s.host.InvalidateAllWindows()
						}
					})
					return
				}
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), liveTimeout)
		defer cancel()
		var liveSnap agentproto.ProviderStatusSnapshot
		_, err = gw.CallServerNode(ctx, sid, "provider.refresh", map[string]any{"driver": agentproto.EngineClaude, "force": force}, &liveSnap)
		if err == nil {
			st, _ = agentproto.DecodeProviderStatusDetail[agentproto.ClaudeStatus](liveSnap)
		} else if haveCached {
			st, err = cached, nil
		} else {
			var fbSnap agentproto.ProviderStatusSnapshot
			if _, cacheErr := gw.CallServerNode(ctx, sid, "provider.status", map[string]any{"driver": agentproto.EngineClaude}, &fbSnap); cacheErr == nil {
				if fallbackCached, ok := agentproto.DecodeProviderStatusDetail[agentproto.ClaudeStatus](fbSnap); ok {
					st, err = fallbackCached, nil
				}
			}
		}
		s.RunOnCodexBinaryMain(func() {
			if form.StatusQuery != query {
				return
			}
			if gw.ServerGenFor(sid) != gen || !gw.HasControlBackendFor(sid) {
				form.StatusQuery = nil
				return
			}
			if err != nil {
				query.Err = err
			} else {
				form.StatusQuery = nil
				s.ApplyClaudeStatus(sid, st)
			}
			s.host.InvalidateAllWindows()
		})
	}()
}

func (s *Controller) RunClaudeRPCForServer(serverID, method string, payload any, timeout time.Duration) {
	gw := s.host.GWMgr()
	sid := kit.NormalizeServerID(serverID)
	form := s.claudeFormForServer(sid)
	form.Busy = true
	form.FeedbackErr = ""
	form.FeedbackMsg = ""
	s.host.InvalidateAllWindows()
	if gw == nil || !gw.HasControlBackendFor(sid) {
		form.Busy = false
		s.host.InvalidateAllWindows()
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		var (
			st  agentproto.ClaudeStatus
			err error
		)
		if method == "provider.external_sessions.sync" {
			var syncResp struct {
				Imported int                       `json:"imported"`
				Index    *agentproto.IndexSnapshot `json:"index,omitempty"`
			}
			_, err = gw.CallServerNode(ctx, sid, method, payload, &syncResp)
			if err == nil {
				s.RunOnCodexBinaryMain(func() {
					gw.RecordMutationAgentIndex(sid, syncResp.Index)
				})
			}
			var snap agentproto.ProviderStatusSnapshot
			if _, sErr := gw.CallServerNode(ctx, sid, "provider.status", map[string]any{"driver": agentproto.EngineClaude}, &snap); sErr == nil {
				st, _ = agentproto.DecodeProviderStatusDetail[agentproto.ClaudeStatus](snap)
			}
		} else {
			var snap agentproto.ProviderStatusSnapshot
			_, err = gw.CallServerNode(ctx, sid, method, payload, &snap)
			if err == nil {
				st, _ = agentproto.DecodeProviderStatusDetail[agentproto.ClaudeStatus](snap)
			}
		}
		apply := func() {
			form.Busy = false
			if err != nil {
				form.FeedbackErr = err.Error()
				s.host.QueueToast("error", err.Error(), "")
			} else {
				s.ApplyClaudeStatus(sid, st)
				if method == "provider.configure" {
					form.FeedbackMsg = s.host.Msg().ClaudeAccountSaveAction()
					s.host.QueueToast("success", s.host.Msg().ClaudeAccountSaveAction(), "")
				}
			}
			s.host.InvalidateAllWindows()
		}
		s.RunOnCodexBinaryMain(apply)
	}()
}

func (s *Controller) ClaudeModelsForServer(serverID string) []agentproto.ModelOption {
	sid := kit.NormalizeServerID(serverID)
	if st, ok := s.ClaudeStatusForServer(sid); ok && st.Installed {
		if st.AuthStatus == agentproto.ClaudeAuthStatusUnauthenticated {
			return nil
		}
		if len(st.Models) > 0 {
			return st.Models
		}
		if sid == kit.LocalServerID {
			return agentproto.BuiltInClaudeModels()
		}
		return nil
	}
	if sid == kit.LocalServerID {
		if gw := s.host.GWMgr(); gw != nil {
			binSt := gw.CurrentExternalCLIBinaryState(agentproto.EngineClaude)
			if binSt.Installed {
				return agentproto.BuiltInClaudeModels()
			}
		}
	}
	return nil
}

func (s *Controller) ClaudeSlashCommandsForServer(serverID string) []string {
	if st, ok := s.ClaudeStatusForServer(serverID); ok && st.Installed && len(st.SlashCommands) > 0 {
		return st.SlashCommands
	}
	return []string{"compact"}
}

// ClaudeSendBlockReason mirrors T3 Code's Claude send readiness check:
// blocks sending with a clear reason when Claude CLI is missing, signed out,
// or references a saved model unavailable in the probed catalog.
func (s *Controller) ClaudeSendBlockReason(tx locales.Messages, serverID, engine, modelID string) string {
	if agentproto.NormalizeEngine(engine) != agentproto.EngineClaude {
		return ""
	}
	sid := kit.NormalizeServerID(serverID)
	st, loaded := s.ClaudeStatusForServer(sid)
	if !loaded {
		if sid == kit.LocalServerID {
			gw := s.host.GWMgr()
			rt := s.host.ProviderRuntime()
			if gw != nil && rt.ExtBin != nil {
				binSt := gw.CurrentExternalCLIBinaryState(agentproto.EngineClaude)
				if !binSt.Installed && rt.ExtBin.ExtBinaryLoaded[agentproto.EngineClaude] {
					return tx.ClaudeStatusMissingBinary()
				}
			}
		}
		return ""
	}
	if !st.Installed {
		return tx.ClaudeStatusMissingBinary()
	}
	switch st.AuthState.Phase {
	case agentproto.ClaudeAuthPhaseStarting:
		return tx.ClaudeStatusStartingAuth()
	case agentproto.ClaudeAuthPhaseWaiting:
		return tx.ClaudeStatusWaitingAuth()
	}
	if st.AuthStatus == agentproto.ClaudeAuthStatusUnauthenticated {
		return tx.ClaudeStatusAuthRequired()
	}
	trimmedModel := strings.TrimSpace(modelID)
	if trimmedModel != "" && st.Probed && len(st.Models) > 0 {
		if _, found := agentproto.FindModelOption(st.Models, trimmedModel); !found {
			return tx.ClaudeSendBlockModelUnavailable()
		}
	}
	return ""
}
