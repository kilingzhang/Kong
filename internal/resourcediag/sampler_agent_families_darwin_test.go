//go:build darwin && !ios

package resourcediag

import (
	"slices"
	"testing"

	"golang.org/x/sys/unix"
)

func TestHostAgentFamiliesUseUIDExactNamesAndParent(t *testing.T) {
	const uid = 501
	entry := func(pid, parent int32, owner uint32, name string) unix.KinfoProc {
		var p unix.KinfoProc
		p.Proc.P_pid = pid
		p.Eproc.Ppid = parent
		p.Eproc.Pcred.P_ruid = owner
		copy(p.Proc.P_comm[:], name)
		return p
	}

	table := []unix.KinfoProc{
		entry(31, 10, uid, "claude"),
		entry(32, 10, uid, "claude"),
		entry(33, 10, uid, "codex"),
		entry(34, 99, uid, "codex"),
		entry(35, 99, uid, "codex"),
		entry(36, 10, uid+1, "claude"),
		entry(37, 10, uid, "codex-wrapper"),
		entry(10, 1, uid, "agentsvc.test"),
	}
	for parent := int32(20); parent > 11; parent-- {
		table = append(table, entry(100+parent, parent, uid, "codex"))
	}

	want := []HostAgentFamily{
		{Executable: "claude", ParentPID: 10, ParentName: "agentsvc.test", Count: 2},
		{Executable: "codex", ParentPID: 99, Count: 2},
		{Executable: "codex", ParentPID: 10, ParentName: "agentsvc.test", Count: 1},
		{Executable: "codex", ParentPID: 12, Count: 1},
		{Executable: "codex", ParentPID: 13, Count: 1},
		{Executable: "codex", ParentPID: 14, Count: 1},
		{Executable: "codex", ParentPID: 15, Count: 1},
		{Executable: "codex", ParentPID: 16, Count: 1},
	}
	if got := hostAgentFamilies(table, uid); !slices.Equal(got, want) {
		t.Fatalf("host CLI families = %+v, want %+v", got, want)
	}
}
