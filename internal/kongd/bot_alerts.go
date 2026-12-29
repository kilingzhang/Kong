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
	"kong/locales"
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

// sendFlowAlert tells the user's phones that a run needs them. The relay takes
// links to chats only, so the phone finds the run by the ID its alerts are
// gathered under (flowAlertLink).
func (s *Server) sendFlowAlert(ctx context.Context, n agentproto.FlowNotice) (retry bool, err error) {
	if s.transports.liveActivity == nil {
		return false, nil
	}
	return s.transports.liveActivity.alertPhones(ctx, func(rec *liveActivityDeviceRecord) relay.APNSAlertRequest {
		return relay.APNSAlertRequest{Title: n.Title, Body: locales.In(rec.Locale).FlowNotice(n.Paused, n.Says), CollapseID: n.Flow}
	})
}

func (p *liveActivityPusher) sendBotAlert(ctx context.Context, n agentproto.BotNotice) (retry bool, err error) {
	return p.alertPhones(ctx, func(rec *liveActivityDeviceRecord) relay.APNSAlertRequest {
		text := n.Text
		if text == "" {
			text = stringsForLiveActivityLocale(rec.Locale).approvalLong
		}
		return relay.APNSAlertRequest{Title: n.Title, Body: text, Link: sessionDeepLink(rec.ServerID, n.ChatSessionID), CollapseID: n.BotID}
	})
}

type phoneAlertJob struct {
	deviceID, relayURL, relayTok string
	req                          relay.APNSAlertRequest
}

// alertPhones sends every phone that takes alerts what alert makes for it.
func (p *liveActivityPusher) alertPhones(ctx context.Context, alert func(rec *liveActivityDeviceRecord) relay.APNSAlertRequest) (retry bool, err error) {
	var jobs []phoneAlertJob
	p.mu.Lock()
	for _, rec := range p.devices {
		if rec.AlertToken == "" || p.closed {
			continue
		}
		relayURL, relayTok := p.resolveRelayLocked(rec)
		job := phoneAlertJob{
			deviceID: rec.DeviceID, relayURL: strings.TrimSuffix(relayURL, "/live-activity") + "/alert", relayTok: relayTok, req: alert(rec),
		}
		job.req.Token, job.req.Environment = rec.AlertToken, rec.Environment
		jobs = append(jobs, job)
	}
	p.mu.Unlock()
	reached := false
	for _, job := range jobs {
		again, sendErr := p.postAlert(ctx, job)
		reached = reached || sendErr == nil
		retry = retry || again
		err = errors.Join(err, sendErr)
	}
	// Another round would ring the phones this one reached a second time.
	return retry && !reached, err
}

func (p *liveActivityPusher) postAlert(ctx context.Context, job phoneAlertJob) (retry bool, err error) {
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
