//go:build darwin && !ios

package resourcediag

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

const resourceHelperAllocation = 12 << 20

func TestRecorderCapturesLiveProcessGrowthAndExit(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	root := resourceHelperCommand(ctx, t, "root")
	stdin, err := root.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := root.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := root.Start(); err != nil {
		t.Fatal(err)
	}
	waited := false
	defer func() {
		_ = stdin.Close()
		if !waited {
			_ = root.Wait()
		}
	}()
	lines := make(chan string, 8)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			select {
			case lines <- scanner.Text():
			case <-ctx.Done():
				return
			}
		}
	}()
	readLine := func() string {
		t.Helper()
		select {
		case line, ok := <-lines:
			if !ok {
				t.Fatal("resource helper closed its output")
			}
			return line
		case <-ctx.Done():
			t.Fatal(ctx.Err())
			return ""
		}
	}
	pid, err := strconv.Atoi(readLine())
	if err != nil || pid <= 0 {
		t.Fatalf("invalid resource helper PID: %d, %v", pid, err)
	}

	dir := t.TempDir()
	r := New(dir, nil, func(err error) { t.Error(err) })
	var warn atomic.Bool
	r.sampleOwned = func(request samplingRequest) (SampleData, error) {
		data, err := sampleOwned(request)
		data.Pressure = PressureNormal
		if warn.Load() {
			data.Pressure = PressureWarning
		}
		return data, err
	}
	const sessionID, turnID, toolID = "resource-session", "active-turn", "memory-tool"
	registration := Event{Kind: "root_start", Group: "test-tool", PID: root.Process.Pid,
		SessionID: sessionID, TurnID: turnID, ToolID: toolID}
	r.Record(Event{Kind: "turn_start", SessionID: sessionID, TurnID: turnID})
	r.Record(registration)
	stop := r.Start()
	defer stop()

	var baseline processRow
	waitResourceRecord(ctx, t, dir, "baseline footprint", func(s summary) bool {
		baseline = resourceRowForPID(s.Largest, pid)
		return baseline.Footprint > 0
	})
	if baseline.PPID != registration.PID || baseline.RootPID != registration.PID || baseline.ParentName == "" ||
		baseline.Started <= 0 || baseline.Group != registration.Group || baseline.SessionID != sessionID ||
		baseline.TurnID != turnID || baseline.ToolID != toolID {
		t.Fatalf("unexpected baseline attribution: %+v", baseline)
	}
	if _, err := fmt.Fprintln(stdin, "grow"); err != nil {
		t.Fatal(err)
	}
	if line := readLine(); line != "grown" {
		t.Fatalf("resource helper reply = %q, want grown", line)
	}
	warn.Store(true)
	r.pressure <- struct{}{}
	waitResourceRecord(ctx, t, dir, "growth during active turn", func(s summary) bool {
		row := resourceRowForPID(s.Growing, pid)
		if s.Pressure != PressureWarning || row.GrowthBytes == 0 {
			return false
		}
		if row.Started != baseline.Started || row.RootPID != registration.PID || row.TurnID != turnID ||
			row.Footprint < baseline.Footprint+resourceHelperAllocation/2 || row.GrowthBytes < resourceHelperAllocation/2 ||
			s.AfterTurnCount != 0 {
			t.Fatalf("unexpected growth during active turn: %+v", s)
		}
		return true
	})

	warn.Store(false)
	r.Record(Event{Kind: "turn_end", SessionID: sessionID, TurnID: turnID})
	r.pressure <- struct{}{}
	waitResourceRecord(ctx, t, dir, "process alive after turn", func(s summary) bool {
		return resourceRowForPID(s.AfterTurn, pid).Started == baseline.Started
	})
	if err := stdin.Close(); err != nil {
		t.Fatal(err)
	}
	err = root.Wait()
	waited = true
	if err != nil {
		t.Fatal(err)
	}
	registration.Kind = "root_exit"
	r.Record(registration)
	r.pressure <- struct{}{}
	waitResourceRecord(ctx, t, dir, "process exit after turn", func(s summary) bool {
		gone := resourceRowForPID(s.ObservedGone, pid)
		return gone.Started == baseline.Started && gone.RootPID == registration.PID &&
			gone.TurnID == turnID && resourceRowForPID(s.AfterTurn, pid).PID == 0
	})
}

func TestRecorderDoesNotSampleContinuouslyWhileIdle(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		r := New(dir, nil, func(err error) { t.Error(err) })
		var calls atomic.Int32
		r.sampleOwned = func(_ samplingRequest) (SampleData, error) {
			calls.Add(1)
			return SampleData{Pressure: PressureNormal}, nil
		}
		done := make(chan struct{})
		defer close(done)
		go r.run(done)
		time.Sleep(2 * activeInterval)
		synctest.Wait()
		if got := calls.Load(); got != 1 {
			t.Fatalf("idle sampler ran %d times, want only the baseline", got)
		}
	})
}

func TestRecorderAdaptsSamplingToPressureAndRecovery(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("KONG_PREFERENCES_PATH", filepath.Join(dir, "preferences.json"))
	synctest.Test(t, func(t *testing.T) {
		r := New(dir, nil, func(err error) { t.Error(err) })
		var calls atomic.Int32
		var critical atomic.Bool
		r.sampleOwned = func(_ samplingRequest) (SampleData, error) {
			calls.Add(1)
			level := PressureNormal
			if critical.Load() {
				level = PressureCritical
			}
			return SampleData{Pressure: level}, nil
		}
		r.Record(Event{Kind: "turn_start", SessionID: "s", TurnID: "t"})
		done := make(chan struct{})
		defer close(done)
		go r.run(done)
		advance := func(d time.Duration) { time.Sleep(d); synctest.Wait() }
		advance(time.Millisecond)
		if calls := calls.Load(); calls != 1 {
			t.Fatalf("initial samples = %d", calls)
		}
		advance(14 * time.Second)
		if calls := calls.Load(); calls != 1 {
			t.Fatalf("unexpected early normal sample: %d", calls)
		}
		advance(time.Second)
		if calls := calls.Load(); calls != 2 {
			t.Fatalf("normal samples = %d", calls)
		}
		critical.Store(true)
		r.pressure <- struct{}{}
		synctest.Wait()
		// The first notification samples immediately. Repeated notifications
		// and concurrent lifecycle writes share the next scheduled scan.
		if calls := calls.Load(); calls != 3 {
			t.Fatalf("first pressure notification: got %d samples, want 3", calls)
		}
		for range 9 {
			advance(30 * time.Millisecond)
			select {
			case r.pressure <- struct{}{}:
			default:
			}
			synctest.Wait()
		}
		r.Record(Event{Kind: "tool_start", SessionID: "s", TurnID: "t"})
		advance(eventBatchDelay)
		if calls := calls.Load(); calls != 3 {
			t.Fatalf("pressure burst triggered %d extra scans", calls-3)
		}
		advance(4*time.Second - 9*30*time.Millisecond - eventBatchDelay)
		if calls := calls.Load(); calls != 5 {
			t.Fatalf("critical samples = %d", calls)
		}
		critical.Store(false)
		r.Record(Event{Kind: "turn_end", SessionID: "s", TurnID: "t"})
		r.pressure <- struct{}{}
		synctest.Wait()
		advance(settlePeriod + activeInterval)
		settled := calls.Load()
		advance(2 * activeInterval)
		if calls := calls.Load(); settled <= 6 || calls != settled {
			t.Fatalf("samples at rest: %d then %d", settled, calls)
		}
	})
}

func TestResourceRecorderProcessHelper(t *testing.T) {
	switch os.Getenv("KONG_RESOURCE_RECORDER_TEST_HELPER") {
	case "root":
		worker := resourceHelperCommand(t.Context(), t, "worker")
		worker.Stdin, worker.Stdout = os.Stdin, os.Stdout
		if err := worker.Run(); err != nil {
			t.Fatal(err)
		}
	case "worker":
		scanner := bufio.NewScanner(os.Stdin)
		fmt.Println(os.Getpid())
		if !scanner.Scan() || scanner.Text() != "grow" {
			return
		}
		memory := make([]byte, resourceHelperAllocation)
		for i := 0; i < len(memory); i += os.Getpagesize() {
			memory[i] = 1
		}
		fmt.Println("grown")
		scanner.Scan() // Wait for stdin to close while retaining the allocation.
		runtime.KeepAlive(memory)
	}
}

func resourceHelperCommand(ctx context.Context, t *testing.T, mode string) *exec.Cmd {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, executable, "-test.run=^TestResourceRecorderProcessHelper$")
	cmd.Env = append(os.Environ(), "KONG_RESOURCE_RECORDER_TEST_HELPER="+mode)
	cmd.Stderr = os.Stderr
	return cmd
}

func waitResourceRecord(ctx context.Context, t *testing.T, dir, observation string, match func(summary) bool) {
	t.Helper()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	path := filepath.Join(dir, "resource-diagnostics", "server.jsonl")
	for {
		data, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		for _, line := range bytes.Split(data[:bytes.LastIndexByte(data, '\n')+1], []byte{'\n'}) {
			if len(line) == 0 {
				continue
			}
			var record summary
			if err := json.Unmarshal(line, &record); err != nil {
				t.Fatal(err)
			}
			if record.Kind == "sample" && match(record) {
				return
			}
		}
		select {
		case <-ticker.C:
		case <-ctx.Done():
			t.Fatalf("waiting for %s: %v\n%s", observation, ctx.Err(), data)
		}
	}
}

func resourceRowForPID(rows []processRow, pid int) processRow {
	for _, row := range rows {
		if row.PID == pid {
			return row
		}
	}
	return processRow{}
}

func TestProtectionRecordsHostNotificationsAndIsolatesSessionsWithDetailsOff(t *testing.T) {
	dir := t.TempDir()
	prefs := filepath.Join(dir, "preferences.json")
	t.Setenv("KONG_PREFERENCES_PATH", prefs)
	if err := os.WriteFile(prefs, []byte(`{"developer":{"enabled":false}}`), 0600); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		r := New(dir, nil, func(err error) { t.Error(err) })
		var calls, scans int
		level := PressureCritical
		hits := make(chan Exceedance, 8)
		r.ConfigureProtection(ProtectionOptions{HostID: "test-host",
			Limits: func(id string) Limits {
				return Limits{Mode: ModeEnforce, MemoryBytes: 100}
			},
			OnExceeded: func(e Exceedance) { hits <- e },
		})
		r.sampleOwned = func(req samplingRequest) (SampleData, error) {
			calls++
			result := SampleData{Pressure: level}
			if req.withTable {
				scans++
				result.Live = map[int]int64{7: 70, 8: 80}
				for pid, root := range req.roots {
					footprint := uint64(30)
					if pid == 7 && level == PressureCritical {
						footprint = 101
					}
					result.Processes = append(result.Processes, Process{PID: pid, Started: root.Started,
						SessionID: root.SessionID, Footprint: footprint, FootprintAvailable: true})
				}
			}
			return result, nil
		}
		done := make(chan struct{})
		defer close(done)
		go r.run(done)
		advance := func(d time.Duration) { time.Sleep(d); synctest.Wait() }
		advance(20 * time.Second)
		if calls != 1 || scans != 0 {
			t.Fatalf("idle critical scans = %d, sample calls = %d", scans, calls)
		}
		r.notePressure(PressureEvent{At: time.Now(), Flags: PressureFlagCritical})
		r.notePressure(PressureEvent{At: time.Now(), Flags: PressureFlagWarning | PressureFlagNormal})
		advance(eventBatchDelay)
		if calls != 2 || scans != 0 || len(hits) != 0 {
			t.Fatalf("host-only pressure scans = %d, calls = %d, exceedances = %d", scans, calls, len(hits))
		}
		r.Record(Event{Kind: "root_start", Group: "terminal", SessionID: "a", PID: 7, Started: 70})
		r.Record(Event{Kind: "root_start", Group: "terminal", SessionID: "b", PID: 8, Started: 80})
		advance(pressureInterval)
		if len(hits) != 1 {
			t.Fatalf("expected a single directed exceedance, got %d", len(hits))
		}
		if event := <-hits; event.SessionID != "a" || event.MemoryBytes != 101 {
			t.Fatalf("wrong exceedance: %+v", event)
		}
		advance(pressureInterval)
		if len(hits) != 0 {
			t.Fatal("repeated exceedance while the same work was still over quota")
		}

		if _, err := os.Stat(filepath.Join(dir, "resource-diagnostics", "server.jsonl")); !os.IsNotExist(err) {
			t.Fatalf("detailed diagnostics still enabled: %v", err)
		}
		var content []byte
		for _, name := range []string{"protection.previous.jsonl", "protection.jsonl"} {
			log, err := os.ReadFile(filepath.Join(dir, "resource-diagnostics", name))
			if err != nil {
				t.Fatal(err)
			}
			content = append(content, log...)
		}
		for _, fragment := range [][]byte{
			[]byte(`"host_id":"test-host"`), []byte(`"notification_flags":7`),
			[]byte(`"highest_notified_pressure":"critical"`), []byte(`"normal_notified":true`),
			[]byte(`"kind":"session_resource_exceeded"`),
		} {
			if !bytes.Contains(content, fragment) {
				t.Errorf("protection log lacks %s: %s", fragment, content)
			}
		}
	})
}

func TestProtectionTimerFindsContinuousCPUWithoutHostPressure(t *testing.T) {
	dir := t.TempDir()
	prefs := filepath.Join(dir, "preferences.json")
	t.Setenv("KONG_PREFERENCES_PATH", prefs)
	if err := os.WriteFile(prefs, []byte(`{"developer":{"enabled":false}}`), 0600); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		r := New(dir, nil, func(err error) { t.Error(err) })
		var scans int
		hits := make(chan Exceedance, 8)
		r.ConfigureProtection(ProtectionOptions{Limits: func(string) Limits {
			return Limits{Mode: ModeEnforce, CPUPercent: 35, CPUWindow: 4 * time.Second}
		}, OnExceeded: func(e Exceedance) { hits <- e }})
		now := time.Now()
		r.sampleOwned = func(req samplingRequest) (SampleData, error) {
			data := SampleData{Pressure: PressureNormal}
			if req.withTable {
				scans++
				if scans <= 3 {
					data.Live = map[int]int64{7: 70}
					data.Processes = []Process{{PID: 7, Started: 70, RootPID: 7, RootStarted: 70,
						SessionID: "a", CPUAvailable: true, CPUNanos: uint64(time.Since(now))}}
				} else {
					data.Live = map[int]int64{}
				}
			}
			return data, nil
		}
		r.Record(Event{Kind: "root_start", Group: "terminal", SessionID: "a", PID: 7, Started: 70})
		done := make(chan struct{})
		defer close(done)
		go r.run(done)
		time.Sleep(4 * time.Second)
		synctest.Wait()
		if len(hits) != 1 {
			t.Fatalf("no periodic CPU protection event after %d scans", scans)
		}
		event := <-hits
		if !event.CPUExceeded || event.CPUPercent != 100 || event.SessionID != "a" {
			t.Fatalf("unexpected CPU exceedance: %+v", event)
		}
		time.Sleep(20 * time.Second)
		synctest.Wait()
		if scans != 4 {
			t.Fatalf("expected a final scan then idle, saw %d scans", scans)
		}
	})
}

func TestProtectionSignalRequiresCurrentSessionBinding(t *testing.T) {
	r := New(t.TempDir(), nil, nil)
	id, err := ProcessIdentity(os.Getpid())
	if err != nil || id.Started <= 0 {
		t.Fatalf("identity = %+v, %v", id, err)
	}
	registration := Event{Kind: "root_start", Group: "terminal", SessionID: "a", PID: id.PID, Started: id.Started}
	r.Record(registration)
	r.ownership = newOwnershipSnapshot(time.Now().Add(-time.Millisecond), []Process{
		{PID: id.PID, Started: id.Started, RootPID: id.PID, RootStarted: id.Started, SessionID: "a"},
	})

	var calls int
	signal := func() error { calls++; return nil }
	if err := r.WithOwnedIdentity("a", id, signal); err != nil || calls != 1 {
		t.Fatalf("verified operation: calls=%d, err=%v", calls, err)
	}
	registration.SessionID = "b"
	r.Record(registration)
	if err := r.WithOwnedIdentity("a", id, signal); err != nil || calls != 1 {
		t.Fatalf("stale operation after rebind: calls=%d, err=%v", calls, err)
	}
}

func TestProtectionTransitionIsRecordedWithoutDiagnosticLogging(t *testing.T) {
	dir := t.TempDir()
	prefs := filepath.Join(dir, "preferences.json")
	t.Setenv("KONG_PREFERENCES_PATH", prefs)
	if err := os.WriteFile(prefs, []byte(`{"developer":{"enabled":false}}`), 0600); err != nil {
		t.Fatal(err)
	}
	r := New(dir, nil, func(err error) { t.Error(err) })
	r.ConfigureProtection(ProtectionOptions{HostID: "execution-host"})
	r.sampleOwned = func(req samplingRequest) (SampleData, error) {
		if req.withTable {
			t.Error("recording a phase should not scan processes")
		}
		return SampleData{Pressure: PressureNormal}, nil
	}
	r.RecordProtectionTransition(Exceedance{SessionID: "session-a", TurnID: "turn-a", At: time.Now()}, "paused", "stop_unconfirmed")
	stop := r.Start()
	stop()
	log, err := os.ReadFile(filepath.Join(dir, "resource-diagnostics", "protection.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(log, []byte(`"kind":"session_resource_transition"`)) ||
		!bytes.Contains(log, []byte(`"phase":"paused","reason":"stop_unconfirmed"`)) {
		t.Fatalf("missing transition in log: %s", log)
	}
}

func TestProtectionDiscoversBackgroundCommandAfterTurnEnded(t *testing.T) {
	dir := t.TempDir()
	prefs := filepath.Join(dir, "preferences.json")
	t.Setenv("KONG_PREFERENCES_PATH", prefs)
	if err := os.WriteFile(prefs, []byte(`{"developer":{"enabled":false}}`), 0600); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		r := New(dir, nil, func(err error) { t.Error(err) })
		hits := make(chan Exceedance, 4)
		r.ConfigureProtection(ProtectionOptions{Limits: func(string) Limits { return Limits{Mode: ModeEnforce, MemoryBytes: 1} }, OnExceeded: func(e Exceedance) { hits <- e }})
		r.SetDiscovery(func([]Process, map[int]Event) map[int]MarkerOwnership { return nil })
		scans := 0
		var exited bool
		r.sampleOwned = func(req samplingRequest) (SampleData, error) {
			data := SampleData{Pressure: PressureNormal}
			if req.withTable && req.discover != nil {
				scans++
				data.Live = map[int]int64{7: 70}
				if scans >= 2 && !exited {
					data.Live[8] = 80
					data.Processes = []Process{{PID: 8, Started: 80, RootPID: 8, RootStarted: 80, SessionID: "a", Footprint: 16, FootprintAvailable: true}}
				}
			}
			return data, nil
		}
		done := make(chan struct{})
		defer close(done)
		go r.run(done)
		synctest.Wait()
		r.Record(Event{Kind: "root_start", Group: "codex", PID: 7, Started: 70})
		for _, kind := range []string{"turn_start", "tool_start", "turn_end"} {
			r.Record(Event{Kind: kind, Group: "codex", SessionID: "a", TurnID: "short"})
		}
		time.Sleep(9 * time.Second)
		synctest.Wait()
		if len(hits) != 1 || (<-hits).SessionID != "a" {
			t.Fatalf("missed background job after turn ended; scans %d", scans)
		}
		exited = true
		time.Sleep(5 * time.Second)
		synctest.Wait()
		settled := scans
		time.Sleep(20 * time.Second)
		synctest.Wait()
		if scans != settled {
			t.Fatalf("idle after exit scanned %d more times", scans-settled)
		}
	})
}
