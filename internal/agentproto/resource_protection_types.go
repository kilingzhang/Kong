package agentproto

import (
	"errors"
	"maps"
	"slices"

	"kong/internal/resourcediag"
)

const (
	ResourceProtectionPending      = "pending"
	ResourceProtectionInterrupting = "interrupting"
	ResourceProtectionRechecking   = "rechecking"
	ResourceProtectionDiagnosing   = "diagnosing"
	ResourceProtectionPaused       = "paused"
	ResourceProtectionReleased     = "released"
)

var ErrResourcePaused = errors.New("session paused by resource protection")
var ErrResourceTurnStartUnconfirmed = errors.New("turn delivery could not be confirmed during resource protection")

type ResourceProtection struct {
	ID                   string                  `json:"id"`
	Phase                string                  `json:"phase"`
	Reason               string                  `json:"reason,omitempty"`
	Engine               string                  `json:"engine"`
	ThreadID             string                  `json:"thread_id,omitempty"`
	DiagnosticTurnID     string                  `json:"diagnostic_turn_id,omitempty"`
	TurnStartUnconfirmed bool                    `json:"turn_start_unconfirmed,omitempty"`
	UpdatedAtMs          int64                   `json:"updated_at_ms,omitempty"`
	Event                resourcediag.Exceedance `json:"event"`
	Queue                []QueuedTurn            `json:"queue,omitempty"`
	QueueOpts            map[string]TurnOptions  `json:"queue_options,omitempty"`
}

// ResourcePaused reports whether a protection incident is still blocking admission.
func (s Session) ResourcePaused() bool {
	return s.ResourceProtection != nil && s.ResourceProtection.Phase != ResourceProtectionReleased
}

func (r *ResourceProtection) Clone() *ResourceProtection {
	if r == nil {
		return nil
	}
	cp := *r
	cp.Event.Processes = slices.Clone(r.Event.Processes)
	cp.Event.MarkerProofs = slices.Clone(r.Event.MarkerProofs)
	cp.Queue = CloneQueuedTurnSlice(r.Queue)
	cp.QueueOpts = maps.Clone(r.QueueOpts)
	return &cp
}

func CloneSchedulerEventMeta(meta *SchedulerEventMeta) *SchedulerEventMeta {
	cp := *meta
	if usage := meta.ResourceUsage; usage != nil {
		value := *usage
		value.Processes = slices.Clone(usage.Processes)
		value.MarkerProofs = slices.Clone(usage.MarkerProofs)
		cp.ResourceUsage = &value
	}
	return &cp
}

func CloneQueuedTurn(qt QueuedTurn) QueuedTurn {
	qt.Attachments = slices.Clone(qt.Attachments)
	qt.Media = slices.Clone(qt.Media)
	qt.Skills = slices.Clone(qt.Skills)
	qt.Mentions = slices.Clone(qt.Mentions)
	return qt
}

func CloneQueuedTurnSlice(list []QueuedTurn) []QueuedTurn {
	if len(list) == 0 {
		return nil
	}
	out := make([]QueuedTurn, len(list))
	for i, qt := range list {
		out[i] = CloneQueuedTurn(qt)
	}
	return out
}
