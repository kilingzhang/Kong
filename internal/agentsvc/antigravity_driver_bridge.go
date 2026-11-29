//go:build !ios && !android

package agentsvc

import (
	"context"
	"kong/internal/agentproto"
	"strings"
)

// DriverAntigravity registers the first-class Antigravity ProviderDriver on Service.
const DriverAntigravity = agentproto.EngineAntigravity

// AntigravityTurnStartInput supplies validated parameters from the L2
// antigravity driver into Service's ACP turn starter.
type AntigravityTurnStartInput struct {
	Session              agentproto.Session
	Project              agentproto.Project
	Prompt               string
	Opts                 agentproto.TurnOptions
	RuntimeModeOverride  string
	AppendPrompt         string
	ResourceDiagnosticID string
	MCPEndpoint          string
	MCPToken             string
	ToolsSig             string
}

func (s *Service) AntigravitySupportsNonDestructiveSteer() bool {
	return s.antigravitySupportsNonDestructiveSteer()
}

func (s *Service) AntigravitySupportsManualCompact() bool {
	return s.antigravitySupportsManualCompact()
}

func (s *Service) AntigravitySupportedRuntimeModes() []string {
	return s.antigravitySupportedRuntimeModes()
}

func (s *Service) HydrateAntigravityDriverSession(ctx context.Context, sess agentproto.Session) (agentproto.HydrateResult, error) {
	return s.hydrateAntigravitySession(ctx, sess)
}

func (s *Service) LoadAntigravityDriverTurns(sess agentproto.Session) HistorySnapshot {
	return s.loadAntigravityPersistedHistory(sess)
}

func (s *Service) ForkAntigravityDriverSession(ctx context.Context, sess agentproto.Session, proj agentproto.Project, opts agentproto.ForkSessionOptions) (agentproto.Session, agentproto.IndexSnapshot, error) {
	return s.forkAntigravitySession(ctx, sess, proj, opts)
}

func (s *Service) SampleAntigravityDriverHandoff(ctx context.Context, req ProviderHandoffRequest) (string, error) {
	return s.sampleAntigravityThreadHandoff(ctx, req.Session, req.Project, strings.TrimSpace(req.Binding.NativeThreadID), req.Prompt)
}

func (s *Service) InterruptAntigravityDriverTurn(ctx context.Context, sess agentproto.Session) error {
	return s.interruptAntigravityTurn(ctx, sess)
}

func (s *Service) ListAntigravityDriverSkills(cwd string) []agentproto.SkillMeta {
	return s.listLocalAndAntigravitySkills(cwd)
}

func (s *Service) FindSessionAndProject(sessionID string) (agentproto.Session, agentproto.Project, bool) {
	if s == nil || s.store == nil {
		return agentproto.Session{}, agentproto.Project{}, false
	}
	return s.store.FindSession(sessionID)
}

func (s *Service) ActiveNativeThreadIDForSession(sessionID string) string {
	if s == nil || s.store == nil || sessionID == "" {
		return ""
	}
	if sess, _, ok := s.store.FindSession(sessionID); ok {
		return sess.ActiveNativeThreadID()
	}
	return ""
}

func (s *Service) StartAntigravityDriverTurn(ctx context.Context, in AntigravityTurnStartInput) (agentproto.Session, string, error) {
	opts := in.Opts
	opts.RuntimeModeOverride = in.RuntimeModeOverride
	opts.AppendPrompt = in.AppendPrompt
	opts.ResourceDiagnosticID = in.ResourceDiagnosticID
	return s.startAntigravityTurn(ctx, antigravityTurnStartRequest{
		sess:        in.Session,
		proj:        in.Project,
		prompt:      in.Prompt,
		opts:        opts,
		mcpEndpoint: in.MCPEndpoint,
		mcpToken:    in.MCPToken,
		toolsSig:    in.ToolsSig,
	})
}

func (s *Service) SteerAntigravityDriverTurn(ctx context.Context, sess agentproto.Session, opts agentproto.StartTurnOptions) (agentproto.Session, string, bool, error) {
	return s.steerAntigravityTurn(ctx, sess, opts)
}

// DriverForProfile resolves the effective ProviderDriver for prof.
// Remote profiles always route to DriverRemote; Antigravity profiles route to the dedicated
// DriverAntigravity unless a test explicitly injected a mock DriverACP (or acp.Driver with
// a custom TransportFactory) and no custom AntigravityConnFactory is configured.
func (s *Service) DriverForProfile(prof agentproto.ExecutionProfile) (ProviderDriver, bool) {
	norm := agentproto.NormalizeExecutionProfile(prof)
	if srvID := strings.TrimSpace(norm.ServerID); srvID != "" && !strings.EqualFold(srvID, "local") {
		return s.Driver(agentproto.DriverRemote)
	}
	if agentproto.EngineForProfile(norm) == agentproto.EngineAntigravity {
		if s.agy.rt.connFactory == nil {
			if acpDrv, ok := s.Driver(agentproto.DriverACP); ok {
				if custom, isACP := acpDrv.(CustomTransportACPDriver); !isACP || custom.HasCustomTransportFactory() {
					return acpDrv, true
				}
			}
		}
		if agyDrv, ok := s.Driver(DriverAntigravity); ok {
			return agyDrv, true
		}
	}
	return s.Driver(norm.Driver)
}
