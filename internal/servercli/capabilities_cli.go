//go:build !ios && !android

package servercli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"kong/internal/agentproto"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

func isCapabilityCLIDomain(cmd string) bool {
	switch cmd {
	case "session", "schedule", "worktree", "device", "room", "task", "flow":
		return true
	default:
		return false
	}
}

type schemaProperty struct {
	Type        string          `json:"type"`
	Description string          `json:"description"`
	Enum        []string        `json:"enum"`
	Items       *schemaProperty `json:"items"`
}

type capabilityJSONSchema struct {
	Properties map[string]schemaProperty `json:"properties"`
	Required   []string                  `json:"required"`
}

type parsedCapCLI struct {
	stateDir  string
	server    string
	sessionID string
	yes       bool
	help      bool
	rawInput  string
	args      map[string]any
}

func dispatchCapabilityDomainGroup(target cliTarget, domain string, args []string) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		return printCapabilityDomainHelp(target, domain, args)
	}
	action := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(args[0])), "-", "_")
	rest := args[1:]

	stateDir, serverFlag := scanTargetFlags(target.serverSelector, rest)
	caps, err := fetchCapabilitiesFromDaemon(stateDir, serverFlag, agentproto.CapabilityListRequest{
		Domain:  domain,
		CLIOnly: true,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "kong %s: %v\n", domain, err)
		return 1
	}
	caps = capabilityActions(caps)

	var matched *agentproto.CapabilityDescriptor
	for i := range caps {
		if caps[i].Action == action || caps[i].Name == domain+"_"+action {
			matched = &caps[i]
			break
		}
	}
	if matched == nil {
		fmt.Fprintf(os.Stderr, "unknown %s action %q\n\n", domain, action)
		formatDomainHelp(os.Stderr, domain, caps)
		return 2
	}

	parsed, err := parseCapabilityCLIArgs(matched.InputSchema, rest)
	if err != nil {
		fmt.Fprintf(os.Stderr, "kong %s %s: %v\n", domain, action, err)
		return 2
	}
	if parsed.help {
		formatActionHelp(os.Stdout, *matched)
		return 0
	}

	confirmed := parsed.yes
	if matched.Risk == agentproto.CapabilityRiskConfirm && !confirmed {
		ok, pErr := confirmDestructiveCLI(fmt.Sprintf("Confirm `kong %s %s`?", domain, action), os.Stdin, os.Stderr)
		if pErr != nil {
			fmt.Fprintf(os.Stderr, "kong %s %s: %v\n", domain, action, pErr)
			return 1
		}
		if !ok {
			fmt.Fprintln(os.Stderr, "Aborted.")
			return 1
		}
		confirmed = true
	}

	if matched.Name == domain {
		parsed.args[toolActionKey] = action
	}
	rawArgs, err := json.Marshal(parsed.args)
	if err != nil {
		fmt.Fprintf(os.Stderr, "encode args: %v\n", err)
		return 1
	}
	if parsed.stateDir != "" {
		stateDir = parsed.stateDir
	}
	if parsed.server != "" {
		serverFlag = parsed.server
	}
	sessionID := parsed.sessionID
	if sessionID == "" {
		sessionID = strings.TrimSpace(os.Getenv("KONG_SESSION_ID"))
	}

	req := agentproto.CapabilityInvokeRequest{
		Name:      matched.Name,
		Domain:    matched.Domain,
		Action:    matched.Action,
		SessionID: sessionID,
		Confirmed: confirmed,
		Args:      rawArgs,
	}
	return invokeCapabilityCLIWithDynamicConfirm(stateDir, serverFlag, *matched, req, os.Stdin, os.Stdout, os.Stderr)
}

func invokeCapabilityCLIWithDynamicConfirm(
	stateDir, serverSelector string,
	capDesc agentproto.CapabilityDescriptor,
	req agentproto.CapabilityInvokeRequest,
	in *os.File,
	out, errOut io.Writer,
) int {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	candidates, err := resolveClientCandidates(stateDir, serverSelector)
	if err != nil {
		fmt.Fprintf(errOut, "resolve target: %v\n", err)
		return 1
	}
	c, _, err := connectControlCandidates(ctx, candidates)
	if err != nil {
		fmt.Fprintf(errOut, "connect failed: %v\n", err)
		return 1
	}
	defer c.Close(ctx)

	prompt := fmt.Sprintf("Confirm `kong %s %s`?", capDesc.Domain, capDesc.Action)
	raw, err := invokeWithDynamicConfirm(ctx, func(callCtx context.Context, r agentproto.CapabilityInvokeRequest) (json.RawMessage, error) {
		return c.CallRaw(callCtx, "capability.invoke", r)
	}, req, prompt, in, errOut, confirmDestructiveCLI)
	if err != nil {
		fmt.Fprintf(errOut, "%v\n", err)
		return 1
	}

	var pretty any
	if json.Unmarshal(raw, &pretty) == nil {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		_ = enc.Encode(pretty)
	} else {
		fmt.Fprintln(out, string(raw))
	}
	return 0
}

func invokeWithDynamicConfirm(
	ctx context.Context,
	call func(context.Context, agentproto.CapabilityInvokeRequest) (json.RawMessage, error),
	req agentproto.CapabilityInvokeRequest,
	promptText string,
	in *os.File,
	errOut io.Writer,
	confirmFn func(string, *os.File, io.Writer) (bool, error),
) (json.RawMessage, error) {
	raw, err := call(ctx, req)
	if err != nil && !req.Confirmed && strings.Contains(strings.ToLower(err.Error()), "confirmation") {
		ok, pErr := confirmFn(promptText, in, errOut)
		if pErr != nil {
			return nil, pErr
		}
		if !ok {
			return nil, errors.New("Aborted.")
		}
		req.Confirmed = true
		return call(ctx, req)
	}
	return raw, err
}

func scanTargetFlags(defaultServer string, args []string) (stateDir, server string) {
	server = defaultServer
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--state-dir" && i+1 < len(args):
			stateDir = strings.TrimSpace(args[i+1])
			i++
		case strings.HasPrefix(arg, "--state-dir="):
			stateDir = strings.TrimSpace(strings.TrimPrefix(arg, "--state-dir="))
		case (arg == "--server" || arg == "-S") && i+1 < len(args):
			server = strings.TrimSpace(args[i+1])
			i++
		case strings.HasPrefix(arg, "--server="):
			server = strings.TrimSpace(strings.TrimPrefix(arg, "--server="))
		}
	}
	return stateDir, server
}

func fetchCapabilitiesFromDaemon(stateDir, serverSelector string, req agentproto.CapabilityListRequest) ([]agentproto.CapabilityDescriptor, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	candidates, err := resolveClientCandidates(stateDir, serverSelector)
	if err != nil {
		return nil, err
	}
	c, _, err := connectControlCandidates(ctx, candidates)
	if err != nil {
		return nil, err
	}
	defer c.Close(ctx)

	raw, err := c.CallRaw(ctx, "capability.list", req)
	if err != nil {
		return nil, err
	}
	var res agentproto.CapabilityListResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	return res.Capabilities, nil
}

func printCapabilityDomainHelp(target cliTarget, domain string, args []string) int {
	stateDir, serverFlag := scanTargetFlags(target.serverSelector, args)
	caps, err := fetchCapabilitiesFromDaemon(stateDir, serverFlag, agentproto.CapabilityListRequest{
		Domain:  domain,
		CLIOnly: true,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "Usage: kong %s <action> [flags]\n(daemon unreachable: %v)\n", domain, err)
		return 0
	}
	formatDomainHelp(os.Stdout, domain, capabilityActions(caps))
	return 0
}

// toolActionKey is the argument in which a tool of a whole domain takes what to
// do.
const toolActionKey = "action"

// capabilityActions gives a tool that covers its whole domain, such as task, one
// entry for each of its actions. The lines "action: what it does" of the
// argument's description describe them. Which of them asks first is the
// server's to say when it runs one.
func capabilityActions(caps []agentproto.CapabilityDescriptor) []agentproto.CapabilityDescriptor {
	var out []agentproto.CapabilityDescriptor
	for _, c := range caps {
		var schema map[string]json.RawMessage
		var props map[string]json.RawMessage
		var what schemaProperty
		if c.Action != "" || json.Unmarshal(c.InputSchema, &schema) != nil ||
			json.Unmarshal(schema["properties"], &props) != nil || json.Unmarshal(props[toolActionKey], &what) != nil || len(what.Enum) == 0 {
			out = append(out, c)
			continue
		}
		delete(props, toolActionKey)
		delete(schema, "required")
		schema["properties"], _ = json.Marshal(props)
		rest, _ := json.Marshal(schema)
		says := map[string]string{}
		for line := range strings.Lines(what.Description) {
			if action, text, ok := strings.Cut(line, ": "); ok {
				says[action] = strings.TrimSpace(text)
			}
		}
		for _, action := range what.Enum {
			one := c
			one.Action, one.Description, one.InputSchema, one.Risk = action, says[action], rest, ""
			out = append(out, one)
		}
	}
	return out
}

func formatDomainHelp(w io.Writer, domain string, caps []agentproto.CapabilityDescriptor) {
	fmt.Fprintf(w, "Usage: kong %s <action> [flags]\n\nActions:\n", domain)
	for _, capDesc := range caps {
		if capDesc.Risk == "" {
			fmt.Fprintf(w, "  %-14s %s\n", capDesc.Action, capDesc.Description)
			continue
		}
		fmt.Fprintf(w, "  %-14s [%-7s]  %s\n", capDesc.Action, capDesc.Risk, capDesc.Description)
	}
	fmt.Fprintf(w, "\nRun `kong %s <action> --help` for parameters.\n", domain)
}

func formatActionHelp(w io.Writer, capDesc agentproto.CapabilityDescriptor) {
	fmt.Fprintf(w, "Usage: kong %s %s [flags]\n\n%s\n", capDesc.Domain, capDesc.Action, capDesc.Description)
	if capDesc.Risk != "" {
		fmt.Fprintf(w, "Risk: %s\n", capDesc.Risk)
	}
	var schema capabilityJSONSchema
	_ = json.Unmarshal(capDesc.InputSchema, &schema)
	reqSet := make(map[string]bool, len(schema.Required))
	for _, r := range schema.Required {
		reqSet[r] = true
	}
	names := make([]string, 0, len(schema.Properties))
	for k := range schema.Properties {
		names = append(names, k)
	}
	sort.Strings(names)
	if len(names) > 0 {
		fmt.Fprintln(w, "\nParameters:")
		for _, name := range names {
			prop := schema.Properties[name]
			reqMark := ""
			if reqSet[name] {
				reqMark = "*"
			}
			flagName := "--" + strings.ReplaceAll(name, "_", "-")
			typeLabel := prop.Type
			if len(prop.Enum) > 0 {
				typeLabel = strings.Join(prop.Enum, "|")
			}
			fmt.Fprintf(w, "  %-24s %-16s %s\n", flagName+reqMark, typeLabel, prop.Description)
		}
	}
	fmt.Fprintln(w, "\nCommon Flags:\n  --input JSON             Raw JSON arguments (merged with flags)\n  --session-id ID          Optional caller session ID\n  --yes, -y                Confirm destructive/confirm-risk actions\n  --server DEVICE          Target device name or endpoint\n  --state-dir DIR          Persistent state directory")
}

func parseCapabilityCLIArgs(rawSchema json.RawMessage, argv []string) (parsedCapCLI, error) {
	out := parsedCapCLI{args: make(map[string]any)}
	var schema capabilityJSONSchema
	_ = json.Unmarshal(rawSchema, &schema)

	for i := 0; i < len(argv); i++ {
		tok := argv[i]
		switch tok {
		case "-h", "--help":
			out.help = true
			return out, nil
		case "-y", "--yes":
			out.yes = true
			continue
		case "--json":
			continue
		}
		if !strings.HasPrefix(tok, "--") {
			return out, fmt.Errorf("unexpected positional argument %q (use --flag value or --input JSON)", tok)
		}
		keyVal := strings.TrimPrefix(tok, "--")
		name, eqVal, hasEq := strings.Cut(keyVal, "=")
		normName := strings.ReplaceAll(strings.TrimSpace(name), "-", "_")

		takeValue := func() (string, error) {
			if hasEq {
				return eqVal, nil
			}
			if i+1 >= len(argv) {
				return "", fmt.Errorf("flag --%s requires a value", name)
			}
			i++
			return argv[i], nil
		}

		switch normName {
		case "state_dir":
			v, err := takeValue()
			if err != nil {
				return out, err
			}
			out.stateDir = strings.TrimSpace(v)
			continue
		case "server":
			v, err := takeValue()
			if err != nil {
				return out, err
			}
			out.server = strings.TrimSpace(v)
			continue
		case "session_id":
			v, err := takeValue()
			if err != nil {
				return out, err
			}
			if _, inSchema := schema.Properties["session_id"]; inSchema {
				out.args["session_id"] = v
			} else {
				out.sessionID = strings.TrimSpace(v)
			}
			continue
		case "input":
			v, err := takeValue()
			if err != nil {
				return out, err
			}
			out.rawInput = v
			continue
		case "yes":
			if !hasEq {
				out.yes = true
			} else {
				b, err := strconv.ParseBool(eqVal)
				if err != nil {
					return out, fmt.Errorf("invalid boolean for --yes: %w", err)
				}
				out.yes = b
			}
			continue
		}

		prop, ok := schema.Properties[normName]
		if !ok {
			return out, fmt.Errorf("unknown flag --%s (run with --help to see supported parameters)", name)
		}
		if err := assignSchemaFlag(out.args, normName, prop, hasEq, eqVal, takeValue); err != nil {
			return out, err
		}
	}

	if strings.TrimSpace(out.rawInput) != "" {
		var base map[string]any
		if err := json.Unmarshal([]byte(out.rawInput), &base); err != nil {
			return out, fmt.Errorf("invalid --input JSON: %w", err)
		}
		for k, v := range out.args {
			base[k] = v
		}
		out.args = base
	}
	return out, nil
}

func assignSchemaFlag(dst map[string]any, name string, prop schemaProperty, hasEq bool, eqVal string, takeValue func() (string, error)) error {
	switch prop.Type {
	case "boolean":
		if !hasEq {
			dst[name] = true
			return nil
		}
		b, err := strconv.ParseBool(eqVal)
		if err != nil {
			return fmt.Errorf("invalid boolean for --%s: %w", name, err)
		}
		dst[name] = b
		return nil
	case "integer":
		v, err := takeValue()
		if err != nil {
			return err
		}
		n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil {
			return fmt.Errorf("invalid integer for --%s: %w", name, err)
		}
		dst[name] = n
		return nil
	case "number":
		v, err := takeValue()
		if err != nil {
			return err
		}
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil {
			return fmt.Errorf("invalid number for --%s: %w", name, err)
		}
		dst[name] = f
		return nil
	case "array":
		v, err := takeValue()
		if err != nil {
			return err
		}
		trimmed := strings.TrimSpace(v)
		if strings.HasPrefix(trimmed, "[") {
			var arr []any
			if err := json.Unmarshal([]byte(trimmed), &arr); err != nil {
				return fmt.Errorf("invalid JSON array for --%s: %w", name, err)
			}
			dst[name] = arr
			return nil
		}
		var existing []string
		if prev, ok := dst[name].([]string); ok {
			existing = prev
		}
		for _, part := range strings.Split(v, ",") {
			if p := strings.TrimSpace(part); p != "" {
				existing = append(existing, p)
			}
		}
		dst[name] = existing
		return nil
	case "object":
		v, err := takeValue()
		if err != nil {
			return err
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(v), &obj); err != nil {
			return fmt.Errorf("invalid JSON object for --%s: %w", name, err)
		}
		dst[name] = obj
		return nil
	default:
		v, err := takeValue()
		if err != nil {
			return err
		}
		dst[name] = v
		return nil
	}
}

func confirmDestructiveCLI(prompt string, in *os.File, errOut io.Writer) (bool, error) {
	interactive := false
	if in != nil {
		if fi, err := in.Stat(); err == nil {
			interactive = fi.Mode()&os.ModeCharDevice != 0
		}
	}
	if !interactive {
		return false, errors.New("confirmation required in non-interactive mode; re-run with --yes")
	}
	fmt.Fprintf(errOut, "%s [y/N] ", prompt)
	line, _ := bufio.NewReader(in).ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true, nil
	default:
		return false, nil
	}
}
