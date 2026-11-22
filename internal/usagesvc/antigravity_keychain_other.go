//go:build !darwin

package usagesvc

import "context"

func readAntigravityKeychain(context.Context) (string, error) {
	return "", nil
}
