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

func writeConfigMetaSnapshot(stateDir string) error {
	return defaultConfigMetaRegistry.WriteSnapshot(stateDir)
}
