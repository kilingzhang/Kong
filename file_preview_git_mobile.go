//go:build ios || android

package main

import (
	"context"
	"errors"
)

func runGit(context.Context, string, ...string) (string, error) {
	return "", errors.ErrUnsupported
}
