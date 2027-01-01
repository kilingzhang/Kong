//go:build !windows

// Command kong-reach is Kong's helper on Windows. Other systems need none.
package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Fprintln(os.Stderr, "kong-reach runs on Windows only")
	os.Exit(2)
}
