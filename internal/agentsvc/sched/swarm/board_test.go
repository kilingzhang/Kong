//go:build !ios && !android

package swarm

import (
	"encoding/json"
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRateLimiterSlidingWindow(t *testing.T) {
	now := time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	rl := NewRateLimiter(3, 5*time.Second, clock)
	for i := 0; i < 3; i++ {
		if !rl.Allow("sw-1", "worker-a") {
			t.Fatalf("expected post %d to be allowed", i+1)
		}
		advance(1 * time.Second)
	}
	// At t+3s, 3 posts occurred at t+0, t+1, t+2 (all within 5s window).
	if rl.Allow("sw-1", "worker-a") {
		t.Fatal("expected 4th post within window to be rejected")
	}
	if rem := rl.Remaining("sw-1", "worker-a"); rem != 0 {
		t.Fatalf("expected 0 remaining, got %d", rem)
	}
	// Separate member must have an independent bucket.
	if !rl.Allow("sw-1", "worker-b") {
		t.Fatal("expected separate member to be allowed")
	}

	// Advance to t+5s: entry at t+0 expires (cutoff = t+0, !t0.After(cutoff)).
	advance(2 * time.Second)
	if !rl.Allow("sw-1", "worker-a") {
		t.Fatal("expected post after sliding window expiration to be allowed")
	}
	// Immediate next post should again be blocked (t+1, t+2, t+5 are in window).
	if rl.Allow("sw-1", "worker-a") {
		t.Fatal("expected immediate 2nd post after single slot expiry to be rejected")
	}
}

func TestParseMentionsDoneAndScreenshots(t *testing.T) {
	mentions := ParseMentions("@coordinator @worker-1 @worker @all @#backend cc user@example.com (@#ui-review) @worker-1")
	want := []string{"@coordinator", "@worker-1", "@worker", "@all", "@#backend", "@#ui-review"}
	if len(mentions) != len(want) {
		t.Fatalf("mentions = %v, want %v", mentions, want)
	}
	for i := range want {
		if mentions[i] != want[i] {
			t.Fatalf("mentions[%d] = %q, want %q", i, mentions[i], want[i])
		}
	}

	if !HasDoneMarker("[done] finished") {
		t.Fatal("expected leading [done] to match")
	}
	if !HasDoneMarker("@coordinator [done] all tests pass") {
		t.Fatal("expected @coordinator [done] to match")
	}
	if !HasDoneMarker("@verifier-1 @coordinator [DONE]: ready") {
		t.Fatal("expected multi-mention [DONE] to match")
	}
	if HasDoneMarker("@coordinator not [done] yet") {
		t.Fatal("did not expect mid-sentence [done] to match")
	}

	plan := &agentproto.SwarmPlan{
		Tasks: []agentproto.SwarmTask{
			{ID: "api-v2", Title: "API v2", Assignee: "worker-2"},
		},
	}
	if !MatchesMention([]string{"@worker"}, "worker-1", nil, plan) {
		t.Fatal("expected @worker prefix to match worker-1")
	}
	if MatchesMention([]string{"@worker"}, "workers", nil, plan) {
		t.Fatal("did not expect @worker prefix to match workers without hyphen")
	}
	if !MatchesMention([]string{"@#backend"}, "worker-1", []string{"backend"}, plan) {
		t.Fatal("expected @#backend to match subscribed member")
	}
	if !MatchesMention([]string{"@#api-v2"}, "worker-2", nil, plan) {
		t.Fatal("expected @#api-v2 to match task assignee from plan.json")
	}
	if MatchesMention([]string{"@#frontend"}, "worker-1", []string{"backend"}, plan) {
		t.Fatal("did not expect @#frontend to match worker-1")
	}

	text := "Updated layout.\nScreenshot: /tmp/before.png | Before split\nScreenshot: /tmp/after.png | After split\nScreenshot: /tmp/plain.png"
	shots := ParseScreenshots(7, "worker-ui", text, 1234)
	if len(shots) != 3 {
		t.Fatalf("expected 3 screenshots, got %d", len(shots))
	}
	if shots[0].Path != "/tmp/before.png" || shots[0].Caption != "Before split" || shots[0].Seq != 7 {
		t.Fatalf("unexpected shot[0]: %+v", shots[0])
	}
	if shots[2].Path != "/tmp/plain.png" || shots[2].Caption != "" {
		t.Fatalf("unexpected shot[2]: %+v", shots[2])
	}
}

func TestBoardStoreConcurrentWriteAndRateLimit(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 11, 19, 10, 0, 0, 0, time.UTC)
	rl := NewRateLimiter(5, 10*time.Second, func() time.Time { return now })
	store := NewBoardStore(dir, rl, func() time.Time { return now })

	swarmID := "swarm-concurrent"
	if err := store.InitSwarm(swarmID, agentproto.SwarmPlan{
		Goal: "Concurrent stress test",
		Mode: ModeAdaptive,
	}, []MemberRecord{
		{Name: "coordinator", SessionID: "sess-coord", Role: agentproto.SessionRoleCoordinator, Mode: ModeAdaptive},
	}); err != nil {
		t.Fatalf("InitSwarm: %v", err)
	}

	// Verify on-disk persistence files exist under <StateDir>/swarms/<swarmID>/.
	for _, fn := range []string{planFileName, membersFileName} {
		if _, err := os.Stat(filepath.Join(dir, "swarms", swarmID, fn)); err != nil {
			t.Fatalf("expected %s to exist: %v", fn, err)
		}
	}

	const numWorkers = 8
	const postsPerWorker = 10 // > rate limit of 5
	var wg sync.WaitGroup
	var mu sync.Mutex
	accepted := make(map[string]int)
	rejected := make(map[string]int)
	seqs := make(map[int64]bool)

	for w := 0; w < numWorkers; w++ {
		workerName := fmt.Sprintf("worker-%d", w)
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < postsPerWorker; i++ {
				msg, err := store.AppendMessage(swarmID, agentproto.SwarmBoardMessage{
					Sender: workerName,
					Text:   fmt.Sprintf("update %d from %s", i, workerName),
				}, true)
				mu.Lock()
				if err == nil {
					accepted[workerName]++
					if seqs[msg.Seq] {
						t.Errorf("duplicate seq %d", msg.Seq)
					}
					seqs[msg.Seq] = true
				} else if errors.Is(err, ErrRateLimited) {
					rejected[workerName]++
				} else {
					t.Errorf("unexpected error: %v", err)
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	// Each of 8 workers should have exactly 5 accepted and 5 rate-limited -> 40 monotonic seqs 1..40.
	if len(seqs) != numWorkers*5 {
		t.Fatalf("expected %d unique seqs, got %d", numWorkers*5, len(seqs))
	}
	for s := int64(1); s <= int64(numWorkers*5); s++ {
		if !seqs[s] {
			t.Fatalf("missing monotonic seq %d", s)
		}
	}
	for w := 0; w < numWorkers; w++ {
		name := fmt.Sprintf("worker-%d", w)
		if accepted[name] != 5 || rejected[name] != 5 {
			t.Fatalf("member %s: accepted=%d rejected=%d, want 5/5", name, accepted[name], rejected[name])
		}
	}

	// Re-open fresh BoardStore against the same stateDir and confirm JSONL hydration integrity.
	reloaded := NewBoardStore(dir, nil, func() time.Time { return now })
	head, err := reloaded.HeadSeq(swarmID)
	if err != nil {
		t.Fatalf("reloaded HeadSeq: %v", err)
	}
	if head != int64(numWorkers*5) {
		t.Fatalf("reloaded head=%d, want %d", head, numWorkers*5)
	}
}

func TestReadBoardDeltaBounded32KiBCursorPaging(t *testing.T) {
	dir := t.TempDir()
	store := NewBoardStore(dir, NewRateLimiter(500, time.Minute, nil), nil)
	swarmID := "swarm-delta"
	if err := store.InitSwarm(swarmID, agentproto.SwarmPlan{
		Goal: "Bounded wire delta test",
		Mode: ModeAdaptive,
		Tasks: []agentproto.SwarmTask{
			{ID: "t1", Title: "Write tests", Assignee: "worker-1"},
		},
	}, []MemberRecord{
		{Name: "coordinator", SessionID: "sess-coord", Role: agentproto.SessionRoleCoordinator, Mode: ModeAdaptive},
		{Name: "worker-1", SessionID: "sess-w1", Role: agentproto.SessionRoleWorker, Archetype: ArchetypeScopedEdit, Mode: ModeAdaptive},
	}); err != nil {
		t.Fatalf("InitSwarm: %v", err)
	}

	// Append 12 messages of 6 KiB each plus 1 huge 48 KiB message (exceeds 32 KiB single-frame cap).
	for i := 1; i <= 12; i++ {
		payload := fmt.Sprintf("msg-%02d: %s", i, strings.Repeat("a", 6*1024))
		if _, err := store.AppendMessage(swarmID, agentproto.SwarmBoardMessage{
			Sender: "worker-1",
			Text:   payload,
		}, false); err != nil {
			t.Fatalf("AppendMessage %d: %v", i, err)
		}
	}
	hugePayload := "huge: " + strings.Repeat("中", 20*1024) // 60 KiB multi-byte UTF-8
	if _, err := store.AppendMessage(swarmID, agentproto.SwarmBoardMessage{
		Sender: "worker-1",
		Text:   hugePayload,
	}, false); err != nil {
		t.Fatalf("AppendMessage huge: %v", err)
	}

	// Page through entire board requesting 64 KiB (must still be clamped to <= 32 KiB!).
	var cursor int64
	var seen []int64
	pages := 0
	for {
		delta, err := store.ReadBoardDelta(swarmID, cursor, 64*1024, nil)
		if err != nil {
			t.Fatalf("ReadBoardDelta(after=%d): %v", cursor, err)
		}
		raw, err := json.Marshal(delta)
		if err != nil {
			t.Fatalf("marshal delta: %v", err)
		}
		if len(raw) > MaxBoardDeltaBytes {
			t.Fatalf("page %d exceeded 32 KiB wire cap: got %d bytes > %d", pages, len(raw), MaxBoardDeltaBytes)
		}
		if len(delta.Messages) == 0 {
			t.Fatalf("page %d made no progress from cursor %d", pages, cursor)
		}
		for _, m := range delta.Messages {
			seen = append(seen, m.Seq)
		}
		if delta.LastSeq <= cursor {
			t.Fatalf("cursor did not advance: cursor=%d lastSeq=%d", cursor, delta.LastSeq)
		}
		cursor = delta.LastSeq
		pages++
		if !delta.HasMore {
			break
		}
		if pages > 50 {
			t.Fatal("too many pages; possible paging loop")
		}
	}

	if pages < 3 {
		t.Fatalf("expected multiple bounded pages, got %d", pages)
	}
	if len(seen) != 13 {
		t.Fatalf("expected all 13 seqs delivered across pages, got %d (%v)", len(seen), seen)
	}
	for i, s := range seen {
		if s != int64(i+1) {
			t.Fatalf("seen[%d]=%d, want %d", i, s, i+1)
		}
	}
}

func TestDeriveSnapshotStatusesScreenshotsAndAlertSeparation(t *testing.T) {
	dir := t.TempDir()
	store := NewBoardStore(dir, nil, nil)
	swarmID := "swarm-snap"
	if err := store.InitSwarm(swarmID, agentproto.SwarmPlan{
		Goal: "Derive live state without narrator",
		Mode: ModeAdaptive,
	}, []MemberRecord{
		{Name: "coordinator", SessionID: "s-coord", Role: agentproto.SessionRoleCoordinator, Mode: ModeAdaptive},
		{Name: "w-run", SessionID: "s-run", Role: agentproto.SessionRoleWorker, Archetype: ArchetypeScopedEdit, Mode: ModeAdaptive},
		{Name: "w-esc", SessionID: "s-esc", Role: agentproto.SessionRoleWorker, Archetype: ArchetypeScopedEdit, Mode: ModeAdaptive},
		{Name: "w-done", SessionID: "s-done", Role: agentproto.SessionRoleWorker, Archetype: ArchetypeResearch, Mode: ModeAdaptive},
		{Name: "w-idle", SessionID: "s-idle", Role: agentproto.SessionRoleWorker, Archetype: ArchetypeVerify, Mode: ModeAdaptive},
		{Name: "w-dead", SessionID: "s-dead", Role: agentproto.SessionRoleWorker, Archetype: ArchetypeResearch, Mode: ModeAdaptive, Killed: true},
	}); err != nil {
		t.Fatalf("InitSwarm: %v", err)
	}

	_, _ = store.AppendMessage(swarmID, agentproto.SwarmBoardMessage{
		Sender: "w-done",
		Text:   "@coordinator [done] analysis complete\nScreenshot: /tmp/before.png | Before",
	}, false)
	_, _ = store.AppendMessage(swarmID, agentproto.SwarmBoardMessage{
		Sender: "w-esc",
		Text:   "@coordinator blocked on missing fixture\nScreenshot: /tmp/after.png | After",
	}, false)

	runtimeBySess := map[string]MemberRuntimeState{
		"s-coord": {Found: true, Status: "idle"},
		"s-run":   {Found: true, Status: "running"},
		"s-esc":   {Found: true, Status: "idle"},
		"s-done":  {Found: true, Status: "idle"},
		"s-idle":  {Found: true, Status: "idle"},
		"s-dead":  {Found: true, Status: "archived"},
	}

	snap, err := store.DeriveSnapshot(swarmID, func(m MemberRecord) MemberRuntimeState {
		return runtimeBySess[m.SessionID]
	})
	if err != nil {
		t.Fatalf("DeriveSnapshot: %v", err)
	}

	statusByName := make(map[string]string)
	for _, m := range snap.Members {
		statusByName[m.Name] = m.DerivedStatus
	}
	wantStatuses := map[string]string{
		"coordinator": StatusIdle,
		"w-run":       StatusWorking,
		"w-esc":       StatusWaitingOnCoordinator,
		"w-done":      StatusDone,
		"w-idle":      StatusIdle,
		"w-dead":      StatusKilled,
	}
	for name, want := range wantStatuses {
		if got := statusByName[name]; got != want {
			t.Errorf("member %s status = %q, want %q", name, got, want)
		}
	}

	// Worker escalation must ONLY appear in WaitingOnCoordinator, NOT NeedsYouReason.
	if snap.NeedsYouReason != "" {
		t.Fatalf("expected empty NeedsYouReason for worker escalation, got %q", snap.NeedsYouReason)
	}
	if len(snap.WaitingOnCoordinator) != 1 || snap.WaitingOnCoordinator[0] != "w-esc" {
		t.Fatalf("WaitingOnCoordinator = %v, want [w-esc]", snap.WaitingOnCoordinator)
	}

	// Screenshots must be ordered by seq.
	if len(snap.Screenshots) != 2 || snap.Screenshots[0].Path != "/tmp/before.png" || snap.Screenshots[1].Path != "/tmp/after.png" {
		t.Fatalf("unexpected screenshots: %+v", snap.Screenshots)
	}

	// Now Coordinator encounters an error -> Coordinator becomes needs_you with NeedsYouReason populated,
	// strictly separated from WaitingOnCoordinator.
	runtimeBySess["s-coord"] = MemberRuntimeState{Found: true, Status: "error", LastError: "provider auth expired"}
	snap2, err := store.DeriveSnapshot(swarmID, func(m MemberRecord) MemberRuntimeState {
		return runtimeBySess[m.SessionID]
	})
	if err != nil {
		t.Fatalf("DeriveSnapshot 2: %v", err)
	}
	if !strings.Contains(snap2.NeedsYouReason, "provider auth expired") {
		t.Fatalf("expected NeedsYouReason to mention coordinator error, got %q", snap2.NeedsYouReason)
	}
	for _, m := range snap2.Members {
		if m.Name == "coordinator" && m.DerivedStatus != StatusNeedsYou {
			t.Fatalf("expected coordinator status %q, got %q", StatusNeedsYou, m.DerivedStatus)
		}
	}
	if len(snap2.WaitingOnCoordinator) != 1 || snap2.WaitingOnCoordinator[0] != "w-esc" {
		t.Fatalf("expected WaitingOnCoordinator preserved separately, got %v", snap2.WaitingOnCoordinator)
	}
}
