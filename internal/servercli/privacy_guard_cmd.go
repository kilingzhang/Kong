//go:build !ios && !android

package servercli

import (
	"flag"
	"fmt"
	"kong/internal/remotehostsvc"
	"os"
	"time"
)

func runPrivacyGuardCommand(args []string) int {
	fs := flag.NewFlagSet("privacy-guard", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	parentPID := fs.Int("parent-pid", 0, "kong server parent PID")
	recordPath := fs.String("record", "", "path to privacy-recovery.json")
	pipeFD := fs.Int("pipe-fd", 0, "inherited anonymous pipe read file descriptor")
	stdinPipe := fs.Bool("stdin-pipe", false, "read anonymous pipe from stdin (Windows)")
	checkEvery := fs.Duration("check-every", 2*time.Second, "fallback parent liveness interval")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintf(os.Stderr, "privacy-guard: %v\n", err)
		return 2
	}
	return remotehostsvc.RunPrivacyGuard(remotehostsvc.PrivacyGuardRunConfig{
		ParentPID:  *parentPID,
		RecordPath: *recordPath,
		PipeFD:     *pipeFD,
		StdinPipe:  *stdinPipe,
		CheckEvery: *checkEvery,
	})
}
