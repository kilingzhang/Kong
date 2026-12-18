//go:build !ios && !android

package main

import (
	"fmt"
	"os"

	_ "kong/internal/fdlimit"
	"kong/internal/servercli"
	"kong/internal/transport/netproxy"
)

func main() {
	netproxy.InstallDefaultTransport()
	if handled, code := servercli.Run(os.Args); handled {
		os.Exit(code)
	}
	fmt.Fprintln(os.Stderr, "Usage: kong [-S <host|endpoint>] <session|schedule|worktree|device|devices|swarm|mcp|server|hosts|api|plugin|relay|creation|update|inspect> [args]")
	os.Exit(2)
}
