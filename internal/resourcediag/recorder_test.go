package resourcediag

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestResourceSummaryUsesProcessIdentityAndSharedOwnership(t *testing.T) {
	now := time.Now()
	first := SampleData{Pressure: "normal", SwapAvailable: true, SwapInBytes: 100,
		Processes: []Process{
			{PID: 22, Started: 100, RootPID: 22, RootStarted: 100, Group: "codex", Footprint: 20, FootprintAvailable: true},
			{PID: 23, Started: 101, RootPID: 22, RootStarted: 100, Group: "codex", Footprint: 10, FootprintAvailable: true},
		}}
	var history sampleHistory
	roots := map[int]Event{22: {Group: "codex"}}
	history.summarize(now, first, roots, nil)
	second := first
	second.Processes = append([]Process(nil), first.Processes...)
	second.Processes[0].Footprint = 40
	second.Processes[1].Started++
	second.Processes[1].Footprint = 11
	second.SwapInBytes += 400
	row := history.summarize(now.Add(2*time.Second), second, roots, nil)
	if row.SwapInPerSecond == nil || *row.SwapInPerSecond != 200 || row.Groups["codex"].Count != 2 ||
		row.Groups["codex"].FootprintBytes != 51 || row.Groups["codex"].Descendants != 1 || row.Groups["codex"].DescendantFootprint != 11 ||
		len(row.Growing) == 0 || row.Growing[0].GrowthBytes != 20 ||
		row.Largest[0].SessionID != "" {
		t.Fatalf("unreliable sample: %+v", row)
	}
}

func TestResourceFileRotationAndExport(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 4; i++ {
		if err := appendBatch(dir, "server", bytes.Repeat([]byte{'a' + byte(i)}, 16), 20); err != nil {
			t.Fatal(err)
		}
	}
	files := Files(dir)
	if len(files) != 2 {
		t.Fatalf("got files %v", files)
	}
	for _, path := range files {
		if info, err := os.Stat(path); err != nil || info.Size() != 16 || info.Mode().Perm() != 0600 {
			t.Fatalf("%s: %v %v", filepath.Base(path), info, err)
		}
	}
}

func TestSettlingSessionKeepsOnlyItsOwnChildren(t *testing.T) {
	now := time.Now()
	var h sampleHistory
	roots := map[int]Event{1: {Group: "codex"}, 2: {Group: "acp", SessionID: "a"}}
	processes := []Process{
		{PID: 1, Started: 10, RootPID: 1, RootStarted: 10, Group: "codex"},
		{PID: 2, Started: 20, RootPID: 2, RootStarted: 20, Group: "acp"},
		{PID: 3, Started: 30, PPID: 1, RootPID: 1, RootStarted: 10, Group: "codex"},
		{PID: 4, Started: 40, PPID: 2, RootPID: 2, RootStarted: 20, Group: "acp"},
	}
	h.summarize(now, SampleData{Processes: processes}, roots, nil)
	row := h.summarize(now.Add(time.Second), SampleData{Processes: processes}, roots, map[turnKey]bool{{"a", "one"}: true})
	row.setActiveTurns(map[turnKey]bool{{"a", "two"}: true, {"b", "three"}: true})
	if len(row.AfterTurn) != 1 || row.AfterTurn[0].PID != 4 || row.AfterTurn[0].SessionID != "a" || row.AfterTurn[0].TurnID != "" ||
		row.ActiveTurnCount != 2 || row.ActiveTurns[0] != (activeTurn{"a", "two"}) {
		t.Fatalf("incorrect ownership with overlapping turns: %+v", row)
	}
}

func TestServerResourceCollectionFollowsPreferences(t *testing.T) {
	path := filepath.Join(t.TempDir(), "preferences.json")
	pref := loggingPreference{path: path}
	if !pref.enabled() {
		t.Fatal("fresh state should collect diagnostics")
	}
	for _, tc := range []struct {
		json string
		want bool
	}{
		{`{"developer":{"enabled":false}}`, false},
		{`{"developer":{"enabled":true}}`, true},
		{`{`, false},
	} {
		// The app atomically replaces preferences.json.
		if err := os.WriteFile(path+".new", []byte(tc.json), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path+".new", path); err != nil {
			t.Fatal(err)
		}
		if got := pref.enabled(); got != tc.want || pref.enabled() != tc.want {
			t.Fatalf("collection enabled = %t, want %t for %s", got, tc.want, tc.json)
		}
	}
}
