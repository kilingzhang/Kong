//go:build ios || android

package main

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/egoist/mygo"

	"kong/internal/kongd"
)

func (a *app) startServerRuntime() {
	path := preferencesPath()
	if path == "" {
		return
	}
	store := kongd.NewClientHostStore(filepath.Dir(path), a.remoteClientLabel())
	a.hub.clientHosts = store
	go func() {
		out, err := store.ListHosts(context.Background())
		mygo.RunOnMain(func() {
			if err != nil {
				a.remoteHostsUI.pageErr = err.Error()
				a.invalidateAllWindows()
				return
			}
			// A host may have been added while the initial listing was in flight.
			if a.hub.hostsHash == "" {
				a.applyHostsListOutput(out)
			}
			if pending := a.pendingOpenURL; pending != "" {
				a.pendingOpenURL = ""
				a.pairRemoteHostFromInput(pending)
			}
		})
	}()
}

func (*app) isTestAutoQuit() bool                     { return false }
func (*app) applyDesktopServerPolicy(*kongd.Config) {}
func (*app) stopIsolatedServerIfIdle()              {}

func (a *app) remoteHostStore() remoteHostStore {
	return a.hub.clientHosts
}

func remoteServerMissing(error) bool { return false }

func (*app) installRemoteServerOverSSH(_ string, onDone func(error)) {
	if onDone != nil {
		onDone(errors.New("SSH transport is unavailable on mobile"))
	}
}
