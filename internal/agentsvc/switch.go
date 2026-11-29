//go:build !ios && !android

package agentsvc

import (
	"fmt"
	"kong/internal/agentproto"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	// MaxHandoffUnifiedDiffBytes caps HandoffBundle.UnifiedDiff at 64 KiB.
	MaxHandoffUnifiedDiffBytes = 64 * 1024
	// MaxHandoffCommandTailBytes caps each CommandSummary.StderrTail at 8 KiB.
	MaxHandoffCommandTailBytes = 8 * 1024
	// MaxHandoffInstructionBytes caps HandoffBundle.Instruction at 16 KiB.
	MaxHandoffInstructionBytes = 16 * 1024
	// MaxHandoffRecentCommands caps HandoffBundle.RecentCommands to the latest 12 entries.
	MaxHandoffRecentCommands = 12
	// MaxHandoffTouchedFiles caps HandoffBundle.TouchedFiles to 64 deduplicated paths.
	MaxHandoffTouchedFiles = 64

	handoffBlockOpenTag  = "<kong_handoff_bundle>"
	handoffBlockCloseTag = "</kong_handoff_bundle>"
)

// LiveSessionSnapshot captures the currently active ProviderSession state for transition evaluation.
type LiveSessionSnapshot struct {
	Active             bool
	Driver             string
	ProviderInstanceID string
	ServerID           string
	NativeThreadID     string
	Cwd                string
	RuntimeMode        string
	Model              string
	Effort             string
	ServiceTier        string
	ContextWindow      string
	AlwaysThinking     *bool
	Ultracode          bool
}

// TargetTurnConfig captures the effective target execution configuration for the upcoming turn.
type TargetTurnConfig struct {
	Profile     agentproto.ExecutionProfile
	Cwd         string
	RuntimeMode string
}

// TransitionDecision reports the evaluated 4-state TransitionKind and resume/handoff metadata.
type TransitionDecision struct {
	Kind                 TransitionKind
	TargetProfile        agentproto.ExecutionProfile
	TargetCwd            string
	TargetRuntimeMode    string
	ResumeNativeThreadID string
	Reason               string
}

// ProviderSwitchService evaluates the 4-state mid-conversation transition policy
// (reuse, switch_model_in_session, restart_and_resume, create_with_handoff) and builds bounded HandoffBundles.
type ProviderSwitchService struct{}

// NewProviderSwitchService constructs a ProviderSwitchService.
func NewProviderSwitchService() *ProviderSwitchService {
	return &ProviderSwitchService{}
}

// Evaluate compares the session's persisted thread bindings and optional live ProviderSession
// against target, returning one of the 4 deterministic TransitionKinds.
func (svc *ProviderSwitchService) Evaluate(sess agentproto.Session, live LiveSessionSnapshot, target TargetTurnConfig) TransitionDecision {
	normProfile := agentproto.NormalizeExecutionProfile(target.Profile)
	normMode := agentproto.NormalizeRuntimeMode(target.RuntimeMode)
	if strings.TrimSpace(target.RuntimeMode) == "" {
		normMode = agentproto.NormalizeRuntimeMode(sess.RuntimeMode)
	}
	targetCwd := strings.TrimSpace(target.Cwd)

	// 1. Active live session present: check cross-vendor, directory/permission/instance restart, model hot-switch, or reuse.
	if live.Active {
		liveDriver := strings.ToLower(strings.TrimSpace(live.Driver))
		liveInst := strings.TrimSpace(live.ProviderInstanceID)
		liveSrv := strings.TrimSpace(live.ServerID)
		liveMode := agentproto.NormalizeRuntimeMode(live.RuntimeMode)
		liveCwd := strings.TrimSpace(live.Cwd)

		if !sameDriverVendor(liveDriver, liveInst, liveSrv, normProfile.Driver, normProfile.ProviderInstanceID, normProfile.ServerID) {
			resumeID := ""
			if existing, ok := sess.NativeThreadIDForInstance(normProfile.Driver, normProfile.ProviderInstanceID, normProfile.ServerID); ok {
				resumeID = existing.NativeThreadID
			}
			return TransitionDecision{
				Kind:                 TransitionCreateWithHandoff,
				TargetProfile:        normProfile,
				TargetCwd:            targetCwd,
				TargetRuntimeMode:    normMode,
				ResumeNativeThreadID: resumeID,
				Reason:               "cross-vendor or cross-host switch",
			}
		}

		if targetCwd != "" && liveCwd != "" && normalizeWorktreePathKey(liveCwd) != normalizeWorktreePathKey(targetCwd) {
			return TransitionDecision{
				Kind:              TransitionCreateWithHandoff,
				TargetProfile:     normProfile,
				TargetCwd:         targetCwd,
				TargetRuntimeMode: normMode,
				Reason:            "worktree or working directory changed",
			}
		}

		if liveInst != normProfile.ProviderInstanceID || liveMode != normMode {
			resumeID := firstNonEmptyTrimmed(live.NativeThreadID, sess.ActiveNativeThreadID())
			return TransitionDecision{
				Kind:                 TransitionRestartAndResume,
				TargetProfile:        normProfile,
				TargetCwd:            targetCwd,
				TargetRuntimeMode:    normMode,
				ResumeNativeThreadID: resumeID,
				Reason:               "provider instance or runtime mode changed",
			}
		}

		sameOptBool := func(a, b *bool) bool {
			if a == nil && b == nil {
				return true
			}
			if a == nil || b == nil {
				return false
			}
			return *a == *b
		}
		if strings.TrimSpace(live.Model) != normProfile.Model ||
			strings.TrimSpace(live.Effort) != normProfile.Effort ||
			(normProfile.ServiceTier != "" && strings.TrimSpace(live.ServiceTier) != normProfile.ServiceTier) ||
			strings.TrimSpace(live.ContextWindow) != strings.TrimSpace(normProfile.ContextWindow) ||
			!sameOptBool(live.AlwaysThinking, normProfile.AlwaysThinking) ||
			live.Ultracode != normProfile.Ultracode {
			return TransitionDecision{
				Kind:                 TransitionSwitchModelInSession,
				TargetProfile:        normProfile,
				TargetCwd:            targetCwd,
				TargetRuntimeMode:    normMode,
				ResumeNativeThreadID: live.NativeThreadID,
				Reason:               "in-session model/effort/mode hot switch",
			}
		}

		return TransitionDecision{
			Kind:                 TransitionReuse,
			TargetProfile:        normProfile,
			TargetCwd:            targetCwd,
			TargetRuntimeMode:    normMode,
			ResumeNativeThreadID: live.NativeThreadID,
			Reason:               "reuse live provider session",
		}
	}

	// 2. No live process running: check persisted ProviderThreads on Session.
	if activeBinding, hasActive := sess.ActiveThread(); hasActive && activeBinding.NativeThreadID != "" {
		if !sameDriverVendor(activeBinding.Driver, activeBinding.ProviderInstanceID, activeBinding.ServerID, normProfile.Driver, normProfile.ProviderInstanceID, normProfile.ServerID) {
			resumeID := ""
			if existing, ok := sess.NativeThreadIDForInstance(normProfile.Driver, normProfile.ProviderInstanceID, normProfile.ServerID); ok {
				resumeID = existing.NativeThreadID
			}
			return TransitionDecision{
				Kind:                 TransitionCreateWithHandoff,
				TargetProfile:        normProfile,
				TargetCwd:            targetCwd,
				TargetRuntimeMode:    normMode,
				ResumeNativeThreadID: resumeID,
				Reason:               "cross-vendor switch from persisted active thread",
			}
		}
		return TransitionDecision{
			Kind:                 TransitionRestartAndResume,
			TargetProfile:        normProfile,
			TargetCwd:            targetCwd,
			TargetRuntimeMode:    normMode,
			ResumeNativeThreadID: activeBinding.NativeThreadID,
			Reason:               "relaunch idle provider session with native resume",
		}
	}

	// Brand-new session with no prior turns: if historical conversation exists without active binding, handoff; otherwise fresh open (reuse/initial).
	if sess.MessageCount > 0 {
		return TransitionDecision{
			Kind:              TransitionCreateWithHandoff,
			TargetProfile:     normProfile,
			TargetCwd:         targetCwd,
			TargetRuntimeMode: normMode,
			Reason:            "prior session messages without native thread binding",
		}
	}
	return TransitionDecision{
		Kind:              TransitionReuse,
		TargetProfile:     normProfile,
		TargetCwd:         targetCwd,
		TargetRuntimeMode: normMode,
		Reason:            "initial session open",
	}
}

// SameProfileVendor reports whether two ExecutionProfiles share the same underlying agent runtime/vendor
// (and can therefore share or resume native threads without cross-agent handoff).
func SameProfileVendor(a, b agentproto.ExecutionProfile) bool {
	na := agentproto.NormalizeExecutionProfile(a)
	nb := agentproto.NormalizeExecutionProfile(b)
	return sameDriverVendor(na.Driver, na.ProviderInstanceID, na.ServerID, nb.Driver, nb.ProviderInstanceID, nb.ServerID)
}

func sameDriverVendor(drvA, instA, srvA, drvB, instB, srvB string) bool {
	normSrvA := normalizeLocalServerID(srvA)
	normSrvB := normalizeLocalServerID(srvB)
	if normSrvA != normSrvB {
		return false
	}
	a := strings.ToLower(strings.TrimSpace(drvA))
	b := strings.ToLower(strings.TrimSpace(drvB))
	if a != b {
		return false
	}
	if a == agentproto.DriverACP {
		// Different ACP backends (e.g. acp:antigravity vs acp:kimi) do not share native threads.
		vendorA := agentproto.VendorFamily(agentproto.ExecutionProfile{Driver: drvA, ProviderInstanceID: instA})
		vendorB := agentproto.VendorFamily(agentproto.ExecutionProfile{Driver: drvB, ProviderInstanceID: instB})
		return vendorA == vendorB
	}
	return true
}

func normalizeLocalServerID(id string) string {
	trimmed := strings.TrimSpace(id)
	if strings.EqualFold(trimmed, "local") {
		return ""
	}
	return trimmed
}

func firstNonEmptyTrimmed(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

// BuildHandoffBundle constructs a HandoffBundle enforcing exact UTF-8 byte caps:
// UnifiedDiff <= 64 KiB (head-preserving with truncation notice) and RecentCommands[].StderrTail <= 8 KiB (tail-preserving).
func BuildHandoffBundle(
	kind string,
	instruction string,
	unifiedDiff string,
	recentCommands []agentproto.CommandSummary,
	touchedFiles []string,
	userQueuedDelta []string,
) agentproto.HandoffBundle {
	if len(recentCommands) > MaxHandoffRecentCommands {
		recentCommands = recentCommands[len(recentCommands)-MaxHandoffRecentCommands:]
	}
	cappedCommands := make([]agentproto.CommandSummary, len(recentCommands))
	for i, cmd := range recentCommands {
		cmd.StderrTail = CapUTF8BytesTail(cmd.StderrTail, MaxHandoffCommandTailBytes)
		cappedCommands[i] = cmd
	}
	var cappedFiles []string
	if len(touchedFiles) > 0 {
		seen := make(map[string]bool, len(touchedFiles))
		cappedFiles = make([]string, 0, min(len(touchedFiles), MaxHandoffTouchedFiles))
		for _, raw := range touchedFiles {
			p := strings.TrimSpace(raw)
			if p == "" || seen[p] {
				continue
			}
			seen[p] = true
			cappedFiles = append(cappedFiles, p)
			if len(cappedFiles) >= MaxHandoffTouchedFiles {
				break
			}
		}
	}
	return agentproto.HandoffBundle{
		Kind:            strings.TrimSpace(kind),
		Instruction:     CapUTF8BytesHead(strings.TrimSpace(instruction), MaxHandoffInstructionBytes),
		UnifiedDiff:     CapUTF8BytesHead(unifiedDiff, MaxHandoffUnifiedDiffBytes),
		RecentCommands:  cappedCommands,
		TouchedFiles:    cappedFiles,
		UserQueuedDelta: slices.Clone(userQueuedDelta),
	}
}

// CapUTF8BytesHead truncates s to at most maxBytes valid UTF-8 bytes from the start, appending a short suffix if truncated.
func CapUTF8BytesHead(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	const suffix = "\n...[diff truncated]"
	if maxBytes <= len(suffix) {
		return truncateValidUTF8Prefix(s, maxBytes)
	}
	head := truncateValidUTF8Prefix(s, maxBytes-len(suffix))
	return head + suffix
}

// CapUTF8BytesTail keeps at most maxBytes valid UTF-8 bytes from the end of s, prepending a short prefix if truncated.
func CapUTF8BytesTail(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	const prefix = "...[stderr truncated]\n"
	if maxBytes <= len(prefix) {
		return truncateValidUTF8Suffix(s, maxBytes)
	}
	tail := truncateValidUTF8Suffix(s, maxBytes-len(prefix))
	return prefix + tail
}

func truncateValidUTF8Prefix(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	idx := limit
	for idx > 0 && !utf8.RuneStart(s[idx]) {
		idx--
	}
	return s[:idx]
}

func truncateValidUTF8Suffix(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	idx := len(s) - limit
	for idx < len(s) && !utf8.RuneStart(s[idx]) {
		idx++
	}
	return s[idx:]
}

// FormatHandoffContext serializes a HandoffBundle as a tagged context block stripped from user message replay.
func FormatHandoffContext(bundle agentproto.HandoffBundle) string {
	var b strings.Builder
	b.WriteString(handoffBlockOpenTag)
	b.WriteByte('\n')
	if bundle.Kind != "" {
		fmt.Fprintf(&b, "kind: %s\n", bundle.Kind)
	}
	if bundle.Instruction != "" {
		fmt.Fprintf(&b, "instruction: %s\n", bundle.Instruction)
	}
	if len(bundle.TouchedFiles) > 0 {
		fmt.Fprintf(&b, "touched_files: %s\n", strings.Join(bundle.TouchedFiles, ", "))
	}
	if len(bundle.UserQueuedDelta) > 0 {
		b.WriteString("queued_user_messages:\n")
		for _, msg := range bundle.UserQueuedDelta {
			fmt.Fprintf(&b, "- %s\n", strings.TrimSpace(msg))
		}
	}
	if len(bundle.RecentCommands) > 0 {
		b.WriteString("recent_commands:\n")
		for _, cmd := range bundle.RecentCommands {
			fmt.Fprintf(&b, "- exit=%d cmd=%s\n", cmd.ExitCode, cmd.Command)
			if strings.TrimSpace(cmd.StderrTail) != "" {
				b.WriteString(cmd.StderrTail)
				if !strings.HasSuffix(cmd.StderrTail, "\n") {
					b.WriteByte('\n')
				}
			}
		}
	}
	if strings.TrimSpace(bundle.UnifiedDiff) != "" {
		b.WriteString("unified_diff:\n")
		b.WriteString(bundle.UnifiedDiff)
		if !strings.HasSuffix(bundle.UnifiedDiff, "\n") {
			b.WriteByte('\n')
		}
	}
	b.WriteString(handoffBlockCloseTag)
	return b.String()
}

// BuildFullThreadSummary formats turns into a bounded portable conversation transcript summary
// used when native fork fails or cross-vendor handoff needs full prior thread context.
func (svc *ProviderSwitchService) BuildFullThreadSummary(turns []agentproto.HydrateTurn, maxBytes int) string {
	if len(turns) == 0 {
		return ""
	}
	if maxBytes <= 0 {
		maxBytes = MaxHandoffInstructionBytes
	}
	var b strings.Builder
	b.WriteString("Prior conversation summary (forked session):\n")
	for _, tr := range turns {
		for _, it := range tr.Items {
			txt := strings.TrimSpace(it.Text)
			if txt == "" {
				continue
			}
			switch it.Kind {
			case "user":
				b.WriteString("User: ")
				b.WriteString(CapUTF8BytesHead(txt, 2000))
				b.WriteByte('\n')
			case "assistant":
				b.WriteString("Assistant: ")
				b.WriteString(CapUTF8BytesHead(txt, 2000))
				b.WriteByte('\n')
			}
			if b.Len() >= maxBytes {
				return CapUTF8BytesHead(b.String(), maxBytes)
			}
		}
	}
	return CapUTF8BytesHead(strings.TrimSpace(b.String()), maxBytes)
}
