//go:build !kong_core && !ios && !android

package main

import "kong/internal/servercli"

func handleServerCLI(args []string) (bool, int) {
	return servercli.Run(args)
}
