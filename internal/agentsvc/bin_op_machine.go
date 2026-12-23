//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"strings"
)

// BinaryOpErrSpec describes failure or cancellation details for an async binary operation.
type BinaryOpErrSpec struct {
	CtxErr        error
	Err           error
	TimeoutDetail string
	CancelDetail  string
	ErrKind       string
	ErrDetail     string
}

// BinaryOpTracker tracks the active phase, progress counters, cancellation handle,
// and error state of a binary install, update, check, or remove workflow.
// Callers synchronize all accesses under their own state mutex.
type BinaryOpTracker struct {
	Phase         string
	OperationID   string
	TargetVersion string
	Downloaded    int64
	TotalBytes    int64
	ProgressLine  string
	ErrorKind     string
	ErrorDetail   string
	OpCancel      context.CancelFunc

	// failedVersion and failedRuns remember updates that did not work out, so
	// automatic updates do not repeat a broken one every hour.
	failedVersion string
	failedRuns    int
}

// maxAutoUpdateRuns is how often one version may fail before automatic updates
// leave it to the user.
const maxAutoUpdateRuns = 2

// MayAutoUpdate reports whether version may be installed without the user asking.
// A version that kept failing, or whose update the user cancelled, may not.
func (t *BinaryOpTracker) MayAutoUpdate(version string) bool {
	return t.failedVersion != strings.TrimSpace(version) || t.failedRuns < maxAutoUpdateRuns
}

func (t *BinaryOpTracker) noteUpdateEnded(runs int) {
	if t.TargetVersion == "" || !t.IsActive() || t.Phase == agentproto.BinaryPhaseChecking || t.Phase == agentproto.BinaryPhaseRemoving {
		return
	}
	if t.failedVersion != t.TargetVersion {
		t.failedVersion, t.failedRuns = t.TargetVersion, 0
	}
	t.failedRuns += runs
}

// EffectivePhase returns the tracked phase or BinaryPhaseIdle when empty.
func (t *BinaryOpTracker) EffectivePhase() string {
	if t == nil || t.Phase == "" {
		return agentproto.BinaryPhaseIdle
	}
	return t.Phase
}

// IsActive reports whether an install, check, update, or removal operation is in progress.
func (t *BinaryOpTracker) IsActive() bool {
	return t != nil && isBinaryPhaseActive(t.Phase)
}

// Begin starts a tracked asynchronous binary operation and returns its generated operation ID.
func (t *BinaryOpTracker) Begin(phase, targetVersion, progressLine string, totalBytes int64, cancel context.CancelFunc) string {
	opID := newBinaryOpID()
	t.OpCancel = cancel
	t.OperationID = opID
	t.Phase = phase
	t.TargetVersion = strings.TrimSpace(targetVersion)
	t.Downloaded = 0
	t.TotalBytes = totalBytes
	t.ProgressLine = progressLine
	t.ErrorKind = ""
	t.ErrorDetail = ""
	return opID
}

// BeginSync enters a synchronous active phase (such as checking or removing).
// It carries no operation ID, so its failure is not taken for that of an earlier update.
func (t *BinaryOpTracker) BeginSync(phase, progressLine string) {
	t.Phase = phase
	t.OperationID = ""
	t.TargetVersion = ""
	t.ProgressLine = progressLine
	t.ErrorKind = ""
	t.ErrorDetail = ""
}

// UpdatePhase advances the active operation to phase and optionally updates progressLine.
func (t *BinaryOpTracker) UpdatePhase(opID, phase, progressLine string) bool {
	if t.OperationID != opID || t.Phase == agentproto.BinaryPhaseCancelled {
		return false
	}
	t.Phase = phase
	if progressLine != "" {
		t.ProgressLine = progressLine
	}
	return true
}

// UpdateTotalBytes sets TotalBytes when opID is still the current operation.
func (t *BinaryOpTracker) UpdateTotalBytes(opID string, totalBytes int64) {
	if t.OperationID == opID {
		t.TotalBytes = totalBytes
	}
}

// UpdateDownloadProgress updates byte progress counters when opID is still active.
func (t *BinaryOpTracker) UpdateDownloadProgress(opID string, downloaded, totalBytes int64) bool {
	if t.OperationID != opID || !t.IsActive() {
		return false
	}
	t.Downloaded = downloaded
	if totalBytes > 0 {
		t.TotalBytes = totalBytes
	}
	return true
}

// FinishSuccess marks opID succeeded and optionally sets final downloaded/total byte counts.
func (t *BinaryOpTracker) FinishSuccess(opID string, finalBytes int64) bool {
	if t.OperationID != opID || t.Phase == agentproto.BinaryPhaseCancelled {
		return false
	}
	t.Phase = agentproto.BinaryPhaseSucceeded
	t.ProgressLine = ""
	t.ErrorKind = ""
	t.ErrorDetail = ""
	if finalBytes > 0 {
		t.Downloaded = finalBytes
		t.TotalBytes = finalBytes
	}
	return true
}

// FinishErr transitions opID to cancelled (if ctx cancelled) or failed (including deadline exceeded).
func (t *BinaryOpTracker) FinishErr(opID string, spec BinaryOpErrSpec) bool {
	if t.OperationID != opID || t.Phase == agentproto.BinaryPhaseCancelled {
		return false
	}
	t.noteUpdateEnded(1)
	// A deadline is always a failure, never a user cancellation, even when the
	// caller has no dedicated timeout display string.
	if errors.Is(spec.CtxErr, context.DeadlineExceeded) || errors.Is(spec.Err, context.DeadlineExceeded) {
		t.Phase = agentproto.BinaryPhaseFailed
		t.ErrorKind = spec.ErrKind
		t.ErrorDetail = spec.TimeoutDetail
		if t.ErrorDetail == "" {
			t.ErrorDetail = spec.ErrDetail
		}
	} else if spec.CtxErr != nil || errors.Is(spec.Err, context.Canceled) {
		t.Phase = agentproto.BinaryPhaseCancelled
		t.ErrorKind = "cancelled"
		t.ErrorDetail = spec.CancelDetail
	} else {
		t.Phase = agentproto.BinaryPhaseFailed
		t.ErrorKind = spec.ErrKind
		t.ErrorDetail = spec.ErrDetail
	}
	t.ProgressLine = ""
	return true
}

// MarkAdoptedSucceeded records immediate completion when adopting an existing compatible PATH binary.
func (t *BinaryOpTracker) MarkAdoptedSucceeded() {
	t.Phase = agentproto.BinaryPhaseSucceeded
	t.OperationID = ""
	t.Downloaded = 0
	t.TotalBytes = 0
	t.ProgressLine = ""
	t.ErrorKind = ""
	t.ErrorDetail = ""
}

// CompleteCheck clears a synchronous update-check phase back to idle.
func (t *BinaryOpTracker) CompleteCheck() {
	t.Phase = agentproto.BinaryPhaseIdle
	t.ErrorKind = ""
	t.ErrorDetail = ""
}

// Fail records a terminal failure error kind and detail for a synchronous operation.
func (t *BinaryOpTracker) Fail(kind, detail string) {
	t.noteUpdateEnded(1)
	t.Phase = agentproto.BinaryPhaseFailed
	t.ProgressLine = ""
	t.ErrorKind = kind
	t.ErrorDetail = detail
}

// ClearCancelIfCurrent drops the stored cancel function when opID matches the active operation.
func (t *BinaryOpTracker) ClearCancelIfCurrent(opID string) {
	if t.OperationID == opID {
		t.OpCancel = nil
	}
}

// TakeCancel returns and clears any active cancellation handle.
func (t *BinaryOpTracker) TakeCancel() context.CancelFunc {
	cancel := t.OpCancel
	t.OpCancel = nil
	return cancel
}

// Cancel validates operationID against any active operation, transitions to cancelled, and returns the cancel func.
func (t *BinaryOpTracker) Cancel(operationID, cancelDetail string) (context.CancelFunc, *BinaryOpError) {
	reqID := strings.TrimSpace(operationID)
	if !t.IsActive() {
		if reqID != "" && t.OperationID != reqID {
			return nil, newBinaryOpError("cancel_stale", "This installation is no longer active.", nil)
		}
		return nil, nil
	}
	if reqID != "" && t.OperationID != reqID {
		return nil, newBinaryOpError("cancel_stale", "This installation is no longer current.", nil)
	}
	cancel := t.TakeCancel()
	t.noteUpdateEnded(maxAutoUpdateRuns)
	t.Phase = agentproto.BinaryPhaseCancelled
	t.ErrorKind = "cancelled"
	t.ErrorDetail = cancelDetail
	t.ProgressLine = ""
	return cancel, nil
}

// ResetIdle resets all tracked operation state back to idle.
func (t *BinaryOpTracker) ResetIdle() {
	t.Phase = agentproto.BinaryPhaseIdle
	t.OperationID = ""
	t.TargetVersion = ""
	t.Downloaded = 0
	t.TotalBytes = 0
	t.ProgressLine = ""
	t.ErrorKind = ""
	t.ErrorDetail = ""
}

// ResetFailedToIdle clears a prior failure when configuration changes invalidate the old error.
func (t *BinaryOpTracker) ResetFailedToIdle() {
	if t.Phase != agentproto.BinaryPhaseFailed {
		return
	}
	t.Phase = agentproto.BinaryPhaseIdle
	t.ErrorKind = ""
	t.ErrorDetail = ""
}

// PackageUpdateRunSpec configures shared streaming package-manager or installer execution.
type PackageUpdateRunSpec struct {
	Ctx             context.Context
	BinPath         string
	Args            []string
	Env             []string
	CloseStdin      bool
	SplitCR         bool
	PreferErrorLine bool
	OnClearCancel   func()
	OnProgress      func(line string)
	OnError         func(err error)
	OnSuccess       func()
}

// RunPackageUpdateOp executes a streaming package-manager update command and invokes lifecycle callbacks.
func RunPackageUpdateOp(spec PackageUpdateRunSpec) {
	if spec.OnClearCancel != nil {
		defer spec.OnClearCancel()
	}
	err := runStreamingCLICommand(streamingCLICommandOpts{
		Ctx:             spec.Ctx,
		BinPath:         spec.BinPath,
		Args:            spec.Args,
		Env:             spec.Env,
		CloseStdin:      spec.CloseStdin,
		SplitCR:         spec.SplitCR,
		PreferErrorLine: spec.PreferErrorLine,
		Throttle:        agentProgressThrottle,
		OnProgress:      spec.OnProgress,
	})
	if err != nil {
		if spec.OnError != nil {
			spec.OnError(err)
		}
		return
	}
	if spec.OnSuccess != nil {
		spec.OnSuccess()
	}
}
