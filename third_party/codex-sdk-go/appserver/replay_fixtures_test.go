package appserver_test

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/dominicnunez/codex-sdk-go/appserver/replay"
)

func TestCodexSDKReplayAllFixtures(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join("testdata", "replay", "*", "codex_transcript.ndjson"))
	if err != nil {
		t.Fatalf("glob fixtures: %v", err)
	}
	slices.Sort(paths)
	if len(paths) < 28 {
		t.Fatalf("expected at least 28 replay fixtures, found %d: %v", len(paths), paths)
	}

	for _, p := range paths {
		scenario := filepath.Base(filepath.Dir(p))
		t.Run(scenario, func(t *testing.T) {
			tr, err := replay.LoadTranscript(p)
			if err != nil {
				t.Fatalf("LoadTranscript(%s): %v", p, err)
			}
			if tr.Start.Provider != "codex" {
				t.Fatalf("expected provider codex, got %q", tr.Start.Provider)
			}

			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()

			summary, err := replay.ReplayTranscript(ctx, tr)
			if err != nil {
				t.Fatalf("ReplayTranscript(%s): %v", scenario, err)
			}
			assertScenarioReplayInvariants(t, scenario, summary)
		})
	}
}

func assertScenarioReplayInvariants(t *testing.T, scenario string, s *replay.ReplaySummary) {
	t.Helper()
	if err := replay.VerifyScenario(scenario, s); err != nil {
		t.Fatalf("%s: %v", scenario, err)
	}
}
