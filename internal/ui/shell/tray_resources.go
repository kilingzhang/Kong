package shell

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/resourcediag"
	"kong/internal/ui/kit"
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
				w.Invalidate()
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

func (ctl *Controller) renderTrayResources(c *ui.Context, fc *trayPanelFrameCtx) {
	p, tx := fc.p, fc.tx
	var readout trayResourceReadout
	if monitor := ctl.TrayPanel.resources; monitor != nil {
		readout = monitor.readout
	}
	ui.Column(c.Key("tray-resources")).FillWidth().Height(trayResourceBlockHeight).Shrink(0).
		Padding(3, 9).Gap(3).Justify(ui.Center).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, tx.TrayResourceTitle()).Grow(1).MinWidth(0).FontSize(kit.FontCaption).FontWeight(kit.WeightMedium).SingleLine().TextColor(p.Muted)
			ui.Text(c, tx.TrayResourceCPU()).Width(56).Shrink(0).TextAlign(ui.End).FontSize(kit.FontCaption).TextColor(p.Muted).
				Tooltip(tx.TrayResourceCPUDetail())
			ui.Text(c, tx.TrayResourceMemory()).Width(78).Shrink(0).TextAlign(ui.End).FontSize(kit.FontCaption).TextColor(p.Muted).
				Tooltip(tx.TrayResourceMemoryDetail())
		})
		for _, row := range []struct {
			name    string
			reading trayProcessReadout
		}{
			{name: tx.AppName(), reading: readout.app},
			{name: tx.ServerTitle(), reading: readout.server},
		} {
			ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, row.name).Grow(1).MinWidth(0).FontSize(kit.FontLabel).SingleLine().TextColor(p.Text)
				trayResourceValue(c, row.reading.cpu, 56, fc)
				trayResourceValue(c, row.reading.memory, 78, fc)
			})
		}
	})
}

func trayResourceValue(c *ui.Context, value string, width float32, fc *trayPanelFrameCtx) {
	color := fc.p.Text
	if value == "" {
		value = "–"
		color = fc.p.Muted
	}
	ui.Text(c, value).Width(width).Shrink(0).TextAlign(ui.End).
		FontSize(kit.FontLabel).FontFeatures("tnum").SingleLine().TextColor(color)
}
