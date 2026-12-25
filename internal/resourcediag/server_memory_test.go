//go:build darwin || windows

package resourcediag

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestRecorderGivesMemoryBackUnderPressure(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		r := New(dir, nil, func(err error) { t.Error(err) })
		var short atomic.Bool
		r.sampleOwned = func(samplingRequest) (SampleData, error) {
			if short.Load() {
				return SampleData{Pressure: PressureWarning}, nil
			}
			return SampleData{Pressure: PressureNormal}, nil
		}
		var released atomic.Int32
		r.SetMemoryFuncs(func() ServerMemory { return ServerMemory{LiveBytes: 4711} }, func() { released.Add(1) })
		done := make(chan struct{})
		defer close(done)
		go r.run(done)
		notice := func(after time.Duration, want int32) {
			t.Helper()
			time.Sleep(after)
			r.pressure <- struct{}{}
			time.Sleep(pressureInterval)
			synctest.Wait()
			if got := released.Load(); got != want {
				t.Fatalf("memory was given back %d times, want %d", got, want)
			}
		}
		notice(time.Second, 0) // back to normal
		short.Store(true)
		notice(time.Second, 1)
		notice(time.Minute, 1)
		notice(releaseInterval, 2)
	})
	log, err := os.ReadFile(filepath.Join(dir, "resource-diagnostics", "server.jsonl"))
	if err != nil || !bytes.Contains(log, []byte(`"live_bytes":4711`)) {
		t.Fatalf("the records do not say what the memory is made of: %v\n%s", err, log)
	}
}

func TestHeapProfileReplacesTheLastOne(t *testing.T) {
	dir := t.TempDir()
	var path string
	for range 2 {
		var err error
		if path, err = WriteHeapProfile(dir); err != nil {
			t.Fatal(err)
		}
	}
	info, err := os.Stat(path)
	if err != nil || info.Size() == 0 {
		t.Fatalf("no profile at %s: %v", path, err)
	}
	if files := Files(dir); len(files) != 1 || !slices.ContainsFunc(files, func(f string) bool { return strings.HasSuffix(f, heapProfileName) }) {
		t.Fatalf("files for a diagnostic report: %v", files)
	}
	if memory := ReadServerMemory(); memory.HeapBytes == 0 || memory.Goroutines == 0 {
		t.Fatalf("the runtime reported %+v", memory)
	}
}
