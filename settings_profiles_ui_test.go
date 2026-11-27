package main

import (
	"kong/internal/agentsvc"
	"kong/locales"
)

func (a *app) applyProfileModelSelection(tx locales.Messages, prof agentsvc.ExecutionProfile, driver, providerID, model string) {
	a.applyProfileModelSelectionFor(tx, a.settingsPreviewServerID(), prof, driver, providerID, model)
}
