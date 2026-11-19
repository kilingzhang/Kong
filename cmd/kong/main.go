package main

import (
	"fmt"
	"os"

	_ "kong/internal/fdlimit"
	"kong/internal/servercli"
)

func main() {
	if handled, code := servercli.Run(os.Args); handled {
		os.Exit(code)
	}
	fmt.Fprintln(os.Stderr, "Usage: kong [-S <host|endpoint>] <server|hosts|api|plugin|login-server|relay|creation|update|state|inspect> [args]")
	os.Exit(2)
}
