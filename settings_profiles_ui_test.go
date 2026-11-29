package main

import (
	"kong/internal/agentproto"
	"kong/locales"
)

func (a *app) applyProfileModelSelection(tx locales.Messages, prof agentproto.ExecutionProfile, driver, providerID, model string) {
	a.applyProfileModelSelectionFor(tx, a.settingsPreviewServerID(), prof, driver, providerID, model)
}
