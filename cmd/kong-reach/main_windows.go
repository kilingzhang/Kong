// Command kong-reach is Kong's helper on Windows: a service that reaches the
// windows which Windows keeps from ordinary programs (see internal/remotehost/reach).
//
//	Kong Helper.exe install <user>   copy itself to Program Files and start the service
//	Kong Helper.exe remove           stop and delete it
//	Kong Helper.exe service <user>   what Windows starts
//	Kong Helper.exe worker <user>    what the service starts at the screen in use
//
// user is the SID of the only account that may talk to it.
package main

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "kong-reach:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 1 && args[0] == "remove" {
		return remove()
	}
	if len(args) != 2 {
		return fmt.Errorf("install, service or worker with a user, or remove")
	}
	// The name ends up in the rights of the pipe and in a command line, so it
	// has to be a SID and nothing else.
	sid, err := windows.StringToSid(args[1])
	if err != nil {
		return fmt.Errorf("%q is no user: %w", args[1], err)
	}
	user := sid.String()
	switch args[0] {
	case "install":
		return install(user)
	case "service":
		return serve(user)
	case "worker":
		return work(user)
	}
	return fmt.Errorf("unknown command %q", args[0])
}
