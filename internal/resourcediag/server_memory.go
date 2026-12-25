package resourcediag

import (
	"errors"
	"os"
	"runtime/debug"
	"runtime/metrics"
	"runtime/pprof"
	"time"
)

// ServerMemory says what the memory of the server process is made of.
type ServerMemory struct {
	// LiveBytes is what the last garbage collection found in use.
	LiveBytes uint64 `json:"live_bytes"`
	// HeapBytes is what the heap holds, garbage included.
	HeapBytes uint64 `json:"heap_bytes"`
	// FreeBytes is empty heap that was not given back to the system.
	FreeBytes  uint64 `json:"free_bytes"`
	StackBytes uint64 `json:"stack_bytes"`
	Goroutines uint64 `json:"goroutines"`
	// HistoryBytes is the stored size of the chats kept in memory.
	HistoryBytes int64 `json:"history_bytes"`
	Histories    int   `json:"histories"`
	// FolderBytes is what is kept of the files in shared folders.
	FolderBytes int64 `json:"folder_bytes"`
}

// ReadServerMemory reads the counters of the Go runtime. It stops nothing.
func ReadServerMemory() ServerMemory {
	samples := []metrics.Sample{
		{Name: "/gc/heap/live:bytes"},
		{Name: "/memory/classes/heap/objects:bytes"},
		{Name: "/memory/classes/heap/free:bytes"},
		{Name: "/memory/classes/heap/stacks:bytes"},
		{Name: "/sched/goroutines:goroutines"},
	}
	metrics.Read(samples)
	value := func(i int) uint64 {
		if samples[i].Value.Kind() != metrics.KindUint64 {
			return 0
		}
		return samples[i].Value.Uint64()
	}
	return ServerMemory{LiveBytes: value(0), HeapBytes: value(1), FreeBytes: value(2), StackBytes: value(3), Goroutines: value(4)}
}

const heapProfileName = "heap.pprof"

// WriteHeapProfile replaces the heap profile next to the resource logs and
// returns its path. It names functions and sizes, and no content.
func WriteHeapProfile(stateDir string) (string, error) {
	fileMu.Lock()
	defer fileMu.Unlock()
	root, err := makeLogDirectory(stateDir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	_ = root.Remove(heapProfileName)
	f, err := root.OpenFile(heapProfileName, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	return f.Name(), errors.Join(pprof.WriteHeapProfile(f), f.Close())
}

// releaseInterval keeps a computer that stays short of memory from having the
// server drop its caches, and read them again, all the time.
const releaseInterval = 5 * time.Minute

// SetMemoryFuncs installs, before Start, what reads the memory of the server
// and what lets go of its caches when the system runs short of memory.
func (r *Recorder) SetMemoryFuncs(read func() ServerMemory, release func()) {
	if r != nil {
		r.readMemory, r.releaseMemory = read, release
	}
}

// releaseUnderPressure gives memory back to the system. The work happens beside
// the sampler, which must not wait for a garbage collection.
func (r *Recorder) releaseUnderPressure(now time.Time) {
	if r.releaseMemory == nil || (!r.releasedAt.IsZero() && now.Sub(r.releasedAt) < releaseInterval) {
		return
	}
	r.releasedAt = now
	go func() {
		r.releaseMemory()
		debug.FreeOSMemory()
	}()
}
