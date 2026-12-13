package kongrpc

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"kong/internal/kongproto"
	"kong/internal/transport/meshconn"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var (
	ErrPairingRejected     = errors.New("Kong server rejected the pairing request")
	ErrInvalidPairing      = errors.New("Invalid pairing code")
	ErrAutoPairUnsupported = errors.New("the host does not support automatic pairing")
)

const (
	// PairingBundleVersion is the pairing code format: the card names the
	// device key and the roads to it.
	PairingBundleVersion = 3
	// pairExchangeTimeout covers bringing up a link to a device first seen in
	// a pairing code or discovery: endpoint start, relay connect on a slow
	// cellular network, and the QUIC handshake.
	pairExchangeTimeout = 25 * time.Second
)

// LinkResolver returns the link to a device for one exchange, and a release
// to call once the exchange is done.
type LinkResolver func(ctx context.Context, dev meshconn.Device) (meshconn.Link, func(), error)

// ClientLinkResolver resolves links on the app's client endpoint.
func ClientLinkResolver(ctx context.Context, dev meshconn.Device) (meshconn.Link, func(), error) {
	l, err := meshconn.ClientLink(ctx, dev)
	if err != nil {
		return nil, nil, err
	}
	return l, func() { meshconn.ReleaseClientLink(dev.Key) }, nil
}

// pairingCard is the part of a card a pairing code carries: identity and
// roads. A card without a device key cannot be paired with.
func pairingCard(c kongproto.NodeCard) (kongproto.NodeCard, bool) {
	nc := c.Normalized()
	if nc.DeviceKey() == "" {
		return kongproto.NodeCard{}, false
	}
	return kongproto.NodeCard{
		Version:  nc.Version,
		HostID:   nc.HostID,
		Label:    nc.Label,
		Platform: nc.Platform,
		Channels: nc.Channels,
	}, true
}

// EncodePairingCode serializes a pairing bundle as a kong://pair?b=... token.
func EncodePairingCode(b kongproto.PairingBundle) (string, error) {
	b.Version = PairingBundleVersion
	b.HostID = strings.TrimSpace(b.HostID)
	b.Label = strings.TrimSpace(b.Label)
	b.Token = strings.TrimSpace(b.Token)
	b.Purpose = strings.TrimSpace(b.Purpose)
	if !ValidPairingSecret(b.Token) || b.Card == nil {
		return "", ErrInvalidPairing
	}
	card, ok := pairingCard(*b.Card)
	if !ok {
		return "", ErrInvalidPairing
	}
	b.Card = &card
	raw, err := json.Marshal(b)
	if err != nil {
		return "", err
	}
	return "kong://pair?b=" + base64.RawURLEncoding.EncodeToString(raw), nil
}

// ParsePairingCode parses either a kong://pair?b=... deep link or a bare base64url bundle payload.
func ParsePairingCode(raw string) (kongproto.PairingBundle, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return kongproto.PairingBundle{}, ErrInvalidPairing
	}
	payload := s
	if strings.HasPrefix(strings.ToLower(s), "kong://") {
		u, err := url.Parse(s)
		if err != nil || !strings.EqualFold(u.Host, "pair") {
			return kongproto.PairingBundle{}, ErrInvalidPairing
		}
		payload = strings.TrimSpace(u.Query().Get("b"))
		if payload == "" {
			return kongproto.PairingBundle{}, ErrInvalidPairing
		}
	}

	rawJSON, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(payload, "="))
	if err != nil {
		rawJSON, err = base64.URLEncoding.DecodeString(payload)
		if err != nil {
			return kongproto.PairingBundle{}, ErrInvalidPairing
		}
	}

	var b kongproto.PairingBundle
	if err := json.Unmarshal(rawJSON, &b); err != nil {
		return kongproto.PairingBundle{}, ErrInvalidPairing
	}
	if b.Version != PairingBundleVersion || !ValidPairingSecret(b.Token) || b.Card == nil {
		return kongproto.PairingBundle{}, ErrInvalidPairing
	}
	card, ok := pairingCard(*b.Card)
	if !ok {
		return kongproto.PairingBundle{}, ErrInvalidPairing
	}
	b.Card = &card
	b.HostID = firstNonEmpty(strings.TrimSpace(b.HostID), card.HostID)
	b.Label = firstNonEmpty(strings.TrimSpace(b.Label), card.Label, "Kong Host")
	b.Token = strings.TrimSpace(b.Token)
	b.Purpose = strings.TrimSpace(b.Purpose)
	return b, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}

func ValidPairingSecret(secret string) bool {
	if len(secret) != 64 {
		return false
	}
	_, err := hex.DecodeString(secret)
	return err == nil
}

func ValidPairingPIN(pin string) bool {
	if len(pin) != 6 {
		return false
	}
	for i := 0; i < len(pin); i++ {
		if pin[i] < '0' || pin[i] > '9' {
			return false
		}
	}
	return true
}

// postPairRequest posts a pairing request over the device's link.
func postPairRequest(ctx context.Context, link meshconn.Link, path string, body []byte, bearerToken string, device *kongproto.PairingDeviceProof) (kongproto.PairExchangeResult, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost"+path, bytes.NewReader(body))
	if err != nil {
		return kongproto.PairExchangeResult{}, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if tok := strings.TrimSpace(bearerToken); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	if device != nil {
		proof := device.HeaderValue()
		if proof == "" {
			return kongproto.PairExchangeResult{}, 0, ErrPairingRejected
		}
		req.Header.Set(kongproto.PairingDeviceHeader, proof)
	}
	tr := &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return link.OpenStream(ctx, kongproto.LaneInteractive)
		},
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{
		Transport:     tr,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		return kongproto.PairExchangeResult{}, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return kongproto.PairExchangeResult{}, resp.StatusCode, ErrPairingRejected
	}
	var out kongproto.PairExchangeResult
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&out); err != nil {
		return kongproto.PairExchangeResult{}, resp.StatusCode, ErrPairingRejected
	}
	if out.AccessToken == "" && out.Token != "" {
		out.AccessToken = out.Token
	}
	if out.Token == "" && out.AccessToken != "" {
		out.Token = out.AccessToken
	}
	if !ValidPairingSecret(out.AccessToken) {
		return kongproto.PairExchangeResult{}, resp.StatusCode, ErrPairingRejected
	}
	return out, resp.StatusCode, nil
}

func postPairExchange(ctx context.Context, link meshconn.Link, body []byte, device *kongproto.PairingDeviceProof) (kongproto.PairExchangeResult, int, error) {
	return postPairRequest(ctx, link, "/api/pair/exchange", body, "", device)
}

// exchangeWithDevice runs one pairing exchange with the device a card
// introduces and returns the paired record.
func exchangeWithDevice(ctx context.Context, target kongproto.NodeCard, in kongproto.PairExchangeInput, device *kongproto.PairingDeviceProof, links LinkResolver) (kongproto.HostRecord, error) {
	dev, ok := meshconn.DeviceFromCard(target)
	if !ok {
		return kongproto.HostRecord{}, ErrInvalidPairing
	}
	body, err := json.Marshal(in)
	if err != nil {
		return kongproto.HostRecord{}, err
	}
	if links == nil {
		links = ClientLinkResolver
	}
	ctx, cancel := context.WithTimeout(ctx, pairExchangeTimeout)
	defer cancel()
	link, release, err := links(ctx, dev)
	if err != nil {
		return kongproto.HostRecord{}, err
	}
	defer release()
	res, status, err := postPairExchange(ctx, link, body, device)
	if err != nil {
		if status == http.StatusForbidden {
			return kongproto.HostRecord{}, ErrPairingRejected
		}
		return kongproto.HostRecord{}, err
	}
	return buildPairedHostRecord(res, target), nil
}

// buildPairedHostRecord makes the record of a paired device from the card it
// returned, falling back to the card it was introduced by.
func buildPairedHostRecord(ex kongproto.PairExchangeResult, introduced kongproto.NodeCard) kongproto.HostRecord {
	card := ex.Card.Normalized()
	if key := introduced.DeviceKey(); card.DeviceKey() != key {
		// The link proved the introduced key; the record keeps it.
		card.Channels = introduced.Channels
		card = card.Normalized()
	}
	card.HostID = firstNonEmpty(card.HostID, introduced.HostID)
	card.Label = firstNonEmpty(card.Label, introduced.Label, "Kong Host")
	tok := firstNonEmpty(ex.AccessToken, ex.Token)
	return kongproto.HostRecord{
		Card:            &card,
		HostID:          card.HostID,
		Label:           card.Label,
		Endpoints:       []string{kongproto.FormatIrohP2PEndpoint(card.DeviceKey())},
		IrohRelayURLs:   append([]string(nil), card.Channels.P2P.RelayURLs...),
		IrohDirectAddrs: append([]string(nil), card.Channels.P2P.DirectAddrs...),
		Token:           tok,
		Source:          "user",
	}
}

// ExchangePairingBundle exchanges a pairing code's token with the device it
// names, over the app's client link, for a long-lived record of that device.
func ExchangePairingBundle(ctx context.Context, b kongproto.PairingBundle, clientLabel string, device *kongproto.PairingDeviceProof) (kongproto.HostRecord, error) {
	return exchangePairingBundle(ctx, b, clientLabel, device, ClientLinkResolver)
}

func exchangePairingBundle(ctx context.Context, b kongproto.PairingBundle, clientLabel string, device *kongproto.PairingDeviceProof, links LinkResolver) (kongproto.HostRecord, error) {
	if b.Card == nil || !ValidPairingSecret(b.Token) {
		return kongproto.HostRecord{}, ErrInvalidPairing
	}
	target := *b.Card
	target.HostID = firstNonEmpty(target.HostID, b.HostID)
	target.Label = firstNonEmpty(target.Label, b.Label)
	return exchangeWithDevice(ctx, target, kongproto.PairExchangeInput{Token: b.Token, Label: strings.TrimSpace(clientLabel)}, device, links)
}

// ExchangePairingPIN exchanges a 6-digit pairing PIN with a discovered or
// known device, over the app's client link.
func ExchangePairingPIN(ctx context.Context, target kongproto.NodeCard, pin, clientLabel string, device *kongproto.PairingDeviceProof) (kongproto.HostRecord, error) {
	return exchangePairingPIN(ctx, target, pin, clientLabel, device, ClientLinkResolver)
}

func exchangePairingPIN(ctx context.Context, target kongproto.NodeCard, pin, clientLabel string, device *kongproto.PairingDeviceProof, links LinkResolver) (kongproto.HostRecord, error) {
	pin = strings.TrimSpace(pin)
	if !ValidPairingPIN(pin) {
		return kongproto.HostRecord{}, ErrPairingRejected
	}
	return exchangeWithDevice(ctx, target, kongproto.PairExchangeInput{PIN: pin, Label: strings.TrimSpace(clientLabel)}, device, links)
}

// AutoPairRemoteDesktop asks a host for a desktop credential over its own
// device link. The host pairs without a PIN only for a caller that already
// holds a credential there: bearerToken is that credential, and the new one
// holds no more than it. Without one the host refuses with
// ErrPairingRejected and the device pairs by code or PIN instead. device
// lets a previously paired device identify itself so repeated requests
// replace its own earlier credential.
func AutoPairRemoteDesktop(ctx context.Context, target kongproto.NodeCard, clientLabel, bearerToken string, device *kongproto.PairingDeviceProof, links ...LinkResolver) (kongproto.HostRecord, error) {
	resolve := ClientLinkResolver
	if len(links) > 0 && links[0] != nil {
		resolve = links[0]
	}
	dev, ok := meshconn.DeviceFromCard(target)
	if !ok {
		return kongproto.HostRecord{}, ErrInvalidPairing
	}
	body, err := json.Marshal(kongproto.PairExchangeInput{Label: strings.TrimSpace(clientLabel)})
	if err != nil {
		return kongproto.HostRecord{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, pairExchangeTimeout)
	defer cancel()
	link, release, err := resolve(ctx, dev)
	if err != nil {
		return kongproto.HostRecord{}, err
	}
	defer release()
	res, status, err := postPairRequest(ctx, link, "/api/pair/auto", body, bearerToken, device)
	if err != nil {
		switch status {
		case http.StatusNotFound, http.StatusMethodNotAllowed:
			return kongproto.HostRecord{}, ErrAutoPairUnsupported
		case http.StatusForbidden:
			return kongproto.HostRecord{}, ErrPairingRejected
		}
		return kongproto.HostRecord{}, err
	}
	return buildPairedHostRecord(res, target), nil
}

// ExecuteHostsPairInput pairs a server with another device, reaching it on
// links (the server's own link manager).
func ExecuteHostsPairInput(ctx context.Context, in kongproto.HostsPairInput, defaultLabel string, links LinkResolver) (kongproto.HostRecord, error) {
	clientLabel := firstNonEmpty(in.Label, defaultLabel, "Kong")
	var (
		rec kongproto.HostRecord
		err error
	)
	if strings.TrimSpace(in.Code) != "" {
		bundle, parseErr := ParsePairingCode(in.Code)
		if parseErr != nil {
			return kongproto.HostRecord{}, parseErr
		}
		rec, err = exchangePairingBundle(ctx, bundle, clientLabel, in.Device, links)
	} else {
		if in.Card == nil {
			return kongproto.HostRecord{}, ErrInvalidPairing
		}
		rec, err = exchangePairingPIN(ctx, *in.Card, in.PIN, clientLabel, in.Device, links)
	}
	if err != nil {
		return kongproto.HostRecord{}, err
	}
	return applyHostsPairMetadata(rec, in)
}

func applyHostsPairMetadata(rec kongproto.HostRecord, in kongproto.HostsPairInput) (kongproto.HostRecord, error) {
	targetHostID := strings.TrimSpace(in.HostID)
	returnedHostID := strings.TrimSpace(rec.HostID)
	if targetHostID != "" {
		if returnedHostID != "" && returnedHostID != targetHostID {
			return kongproto.HostRecord{}, errors.New("paired host identity does not match the discovered device")
		}
		rec.HostID = targetHostID
	}
	if in.RegistryManaged {
		rec.RegistryManaged = true
		rec.Source = kongproto.NormalizeDiscoverySource(in.Source)
	}
	return rec, nil
}
