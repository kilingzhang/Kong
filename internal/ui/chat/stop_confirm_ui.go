package chat

import ()

// AgentStopConfirm stores the modal confirmation state for stopping the active
// turn from the composer.
type AgentStopConfirm struct {
	Open      bool
	SessionID string
}

// AgentRequestStopTurn opens the confirmation dialog without interrupting the
// running turn yet.
func (a *Controller) AgentRequestStopTurn(sessionID string) {
	if a == nil || sessionID == "" {
		return
	}
	a.State.MediaModals.StopConfirm = AgentStopConfirm{
		Open:      true,
		SessionID: sessionID,
	}
	a.Host.InvalidateAllWindows()
}

func (a *Controller) closeAgentStopConfirm() {
	a.State.MediaModals.StopConfirm = AgentStopConfirm{}
	a.Host.InvalidateAllWindows()
}

// AgentStopConfirmOverlay asks whether to stop the turn.
func (a *Controller) AgentStopConfirmOverlay() {
	l, st := a.lookHere(), func() *AgentStopConfirm { return &a.State.MediaModals.StopConfirm }
	l.asks(asked{
		Key: "agent-stop-confirm", Width: 380, Open: func() *bool { return &st().Open }, Shut: a.closeAgentStopConfirm,
		Title: l.Tx.AgentStopConfirmTitle(), Body: l.Tx.AgentStopConfirmBody(),
		Answers: []answerButton{
			{Key: "agent-stop-confirm-cancel", Label: l.Tx.AgentStopConfirmCancel(), Run: a.closeAgentStopConfirm},
			{Key: "agent-stop-confirm-action", Label: l.Tx.AgentStopConfirmAction(), Danger: true, Run: func() {
				chat := st().SessionID
				a.closeAgentStopConfirm()
				if chat != "" {
					a.AgentInterruptTurn(chat)
				}
			}},
		},
	})
}
