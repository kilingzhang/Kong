//go:build !ios && !android

package agentsvc

import (
	"context"
	"time"

	"kong/internal/agentproto"
)

const (
	// autoCheckTimeout covers a refresh of Homebrew's lists before the lookup.
	autoCheckTimeout = 3 * time.Minute
	// autoUpdateBusyRetry is how soon a found update is tried again when the
	// agent was working at the time of the check.
	autoUpdateBusyRetry = 5 * time.Minute
)

// AutoCheckTimeout bounds one scheduled update check.
func AutoCheckTimeout() time.Duration { return autoCheckTimeout }

// AutoUpdateWanted reports whether st has an update that this computer's
// setting says to install without asking.
func AutoUpdateWanted(st agentproto.ProviderBinaryState, op *BinaryOpTracker) bool {
	return st.Config.UpdatePolicy == agentproto.BinaryUpdatePolicyAuto &&
		st.Installed && st.UpdateAvailable && st.CanUpdate &&
		!op.IsActive() && op.MayAutoUpdate(st.LatestVersion)
}

// AutoUpdateBusyRetry returns when to try a wanted update again, never later
// than the regular check.
func AutoUpdateBusyRetry(interval time.Duration) time.Duration {
	return min(autoUpdateBusyRetry, interval)
}

// ConfigureCLIUpdatePolicy applies this computer's one update setting to every
// agent CLI. The node config owns the setting, and the drivers only follow it.
func (s *Service) ConfigureCLIUpdatePolicy(ctx context.Context, policy string, intervalHours float64) {
	follow := func(cfg agentproto.ProviderBinaryConfig) (agentproto.ProviderBinaryConfig, bool) {
		next := cfg
		next.UpdatePolicy = policy
		next.CheckIntervalHours = intervalHours
		next = normalizeProviderBinaryConfig(next)
		return next, next != cfg
	}
	for _, eng := range []string{agentproto.EngineCodex, agentproto.EngineAntigravity} {
		if drv, ok := s.DriverForEngine(eng); ok {
			if bm, ok := drv.(BinaryManagerProvider); ok {
				if st, err := bm.BinaryStatus(ctx); err == nil {
					if next, changed := follow(st.Config); changed {
						_, _ = bm.ConfigureBinary(ctx, next)
					}
				}
				continue
			}
		}
		if eng == agentproto.EngineCodex {
			s.codex.bin.mu.Lock()
			cfg := s.codex.bin.cfg
			s.codex.bin.mu.Unlock()
			if next, changed := follow(cfg); changed {
				_, _ = s.ConfigureManagedProviderBinary(ctx, next)
			}
		}
	}
	s.extCLI.mu.Lock()
	_, changed := follow(agentproto.ProviderBinaryConfig{
		Mode:               agentproto.BinaryModeAuto,
		Channel:            agentproto.BinaryChannelStable,
		UpdatePolicy:       s.extCLI.updatePolicy,
		CheckIntervalHours: s.extCLI.checkIntervalHrs,
	})
	s.extCLI.mu.Unlock()
	if changed {
		s.configureExternalCLISharedPolicy(ctx, policy, intervalHours)
	}
}

// cliUpdatePolicy returns the setting the drivers currently follow.
func (s *Service) cliUpdatePolicy() (policy string, intervalHours float64) {
	s.extCLI.mu.Lock()
	defer s.extCLI.mu.Unlock()
	return s.extCLI.updatePolicy, s.extCLI.checkIntervalHrs
}
