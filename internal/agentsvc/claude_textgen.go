//go:build !ios && !android

package agentsvc

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strings"
	"time"
)

const (
	claudeTextGenTimeout          = 90 * time.Second
	claudeInvestigationTools      = "Read,Grep,Glob,Bash"
	claudeInvestigationAllowed    = "Read,Grep,Glob,Bash(git diff:*),Bash(git log:*),Bash(git show:*)"
	claudeInvestigationDisallowed = "Bash(git * --output*),Bash(git * -o *)"
	claudeNoPersistenceFlag       = "--no-session-persistence"
	claudeNoPersistenceRejected   = "error: unknown option '--no-session-persistence'"
)

func claudeTextGenSchemaForKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case ClaudeTextGenKindBranch:
		return `{"type":"object","properties":{"branch_name":{"type":"string"}},"required":["branch_name"],"additionalProperties":false}`
	case ClaudeTextGenKindCommit:
		return `{"type":"object","properties":{"subject":{"type":"string"},"body":{"type":"string"}},"required":["subject"],"additionalProperties":false}`
	case ClaudeTextGenKindPR:
		return `{"type":"object","properties":{"title":{"type":"string"},"description":{"type":"string"}},"required":["title","description"],"additionalProperties":false}`
	case ClaudeTextGenKindTitle:
		return `{"type":"object","properties":{"title":{"type":"string"}},"required":["title"],"additionalProperties":false}`
	default:
		return ""
	}
}

func claudeTextGenSystemPromptForKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case ClaudeTextGenKindBranch:
		return "Generate a short, lowercase kebab-case git branch name (e.g. fix/oauth-refresh or feat/claude-instances). Return only the requested JSON object."
	case ClaudeTextGenKindCommit:
		return "Generate a concise imperative git commit subject (<=72 chars) and optional short body summarizing why the change was made. Return only the requested JSON object."
	case ClaudeTextGenKindPR:
		return "Generate a clear pull request title and concise markdown description summarizing the motivation, key changes, and verification. Return only the requested JSON object."
	case ClaudeTextGenKindTitle:
		return SessionTitlePrompt
	default:
		return ""
	}
}

// GenerateClaudeText runs a non-persistent Claude Code CLI text-generation pass (matching T3 Code
// ClaudeTextGeneration.ts) for session titles, git branch names, commit messages, and PR descriptions.
// It uses `dontAsk` permission mode, optional read-only git inspection tools, JSON schema output,
// Unix `env -C` cwd trampoline, and automatic retry without `--no-session-persistence` on older CLIs.
func (s *Service) GenerateClaudeText(ctx context.Context, req ClaudeTextGenRequest) (ClaudeTextGenResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	binPath := s.ResolveClaudeBinaryPath(ctx)
	if binPath == "" {
		return ClaudeTextGenResult{}, errors.New("Claude Code CLI (`claude`) is not installed")
	}
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if kind == "" {
		kind = ClaudeTextGenKindTitle
	}
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		return ClaudeTextGenResult{}, errors.New("prompt is required")
	}
	if sys := claudeTextGenSystemPromptForKind(kind); sys != "" && kind != ClaudeTextGenKindTitle {
		prompt = sys + "\n\n" + prompt
	}

	cfg := s.ClaudeConfigForInstance(req.InstanceID)
	cfgDir := s.ResolveClaudeConfigDirForInstance(req.InstanceID)
	baseEnv, _ := s.buildBaseEnvironment(ctx)
	for k, v := range cfg.Env {
		if strings.TrimSpace(k) != "" {
			baseEnv = append(baseEnv, k+"="+v)
		}
	}
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = "claude-haiku-4-5"
	}
	schemaJSON := ""
	if req.IncludeJSONSchema || kind == ClaudeTextGenKindBranch || kind == ClaudeTextGenKindCommit || kind == ClaudeTextGenKindPR {
		schemaJSON = claudeTextGenSchemaForKind(kind)
	}

	runOnce := func(withNoPersist bool) ([]byte, []byte, error) {
		runCtx, cancel := context.WithTimeout(ctx, claudeTextGenTimeout)
		defer cancel()
		args := []string{"--print"}
		if withNoPersist {
			args = append(args, claudeNoPersistenceFlag)
		}
		args = append(args,
			"--output-format", "json",
			"--permission-mode", "dontAsk",
			"--settings", `{"disableAllHooks":true}`,
			"--mcp-config", `{"mcpServers":{}}`,
			"--model", model,
		)
		if !claudeHasManagedMCPConfig() {
			args = append(args, "--strict-mcp-config")
		}
		if req.AllowGitInspect {
			args = append(args,
				"--tools", claudeInvestigationTools,
				"--allowedTools", claudeInvestigationAllowed,
				"--disallowedTools", claudeInvestigationDisallowed,
			)
		} else {
			args = append(args, "--tools", "")
		}
		if schemaJSON != "" {
			args = append(args, "--json-schema", schemaJSON)
		}
		args = append(args, prompt)

		spawnCmd, spawnArgs, usedTrampoline := buildEnvChdirTrampoline(binPath, args, strings.TrimSpace(req.Cwd))
		cmd := exec.CommandContext(runCtx, spawnCmd, spawnArgs...)
		if !usedTrampoline && strings.TrimSpace(req.Cwd) != "" {
			cmd.Dir = strings.TrimSpace(req.Cwd)
		}
		cmd.Env = buildClaudeProbeEnv(baseEnv, cfgDir)
		var stdoutBuf, stderrBuf strings.Builder
		cmd.Stdout = &stdoutBuf
		cmd.Stderr = &stderrBuf
		err := cmd.Run()
		return []byte(stdoutBuf.String()), []byte(stderrBuf.String()), err
	}

	stdout, stderr, err := runOnce(true)
	if err != nil && strings.Contains(string(stderr), claudeNoPersistenceRejected) {
		stdout, stderr, err = runOnce(false)
	}
	if err != nil {
		if msg := extractClaudeTextGenError(stdout); msg != "" {
			return ClaudeTextGenResult{}, errors.New(msg)
		}
		if s := strings.TrimSpace(string(stderr)); s != "" {
			return ClaudeTextGenResult{}, errors.New(s)
		}
		return ClaudeTextGenResult{}, err
	}

	return parseClaudeTextGenOutput(kind, stdout)
}

func extractClaudeTextGenError(stdout []byte) string {
	var single struct {
		IsError bool     `json:"is_error"`
		Result  string   `json:"result"`
		Errors  []string `json:"errors"`
	}
	if json.Unmarshal(stdout, &single) == nil && single.IsError {
		if t := strings.TrimSpace(single.Result); t != "" {
			return t
		}
		var parts []string
		for _, e := range single.Errors {
			e = strings.TrimSpace(e)
			if e != "" && !strings.HasPrefix(e, "[ede_diagnostic]") {
				parts = append(parts, e)
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

func parseClaudeTextGenOutput(kind string, stdout []byte) (ClaudeTextGenResult, error) {
	out := ClaudeTextGenResult{Kind: kind}
	var env struct {
		Result           string          `json:"result"`
		StructuredOutput json.RawMessage `json:"structured_output"`
		IsError          bool            `json:"is_error"`
		Errors           []string        `json:"errors"`
	}
	if json.Unmarshal(stdout, &env) == nil {
		if env.IsError {
			if msg := extractClaudeTextGenError(stdout); msg != "" {
				return ClaudeTextGenResult{}, errors.New(msg)
			}
			return ClaudeTextGenResult{}, errors.New("claude text generation failed")
		}
		if len(env.StructuredOutput) > 0 {
			var fields struct {
				Title       string `json:"title"`
				Body        string `json:"body"`
				BranchName  string `json:"branch_name"`
				Subject     string `json:"subject"`
				Description string `json:"description"`
			}
			if json.Unmarshal(env.StructuredOutput, &fields) == nil {
				out.Title = strings.TrimSpace(fields.Title)
				out.Body = strings.TrimSpace(fields.Body)
				out.BranchName = strings.TrimSpace(fields.BranchName)
				out.Subject = strings.TrimSpace(fields.Subject)
				out.Description = strings.TrimSpace(fields.Description)
			}
		}
		out.Text = strings.TrimSpace(env.Result)
	} else {
		out.Text = strings.TrimSpace(string(stdout))
	}

	switch kind {
	case ClaudeTextGenKindTitle:
		if out.Title == "" {
			out.Title = sanitizeGeneratedSessionTitle(out.Text)
		} else {
			out.Title = sanitizeGeneratedSessionTitle(out.Title)
		}
		out.Text = out.Title
	case ClaudeTextGenKindBranch:
		if out.BranchName == "" {
			out.BranchName = strings.Trim(strings.TrimSpace(out.Text), "`\"' \n\r\t")
		}
		out.Text = out.BranchName
	case ClaudeTextGenKindCommit:
		if out.Subject == "" {
			if first, rest, ok := strings.Cut(out.Text, "\n"); ok {
				out.Subject = strings.TrimSpace(first)
				if out.Body == "" {
					out.Body = strings.TrimSpace(rest)
				}
			} else {
				out.Subject = out.Text
			}
		}
		if out.Text == "" {
			if out.Body != "" {
				out.Text = out.Subject + "\n\n" + out.Body
			} else {
				out.Text = out.Subject
			}
		}
	case ClaudeTextGenKindPR:
		if out.Title == "" && out.Text != "" {
			if first, rest, ok := strings.Cut(out.Text, "\n"); ok {
				out.Title = strings.TrimLeft(strings.TrimSpace(first), "# ")
				if out.Description == "" {
					out.Description = strings.TrimSpace(rest)
				}
			} else {
				out.Title = out.Text
			}
		}
	}
	return out, nil
}
