//go:build !ios && !android

package kongd

import (
	"kong/internal/agentproto"
	"testing"
	"time"
)

func TestLiveActivityContentStateCleansMarkdownTitles(t *testing.T) {
	p := &liveActivityPusher{server: &Server{}}
	rec := &liveActivityDeviceRecord{Locale: "en"}
	now := time.Unix(100, 0)

	state, active := p.computeContentState(agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "p1", Name: "Kong"}},
		Sessions: []agentproto.Session{{
			ID:        "s1",
			ProjectID: "p1",
			Title:     "**Ship** `v2`\n# Notes",
			Status:    "running",
			UpdatedAt: 90_000,
		}},
	}, rec, now)
	if !active {
		t.Fatal("expected active content state")
	}
	if got, want := state.Headline, "Ship v2 Notes"; got != want {
		t.Fatalf("headline = %q, want %q", got, want)
	}
	if len(state.Rows) != 1 || state.Rows[0].Title != "Ship v2 Notes" {
		t.Fatalf("rows = %#v, want cleaned title", state.Rows)
	}

	rec.lastHeadline = "**Ship** `v2`"
	rec.lastSessionID = "s1"
	completed, active := p.computeContentState(agentproto.IndexSnapshot{}, rec, now)
	if active {
		t.Fatal("expected completed content state")
	}
	if got, want := completed.Headline, "Ship v2"; got != want {
		t.Fatalf("completed headline = %q, want %q", got, want)
	}
}

func TestLiveActivityContentStateShowsReferencedTitleNotWirePayload(t *testing.T) {
	p := &liveActivityPusher{server: &Server{}}
	rec := &liveActivityDeviceRecord{Locale: "en"}
	now := time.Unix(100, 0)

	state, active := p.computeContentState(agentproto.IndexSnapshot{
		Projects: []agentproto.Project{{ID: "p1", Name: "Kong"}},
		Sessions: []agentproto.Session{{
			ID:        "s1",
			ProjectID: "p1",
			Title:     `<session_reference>{"session_id":"s-0","thread_id":"t-0","agent_type":"codex","server_id":"local","title":"排查设备卡死"}</session_reference> 看看你导致的这个问题`,
			Status:    "running",
			UpdatedAt: 90_000,
		}},
	}, rec, now)
	if !active {
		t.Fatal("expected active content state")
	}
	const want = "排查设备卡死 看看你导致的这个问题"
	if state.Headline != want || len(state.Rows) != 1 || state.Rows[0].Title != want {
		t.Fatalf("headline = %q, rows = %#v, want %q", state.Headline, state.Rows, want)
	}
}
