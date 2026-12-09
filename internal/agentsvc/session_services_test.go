//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"testing"
	"time"

	"kong/internal/agentproto"
	"kong/internal/resourcediag"
)

func sessionActiveServiceCount(t *testing.T, svc *Service, sessionID string) int {
	t.Helper()
	for _, session := range svc.Index().Sessions {
		if session.ID == sessionID {
			return session.ActiveServiceCount
		}
	}
	t.Fatalf("session %s not found in index", sessionID)
	return 0
}

func waitSessionActiveServiceCount(t *testing.T, svc *Service, sessionID string, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if got := sessionActiveServiceCount(t, svc, sessionID); got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("ActiveServiceCount = %d, want %d", sessionActiveServiceCount(t, svc, sessionID), want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestSessionServiceLifecycle(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir(), PurePATHOnly: true})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	project, _, err := svc.AddProject("Session services", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	session, _, err := svc.CreateSession(project.ID, "Detached service", "", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	t.Cleanup(func() {
		svc.StopSessionServicesForSession(context.Background(), session.ID)
		_ = svc.Close()
	})

	result, err := svc.StartSessionService(context.Background(), session.ID, agentproto.SessionServiceStartRequest{
		Name:    "session-sleeper",
		Command: "sleep 30",
		WaitMs:  500,
	})
	if err != nil {
		t.Fatalf("StartSessionService: %v", err)
	}
	if result.Service.State != agentproto.SessionServiceRunning {
		t.Fatalf("state = %q, want running", result.Service.State)
	}
	services := svc.ListSessionServices(session.ID)
	if len(services) != 1 || services[0].ID != result.Service.ID {
		t.Fatalf("ListSessionServices = %+v, want the started service", services)
	}
	if got := sessionActiveServiceCount(t, svc, session.ID); got != 1 {
		t.Fatalf("ActiveServiceCount = %d, want 1", got)
	}

	stopped, err := svc.StopSessionService(context.Background(), session.ID, result.Service.ID)
	if err != nil {
		t.Fatalf("StopSessionService: %v", err)
	}
	if stopped.State != agentproto.SessionServiceStopped {
		t.Fatalf("state after stop = %q, want stopped", stopped.State)
	}
	waitSessionActiveServiceCount(t, svc, session.ID, 0)
}

func TestSessionServiceRejectsReadOnlySession(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir(), PurePATHOnly: true})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	project, _, err := svc.AddProject("Read-only services", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	session, _, err := svc.CreateSessionWithSandbox(project.ID, "Read only", "", "", agentproto.RuntimeModeReadOnly)
	if err != nil {
		t.Fatalf("CreateSessionWithSandbox: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	_, err = svc.StartSessionService(context.Background(), session.ID, agentproto.SessionServiceStartRequest{
		Name:    "read-only-sleeper",
		Command: "sleep 30",
	})
	if !errors.Is(err, ErrSessionServiceReadOnly) {
		t.Fatalf("StartSessionService error = %v, want ErrSessionServiceReadOnly", err)
	}
	if got := sessionActiveServiceCount(t, svc, session.ID); got != 0 {
		t.Fatalf("ActiveServiceCount = %d, want 0", got)
	}
}

func TestHandleUpstreamThreadDeletedStopsSessionServices(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir(), PurePATHOnly: true})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	project, _, err := svc.AddProject("Upstream delete services", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	session, _, err := svc.CreateSession(project.ID, "Upstream delete", "", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, _, err := svc.store.UpdateSession(session.ID, func(st *agentproto.Session) {
		st.ProviderThreads = []agentproto.ProviderThreadBinding{{
			Ref:            "codex:thread-upstream-delete",
			Driver:         agentproto.EngineCodex,
			NativeThreadID: "thread-upstream-delete",
		}}
	}); err != nil {
		t.Fatalf("seed thread binding: %v", err)
	}
	if _, err := svc.StartSessionService(context.Background(), session.ID, agentproto.SessionServiceStartRequest{
		Name:    "upstream-delete-sleeper",
		Command: "sleep 30",
		WaitMs:  500,
	}); err != nil {
		t.Fatalf("StartSessionService: %v", err)
	}

	svc.HandleUpstreamThreadDeleted("thread-upstream-delete")

	if services := svc.ListSessionServices(session.ID); len(services) != 0 {
		t.Fatalf("services after upstream delete = %+v, want none", services)
	}
	if _, _, ok := svc.store.FindSessionAny(session.ID); ok {
		t.Fatal("session still exists after upstream delete")
	}
}

func TestArchiveSessionStopsSessionServices(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir(), PurePATHOnly: true})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	project, _, err := svc.AddProject("Archive services", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	session, _, err := svc.CreateSession(project.ID, "Archive me", "", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, err := svc.StartSessionService(context.Background(), session.ID, agentproto.SessionServiceStartRequest{
		Name:    "archive-sleeper",
		Command: "sleep 30",
		WaitMs:  500,
	}); err != nil {
		t.Fatalf("StartSessionService: %v", err)
	}

	if _, err := svc.ArchiveSession(context.Background(), session.ID); err != nil {
		t.Fatalf("ArchiveSession: %v", err)
	}
	services := svc.ListSessionServices(session.ID)
	if len(services) != 1 || services[0].State != agentproto.SessionServiceStopped {
		t.Fatalf("services after archive = %+v, want one stopped record", services)
	}
}

func TestClearSessionContextRefusesProviderService(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir(), PurePATHOnly: true})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	project, _, err := svc.AddProject("Clear context services", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	session, _, err := svc.CreateSession(project.ID, "Keep my service", "", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	svc.providers.providerMu.Lock()
	svc.providers.providerSessions[session.ID] = &managedProviderSession{
		ps: providerServiceOwnerStub{owns: true},
	}
	svc.providers.providerMu.Unlock()
	t.Cleanup(func() {
		svc.providers.providerMu.Lock()
		delete(svc.providers.providerSessions, session.ID)
		svc.providers.providerMu.Unlock()
	})

	if _, err := svc.ClearSessionContext(context.Background(), session.ID); err == nil {
		t.Fatal("ClearSessionContext succeeded while the provider owned a service")
	}
}

func TestRemoveProjectStopsSessionServices(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir(), PurePATHOnly: true})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	project, _, err := svc.AddProject("Remove project services", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	session, _, err := svc.CreateSession(project.ID, "Remove with project", "", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, err := svc.StartSessionService(context.Background(), session.ID, agentproto.SessionServiceStartRequest{
		Name:    "project-sleeper",
		Command: "sleep 30",
		WaitMs:  500,
	}); err != nil {
		t.Fatalf("StartSessionService: %v", err)
	}

	if _, err := svc.RemoveProject(project.ID); err != nil {
		t.Fatalf("RemoveProject: %v", err)
	}
	services := svc.ListSessionServices(session.ID)
	if len(services) != 1 || services[0].State != agentproto.SessionServiceStopped {
		t.Fatalf("services after project removal = %+v, want one stopped record", services)
	}
}

func TestRemoveProjectRunsFullArchiveLifecycle(t *testing.T) {
	archived := make(map[string]int)
	svc, err := New(Options{
		StateDir:     t.TempDir(),
		PurePATHOnly: true,
		OnSessionArchived: func(sessionID string) {
			archived[sessionID]++
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	project, _, err := svc.AddProject("Remove project lifecycle", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	session, _, err := svc.CreateSession(project.ID, "Archive with project", "", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, _, err := svc.store.UpdateSession(session.ID, func(st *agentproto.Session) {
		st.UsageLimitRecovery = &agentproto.UsageLimitRecoveryState{Engine: agentproto.EngineClaude, Attempt: 1}
		st.Schedulers.Goal = &agentproto.GoalState{Status: "active", Objective: "keep working"}
	}); err != nil {
		t.Fatalf("seed session state: %v", err)
	}

	if _, err := svc.RemoveProject(project.ID); err != nil {
		t.Fatalf("RemoveProject: %v", err)
	}
	stored, _, _, err := svc.store.UpdateSessionAny(session.ID, false, func(*agentproto.Session) bool { return false })
	if err != nil {
		t.Fatal("archived session disappeared")
	}
	if stored.UsageLimitRecovery != nil {
		t.Fatalf("UsageLimitRecovery = %+v, want nil", stored.UsageLimitRecovery)
	}
	if stored.Schedulers.Goal == nil || agentproto.NormalizeThreadGoalStatus(stored.Schedulers.Goal.Status) != "paused" {
		t.Fatalf("goal = %+v, want paused", stored.Schedulers.Goal)
	}
	if archived[session.ID] != 1 {
		t.Fatalf("OnSessionArchived calls = %d, want 1", archived[session.ID])
	}
}

func TestHandleUpstreamThreadArchivedStopsSessionServices(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir(), PurePATHOnly: true})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	project, _, err := svc.AddProject("Upstream archive services", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	session, _, err := svc.CreateSession(project.ID, "Upstream archive", "", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, _, err := svc.store.UpdateSession(session.ID, func(st *agentproto.Session) {
		st.ProviderThreads = []agentproto.ProviderThreadBinding{{
			Ref:            "codex:thread-upstream-archive",
			Driver:         agentproto.EngineCodex,
			NativeThreadID: "thread-upstream-archive",
		}}
	}); err != nil {
		t.Fatalf("seed thread binding: %v", err)
	}
	if _, err := svc.StartSessionService(context.Background(), session.ID, agentproto.SessionServiceStartRequest{
		Name:    "upstream-archive-sleeper",
		Command: "sleep 30",
		WaitMs:  500,
	}); err != nil {
		t.Fatalf("StartSessionService: %v", err)
	}

	svc.HandleUpstreamThreadArchived("thread-upstream-archive")

	services := svc.ListSessionServices(session.ID)
	if len(services) != 1 || services[0].State != agentproto.SessionServiceStopped {
		t.Fatalf("services after upstream archive = %+v, want one stopped record", services)
	}
}

func TestHandleUpstreamThreadArchivedRunsFullArchiveLifecycle(t *testing.T) {
	archived := make(map[string]int)
	svc, err := New(Options{
		StateDir:     t.TempDir(),
		PurePATHOnly: true,
		OnSessionArchived: func(sessionID string) {
			archived[sessionID]++
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	project, _, err := svc.AddProject("Upstream archive lifecycle", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	session, _, err := svc.CreateSession(project.ID, "Upstream archive", "", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, _, err := svc.store.UpdateSession(session.ID, func(st *agentproto.Session) {
		st.ProviderThreads = []agentproto.ProviderThreadBinding{{
			Ref:            "codex:thread-upstream-lifecycle",
			Driver:         agentproto.EngineCodex,
			NativeThreadID: "thread-upstream-lifecycle",
		}}
		st.UsageLimitRecovery = &agentproto.UsageLimitRecoveryState{Engine: agentproto.EngineCodex, Attempt: 2}
		st.Schedulers.Goal = &agentproto.GoalState{Status: "active", Objective: "preserve state"}
	}); err != nil {
		t.Fatalf("seed session state: %v", err)
	}

	svc.HandleUpstreamThreadArchived("thread-upstream-lifecycle")

	stored, _, ok := svc.store.FindSessionAny(session.ID)
	if !ok {
		t.Fatal("archived session disappeared")
	}
	if stored.UsageLimitRecovery != nil {
		t.Fatalf("UsageLimitRecovery = %+v, want nil", stored.UsageLimitRecovery)
	}
	if stored.Schedulers.Goal == nil || agentproto.NormalizeThreadGoalStatus(stored.Schedulers.Goal.Status) != "paused" {
		t.Fatalf("goal = %+v, want paused", stored.Schedulers.Goal)
	}
	if archived[session.ID] != 1 {
		t.Fatalf("OnSessionArchived calls = %d, want 1", archived[session.ID])
	}
}

func TestStartupRemovesOrphanedSessionServices(t *testing.T) {
	stateDir := t.TempDir()
	svc1, err := New(Options{StateDir: stateDir, PurePATHOnly: true})
	if err != nil {
		t.Fatalf("New svc1: %v", err)
	}
	project, _, err := svc1.AddProject("Orphan services", t.TempDir())
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	session, _, err := svc1.CreateSession(project.ID, "Orphan owner", "", "")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	result, err := svc1.StartSessionService(context.Background(), session.ID, agentproto.SessionServiceStartRequest{
		Name:    "orphan-sleeper",
		Command: "sleep 30",
		WaitMs:  500,
	})
	if err != nil {
		t.Fatalf("StartSessionService: %v", err)
	}
	if err := svc1.Close(); err != nil {
		t.Fatalf("Close svc1: %v", err)
	}

	svc2, err := New(Options{StateDir: stateDir, PurePATHOnly: true})
	if err != nil {
		t.Fatalf("New svc2: %v", err)
	}
	if _, _, err := svc2.store.DeleteSession(session.ID); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}
	if err := svc2.Close(); err != nil {
		t.Fatalf("Close svc2: %v", err)
	}

	svc3, err := New(Options{StateDir: stateDir, PurePATHOnly: true})
	if err != nil {
		t.Fatalf("New svc3: %v", err)
	}
	t.Cleanup(func() { _ = svc3.Close() })
	if services := svc3.ListSessionServices(session.ID); len(services) != 0 {
		t.Fatalf("orphan services after startup = %+v, want none", services)
	}
	deadline := time.Now().Add(3 * time.Second)
	for processExistsForTest(result.Service.PID) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if processExistsForTest(result.Service.PID) {
		t.Fatalf("orphan service pid %d is still alive", result.Service.PID)
	}
}

func processExistsForTest(pid int) bool {
	if pid <= 1 {
		return false
	}
	table, err := resourcediag.SnapshotProcessTable(false)
	if err != nil {
		return false
	}
	for _, entry := range table {
		if entry.PID == pid {
			return true
		}
	}
	return false
}
