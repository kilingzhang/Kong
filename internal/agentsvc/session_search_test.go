//go:build !ios && !android

package agentsvc

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"kong/internal/aiprovider"
	"kong/internal/sessionsearch"
)

type recordingNoulEvaluator struct {
	mu        sync.Mutex
	sizes     []int
	lastState string
	answer    func(digest string) float64
}

func (f *recordingNoulEvaluator) ID() string       { return "recording" }
func (f *recordingNoulEvaluator) Protocol() string { return "noul" }
func (f *recordingNoulEvaluator) TestConnection(context.Context) (aiprovider.ProbeResult, error) {
	return aiprovider.ProbeResult{OK: true}, nil
}

func (f *recordingNoulEvaluator) EvaluateNoul(_ context.Context, req aiprovider.NoulRequest) (aiprovider.NoulResponse, error) {
	return f.respond(req), nil
}

func (f *recordingNoulEvaluator) EvaluateNoulBestEffort(_ context.Context, req aiprovider.NoulRequest) (aiprovider.NoulResponse, error) {
	return f.respond(req), nil
}

func (f *recordingNoulEvaluator) respond(req aiprovider.NoulRequest) aiprovider.NoulResponse {
	state, _ := req.State.(string)
	f.mu.Lock()
	f.sizes = append(f.sizes, len(req.Questions))
	f.lastState = state
	f.mu.Unlock()
	answers := make(map[string]aiprovider.NoulAnswer, len(req.Questions))
	for key := range req.Questions {
		var idx int
		_, _ = fmt.Sscanf(key, "s%d", &idx)
		score := 0.9
		if f.answer != nil {
			score = f.answer(semanticDigestForIndex(state, idx))
		}
		answers[key] = aiprovider.NoulAnswer{Type: "noul", Noul: score}
	}
	return aiprovider.NoulResponse{Answers: answers}
}

func semanticDigestForIndex(state string, idx int) string {
	prefix := fmt.Sprintf("SESSION %d| ", idx)
	for _, line := range strings.Split(state, "\n") {
		if strings.HasPrefix(line, prefix) {
			return strings.TrimPrefix(line, prefix)
		}
	}
	return ""
}

func TestEvaluateSemanticChunkBuildsStateAndMapsOffset(t *testing.T) {
	t.Parallel()

	eval := &recordingNoulEvaluator{answer: func(string) float64 { return 0.8 }}
	part := []semanticCandidate{
		{meta: sessionsearch.Meta{ID: "s1"}, digest: "s1| First task"},
		{meta: sessionsearch.Meta{ID: "s2"}, digest: "s2| Second task"},
	}
	answers, err := evaluateSemanticChunk(context.Background(), eval, "deploy the fix", 5, part)
	if err != nil {
		t.Fatal(err)
	}
	if answers[5] != 0.8 || answers[6] != 0.8 {
		t.Fatalf("expected offset scores at 5 and 6, got %+v", answers)
	}
	if !strings.Contains(eval.lastState, `USER_QUERY| "deploy the fix"`) {
		t.Fatalf("missing quoted query in state: %q", eval.lastState)
	}
	if !strings.Contains(eval.lastState, "SESSION 0| s1| First task") {
		t.Fatalf("missing session line in state: %q", eval.lastState)
	}
}

func TestRunSemanticSessionSearchChunksAndFiltersThreshold(t *testing.T) {
	t.Parallel()

	candidates := make([]semanticCandidate, 85)
	for i := range candidates {
		candidates[i] = semanticCandidate{
			meta:   sessionsearch.Meta{ID: fmt.Sprintf("sess-%d", i)},
			digest: fmt.Sprintf("sess-%d| Task %d", i, i),
		}
	}
	eval := &recordingNoulEvaluator{answer: func(string) float64 { return 0.9 }}
	svc := &Service{}
	hits, used, notice := svc.runSemanticSessionSearch(context.Background(), eval, "task", candidates)
	if !used || notice != "" {
		t.Fatalf("expected semantic result, used=%v notice=%q", used, notice)
	}
	if len(hits) != len(candidates) {
		t.Fatalf("expected %d hits, got %d", len(candidates), len(hits))
	}
	eval.mu.Lock()
	sizes := append([]int(nil), eval.sizes...)
	eval.mu.Unlock()
	if len(sizes) != 3 {
		t.Fatalf("expected 3 chunks, got %v", sizes)
	}
	total := 0
	for _, size := range sizes {
		total += size
	}
	if total != len(candidates) {
		t.Fatalf("expected chunk sizes to cover all candidates, got %v", sizes)
	}

	lowHigh := []semanticCandidate{
		{
			meta:   sessionsearch.Meta{ID: "low"},
			digest: "low| LOW unrelated",
			turn:   sessionsearch.Turn{TurnID: "t-low", User: "unrelated prompt"},
		},
		{
			meta:   sessionsearch.Meta{ID: "high"},
			digest: "high| HIGH relevant",
			turn:   sessionsearch.Turn{TurnID: "t-high", User: "relevant prompt"},
		},
	}
	eval = &recordingNoulEvaluator{answer: func(digest string) float64 {
		if strings.Contains(digest, "LOW") {
			return 0.4
		}
		return 0.7
	}}
	hits, used, notice = svc.runSemanticSessionSearch(context.Background(), eval, "relevant", lowHigh)
	if !used || notice != "" {
		t.Fatalf("expected semantic result, used=%v notice=%q", used, notice)
	}
	if len(hits) != 1 || hits[0].SessionID != "high" {
		t.Fatalf("expected only the high-score hit, got %+v", hits)
	}
	if hits[0].Score != 0.7 || hits[0].Source != "semantic" || hits[0].TurnID != "t-high" || hits[0].Subtitle != "relevant prompt" {
		t.Fatalf("unexpected semantic hit: %+v", hits[0])
	}
}

func TestSemanticCandidatesCapAndOrder(t *testing.T) {
	t.Parallel()

	metas := make([]sessionsearch.Meta, 130)
	for i := range metas {
		metas[i] = sessionsearch.Meta{
			ID:        fmt.Sprintf("sess-%03d", i),
			Title:     fmt.Sprintf("Task %03d", i),
			UpdatedAt: int64(i),
		}
	}
	literal := []sessionsearch.Hit{{SessionID: "sess-120", Score: 1.0}}
	candidates := semanticCandidates("task", metas, literal, nil)
	if len(candidates) != sessionSearchMaxCandidates {
		t.Fatalf("expected cap %d, got %d", sessionSearchMaxCandidates, len(candidates))
	}
	if candidates[0].meta.ID != "sess-120" {
		t.Fatalf("expected literal hit first, got %s", candidates[0].meta.ID)
	}
}
