//go:build ios || android

package main

import (
	"context"

	"github.com/egoist/mygo"

	"kong/internal/photosave"
)

// handOverSavedFile gives the copy at path to the photo library, the Files app
// or the share sheet. saved is false when the user changed their mind.
func handOverSavedFile(ctx context.Context, to saveTo, path, name string) (saved bool, err error) {
	switch to {
	case saveToPhotos:
		library, err := photosave.NewService()
		if err != nil {
			return false, err
		}
		_, video := photoLibraryTakes(name)
		err = library.Save(ctx, path, video)
		return err == nil, err
	case saveToFiles:
		at, err := mygo.Dialog.SaveCopy(path, name)
		return at != "", err
	default:
		return true, mygo.Share(mygo.ShareOptions{Files: []string{path}})
	}
}

func downloadsDir() (string, error) { return mygo.App.Path(mygo.PathDownloads) }

func showSavedFile(string) {}

// openPhoneSettings opens Kong's page in the system's settings.
func openPhoneSettings() { go func() { _ = mygo.Shell.OpenExternal("app-settings:") }() }
