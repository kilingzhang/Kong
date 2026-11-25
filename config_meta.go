package main

import "kong/internal/configmeta"

const (
	SettingTypeBool       = configmeta.TypeBool
	SettingTypeNumber     = configmeta.TypeNumber
	SettingTypeString     = configmeta.TypeString
	SettingTypeEnum       = configmeta.TypeEnum
	SettingTypeStringList = configmeta.TypeStringList
	SettingTypeMap        = configmeta.TypeMap
	SettingTypeObject     = configmeta.TypeObject

	SettingApplyLive       = configmeta.ApplyLive
	SettingApplyNextWindow = configmeta.ApplyNextWindow
	SettingApplyRestart    = configmeta.ApplyRestart

	SettingRiskSafe        = configmeta.RiskSafe
	SettingRiskSensitive   = configmeta.RiskSensitive
	SettingRiskDestructive = configmeta.RiskDestructive
	SettingRiskInternal    = configmeta.RiskInternal

	SettingScopeGlobal  = configmeta.ScopeGlobal
	SettingScopeProject = configmeta.ScopeProject
	SettingScopeSession = configmeta.ScopeSession
)

type SettingMeta = configmeta.SettingMeta

var defaultConfigMetaRegistry = configmeta.NewRegistry(func() any {
	d := defaultPreferences()
	return &d
})

func configMeta() (map[string]SettingMeta, []string) { return defaultConfigMetaRegistry.All() }
func preferenceLeafPaths() []string                  { return configmeta.LeafPaths(Preferences{}) }
func ConfigCompactIndex() map[string]any             { return defaultConfigMetaRegistry.CompactIndex() }
func ConfigSearch(query string, limit int) []SettingMeta {
	return defaultConfigMetaRegistry.Search(query, limit)
}
func ConfigDescribe(key string) (SettingMeta, bool) { return defaultConfigMetaRegistry.Describe(key) }
func ConfigCategory(category string) []SettingMeta  { return defaultConfigMetaRegistry.Category(category) }
func ConfigGet(prefs *Preferences, key string) (any, bool) {
	if prefs == nil {
		return nil, false
	}
	return configmeta.ValueByKey(prefs, key)
}
func ConfigRelated(key string) (map[string]any, bool) { return defaultConfigMetaRegistry.Related(key) }
func ConfigMetadataJSON() ([]byte, error)             { return defaultConfigMetaRegistry.MetadataJSON() }
func writeConfigMetaSnapshot(stateDir string) error {
	return defaultConfigMetaRegistry.WriteSnapshot(stateDir)
}
