package main

import (
	"context"
	"log"
	"path/filepath"
	"runtime"
	"time"

	"github.com/egoist/mygo"

	"kong/internal/agentproto"
	"kong/internal/client/gateway"
	"kong/internal/deviceapps"
	"kong/internal/healthreport"
)

// startPhoneReports makes the phone report its own data, Health, Location,
// Alarms, and Home, to its own server while its app runs, so a bot can read
// the last report when the phone is not in front. One scheduler serves every
// kind and keeps what it owes on disk, so a relaunch reports what is
// overdue at once. Only an iPhone takes part.
func (a *app) startPhoneReports(service deviceapps.Service) {
	if runtime.GOOS != "ios" || a.subsystems.healthReports != nil || !service.ReportsData() {
		return
	}
	store := healthreport.NewFileStore(filepath.Join(a.chatCtrl().AgentStateDir(), "phone-reports.json"))
	reporter := healthreport.New(service, a.sendPhoneReport, store, a.gwMgr().LocalDeviceName, a.bots().ClientID, time.Now, log.Printf)
	a.subsystems.healthReports = reporter
	mygo.App.OnDidBecomeActive(reporter.AppActive)
	mygo.App.OnDidResignActive(reporter.AppBackground)
	reporter.Start()
}

// sendPhoneReport delivers one report to the user's own server, the
// computer this phone is bound to.
func (a *app) sendPhoneReport(ctx context.Context, report agentproto.BotPhoneReport) error {
	return a.gwMgr().CallServerNode(ctx, gateway.LocalServerID, "agent.bots.phone.report", report, nil)
}
