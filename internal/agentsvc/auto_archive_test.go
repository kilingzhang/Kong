//go:build !ios && !android

package agentsvc

import (
	"context"
	"kong/internal/agentproto"
	"sync"
	"testing"
	"time"
)

func TestAutoArchiveSettledPolicyNormalization(t *testing.T) {
	cases := []struct {
		in   string
		want string
		dur  time.Duration
	}{
		{"", agentproto.AutoArchiveSettled3d, 3 * 24 * time.Hour},
		{"unknown", agentproto.AutoArchiveSettled3d, 3 * 24 * time.Hour},
		{"3d", agentproto.AutoArchiveSettled3d, 3 * 24 * time.Hour},
		{"3", agentproto.AutoArchiveSettled3d, 3 * 24 * time.Hour},
		{"7d", agentproto.AutoArchiveSettled7d, 7 * 24 * time.Hour},
		{"30d", agentproto.AutoArchiveSettled30d, 30 * 24 * time.Hour},
		{"off", agentproto.AutoArchiveSettledOff, 0},
		{"Never", agentproto.AutoArchiveSettledOff, 0},
		{"0", agentproto.AutoArchiveSettledOff, 0},
	}
	for _, tc := range cases {
		if got := agentproto.NormalizeAutoArchiveSettledAfter(tc.in); got != tc.want {
			t.Errorf("NormalizeAutoArchiveSettledAfter(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if got := agentproto.AutoArchiveSettledDuration(tc.in); got != tc.dur {
			t.Errorf("AutoArchiveSettledDuration(%q) = %v, want %v", tc.in, got, tc.dur)
		}
	}
}

func TestAutoArchiveSettledSessionsThresholdsAndExclusions(t *testing.T) {
	stateDir := t.TempDir()
	repoDir := t.TempDir()

	var clockMu sync.Mutex
	curTime := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return curTime
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		curTime = curTime.Add(d)
		clockMu.Unlock()
	}

	var (
		archivedMu  sync.Mutex
		archivedIDs []string
	)
	svc, err := New(Options{
		StateDir: stateDir,
		Now:      nowFn,
		OnSessionArchived: func(sessionID string) {
			archivedMu.Lock()
			archivedIDs = append(archivedIDs, sessionID)
			archivedMu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = svc.Close() }()

	if got := svc.ArchivePolicy().SettledAfter; got != agentproto.AutoArchiveSettled3d {
		t.Fatalf("default policy = %q, want %q", got, agentproto.AutoArchiveSettled3d)
	}

	proj, _, err := svc.AddProject("Demo", repoDir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}

	sSettledOld, _, err := svc.CreateSession(proj.ID, "Settled old", "", "")
	if err != nil {
		t.Fatal(err)
	}
	sSettledMid, _, err := svc.CreateSession(proj.ID, "Settled mid", "", "")
	if err != nil {
		t.Fatal(err)
	}
	sActive, _, err := svc.CreateSession(proj.ID, "Still active", "", "")
	if err != nil {
		t.Fatal(err)
	}
	sPinned, _, err := svc.CreateSession(proj.ID, "Pinned", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.SetSessionPinned(sPinned.ID, true); err != nil {
		t.Fatal(err)
	}

	// Create a hidden child sidechat under sSettledOld to verify it archives with its parent.
	child, _, err := svc.CreateSideChat(agentproto.CreateSideChatOptions{
		ParentSessionID: sSettledOld.ID,
		Title:           "Child sidechat",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Settle sSettledOld at t=0.
	if _, _, err := svc.SetSessionSettled(sSettledOld.ID, true); err != nil {
		t.Fatal(err)
	}

	// Advance 2 days and settle sSettledMid at t=2d.
	advance(2 * 24 * time.Hour)
	if _, _, err := svc.SetSessionSettled(sSettledMid.ID, true); err != nil {
		t.Fatal(err)
	}

	// At t=2d23h59m, neither session is >= 3d old yet.
	advance(23*time.Hour + 59*time.Minute)
	if n := svc.SweepExpiredSettledSessions(context.Background()); n != 0 {
		t.Fatalf("expected 0 archived before 3d boundary, got %d", n)
	}
	if _, _, ok := svc.FindSession(sSettledOld.ID); !ok {
		t.Fatal("sSettledOld archived prematurely")
	}

	// Advance 2 minutes -> sSettledOld is 3d1m old, sSettledMid is 1d1m old.
	advance(2 * time.Minute)
	if n := svc.SweepExpiredSettledSessions(context.Background()); n != 1 {
		t.Fatalf("expected 1 archived at 3d, got %d", n)
	}
	if _, _, ok := svc.FindSession(sSettledOld.ID); ok {
		t.Fatal("expected sSettledOld to be archived")
	}
	if _, _, ok := svc.FindSession(child.ID); ok {
		t.Fatal("expected child sidechat to be archived with parent")
	}
	if _, _, ok := svc.FindSession(sSettledMid.ID); !ok {
		t.Fatal("expected sSettledMid (1d old) to remain active")
	}
	if _, _, ok := svc.FindSession(sActive.ID); !ok {
		t.Fatal("expected active session to remain active")
	}
	if _, _, ok := svc.FindSession(sPinned.ID); !ok {
		t.Fatal("expected pinned session to remain active")
	}

	archivedMu.Lock()
	gotCallbacks := append([]string(nil), archivedIDs...)
	archivedMu.Unlock()
	if len(gotCallbacks) < 2 {
		t.Fatalf("expected OnSessionArchived for parent and child, got %v", gotCallbacks)
	}

	// Switch policy to 7d: advancing 4 more days (sSettledMid age = 5d) must NOT archive it.
	if got := svc.ConfigureArchivePolicy(context.Background(), agentproto.ArchivePolicyConfig{SettledAfter: agentproto.AutoArchiveSettled7d}); got.SettledAfter != agentproto.AutoArchiveSettled7d {
		t.Fatalf("ConfigureArchivePolicy(7d) = %+v", got)
	}
	advance(4 * 24 * time.Hour)
	if n := svc.SweepExpiredSettledSessions(context.Background()); n != 0 {
		t.Fatalf("expected 0 archived under 7d policy at 5d age, got %d", n)
	}

	// Switching policy back to 3d immediately archives sSettledMid (which is already 5d old).
	svc.ConfigureArchivePolicy(context.Background(), agentproto.ArchivePolicyConfig{SettledAfter: agentproto.AutoArchiveSettled3d})
	if _, _, ok := svc.FindSession(sSettledMid.ID); ok {
		t.Fatal("expected switching policy from 7d to 3d to immediately archive 5d-old settled session")
	}

	// Zero settled sessions remain -> timer should be stopped.
	svc.archiveSweep.autoArchiveMu.Lock()
	hasTimer := svc.archiveSweep.autoArchiveTimer != nil
	svc.archiveSweep.autoArchiveMu.Unlock()
	if hasTimer {
		t.Fatal("expected no background timer when zero settled sessions remain")
	}
}

func TestAutoArchivePolicyPersistsAcrossRestartAndHonorsOffAnd30d(t *testing.T) {
	stateDir := t.TempDir()
	repoDir := t.TempDir()

	curTime := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	nowFn := func() time.Time { return curTime }

	svc1, err := New(Options{StateDir: stateDir, Now: nowFn})
	if err != nil {
		t.Fatal(err)
	}
	proj, _, err := svc1.AddProject("Persist", repoDir)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc1.CreateSession(proj.ID, "Long retention", "", "")
	if err != nil {
		t.Fatal(err)
	}
	svc1.ConfigureArchivePolicy(context.Background(), agentproto.ArchivePolicyConfig{SettledAfter: agentproto.AutoArchiveSettledOff})
	if _, _, err := svc1.SetSessionSettled(sess.ID, true); err != nil {
		t.Fatal(err)
	}
	// Policy is off -> timer must not be armed even with settled session present.
	svc1.archiveSweep.autoArchiveMu.Lock()
	hasTimerOff := svc1.archiveSweep.autoArchiveTimer != nil
	svc1.archiveSweep.autoArchiveMu.Unlock()
	if hasTimerOff {
		t.Fatal("expected no timer when auto-archive policy is off")
	}
	if err := svc1.Close(); err != nil {
		t.Fatal(err)
	}

	// Advance 40 days and reopen service -> still "off", session remains settled.
	curTime = curTime.Add(40 * 24 * time.Hour)
	svc2, err := New(Options{StateDir: stateDir, Now: nowFn})
	if err != nil {
		t.Fatal(err)
	}
	if got := svc2.ArchivePolicy().SettledAfter; got != agentproto.AutoArchiveSettledOff {
		t.Fatalf("persisted policy after restart = %q, want %q", got, agentproto.AutoArchiveSettledOff)
	}
	if _, _, ok := svc2.FindSession(sess.ID); !ok {
		t.Fatal("session should remain unarchived while policy is off")
	}

	// Switch to 30d -> 40d-old settled session archives immediately.
	svc2.ConfigureArchivePolicy(context.Background(), agentproto.ArchivePolicyConfig{SettledAfter: agentproto.AutoArchiveSettled30d})
	if _, _, ok := svc2.FindSession(sess.ID); ok {
		t.Fatal("expected 40d-old settled session to archive immediately under 30d policy")
	}
	if err := svc2.Close(); err != nil {
		t.Fatal(err)
	}

	// Reopen again and verify 30d persisted.
	svc3, err := New(Options{StateDir: stateDir, Now: nowFn})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = svc3.Close() }()
	if got := svc3.ArchivePolicy().SettledAfter; got != agentproto.AutoArchiveSettled30d {
		t.Fatalf("persisted policy = %q, want %q", got, agentproto.AutoArchiveSettled30d)
	}
}
