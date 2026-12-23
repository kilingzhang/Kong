package agentproto

import (
	"fmt"
	"kong/internal/kongproto"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	// MinScheduledTaskIntervalMs is the minimum allowed interval for recurring interval tasks (60s).
	MinScheduledTaskIntervalMs int64 = 60_000
	// MaxWebhookDeliveryAgeMinutes matches the maximum offline delivery hold window (24h).
	MaxWebhookDeliveryAgeMinutes = 24 * 60
	// MaxWebhookFilters caps the number of filter rules per webhook task.
	MaxWebhookFilters = 16
	// DefaultWebhookCoalesceWindowSeconds is the default coalescing window duration (120s).
	DefaultWebhookCoalesceWindowSeconds = 120
	// MinWebhookCoalesceWindowSeconds is the minimum coalescing window duration (10s).
	MinWebhookCoalesceWindowSeconds = 10
	// MaxWebhookCoalesceWindowSeconds is the maximum coalescing window duration (3600s).
	MaxWebhookCoalesceWindowSeconds = 3600
	// MissedFixedTimeGrace is the grace window after which a missed fixed_time run is skipped instead of backfilled.
	MissedFixedTimeGrace = 10 * time.Minute
	// DefaultWebhookPrompt is pre-filled when switching a blank editor form to webhook mode.
	DefaultWebhookPrompt = "Handle the following webhook event:\n\n{{request}}"
	// HeldScheduledOccurrenceError is recorded when a bound session has a held queued occurrence for this task.
	HeldScheduledOccurrenceError = "A previous occurrence is held in the thread queue. Resume or remove it to run this task again."
)

// Schedule types.
const (
	ScheduleTypeFixedTime = "fixed_time"
	ScheduleTypeOnce      = "once"
	ScheduleTypeInterval  = "interval"
	ScheduleTypeWebhook   = "webhook"
)

// Thread modes for scheduled tasks.
const (
	ScheduledThreadModeNewThread    = "new_thread"
	ScheduledThreadModeContinue     = "continue"
	ScheduledThreadModeFreshSession = "fresh_session"
)

// Workspace strategies for new-thread / first-run scheduled tasks.
const (
	ScheduledWorkspaceWorktree         = "worktree"
	ScheduledWorkspaceRoot             = "root"
	ScheduledWorkspaceExistingWorktree = "existing_worktree"
)

// Last run statuses for scheduled tasks.
const (
	ScheduledRunStatusNever     = "never"
	ScheduledRunStatusRunning   = "running"
	ScheduledRunStatusSucceeded = "succeeded"
	ScheduledRunStatusFailed    = "failed"
)

// Webhook delivery outcomes.
const (
	WebhookOutcomeAccepted          = "accepted"
	WebhookOutcomeDispatchFailed    = "dispatch_failed"
	WebhookOutcomeDuplicate         = "duplicate"
	WebhookOutcomeCoalesced         = "coalesced"
	WebhookOutcomeRejectedSignature = "rejected_signature"
	WebhookOutcomeDisabled          = "disabled"
	WebhookOutcomeRateLimited       = "rate_limited"
	WebhookOutcomeExpired           = "expired"
	WebhookOutcomeFiltered          = "filtered"
)

// Webhook filter operators.
const (
	WebhookFilterOpEquals     = "equals"
	WebhookFilterOpNotEquals  = "notEquals"
	WebhookFilterOpStartsWith = "startsWith"
	WebhookFilterOpIn         = "in"
	WebhookFilterOpExists     = "exists"
)

// ScheduledTaskWorkspaceStrategy defines which checkout directory a new scheduled session uses.
type ScheduledTaskWorkspaceStrategy struct {
	Type            string `json:"type"`                        // "worktree" | "root" | "existing_worktree"
	BaseRef         string `json:"base_ref,omitempty"`          // for "worktree"
	StartFromOrigin bool   `json:"start_from_origin,omitempty"` // for "worktree"
	WorktreePath    string `json:"worktree_path,omitempty"`     // for "existing_worktree"
}

// ScheduledTaskWebhookSignature describes HMAC-SHA256 verification settings (read model, without secret).
type ScheduledTaskWebhookSignature struct {
	Header   string `json:"header"`
	Encoding string `json:"encoding"` // "hex" | "base64"
	Prefix   string `json:"prefix"`
}

// ScheduledTaskWebhookSignatureInput extends signature settings with an optional write-only secret.
type ScheduledTaskWebhookSignatureInput struct {
	Header   string `json:"header"`
	Encoding string `json:"encoding"` // "hex" | "base64"
	Prefix   string `json:"prefix"`
	Secret   string `json:"secret,omitempty"` // empty keeps existing secret on update
}

// ScheduledTaskWebhookDedupe configures replay deduplication and coalescing windows.
type ScheduledTaskWebhookDedupe struct {
	ReplayKey             string `json:"replay_key,omitempty"`
	CoalesceKey           string `json:"coalesce_key,omitempty"`
	CoalesceWindowSeconds int    `json:"coalesce_window_seconds,omitempty"`
}

// ScheduledTaskWebhookFilter represents one path condition against an incoming webhook request.
type ScheduledTaskWebhookFilter struct {
	Path   string   `json:"path"`
	Op     string   `json:"op"`               // "equals" | "notEquals" | "startsWith" | "in" | "exists"
	Value  string   `json:"value,omitempty"`  // for equals / notEquals / startsWith
	Values []string `json:"values,omitempty"` // for in
}

// ScheduledTaskSchedule is the read/persisted schedule definition.
type ScheduledTaskSchedule struct {
	Type                  string                         `json:"type"` // "interval" | "fixed_time" | "once" | "webhook"
	EveryMs               int64                          `json:"every_ms,omitempty"`
	TimeOfDay             string                         `json:"time_of_day,omitempty"` // "HH:MM"
	Weekdays              []int                          `json:"weekdays,omitempty"`    // 0=Sun..6=Sat; empty=daily
	RunAt                 string                         `json:"run_at,omitempty"`      // RFC3339
	Signature             *ScheduledTaskWebhookSignature `json:"signature,omitempty"`
	MaxDeliveryAgeMinutes *int                           `json:"max_delivery_age_minutes,omitempty"`
	Dedupe                *ScheduledTaskWebhookDedupe    `json:"dedupe,omitempty"`
	Filters               []ScheduledTaskWebhookFilter   `json:"filters,omitempty"`
}

// ScheduledTaskUpsertSchedule carries schedule input for create/update (including write-only webhook secret).
type ScheduledTaskUpsertSchedule struct {
	Type                  string                              `json:"type"`
	EveryMs               int64                               `json:"every_ms,omitempty"`
	TimeOfDay             string                              `json:"time_of_day,omitempty"`
	Weekdays              []int                               `json:"weekdays,omitempty"`
	RunAt                 string                              `json:"run_at,omitempty"`
	Signature             *ScheduledTaskWebhookSignatureInput `json:"signature,omitempty"`
	ClearSignature        bool                                `json:"clear_signature,omitempty"`
	MaxDeliveryAgeMinutes *int                                `json:"max_delivery_age_minutes,omitempty"`
	Dedupe                *ScheduledTaskWebhookDedupe         `json:"dedupe,omitempty"`
	Filters               []ScheduledTaskWebhookFilter        `json:"filters,omitempty"`
	HasFilters            bool                                `json:"has_filters,omitempty"`
}

// ScheduledTaskWebhookEndpoint exposes the webhook path/URL and whether a signing secret is set.
type ScheduledTaskWebhookEndpoint struct {
	Path      string `json:"path"`
	URL       string `json:"url,omitempty"`
	HasSecret bool   `json:"has_secret"`
}

// ScheduledTask is the read model synced to desktop, mobile, and CLI clients.
type ScheduledTask struct {
	DeviceRequirements *kongproto.DeviceRequirements  `json:"device_requirements,omitempty"`
	UserSelection      *ExecutionProfile              `json:"user_selection,omitempty"`
	ID                 string                         `json:"id"`
	Title              string                         `json:"title"`
	Prompt             string                         `json:"prompt"`
	Enabled            bool                           `json:"enabled"`
	Schedule           ScheduledTaskSchedule          `json:"schedule"`
	ProjectID          string                         `json:"project_id"`
	ProjectHost        string                         `json:"project_host,omitempty"` // the computer that holds the project, empty for the task's own
	SessionID          string                         `json:"session_id,omitempty"`
	SessionHost        string                         `json:"session_host,omitempty"` // the computer that holds the session, empty for the task's own
	ThreadMode         string                         `json:"thread_mode"`            // "new_thread" | "continue" | "fresh_session"
	WorkspaceStrategy  ScheduledTaskWorkspaceStrategy `json:"workspace_strategy"`
	Engine             string                         `json:"engine,omitempty"`
	Model              string                         `json:"model,omitempty"`
	ReasoningEffort    string                         `json:"reasoning_effort,omitempty"`
	ServiceTier        string                         `json:"service_tier,omitempty"`
	RuntimeMode        string                         `json:"runtime_mode"`
	CreatedBy          string                         `json:"created_by,omitempty"`      // "user" | "agent"
	CreationSource     string                         `json:"creation_source,omitempty"` // "desktop" | "mobile" | "mcp" | "cli"
	CreatedAt          string                         `json:"created_at"`
	UpdatedAt          string                         `json:"updated_at"`
	NextRunAt          string                         `json:"next_run_at,omitempty"`
	LastRunAt          string                         `json:"last_run_at,omitempty"`
	LastRunSessionID   string                         `json:"last_run_session_id,omitempty"`
	LastRunSessionHost string                         `json:"last_run_session_host,omitempty"` // the computer that holds it, empty for the task's own
	LastRunStatus      string                         `json:"last_run_status"`                 // "never" | "running" | "succeeded" | "failed" | "paused"
	LastRunError       string                         `json:"last_run_error,omitempty"`
	RunCount           int                            `json:"run_count"`
	Webhook            *ScheduledTaskWebhookEndpoint  `json:"webhook,omitempty"`
}

// ScheduledTaskListResult is returned by list and broadcast on changes.
type ScheduledTaskListResult struct {
	Tasks    []ScheduledTask `json:"tasks"`
	TimeZone string          `json:"time_zone,omitempty"`
}

// ScheduledTaskUpsertInput creates or updates a scheduled task.
type ScheduledTaskUpsertInput struct {
	DeviceRequirements *kongproto.DeviceRequirements  `json:"device_requirements,omitempty"`
	UseDefaultDevice   bool                           `json:"use_default_device,omitempty"`
	UserSelection      *ExecutionProfile              `json:"user_selection,omitempty"`
	ID                 string                         `json:"id,omitempty"`
	RequireExisting    bool                           `json:"require_existing,omitempty"`
	CommandID          string                         `json:"command_id,omitempty"`
	Title              string                         `json:"title"`
	Prompt             string                         `json:"prompt"`
	Enabled            bool                           `json:"enabled"`
	Schedule           ScheduledTaskUpsertSchedule    `json:"schedule"`
	ProjectID          string                         `json:"project_id"`
	ProjectHost        string                         `json:"project_host,omitempty"` // the computer that holds the project, empty when this one does or knows
	SessionID          string                         `json:"session_id,omitempty"`
	UnbindSession      bool                           `json:"unbind_session,omitempty"`
	ThreadMode         string                         `json:"thread_mode,omitempty"`
	WorkspaceStrategy  ScheduledTaskWorkspaceStrategy `json:"workspace_strategy"`
	Engine             string                         `json:"engine,omitempty"`
	Model              string                         `json:"model,omitempty"`
	ReasoningEffort    string                         `json:"reasoning_effort,omitempty"`
	ServiceTier        string                         `json:"service_tier,omitempty"`
	RuntimeMode        string                         `json:"runtime_mode,omitempty"`
	CreatedBy          string                         `json:"created_by,omitempty"`
	CreationSource     string                         `json:"creation_source,omitempty"`
}

// ScheduledTaskSetEnabledInput toggles a task's enabled state.
type ScheduledTaskSetEnabledInput struct {
	ID      string `json:"id"`
	Enabled bool   `json:"enabled"`
}

// ScheduledTaskDeleteInput deletes one task.
type ScheduledTaskDeleteInput struct {
	ID string `json:"id"`
}

// ScheduledTaskRunNowInput triggers a timed task immediately.
type ScheduledTaskRunNowInput struct {
	ID string `json:"id"`
}

// ScheduledTaskRunNowResult returns the updated task and dispatched session ID (if started).
type ScheduledTaskRunNowResult struct {
	Task      ScheduledTask `json:"task"`
	SessionID string        `json:"session_id,omitempty"`
}

// ScheduledTaskRotateWebhookTokenInput rotates a webhook task's bearer URL token.
type ScheduledTaskRotateWebhookTokenInput struct {
	ID string `json:"id"`
}

// ScheduledTaskWebhookDeliverySummary summarizes a recorded webhook request for the delivery list.
type ScheduledTaskWebhookDeliverySummary struct {
	ID                string   `json:"id"`
	TaskID            string   `json:"task_id"`
	ReceivedAt        string   `json:"received_at"`
	Method            string   `json:"method"`
	ContentType       string   `json:"content_type,omitempty"`
	BodyBytes         int      `json:"body_bytes"`
	Outcome           string   `json:"outcome"`
	SignatureVerified bool     `json:"signature_verified"`
	PendingWindow     bool     `json:"pending_window,omitempty"`
	MissingFields     []string `json:"missing_fields,omitempty"`
	Error             string   `json:"error,omitempty"`
}

// ScheduledTaskWebhookDelivery contains the full redacted request and rendered prompt.
type ScheduledTaskWebhookDelivery struct {
	ScheduledTaskWebhookDeliverySummary
	Query          string            `json:"query,omitempty"`
	Headers        map[string]string `json:"headers,omitempty"`
	Body           string            `json:"body,omitempty"`
	BodyTruncated  bool              `json:"body_truncated,omitempty"`
	RenderedPrompt string            `json:"rendered_prompt,omitempty"`
}

// ScheduledTaskListWebhookDeliveriesInput requests recent deliveries for a task.
type ScheduledTaskListWebhookDeliveriesInput struct {
	ID string `json:"id"`
}

// ScheduledTaskListWebhookDeliveriesResult wraps delivery summaries.
type ScheduledTaskListWebhookDeliveriesResult struct {
	Deliveries []ScheduledTaskWebhookDeliverySummary `json:"deliveries"`
}

// ScheduledTaskGetWebhookDeliveryInput requests one full delivery record.
type ScheduledTaskGetWebhookDeliveryInput struct {
	ID         string `json:"id"`
	DeliveryID string `json:"delivery_id"`
}

// ScheduledTaskGetWebhookDeliveryResult wraps one full delivery record.
type ScheduledTaskGetWebhookDeliveryResult struct {
	Delivery ScheduledTaskWebhookDelivery `json:"delivery"`
}

// ScheduledTaskDeleteWebhookDeliveriesInput deletes specific or all delivery records for a task.
type ScheduledTaskDeleteWebhookDeliveriesInput struct {
	ID          string   `json:"id"`
	DeliveryID  string   `json:"delivery_id,omitempty"`
	DeliveryIDs []string `json:"delivery_ids,omitempty"`
	All         bool     `json:"all,omitempty"`
}

// ScheduledTaskDeleteWebhookDeliveriesResult reports how many delivery records were deleted.
type ScheduledTaskDeleteWebhookDeliveriesResult struct {
	DeletedCount int `json:"deleted_count"`
	Remaining    int `json:"remaining"`
}

// Clone returns a deep copy of ScheduledTask.
func (t ScheduledTask) Clone() ScheduledTask {
	cp := t
	cp.DeviceRequirements = CloneDeviceRequirements(t.DeviceRequirements)
	if t.UserSelection != nil {
		profile := t.UserSelection.Clone()
		cp.UserSelection = &profile
	}
	cp.Schedule = t.Schedule.Clone()
	if t.Webhook != nil {
		w := *t.Webhook
		cp.Webhook = &w
	}
	return cp
}

// Clone returns a deep copy of ScheduledTaskSchedule.
func (s ScheduledTaskSchedule) Clone() ScheduledTaskSchedule {
	cp := s
	cp.Weekdays = slices.Clone(s.Weekdays)
	if s.Signature != nil {
		sig := *s.Signature
		cp.Signature = &sig
	}
	if s.MaxDeliveryAgeMinutes != nil {
		v := *s.MaxDeliveryAgeMinutes
		cp.MaxDeliveryAgeMinutes = &v
	}
	if s.Dedupe != nil {
		d := *s.Dedupe
		cp.Dedupe = &d
	}
	if len(s.Filters) > 0 {
		cp.Filters = make([]ScheduledTaskWebhookFilter, len(s.Filters))
		for i, f := range s.Filters {
			f.Values = slices.Clone(f.Values)
			cp.Filters[i] = f
		}
	}
	return cp
}

// EffectiveScheduledTaskThreadMode resolves the canonical thread mode for a task.
func EffectiveScheduledTaskThreadMode(threadMode, sessionID string) string {
	switch strings.TrimSpace(threadMode) {
	case ScheduledThreadModeNewThread, ScheduledThreadModeContinue, ScheduledThreadModeFreshSession:
		return strings.TrimSpace(threadMode)
	default:
		if strings.TrimSpace(sessionID) != "" {
			return ScheduledThreadModeContinue
		}
		return ScheduledThreadModeNewThread
	}
}

// NormalizeScheduledTaskWorkspaceStrategy normalizes a workspace strategy struct.
func NormalizeScheduledTaskWorkspaceStrategy(ws ScheduledTaskWorkspaceStrategy) ScheduledTaskWorkspaceStrategy {
	switch strings.TrimSpace(ws.Type) {
	case ScheduledWorkspaceRoot:
		return ScheduledTaskWorkspaceStrategy{Type: ScheduledWorkspaceRoot}
	case ScheduledWorkspaceExistingWorktree:
		return ScheduledTaskWorkspaceStrategy{
			Type:         ScheduledWorkspaceExistingWorktree,
			WorktreePath: strings.TrimSpace(ws.WorktreePath),
		}
	case ScheduledWorkspaceWorktree:
		return ScheduledTaskWorkspaceStrategy{
			Type:            ScheduledWorkspaceWorktree,
			BaseRef:         strings.TrimSpace(ws.BaseRef),
			StartFromOrigin: ws.StartFromOrigin,
		}
	default:
		return ScheduledTaskWorkspaceStrategy{
			Type:            ScheduledWorkspaceWorktree,
			BaseRef:         strings.TrimSpace(ws.BaseRef),
			StartFromOrigin: ws.StartFromOrigin,
		}
	}
}

var (
	reTimeOfDay             = regexp.MustCompile(`^([01]?\d|2[0-3]):([0-5]\d)$`)
	reWebhookDedupeHolder   = regexp.MustCompile(`\{\{\s*(?:(?:body|headers|query)(?:\.[^{}.\s]+)*|request)\s*\}\}`)
	reWebhookFilterPath     = regexp.MustCompile(`^(body|headers|query)(\.|$)`)
	reWebhookFilterListItem = regexp.MustCompile(`^[^,\s](?:[^,]*[^,\s])?$`)
)

// ParseTimeOfDay parses "HH:MM" (00:00..23:59).
func ParseTimeOfDay(raw string) (hour, minute int, ok bool) {
	m := reTimeOfDay.FindStringSubmatch(strings.TrimSpace(raw))
	if m == nil {
		return 0, 0, false
	}
	h, err1 := strconv.Atoi(m[1])
	min, err2 := strconv.Atoi(m[2])
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	return h, min, true
}

// FormatTimeOfDay returns canonical zero-padded "HH:MM".
func FormatTimeOfDay(hour, minute int) string {
	return fmt.Sprintf("%02d:%02d", hour, minute)
}

// IsWebhookDedupeTemplate reports whether template contains at least one valid request placeholder and no malformed braces.
func IsWebhookDedupeTemplate(template string) bool {
	if !reWebhookDedupeHolder.MatchString(template) {
		return false
	}
	remainder := reWebhookDedupeHolder.ReplaceAllString(template, "")
	return !strings.Contains(remainder, "{{") && !strings.Contains(remainder, "}}")
}

// ValidateWebhookFilter validates one webhook filter rule.
func ValidateWebhookFilter(f ScheduledTaskWebhookFilter) error {
	path := strings.TrimSpace(f.Path)
	if !reWebhookFilterPath.MatchString(path) {
		return fmt.Errorf("webhook filter path %q must start with body, headers, or query", f.Path)
	}
	switch f.Op {
	case WebhookFilterOpEquals, WebhookFilterOpNotEquals, WebhookFilterOpStartsWith:
		return nil
	case WebhookFilterOpExists:
		return nil
	case WebhookFilterOpIn:
		if len(f.Values) == 0 {
			return fmt.Errorf("webhook filter %q with 'in' requires at least one value", path)
		}
		for _, v := range f.Values {
			if !reWebhookFilterListItem.MatchString(v) {
				return fmt.Errorf("webhook filter %q value %q must be non-empty without commas or surrounding whitespace", path, v)
			}
		}
		return nil
	default:
		return fmt.Errorf("unsupported webhook filter operator %q", f.Op)
	}
}

// NormalizeWeekdays deduplicates and sorts weekday integers (0=Sun..6=Sat).
// Returns nil when empty or when all 7 days are selected (meaning daily).
func NormalizeWeekdays(days []int) []int {
	if len(days) == 0 {
		return nil
	}
	seen := make(map[int]bool, len(days))
	out := make([]int, 0, len(days))
	for _, d := range days {
		if d < 0 || d > 6 || seen[d] {
			continue
		}
		seen[d] = true
		out = append(out, d)
	}
	slices.Sort(out)
	if len(out) == 0 || len(out) == 7 {
		return nil
	}
	return out
}

func weekdayKey(days []int) string {
	norm := NormalizeWeekdays(days)
	if len(norm) == 0 {
		return "daily"
	}
	parts := make([]string, len(norm))
	for i, d := range norm {
		parts[i] = strconv.Itoa(d)
	}
	return strings.Join(parts, ",")
}

// NextScheduledRunAt computes the next UTC run time strictly after from (interpreted in from's location for fixed_time).
// Returns nil for webhook schedules or past one-time schedules.
func NextScheduledRunAt(schedule ScheduledTaskSchedule, from time.Time) *time.Time {
	switch schedule.Type {
	case ScheduleTypeWebhook:
		return nil
	case ScheduleTypeOnce:
		runAt, err := time.Parse(time.RFC3339, strings.TrimSpace(schedule.RunAt))
		if err != nil {
			runAt, err = time.Parse(time.RFC3339Nano, strings.TrimSpace(schedule.RunAt))
			if err != nil {
				return nil
			}
		}
		if !runAt.After(from) {
			return nil
		}
		utc := runAt.UTC()
		return &utc
	case ScheduleTypeInterval:
		everyMs := schedule.EveryMs
		if everyMs < MinScheduledTaskIntervalMs {
			everyMs = MinScheduledTaskIntervalMs
		}
		next := from.Add(time.Duration(everyMs) * time.Millisecond).UTC()
		return &next
	case ScheduleTypeFixedTime:
		hour, minute, ok := ParseTimeOfDay(schedule.TimeOfDay)
		if !ok {
			return nil
		}
		loc := from.Location()
		if loc == nil {
			loc = time.Local
		}
		localFrom := from.In(loc)
		normDays := NormalizeWeekdays(schedule.Weekdays)
		var daySet map[int]bool
		if len(normDays) > 0 {
			daySet = make(map[int]bool, len(normDays))
			for _, d := range normDays {
				daySet[d] = true
			}
		}
		for offset := 0; offset <= 7; offset++ {
			base := localFrom.AddDate(0, 0, offset)
			cand := time.Date(base.Year(), base.Month(), base.Day(), hour, minute, 0, 0, loc)
			if !cand.After(localFrom) {
				continue
			}
			if daySet != nil && !daySet[int(cand.Weekday())] {
				continue
			}
			utc := cand.UTC()
			return &utc
		}
		return nil
	default:
		return nil
	}
}

// IsSameSchedule reports whether two schedules have identical timing semantics
// so non-schedule edits (such as renaming or editing the prompt) do not reset next_run_at.
func IsSameSchedule(a, b ScheduledTaskSchedule) bool {
	if a.Type != b.Type {
		return false
	}
	switch a.Type {
	case ScheduleTypeInterval:
		return a.EveryMs == b.EveryMs
	case ScheduleTypeWebhook:
		return true
	case ScheduleTypeOnce:
		ta, errA := time.Parse(time.RFC3339Nano, strings.TrimSpace(a.RunAt))
		tb, errB := time.Parse(time.RFC3339Nano, strings.TrimSpace(b.RunAt))
		return errA == nil && errB == nil && ta.Equal(tb)
	case ScheduleTypeFixedTime:
		ah, am, okA := ParseTimeOfDay(a.TimeOfDay)
		bh, bm, okB := ParseTimeOfDay(b.TimeOfDay)
		return okA && okB && ah == bh && am == bm && weekdayKey(a.Weekdays) == weekdayKey(b.Weekdays)
	default:
		return false
	}
}

// IsMissedFixedTimeRun reports whether a fixed_time run is past the 10-minute grace window.
func IsMissedFixedTimeRun(schedule ScheduledTaskSchedule, dueAt, now time.Time) bool {
	if schedule.Type != ScheduleTypeFixedTime {
		return false
	}
	return now.Sub(dueAt) > MissedFixedTimeGrace
}

// FormatScheduledISO formats a time in canonical UTC RFC3339 string form.
func FormatScheduledISO(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}

// ParseScheduledISO parses an ISO/RFC3339 timestamp string.
func ParseScheduledISO(raw string) (time.Time, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse(time.RFC3339Nano, trimmed); err == nil {
		return t, true
	}
	if t, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return t, true
	}
	return time.Time{}, false
}

// ServerLocalTimeZoneName returns the best-effort IANA time zone name (e.g. "Asia/Shanghai", "UTC").
func ServerLocalTimeZoneName() string {
	loc := time.Local
	if loc != nil {
		if name := strings.TrimSpace(loc.String()); name != "" && name != "Local" {
			return name
		}
	}
	name, _ := time.Now().Zone()
	if strings.TrimSpace(name) != "" {
		return name
	}
	return "UTC"
}
