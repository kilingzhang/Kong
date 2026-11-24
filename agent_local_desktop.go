//go:build !ios && !android

package main

import (
	"context"
	"github.com/egoist/mygo"
	"kong/internal/agentsvc"
	"kong/internal/kongd"
)

func (a *app) ensureLocalAgentSvc() localAgentService {
	if a.agent.localSvc != nil {
		return a.agent.localSvc
	}
	svc, err := agentsvc.New(agentsvc.Options{
		Version: "0.1.0",
		Diag:    a.recordDiag,
		OnIndexChanged: func(snap agentsvc.IndexSnapshot) {
			apply := func() {
				a.applyAgentIndex(snap)
				a.invalidateAllWindows()
			}
			if a.runtimeReady {
				mygo.RunOnMain(apply)
			} else {
				apply()
			}
		},
		OnSessionEvent: func(ev agentsvc.SessionEvent) {
			apply := func() {
				a.applyAgentSessionEvent(ev)
				a.invalidateAllWindows()
			}
			if a.runtimeReady {
				mygo.RunOnMain(apply)
			} else {
				apply()
			}
		},
		OnTitleEvent: func(ev agentsvc.TitleEvent) {
			a.handleAgentTitleEvent(ev)
		},
		OnBinaryStateChanged: func(st agentsvc.CodexBinaryState) {
			a.runOnCodexBinaryMain(func() {
				a.applyCodexBinaryState(st)
				a.invalidateAllWindows()
			})
		},
		OnAntigravityBinaryStateChanged: func(st agentsvc.CodexBinaryState) {
			a.runOnCodexBinaryMain(func() {
				a.applyAntigravityBinaryState(st)
				a.invalidateAllWindows()
			})
		},
		OnAntigravityStatusChanged: func(st agentsvc.AntigravityStatus) {
			a.runOnCodexBinaryMain(func() {
				a.applyAntigravityStatus(localServerID, st)
				a.invalidateAllWindows()
			})
		},
		OnClaudeStatusChanged: func(st agentsvc.ClaudeStatus) {
			a.runOnCodexBinaryMain(func() {
				a.applyClaudeStatus(localServerID, st)
				a.invalidateAllWindows()
			})
		},
		OnExternalCLIBinaryStateChanged: func(st agentsvc.CodexBinaryState) {
			a.runOnCodexBinaryMain(func() {
				a.applyExternalCLIBinaryState(st)
				a.invalidateAllWindows()
			})
		},
		OnKongCLIStateChanged: func(st agentsvc.KongCLICommandState) {
			a.runOnCodexBinaryMain(func() {
				a.applyKongCLIState(st)
				a.invalidateAllWindows()
			})
		},
	})
	if err != nil {
		a.recordDiag("agent", "local_service_init_failed", diagnosticErrorFields(err))
		return nil
	}
	if _, schedErr := kongd.AttachSchedulingRuntime(svc, kongd.SchedulingRuntimeOptions{}); schedErr != nil {
		a.recordDiag("agent", "local_scheduling_init_failed", diagnosticErrorFields(schedErr))
	}
	svc.SetPromptSuggestionsEnabled(a.prefs.Developer.PromptSuggestions)
	svc.ConfigureArchivePolicy(context.Background(), agentsvc.ArchivePolicyConfig{
		SettledAfter: a.prefs.Archive.AutoArchiveSettledAfter,
	})
	a.agent.localSvc = svc
	return svc
}

func (a *app) setTestAgentService(svc *agentsvc.Service) {
	a.agent.localSvc = nil
	if svc != nil {
		a.agent.localSvc = svc
		a.applyAgentIndex(svc.Index())
		a.agent.daemon = svc.Status(context.Background())
		a.agent.daemonLoaded = true
		a.applyAntigravityStatus(localServerID, svc.AntigravityStatus(context.Background()))
		a.applyCodexBinaryState(svc.CodexBinaryStatus(context.Background()))
		a.applyAntigravityBinaryState(svc.AntigravityBinaryStatus(context.Background()))
		a.applyExternalCLIRuntimesMap(svc.ExternalCLIRuntimesStatus(context.Background()))
		a.applyKongCLIState(svc.KongCLIStatus(context.Background()))
		a.applyAgentArchivePolicy(svc.ArchivePolicy())
	}
}
