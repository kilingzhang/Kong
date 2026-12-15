//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"kong/internal/agentproto"
	"kong/internal/transport/relay"
	"net/http"
	"strings"
)

// sendBotAlert tells the user's phones about a bot's message through the push
// relay. retry says a later try could still reach one.
func (s *Server) sendBotAlert(ctx context.Context, n agentproto.BotNotice) (retry bool, err error) {
	if s.transports.liveActivity == nil {
		return false, nil
	}
	return s.transports.liveActivity.sendBotAlert(ctx, n)
}

type botAlertJob struct {
	deviceID, relayURL, relayTok string
	req                          relay.APNSAlertRequest
}

func (p *liveActivityPusher) sendBotAlert(ctx context.Context, n agentproto.BotNotice) (retry bool, err error) {
	var jobs []botAlertJob
	p.mu.Lock()
	for _, rec := range p.devices {
		if rec.AlertToken == "" || p.closed {
			continue
		}
		text := n.Text
		if text == "" {
			text = stringsForLiveActivityLocale(rec.Locale).approvalLong
		}
		relayURL, relayTok := p.resolveRelayLocked(rec)
		jobs = append(jobs, botAlertJob{
			deviceID: rec.DeviceID, relayURL: strings.TrimSuffix(relayURL, "/live-activity") + "/alert", relayTok: relayTok,
			req: relay.APNSAlertRequest{
				Token: rec.AlertToken, Environment: rec.Environment, Title: n.Title, Body: text,
				Link: sessionDeepLink(rec.ServerID, n.ChatSessionID), CollapseID: n.BotID,
			},
		})
	}
	p.mu.Unlock()
	reached := false
	for _, job := range jobs {
		again, sendErr := p.postBotAlert(ctx, job)
		reached = reached || sendErr == nil
		retry = retry || again
		err = errors.Join(err, sendErr)
	}
	// Another round would ring the phones this one reached a second time.
	return retry && !reached, err
}

func (p *liveActivityPusher) postBotAlert(ctx context.Context, job botAlertJob) (retry bool, err error) {
	body, err := json.Marshal(job.req)
	if err != nil {
		return false, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, job.relayURL, bytes.NewReader(body))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")
	if job.relayTok != "" {
		req.Header.Set("Authorization", "Bearer "+job.relayTok)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return true, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var out relay.APNSResponse
	_ = json.Unmarshal(raw, &out)
	switch {
	case resp.StatusCode == http.StatusOK && out.OK:
		return false, nil
	case resp.StatusCode == http.StatusGone || out.Unregistered:
		p.evictDeadToken(job.deviceID, "alert", job.req.Token)
		return false, errors.New("the phone no longer takes alerts")
	}
	return relayMayRecover(resp.StatusCode), fmt.Errorf("the push relay answered %d %s", resp.StatusCode, out.Reason)
}
