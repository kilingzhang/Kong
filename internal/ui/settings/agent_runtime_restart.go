package settings

import (
	"context"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"kong/internal/agentproto"
	"kong/internal/ui/kit"
	"kong/locales"
)

// agentRuntimeRestartUIState tracks the shared "Restart now" control for one agent.
type agentRuntimeRestartUIState struct {
	Busy        bool
	ConfirmOpen bool
	Cancel      ui.Handle
	Message     string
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
	st.Err = ""
	s.host.InvalidateAllWindows()

	if gw == nil || !gw.HasControlBackendFor(sid) {
		st.Busy = false
		s.host.InvalidateAllWindows()
		return
	}
	gen := gw.ServerGenFor(sid)
	gw.RunAgentRPC(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		var resp agentproto.ProviderRuntimeRestartResponse
		_, err := gw.CallServerNode(ctx, sid, "provider.runtime.restart", map[string]any{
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
				st.Message = runtimeRestartFeedback(s.host.Msg(), resp.Result.Restarted, resp.Result.Deferred, force)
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

// renderAgentRuntimeRestartRow renders the shared "Restart now" row inside an agent's
// Advanced options card. A busy agent asks for confirmation before being interrupted.
func (s *Controller) renderAgentRuntimeRestartRow(c *ui.Context, p kit.Palette, driver string) {
	tx := s.host.Tx(c)
	st := s.runtimeRestartStateFor(driver)
	hasControlBackend := s.host.HasControlBackendFor(s.SettingsPreviewServerID())

	kit.SettingsRow(c, p, tx.AgentRuntimeRestartTitle(), tx.AgentRuntimeRestartDesc(), func() {
		kit.SettingsButton(c, "agent-restart-"+driver, p, tx.AgentRuntimeRestartAction()).
			Disabled(st.Busy || !hasControlBackend).
			OnClick(func() { s.runProviderRuntimeRestart(driver, false) })
	})
	if st.Err != "" {
		ui.Text(c, st.Err).FontSize(11.5).TextColor(p.Danger).SingleLine().Ellipsis("…").FillWidth().Padding(0, 0, 8, 0)
	} else if st.Message != "" {
		ui.Text(c, st.Message).FontSize(11.5).TextColor(p.Success).SingleLine().Ellipsis("…").FillWidth().Padding(0, 0, 8, 0)
	}

	if st.ConfirmOpen {
		s.renderRuntimeUninstallDialog(c, p, &st.Cancel, runtimeUninstallDialogArgs{
			keyPrefix: "agent-restart-confirm-" + driver, open: &st.ConfirmOpen,
			title: tx.AgentRuntimeRestartConfirmTitle(), detail: tx.AgentRuntimeRestartConfirmDetail(),
			confirmLabel: tx.AgentRuntimeRestartAction(),
			onConfirm:    func() { s.runProviderRuntimeRestart(driver, true) },
		})
	}
}
