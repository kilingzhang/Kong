//go:build !ios && !android

package agentsvc

import (
	"kong/internal/usagesvc"
	"time"
)

// Usage inspection aliases & wrappers so L2 engine drivers stay isolated from L1 internal/usagesvc.
type (
	AntigravityTurnErrorOutcome    = usagesvc.AntigravityTurnErrorOutcome
	AntigravitySubagentLaunch      = usagesvc.AntigravitySubagentLaunch
	AntigravitySwarmMember         = usagesvc.AntigravitySwarmMember
	AntigravitySwarmWorkerSpec     = usagesvc.AntigravitySwarmWorkerSpec
	AntigravityConversationSummary = usagesvc.AntigravityConversationSummary
	AntigravityConversationState   = usagesvc.AntigravityConversationState
)

func InspectAntigravityTurnOutcome(dbPath string, afterStepIdx int64, stopReason string, now time.Time) *AntigravityTurnErrorOutcome {
	return usagesvc.InspectAntigravityTurnOutcome(dbPath, afterStepIdx, stopReason, now)
}

func InspectAntigravityConversationBusy(dbPath string, afterStepIdx int64) (bool, bool) {
	return usagesvc.InspectAntigravityConversationBusy(dbPath, afterStepIdx)
}

func InspectAntigravityConversationState(dbPath string, afterStepIdx int64) AntigravityConversationState {
	return usagesvc.InspectAntigravityConversationState(dbPath, afterStepIdx)
}

func InspectAntigravityBackgroundTaskLogs(dbPath string, afterStepIdx int64) (map[string]string, error) {
	return usagesvc.InspectAntigravityBackgroundTaskLogs(dbPath, afterStepIdx)
}

func InspectAntigravityRunningBackgroundTools(dbPath string, afterStepIdx int64) map[string]bool {
	return usagesvc.InspectAntigravityRunningBackgroundTools(dbPath, afterStepIdx)
}

func InspectAntigravitySubagentRecords(dbPath string, afterStepIdx int64) ([]AntigravitySubagentLaunch, error) {
	return usagesvc.InspectAntigravitySubagentRecords(dbPath, afterStepIdx)
}

func InspectAntigravityMaxStepIndex(dbPath string) (int64, error) {
	return usagesvc.InspectAntigravityMaxStepIndex(dbPath)
}

func LoadAntigravityConversationUsage(dbPath string) ([]usagesvc.AntigravityStepUsage, error) {
	return usagesvc.LoadAntigravityConversationUsage(dbPath)
}

func InspectAntigravitySwarmMembers(dbPath string) (map[string]AntigravitySwarmMember, error) {
	return usagesvc.InspectAntigravitySwarmMembers(dbPath)
}

func AntigravitySwarmLaunchesFromArgs(rawInput []byte) []AntigravitySwarmWorkerSpec {
	return usagesvc.AntigravitySwarmLaunchesFromArgs(rawInput)
}

func InspectAntigravityDetachedSwarmLaunches(dbPath string, toolCallIDs []string) ([]AntigravitySubagentLaunch, error) {
	return usagesvc.InspectAntigravityDetachedSwarmLaunches(dbPath, toolCallIDs)
}

func ParseAntigravitySubagentLaunchOutput(text string) []AntigravitySubagentLaunch {
	return usagesvc.ParseAntigravitySubagentLaunchOutput(text)
}

func ScanAntigravityConversationSummaries(stateDir, homeDir string) ([]AntigravityConversationSummary, error) {
	return usagesvc.ScanAntigravityConversationSummaries(stateDir, homeDir)
}
