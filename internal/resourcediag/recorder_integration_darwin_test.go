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
	r.sample = func(roots map[int]string, retained map[int]Process) (SampleData, error) {
		data, err := SampleTracked(roots, retained)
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
		r.sample = func(_ map[int]string, _ map[int]Process) (SampleData, error) {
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
		r.sample = func(_ map[int]string, _ map[int]Process) (SampleData, error) {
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
