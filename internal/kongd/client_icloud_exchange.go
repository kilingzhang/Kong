package kongd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// ExchangeICloudCredentialGrant asks a remote Kong host over LAN, Tailscale, or
// Iroh P2P to verify this device's signed CloudKit credential request and return
// the HPKE-encrypted grant JSON directly in the HTTP response.
func ExchangeICloudCredentialGrant(
	ctx context.Context,
	endpoints []string,
	tlsFingerprint string,
	irohRelayURL string,
	requesterHostID string,
	targetHostID string,
	requesterLabel string,
) (string, error) {
	return exchangeICloudCredentialGrantWithClient(
		ctx,
		endpoints,
		tlsFingerprint,
		irohRelayURL,
		requesterHostID,
		targetHostID,
		requesterLabel,
		nil,
	)
}

func exchangeICloudCredentialGrantWithClient(
	ctx context.Context,
	endpoints []string,
	tlsFingerprint string,
	irohRelayURL string,
	requesterHostID string,
	targetHostID string,
	requesterLabel string,
	customClient *http.Client,
) (string, error) {
	requesterHostID = strings.TrimSpace(requesterHostID)
	targetHostID = strings.TrimSpace(targetHostID)
	requesterLabel = strings.TrimSpace(requesterLabel)
	if requesterHostID == "" || targetHostID == "" {
		return "", errors.New("missing requester or target host id")
	}

	var dialable []string
	for _, raw := range SortEndpointsByPreference(endpoints) {
		ep := strings.TrimSpace(raw)
		if ep == "" {
			continue
		}
		switch TransportForEndpoint(ep) {
		case "lan", "tailscale", "https", "p2p":
			dialable = appendUniqueString(dialable, ep)
		}
	}
	if len(dialable) == 0 {
		return "", errors.New("no direct endpoints available for iCloud credential exchange")
	}

	body, err := json.Marshal(struct {
		RequesterHostID string `json:"requester_host_id"`
		TargetHostID    string `json:"target_host_id"`
		RequesterLabel  string `json:"requester_label,omitempty"`
	}{
		RequesterHostID: requesterHostID,
		TargetHostID:    targetHostID,
		RequesterLabel:  requesterLabel,
	})
	if err != nil {
		return "", err
	}

	raceCtx, cancelRace := context.WithCancel(ctx)
	defer cancelRace()

	type attemptOutcome struct {
		grantJSON string
		err       error
	}
	ch := make(chan attemptOutcome, len(dialable))
	earlyNext := make(chan struct{}, len(dialable))
	var wg sync.WaitGroup

	for i, ep := range dialable {
		if i > 0 {
			timer := time.NewTimer(250 * time.Millisecond)
			select {
			case <-raceCtx.Done():
				timer.Stop()
				goto collect
			case <-earlyNext:
				timer.Stop()
			case <-timer.C:
			}
		}
		if raceCtx.Err() != nil {
			break
		}
		wg.Add(1)
		go func(targetEP string) {
			defer wg.Done()
			timeout := 8 * time.Second
			if strings.HasPrefix(targetEP, "p2p://") {
				timeout = IrohP2PDialTimeout
			}
			attCtx, cancelAtt := context.WithTimeout(raceCtx, timeout)
			defer cancelAtt()

			hc := customClient
			baseURL := targetEP
			if hc == nil {
				c, resolvedURL, cErr := HTTPClientForOptions(ClientOptions{
					Endpoint:       targetEP,
					TLSFingerprint: tlsFingerprint,
					IrohRelayURL:   irohRelayURL,
				}, timeout)
				if cErr != nil {
					ch <- attemptOutcome{err: cErr}
					select {
					case earlyNext <- struct{}{}:
					default:
					}
					return
				}
				if tr, ok := c.Transport.(*http.Transport); ok && tr != nil {
					defer tr.CloseIdleConnections()
				}
				hc = c
				baseURL = resolvedURL
			}
			grantJSON, pErr := postICloudExchange(attCtx, hc, baseURL, body)
			ch <- attemptOutcome{grantJSON: grantJSON, err: pErr}
			if pErr != nil {
				select {
				case earlyNext <- struct{}{}:
				default:
				}
			}
		}(ep)
	}

collect:
	go func() {
		wg.Wait()
		close(ch)
	}()

	var lastErr error
	for res := range ch {
		if res.err == nil && strings.TrimSpace(res.grantJSON) != "" {
			cancelRace()
			return res.grantJSON, nil
		}
		if res.err != nil {
			lastErr = res.err
		}
	}
	if lastErr == nil {
		lastErr = errors.New("iCloud direct credential exchange returned empty grant")
	}
	return "", lastErr
}

func postICloudExchange(ctx context.Context, hc *http.Client, baseURL string, body []byte) (string, error) {
	urlStr := strings.TrimRight(baseURL, "/") + "/api/icloud/exchange"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, urlStr, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 32*1024))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("icloud exchange HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var out struct {
		GrantJSON string `json:"grant_json"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", err
	}
	if strings.TrimSpace(out.GrantJSON) == "" {
		return "", errors.New("empty grant_json")
	}
	return out.GrantJSON, nil
}
