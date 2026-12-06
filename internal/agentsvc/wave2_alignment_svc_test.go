//go:build !ios && !android

package agentsvc

import (
	"strings"
	"testing"

	"kong/internal/agentproto"
)

func TestNormalizeFileChangeDiffForPatchFiles(t *testing.T) {
	patchBody := "--- a/foo.go\n+++ b/foo.go\n@@ -1 +1 @@\n-old\n+new\n"
	diff, add, del, trunc := NormalizeFileChangeDiffForPathWithLimit("testdata/fix.patch", "add", patchBody, false, 64*1024)
	if trunc || add != 5 || del != 0 {
		t.Fatalf("add .patch got add=%d del=%d trunc=%v diff=%q", add, del, trunc, diff)
	}
	if !strings.Contains(diff, "+--- a/foo.go") || !strings.Contains(diff, "+-old") {
		t.Fatalf("expected plain + wrapped lines for added .patch file, got %q", diff)
	}
}

func TestGoalPauseAndWakePreservesResumeOnWake(t *testing.T) {
	svc := newPropService(t, Options{})
	dir := t.TempDir()
	proj, _, err := svc.AddProject("goal-wake", dir)
	if err != nil {
		t.Fatalf("AddProject: %v", err)
	}
	sess, _, err := svc.CreateSession(proj.ID, "", "gpt-5.4", "medium")
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	_, _, err = svc.store.UpdateSession(sess.ID, func(st *agentproto.Session) {
		st.Schedulers.Goal = &agentproto.GoalState{
			Status:    "active",
			Objective: "complete work",
		}
	})
	if err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}
	child, _, err := svc.CreateSession(proj.ID, "", "gpt-5.4", "medium")
	if err != nil {
		t.Fatalf("CreateSession(child): %v", err)
	}
	_, _, err = svc.store.UpdateSession(child.ID, func(st *agentproto.Session) {
		st.Lineage.WakeParentSessionID = sess.ID
	})
	if err != nil {
		t.Fatalf("UpdateSession(child): %v", err)
	}

	svc.pauseActiveGoalOnKernelStop(sess.ID, "paused", "continuation failed")
	afterPause, _, ok := svc.store.FindSession(sess.ID)
	if !ok || afterPause.Schedulers.Goal == nil || afterPause.Schedulers.Goal.Status != "paused" || !afterPause.Schedulers.Goal.ResumeOnWake {
		t.Fatalf("expected paused goal with ResumeOnWake=true, got %+v", afterPause.Schedulers.Goal)
	}

	_, _ = svc.wakeSessionDetailed(t.Context(), sess.ID, "child done", nil, nil)
	afterWake, _, ok := svc.store.FindSession(sess.ID)
	if !ok || afterWake.Schedulers.Goal == nil || afterWake.Schedulers.Goal.Status != "active" || afterWake.Schedulers.Goal.ResumeOnWake {
		t.Fatalf("expected reactivated goal with ResumeOnWake=false, got %+v", afterWake.Schedulers.Goal)
	}
}
