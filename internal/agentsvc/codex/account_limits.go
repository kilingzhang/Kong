//go:build !ios && !android

// Active spec: docs/specs/scheduling-and-sessions.md
package codex

import (
	"context"
	"encoding/json"
	"kong/internal/agentproto"
	"strings"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
)

func rateLimitsRetryDelay() time.Duration {
	return 200 * time.Millisecond
}

func isTransientRateLimitsError(err error) bool {
	if err == nil || err == context.Canceled {
		return false
	}
	lower := strings.ToLower(err.Error())
	for _, nonRetryable := range []string{
		"authentication required", "unauthorized", "forbidden", "invalid_token", "method not found", "401", "403",
	} {
		if strings.Contains(lower, nonRetryable) {
			return false
		}
	}
	for _, transient := range []string{
		"error sending request", "connection reset", "connection refused", "broken pipe",
		"unexpected eof", "eof", "tls handshake", "timed out", "timeout",
		"temporarily unavailable", "http 502", "http 503", "http 504",
		"status 502", "status 503", "status 504",
	} {
		if strings.Contains(lower, transient) {
			return true
		}
	}
	return false
}

// ProbeAccountRateLimits reads account & rate limits from codex app-server into vendor-free CodexRateLimitsData.
func (d *Driver) ProbeAccountRateLimits(ctx context.Context, refresh bool) agentsvc.CodexRateLimitsData {
	_ = refresh
	now := time.Now().UTC()
	out := agentsvc.CodexRateLimitsData{
		DriverID:  agentproto.DriverCodex,
		CheckedAt: now,
	}
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		out.Error = err.Error()
		return out
	}

	rpcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	var acctSummary agentproto.AccountStatus
	var chatgptAcct *protocol.ChatgptAccount
	if acctResp, aErr := proc.Client.Account.Get(rpcCtx, protocol.GetAccountParams{}); aErr == nil {
		acctSummary = summarizeAccount(acctResp)
		out.AuthMode = acctSummary.AuthMode
		if acctResp.Account != nil && acctResp.Account.Value != nil {
			if cg, ok := acctResp.Account.Value.(*protocol.ChatgptAccount); ok && cg != nil {
				cp := *cg
				chatgptAcct = &cp
				out.AuthMode = "chatgpt"
				out.Email = derefStr(cp.Email)
				out.WorkspaceName = derefStr(cp.WorkspaceName)
				out.PlanType = string(cp.PlanType)
			}
		}
	}

	if acctSummary.AuthMode != "" && acctSummary.AuthMode != "chatgpt" {
		out.Probed = true
		return out
	}

	resp, rErr := proc.Client.Account.GetRateLimits(rpcCtx)
	if rErr != nil && isTransientRateLimitsError(rErr) && rpcCtx.Err() == nil {
		delay := rateLimitsRetryDelay()
		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-timer.C:
			case <-rpcCtx.Done():
				timer.Stop()
			}
		}
		if rpcCtx.Err() == nil {
			if retryResp, retryErr := proc.Client.Account.GetRateLimits(rpcCtx); retryErr == nil {
				resp, rErr = retryResp, nil
			} else {
				rErr = retryErr
			}
		}
	}
	if rErr != nil {
		out.Error = rErr.Error()
		return out
	}

	chosen := resp.RateLimits
	if agentSnap, ok := resp.RateLimitsByLimitId["codex"]; ok && agentSnap != nil {
		if merged, ok := mergeAgentRateLimitSnapshots(&chosen, *agentSnap); ok && merged != nil {
			chosen = *merged
		} else {
			chosen = *agentSnap
		}
	}
	applyRateLimitSnapshot(&out, &chosen)
	if resp.AccountID != nil && strings.TrimSpace(*resp.AccountID) != "" {
		out.AccountID = strings.TrimSpace(*resp.AccountID)
	}
	if chatgptAcct != nil {
		out.AuthMode = "chatgpt"
	}
	if credits := parseCodexResetCredits(resp.RateLimitResetCredits); credits != nil {
		out.ResetCredits = credits
	}
	out.Probed = true
	return out
}

// ConsumeResetCredit redeems one Codex reset credit using idempotencyKey.
func (d *Driver) ConsumeResetCredit(ctx context.Context, requestID string) (string, error) {
	proc, _, _, err := d.ensureProcess(ctx)
	if err != nil {
		return "", err
	}
	rpcCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	paramsBytes, _ := json.Marshal(map[string]string{"idempotencyKey": requestID})
	req := protocol.Request{
		JSONRPC: "2.0",
		Method:  "account/rateLimitResetCredit/consume",
		Params:  paramsBytes,
	}
	resp, err := proc.Client.Send(rpcCtx, req)
	if err != nil {
		return "", err
	}
	var out struct {
		Outcome string `json:"outcome"`
	}
	if err := json.Unmarshal(resp.Result, &out); err != nil {
		return "", err
	}
	return out.Outcome, nil
}

func (d *Driver) onAccountRateLimitsUpdated(n protocol.AccountRateLimitsUpdatedNotification) {
	if d.svc == nil {
		return
	}
	var data agentsvc.CodexRateLimitsData
	data.DriverID = agentproto.DriverCodex
	data.CheckedAt = time.Now().UTC()
	applyRateLimitSnapshot(&data, &n.RateLimits)
	if n.RateLimits.LimitId != nil && *n.RateLimits.LimitId != "" && *n.RateLimits.LimitId != "codex" && n.RateLimits.Credits == nil {
		return
	}
	d.svc.ReportCodexRateLimits(data)
}

func mergeAgentRateLimitSnapshots(prev *protocol.RateLimitSnapshot, upd protocol.RateLimitSnapshot) (*protocol.RateLimitSnapshot, bool) {
	if upd.LimitId != nil && *upd.LimitId != "" && *upd.LimitId != "codex" {
		if prev != nil && upd.Credits != nil {
			cp := *prev
			cp.Credits = upd.Credits
			return &cp, true
		}
		return prev, false
	}
	if prev == nil {
		cp := upd
		return &cp, true
	}
	cp := *prev
	if upd.LimitId != nil {
		cp.LimitId = upd.LimitId
	}
	if upd.PlanType != nil {
		cp.PlanType = upd.PlanType
	}
	if upd.RateLimitReachedType != nil {
		cp.RateLimitReachedType = upd.RateLimitReachedType
	}
	if upd.Primary != nil {
		cp.Primary = upd.Primary
	}
	if upd.Secondary != nil {
		cp.Secondary = upd.Secondary
	}
	if upd.IndividualLimit != nil {
		cp.IndividualLimit = upd.IndividualLimit
	}
	if upd.Credits != nil {
		cp.Credits = upd.Credits
	}
	if upd.SpendControlReached != nil {
		cp.SpendControlReached = upd.SpendControlReached
	}
	return &cp, true
}

func applyRateLimitSnapshot(out *agentsvc.CodexRateLimitsData, snap *protocol.RateLimitSnapshot) {
	if out == nil || snap == nil {
		return
	}
	out.HasSnapshot = true
	if snap.PlanType != nil && out.PlanType == "" {
		out.PlanType = string(*snap.PlanType)
	}
	if snap.Primary != nil {
		out.Primary = &agentsvc.CodexRateLimitWindowData{
			UsedPercent: float64(snap.Primary.UsedPercent),
			ResetsAt:    snap.Primary.ResetsAt,
		}
		if snap.Primary.WindowDurationMins != nil {
			out.Primary.WindowDurationMins = *snap.Primary.WindowDurationMins
		}
	}
	if snap.Secondary != nil {
		out.Secondary = &agentsvc.CodexRateLimitWindowData{
			UsedPercent: float64(snap.Secondary.UsedPercent),
			ResetsAt:    snap.Secondary.ResetsAt,
		}
		if snap.Secondary.WindowDurationMins != nil {
			out.Secondary.WindowDurationMins = *snap.Secondary.WindowDurationMins
		}
	}
	if snap.IndividualLimit != nil {
		rem := float64(snap.IndividualLimit.RemainingPercent)
		res := snap.IndividualLimit.ResetsAt
		out.IndividualRemainingPercent = &rem
		out.IndividualResetsAt = &res
	}
	if snap.Credits != nil {
		out.Credits = &agentsvc.CodexRateLimitCreditsData{
			HasCredits: snap.Credits.HasCredits,
			Unlimited:  snap.Credits.Unlimited,
			Balance:    derefStr(snap.Credits.Balance),
		}
	}
}

func parseCodexResetCredits(raw json.RawMessage) *agentsvc.CodexResetCreditsData {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var parsed struct {
		AvailableCount int `json:"availableCount"`
		Credits        []struct {
			Status    string `json:"status"`
			ExpiresAt *int64 `json:"expiresAt"`
		} `json:"credits"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil
	}
	var earliest int64
	for _, c := range parsed.Credits {
		if c.Status == "available" && c.ExpiresAt != nil && *c.ExpiresAt > 0 {
			if earliest == 0 || *c.ExpiresAt < earliest {
				earliest = *c.ExpiresAt
			}
		}
	}
	if parsed.AvailableCount <= 0 && earliest == 0 {
		return nil
	}
	var nextPtr *int64
	if earliest > 0 {
		nextPtr = &earliest
	}
	return &agentsvc.CodexResetCreditsData{
		AvailableCount: max(0, parsed.AvailableCount),
		NextExpiresAt:  nextPtr,
	}
}
