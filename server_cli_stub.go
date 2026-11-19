//go:build kong_core || ios || android

package main

func handleServerCLI([]string) (bool, int) {
	return false, 0
}
