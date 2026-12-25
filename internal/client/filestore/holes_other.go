//go:build !windows

package filestore

import "os"

// allowHoles: files here leave out what was never written by themselves.
func allowHoles(*os.File) {}
