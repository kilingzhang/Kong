//go:build !ios && !android

package agentsvc

import (
	"context"
	"kong/internal/agentproto"
	"kong/internal/binmgr"
	"net/http"
	"os"
	"time"
)

type (
	BinaryRemovalPlan      = binaryRemovalPlan
	ResolvedCandidate      = resolvedCandidate
	BinaryAutoScheduleMode = binmgr.ScheduleMode
)

const (
	BinaryAutoScheduleBoot         = binmgr.ScheduleBoot
	BinaryAutoScheduleConfigChange = binmgr.ScheduleConfigChange
	BinaryAutoScheduleNextInterval = binmgr.ScheduleNextInterval
)

func NewBinaryOpError(kind, detail string, cause error) *BinaryOpError {
	return newBinaryOpError(kind, detail, cause)
}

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

func RemovalPlanForResolvedCandidate(driver string, cand ResolvedCandidate, env []string, mergedPath string) BinaryRemovalPlan {
	return removalPlanForResolvedCandidate(driver, cand, env, mergedPath)
}

func ReplaceOrSetEnv(env []string, key, value string) []string {
	return replaceOrSetEnv(env, key, value)
}

func PrependPathToEnv(baseEnv []string, dirs ...string) []string {
	return prependPathToEnv(baseEnv, dirs...)
}

func WithAdaptiveCommandEnv(baseEnv []string, paths ...string) []string {
	return withAdaptiveCommandEnv(baseEnv, os.Getenv("KONG_CODEX_PURE_PATH") != "1", paths...)
}

func SplitPathList(pathVal string) []string { return splitPathList(pathVal) }

func IsExecutableRegularFile(path string) bool { return isExecutableRegularFile(path) }

func IsPathInsideDir(candidate, dir string) bool { return isPathInsideDir(candidate, dir) }

func ExpandUserPath(raw string) string { return expandUserPath(raw) }

func ExpandUserPathWithHome(raw, home string) string { return expandUserPathWithHome(raw, home) }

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
