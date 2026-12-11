package agentsvc

import (
	"context"
	"testing"
	"time"

	"kong/internal/agentproto"
)

type samplingMockDriver struct {
	*crossEngineSteerMockDriver
	text string
}

func (d *samplingMockDriver) SampleThreadText(context.Context, ThreadSampleRequest) (ThreadSampleResult, error) {
	return ThreadSampleResult{Text: d.text}, nil
}

func (d *samplingMockDriver) CancelThreadSample(string) {}

func (d *samplingMockDriver) LatestCompletedTurnID(context.Context, agentproto.Session, agentproto.Project) (string, error) {
	return "", nil
}

// A sampled suggestion once re-locked runtimeMu on its own goroutine, which
// froze the whole server after a finished Codex turn.
func TestSampledPromptSuggestionReleasesRuntimeLock(t *testing.T) {
	svc, err := New(Options{StateDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	svc.RegisterDriver(&samplingMockDriver{
		crossEngineSteerMockDriver: &crossEngineSteerMockDriver{name: agentproto.DriverCodex},
		text:                       "run the tests",
	})
	svc.SetPromptSuggestionsEnabled(true)
	proj, _, err := svc.AddProject("SampleProj", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := svc.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: proj.ID, Title: "Sampled", Engine: agentproto.EngineCodex,
	})
	if err != nil {
		t.Fatal(err)
	}

	svc.maybeSamplePromptSuggestion(sess, "thread-1", "turn-1", TurnOutcome{}, false, false)

	// TryLock keeps a regression a test failure instead of a hung test binary.
	deadline := time.Now().Add(5 * time.Second)
	for stored := ""; stored != "run the tests"; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("sampled suggestion never landed; runtimeMu is stuck")
		}
		if svc.turnRT.runtimeMu.TryLock() {
			stored = svc.turnRT.promptSuggestions[sess.ID].Text
			svc.turnRT.runtimeMu.Unlock()
		}
	}
	// Closing a service with a stuck lock would hang, so only close on success.
	if err := svc.Close(); err != nil {
		t.Fatal(err)
	}
}
