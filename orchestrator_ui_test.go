package main

import (
	"kong/internal/agentproto"
	"kong/locales"
	"strings"
)

func (a *app) orchestratorGlobalSlotModels(tx locales.Messages) (plannerName, executorName string) {
	plannerName = tx.SchedProfilesSlotPlanner()
	executorName = tx.SchedProfilesSlotExecutor()
	for _, prof := range a.settings.ExecutionProfilesList() {
		switch strings.ToLower(strings.TrimSpace(prof.ID)) {
		case agentproto.ProfileSlotPlanner:
			plannerName = a.settings.ProfileModelDisplayName(tx, prof.Driver, prof.ProviderInstanceID, prof.Model)
		case agentproto.ProfileSlotExecutor:
			executorName = a.settings.ProfileModelDisplayName(tx, prof.Driver, prof.ProviderInstanceID, prof.Model)
		}
	}
	return plannerName, executorName
}
