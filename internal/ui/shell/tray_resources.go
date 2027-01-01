package shell

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/resourcediag"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

const trayResourceInterval = time.Second

type trayResourceMonitor struct {
	server  trayResourceTarget
	cancel  context.CancelFunc
	readout trayResourceReadout
}

type trayResourceTarget struct {
	pid       int
	startedAt int64
}

type trayResourceReadout struct {
	app, server trayProcessReadout
}

type trayProcessReadout struct {
	cpu, memory string
}

func trayLocalResourceTarget(snap TrayServerSnapshot) trayResourceTarget {
	if !snap.IsLocalUnix || !snap.Connected || !snap.Running || snap.PID <= 0 || snap.StartedAt.IsZero() {
		return trayResourceTarget{}
	}
	return trayResourceTarget{pid: snap.PID, startedAt: snap.StartedAt.UnixMicro()}
}

func (ctl *Controller) syncTrayResources() {
	panel := &ctl.TrayPanel
	w := panel.win
	if w == nil || w.IsDestroyed() || !w.IsVisible() {
		return
	}
	server := trayLocalResourceTarget(ctl.host.TrayServerSnapshot())
	if panel.resources != nil && panel.resources.server == server {
		return
	}
	ctl.stopTrayResources()
	ctx, cancel := context.WithCancel(context.Background())
	monitor := &trayResourceMonitor{server: server, cancel: cancel}
	panel.resources = monitor
	go pollTrayResources(ctx, server, func(readout trayResourceReadout) {
		mygo.RunOnMain(func() {
			if panel.resources == monitor && !w.IsDestroyed() {
				monitor.readout = readout
				live.Changed()
			}
		})
	})
}

func (ctl *Controller) stopTrayResources() {
	if monitor := ctl.TrayPanel.resources; monitor != nil {
		monitor.cancel()
		ctl.TrayPanel.resources = nil
	}
}

func pollTrayResources(ctx context.Context, server trayResourceTarget, publish func(trayResourceReadout)) {
	appPID := os.Getpid()
	ticker := time.NewTicker(trayResourceInterval)
	defer ticker.Stop()
	var previousApp, previousServer resourcediag.Process
	var previousAt time.Time
	var displayed trayResourceReadout
	for ctx.Err() == nil {
		now := time.Now()
		appSample := resourcediag.SampleProcess(appPID)
		var serverSample resourcediag.Process
		if server.pid > 0 {
			serverSample = resourcediag.SampleProcess(server.pid)
			// The process must have existed when Kong Server reported its startup.
			if serverSample.Started > server.startedAt {
				serverSample = resourcediag.Process{}
			}
		}
		elapsed := now.Sub(previousAt)
		readout := trayResourceReadout{
			app:    formatTrayProcessUsage(previousApp, appSample, elapsed),
			server: formatTrayProcessUsage(previousServer, serverSample, elapsed),
		}
		previousApp, previousServer, previousAt = appSample, serverSample, now
		if readout != displayed {
			displayed = readout
			publish(readout)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func formatTrayProcessUsage(previous, current resourcediag.Process, elapsed time.Duration) trayProcessReadout {
	var reading trayProcessReadout
	if current.FootprintAvailable {
		reading.memory = fmt.Sprintf("%.1f MB", float64(current.Footprint)/1_000_000)
	}
	if elapsed > 0 && current.PID == previous.PID && current.Started == previous.Started &&
		current.CPUAvailable && previous.CPUAvailable && current.CPUNanos >= previous.CPUNanos {
		percent := 100 * float64(current.CPUNanos-previous.CPUNanos) / float64(elapsed)
		reading.cpu = fmt.Sprintf("%.1f%%", percent)
	}
	return reading
}

// renderTrayResources shows how much of the processor and the memory the app and
// the server take.
func (ctl *Controller) renderTrayResources(p kit.Palette, tx locales.Messages) {
	const cpuW, memoryW = 56, 78
	number := s.Of(s.NoShrink(true), s.TextAlign(s.End), s.SingleLine(true))
	ui.Column().Key("tray-resources").Style(s.Width(s.Fill), s.Height(trayResourceBlockHeight), s.NoShrink(true), s.Padding(3, 9), s.Gap(3), s.Justify(s.Center)).Children(func() {
		line := s.Of(s.Width(s.Fill), s.Gap(8))
		ui.Row().Style(line).Children(func() {
			head := s.Of(s.FontSize(kit.FontCaption), s.TextColor(p.Muted))
			ui.Text(tx.TrayResourceTitle()).Style(s.Grow(1), s.MinWidth(0), head, s.FontWeight(kit.WeightMedium), s.SingleLine(true))
			ui.Text(tx.TrayResourceCPU()).Style(number, head, s.Width(cpuW)).Tooltip(tx.TrayResourceCPUDetail())
			ui.Text(tx.TrayResourceMemory()).Style(number, head, s.Width(memoryW)).Tooltip(tx.TrayResourceMemoryDetail())
		})
		process := func(name string, of func(trayResourceReadout) trayProcessReadout) {
			reads := live.Of(func() trayProcessReadout {
				if monitor := ctl.TrayPanel.resources; monitor != nil {
					return of(monitor.readout)
				}
				return trayProcessReadout{}
			})
			value := func(width float32, of func(trayProcessReadout) string) {
				ui.Text(func() string { return cmp.Or(of(reads()), "–") }).Style(number, s.Width(width), s.FontSize(kit.FontLabel), s.FontFeatures("tnum"),
					s.TextColor(p.Text), s.When(func() bool { return of(reads()) == "" }, s.TextColor(p.Muted)))
			}
			ui.Row().Style(line).Children(func() {
				ui.Text(name).Style(s.Grow(1), s.MinWidth(0), s.FontSize(kit.FontLabel), s.SingleLine(true), s.TextColor(p.Text))
				value(cpuW, func(r trayProcessReadout) string { return r.cpu })
				value(memoryW, func(r trayProcessReadout) string { return r.memory })
			})
		}
		process(tx.AppName(), func(r trayResourceReadout) trayProcessReadout { return r.app })
		process(tx.ServerTitle(), func(r trayResourceReadout) trayProcessReadout { return r.server })
	})
}
