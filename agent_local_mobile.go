//go:build ios || android

package main

func (*app) ensureLocalAgentSvc() localAgentService { return nil }
