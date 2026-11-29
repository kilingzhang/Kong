//go:build !ios && !android

package agentsvc

import (
	"context"
	"kong/internal/agentproto"
	"kong/internal/binmgr"
	"net/http"
	"os/exec"
	"time"
)

type (
	BinaryRemovalPlan       = binaryRemovalPlan
	ResolvedCandidate       = resolvedCandidate
	StreamingCLICommandOpts = streamingCLICommandOpts
	HomebrewOwnership       = homebrewOwnership
	BinaryAutoScheduleMode  = binmgr.ScheduleMode
)

const (
	BinaryAutoScheduleBoot         = binmgr.ScheduleBoot
	BinaryAutoScheduleConfigChange = binmgr.ScheduleConfigChange
	BinaryAutoScheduleNextInterval = binmgr.ScheduleNextInterval
)

func NewBinaryOpError(kind, detail string, cause error) *BinaryOpError {
	return newBinaryOpError(kind, detail, cause)
}

func NewBinaryOpID() string { return newBinaryOpID() }

func IsBinaryPhaseActive(phase string) bool { return isBinaryPhaseActive(phase) }

func NormalizeProviderBinaryConfig(cfg agentproto.ProviderBinaryConfig) agentproto.ProviderBinaryConfig {
	return normalizeProviderBinaryConfig(cfg)
}

func ShouldRunBackgroundBinaryChecks(cfg agentproto.ProviderBinaryConfig, customFeedURL string) bool {
	return shouldRunBackgroundBinaryChecks(cfg, customFeedURL)
}

func ComputeBinaryAutoDelay(mode BinaryAutoScheduleMode, lastCheckedAt int64, interval, defaultBootDelay, overrideBootDelay time.Duration) time.Duration {
	return computeBinaryAutoDelay(mode, lastCheckedAt, interval, defaultBootDelay, overrideBootDelay)
}

func CleanupStaleBinaryStaging(managedRoot string) { cleanupStaleBinaryStaging(managedRoot) }

func CustomBinaryPointsInsideDir(customPath, dir string) bool {
	return customBinaryPointsInsideDir(customPath, dir)
}

func AtomicWriteActiveVersion(managedRoot, version string) error {
	return atomicWriteActiveVersion(managedRoot, version)
}

func AvailableDiskBytes(dir string) (uint64, bool) { return availableDiskBytes(dir) }

func RunStreamingCLICommand(opts StreamingCLICommandOpts) error { return runStreamingCLICommand(opts) }

func DetectHomebrewOwnership(realPath, mergedPath string) (HomebrewOwnership, bool) {
	return detectHomebrewOwnership(realPath, mergedPath)
}

func RemovalPlanForResolvedCandidate(driver string, cand ResolvedCandidate, env []string, mergedPath string) BinaryRemovalPlan {
	return removalPlanForResolvedCandidate(driver, cand, env, mergedPath)
}

func FindCommandNearOrPath(preferred, name, mergedPath string) string {
	return findCommandNearOrPath(preferred, name, mergedPath)
}

func ReplaceOrSetEnv(env []string, key, value string) []string {
	return replaceOrSetEnv(env, key, value)
}

func SplitPathList(pathVal string) []string { return splitPathList(pathVal) }

func IsExecutableRegularFile(path string) bool { return isExecutableRegularFile(path) }

func IsPathInsideDir(candidate, dir string) bool { return isPathInsideDir(candidate, dir) }

func ExpandUserPath(raw string) string { return expandUserPath(raw) }

func SanitizeTarRelPath(raw string) (string, bool) { return sanitizeTarRelPath(raw) }

func ValidateVersionString(ver string) error { return validateVersionString(ver) }

func ExtractVersionToken(raw string) string { return versionTokenRx.FindString(raw) }

func ShellSingleQuote(word string) string { return shellSingleQuote(word) }

func BinaryUpdateCmdTimeout() time.Duration { return codexUpdateCmdTimeout }

func BinaryProgressThrottle() time.Duration { return agentProgressThrottle }

func (s *Service) EffectiveBinaryCheckInterval(cfg agentproto.ProviderBinaryConfig) time.Duration {
	return s.effectiveBinaryCheckInterval(cfg)
}

func (s *Service) QueryHomebrewLatestVersion(ctx context.Context, brewBin, pkgName string, cask bool, env []string) (string, error) {
	return s.queryHomebrewLatestVersion(ctx, brewBin, pkgName, cask, env)
}

func (s *Service) ExecuteResolvedRemoval(
	ctx context.Context,
	st agentproto.ProviderBinaryState,
	invalidate func(),
	reload func() agentproto.ProviderBinaryState,
	markDone func(),
	markFailed func(string),
	broadcast func(agentproto.ProviderBinaryState),
) (agentproto.ProviderBinaryState, error) {
	return s.executeResolvedRemoval(ctx, st, invalidate, reload, markDone, markFailed, broadcast)
}

func (s *Service) HTTPClientOrDefault() *http.Client { return s.httpClientOrDefault() }

func (s *Service) DeleteConfigKey(key string) { s.deleteConfigKey(key) }

func (s *Service) BinaryAutoCheckStartupDelay() time.Duration {
	if s == nil {
		return 0
	}
	return s.envProbes.binaryAutoCheckStartupDelay
}

func (s *Service) ConfiguredHomeDir() string {
	if s == nil {
		return ""
	}
	return s.kongCLI.homeDir
}

func HideExecCmdWindow(cmd *exec.Cmd) { hideCmdWindow(cmd) }
