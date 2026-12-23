//go:build !ios && !android

package servercli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"kong/internal/kongproto"
	"kong/internal/kongrpc"
)

// An agent whose project is on another computer starts these commands in place
// of the project's own programs (docs/specs/chat-home.md, section 6).

func localClient(ctx context.Context) (*kongrpc.Client, error) {
	candidates, err := resolveClientCandidates("", "")
	if err != nil {
		return nil, err
	}
	for i := range candidates {
		// Kong runs already: it started the agent.
		candidates[i].AutoStart = false
	}
	c, _, err := connectControlCandidates(ctx, candidates)
	return c, err
}

// runProjectHookCommand passes what the agent wrote to the project's hook, and
// answers as the hook did.
func runProjectHookCommand(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("project-hook", flag.ContinueOnError)
	session := fs.String("session", "", "session the agent works for")
	hook := fs.String("hook", "", "hook of the project")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	fail := func(err error) int {
		fmt.Fprintf(stderr, "Kong could not run a hook of the project: %v\n", err)
		return 1
	}
	input, err := io.ReadAll(stdin)
	if err != nil {
		return fail(err)
	}
	c, err := localClient(ctx)
	if err != nil {
		return fail(err)
	}
	defer c.Close(context.WithoutCancel(ctx))
	raw, err := c.CallRaw(ctx, "session.hook", kongproto.SessionHookInput{SessionID: *session, ID: *hook, Input: string(input)})
	if err != nil {
		return fail(err)
	}
	var out kongproto.ProjectHookOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		return fail(err)
	}
	_, _ = io.WriteString(stdout, out.Stdout)
	_, _ = io.WriteString(stderr, out.Stderr)
	return out.ExitCode
}

// runProjectServerCommand is a tool server that passes every message on to one
// of the project's.
func runProjectServerCommand(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("project-server", flag.ContinueOnError)
	session := fs.String("session", "", "session the agent works for")
	name := fs.String("name", "", "tool server of the project")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	fail := func(err error) int {
		fmt.Fprintf(stderr, "Kong could not connect to the tool server %q of the project: %v\n", *name, err)
		return 1
	}
	c, err := localClient(ctx)
	if err != nil {
		return fail(err)
	}
	defer c.Close(context.WithoutCancel(ctx))
	conn, err := c.OpenToolServer(ctx, kongproto.SessionServerPath, kongproto.SessionServerOpen{SessionID: *session, Name: *name})
	if err != nil {
		return fail(err)
	}
	defer conn.Close()
	go func() {
		<-ctx.Done()
		_ = conn.Close()
	}()
	go func() {
		// The agent closes its end when it is done.
		_, _ = io.Copy(conn, stdin)
		_ = conn.Close()
	}()
	_, _ = io.Copy(stdout, conn)
	return 0
}
