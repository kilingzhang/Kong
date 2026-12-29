//go:build !ios && !android

package agentsvc

import (
	"context"
	"strings"
	"time"

	"kong/internal/agentproto"
)

// Who tells the user that a run needs them (docs/specs/workflows.md 7.3). A run
// that was started in a chat or that a Bot has wakes that chat, which tells
// them. Nobody would for a run of a schedule or a task, so Kong does: on the
// computer they use, and on the phone when they use none or do not answer.

// flowNotice is what the user was told of a run here.
type flowNotice struct {
	agentproto.FlowNotice
	phoneAt time.Time // when the phone is told, zero once it is or need not be
	sending bool
}

// flowNeedsUser reports whether a run stands still until the user does
// something. A run inside a node is paused with the run around it, which says
// so.
func flowNeedsUser(sum agentproto.FlowSummary) bool {
	paused := sum.State == agentproto.FlowPaused && sum.Owner.Kind != agentproto.FlowOwnerNode
	return sum.EndedAtMs == 0 && (sum.State == agentproto.FlowWaiting || paused)
}

// noticeFlow brings what the user was told of a run in line with how the run
// stands. tell says that it has something new for them.
func (s *Service) noticeFlow(sum agentproto.FlowSummary, tell bool) {
	desk := &s.sched.flows
	if !flowNeedsUser(sum) {
		desk.mu.Lock()
		told := desk.notices[sum.ID] != nil
		delete(desk.notices, sum.ID)
		desk.mu.Unlock()
		if told {
			s.sendFlowNotice(agentproto.FlowNotice{Flow: sum.ID, Clear: true})
		}
		return
	}
	if !tell || s.bots == nil {
		return
	}
	now := s.currentTime()
	n := &flowNotice{FlowNotice: agentproto.FlowNotice{
		Flow: sum.ID, Title: sum.Called(), Paused: sum.State == agentproto.FlowPaused, Says: s.flowQuestion(sum), AtMs: now.UnixMilli(),
	}}
	s.bots.mu.Lock()
	route := routeNotice(s.bots.presentLocked(now), func(p botPresence) bool {
		return p.Front.Subject == agentproto.Subject(agentproto.SubjectFlow, sum.ID)
	}, true)
	s.bots.mu.Unlock()
	if route.seen {
		return
	}
	n.ClientIDs = route.clients
	n.phoneAt = now.Add(route.delay)
	desk.mu.Lock()
	if desk.notices == nil {
		desk.notices = map[string]*flowNotice{}
	}
	desk.notices[sum.ID] = n
	desk.mu.Unlock()
	if len(route.clients) > 0 {
		s.sendFlowNotice(n.FlowNotice)
	}
	s.wakeBotEngine()
}

// flowQuestion is what a run asks about, for somebody who does not look at it:
// the sentence its agent left, or the question of a Workflow of the user's own.
// Kong's own words are in English here, and the apps have them.
func (s *Service) flowQuestion(sum agentproto.FlowSummary) string {
	if sum.State != agentproto.FlowWaiting || s.Flows() == nil {
		return ""
	}
	says := ""
	if f, err := s.Flows().Flow(sum.ID); err == nil {
		if d, ok := f.Decision(); ok {
			if says = d.Short; says == "" && d.Kind == agentproto.FlowDecideScript {
				says = d.Asks
			}
		}
	}
	return agentproto.TruncateRunes(strings.TrimSpace(says), maxBotNoticeRunes)
}

func (s *Service) sendFlowNotice(n agentproto.FlowNotice) {
	if s.callbacks.onFlowNotice != nil && !s.closed.Load() {
		s.callbacks.onFlowNotice(n)
	}
}

// sendDueFlowAlerts tells the phone of the runs that still need the user, and
// returns when to look again.
func (s *Service) sendDueFlowAlerts(now time.Time) (next time.Time) {
	next = now.Add(botEngineMaxSleep)
	desk, send := &s.sched.flows, s.callbacks.sendFlowAlert
	desk.mu.Lock()
	defer desk.mu.Unlock()
	for id, n := range desk.notices {
		switch {
		case n.phoneAt.IsZero() || n.sending:
			continue
		case send == nil || now.Sub(time.UnixMilli(n.AtMs)) > botPhoneDelay+botPhoneGiveUp:
			n.phoneAt = time.Time{}
			continue
		case n.phoneAt.After(now):
			if n.phoneAt.Before(next) {
				next = n.phoneAt
			}
			continue
		}
		n.sending = true
		m := s.bots
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			ctx, cancel := context.WithTimeout(m.ctx, botPhoneRetry/2)
			defer cancel()
			retry, err := send(ctx, n.FlowNotice)
			if err != nil {
				s.diagEvent("agent", "flows.alert_failed", map[string]any{"flow_id": id, "error": err.Error(), "retry": retry})
			}
			desk.mu.Lock()
			if n.sending, n.phoneAt = false, (time.Time{}); err != nil && retry {
				n.phoneAt = s.currentTime().Add(botPhoneRetry)
			}
			desk.mu.Unlock()
			s.wakeBotEngine()
		}()
	}
	return next
}
