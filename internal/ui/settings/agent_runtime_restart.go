package settings

import (
	"context"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// agentRuntimeRestartUIState tracks the shared "Restart now" control for one agent.
type agentRuntimeRestartUIState struct {
	Busy        bool
	ConfirmOpen bool
	Message     string
	Kept        bool // a process stayed because it owns a running service
	Err         string
}

func (s *Controller) runtimeRestartStateFor(driver string) *agentRuntimeRestartUIState {
	if s.AgentRuntimeRestart == nil {
		s.AgentRuntimeRestart = make(map[string]*agentRuntimeRestartUIState)
	}
	st := s.AgentRuntimeRestart[driver]
	if st == nil {
		st = &agentRuntimeRestartUIState{}
		s.AgentRuntimeRestart[driver] = st
	}
	return st
}

// runtimeRestartFeedback selects the status line for a completed restart request.
func runtimeRestartFeedback(tx locales.Messages, restarted, deferred, force bool) string {
	switch {
	case deferred && !force:
		return ""
	case deferred:
		// Even a confirmed restart leaves a process alone that owns a service,
		// such as a dev server the agent started.
		return tx.AgentRuntimeRestartKept()
	case restarted:
		return tx.AgentRuntimeRestartDone()
	default:
		return tx.AgentRuntimeRestartNothing()
	}
}

// runProviderRuntimeRestart asks the daemon to restart driver's background processes.
// Without force the daemon defers when work is in flight; the caller then confirms and retries.
func (s *Controller) runProviderRuntimeRestart(driver string, force bool) {
	gw := s.host.GWMgr()
	rt := s.host.ProviderRuntime()
	sid := kit.NormalizeServerID(s.SettingsPreviewServerID())
	st := s.runtimeRestartStateFor(driver)
	st.Busy = true
	st.Message = ""
	st.Kept = false
	st.Err = ""
	s.host.InvalidateAllWindows()

	if gw == nil || !gw.HasControlBackendFor(sid) {
		st.Busy = false
		s.host.InvalidateAllWindows()
		return
	}
	gen := gw.ServerGenFor(sid)
	gw.RunAgentRPC(func() {
		ctx := context.Background()
		var resp agentproto.ProviderRuntimeRestartResponse
		err := gw.CallServerNode(ctx, sid, "provider.runtime.restart", map[string]any{
			"driver": driver,
			"force":  force,
		}, &resp)
		apply := func() {
			if gw.ServerGenFor(sid) != gen {
				st.Busy = false
				return
			}
			st.Busy = false
			if err != nil {
				st.Err = err.Error()
			} else {
				st.ConfirmOpen = resp.Result.Deferred && !force
				st.Kept = resp.Result.Deferred && force
				st.Message = runtimeRestartFeedback(s.host.Tx(), resp.Result.Restarted, resp.Result.Deferred, force)
			}
			s.host.InvalidateAllWindows()
		}
		if rt.RuntimeReady {
			mygo.RunOnMain(apply)
		} else {
			apply()
		}
	})
}

// renderAgentRuntimeRestartRow is the "Restart now" row among an agent's
// advanced options. A busy agent asks for confirmation before being interrupted.
func (s *page) renderAgentRuntimeRestartRow(p kit.Palette, driver string) {
	tx := s.host.Tx()
	st := s.runtimeRestartStateFor(driver)
	kit.SettingsRow(p, tx.AgentRuntimeRestartTitle(), tx.AgentRuntimeRestartDesc(), func() {
		kit.SettingsButton("agent-restart-"+driver, p, tx.AgentRuntimeRestartAction()).
			Disabled(live.Of(func() bool { return st.Busy || !s.host.HasControlBackendFor(s.target) })).
			OnClick(func() { s.runProviderRuntimeRestart(driver, false) })
	})
	said := func() string { return kit.FirstNonEmptyString(st.Err, st.Message) }
	live.Show(func() bool { return said() != "" }, func() {
		ui.Text(live.Of(said)).Style(style.FontSize(kit.FontLabel), style.Width(style.Fill), style.PaddingBottom(8), style.TextColor(live.Of(func() style.Color {
			switch {
			case st.Err != "":
				return p.Danger
			case st.Kept:
				return p.Warning
			}
			return p.Success
		})))
	})

	shut := func() { st.ConfirmOpen = false }
	question{
		key: "agent-restart-confirm-" + driver, open: live.Field(func() *bool { return &st.ConfirmOpen }), shut: shut,
		words: func() (string, string) {
			return tx.AgentRuntimeRestartConfirmTitle(), tx.AgentRuntimeRestartConfirmDetail()
		},
		answers: func(size style.Attr) {
			kit.SettingsButton("agent-restart-confirm-"+driver+"-cancel", p, tx.CodexBinCancelAction()).Style(size).OnClick(shut)
			kit.SettingsDangerButton("agent-restart-confirm-"+driver+"-confirm", p, tx.AgentRuntimeRestartAction()).Style(size).OnClick(func() {
				shut()
				s.runProviderRuntimeRestart(driver, true)
			})
		},
	}.show(p)
}
