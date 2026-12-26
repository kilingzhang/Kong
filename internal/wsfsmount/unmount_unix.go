//go:build (darwin && !ios) || (linux && !android)

package wsfsmount

import (
	"context"
	"time"

	"kong/internal/childproc"
)

// unmountTimeout ends a command that takes a mount away. It waits for whoever
// answers the mount, and that one may be gone.
const unmountTimeout = 15 * time.Second

func runUnmount(name string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), unmountTimeout)
	defer cancel()
	return childproc.Command(ctx, name, args...).Run()
}
