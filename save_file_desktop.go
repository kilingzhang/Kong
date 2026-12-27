//go:build !ios && !android

package main

import (
	"context"
	"errors"

	"github.com/egoist/mygo"
)

// handOverSavedFile is a phone's. Tests that draw one put theirs in its place.
var handOverSavedFile = func(context.Context, saveTo, string, string) (saved bool, err error) {
	return false, errors.ErrUnsupported
}

// downloadsDir is the user's Downloads folder. Tests put theirs in its place.
var downloadsDir = func() (string, error) { return mygo.App.Path(mygo.PathDownloads) }

func showSavedFile(path string) { go mygo.Shell.ShowItemInFolder(path) }

func openPhoneSettings() {}
