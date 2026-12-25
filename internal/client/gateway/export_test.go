package gateway

import (
	"context"
	"encoding/json"
	"time"

	"kong/internal/kongrpc"
	"kong/internal/transport/meshconn"
)

// IngressAlternatives exposes the computers the phone may move to, for the
// package's tests.
func (g *Manager) IngressAlternatives(currentID string, now time.Time) []BootstrapGateway {
	return g.ingressAlternatives(currentID, now)
}

// OpenIngressSession opens the phone's session with the computer gw on link.
func (g *Manager) OpenIngressSession(ctx context.Context, store *BootstrapGatewayStore, gw BootstrapGateway, link meshconn.Link) (*kongrpc.Client, error) {
	key, _ := bootstrapGatewayKey(gw)
	m := newMobileIngress(g, store, gw, func(context.Context) string { return "phone" })
	cli, _, err := m.open(ctx, gw, key, link)
	return cli, err
}

// QualifyReply exposes how the reply of a server is read.
func (g *Manager) QualifyReply(serverID string, raw json.RawMessage) json.RawMessage {
	return g.qualifyReply(serverID, raw)
}
