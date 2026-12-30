//go:build !ios && !android

package claude

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"kong/internal/agentproto"
	"kong/internal/childproc"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/kilingzhang/claude-sdk-go/protocol"
	"github.com/kilingzhang/claude-sdk-go/settings"
	"kong/internal/agentsvc"
	"kong/internal/transport/netproxy"
)

const (
	claudeTextGenTimeout          = 180 * time.Second
	claudeInvestigationTools      = "Read,Grep,Glob,Bash"
	claudeInvestigationAllowed    = "Read,Grep,Glob,Bash(git diff:*),Bash(git log:*),Bash(git show:*)"
	claudeInvestigationDisallowed = "Bash(git * --output*),Bash(git * -o *)"
	claudeNoPersistenceFlag       = "--no-session-persistence"
	claudeNoPersistenceRejected   = "error: unknown option '--no-session-persistence'"
)

var claudeImagesUnsupportedRE = regexp.MustCompile(`(?i)image.*(not support|unsupported|cannot process|does not support)|vision.*(not support|unsupported)|(not support|unsupported|cannot process|does not support).*(image|vision)`)

func claudeTextGenSchemaForKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case agentproto.ClaudeTextGenKindBranch:
		return `{"type":"object","properties":{"branch_name":{"type":"string"}},"required":["branch_name"],"additionalProperties":false}`
	case agentproto.ClaudeTextGenKindCommit:
		return `{"type":"object","properties":{"subject":{"type":"string"},"body":{"type":"string"}},"required":["subject"],"additionalProperties":false}`
	case agentproto.ClaudeTextGenKindPR:
		return `{"type":"object","properties":{"title":{"type":"string"},"description":{"type":"string"}},"required":["title","description"],"additionalProperties":false}`
	case agentproto.ClaudeTextGenKindTitle:
		return `{"type":"object","properties":{"title":{"type":"string"}},"required":["title"],"additionalProperties":false}`
	default:
		return ""
	}
}

func claudeTextGenSystemPromptForKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case agentproto.ClaudeTextGenKindBranch:
		return "Generate a short, lowercase kebab-case git branch name (e.g. fix/oauth-refresh or feat/claude-instances). Return only the requested JSON object."
	case agentproto.ClaudeTextGenKindCommit:
		return "Generate a concise imperative git commit subject (<=72 chars) and optional short body summarizing why the change was made. Return only the requested JSON object."
	case agentproto.ClaudeTextGenKindPR:
		return "Generate a clear pull request title and concise markdown description summarizing the motivation, key changes, and verification. Return only the requested JSON object."
	case agentproto.ClaudeTextGenKindTitle:
		return agentsvc.SessionTitlePrompt
	default:
		return ""
	}
}

func buildClaudeTextGenImageBlocks(paths []string) []map[string]any {
	var blocks []map[string]any
	var totalBase64 int64
	const maxTotal = 28 * 1024 * 1024
	for _, rawPath := range paths {
		p := strings.TrimSpace(rawPath)
		if p == "" {
			continue
		}
		data, tooLarge, err := agentsvc.ReadBoundedFile(p, maxTotal)
		if err != nil || tooLarge || len(data) == 0 {
			continue
		}
		mt := protocol.ResolveImageMime(data, "", p)
		switch mt {
		case "image/png", "image/jpeg", "image/gif", "image/webp":
		default:
			continue
		}
		b64Size := protocol.Base64EncodedBlockBytes(int64(len(data)))
		if totalBase64+b64Size > maxTotal {
			continue
		}
		totalBase64 += b64Size
		blocks = append(blocks, map[string]any{
			"type": "image",
			"source": map[string]any{
				"type":       "base64",
				"media_type": mt,
				"data":       base64.StdEncoding.EncodeToString(data),
			},
		})
	}
	return blocks
}

type claudeTextGenRunSpec struct {
	binPath           string
	cfgDir            string
	effCwd            string
	model             string
	cliEffort         string
	schemaJSON        string
	prompt            string
	cfg               agentproto.ClaudeConfig
	settingsJSONBytes []byte
	imgBlocks         []map[string]any
	allowGitInspect   bool
	webSearch         bool
	plain             bool
	hasManagedMCP     bool
}

// GenerateText runs a non-persistent Claude Code CLI text-generation pass (matching T3 Code
// ClaudeTextGeneration.ts) for session titles, git branch names, commit messages, and PR descriptions.
func (d *Driver) GenerateText(ctx context.Context, req agentproto.ProviderTextGenRequest) (agentproto.ProviderTextGenResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	binPath := ""
	if d != nil {
		binPath = d.executablePath()
		if binPath == "" {
			binPath = d.ResolveClaudeBinaryPath(ctx)
		}
	}
	if binPath == "" {
		return agentproto.ProviderTextGenResult{}, errors.New("Claude Code CLI (`claude`) is not installed")
	}
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if kind == "" {
		kind = agentproto.ClaudeTextGenKindTitle
	}
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		return agentproto.ProviderTextGenResult{}, errors.New("prompt is required")
	}
	if sys := claudeTextGenSystemPromptForKind(kind); sys != "" && kind != agentproto.ClaudeTextGenKindTitle {
		prompt = sys + "\n\n" + prompt
	}

	var (
		cfg             agentproto.ClaudeConfig
		cfgDir          string
		baseEnv         []string
		models          []agentproto.ModelOption
		routes          map[string]string
		modelIsTextOnly bool
	)
	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = "claude-haiku-4-5"
	}
	if d != nil && d.rt != nil {
		cfg = d.ClaudeConfigForInstance(req.InstanceID)
		cfgDir = d.ResolveClaudeConfigDirForInstance(req.InstanceID)
		models, routes = d.ClaudeModelCatalogAndRoutesForInstance(req.InstanceID)
		modelIsTextOnly = d.IsClaudeTextOnlyModel(model)
	} else if d != nil {
		cfg = d.currentConfigForInstance(req.InstanceID)
		cfgDir = d.configDirForInstance(req.InstanceID)
		if d.resolveModelsInst != nil {
			models, routes = d.resolveModelsInst(req.InstanceID)
		} else if d.resolveModels != nil {
			models, routes = d.resolveModels()
		}
	}
	if d != nil && d.svc != nil {
		baseEnv, _ = d.svc.BuildBaseEnvironment(ctx)
	} else {
		if d != nil {
			baseEnv = d.baseEnv
		}
		if baseEnv == nil {
			baseEnv = netproxy.ApplySubprocessEnv(os.Environ())
		}
	}

	// Route canonical slug through probed Bedrock/Vertex/gateway routes when available.
	if routed := strings.TrimSpace(routes[model]); routed != "" {
		model = routed
	} else if cat, ok := agentproto.ResolveClaudeCatalogModel(models, model); ok {
		if routed := strings.TrimSpace(routes[cat.Model]); routed != "" {
			model = routed
		}
	}

	schemaJSON := ""
	if req.IncludeJSONSchema || kind == agentproto.ClaudeTextGenKindBranch || kind == agentproto.ClaudeTextGenKindCommit || kind == agentproto.ClaudeTextGenKindPR {
		schemaJSON = claudeTextGenSchemaForKind(kind)
	}

	// Titles run in an empty temp dir, so no project's CLAUDE.md has a say in them.
	effCwd := strings.TrimSpace(req.Cwd)
	if kind == agentproto.ClaudeTextGenKindTitle && !req.AllowGitInspect {
		if tmpDir, tErr := os.MkdirTemp("", "kong-claude-title-*"); tErr == nil {
			effCwd = tmpDir
			defer os.RemoveAll(tmpDir)
		}
	}

	cliEffort, promptEffort := agentproto.NormalizeClaudeEffortForModel(model, req.Effort)
	settingsJSONBytes := buildClaudeTextGenSettingsJSON(cfg, effCwd, req, cliEffort)
	if promptEffort != "" {
		prompt = promptEffort + "\n\n" + prompt
	}

	var imgBlocks []map[string]any
	if !modelIsTextOnly && len(req.Attachments) > 0 {
		imgBlocks = buildClaudeTextGenImageBlocks(req.Attachments)
	}

	totalTimeout := claudeTextGenTimeout
	if req.AllowGitInspect {
		totalTimeout = 15 * time.Minute
	}
	chainCtx, chainCancel := context.WithTimeout(ctx, totalTimeout)
	defer chainCancel()

	spec := claudeTextGenRunSpec{
		binPath:           binPath,
		cfgDir:            cfgDir,
		effCwd:            effCwd,
		model:             model,
		cliEffort:         cliEffort,
		schemaJSON:        schemaJSON,
		prompt:            prompt,
		cfg:               cfg,
		settingsJSONBytes: settingsJSONBytes,
		imgBlocks:         imgBlocks,
		allowGitInspect:   req.AllowGitInspect,
		webSearch:         req.WebSearch,
		plain:             req.Plain,
		hasManagedMCP:     settings.HasManagedMCPConfig(),
	}
	stdout, stderr, err := d.runTextGenWithRetry(chainCtx, spec, baseEnv)
	if err != nil {
		if msg := extractClaudeTextGenError(stdout); msg != "" {
			return agentproto.ProviderTextGenResult{}, errors.New(msg)
		}
		if sErr := strings.TrimSpace(string(stderr)); sErr != "" {
			return agentproto.ProviderTextGenResult{}, errors.New(sErr)
		}
		return agentproto.ProviderTextGenResult{}, err
	}

	return parseClaudeTextGenOutput(kind, stdout)
}

func buildClaudeTextGenSettingsJSON(cfg agentproto.ClaudeConfig, effCwd string, req agentproto.ProviderTextGenRequest, cliEffort string) []byte {
	// Build merged --settings JSON (merging launchArgs --settings beneath disableAllHooks + options).
	settingsObj := map[string]any{}
	if strings.TrimSpace(cfg.LaunchArgs) != "" {
		tokens := splitSimpleShellArgs(cfg.LaunchArgs)
		for i := 0; i < len(tokens); i++ {
			tok := tokens[i]
			val := ""
			if tok == "--settings" && i+1 < len(tokens) {
				i++
				val = tokens[i]
			} else if strings.HasPrefix(tok, "--settings=") {
				val = strings.TrimPrefix(tok, "--settings=")
			}
			val = strings.TrimSpace(val)
			if val == "" {
				continue
			}
			var raw []byte
			if strings.HasPrefix(val, "{") {
				raw = []byte(val)
			} else {
				p := val
				if !filepath.IsAbs(p) && effCwd != "" {
					p = filepath.Join(effCwd, p)
				}
				raw, _ = os.ReadFile(p)
			}
			var m map[string]any
			if len(raw) > 0 && settings.UnmarshalLenientJSON(raw, &m) == nil {
				for k, v := range m {
					settingsObj[k] = v
				}
			}
		}
	}
	settingsObj["disableAllHooks"] = true
	// These variables in the user's own settings win over the options of a call:
	// with an effort of "max" there a question of one line ran out of its time.
	// The settings of the call win over theirs, for this call alone.
	env := map[string]any{}
	if have, ok := settingsObj["env"].(map[string]any); ok {
		env = maps.Clone(have)
	}
	if cliEffort != "" {
		env["CLAUDE_CODE_EFFORT_LEVEL"] = cliEffort
	}
	if req.AlwaysThinking != nil {
		settingsObj["alwaysThinkingEnabled"] = *req.AlwaysThinking
		if !*req.AlwaysThinking {
			env["MAX_THINKING_TOKENS"] = "0"
		}
	}
	if len(env) > 0 {
		settingsObj["env"] = env
	}
	if req.FastMode {
		settingsObj["fastMode"] = true
	}
	if req.Ultracode {
		settingsObj["ultracode"] = true
	}
	settingsJSONBytes, _ := json.Marshal(settingsObj)
	return settingsJSONBytes
}

func executeClaudeTextGenAttempt(chainCtx context.Context, spec claudeTextGenRunSpec, baseEnv []string, withNoPersist, useImages bool) ([]byte, []byte, error) {
	args := []string{"--print"}
	if withNoPersist {
		args = append(args, claudeNoPersistenceFlag)
	}
	if useImages && len(spec.imgBlocks) > 0 {
		args = append(args, "--input-format", "stream-json", "--output-format", "stream-json", "--verbose")
	} else {
		args = append(args, "--output-format", "json")
	}
	args = append(args,
		"--permission-mode", "dontAsk",
		"--disable-slash-commands",
		"--settings", string(spec.settingsJSONBytes),
		"--model", spec.model,
	)
	if !spec.hasManagedMCP {
		args = append(args, "--mcp-config", `{"mcpServers":{}}`, "--strict-mcp-config")
	}
	if spec.cliEffort != "" {
		args = append(args, "--effort", spec.cliEffort)
	}
	if spec.allowGitInspect {
		args = append(args,
			"--setting-sources", "user",
			"--tools", claudeInvestigationTools,
			"--allowedTools", claudeInvestigationAllowed,
			"--disallowedTools", claudeInvestigationDisallowed,
		)
	} else if spec.webSearch {
		args = append(args, "--tools", "WebSearch", "--allowedTools", "WebSearch")
	} else {
		args = append(args, "--tools", "")
	}
	if spec.schemaJSON != "" {
		args = append(args, "--json-schema", spec.schemaJSON)
	}

	spawnCmd, spawnArgs, usedTrampoline := BuildEnvChdirTrampoline(spec.binPath, args, spec.effCwd)
	cmd := childproc.Command(chainCtx, spawnCmd, spawnArgs...)
	agentsvc.SetProcessGroup(cmd.Cmd)
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return agentsvc.KillProcessGroup(cmd.Process.Pid, 150*time.Millisecond)
	}
	if !usedTrampoline && spec.effCwd != "" {
		cmd.Dir = spec.effCwd
	}
	cmd.Env = BuildClaudeProbeEnvWithConfigured(baseEnv, spec.cfg.Env, spec.cfgDir, "")
	if spec.plain {
		// Safe mode keeps the login and the model, which --bare does not. As a
		// variable it is skipped by a CLI that is too old to know it, where the
		// flag would end the run.
		cmd.Env = append(cmd.Env, "CLAUDE_CODE_SAFE_MODE=1")
	}

	if useImages && len(spec.imgBlocks) > 0 {
		content := make([]map[string]any, 0, len(spec.imgBlocks)+1)
		content = append(content, spec.imgBlocks...)
		content = append(content, map[string]any{"type": "text", "text": spec.prompt})
		frame, _ := json.Marshal(map[string]any{
			"type": "user",
			"message": map[string]any{
				"role":    "user",
				"content": content,
			},
		})
		cmd.Stdin = bytes.NewReader(append(frame, '\n'))
	} else {
		cmd.Stdin = strings.NewReader(spec.prompt)
	}

	var stdoutBuf bytes.Buffer
	stderrTail := agentsvc.NewStderrTail(8192)
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = stderrTail
	err := cmd.Run()
	return stdoutBuf.Bytes(), []byte(stderrTail.Tail()), err
}

func (d *Driver) runTextGenWithRetry(chainCtx context.Context, spec claudeTextGenRunSpec, baseEnv []string) ([]byte, []byte, error) {
	withNoPersist := true
	useImages := len(spec.imgBlocks) > 0
	stdout, stderr, err := executeClaudeTextGenAttempt(chainCtx, spec, baseEnv, withNoPersist, useImages)
	if err != nil && strings.Contains(string(stderr), claudeNoPersistenceRejected) {
		withNoPersist = false
		stdout, stderr, err = executeClaudeTextGenAttempt(chainCtx, spec, baseEnv, withNoPersist, useImages)
	}
	if err != nil && useImages {
		// Retry without images (#39684); inspect BOTH raw stdout and stderr so non-envelope errors match.
		origDetail := string(stdout) + "\n" + string(stderr)
		retryOut, retryErrOut, retryErr := executeClaudeTextGenAttempt(chainCtx, spec, baseEnv, withNoPersist, false)
		if retryErr != nil && withNoPersist && strings.Contains(string(retryErrOut), claudeNoPersistenceRejected) {
			withNoPersist = false
			retryOut, retryErrOut, retryErr = executeClaudeTextGenAttempt(chainCtx, spec, baseEnv, withNoPersist, false)
		}
		if retryErr == nil {
			if claudeImagesUnsupportedRE.MatchString(origDetail) && d != nil {
				d.MarkClaudeTextOnlyModel(spec.model)
			}
			return retryOut, retryErrOut, nil
		}
	}
	return stdout, stderr, err
}

type claudeTextGenEnvelope struct {
	Type             string          `json:"type"`
	Subtype          string          `json:"subtype"`
	Result           string          `json:"result"`
	StructuredOutput json.RawMessage `json:"structured_output"`
	IsError          bool            `json:"is_error"`
	Errors           []string        `json:"errors"`
	NumTurns         int64           `json:"num_turns"`
	Usage            struct {
		Input       int64 `json:"input_tokens"`
		CacheCreate int64 `json:"cache_creation_input_tokens"`
		CacheRead   int64 `json:"cache_read_input_tokens"`
		Output      int64 `json:"output_tokens"`
	} `json:"usage"`
}

// use is what the answer used, as the CLI reports it.
func (e claudeTextGenEnvelope) use() agentproto.ModelUse {
	in := e.Usage.Input + e.Usage.CacheCreate + e.Usage.CacheRead
	if in+e.Usage.Output <= 0 {
		return agentproto.ModelUse{}
	}
	return agentproto.ModelUse{Calls: max(e.NumTurns, 1), Tokens: in + e.Usage.Output, Input: in, Cached: e.Usage.CacheRead, Output: e.Usage.Output}
}

func decodeClaudeTextGenEnvelope(stdout []byte) (claudeTextGenEnvelope, bool) {
	trimmed := bytes.TrimSpace(stdout)
	if len(trimmed) == 0 {
		return claudeTextGenEnvelope{}, false
	}
	// 1. Single JSON object envelope.
	if trimmed[0] == '{' {
		var single claudeTextGenEnvelope
		if json.Unmarshal(trimmed, &single) == nil {
			return single, true
		}
		// 2. NDJSON stream-json output (find last `type == "result"` or `is_error` line).
		lines := bytes.Split(trimmed, []byte("\n"))
		for i := len(lines) - 1; i >= 0; i-- {
			l := bytes.TrimSpace(lines[i])
			if len(l) == 0 || l[0] != '{' {
				continue
			}
			var cand claudeTextGenEnvelope
			if json.Unmarshal(l, &cand) == nil && (cand.Type == "result" || cand.IsError) {
				return cand, true
			}
		}
	}
	// 3. Array of messages (prefer last `is_error: true` or `type == "result"`, matching T3 Code).
	if trimmed[0] == '[' {
		var list []claudeTextGenEnvelope
		if json.Unmarshal(trimmed, &list) == nil {
			for i := len(list) - 1; i >= 0; i-- {
				if list[i].IsError || list[i].Type == "result" {
					return list[i], true
				}
			}
		}
	}
	return claudeTextGenEnvelope{}, false
}

func extractClaudeTextGenError(stdout []byte) string {
	env, ok := decodeClaudeTextGenEnvelope(stdout)
	if !ok || (!env.IsError && env.Subtype != "error_max_structured_output_retries") {
		return ""
	}
	if t := strings.TrimSpace(env.Result); t != "" {
		return t
	}
	var parts []string
	for _, e := range env.Errors {
		e = strings.TrimSpace(e)
		if e != "" && !strings.HasPrefix(e, "[ede_diagnostic]") {
			parts = append(parts, e)
		}
	}
	if len(parts) > 0 {
		return strings.Join(parts, "\n")
	}
	if env.Subtype == "error_max_structured_output_retries" {
		return "Claude could not produce the requested structured output."
	}
	return ""
}

func parseClaudeTextGenOutput(kind string, stdout []byte) (agentproto.ProviderTextGenResult, error) {
	out := agentproto.ProviderTextGenResult{Kind: kind}
	if env, ok := decodeClaudeTextGenEnvelope(stdout); ok {
		out.Use = env.use()
		if env.IsError || env.Subtype == "error_max_structured_output_retries" {
			if msg := extractClaudeTextGenError(stdout); msg != "" {
				return agentproto.ProviderTextGenResult{}, errors.New(msg)
			}
			return agentproto.ProviderTextGenResult{}, errors.New("claude text generation failed")
		}
		if len(env.StructuredOutput) > 0 {
			rawSO := bytes.TrimSpace(env.StructuredOutput)
			// Unwrap double-encoded JSON string in structured_output when present (T3 Code ClaudeTextGeneration).
			if len(rawSO) > 0 && rawSO[0] == '"' {
				var inner string
				if json.Unmarshal(rawSO, &inner) == nil {
					rawSO = bytes.TrimSpace([]byte(inner))
				}
			}
			var fields struct {
				Title       string `json:"title"`
				Body        string `json:"body"`
				Branch      string `json:"branch"`
				BranchName  string `json:"branch_name"`
				Subject     string `json:"subject"`
				Description string `json:"description"`
			}
			if json.Unmarshal(rawSO, &fields) == nil {
				out.Title = strings.TrimSpace(fields.Title)
				// Unwrap nested double-encoded `{"title": "{\"title\":\"...\"}"}` when model double-wraps.
				if strings.HasPrefix(out.Title, "{") {
					var inner struct {
						Title string `json:"title"`
					}
					if json.Unmarshal([]byte(out.Title), &inner) == nil && strings.TrimSpace(inner.Title) != "" {
						out.Title = strings.TrimSpace(inner.Title)
					}
				}
				out.Body = agentsvc.FirstNonEmptyString(strings.TrimSpace(fields.Body), strings.TrimSpace(fields.Description))
				out.Description = agentsvc.FirstNonEmptyString(strings.TrimSpace(fields.Description), strings.TrimSpace(fields.Body))
				out.BranchName = agentsvc.FirstNonEmptyString(strings.TrimSpace(fields.Branch), strings.TrimSpace(fields.BranchName))
				out.Subject = strings.TrimSpace(fields.Subject)
			}
		}
		out.Text = strings.TrimSpace(env.Result)
	} else {
		out.Text = strings.TrimSpace(string(stdout))
	}

	switch kind {
	case agentproto.ClaudeTextGenKindTitle:
		if out.Title == "" {
			out.Title = agentsvc.SanitizeGeneratedSessionTitle(out.Text)
		} else {
			out.Title = agentsvc.SanitizeGeneratedSessionTitle(out.Title)
		}
		out.Text = out.Title
	case agentproto.ClaudeTextGenKindBranch:
		if out.BranchName == "" {
			out.BranchName = strings.Trim(strings.TrimSpace(out.Text), "`\"' \n\r\t")
		}
		out.BranchName = agentsvc.SanitizeBranchName(out.BranchName)
		out.Text = out.BranchName
	case agentproto.ClaudeTextGenKindCommit:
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
		out.Subject = sanitizeCommitSubject(out.Subject)
		if out.Text == "" {
			if out.Body != "" {
				out.Text = out.Subject + "\n\n" + out.Body
			} else {
				out.Text = out.Subject
			}
		}
	case agentproto.ClaudeTextGenKindPR:
		if out.Title == "" && out.Text != "" {
			if first, rest, ok := strings.Cut(out.Text, "\n"); ok {
				out.Title = strings.TrimLeft(strings.TrimSpace(first), "# ")
				if out.Description == "" {
					out.Description = strings.TrimSpace(rest)
					out.Body = out.Description
				}
			} else {
				out.Title = out.Text
			}
		}
	}
	return out, nil
}

func sanitizeCommitSubject(s string) string {
	s = strings.TrimSpace(strings.TrimRight(strings.TrimSpace(s), "."))
	if s == "" {
		return "Update project files"
	}
	return agentsvc.TruncateUTF8Runes(s, 72)
}
