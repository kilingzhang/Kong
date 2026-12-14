//go:build !ios && !android

package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentproto"
)

const (
	hooksRPCTimeout        = 12 * time.Second
	maxTrackedHookProjectN = 12
)

// ListHooks queries Codex app-server hooks/list for the provided working directories (or
// tracked project roots when empty) and converts metadata to Kong's transport contract.
func (d *Driver) ListHooks(ctx context.Context, cwds []string, threadID string) (agentproto.HooksListResult, error) {
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		return agentproto.HooksListResult{}, err
	}
	return d.listHooksWithClient(ctx, sdkHooksClient{client: proc.Client}, cwds, threadID)
}

func (d *Driver) listHooksWithClient(ctx context.Context, client hooksProtocolClient, cwds []string, threadID string) (agentproto.HooksListResult, error) {
	rpcCtx, cancel := context.WithTimeout(ctx, hooksRPCTimeout)
	defer cancel()

	params := protocol.HooksListParams{
		Cwds: d.resolveHookQueryCwds(cwds),
	}
	if tid := strings.TrimSpace(threadID); tid != "" {
		params.ThreadID = &tid
	}
	resp, err := client.HooksList(rpcCtx, params)
	if err != nil {
		return agentproto.HooksListResult{}, err
	}
	return convertProtocolHooksList(resp), nil
}

// ListHooksWithProcess exposes client RPC cleanly using *protocol.Client.
type hooksProtocolClient interface {
	HooksList(ctx context.Context, params protocol.HooksListParams) (protocol.HooksListResponse, error)
	ConfigBatchWrite(ctx context.Context, params protocol.ConfigBatchWriteParams) (protocol.ConfigWriteResponse, error)
}

type sdkHooksClient struct {
	client *protocol.Client
}

func (s sdkHooksClient) HooksList(ctx context.Context, params protocol.HooksListParams) (protocol.HooksListResponse, error) {
	return s.client.Hooks.List(ctx, params)
}

func (s sdkHooksClient) ConfigBatchWrite(ctx context.Context, params protocol.ConfigBatchWriteParams) (protocol.ConfigWriteResponse, error) {
	return s.client.Config.BatchWrite(ctx, params)
}

// TrustHooks approves untrusted or modified hooks by persisting their current hashes into
// Codex config hooks.state via config/batchWrite with reloadUserConfig=true, then refreshes hooks/list.
func (d *Driver) TrustHooks(ctx context.Context, cwds []string, threadID string, targets []agentproto.HookTrustTarget, all bool) (agentproto.HooksListResult, error) {
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		return agentproto.HooksListResult{}, err
	}
	return d.trustHooksWithClient(ctx, sdkHooksClient{client: proc.Client}, cwds, threadID, targets, all)
}

func (d *Driver) trustHooksWithClient(ctx context.Context, client hooksProtocolClient, cwds []string, threadID string, targets []agentproto.HookTrustTarget, all bool) (agentproto.HooksListResult, error) {
	resolvedCwds := d.resolveHookQueryCwds(cwds)
	listParams := protocol.HooksListParams{Cwds: resolvedCwds}
	if tid := strings.TrimSpace(threadID); tid != "" {
		listParams.ThreadID = &tid
	}
	rpcCtx, cancel := context.WithTimeout(ctx, hooksRPCTimeout)
	defer cancel()

	current, err := client.HooksList(rpcCtx, listParams)
	if err != nil {
		return agentproto.HooksListResult{}, err
	}

	targetByKey := make(map[string]agentproto.HookTrustTarget, len(targets))
	for _, tgt := range targets {
		k := strings.TrimSpace(tgt.Key)
		if k != "" {
			targetByKey[k] = tgt
		}
	}

	seenKey := make(map[string]bool)
	var edits []protocol.ConfigEdit
	for _, entry := range current.Data {
		for _, h := range entry.Hooks {
			k := strings.TrimSpace(h.Key)
			if k == "" || seenKey[k] {
				continue
			}
			if h.IsManaged || h.TrustStatus == protocol.HookTrustStatusManaged {
				continue
			}
			curHash := strings.TrimSpace(h.CurrentHash)
			if curHash == "" {
				continue
			}
			if !all {
				tgt, wanted := targetByKey[k]
				if !wanted {
					continue
				}
				if exp := strings.TrimSpace(tgt.CurrentHash); exp != "" && exp != curHash {
					return agentproto.HooksListResult{}, fmt.Errorf("hook %q contents changed; refresh and try again", k)
				}
			} else if len(targetByKey) == 0 {
				if h.TrustStatus != protocol.HookTrustStatusUntrusted && h.TrustStatus != protocol.HookTrustStatusModified {
					continue
				}
			} else {
				if _, wanted := targetByKey[k]; !wanted {
					continue
				}
			}
			seenKey[k] = true
			keyPrefix := "hooks.state." + formatTOMLBasicStringKey(k)
			if hookHash, contentHash, ok := strings.Cut(curHash, "/"); ok && hookHash != "" && contentHash != "" {
				edits = append(edits,
					newConfigUpsertEdit(keyPrefix+".trusted_hash", hookHash),
					newConfigUpsertEdit(keyPrefix+".trusted_content_hash", contentHash),
				)
			} else {
				edits = append(edits, newConfigUpsertEdit(keyPrefix+".trusted_hash", curHash))
			}
		}
	}

	if len(edits) > 0 {
		reload := true
		writeCtx, writeCancel := context.WithTimeout(ctx, hooksRPCTimeout)
		_, err := client.ConfigBatchWrite(writeCtx, protocol.ConfigBatchWriteParams{
			Edits:            edits,
			ReloadUserConfig: &reload,
		})
		writeCancel()
		if err != nil {
			return agentproto.HooksListResult{}, err
		}
	}

	return d.listHooksWithClient(ctx, client, cwds, threadID)
}

// SetHookEnabled enables or disables one configurable hook via Codex config/batchWrite
// and refreshes the hook list.
func (d *Driver) SetHookEnabled(ctx context.Context, cwds []string, threadID string, key string, enabled bool) (agentproto.HooksListResult, error) {
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		return agentproto.HooksListResult{}, err
	}
	return d.setHookEnabledWithClient(ctx, sdkHooksClient{client: proc.Client}, cwds, threadID, key, enabled)
}

func (d *Driver) setHookEnabledWithClient(ctx context.Context, client hooksProtocolClient, cwds []string, threadID string, key string, enabled bool) (agentproto.HooksListResult, error) {
	k := strings.TrimSpace(key)
	if k == "" {
		return agentproto.HooksListResult{}, fmt.Errorf("hook key is required")
	}
	reload := true
	writeCtx, writeCancel := context.WithTimeout(ctx, hooksRPCTimeout)
	_, err := client.ConfigBatchWrite(writeCtx, protocol.ConfigBatchWriteParams{
		Edits: []protocol.ConfigEdit{
			newConfigUpsertEdit("hooks.state."+formatTOMLBasicStringKey(k)+".enabled", enabled),
		},
		ReloadUserConfig: &reload,
	})
	writeCancel()
	if err != nil {
		return agentproto.HooksListResult{}, err
	}
	return d.listHooksWithClient(ctx, client, cwds, threadID)
}

func (d *Driver) resolveHookQueryCwds(cwds []string) []string {
	seen := make(map[string]bool, len(cwds))
	out := make([]string, 0, len(cwds))
	for _, raw := range cwds {
		clean := strings.TrimSpace(raw)
		if clean == "" {
			continue
		}
		clean = filepath.Clean(clean)
		if seen[clean] {
			continue
		}
		seen[clean] = true
		out = append(out, clean)
	}
	if len(out) > 0 || d == nil || d.svc == nil {
		return out
	}
	for _, proj := range d.svc.StoreSnapshot().Projects {
		root := strings.TrimSpace(proj.RootPath)
		if root == "" {
			continue
		}
		clean := filepath.Clean(root)
		if seen[clean] {
			continue
		}
		if info, err := os.Stat(clean); err != nil || !info.IsDir() {
			continue
		}
		seen[clean] = true
		out = append(out, clean)
		if len(out) >= maxTrackedHookProjectN {
			break
		}
	}
	return out
}

func newConfigUpsertEdit(keyPath string, val any) protocol.ConfigEdit {
	raw, _ := json.Marshal(val)
	return protocol.ConfigEdit{
		KeyPath:       keyPath,
		MergeStrategy: protocol.MergeStrategyUpsert,
		Value:         raw,
	}
}

func formatTOMLBasicStringKey(key string) string {
	var b strings.Builder
	b.Grow(len(key) + 4)
	b.WriteByte('"')
	for _, r := range key {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\b':
			b.WriteString(`\b`)
		case '\t':
			b.WriteString(`\t`)
		case '\n':
			b.WriteString(`\n`)
		case '\f':
			b.WriteString(`\f`)
		case '\r':
			b.WriteString(`\r`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func convertProtocolHooksList(resp protocol.HooksListResponse) agentproto.HooksListResult {
	out := agentproto.HooksListResult{
		Driver: agentproto.EngineCodex,
		Data:   make([]agentproto.HooksListEntry, 0, len(resp.Data)),
	}
	for _, entry := range resp.Data {
		hooks := make([]agentproto.HookInfo, 0, len(entry.Hooks))
		for _, h := range entry.Hooks {
			hooks = append(hooks, agentproto.HookInfo{
				Key:           h.Key,
				EventName:     string(h.EventName),
				HandlerType:   string(h.HandlerType),
				Command:       derefStr(h.Command),
				Matcher:       derefStr(h.Matcher),
				StatusMessage: derefStr(h.StatusMessage),
				Source:        string(h.Source),
				SourcePath:    h.SourcePath,
				PluginID:      derefStr(h.PluginID),
				Server:        derefStr(h.Server),
				Tool:          derefStr(h.Tool),
				Enabled:       h.Enabled,
				IsManaged:     h.IsManaged,
				CurrentHash:   h.CurrentHash,
				TrustStatus:   agentproto.HookTrustStatus(h.TrustStatus),
				TimeoutSec:    h.TimeoutSec,
				Async:         h.Async != nil && *h.Async,
			})
		}
		errs := make([]agentproto.HooksErrorInfo, 0, len(entry.Errors))
		for _, e := range entry.Errors {
			errs = append(errs, agentproto.HooksErrorInfo{
				Path:    e.Path,
				Message: e.Message,
			})
		}
		out.Data = append(out.Data, agentproto.HooksListEntry{
			Cwd:      entry.Cwd,
			Hooks:    hooks,
			Warnings: append([]string(nil), entry.Warnings...),
			Errors:   errs,
		})
	}
	return out
}
