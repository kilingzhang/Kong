//go:build windows

package daemonctl

import (
	"testing"

	"golang.org/x/sys/windows"
)

func TestLiftToNormalPriorityUndoesWhatAScheduledTaskGives(t *testing.T) {
	self := windows.CurrentProcess()
	if err := windows.SetPriorityClass(self, windows.BELOW_NORMAL_PRIORITY_CLASS); err != nil {
		t.Fatal(err)
	}
	if err := setProcessPriority(windows.ProcessIoPriority, 1); err != nil {
		t.Fatal(err)
	}
	if err := setProcessPriority(windows.ProcessPagePriority, 2); err != nil {
		t.Fatal(err)
	}

	LiftToNormalPriority()

	if class, err := windows.GetPriorityClass(self); err != nil || class != windows.NORMAL_PRIORITY_CLASS {
		t.Errorf("priority class %#x, %v; want normal", class, err)
	}
	if io, err := processPriority(windows.ProcessIoPriority); err != nil || io != normalIOPriority {
		t.Errorf("disk priority %d, %v; want %d", io, err, normalIOPriority)
	}
	if memory, err := processPriority(windows.ProcessPagePriority); err != nil || memory != normalMemoryPriority {
		t.Errorf("memory priority %d, %v; want %d", memory, err, normalMemoryPriority)
	}
}

func TestLiftToNormalPriorityLeavesMoreAlone(t *testing.T) {
	self := windows.CurrentProcess()
	if err := windows.SetPriorityClass(self, windows.ABOVE_NORMAL_PRIORITY_CLASS); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.SetPriorityClass(self, windows.NORMAL_PRIORITY_CLASS) }()

	LiftToNormalPriority()

	if class, err := windows.GetPriorityClass(self); err != nil || class != windows.ABOVE_NORMAL_PRIORITY_CLASS {
		t.Errorf("priority class %#x, %v; want above normal", class, err)
	}
}
