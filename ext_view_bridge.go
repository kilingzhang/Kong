package main

import (
	"kong/internal/extbridge"
)

type extViewBridge struct {
	extbridge.Bridge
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
