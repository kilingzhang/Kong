//go:build !ios && !android

package agentsvc

import (
	"errors"
	"slices"
	"testing"
	"time"

	"kong/internal/agentproto"
)

// TestARunWithoutAChatTellsTheUser: a run of a schedule or a task that needs
// the user says so on the desktop they use and, when they do not answer, on the
// phone; at once on the phone when they are at no desktop. The answer takes it
// back, and nobody is told of a run they are looking at, of what they did
// themselves, or of one whose chat tells them.
func TestARunWithoutAChatTellsTheUser(t *testing.T) {
	env := newBotEnvAt(t, t.TempDir(), "")
	s := env.svc
	kong, you := agentproto.IssueAuthor{Kind: agentproto.IssueByKong}, agentproto.IssueAuthor{Kind: agentproto.IssueByPerson}
	seq := int64(0)
	stands := func(id, owner, state, record string, by agentproto.IssueAuthor) {
		seq++
		sum := agentproto.FlowSummary{ID: id, Name: "Small fix", State: state, StartedAtMs: 1, LastSeq: seq, Asks: "Is it right?",
			Owner: agentproto.FlowOwner{Kind: owner, ID: "o-1", Title: "Nightly check"}}
		if state == agentproto.FlowOver {
			sum.EndedAtMs = 9
		}
		s.flowHasNews(sum, []agentproto.FlowRecord{{Kind: record, By: by}})
	}
	quiet := func(what string, notices, alerts int) {
		t.Helper()
		time.Sleep(40 * time.Millisecond)
		if n, a := env.toldOfFlows(); len(n) != notices || len(a) != alerts {
			t.Fatalf("%s: %d notices and %d alerts, want %d and %d: %+v %+v", what, len(n), len(a), notices, alerts, n, a)
		}
	}
	told := func(what string, notices, alerts int) (n agentproto.FlowNotice) {
		t.Helper()
		botWait(t, what, func() bool { n, a := env.toldOfFlows(); return len(n) == notices && len(a) == alerts })
		all, _ := env.toldOfFlows()
		return all[len(all)-1]
	}
	due := func(d time.Duration) { env.clock.Advance(d); s.sendDueFlowAlerts(env.clock.Now()) }

	// At a desktop: that one says it, and the phone three minutes later.
	s.SetBotPresence(desktop("mac", nil))
	stands("flow_1", agentproto.FlowOwnerSchedule, agentproto.FlowRunning, agentproto.FlowRecordStart, kong)
	stands("flow_1", agentproto.FlowOwnerSchedule, agentproto.FlowWaiting, agentproto.FlowRecordWait, kong)
	n := told("the desktop to say it", 1, 0)
	if n.Flow != "flow_1" || n.Title != "Nightly check" || n.Paused || !slices.Equal(n.ClientIDs, []string{"mac"}) {
		t.Fatalf("notice = %+v", n)
	}
	due(2 * time.Minute)
	quiet("two minutes later", 1, 0)
	env.mu.Lock()
	env.flowAlertErr = errors.New("relay is down")
	env.mu.Unlock()
	due(time.Minute)
	told("the first try on the phone", 1, 1)
	env.mu.Lock()
	env.flowAlertErr = nil
	env.mu.Unlock()
	quiet("before the next try", 1, 1)
	due(botPhoneRetry)
	told("the second try", 1, 2)
	quiet("once it is told", 1, 2)
	due(time.Hour)
	quiet("an hour later", 1, 2)

	// The answer takes it back.
	stands("flow_1", agentproto.FlowOwnerSchedule, agentproto.FlowRunning, agentproto.FlowRecordAnswer, you)
	if n := told("the notice to go", 2, 2); !n.Clear || n.Flow != "flow_1" {
		t.Fatalf("after the answer: %+v", n)
	}

	// Answered before the phone's turn, the phone stays quiet.
	s.SetBotPresence(desktop("mac", nil))
	stands("flow_1", agentproto.FlowOwnerSchedule, agentproto.FlowWaiting, agentproto.FlowRecordWait, kong)
	told("the next question", 3, 2)
	stands("flow_1", agentproto.FlowOwnerSchedule, agentproto.FlowOver, agentproto.FlowRecordEnd, kong)
	told("the notice to go again", 4, 2)
	due(10 * time.Minute)
	quiet("after the end", 4, 2)

	// The user looks at the run, or paused it: there is nothing to tell. When
	// Kong pauses it, there is.
	s.SetBotPresence(desktop("mac", func(p *agentproto.BotPresenceInput) {
		p.Focused, p.Front.Subject = true, agentproto.Subject(agentproto.SubjectFlow, "flow_2")
	}))
	stands("flow_2", agentproto.FlowOwnerTask, agentproto.FlowWaiting, agentproto.FlowRecordWait, kong)
	stands("flow_3", agentproto.FlowOwnerTask, agentproto.FlowPaused, agentproto.FlowRecordPause, you)
	quiet("a run in front, and one the user paused", 4, 2)
	stands("flow_4", agentproto.FlowOwnerTask, agentproto.FlowPaused, agentproto.FlowRecordPause, kong)
	if n := told("a run that Kong paused", 5, 2); !n.Paused {
		t.Fatalf("notice = %+v", n)
	}

	// Nobody is at a desktop: the phone hears it at once.
	s.SetBotPresence(agentproto.BotPresenceInput{ClientID: "mac", Gone: true})
	stands("flow_5", agentproto.FlowOwnerTask, agentproto.FlowWaiting, agentproto.FlowRecordWait, kong)
	botWait(t, "the phone", func() bool {
		s.sendDueFlowAlerts(env.clock.Now())
		_, a := env.toldOfFlows()
		return len(a) > 0 && a[len(a)-1].Flow == "flow_5"
	})
	seen, _ := env.toldOfFlows()

	// A chat tells the user of its own run, and the run around another one of
	// that one's pause.
	stands("flow_6", agentproto.FlowOwnerChat, agentproto.FlowPaused, agentproto.FlowRecordPause, you)
	stands("flow_7", agentproto.FlowOwnerNode, agentproto.FlowPaused, agentproto.FlowRecordPause, kong)
	time.Sleep(40 * time.Millisecond)
	if now, _ := env.toldOfFlows(); len(now) != len(seen) || s.sched.flows.notices["flow_7"] != nil {
		t.Fatalf("told of a chat's run or of one inside another: %+v", now[len(seen):])
	}
	// The chat a run was started in is gone, so nobody else would say it.
	s.SetBotPresence(desktop("mac", nil))
	stands("flow_8", agentproto.FlowOwnerChat, agentproto.FlowWaiting, agentproto.FlowRecordWait, kong)
	botWait(t, "a run whose chat is gone", func() bool { now, _ := env.toldOfFlows(); return len(now) == len(seen)+1 })
}

func (e *botTestEnv) toldOfFlows() (notices, alerts []agentproto.FlowNotice) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.flowNotices), slices.Clone(e.flowAlerts)
}
