package kongd

import "kong/internal/kongproto"

func (p *pairingService) create(card kongproto.HostCard) (kongproto.PairingInfo, error) {
	return p.createWithNodeCard(card, nil)
}

func (p *pairingService) exchange(secret, label string) (string, error) {
	tok, _, _, err := p.exchangeSummary(secret, label, nil)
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
