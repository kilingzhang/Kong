package agentchat

import (
	"kong/internal/agentproto"
	"strings"
	"time"
)

// HooksTargetState tracks async list/mutation state for one server+cwd hooks view.
type HooksTargetState struct {
	ServerGen uint64
	Loading   bool
	Mutating  bool
	Loaded    bool
	Err       string
	Result    agentproto.HooksListResult
	UpdatedAt time.Time
}

// UniqueHooks flattens HooksListResult entries and deduplicates hooks by Key
// while preserving first-seen display order across cwds.
func UniqueHooks(res agentproto.HooksListResult) []agentproto.HookInfo {
	seen := make(map[string]bool)
	var out []agentproto.HookInfo
	for _, entry := range res.Data {
		for _, h := range entry.Hooks {
			k := strings.TrimSpace(h.Key)
			if k != "" {
				if seen[k] {
					continue
				}
				seen[k] = true
			}
			out = append(out, h)
		}
	}
	return out
}

// UniqueHookWarningsAndErrors collects deduplicated warnings and load errors across entries.
func UniqueHookWarningsAndErrors(res agentproto.HooksListResult) (warnings []string, errs []string) {
	seenW := make(map[string]bool)
	seenE := make(map[string]bool)
	for _, entry := range res.Data {
		for _, w := range entry.Warnings {
			w = strings.TrimSpace(w)
			if w != "" && !seenW[w] {
				seenW[w] = true
				warnings = append(warnings, w)
			}
		}
		for _, e := range entry.Errors {
			msg := strings.TrimSpace(e.Message)
			if p := strings.TrimSpace(e.Path); p != "" && msg != "" {
				msg = p + ": " + msg
			} else if msg == "" {
				msg = p
			}
			if msg != "" && !seenE[msg] {
				seenE[msg] = true
				errs = append(errs, msg)
			}
		}
	}
	return warnings, errs
}

// HookNeedsTrust reports whether h can be approved/trusted right now.
func HookNeedsTrust(h agentproto.HookInfo) bool {
	if h.IsManaged {
		return false
	}
	return h.TrustStatus == agentproto.HookTrustUntrusted || h.TrustStatus == agentproto.HookTrustModified
}

// PendingTrustTargets returns all configurable untrusted or modified hooks ready for bulk approval.
func PendingTrustTargets(res agentproto.HooksListResult) []agentproto.HookTrustTarget {
	hooks := UniqueHooks(res)
	targets := make([]agentproto.HookTrustTarget, 0, len(hooks))
	for _, h := range hooks {
		if HookNeedsTrust(h) && strings.TrimSpace(h.CurrentHash) != "" {
			targets = append(targets, agentproto.HookTrustTarget{
				Key:         h.Key,
				CurrentHash: h.CurrentHash,
			})
		}
	}
	return targets
}
