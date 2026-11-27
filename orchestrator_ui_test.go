package main

import (
	"kong/internal/agentsvc"
	"kong/locales"
	"strings"
)

func (a *app) orchestratorGlobalSlotModels(tx locales.Messages) (plannerName, executorName string) {
	plannerName = tx.SchedProfilesSlotPlanner()
	executorName = tx.SchedProfilesSlotExecutor()
	for _, prof := range a.executionProfilesList() {
		switch strings.ToLower(strings.TrimSpace(prof.ID)) {
		case agentsvc.ProfileSlotPlanner:
			plannerName = a.profileModelDisplayName(tx, prof.Driver, prof.ProviderInstanceID, prof.Model)
		case agentsvc.ProfileSlotExecutor:
			executorName = a.profileModelDisplayName(tx, prof.Driver, prof.ProviderInstanceID, prof.Model)
		}
	}
	return plannerName, executorName
}
