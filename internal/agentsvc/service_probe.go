//go:build !ios && !android

package agentsvc

import (
	"context"

	"kong/internal/resourcediag"
)

// ServiceProbeState is the result of checking a provider process tree for
// user-visible listeners. Unknown means the probe could not complete and the
// provider must be treated as if a service might still be running.
type ServiceProbeState int

const (
	ServiceProbeNone ServiceProbeState = iota
	ServiceProbeFound
	ServiceProbeUnknown
)

// ProviderServiceOwner is implemented by provider sessions whose Close tears
// down a local process tree. Restart and provider-switch paths consult it so a
// model or agent change cannot terminate a dev server that the old process
// still owns.
type ProviderServiceOwner interface {
	OwnsProviderService() bool
}

// providerSessionOwnsService reports whether a live provider session still
// owns a user listener. Sessions that cannot probe locally (for example a
// remote host binding) are treated as having no local service.
func providerSessionOwnsService(ps ProviderSession) bool {
	owner, ok := ps.(ProviderServiceOwner)
	return ok && owner.OwnsProviderService()
}

// ProbeProviderService checks rootPID's descendants for TCP listeners. Direct
// children count because a user-configured MCP server may listen there.
func ProbeProviderService(ctx context.Context, rootPID int) ServiceProbeState {
	if ctx == nil {
		ctx = context.Background()
	}
	pids, known := resourcediag.ProbeListeningDescendantPIDs(ctx, rootPID, 1)
	return serviceProbeStateFromResult(pids, known)
}

func serviceProbeStateFromResult(pids []int, known bool) ServiceProbeState {
	if len(pids) > 0 {
		return ServiceProbeFound
	}
	if !known {
		return ServiceProbeUnknown
	}
	return ServiceProbeNone
}
