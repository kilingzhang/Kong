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
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

var (
	ErrPairingRejected = errors.New("Kong server rejected the pairing request")
	ErrInvalidPairing  = errors.New("Invalid pairing code")
)

const (
	pairExchangeSingleTimeout = 4 * time.Second
	pairExchangeStagger       = 250 * time.Millisecond
)

// EncodePairingCode serializes a v2 multi-network pairing bundle as a kong://pair?b=... token.
func EncodePairingCode(b kongproto.PairingBundle) (string, error) {
	b.Version = 2
	b.HostID = strings.TrimSpace(b.HostID)
	b.Label = strings.TrimSpace(b.Label)
	b.Token = strings.TrimSpace(b.Token)
	b.IrohRelayURL = strings.TrimSpace(b.IrohRelayURL)
	if !ValidPairingSecret(b.Token) {
		return "", ErrInvalidPairing
	}
	if b.TLSFP != "" {
		normFP, ok := kongproto.NormalizeTLSFingerprint(b.TLSFP)
		if !ok {
			return "", ErrInvalidPairing
		}
		b.TLSFP = normFP
	}
	var clean []string
	for _, ep := range b.Endpoints {
		ep = strings.TrimSpace(ep)
		if ep == "" {
			continue
		}
		if err := kongproto.ValidateRemoteEndpoint(ep); err != nil {
			continue
		}
		clean = kongproto.AppendUniqueString(clean, ep)
	}
	if len(clean) == 0 {
		return "", ErrInvalidPairing
	}
	b.Endpoints = clean
	raw, err := json.Marshal(b)
	if err != nil {
		return "", err
	}
	return "kong://pair?b=" + base64.RawURLEncoding.EncodeToString(raw), nil
}

// ParsePairingCode parses either a kong://pair?b=... deep link or a bare base64url v2 bundle payload.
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
	if (b.Version != 1 && b.Version != 2) || !ValidPairingSecret(b.Token) {
		return kongproto.PairingBundle{}, ErrInvalidPairing
	}
	if b.Card != nil {
		nc := b.Card.Normalized()
		b.Card = &nc
		if b.HostID == "" {
			b.HostID = nc.HostID
		}
		if b.Label == "" {
			b.Label = nc.Label
		}
		if b.TLSFP == "" {
			b.TLSFP = nc.TLSFP
		}
		if b.IrohRelayURL == "" {
			b.IrohRelayURL = nc.Channels.P2P.RelayURL
		}
		if len(b.IrohDirectAddrs) == 0 && len(nc.Channels.P2P.DirectAddrs) > 0 {
			b.IrohDirectAddrs = append([]string(nil), nc.Channels.P2P.DirectAddrs...)
		}
		if len(b.Endpoints) == 0 {
			b.Endpoints = nc.AllEndpoints()
		}
	}
	b.HostID = strings.TrimSpace(b.HostID)
	b.Label = strings.TrimSpace(b.Label)
	b.Token = strings.TrimSpace(b.Token)
	b.IrohRelayURL = strings.TrimSpace(b.IrohRelayURL)
	if b.TLSFP != "" {
		normFP, ok := kongproto.NormalizeTLSFingerprint(b.TLSFP)
		if !ok {
			return kongproto.PairingBundle{}, ErrInvalidPairing
		}
		b.TLSFP = normFP
	}
	var clean []string
	for _, ep := range b.Endpoints {
		ep = strings.TrimSpace(ep)
		if ep == "" {
			continue
		}
		if err := kongproto.ValidateRemoteEndpoint(ep); err != nil {
			return kongproto.PairingBundle{}, ErrInvalidPairing
		}
		clean = kongproto.AppendUniqueString(clean, ep)
	}
	if len(clean) == 0 {
		return kongproto.PairingBundle{}, ErrInvalidPairing
	}
	b.Endpoints = clean
	if b.Label == "" {
		if u, err := url.Parse(clean[0]); err == nil && u.Hostname() != "" {
			b.Label = u.Hostname()
		} else {
			b.Label = "Kong Host"
		}
	}
	return b, nil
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

func postPairExchange(ctx context.Context, client *http.Client, endpoint string, body []byte, device *kongproto.PairingDeviceProof) (kongproto.PairExchangeResult, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(endpoint, "/")+"/api/pair/exchange", bytes.NewReader(body))
	if err != nil {
		return kongproto.PairExchangeResult{}, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if device != nil {
		proof := device.HeaderValue()
		if proof == "" {
			return kongproto.PairExchangeResult{}, 0, ErrPairingRejected
		}
		req.Header.Set(kongproto.PairingDeviceHeader, proof)
	}
	pairClient := *client
	pairClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := pairClient.Do(req)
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

func buildPairedHostRecord(ex kongproto.PairExchangeResult, fallbackHostID, fallbackLabel string, fallbackEPs []string, fallbackFP, fallbackIrohRelay string, fallbackIrohDirect ...string) kongproto.HostRecord {
	var cardCopy *kongproto.NodeCard
	if ex.Card.HostID != "" || len(ex.Card.AllEndpoints()) > 0 {
		nc := ex.Card.Normalized()
		cardCopy = &nc
	}
	hid := strings.TrimSpace(ex.Card.HostID)
	if hid == "" {
		hid = strings.TrimSpace(ex.Host.HostID)
	}
	if hid == "" {
		hid = strings.TrimSpace(fallbackHostID)
	}
	lbl := strings.TrimSpace(ex.Card.Label)
	if lbl == "" {
		lbl = strings.TrimSpace(ex.Host.Label)
	}
	if lbl == "" {
		lbl = strings.TrimSpace(fallbackLabel)
	}
	if lbl == "" {
		lbl = "Kong Host"
	}
	fp, _ := kongproto.NormalizeTLSFingerprint(ex.Card.TLSFP)
	if fp == "" {
		fp, _ = kongproto.NormalizeTLSFingerprint(ex.Host.TLSFingerprint)
	}
	if fp == "" {
		fp, _ = kongproto.NormalizeTLSFingerprint(fallbackFP)
	}
	irohRelay := strings.TrimSpace(ex.Card.Channels.P2P.RelayURL)
	if irohRelay == "" {
		irohRelay = strings.TrimSpace(ex.Host.IrohRelayURL)
	}
	if irohRelay == "" {
		irohRelay = strings.TrimSpace(fallbackIrohRelay)
	}
	irohDirect := kongproto.UniqueTrimmedStrings(append(append(append([]string(nil), ex.Card.Channels.P2P.DirectAddrs...), ex.Host.IrohDirectAddrs...), fallbackIrohDirect...))
	var eps []string
	var cardEPs []string
	if cardCopy != nil {
		cardEPs = cardCopy.AllEndpoints()
	}
	for _, rawEP := range append(append(cardEPs, ex.Host.Endpoints...), fallbackEPs...) {
		ep := strings.TrimSpace(rawEP)
		if ep == "" {
			continue
		}
		if err := kongproto.ValidateRemoteEndpoint(ep); err != nil {
			continue
		}
		eps = kongproto.AppendUniqueString(eps, ep)
	}
	tok := ex.AccessToken
	if tok == "" {
		tok = ex.Token
	}
	return kongproto.HostRecord{
		Card:            cardCopy,
		HostID:          hid,
		Label:           lbl,
		Endpoints:       kongproto.SortEndpointsByPreference(eps),
		TLSFingerprint:  fp,
		IrohRelayURL:    irohRelay,
		IrohDirectAddrs: irohDirect,
		Token:           tok,
		RelayURL:        strings.TrimSpace(ex.RelaySecret),
		Source:          "user",
	}
}

// ExchangePairingBundle dials the bundle's endpoints concurrently (250ms stagger) using the pinned SPKI fingerprint
// and exchanges the bundle token for a long-lived HostRecord containing the server's latest HostCard.
func ExchangePairingBundle(ctx context.Context, b kongproto.PairingBundle, clientLabel string, device *kongproto.PairingDeviceProof) (kongproto.HostRecord, error) {
	return exchangePairingBundleWithClient(ctx, b, clientLabel, device, nil)
}

func exchangePairingBundleWithClient(ctx context.Context, b kongproto.PairingBundle, clientLabel string, device *kongproto.PairingDeviceProof, customClient *http.Client) (kongproto.HostRecord, error) {
	if len(b.Endpoints) == 0 || !ValidPairingSecret(b.Token) {
		return kongproto.HostRecord{}, ErrInvalidPairing
	}
	body, err := json.Marshal(kongproto.PairExchangeInput{Token: b.Token, Label: strings.TrimSpace(clientLabel)})
	if err != nil {
		return kongproto.HostRecord{}, err
	}

	raceCtx, cancelRace := context.WithCancel(ctx)
	defer cancelRace()

	type attemptOutcome struct {
		res    kongproto.PairExchangeResult
		status int
		err    error
	}
	orderedEndpoints := kongproto.SortEndpointsByPreference(b.Endpoints)
	ch := make(chan attemptOutcome, len(orderedEndpoints))
	var wg sync.WaitGroup
	launched := 0
	doneCount := 0
	var lastErr error

	handleOutcome := func(out attemptOutcome) (kongproto.HostRecord, bool, error) {
		doneCount++
		if out.err == nil {
			cancelRace()
			return buildPairedHostRecord(out.res, b.HostID, b.Label, b.Endpoints, b.TLSFP, b.IrohRelayURL, b.IrohDirectAddrs...), true, nil
		}
		lastErr = out.err
		if out.status == http.StatusForbidden || errors.Is(out.err, ErrPairingRejected) {
			cancelRace()
			return kongproto.HostRecord{}, true, ErrPairingRejected
		}
		return kongproto.HostRecord{}, false, nil
	}

	for i, ep := range orderedEndpoints {
		if i > 0 {
			timer := time.NewTimer(pairExchangeStagger)
		waitNext:
			for {
				select {
				case <-raceCtx.Done():
					timer.Stop()
					goto collect
				case out := <-ch:
					if rec, done, rErr := handleOutcome(out); done {
						timer.Stop()
						return rec, rErr
					}
					timer.Stop()
					break waitNext
				case <-timer.C:
					break waitNext
				}
			}
		}
		if raceCtx.Err() != nil {
			break
		}
		launched++
		wg.Add(1)
		go func(targetEP string) {
			defer wg.Done()
			timeout := pairExchangeSingleTimeout
			if strings.HasPrefix(targetEP, "p2p://") {
				timeout = meshconn.IrohP2PDialTimeout
			}
			attCtx, cancelAtt := context.WithTimeout(raceCtx, timeout)
			defer cancelAtt()
			hc := customClient
			baseURL := targetEP
			if hc == nil {
				c, resolvedURL, cErr := HTTPClientForOptions(ClientOptions{
					Endpoint:        targetEP,
					TLSFingerprint:  b.TLSFP,
					IrohRelayURL:    b.IrohRelayURL,
					IrohDirectAddrs: b.IrohDirectAddrs,
				}, timeout)
				if cErr != nil {
					ch <- attemptOutcome{err: cErr}
					return
				}
				if tr, ok := c.Transport.(*http.Transport); ok && tr != nil {
					defer tr.CloseIdleConnections()
				}
				hc = c
				baseURL = resolvedURL
			}
			res, status, pErr := postPairExchange(attCtx, hc, baseURL, body, device)
			ch <- attemptOutcome{res: res, status: status, err: pErr}
		}(ep)
	}

collect:
	for doneCount < launched {
		select {
		case out := <-ch:
			if rec, done, rErr := handleOutcome(out); done {
				return rec, rErr
			}
		case <-raceCtx.Done():
			if lastErr == nil {
				lastErr = raceCtx.Err()
			}
			if lastErr == nil {
				lastErr = ErrPairingRejected
			}
			return kongproto.HostRecord{}, lastErr
		}
	}
	wg.Wait()
	if lastErr == nil {
		lastErr = ErrPairingRejected
	}
	return kongproto.HostRecord{}, lastErr
}

// ExchangePairingPIN exchanges a 6-digit pairing PIN over a discovered/known endpoint with optional TLS SPKI pinning.
func ExchangePairingPIN(ctx context.Context, endpoint, tlsFingerprint, pin, clientLabel string, device *kongproto.PairingDeviceProof) (kongproto.HostRecord, error) {
	return exchangePairingPINWithClient(ctx, endpoint, tlsFingerprint, pin, clientLabel, device, nil)
}

func exchangePairingPINWithClient(ctx context.Context, endpoint, tlsFingerprint, pin, clientLabel string, device *kongproto.PairingDeviceProof, customClient *http.Client) (kongproto.HostRecord, error) {
	ep := strings.TrimSpace(endpoint)
	if err := kongproto.ValidateRemoteEndpoint(ep); err != nil {
		return kongproto.HostRecord{}, err
	}
	pin = strings.TrimSpace(pin)
	if !ValidPairingPIN(pin) {
		return kongproto.HostRecord{}, ErrPairingRejected
	}
	normFP, _ := kongproto.NormalizeTLSFingerprint(tlsFingerprint)

	body, err := json.Marshal(kongproto.PairExchangeInput{PIN: pin, Label: strings.TrimSpace(clientLabel)})
	if err != nil {
		return kongproto.HostRecord{}, err
	}

	attCtx, cancel := context.WithTimeout(ctx, pairExchangeSingleTimeout)
	defer cancel()
	hc := customClient
	baseURL := ep
	if hc == nil {
		c, resolvedURL, cErr := HTTPClientForOptions(ClientOptions{
			Endpoint:       ep,
			TLSFingerprint: normFP,
		}, pairExchangeSingleTimeout)
		if cErr != nil {
			return kongproto.HostRecord{}, cErr
		}
		if tr, ok := c.Transport.(*http.Transport); ok && tr != nil {
			defer tr.CloseIdleConnections()
		}
		hc = c
		baseURL = resolvedURL
	}
	res, _, err := postPairExchange(attCtx, hc, baseURL, body, device)
	if err != nil {
		return kongproto.HostRecord{}, err
	}
	return buildPairedHostRecord(res, "", "", []string{ep}, normFP, ""), nil
}

func ExecuteHostsPairInput(ctx context.Context, in kongproto.HostsPairInput, defaultLabel string) (kongproto.HostRecord, error) {
	clientLabel := strings.TrimSpace(in.Label)
	if clientLabel == "" {
		clientLabel = strings.TrimSpace(defaultLabel)
	}
	if clientLabel == "" {
		clientLabel = "Kong"
	}
	var (
		rec kongproto.HostRecord
		err error
	)
	if strings.TrimSpace(in.Code) != "" {
		bundle, parseErr := ParsePairingCode(in.Code)
		if parseErr != nil {
			return kongproto.HostRecord{}, parseErr
		}
		rec, err = ExchangePairingBundle(ctx, bundle, clientLabel, in.Device)
	} else {
		rec, err = ExchangePairingPIN(ctx, in.Endpoint, in.TLSFingerprint, in.PIN, clientLabel, in.Device)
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
		rec.TransportSelections = kongproto.NormalizeTransportSelections(in.TransportSelections)
		if len(rec.TransportSelections) > 0 {
			rec.Endpoints = kongproto.EndpointsForTransports(rec.Endpoints, rec.TransportSelections)
		}
	}
	return rec, nil
}

// ProbeEndpointPing performs a lightweight GET /api/ping over an HTTP/HTTPS
// endpoint (without WebSocket upgrade or server.bootstrap) and returns RTT ms.
func ProbeEndpointPing(ctx context.Context, opts ClientOptions) (int64, error) {
	timeout := 3 * time.Second
	if dl, ok := ctx.Deadline(); ok {
		if rem := time.Until(dl); rem > 0 && rem < timeout {
			timeout = rem
		}
	}
	hc, baseURL, err := HTTPClientForOptions(opts, timeout)
	if err != nil {
		return 0, err
	}
	if tr, ok := hc.Transport.(*http.Transport); ok && tr != nil {
		defer tr.CloseIdleConnections()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/api/ping", nil)
	if err != nil {
		return 0, err
	}
	if tok := strings.TrimSpace(opts.BearerToken); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	start := time.Now()
	resp, err := hc.Do(req)
	if err != nil {
		return 0, err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, errors.New("ping status " + resp.Status)
	}
	ms := time.Since(start).Milliseconds()
	if ms < 1 {
		ms = 1
	}
	return ms, nil
}
