package shell

import (
	"context"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"kong/internal/resourcediag"
	"kong/internal/testpreview"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

func TestTrayResourceReadings(t *testing.T) {
	first := resourcediag.Process{
		PID: 5, Started: 12, CPUNanos: uint64(time.Second), CPUAvailable: true,
		Footprint: 42_500_000, FootprintAvailable: true,
	}
	if got := formatTrayProcessUsage(resourcediag.Process{}, first, time.Second); got != (trayProcessReadout{memory: "42.5 MB"}) {
		t.Fatalf("first sample = %+v", got)
	}
	if got := formatTrayProcessUsage(first, first, time.Second); got.cpu != "0.0%" {
		t.Fatalf("idle CPU = %q", got.cpu)
	}
	busy := first
	busy.CPUNanos += uint64(2500 * time.Millisecond)
	if got := formatTrayProcessUsage(first, busy, 2*time.Second); got.cpu != "125.0%" {
		t.Fatalf("multi-core CPU = %q", got.cpu)
	}
	busy.Started++
	if got := formatTrayProcessUsage(first, busy, time.Second); got.cpu != "" {
		t.Fatalf("reused PID inherited CPU history: %q", got.cpu)
	}
}

func TestTrayResourcesOnlyUseLocalServer(t *testing.T) {
	snap := TrayServerSnapshot{Connected: true, Running: true, IsLocalUnix: true, PID: 41, StartedAt: time.Unix(400, 0)}
	if got := trayLocalResourceTarget(snap); got != (trayResourceTarget{pid: 41, startedAt: snap.StartedAt.UnixMicro()}) {
		t.Fatalf("local target = %+v", got)
	}
	snap.IsLocalUnix = false
	if got := trayLocalResourceTarget(snap); got != (trayResourceTarget{}) {
		t.Fatalf("remote PID used as local target: %+v", got)
	}
}

func TestTrayPanelResourceReadout(t *testing.T) {
	ctl, host := newTrayTestController("en", kit.MotionOff)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctl.TrayPanel.resources = &trayResourceMonitor{cancel: cancel, readout: trayResourceReadout{
		app:    trayProcessReadout{cpu: "0.8%", memory: "122.6 MB"},
		server: trayProcessReadout{cpu: "125.7%", memory: "83.1 MB"},
	}}
	tt := testpreview.NewTester(t, ctl.TrayPanelView, TrayPanelWidth, TrayPanelRootHeight)
	for _, value := range []string{"Resource use", "CPU", "Memory", "0.8%", "122.6 MB", "125.7%", "83.1 MB"} {
		if !tt.HasText(value) {
			t.Errorf("missing %q in %v", value, tt.Texts())
		}
	}
	ctl.TrayPanel.resources.readout.server = trayProcessReadout{}
	host.language = "zh-Hans"
	live.Changed()
	tt.Frame()
	if tt.HasText("125.7%") || tt.HasText("83.1 MB") || !tt.HasText("–") || !tt.HasText("资源占用") || !tt.HasText("内存") {
		t.Fatalf("missing localized unavailable state in %v", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	if ctl.TrayPanel.resources != nil || ctx.Err() != context.Canceled {
		t.Fatal("closing the tray left the resource sampling active")
	}
}
