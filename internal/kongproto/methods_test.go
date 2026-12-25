package kongproto

import (
	"strings"
	"testing"
	"time"
)

func TestMethodTableDeclaresUsableMethods(t *testing.T) {
	methods := Methods()
	if len(methods) < 200 {
		t.Fatalf("method table has %d entries; expected every Kong RPC method", len(methods))
	}
	for i, m := range methods {
		if i > 0 && methods[i-1].Name >= m.Name {
			t.Fatalf("Methods() not sorted at %q", m.Name)
		}
		if strings.Count(m.Name, ".") < 1 || strings.ToLower(m.Name) != m.Name && !strings.Contains(m.Name, "consumeResetCredit") {
			t.Errorf("%q: method names are dotted lower-case paths", m.Name)
		}
		if _, ok := ParseLane(m.Lane.String()); !ok {
			t.Errorf("%q: lane %d has no wire name", m.Name, m.Lane)
		}
		if m.Lane == LaneBulk || m.Lane == LaneJob {
			if m.Budget() != 0 && m.Deadline == 0 {
				t.Errorf("%q: transfers and jobs have no total budget unless set explicitly", m.Name)
			}
			if m.Order != "" && m.Lane == LaneJob && m.Name != "remotehost.prelogin.install" {
				t.Errorf("%q: what waits for a job may wait for minutes", m.Name)
			}
			continue
		}
		if b := m.Budget(); b <= 0 || (b > time.Minute && !m.Long) {
			t.Errorf("%q: budget %s outside (0, 1m]", m.Name, b)
		}
		if got, ok := LookupMethod(m.Name); !ok || got != m {
			t.Errorf("%q: LookupMethod mismatch", m.Name)
		}
	}
	if _, ok := LookupMethod("no.such.method"); ok {
		t.Fatal("LookupMethod found an undeclared method")
	}
}

func TestLanePoliciesKeepInteractiveAhead(t *testing.T) {
	in, nm, bg, bulk, job := LaneInteractive.Policy(), LaneNormal.Policy(), LaneBackground.Policy(), LaneBulk.Policy(), LaneJob.Policy()
	if !(in.Priority > nm.Priority && nm.Priority > bg.Priority && bg.Priority > bulk.Priority) {
		t.Fatalf("lane priorities must be interactive > normal > background > bulk: %d %d %d %d", in.Priority, nm.Priority, bg.Priority, bulk.Priority)
	}
	if bg.NewPerSecond <= 0 || bg.Concurrent > nm.Concurrent {
		t.Fatalf("background lane must be rate limited and narrower than normal: %+v", bg)
	}
	if bulk.Deadline != 0 || job.Deadline != 0 {
		t.Fatalf("transfers and jobs have no total deadline, got %s and %s", bulk.Deadline, job.Deadline)
	}
	if job.Concurrent <= 4*bulk.Concurrent {
		t.Fatalf("jobs are held back like transfers: %+v", job)
	}
}

// What a job returns goes behind smaller messages once it is large, like the
// content of files.
func TestLargeResultsOfJobsGoLast(t *testing.T) {
	spec, _ := LookupMethod("remote.exec")
	if spec.DataLane(1<<10) != LaneJob || spec.DataLane(1<<20) != LaneBulk {
		t.Fatalf("a job's result travels at %s, a large one at %s", spec.DataLane(1<<10), spec.DataLane(1<<20))
	}
}

// Requests that nothing depends on once held up all others of an app: a Git
// push on one computer kept a click waiting on another.
func TestLongWorkHoldsUpNoOtherRequest(t *testing.T) {
	for _, name := range []string{
		"capability.invoke", "devices.sync", "fs.git_action", "fs.git_checkout", "mesh.peers.reconcile", "mesh.profile.sync",
		"remotehost.capture.stop", "remotehost.stop_all", "remotehost.window.snapshot", "workspace.capability", "worktree.remove",
	} {
		if spec, ok := LookupMethod(name); !ok || spec.Order != "" {
			t.Errorf("%s: runs in the order %q", name, spec.Order)
		}
	}
}

// The list of the computers waited 4.9 s for its turn behind checks and syncs
// of the same phone, while somebody looked at it.
func TestWhatSomebodyWaitsForIsNoBackgroundWork(t *testing.T) {
	for _, name := range []string{
		"device.state", "mesh.device.resources", "mesh.nodes.list", "mesh.peers.reconcile", "p2p.probe", "usage.summary",
	} {
		if spec, ok := LookupMethod(name); !ok || spec.Lane == LaneBackground {
			t.Errorf("%s waits behind background work", name)
		}
	}
}

// A command in a project on another computer was cut off after the 10 s of its
// lane, although it may run for up to ten minutes.
func TestProjectCommandsHaveTimeForTheirOwnLimit(t *testing.T) {
	longest := RemoteExecMaxTimeoutMs * time.Millisecond
	for _, name := range []string{"workspace.exec", "workspace.hook", "session.hook", "workspace.git"} {
		if spec, ok := LookupMethod(name); !ok || spec.Budget() <= longest {
			t.Errorf("%s: budget %s does not cover a command of %s", name, spec.Budget(), longest)
		}
	}
}

// Saving a file had 15 s for the way too, which a slow road needs several times
// over for what is sent at once.
func TestSavingAFileHasTimeOnASlowRoad(t *testing.T) {
	const atOnce, slowRoad = 2 << 20, 25 << 10 // bytes, bytes per second
	need := atOnce / slowRoad * time.Second
	for _, name := range []string{"wsfs.write", "fs.write"} {
		if spec, ok := LookupMethod(name); !ok || spec.Budget() < need {
			t.Errorf("%s: budget %s, a slow road needs %s", name, spec.Budget(), need)
		}
	}
}

// The answers to renewals waited behind the file data of the same computer
// until its turn was stopped.
func TestTheRenewalOfALentFolderGoesBeforeItsFiles(t *testing.T) {
	renew, _ := LookupMethod("wsfs.lease.renew")
	for _, name := range []string{"wsfs.read", "wsfs.read_bulk", "wsfs.write", "fs.read"} {
		spec, ok := LookupMethod(name)
		if !ok || spec.Lane.Policy().Priority >= renew.Lane.Policy().Priority {
			t.Errorf("%s is sent before or with a renewal", name)
		}
	}
}

func TestAgentTurnSteerBudgetCoversProviderRestart(t *testing.T) {
	spec, ok := LookupMethod("agent.turn.steer")
	if !ok {
		t.Fatal("agent.turn.steer is not declared")
	}
	if got := spec.Budget(); got < 30*time.Second {
		t.Fatalf("agent.turn.steer budget = %s; a confirmed provider restart must not time out mid-switch", got)
	}
}
