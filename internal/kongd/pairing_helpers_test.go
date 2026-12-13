package kongd

import (
	"strings"

	"kong/internal/kongproto"
)

// testPairingCard is a card a server can pair under: a label and a device
// key.
func testPairingCard(label string) kongproto.NodeCard {
	return kongproto.NodeCard{
		Version:  kongproto.NodeCardVersion,
		Label:    label,
		Channels: kongproto.NodeChannelManifest{P2P: kongproto.P2PChannelInfo{EndpointID: strings.Repeat("7e", 32)}},
	}
}

func (p *pairingService) exchange(secret, label string) (string, error) {
	tok, _, _, err := p.exchangeSummary(secret, label, nil, "")
	return tok, err
}

func (p *pairingService) authenticateInfo(token string) (pairedCredential, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if token == "" || p.loadErr != nil {
		return pairedCredential{}, false
	}
	cred, ok := p.credentials[secretHash(token)]
	return cred, ok && cred.ID != ""
}

func (p *pairingService) authenticate(token string) string {
	cred, ok := p.authenticateInfo(token)
	if !ok {
		return ""
	}
	return cred.ID
}
