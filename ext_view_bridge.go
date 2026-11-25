package main

import (
	"kong/internal/extbridge"
	"kong/internal/kongd"
)

type extViewBridge struct {
	extbridge.Bridge
}

func (b *extViewBridge) ensureOriginURL(
	resolveClient func(serverID string) *kongd.Client,
	serverID string, request kongd.PluginIssueViewTicketInput, ticket kongd.PluginIssueViewTicketOutput,
) (string, error) {
	return b.Bridge.EnsureOriginURL(resolveClient, serverID, request, ticket)
}

func extensionBrowserLocale(appLocale string) (tag, acceptLanguage string, languages []string) {
	return extbridge.BrowserLocale(appLocale)
}

func extensionLocalePreloadScript(appLocale string) string {
	return extbridge.LocalePreloadScript(appLocale)
}

func extensionViewOrigin(rawURL string) string {
	return extbridge.ViewOrigin(rawURL)
}
