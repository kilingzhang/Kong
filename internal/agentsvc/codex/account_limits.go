//go:build !ios && !android

package codex

import (
	"context"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"strings"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver"
	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"

	"kong/internal/agentsvc"
	"kong/internal/kongproto"
)

func rateLimitsRetryDelay() time.Duration {
	return 200 * time.Millisecond
}

// codexAuthErrorMarkers match account failures that mean the stored sign-in is
// unusable. They must not match transient transport or upstream failures.
var codexAuthErrorMarkers = []string{
	"authentication required", "unauthorized", "invalid_token", "token_revoked",
	"invalidated oauth token", "invalid oauth token", "not logged in",
	"login required", "token has expired", "token expired",
	"refresh token expired", "invalid refresh token",
	"401 unauthorized", "status 401", "403 forbidden", "status 403",
}

// codexCredentialRevokedMarkers match definitive credential revocations. Only
// these allow Kong to clear the stored Codex credentials automatically.
var codexCredentialRevokedMarkers = []string{
	"token_revoked", "invalid_token", "invalidated oauth token",
	"invalid oauth token", "refresh token expired", "invalid refresh token",
}

func errorContainsAny(err error, markers []string) bool {
	if err == nil {
		return false
	}
	lower := strings.ToLower(err.Error())
	for _, marker := range markers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func isCodexAuthError(err error) bool {
	return errorContainsAny(err, codexAuthErrorMarkers)
}

func isCodexCredentialRevoked(err error) bool {
	return errorContainsAny(err, codexCredentialRevokedMarkers)
}

func isTransientRateLimitsError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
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

	var chatgptAcct *protocol.ChatgptAccount
	if acctResp, aErr := proc.Client.Account.Get(rpcCtx, protocol.GetAccountParams{}); aErr != nil {
		if isCodexAuthError(aErr) {
			// The stored sign-in is already unusable. Calling rateLimits with the
			// same credentials only produces another upstream 401.
			out.Error = aErr.Error()
			d.handleAuthFailure(aErr, isCodexCredentialRevoked(aErr))
			return out
		}
	} else {
		acctSummary := summarizeAccount(acctResp)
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

		if acctSummary.AuthMode != "" && acctSummary.AuthMode != "chatgpt" {
			out.Probed = true
			// A provider that publishes its own usage answers without a ChatGPT
			// sign-in. Any other provider rejects the read, and the sign-in mode
			// then stands alone.
			if resp, err := d.readAccountRateLimits(rpcCtx, proc); err == nil && rateLimitsReadHasSpend(resp) {
				applyRateLimitsRead(&out, resp)
			}
			return out
		}
		if !acctSummary.SignedIn {
			// A provider that publishes its own usage needs no ChatGPT sign-in.
			if resp, err := d.readAccountRateLimits(rpcCtx, proc); err == nil && rateLimitsReadHasSpend(resp) {
				applyRateLimitsRead(&out, resp)
				out.Probed = true
				return out
			}
			// No ChatGPT account is signed in and the provider publishes no
			// usage, so the quota endpoint cannot answer. Report the known state
			// instead of the upstream error.
			out.Error = "codex authentication required: no ChatGPT account signed in"
			return out
		}
	}

	resp, rErr := d.readAccountRateLimits(rpcCtx, proc)
	if rErr != nil {
		out.Error = rErr.Error()
		if isCodexCredentialRevoked(rErr) {
			d.handleAuthFailure(rErr, true)
		}
		return out
	}
	applyRateLimitsRead(&out, resp)
	if chatgptAcct != nil {
		out.AuthMode = "chatgpt"
	}
	out.Probed = true
	return out
}

// readAccountRateLimits reads account/rateLimits/read and retries once after a
// transient transport failure.
func (d *Driver) readAccountRateLimits(ctx context.Context, proc *appserver.Process) (protocol.GetAccountRateLimitsResponse, error) {
	resp, err := proc.Client.Account.GetRateLimits(ctx)
	if err != nil && isTransientRateLimitsError(err) && ctx.Err() == nil {
		delay := rateLimitsRetryDelay()
		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
			}
		}
		if ctx.Err() == nil {
			if retryResp, retryErr := proc.Client.Account.GetRateLimits(ctx); retryErr == nil {
				return retryResp, nil
			} else {
				err = retryErr
			}
		}
	}
	return resp, err
}

// rateLimitsReadHasSpend reports whether a usage read carries the monthly spend
// limit, which is the only part a provider publishes without a ChatGPT account.
func rateLimitsReadHasSpend(resp protocol.GetAccountRateLimitsResponse) bool {
	if resp.RateLimits.IndividualLimit != nil {
		return true
	}
	for _, snapshot := range resp.RateLimitsByLimitId {
		if snapshot != nil && snapshot.IndividualLimit != nil {
			return true
		}
	}
	return false
}

// applyRateLimitsRead stores one usage read. The "codex" bucket is preferred
// over the default snapshot, as it carries the plan-wide limits.
func applyRateLimitsRead(out *agentsvc.CodexRateLimitsData, resp protocol.GetAccountRateLimitsResponse) {
	chosen := resp.RateLimits
	if agentSnap, ok := resp.RateLimitsByLimitId["codex"]; ok && agentSnap != nil {
		if merged, ok := mergeAgentRateLimitSnapshots(&chosen, *agentSnap); ok && merged != nil {
			chosen = *merged
		} else {
			chosen = *agentSnap
		}
	}
	applyRateLimitSnapshot(out, &chosen)
	if resp.AccountID != nil && strings.TrimSpace(*resp.AccountID) != "" {
		out.AccountID = strings.TrimSpace(*resp.AccountID)
	}
	if credits := parseCodexResetCredits(resp.RateLimitResetCredits); credits != nil {
		out.ResetCredits = credits
	}
}

// handleAuthFailure marks the cached Codex account signed out and drops cached
// quota and identity. Definitive credential revocations also clear the stored
// auth file so the next probe reports a signed-out account instead of a 401.
func (d *Driver) handleAuthFailure(err error, clearCredentials bool) {
	if err == nil {
		return
	}
	if clearCredentials {
		d.mu.Lock()
		d.catalog.loginExpired = true
		d.mu.Unlock()
	}
	d.markCodexSignedOut()
	if d.svc != nil {
		d.svc.ReportCodexAuthFailure(err.Error())
	}
	if !clearCredentials {
		return
	}

	d.mu.Lock()
	if !d.credentialCleanupAt.IsZero() && time.Since(d.credentialCleanupAt) < 30*time.Second {
		d.mu.Unlock()
		return
	}
	d.credentialCleanupAt = time.Now()
	phase := d.authState.Phase
	proc := d.procState.proc
	closed := d.closed
	d.mu.Unlock()

	if closed || proc == nil || proc.Client == nil {
		return
	}
	// Never clear credentials while a sign-in flow is in progress; the user may
	// be replacing the revoked token right now.
	if phase == agentproto.CodexAuthPhaseStarting || phase == agentproto.CodexAuthPhaseWaiting {
		return
	}
	go func() {
		d.mu.Lock()
		phase := d.authState.Phase
		closed := d.closed
		d.mu.Unlock()
		if closed || phase == agentproto.CodexAuthPhaseStarting || phase == agentproto.CodexAuthPhaseWaiting {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_, _ = proc.Client.Account.Logout(ctx)
	}()
}

// markCodexSignedOut replaces the cached signed-in account with an explicit
// signed-out status and broadcasts it so every surface stops showing a session.
func (d *Driver) markCodexSignedOut() {
	d.mu.Lock()
	alreadySignedOut := !d.catalog.lastAccount.SignedIn && d.catalog.lastAccount.RequiresOpenaiAuth
	d.catalog.lastAccount = agentproto.AccountStatus{RequiresOpenaiAuth: true}
	d.mu.Unlock()
	if alreadySignedOut {
		return
	}
	if d.svc != nil {
		d.svc.RecordCodexSignedOut()
	}
	d.broadcastCachedCodexStatus()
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
	if snap.SpendControlReached != nil {
		reached := *snap.SpendControlReached
		out.SpendControlReached = &reached
	}
	if snap.IndividualLimit != nil {
		limit := snap.IndividualLimit
		out.IndividualLimit = &agentsvc.CodexRateLimitSpendData{
			Unit:             kongproto.SpendUnit(limit.Unit),
			Limit:            limit.Limit,
			Used:             limit.Used,
			RemainingPercent: float64(limit.RemainingPercent),
			ResetsAt:         limit.ResetsAt,
			Unlimited:        kongproto.IsUnlimitedSpendLimit(limit.Limit),
		}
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
