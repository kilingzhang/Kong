package main

import "kong/internal/client/agentchat"

// flows is the store of the Workflows and their runs on every computer of the
// user (docs/specs/workflows.md). It asks the computers as the store of tasks
// does.
func (a *app) flows() *agentchat.FlowsController {
	if a.subsystems.flowStore == nil {
		a.subsystems.flowStore = agentchat.NewFlowsController(&issuesHost{scheduledTasksHost{a: a}})
		a.subsystems.flowStore.OnNotice = a.showFlowNotice
	}
	return a.subsystems.flowStore
}

func (h *chatHost) Flows() *agentchat.FlowsController { return h.a.flows() }
