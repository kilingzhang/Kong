//go:build !ios && !android

package agentsvc

import (
	"context"
	"kong/internal/agentproto"
	"reflect"
	"strings"
	"time"

	"kong/internal/kongproto"
	"kong/internal/usagesvc/limits"
)

const (
	agentSessionMins = int64(5 * 60)
	agentWeekMins    = int64(7 * 24 * 60)
	agentMonthMins   = int64(30 * 24 * 60)
)

// StateDir returns the persistent state directory configured for this service.
func (s *Service) StateDir() string {
	return s.stateDir
}

// recordTurnSpeed stores inference speed for a session turn when available.
func (s *Service) recordTurnSpeed(sessionID, turnID string, speed kongproto.Speed) {
	if sessionID == "" || turnID == "" || speed == "" {
		return
	}
	s.tokens.turnSpeedMu.Lock()
	if s.tokens.turnSpeedByKey == nil {
		s.tokens.turnSpeedByKey = make(map[turnKey]kongproto.Speed)
	}
	if len(s.tokens.turnSpeedByKey) > 2048 {
		clear(s.tokens.turnSpeedByKey)
	}
	s.tokens.turnSpeedByKey[turnKey{sessionID: sessionID, turnID: turnID}] = speed
	s.tokens.turnSpeedMu.Unlock()
}

// ResolveTurnSpeed returns the recorded inference speed for a session turn when available.
func (s *Service) ResolveTurnSpeed(sessionID, turnID, _ string) kongproto.Speed {
	if sessionID == "" || turnID == "" {
		return ""
	}
	s.tokens.turnSpeedMu.Lock()
	sp := s.tokens.turnSpeedByKey[turnKey{sessionID: sessionID, turnID: turnID}]
	s.tokens.turnSpeedMu.Unlock()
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

func kindForDurationMins(mins int64) kongproto.LimitWindowKind {
	if mins >= agentMonthMins {
		return kongproto.LimitWindowMonthly
	}
	if mins >= agentWeekMins {
		return kongproto.LimitWindowWeekly
	}
	if mins >= 24*60 {
		return kongproto.LimitWindowDaily
	}
	return kongproto.LimitWindowSession
}

func labelForWindowKind(kind kongproto.LimitWindowKind) string {
	switch kind {
	case kongproto.LimitWindowDaily:
		return "Daily"
	case kongproto.LimitWindowWeekly:
		return "Weekly"
	case kongproto.LimitWindowMonthly:
		return "Monthly"
	default:
		return "Session"
	}
}

// monthlySpendLabel names the monthly window for consumers that show no localized title.
func monthlySpendLabel(unit kongproto.SpendUnit) string {
	if unit == kongproto.SpendUnitUsd {
		return "Monthly spend limit"
	}
	return "Monthly credit limit"
}

func limitsDataToWindows(data CodexRateLimitsData) []kongproto.LimitWindow {
	if !data.HasSnapshot {
		return nil
	}
	isMonthly := data.PlanType == "free" || data.PlanType == "go"
	primaryFallback := agentSessionMins
	if isMonthly {
		primaryFallback = agentMonthMins
	}

	var windows []kongproto.LimitWindow
	addWindow := func(id string, w *CodexRateLimitWindowData, fallbackMins int64) {
		if w == nil {
			return
		}
		mins := fallbackMins
		if w.WindowDurationMins > 0 {
			mins = w.WindowDurationMins
		}
		kind := kindForDurationMins(mins)
		windows = append(windows, kongproto.LimitWindow{
			ID:                 id,
			Kind:               kind,
			Label:              labelForWindowKind(kind),
			UsedPercent:        kongproto.ClampPercent(w.UsedPercent),
			WindowDurationMins: mins,
			ResetsAt:           isoFromEpochSecondsPtr(w.ResetsAt),
		})
	}
	addWindow("primary", data.Primary, primaryFallback)
	addWindow("secondary", data.Secondary, agentWeekMins)

	if limit := data.IndividualLimit; limit != nil {
		checkedAt := ""
		if at := data.IndividualCheckedAt; !at.IsZero() && !at.Equal(data.CheckedAt) {
			checkedAt = at.UTC().Format(time.RFC3339)
		}
		windows = append(windows, kongproto.LimitWindow{
			CheckedAt:   checkedAt,
			ID:          "individual",
			Kind:        kongproto.LimitWindowMonthly,
			Label:       monthlySpendLabel(limit.Unit),
			UsedPercent: kongproto.ClampPercent(100.0 - limit.RemainingPercent),
			ResetsAt:    isoFromEpochSeconds(limit.ResetsAt),
			Spend: &kongproto.SpendCap{
				Unit:      limit.Unit,
				Used:      limit.Used,
				Limit:     limit.Limit,
				Unlimited: limit.Unlimited,
				Reached:   data.SpendControlReached,
			},
		})
	}
	return windows
}

func limitsDataToResetCredits(rc *CodexResetCreditsData) *kongproto.ResetCredits {
	if rc == nil {
		return nil
	}
	var earliest int64
	if rc.NextExpiresAt != nil && *rc.NextExpiresAt > 0 {
		earliest = *rc.NextExpiresAt
	}
	if rc.AvailableCount <= 0 && earliest == 0 {
		return nil
	}
	return &kongproto.ResetCredits{
		AvailableCount: max(0, rc.AvailableCount),
		NextExpiresAt:  isoFromEpochSeconds(earliest),
	}
}

func isChatGPTSharingPlan(workspaceName, planType string) bool {
	if strings.TrimSpace(workspaceName) != "" {
		return true
	}
	switch planType {
	case "team", "business", "enterprise",
		"self_serve_business_usage_based", "enterprise_cbp_usage_based",
		"self_serve_business_pro_lite", "ent26", "enterprise_cbp_automation",
		"edu", "edu_plus", "edu_pro":
		return true
	}
	return false
}

func limitsDataToCredits(c *CodexRateLimitCreditsData) *kongproto.AccountCredits {
	if c == nil {
		return nil
	}
	cand := &kongproto.AccountCredits{
		HasCredits: c.HasCredits,
		Unlimited:  c.Unlimited,
		Balance:    kongproto.NormalizeCreditsBalance(strings.TrimSpace(c.Balance)),
	}
	if !kongproto.HasDisplayableCredits(cand) {
		return nil
	}
	return cand
}

func (s *Service) clearCodexRateLimits() {
	s.codex.limits.mu.Lock()
	s.codex.limits.probed = false
	s.codex.limits.data = CodexRateLimitsData{}
	s.codex.limits.authFailedAt = time.Time{}
	s.codex.limits.authError = ""
	s.codex.limits.mu.Unlock()
}

const codexAuthFailureCacheTTL = 10 * time.Minute

// ClearCodexAuthFailure drops the cached auth failure after a successful sign-in.
func (s *Service) ClearCodexAuthFailure() {
	if s == nil {
		return
	}
	s.codex.limits.mu.Lock()
	s.codex.limits.authFailedAt = time.Time{}
	s.codex.limits.authError = ""
	s.codex.limits.mu.Unlock()
}

// ReportCodexAuthFailure caches a rejected sign-in and drops the stale identity
// and quota snapshot. Non-forced reads reuse the cached result instead of
// probing credentials the server already rejected.
func (s *Service) ReportCodexAuthFailure(message string) {
	if s == nil {
		return
	}
	s.codex.limits.mu.Lock()
	s.codex.limits.probed = false
	s.codex.limits.data = CodexRateLimitsData{}
	s.codex.limits.authFailedAt = time.Now().UTC()
	s.codex.limits.authError = strings.TrimSpace(message)
	s.codex.limits.mu.Unlock()
}

func (s *Service) codexAuthFailureCached(now time.Time) (string, bool) {
	s.codex.limits.mu.Lock()
	defer s.codex.limits.mu.Unlock()
	if s.codex.limits.authFailedAt.IsZero() || now.Sub(s.codex.limits.authFailedAt) >= codexAuthFailureCacheTTL {
		return "", false
	}
	return s.codex.limits.authError, true
}

func codexAuthRequiredLimits(now time.Time, message string) kongproto.ProviderAccountLimits {
	reason := "unavailable"
	if kongproto.IsProviderAuthError(message) {
		reason = kongproto.UnavailableReasonAuthRequired
	}
	return kongproto.ProviderAccountLimits{
		Driver:            kongproto.ProviderCodex,
		AccountKey:        "codex-default",
		CheckedAt:         now.Format(time.RFC3339),
		UnavailableReason: reason,
		Message:           message,
	}
}

func (s *Service) buildProviderLimitsLocked(now time.Time) kongproto.ProviderAccountLimits {
	d := s.codex.limits.data
	checkedAt := d.CheckedAt
	if checkedAt.IsZero() {
		checkedAt = now
	}
	out := kongproto.ProviderAccountLimits{
		Driver:              kongproto.ProviderCodex,
		WorkspaceID:         d.AccountID,
		AuthMode:            d.AuthMode,
		Email:               strings.TrimSpace(d.Email),
		WorkspaceName:       strings.TrimSpace(d.WorkspaceName),
		PlanType:            d.PlanType,
		CheckedAt:           checkedAt.UTC().Format(time.RFC3339),
		Windows:             limitsDataToWindows(d),
		Credits:             limitsDataToCredits(d.Credits),
		ResetCredits:        limitsDataToResetCredits(d.ResetCredits),
		SubscriptionSharing: d.SubscriptionSharing || isChatGPTSharingPlan(d.WorkspaceName, d.PlanType),
	}
	out.Redeemable = out.ResetCredits != nil && out.ResetCredits.AvailableCount > 0

	key := out.Email
	if key == "" {
		key = d.AccountID
	}
	if key == "" {
		key = "codex-default"
	}
	out.AccountKey = key

	if d.Error != "" && len(out.Windows) == 0 && !kongproto.HasDisplayableCredits(out.Credits) {
		out.UnavailableReason = kongproto.UnavailableReasonProbeFailed
		if kongproto.IsProviderAuthError(d.Error) {
			out.UnavailableReason = kongproto.UnavailableReasonAuthRequired
		}
		out.Message = d.Error
	} else if d.AuthMode != "" && d.AuthMode != "chatgpt" && len(out.Windows) == 0 && !kongproto.HasDisplayableCredits(out.Credits) {
		out.UnavailableReason = "apiKey"
	}
	return out
}

func (s *Service) reportCodexRateLimits(data CodexRateLimitsData) {
	now := time.Now().UTC()
	if !data.CheckedAt.IsZero() {
		now = data.CheckedAt.UTC()
	}
	s.codex.limits.mu.Lock()
	prevWindows := limitsDataToWindows(s.codex.limits.data)
	prevCredits := limitsDataToCredits(s.codex.limits.data.Credits)

	next := s.codex.limits.data
	if data.DriverID != "" {
		next.DriverID = data.DriverID
	}
	if data.AuthMode != "" {
		next.AuthMode = data.AuthMode
	}
	if strings.TrimSpace(data.AccountID) != "" {
		next.AccountID = strings.TrimSpace(data.AccountID)
	}
	if strings.TrimSpace(data.Email) != "" {
		next.Email = strings.TrimSpace(data.Email)
	}
	if strings.TrimSpace(data.WorkspaceName) != "" {
		next.WorkspaceName = strings.TrimSpace(data.WorkspaceName)
	}
	if data.PlanType != "" {
		next.PlanType = data.PlanType
	}
	if data.HasSnapshot {
		next.HasSnapshot = true
		next.Primary = data.Primary
		next.Secondary = data.Secondary
		// Rolling notifications omit the monthly limit and the cap verdict.
		// Both stay as the last full read reported them.
		if limit := data.IndividualLimit; limit != nil {
			stored := *limit
			next.IndividualLimit = &stored
		}
		if data.SpendControlReached != nil {
			reached := *data.SpendControlReached
			next.SpendControlReached = &reached
		}
		if data.IndividualLimit != nil || data.SpendControlReached != nil {
			next.IndividualCheckedAt = now
		}
		if data.Credits != nil {
			next.Credits = data.Credits
		}
	}
	if data.ResetCredits != nil {
		next.ResetCredits = data.ResetCredits
	}
	next.SubscriptionSharing = data.SubscriptionSharing || isChatGPTSharingPlan(next.WorkspaceName, next.PlanType)
	next.CheckedAt = now
	next.Error = data.Error
	if data.Probed {
		s.codex.limits.probed = true
		next.Probed = true
	}
	s.codex.limits.data = next

	nextWindows := limitsDataToWindows(s.codex.limits.data)
	nextCredits := limitsDataToCredits(s.codex.limits.data.Credits)
	changed := !reflect.DeepEqual(prevWindows, nextWindows) || !reflect.DeepEqual(prevCredits, nextCredits)
	// Do not broadcast unprobed partial notifications (missing email, accountId, and resetCredits):
	// matches T3 Code, which waits for a full account/read + account/rateLimits/read probe to establish identity.
	shouldBroadcast := changed && s.codex.limits.probed
	var lim kongproto.ProviderAccountLimits
	if shouldBroadcast {
		lim = s.buildProviderLimitsLocked(s.codex.limits.data.CheckedAt)
	}
	cb := s.callbacks.onRateLimitsUpdated
	s.codex.limits.mu.Unlock()

	if shouldBroadcast && cb != nil {
		cb(lim)
	}
}

// UsageLimits returns current Codex account quota limits, probing the active Codex driver when refresh is true or uncached.
func (s *Service) UsageLimits(ctx context.Context, refresh bool) kongproto.ProviderAccountLimits {
	now := time.Now().UTC()
	s.codex.limits.mu.Lock()
	hasCached := s.codex.limits.probed && !s.codex.limits.data.CheckedAt.IsZero() && (len(limitsDataToWindows(s.codex.limits.data)) > 0 || s.codex.limits.data.AuthMode != "")
	if !refresh && hasCached {
		out := s.buildProviderLimitsLocked(now)
		s.codex.limits.mu.Unlock()
		return out
	}
	s.codex.limits.mu.Unlock()
	if !refresh {
		if message, ok := s.codexAuthFailureCached(now); ok {
			return codexAuthRequiredLimits(now, message)
		}
	}

	drv, _ := s.DriverForEngine(agentproto.EngineCodex)
	arp, ok := drv.(AccountRateLimitsProvider)
	if !ok || arp == nil {
		s.codex.limits.mu.Lock()
		if s.codex.limits.data.HasSnapshot {
			out := s.buildProviderLimitsLocked(now)
			s.codex.limits.mu.Unlock()
			return out
		}
		s.codex.limits.mu.Unlock()
		return kongproto.ProviderAccountLimits{
			Driver:            kongproto.ProviderCodex,
			AccountKey:        "codex-default",
			CheckedAt:         now.Format(time.RFC3339),
			UnavailableReason: "unavailable",
			Message:           "codex driver unavailable",
		}
	}

	data := arp.ProbeAccountRateLimits(ctx, refresh)
	if data.CheckedAt.IsZero() {
		data.CheckedAt = now
	}
	if !data.HasSnapshot && !data.Probed && data.Error != "" && data.AuthMode == "" && data.Email == "" && data.AccountID == "" {
		if kongproto.IsProviderAuthError(data.Error) {
			s.ReportCodexAuthFailure(data.Error)
			return codexAuthRequiredLimits(now, data.Error)
		}
		s.codex.limits.mu.Lock()
		if s.codex.limits.data.HasSnapshot {
			out := s.buildProviderLimitsLocked(now)
			s.codex.limits.mu.Unlock()
			return out
		}
		s.codex.limits.mu.Unlock()
		return kongproto.ProviderAccountLimits{
			Driver:            kongproto.ProviderCodex,
			AccountKey:        "codex-default",
			CheckedAt:         now.Format(time.RFC3339),
			UnavailableReason: "unavailable",
			Message:           data.Error,
		}
	}

	if data.AuthMode != "" && data.AuthMode != "chatgpt" && !data.HasSnapshot {
		s.codex.limits.mu.Lock()
		s.codex.limits.probed = true
		s.codex.limits.data = CodexRateLimitsData{
			DriverID:  data.DriverID,
			Probed:    true,
			CheckedAt: now,
			AuthMode:  data.AuthMode,
		}
		out := s.buildProviderLimitsLocked(now)
		s.codex.limits.mu.Unlock()
		return out
	}

	// Fallback to local Codex auth.json when account/read omits email or fails transiently.
	// A rejected sign-in must not resurrect its identity from the stale auth file.
	if !kongproto.IsProviderAuthError(data.Error) &&
		(strings.TrimSpace(data.Email) == "" || data.PlanType == "" || strings.TrimSpace(data.AccountID) == "") {
		fbEmail, fbAccountID, fbPlan, fbAuthMode := limits.ReadCodexAuthIdentity("")
		if fbAuthMode == "" || fbAuthMode == "chatgpt" {
			if strings.TrimSpace(data.AccountID) == "" && fbAccountID != "" {
				data.AccountID = fbAccountID
			}
			if strings.TrimSpace(data.Email) == "" && fbEmail != "" {
				data.Email = fbEmail
				if data.AuthMode == "" {
					data.AuthMode = "chatgpt"
				}
			}
			if data.PlanType == "" && fbPlan != "" {
				data.PlanType = fbPlan
				if data.AuthMode == "" {
					data.AuthMode = "chatgpt"
				}
			}
		}
	}

	s.codex.limits.mu.Lock()
	if data.Error != "" {
		if kongproto.IsProviderAuthError(data.Error) {
			s.codex.limits.mu.Unlock()
			s.ReportCodexAuthFailure(data.Error)
			return codexAuthRequiredLimits(now, data.Error)
		}
		next := s.codex.limits.data
		if data.AuthMode != "" {
			next.AuthMode = data.AuthMode
		}
		if strings.TrimSpace(data.AccountID) != "" {
			next.AccountID = strings.TrimSpace(data.AccountID)
		}
		if strings.TrimSpace(data.Email) != "" {
			next.Email = strings.TrimSpace(data.Email)
		}
		if strings.TrimSpace(data.WorkspaceName) != "" {
			next.WorkspaceName = strings.TrimSpace(data.WorkspaceName)
		}
		if data.PlanType != "" {
			next.PlanType = data.PlanType
		}
		next.Error = data.Error
		next.CheckedAt = now
		s.codex.limits.data = next
		out := s.buildProviderLimitsLocked(now)
		s.codex.limits.mu.Unlock()
		return out
	}
	s.codex.limits.probed = true
	data.Probed = true
	data.SubscriptionSharing = data.SubscriptionSharing || isChatGPTSharingPlan(data.WorkspaceName, data.PlanType)
	s.codex.limits.data = data
	out := s.buildProviderLimitsLocked(now)
	s.codex.limits.mu.Unlock()
	return out
}

// ConsumeResetCredit redeems one Codex reset credit using idempotencyKey and refreshes limits.
func (s *Service) ConsumeResetCredit(ctx context.Context, requestID string) (string, error) {
	drv, _ := s.DriverForEngine(agentproto.EngineCodex)
	arp, ok := drv.(AccountRateLimitsProvider)
	if !ok || arp == nil {
		return "", ErrUnsupportedCapability
	}
	outcome, err := arp.ConsumeResetCredit(ctx, requestID)
	if err != nil {
		return "", err
	}
	_ = s.UsageLimits(ctx, true)
	return outcome, nil
}
