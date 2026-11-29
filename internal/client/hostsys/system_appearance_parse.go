package hostsys

func windowsThemeValuesAreDark(appsVal uint64, appsOK bool, sysVal uint64, sysOK bool) bool {
	if appsOK {
		return appsVal == 0
	}
	if sysOK {
		return sysVal == 0
	}
	return false
}
