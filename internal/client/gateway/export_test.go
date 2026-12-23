package gateway

import (
	"encoding/json"
	"time"
)

// IngressAlternatives exposes the computers the phone may move to, for the
// package's tests.
func (g *Manager) IngressAlternatives(currentID string, now time.Time) []BootstrapGateway {
	return g.ingressAlternatives(currentID, now)
}

// QualifyReply exposes how the reply of a server is read.
func (g *Manager) QualifyReply(serverID string, raw json.RawMessage) json.RawMessage {
	return g.qualifyReply(serverID, raw)
}
