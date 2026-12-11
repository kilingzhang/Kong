//go:build darwin || linux

package wsfsmount_test

import "os"

// openForRemoval opens path for reading. Every handle on this system lets
// another program remove the file meanwhile.
func openForRemoval(path string) (*os.File, error) {
	return os.Open(path)
}
