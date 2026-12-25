package main

import (
	"context"

	"kong/internal/client/prefs"
	translationui "kong/internal/ui/chat/translation"
	"kong/internal/ui/explorer"
)

// TranslationPort

func (h *explorerHost) DocumentTranslationMode(serverID string) (on, translationOnly bool) {
	tp := h.a.translation().PrefsForServer(serverID)
	return tp.Enabled, tp.ReadingMode == prefs.TranslationModeChinese
}

func (h *explorerHost) TranslateDocument(ctx context.Context, req explorer.DocumentTranslation, done func([]string, string)) {
	h.a.translation().TranslateDocument(ctx, translationui.DocumentRequest{
		TargetNodeID: req.ServerID, Pieces: req.Pieces, ToEnglish: req.ToEnglish, Outline: req.Outline, Force: req.Force,
	}, done)
}

func (h *explorerHost) OpenTranslationSettings(serverID string) {
	h.a.settingsCtrl().OpenDeviceSettingsSubpage(serverID, "tools", "translation")
}
