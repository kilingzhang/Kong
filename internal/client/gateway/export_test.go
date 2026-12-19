package gateway

import "time"

// IngressAlternatives exposes the computers the phone may move to, for the
// package's tests.
func (g *Manager) IngressAlternatives(currentID string, now time.Time) []BootstrapGateway {
	return g.ingressAlternatives(currentID, now)
}
