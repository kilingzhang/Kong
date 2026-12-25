package main

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"kong/internal/kongrpc"
)

// What is known about a project's changes stays on screen until its computer
// has answered again, and an answer from before the last change is not taken.
func TestGitStateStaysWhileItRefreshes(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	gw := a.setTestAgentService(h.svc)
	ctrl := a.chatCtrl()
	root := t.TempDir()

	asked := 0
	var meanwhile func()
	gw.Handle("fs.git_summary", func(context.Context, string, json.RawMessage) (any, error) {
		asked++
		answer := kongrpc.FSGitSummaryOutput{IsRepo: true, Root: root, Branch: fmt.Sprintf("look-%d", asked)}
		if do := meanwhile; do != nil {
			meanwhile = nil
			do()
		}
		return answer, nil
	})
	look := func() (string, bool) {
		sum, loading, _ := ctrl.AgentGitSummaryForServer(localServerID, root, "HEAD", false)
		return sum.Branch, loading
	}
	look()
	if branch, _ := look(); branch != "look-1" || asked != 1 {
		t.Fatalf("the first look shows %q after %d questions", branch, asked)
	}

	ctrl.InvalidateGitStateForRepo(localServerID, root)
	meanwhile = func() {
		if branch, loading := look(); branch != "look-1" || !loading {
			t.Errorf("while the answer is on its way the app shows %q (loading %v)", branch, loading)
		}
	}
	look()
	if branch, _ := look(); branch != "look-2" || asked != 2 {
		t.Fatalf("after a change the app shows %q after %d questions", branch, asked)
	}

	// The project changes once more before the answer to the first question.
	ctrl.InvalidateGitStateForRepo(localServerID, root)
	meanwhile = func() { ctrl.InvalidateGitStateForRepo(localServerID, root) }
	look()
	if branch, _ := look(); branch != "look-4" {
		t.Errorf("the app kept %q, an answer from before the change", branch)
	}
}
