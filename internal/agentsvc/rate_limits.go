//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/protocol"
	"kong/internal/usagesvc"
)

const (
	agentSessionMins = int64(5 * 60)
	agentWeekMins    = int64(7 * 24 * 60)
	agentMonthMins   = int64(30 * 24 * 60)
)

var rateLimitsRetryDelay = 200 * time.Millisecond

func isTransientRateLimitsError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	lower := strings.ToLower(err.Error())
	for _, nonRetryable := range []string{
		"authentication required",
		"unauthorized",
		"forbidden",
		"invalid_token",
		"method not found",
		"401",
		"403",
	} {
		if strings.Contains(lower, nonRetryable) {
			return false
		}
	}
	for _, transient := range []string{
		"error sending request",
		"connection reset",
		"connection refused",
		"broken pipe",
		"unexpected eof",
		"eof",
		"tls handshake",
		"timed out",
		"timeout",
		"temporarily unavailable",
		"http 502",
		"http 503",
		"http 504",
		"status 502",
		"status 503",
		"status 504",
	} {
		if strings.Contains(lower, transient) {
			return true
		}
	}
	return false
}

// StateDir returns the persistent state directory configured for this service.
func (s *Service) StateDir() string {
	return s.stateDir
}

func (s *Service) recordTurnSpeed(sessionID, turnID string, speed usagesvc.Speed) {
	if sessionID == "" || turnID == "" || speed == "" {
		return
	}
	s.turnSpeedMu.Lock()
	if s.turnSpeedByKey == nil {
		s.turnSpeedByKey = make(map[turnKey]usagesvc.Speed)
	}
	if len(s.turnSpeedByKey) > 2048 {
		clear(s.turnSpeedByKey)
	}
	s.turnSpeedByKey[turnKey{sessionID: sessionID, turnID: turnID}] = speed
	s.turnSpeedMu.Unlock()
}

// ResolveTurnSpeed returns the recorded inference speed for a session turn when available.
func (s *Service) ResolveTurnSpeed(sessionID, turnID, _ string) usagesvc.Speed {
	if sessionID == "" || turnID == "" {
		return ""
	}
	s.turnSpeedMu.Lock()
	sp := s.turnSpeedByKey[turnKey{sessionID: sessionID, turnID: turnID}]
	s.turnSpeedMu.Unlock()
	if sp != "" {
		return sp
	}
	return ""
}

func isoFromEpochSecondsPtr(sec *int64) string {
	if sec == nil || *sec <= 0 {
		return ""
	}
	return time.Unix(*sec, 0).UTC().Format(time.RFC3339)
}

func isoFromEpochSeconds(sec int64) string {
	if sec <= 0 {
		return ""
	}
	return time.Unix(sec, 0).UTC().Format(time.RFC3339)
}

func kindForDurationMins(mins int64) usagesvc.LimitWindowKind {
	if mins >= agentMonthMins {
		return usagesvc.LimitWindowMonthly
	}
	if mins >= agentWeekMins {
		return usagesvc.LimitWindowWeekly
	}
	return usagesvc.LimitWindowSession
}

func labelForWindowKind(kind usagesvc.LimitWindowKind) string {
	switch kind {
	case usagesvc.LimitWindowWeekly:
		return "Weekly"
	case usagesvc.LimitWindowMonthly:
		return "Monthly"
	default:
		return "Session"
	}
}

func agentSnapshotToWindows(snap *protocol.RateLimitSnapshot) []usagesvc.LimitWindow {
	if snap == nil {
		return nil
	}
	if snap.LimitId != nil && *snap.LimitId != "" && *snap.LimitId != "codex" {
		return nil
	}
	isMonthly := snap.PlanType != nil && (*snap.PlanType == protocol.PlanTypeFree || *snap.PlanType == protocol.PlanTypeGo)
	primaryFallback := agentSessionMins
	if isMonthly {
		primaryFallback = agentMonthMins
	}

	var windows []usagesvc.LimitWindow
	addWindow := func(id string, w *protocol.RateLimitWindow, fallbackMins int64) {
		if w == nil {
			return
		}
		mins := fallbackMins
		if w.WindowDurationMins != nil && *w.WindowDurationMins > 0 {
			mins = *w.WindowDurationMins
		}
		kind := kindForDurationMins(mins)
		windows = append(windows, usagesvc.LimitWindow{
			ID:                 id,
			Kind:               kind,
			Label:              labelForWindowKind(kind),
			UsedPercent:        usagesvc.ClampPercent(float64(w.UsedPercent)),
			WindowDurationMins: mins,
			ResetsAt:           isoFromEpochSecondsPtr(w.ResetsAt),
		})
	}
	addWindow("primary", snap.Primary, primaryFallback)
	addWindow("secondary", snap.Secondary, agentWeekMins)

	if snap.IndividualLimit != nil {
		windows = append(windows, usagesvc.LimitWindow{
			ID:          "individual",
			Kind:        usagesvc.LimitWindowMonthly,
			Label:       "Monthly credit limit",
			UsedPercent: usagesvc.ClampPercent(100.0 - float64(snap.IndividualLimit.RemainingPercent)),
			ResetsAt:    isoFromEpochSeconds(snap.IndividualLimit.ResetsAt),
		})
	}
	return windows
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

func parseCodexResetCredits(raw json.RawMessage) *usagesvc.ResetCredits {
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
	return &usagesvc.ResetCredits{
		AvailableCount: max(0, parsed.AvailableCount),
		NextExpiresAt:  isoFromEpochSeconds(earliest),
	}
}

func isChatGPTSharingPlan(acc *protocol.ChatgptAccount, snap *protocol.RateLimitSnapshot) bool {
	if acc != nil && acc.WorkspaceName != nil && strings.TrimSpace(*acc.WorkspaceName) != "" {
		return true
	}
	var pt protocol.PlanType
	if snap != nil && snap.PlanType != nil {
		pt = *snap.PlanType
	} else if acc != nil {
		pt = acc.PlanType
	}
	switch pt {
	case protocol.PlanTypeTeam, protocol.PlanTypeBusiness, protocol.PlanTypeEnterprise,
		protocol.PlanTypeSelfServeBusinessUsageBased, protocol.PlanTypeEnterpriseCBPUsageBased,
		protocol.PlanTypeSelfServeBusinessProLite, protocol.PlanTypeEnt26, protocol.PlanTypeEnterpriseCBPAutomation,
		protocol.PlanTypeEdu, protocol.PlanTypeEduPlus, protocol.PlanTypeEduPro:
		return true
	}
	return false
}

func codexSnapshotToCredits(snap *protocol.RateLimitSnapshot) *usagesvc.AccountCredits {
	if snap == nil || snap.Credits == nil {
		return nil
	}
	var bal string
	if snap.Credits.Balance != nil {
		bal = strings.TrimSpace(*snap.Credits.Balance)
	}
	cand := &usagesvc.AccountCredits{
		HasCredits: snap.Credits.HasCredits,
		Unlimited:  snap.Credits.Unlimited,
		Balance:    usagesvc.NormalizeCreditsBalance(bal),
	}
	if !usagesvc.HasDisplayableCredits(cand) {
		return nil
	}
	return cand
}

func (s *Service) buildProviderLimitsLocked(now time.Time) usagesvc.ProviderAccountLimits {
	checkedAt := s.rateLimitsChecked
	if checkedAt.IsZero() {
		checkedAt = now
	}
	out := usagesvc.ProviderAccountLimits{
		Driver:      usagesvc.ProviderCodex,
		WorkspaceID: s.rateLimitsAccountID,
		AuthMode:    s.rateLimitsAuthMode,
		CheckedAt:   checkedAt.UTC().Format(time.RFC3339),
	}
	if s.rateLimitsAccount != nil {
		if s.rateLimitsAccount.Email != nil {
			out.Email = strings.TrimSpace(*s.rateLimitsAccount.Email)
		}
		if s.rateLimitsAccount.WorkspaceName != nil {
			out.WorkspaceName = strings.TrimSpace(*s.rateLimitsAccount.WorkspaceName)
		}
		if s.rateLimitsAccount.PlanType != "" {
			out.PlanType = string(s.rateLimitsAccount.PlanType)
		}
	}
	if s.rateLimitsSnapshot != nil {
		if s.rateLimitsSnapshot.PlanType != nil && *s.rateLimitsSnapshot.PlanType != "" {
			out.PlanType = string(*s.rateLimitsSnapshot.PlanType)
		}
		out.Windows = agentSnapshotToWindows(s.rateLimitsSnapshot)
		out.Credits = codexSnapshotToCredits(s.rateLimitsSnapshot)
	}
	out.ResetCredits = s.rateLimitsCredits
	out.Redeemable = out.ResetCredits != nil && out.ResetCredits.AvailableCount > 0
	out.SubscriptionSharing = isChatGPTSharingPlan(s.rateLimitsAccount, s.rateLimitsSnapshot)

	key := out.Email
	if key == "" {
		key = s.rateLimitsAccountID
	}
	if key == "" {
		key = "codex-default"
	}
	out.AccountKey = key

	if s.rateLimitsErr != "" && len(out.Windows) == 0 && !usagesvc.HasDisplayableCredits(out.Credits) {
		out.UnavailableReason = "probeFailed"
		out.Message = s.rateLimitsErr
	} else if s.rateLimitsAuthMode != "" && s.rateLimitsAuthMode != "chatgpt" && len(out.Windows) == 0 && !usagesvc.HasDisplayableCredits(out.Credits) {
		out.UnavailableReason = "apiKey"
	}
	return out
}

func (s *Service) handleAccountRateLimitsUpdated(n protocol.AccountRateLimitsUpdatedNotification) {
	s.rateLimitsMu.Lock()
	prevWindows := agentSnapshotToWindows(s.rateLimitsSnapshot)
	prevCredits := codexSnapshotToCredits(s.rateLimitsSnapshot)
	nextSnap, accepted := mergeAgentRateLimitSnapshots(s.rateLimitsSnapshot, n.RateLimits)
	if !accepted {
		s.rateLimitsMu.Unlock()
		return
	}
	s.rateLimitsSnapshot = nextSnap
	s.rateLimitsChecked = time.Now().UTC()
	s.rateLimitsErr = ""
	nextWindows := agentSnapshotToWindows(s.rateLimitsSnapshot)
	nextCredits := codexSnapshotToCredits(s.rateLimitsSnapshot)
	changed := !reflect.DeepEqual(prevWindows, nextWindows) || !reflect.DeepEqual(prevCredits, nextCredits)
	// Do not broadcast unprobed partial notifications (missing email, accountId, and resetCredits):
	// matches T3 Code, which waits for a full account/read + account/rateLimits/read probe to establish identity.
	shouldBroadcast := changed && s.rateLimitsProbed
	var lim usagesvc.ProviderAccountLimits
	if shouldBroadcast {
		lim = s.buildProviderLimitsLocked(s.rateLimitsChecked)
	}
	cb := s.onRateLimitsUpdated
	s.rateLimitsMu.Unlock()

	if shouldBroadcast && cb != nil {
		cb(lim)
	}
}

// UsageLimits returns current Codex account quota limits, probing Codex app-server when refresh is true or uncached.
func (s *Service) UsageLimits(ctx context.Context, refresh bool) usagesvc.ProviderAccountLimits {
	now := time.Now().UTC()
	s.rateLimitsMu.Lock()
	hasCached := s.rateLimitsProbed && !s.rateLimitsChecked.IsZero() && (len(s.rateLimitsSnapshotWindows()) > 0 || s.rateLimitsAuthMode != "")
	if !refresh && hasCached {
		out := s.buildProviderLimitsLocked(now)
		s.rateLimitsMu.Unlock()
		return out
	}
	s.rateLimitsMu.Unlock()

	proc, _, err := s.ensureProcess(ctx)
	if err != nil {
		s.rateLimitsMu.Lock()
		if s.rateLimitsSnapshot != nil {
			out := s.buildProviderLimitsLocked(now)
			s.rateLimitsMu.Unlock()
			return out
		}
		s.rateLimitsMu.Unlock()
		return usagesvc.ProviderAccountLimits{
			Driver:            usagesvc.ProviderCodex,
			AccountKey:        "codex-default",
			CheckedAt:         now.Format(time.RFC3339),
			UnavailableReason: "unavailable",
			Message:           err.Error(),
		}
	}

	rpcCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	var acctSummary AccountStatus
	var chatgptAcct *protocol.ChatgptAccount
	if acctResp, aErr := proc.Client.Account.Get(rpcCtx, protocol.GetAccountParams{}); aErr == nil {
		acctSummary = summarizeAccount(acctResp)
		if acctResp.Account != nil && acctResp.Account.Value != nil {
			if cg, ok := acctResp.Account.Value.(*protocol.ChatgptAccount); ok {
				cp := *cg
				chatgptAcct = &cp
			}
		}
	}

	if acctSummary.AuthMode != "" && acctSummary.AuthMode != "chatgpt" {
		s.rateLimitsMu.Lock()
		s.rateLimitsProbed = true
		s.rateLimitsAuthMode = acctSummary.AuthMode
		s.rateLimitsAccount = nil
		s.rateLimitsAccountID = ""
		s.rateLimitsSnapshot = nil
		s.rateLimitsCredits = nil
		s.rateLimitsChecked = now
		s.rateLimitsErr = ""
		out := s.buildProviderLimitsLocked(now)
		s.rateLimitsMu.Unlock()
		return out
	}

	// Fallback to local Codex auth.json when account/read omits email or fails transiently.
	var fallbackAccountID string
	if chatgptAcct == nil || chatgptAcct.Email == nil || strings.TrimSpace(*chatgptAcct.Email) == "" {
		fbEmail, fbAccountID, fbPlan, fbAuthMode := usagesvc.ReadCodexAuthIdentity("")
		if fbAuthMode == "" || fbAuthMode == "chatgpt" {
			fallbackAccountID = fbAccountID
			if fbEmail != "" || fbPlan != "" {
				if chatgptAcct == nil {
					chatgptAcct = &protocol.ChatgptAccount{Type: "chatgpt"}
				}
				if (chatgptAcct.Email == nil || strings.TrimSpace(*chatgptAcct.Email) == "") && fbEmail != "" {
					e := fbEmail
					chatgptAcct.Email = &e
				}
				if chatgptAcct.PlanType == "" && fbPlan != "" {
					chatgptAcct.PlanType = protocol.PlanType(fbPlan)
				}
			}
		}
	}

	resp, rErr := proc.Client.Account.GetRateLimits(rpcCtx)
	if rErr != nil && isTransientRateLimitsError(rErr) && rpcCtx.Err() == nil {
		if rateLimitsRetryDelay > 0 {
			timer := time.NewTimer(rateLimitsRetryDelay)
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
	s.rateLimitsMu.Lock()
	if chatgptAcct != nil {
		s.rateLimitsAccount = chatgptAcct
		s.rateLimitsAuthMode = "chatgpt"
	} else if acctSummary.AuthMode != "" {
		s.rateLimitsAuthMode = acctSummary.AuthMode
	}
	if rErr != nil {
		if fallbackAccountID != "" && s.rateLimitsAccountID == "" {
			s.rateLimitsAccountID = fallbackAccountID
		}
		s.rateLimitsErr = rErr.Error()
		s.rateLimitsChecked = now
		out := s.buildProviderLimitsLocked(now)
		s.rateLimitsMu.Unlock()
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
	s.rateLimitsSnapshot = &chosen
	if resp.AccountID != nil && strings.TrimSpace(*resp.AccountID) != "" {
		s.rateLimitsAccountID = strings.TrimSpace(*resp.AccountID)
	} else if fallbackAccountID != "" {
		s.rateLimitsAccountID = fallbackAccountID
	}
	s.rateLimitsCredits = parseCodexResetCredits(resp.RateLimitResetCredits)
	s.rateLimitsProbed = true
	s.rateLimitsChecked = now
	s.rateLimitsErr = ""
	out := s.buildProviderLimitsLocked(now)
	s.rateLimitsMu.Unlock()
	return out
}

func (s *Service) rateLimitsSnapshotWindows() []usagesvc.LimitWindow {
	return agentSnapshotToWindows(s.rateLimitsSnapshot)
}

// ConsumeResetCredit redeems one Codex reset credit using idempotencyKey and refreshes limits.
func (s *Service) ConsumeResetCredit(ctx context.Context, requestID string) (string, error) {
	proc, _, err := s.ensureProcess(ctx)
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
	_ = s.UsageLimits(ctx, true)
	return out.Outcome, nil
}
