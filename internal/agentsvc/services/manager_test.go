//go:build !ios && !android

package services

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"kong/internal/agentproto"
)

const testSessionID = "sess-services-test"

func newTestManager(t *testing.T, stateDir string, keepOnClose bool) *Manager {
	t.Helper()
	mgr, err := NewManager(Options{
		StateDir:      stateDir,
		EnvForSession: func(string) []string { return os.Environ() },
		KeepOnClose:   keepOnClose,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		for _, service := range mgr.all() {
			if serviceIsLive(service.State) {
				_, _ = mgr.Stop(ctx, service.SessionID, service.ID)
			}
		}
	})
	return mgr
}

func startSleeper(t *testing.T, mgr *Manager, sessionID, name string) agentproto.SessionServiceStartResult {
	t.Helper()
	result, err := mgr.Start(context.Background(), sessionID, "proj-services-test", t.TempDir(), agentproto.SessionServiceStartRequest{
		Name:    name,
		Command: "sleep 30",
		WaitMs:  500,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	return result
}

func TestManagerStartListLogsStop(t *testing.T) {
	mgr := newTestManager(t, t.TempDir(), false)
	workspace := t.TempDir()
	result, err := mgr.Start(context.Background(), testSessionID, "proj-services-test", workspace, agentproto.SessionServiceStartRequest{
		Name:    "greeter",
		Command: "printf 'service-ready\\n'; sleep 30",
		WaitMs:  500,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if result.Service.State != agentproto.SessionServiceRunning {
		t.Fatalf("state = %q, want running", result.Service.State)
	}
	if result.Service.PID <= 0 {
		t.Fatalf("pid = %d, want > 0", result.Service.PID)
	}
	if result.Service.PGID <= 0 {
		t.Fatalf("pgid = %d, want > 0", result.Service.PGID)
	}
	resolvedWorkspace, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		t.Fatal(err)
	}
	if result.Service.Cwd != resolvedWorkspace {
		t.Fatalf("cwd = %q, want %q", result.Service.Cwd, resolvedWorkspace)
	}

	list := mgr.List(testSessionID)
	if len(list) != 1 || list[0].ID != result.Service.ID {
		t.Fatalf("List = %+v, want the started service", list)
	}
	if got := mgr.Count(testSessionID); got != 1 {
		t.Fatalf("Count = %d, want 1", got)
	}

	deadline := time.Now().Add(5 * time.Second)
	var logs string
	for {
		var err error
		logs, _, err = mgr.Logs(testSessionID, result.Service.ID, 50)
		if err != nil {
			t.Fatalf("Logs: %v", err)
		}
		if strings.Contains(logs, "service-ready") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("logs did not contain command output: %q", logs)
		}
		time.Sleep(20 * time.Millisecond)
	}

	stopped, err := mgr.Stop(context.Background(), testSessionID, result.Service.ID)
	if err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if stopped.State != agentproto.SessionServiceStopped {
		t.Fatalf("state after Stop = %q, want stopped", stopped.State)
	}
	if got := mgr.Count(testSessionID); got != 0 {
		t.Fatalf("Count after Stop = %d, want 0", got)
	}
	if processAliveAt(result.Service.PID, result.Service.ProcStartedAtMicros) {
		t.Fatalf("process %d is still alive after Stop", result.Service.PID)
	}

	// Stop is idempotent for an already stopped service.
	again, err := mgr.Stop(context.Background(), testSessionID, result.Service.ID)
	if err != nil || again.State != agentproto.SessionServiceStopped {
		t.Fatalf("second Stop = %+v, %v", again, err)
	}
}

func TestManagerDeleteSessionStopsAndForgets(t *testing.T) {
	stateDir := t.TempDir()
	mgr := newTestManager(t, stateDir, false)
	result := startSleeper(t, mgr, testSessionID, "delete-me")
	if got := mgr.Count(testSessionID); got != 1 {
		t.Fatalf("Count = %d, want 1", got)
	}

	mgr.DeleteSession(context.Background(), testSessionID)

	if processAliveAt(result.Service.PID, result.Service.ProcStartedAtMicros) {
		t.Fatalf("service pid %d is still alive after DeleteSession", result.Service.PID)
	}
	if list := mgr.List(testSessionID); len(list) != 0 {
		t.Fatalf("List after DeleteSession = %+v, want empty", list)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "session-services", testSessionID)); !os.IsNotExist(err) {
		t.Fatalf("service state directory still exists: %v", err)
	}
}

func TestManagerRejectsOccupiedPort(t *testing.T) {
	mgr := newTestManager(t, t.TempDir(), false)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer listener.Close()
	port := listener.Addr().(*net.TCPAddr).Port

	_, err = mgr.Start(context.Background(), testSessionID, "proj-services-test", t.TempDir(), agentproto.SessionServiceStartRequest{
		Name:    "conflict",
		Command: "sleep 30",
		Port:    port,
		WaitMs:  200,
	})
	if !errors.Is(err, ErrInvalidService) {
		t.Fatalf("Start error = %v, want ErrInvalidService", err)
	}
	if got := mgr.Count(testSessionID); got != 0 {
		t.Fatalf("Count = %d, want 0", got)
	}
}

func TestManagerStartImmediateExit(t *testing.T) {
	stateDir := t.TempDir()
	mgr := newTestManager(t, stateDir, false)
	result, err := mgr.Start(context.Background(), testSessionID, "proj-services-test", t.TempDir(), agentproto.SessionServiceStartRequest{
		Name:    "exiter",
		Command: "printf 'boom\\n'; exit 7",
		WaitMs:  5000,
	})
	if err == nil {
		t.Fatal("Start succeeded for a command that exits immediately")
	}
	if result.Service.ID == "" {
		t.Fatal("Start did not return the failed service record")
	}
	if result.Service.State != agentproto.SessionServiceFailed && result.Service.State != agentproto.SessionServiceStopped {
		t.Fatalf("state = %q, want failed or stopped", result.Service.State)
	}
	if result.Service.Error == "" {
		t.Fatal("failed service has no error detail")
	}
	if !strings.Contains(result.LogTail, "boom") {
		t.Fatalf("start log tail = %q, want command output", result.LogTail)
	}

	deadline := time.Now().Add(2 * time.Second)
	for {
		records, loadErr := newServiceStore(stateDir).loadAll()
		if loadErr != nil {
			t.Fatalf("loadAll: %v", loadErr)
		}
		var persisted *agentproto.SessionService
		for i := range records {
			if records[i].ID == result.Service.ID {
				persisted = &records[i]
				break
			}
		}
		if persisted == nil {
			if time.Now().After(deadline) {
				t.Fatalf("service %s was not persisted", result.Service.ID)
			}
			time.Sleep(20 * time.Millisecond)
			continue
		}
		if persisted.State == agentproto.SessionServiceRunning || persisted.State == agentproto.SessionServiceStarting {
			if time.Now().After(deadline) {
				t.Fatalf("persisted state = %q, want terminal", persisted.State)
			}
			time.Sleep(20 * time.Millisecond)
			continue
		}
		if persisted.State != result.Service.State {
			t.Fatalf("persisted state = %q, in-memory state = %q", persisted.State, result.Service.State)
		}
		break
	}
}

func TestResolveServiceCwd(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "file.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	resolvedSub, err := filepath.EvalSymlinks(sub)
	if err != nil {
		t.Fatal(err)
	}

	got, err := resolveServiceCwd(root, "")
	if err != nil || got != resolvedRoot {
		t.Fatalf("empty cwd = %q, %v; want %q", got, err, resolvedRoot)
	}
	got, err = resolveServiceCwd(root, "sub")
	if err != nil || got != resolvedSub {
		t.Fatalf("relative subdir = %q, %v; want %q", got, err, resolvedSub)
	}
	got, err = resolveServiceCwd(root, sub)
	if err != nil || got != resolvedSub {
		t.Fatalf("absolute subdir = %q, %v; want %q", got, err, resolvedSub)
	}

	for _, requested := range []string{"../", "sub/../..", "missing", "file.txt", "/tmp"} {
		if _, err := resolveServiceCwd(root, requested); !errors.Is(err, ErrInvalidService) {
			t.Fatalf("cwd %q error = %v, want ErrInvalidService", requested, err)
		}
	}
	if _, err := resolveServiceCwd("", ""); !errors.Is(err, ErrInvalidService) {
		t.Fatalf("empty workspace error = %v, want ErrInvalidService", err)
	}
	if runtime.GOOS != "windows" {
		outside := t.TempDir()
		link := filepath.Join(root, "escape")
		if err := os.Symlink(outside, link); err != nil {
			t.Fatal(err)
		}
		if _, err := resolveServiceCwd(root, "escape"); !errors.Is(err, ErrInvalidService) {
			t.Fatalf("symlink escape error = %v, want ErrInvalidService", err)
		}
	}
}

func TestManagerAdoptsLiveServiceAfterClose(t *testing.T) {
	stateDir := t.TempDir()
	workspace := t.TempDir()
	mgr1 := newTestManager(t, stateDir, true)
	result, err := mgr1.Start(context.Background(), testSessionID, "proj-services-test", workspace, agentproto.SessionServiceStartRequest{
		Name:    "adopted-sleeper",
		Command: "sleep 30",
		WaitMs:  500,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if result.Service.State != agentproto.SessionServiceRunning {
		t.Fatalf("state = %q, want running", result.Service.State)
	}
	if runtime.GOOS != "windows" && result.Service.ProcStartedAtMicros <= 0 {
		t.Fatalf("ProcStartedAtMicros = %d, want > 0", result.Service.ProcStartedAtMicros)
	}

	if err := mgr1.Close(context.Background()); err != nil {
		t.Fatalf("Close manager1: %v", err)
	}
	if !processAliveAt(result.Service.PID, result.Service.ProcStartedAtMicros) {
		t.Fatal("KeepOnClose killed the service process")
	}

	mgr2 := newTestManager(t, stateDir, true)
	list := mgr2.List(testSessionID)
	if len(list) != 1 {
		t.Fatalf("List after adoption = %+v, want one service", list)
	}
	if list[0].ID != result.Service.ID || list[0].State != agentproto.SessionServiceRunning {
		t.Fatalf("adopted service = %+v, want running %s", list[0], result.Service.ID)
	}
	adopted := mgr2.find(testSessionID, result.Service.ID)
	if adopted == nil || !adopted.adopted {
		t.Fatalf("service was not marked adopted: %+v", adopted)
	}

	start := time.Now()
	stopped, err := mgr2.Stop(context.Background(), testSessionID, result.Service.ID)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Stop adopted service: %v", err)
	}
	if stopped.State != agentproto.SessionServiceStopped {
		t.Fatalf("state = %q, want stopped", stopped.State)
	}
	if elapsed >= 5*time.Second {
		t.Fatalf("Stop adopted service took %s; it should observe process exit instead of waiting for the adoption poll", elapsed)
	}
	if mgr2.Count(testSessionID) != 0 {
		t.Fatalf("Count = %d, want 0", mgr2.Count(testSessionID))
	}
	if processAliveAt(result.Service.PID, result.Service.ProcStartedAtMicros) {
		t.Fatalf("adopted process %d is still alive", result.Service.PID)
	}
}

func TestNewManagerMarksStaleRecordsStopped(t *testing.T) {
	stateDir := t.TempDir()
	store := newServiceStore(stateDir)
	records := []agentproto.SessionService{
		{
			ID:        "svc_missing",
			SessionID: testSessionID,
			Name:      "missing-process",
			State:     agentproto.SessionServiceRunning,
			PID:       999999,
		},
	}
	if runtime.GOOS != "windows" {
		// Windows does not expose a process start time in this manager, so PID
		// reuse cannot be distinguished there and the live PID would be adopted.
		records = append(records, agentproto.SessionService{
			ID:                  "svc_reused",
			SessionID:           testSessionID,
			Name:                "reused-pid",
			State:               agentproto.SessionServiceRunning,
			PID:                 os.Getpid(),
			ProcStartedAtMicros: processStartedAtMicros(os.Getpid()) + 1,
		})
	}
	for _, record := range records {
		if err := store.save(record); err != nil {
			t.Fatalf("save %s: %v", record.ID, err)
		}
	}

	mgr := newTestManager(t, stateDir, true)
	list := mgr.List(testSessionID)
	if len(list) != len(records) {
		t.Fatalf("List = %+v, want %d stopped records", list, len(records))
	}
	for _, service := range list {
		if service.State != agentproto.SessionServiceStopped {
			t.Fatalf("service %s state = %q, want stopped", service.ID, service.State)
		}
		if service.Error == "" {
			t.Fatalf("service %s has no stale-process error", service.ID)
		}
		if service.StoppedAtMs == 0 {
			t.Fatalf("service %s has no stopped timestamp", service.ID)
		}
	}
	if mgr.Count(testSessionID) != 0 {
		t.Fatalf("Count = %d, want 0", mgr.Count(testSessionID))
	}
	persisted, err := store.loadAll()
	if err != nil {
		t.Fatalf("loadAll: %v", err)
	}
	if len(persisted) != len(records) {
		t.Fatalf("persisted records = %d, want %d", len(persisted), len(records))
	}
	for _, record := range persisted {
		if record.State != agentproto.SessionServiceStopped {
			t.Fatalf("persisted %s state = %q, want stopped", record.ID, record.State)
		}
	}
}

func TestManagerCloseStopsLiveServices(t *testing.T) {
	mgr := newTestManager(t, t.TempDir(), false)
	result := startSleeper(t, mgr, testSessionID, "close-sleeper")

	if err := mgr.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if processAliveAt(result.Service.PID, result.Service.ProcStartedAtMicros) {
		t.Fatalf("process %d survived Close without KeepOnClose", result.Service.PID)
	}
	list := mgr.List(testSessionID)
	if len(list) != 1 || list[0].State != agentproto.SessionServiceStopped {
		t.Fatalf("List after Close = %+v, want one stopped service", list)
	}
	if mgr.Count(testSessionID) != 0 {
		t.Fatalf("Count after Close = %d, want 0", mgr.Count(testSessionID))
	}

	if _, err := mgr.Start(context.Background(), testSessionID, "", t.TempDir(), agentproto.SessionServiceStartRequest{Command: "sleep 30"}); err == nil {
		t.Fatal("Start succeeded after Close")
	}
}

func TestManagerNotifyCanCallList(t *testing.T) {
	var (
		mu     sync.Mutex
		mgr    *Manager
		notify int
	)
	notified := make(chan []agentproto.SessionService, 8)
	created, err := NewManager(Options{
		StateDir:      t.TempDir(),
		EnvForSession: func(string) []string { return os.Environ() },
		OnChanged: func(sessionID string, services []agentproto.SessionService) {
			listed := mgr.List(sessionID)
			mu.Lock()
			notify++
			mu.Unlock()
			notified <- listed
		},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	mgr = created
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		for _, service := range mgr.all() {
			if serviceIsLive(service.State) {
				_, _ = mgr.Stop(ctx, service.SessionID, service.ID)
			}
		}
	})

	_ = startSleeper(t, mgr, testSessionID, "notify-sleeper")
	select {
	case services := <-notified:
		if len(services) != 1 || services[0].Name != "notify-sleeper" {
			t.Fatalf("notified services = %+v", services)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("OnChanged deadlocked calling List")
	}
	mu.Lock()
	defer mu.Unlock()
	if notify == 0 {
		t.Fatal("OnChanged was not called")
	}
}

func TestManagerRejectsDuplicateNameAndInvalidRequests(t *testing.T) {
	mgr := newTestManager(t, t.TempDir(), false)
	first := startSleeper(t, mgr, testSessionID, "duplicate")

	_, err := mgr.Start(context.Background(), testSessionID, "", t.TempDir(), agentproto.SessionServiceStartRequest{
		Name:    "DUPLICATE",
		Command: "sleep 30",
	})
	if !errors.Is(err, ErrServiceNameInUse) {
		t.Fatalf("duplicate name error = %v, want ErrServiceNameInUse", err)
	}

	if _, err := mgr.Start(context.Background(), "", "", t.TempDir(), agentproto.SessionServiceStartRequest{Command: "sleep 30"}); !errors.Is(err, ErrInvalidService) {
		t.Fatalf("empty session error = %v, want ErrInvalidService", err)
	}
	if _, err := mgr.Start(context.Background(), testSessionID, "", t.TempDir(), agentproto.SessionServiceStartRequest{}); !errors.Is(err, ErrInvalidService) {
		t.Fatalf("empty command error = %v, want ErrInvalidService", err)
	}
	if _, err := mgr.Start(context.Background(), testSessionID, "", t.TempDir(), agentproto.SessionServiceStartRequest{Command: "sleep 30", Port: 70000}); !errors.Is(err, ErrInvalidService) {
		t.Fatalf("invalid port error = %v, want ErrInvalidService", err)
	}
	if _, err := mgr.Start(context.Background(), testSessionID, "", t.TempDir(), agentproto.SessionServiceStartRequest{Command: "sleep 30", Name: strings.Repeat("x", 81)}); !errors.Is(err, ErrInvalidService) {
		t.Fatalf("long name error = %v, want ErrInvalidService", err)
	}

	if _, err := mgr.Stop(context.Background(), testSessionID, first.Service.ID); err != nil {
		t.Fatalf("Stop first: %v", err)
	}
	reused := startSleeper(t, mgr, testSessionID, "duplicate")
	if reused.Service.ID == first.Service.ID {
		t.Fatal("reused name reused the old service ID")
	}
}

func TestManagerNameLookupPrefersLiveServiceAfterRestart(t *testing.T) {
	mgr := newTestManager(t, t.TempDir(), false)
	first := startSleeper(t, mgr, testSessionID, "web")
	if _, err := mgr.Stop(context.Background(), testSessionID, first.Service.ID); err != nil {
		t.Fatalf("Stop first: %v", err)
	}
	second := startSleeper(t, mgr, testSessionID, "web")

	found := mgr.find(testSessionID, "web")
	if found == nil || found.svc.ID != second.Service.ID {
		t.Fatalf("find by name = %+v, want live service %s", found, second.Service.ID)
	}
	stopped, err := mgr.Stop(context.Background(), testSessionID, "web")
	if err != nil {
		t.Fatalf("Stop by name: %v", err)
	}
	if stopped.ID != second.Service.ID || stopped.State != agentproto.SessionServiceStopped {
		t.Fatalf("stopped by name = %+v, want %s stopped", stopped, second.Service.ID)
	}
}

func TestManagerConcurrentStartEnforcesNameUniqueness(t *testing.T) {
	mgr := newTestManager(t, t.TempDir(), false)
	workspace := t.TempDir()

	stopChecker := make(chan struct{})
	checkerDone := make(chan struct{})
	go func() {
		defer close(checkerDone)
		for {
			select {
			case <-stopChecker:
				return
			default:
				_ = mgr.List(testSessionID)
				_ = mgr.Count(testSessionID)
				time.Sleep(time.Millisecond)
			}
		}
	}()

	const attempts = 8
	startGate := make(chan struct{})
	results := make(chan error, attempts)
	ids := make(chan string, attempts)
	var wg sync.WaitGroup
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-startGate
			result, err := mgr.Start(context.Background(), testSessionID, "proj-services-test", workspace, agentproto.SessionServiceStartRequest{
				Name:    "shared-name",
				Command: "sleep 30",
				WaitMs:  200,
			})
			if err != nil {
				results <- err
				return
			}
			ids <- result.Service.ID
			results <- nil
		}()
	}
	close(startGate)
	wg.Wait()
	close(stopChecker)
	<-checkerDone
	close(results)
	close(ids)

	succeeded := 0
	nameInUse := 0
	for err := range results {
		switch {
		case err == nil:
			succeeded++
		case errors.Is(err, ErrServiceNameInUse):
			nameInUse++
		default:
			t.Fatalf("unexpected Start error: %v", err)
		}
	}
	if succeeded != 1 || nameInUse != attempts-1 {
		t.Fatalf("successes = %d, name-in-use errors = %d; want 1 and %d", succeeded, nameInUse, attempts-1)
	}
	if got := mgr.Count(testSessionID); got != 1 {
		t.Fatalf("Count = %d, want 1", got)
	}
	list := mgr.List(testSessionID)
	if len(list) != 1 {
		t.Fatalf("List = %+v, want one service", list)
	}

	stopped := 0
	for id := range ids {
		if _, err := mgr.Stop(context.Background(), testSessionID, id); err != nil {
			t.Fatalf("Stop %s: %v", id, err)
		}
		stopped++
	}
	if stopped != 1 {
		t.Fatalf("stopped %d services, want 1", stopped)
	}
	if got := mgr.Count(testSessionID); got != 0 {
		t.Fatalf("Count after stop = %d, want 0", got)
	}
}

func TestManagerConcurrentStartStop(t *testing.T) {
	mgr := newTestManager(t, t.TempDir(), false)
	workspace := t.TempDir()

	const count = 4
	var wg sync.WaitGroup
	errs := make(chan error, count)
	for i := 0; i < count; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			_, err := mgr.Start(context.Background(), testSessionID, "proj-services-test", workspace, agentproto.SessionServiceStartRequest{
				Name:    fmt.Sprintf("concurrent-%d", index),
				Command: "sleep 30",
				WaitMs:  200,
			})
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
	}
	if got := mgr.Count(testSessionID); got != count {
		t.Fatalf("Count = %d, want %d", got, count)
	}
	if got := len(mgr.List(testSessionID)); got != count {
		t.Fatalf("List length = %d, want %d", got, count)
	}

	stopErrs := make(chan error, count)
	for _, service := range mgr.List(testSessionID) {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			if _, err := mgr.Stop(context.Background(), testSessionID, id); err != nil {
				stopErrs <- err
			}
		}(service.ID)
	}
	wg.Wait()
	close(stopErrs)
	for err := range stopErrs {
		t.Fatalf("Stop: %v", err)
	}
	if got := mgr.Count(testSessionID); got != 0 {
		t.Fatalf("Count after concurrent Stop = %d, want 0", got)
	}
}

// TestManagerReportsWhatEndedByItself: a command that ends on its own is
// reported once, one that was stopped or that ended before Start returned is not,
// and one that ended while nobody looked is found by the next manager.
func TestManagerReportsWhatEndedByItself(t *testing.T) {
	dir := t.TempDir()
	ended := make(chan agentproto.SessionService, 8)
	open := func() *Manager {
		t.Helper()
		mgr, err := NewManager(Options{
			StateDir:      dir,
			EnvForSession: func(string) []string { return os.Environ() },
			KeepOnClose:   true,
			OnEnded:       func(svc agentproto.SessionService) { ended <- svc },
		})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		return mgr
	}
	start := func(mgr *Manager, name, command string) agentproto.SessionService {
		t.Helper()
		res, err := mgr.Start(context.Background(), testSessionID, "proj", t.TempDir(), agentproto.SessionServiceStartRequest{Name: name, Command: command, WaitMs: 200})
		if err != nil {
			t.Fatalf("Start(%s): %v", name, err)
		}
		return res.Service
	}
	mgr := open()
	_, _ = mgr.Start(context.Background(), testSessionID, "proj", t.TempDir(), agentproto.SessionServiceStartRequest{Name: "quick", Command: "true", WaitMs: 2000})
	stopped := start(mgr, "stopped", "sleep 30")
	if _, err := mgr.Stop(context.Background(), testSessionID, stopped.ID); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	start(mgr, "backup", "sleep 0.6; exit 3")
	select {
	case svc := <-ended:
		if svc.Name != "backup" || svc.ExitCode == nil || *svc.ExitCode != 3 {
			t.Fatalf("reported %q with exit code %v, want only backup with 3", svc.Name, svc.ExitCode)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a command that ended was not reported")
	}

	start(mgr, "away", "sleep 1")
	if err := mgr.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	time.Sleep(1500 * time.Millisecond)
	next := open()
	away := next.EndedWhileAway()
	if len(away) != 1 || away[0].Name != "away" {
		t.Fatalf("ended while away = %+v, want only the one that ran when Kong closed", away)
	}
	if again := next.EndedWhileAway(); len(again) != 0 {
		t.Fatalf("reported again: %+v", again)
	}
	select {
	case svc := <-ended:
		t.Fatalf("reported twice: %+v", svc)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestProcessAliveAtMatchesStartTime(t *testing.T) {
	pid := os.Getpid()
	started := processStartedAtMicros(pid)
	if runtime.GOOS == "windows" {
		if started != 0 {
			t.Fatalf("windows processStartedAtMicros = %d, want 0", started)
		}
		if !processAliveAt(pid, 0) {
			t.Fatal("processAliveAt did not find the current process")
		}
		return
	}
	if started <= 0 {
		t.Fatalf("processStartedAtMicros(%d) = %d, want > 0", pid, started)
	}
	if !processAliveAt(pid, started) {
		t.Fatal("processAliveAt rejected the current process and start time")
	}
	if processAliveAt(pid, started+1) {
		t.Fatal("processAliveAt accepted a mismatched start time; PID reuse would be unsafe")
	}
	if processAliveAt(1, 0) {
		t.Fatal("processAliveAt accepted PID 1")
	}
}
