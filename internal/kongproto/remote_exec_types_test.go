package kongproto

import (
	"strings"
	"testing"
	"time"
)

func TestRemoteExecInputResolve(t *testing.T) {
	cases := []struct {
		name       string
		in         RemoteExecInput
		defaultMax int
		wantErr    string
		check      func(t *testing.T, resolved ResolvedRemoteExec)
	}{
		{
			name:       "defaults",
			in:         RemoteExecInput{Command: []string{"echo", "hi"}},
			defaultMax: RemoteExecCLIDefaultOutputBytes,
			check: func(t *testing.T, resolved ResolvedRemoteExec) {
				if resolved.Timeout != 2*time.Minute || resolved.MaxOutputBytes != RemoteExecCLIDefaultOutputBytes {
					t.Fatalf("unexpected defaults: timeout=%s max=%d", resolved.Timeout, resolved.MaxOutputBytes)
				}
				if resolved.Shell != "" || resolved.Cwd != "" || resolved.Env != nil {
					t.Fatalf("expected empty optional fields, got %+v", resolved)
				}
			},
		},
		{
			name:       "session default output cap",
			in:         RemoteExecInput{Command: []string{"true"}},
			defaultMax: RemoteExecSessionDefaultOutputBytes,
			check: func(t *testing.T, resolved ResolvedRemoteExec) {
				if resolved.MaxOutputBytes != RemoteExecSessionDefaultOutputBytes {
					t.Fatalf("expected session default output cap, got %d", resolved.MaxOutputBytes)
				}
			},
		},
		{
			name: "explicit limits",
			in: RemoteExecInput{
				Command:        []string{"a", "b c"},
				Cwd:            "/tmp",
				Env:            map[string]string{"A": "1"},
				Stdin:          "x",
				TimeoutMs:      5000,
				MaxOutputBytes: 2048,
			},
			check: func(t *testing.T, resolved ResolvedRemoteExec) {
				if resolved.Timeout != 5*time.Second || resolved.MaxOutputBytes != 2048 || resolved.Cwd != "/tmp" {
					t.Fatalf("explicit limits not kept: %+v", resolved)
				}
				if resolved.Stdin != "x" || len(resolved.Command) != 2 {
					t.Fatalf("stdin or command not kept: %+v", resolved)
				}
			},
		},
		{
			name:    "no command",
			in:      RemoteExecInput{},
			wantErr: "command is required",
		},
		{
			name:    "blank program",
			in:      RemoteExecInput{Command: []string{"  "}},
			wantErr: "command program is empty",
		},
		{
			name:    "shell mode with several elements",
			in:      RemoteExecInput{Command: []string{"echo", "hi"}, Shell: "/bin/sh"},
			wantErr: "exactly one command element",
		},
		{
			name:    "shell mode with blank script",
			in:      RemoteExecInput{Command: []string{"  "}, Shell: "/bin/sh"},
			wantErr: "command script is empty",
		},
		{
			name:       "default shell marker is accepted",
			in:         RemoteExecInput{Command: []string{"echo hi"}, Shell: RemoteExecDefaultShell},
			defaultMax: 4096,
			check: func(t *testing.T, resolved ResolvedRemoteExec) {
				if resolved.Shell != RemoteExecDefaultShell {
					t.Fatalf("expected default shell marker, got %q", resolved.Shell)
				}
			},
		},
		{
			name:    "relative cwd",
			in:      RemoteExecInput{Command: []string{"pwd"}, Cwd: "relative/dir"},
			wantErr: "cwd must be an absolute path",
		},
		{
			name:    "invalid env name",
			in:      RemoteExecInput{Command: []string{"true"}, Env: map[string]string{"1BAD": "x"}},
			wantErr: `invalid environment variable name "1BAD"`,
		},
		{
			name:    "stdin too large",
			in:      RemoteExecInput{Command: []string{"cat"}, Stdin: strings.Repeat("a", RemoteExecMaxStdinBytes+1)},
			wantErr: "stdin exceeds",
		},
		{
			name:    "timeout too small",
			in:      RemoteExecInput{Command: []string{"true"}, TimeoutMs: RemoteExecMinTimeoutMs - 1},
			wantErr: "timeout_ms must be between",
		},
		{
			name:    "timeout too large",
			in:      RemoteExecInput{Command: []string{"true"}, TimeoutMs: RemoteExecMaxTimeoutMs + 1},
			wantErr: "timeout_ms must be between",
		},
		{
			name:    "output cap too small",
			in:      RemoteExecInput{Command: []string{"true"}, MaxOutputBytes: RemoteExecMinOutputBytes - 1},
			wantErr: "max_output_bytes must be between",
		},
		{
			name:    "output cap too large",
			in:      RemoteExecInput{Command: []string{"true"}, MaxOutputBytes: RemoteExecMaxOutputBytes + 1},
			wantErr: "max_output_bytes must be between",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resolved, err := tc.in.Resolve(tc.defaultMax)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("expected error containing %q, got %v", tc.wantErr, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tc.check != nil {
				tc.check(t, resolved)
			}
		})
	}
}

func TestRemoteExecInputResolveCopiesSlicesAndMaps(t *testing.T) {
	command := []string{"echo", "hi"}
	env := map[string]string{"A": "1"}
	resolved, err := (RemoteExecInput{Command: command, Env: env}).Resolve(4096)
	if err != nil {
		t.Fatal(err)
	}
	command[0] = "changed"
	env["A"] = "changed"
	if resolved.Command[0] != "echo" || resolved.Env["A"] != "1" {
		t.Fatalf("Resolve must not share the caller's slice or map: %+v", resolved)
	}
}
