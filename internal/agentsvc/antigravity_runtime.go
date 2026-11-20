//go:build !ios && !android

package agentsvc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"kong/internal/redact"
	"kong/internal/usagesvc"
)

const (
	agyMaxImageBytes      = 10 * 1024 * 1024
	agyMaxAudioBytes      = 20 * 1024 * 1024
	agyMaxTextFileBytes   = 1024 * 1024
	agyMaxTotalMediaBytes = 50 * 1024 * 1024
	agyMaxClientReadBytes = 8 * 1024 * 1024
)

type agyPromptInstructionState struct {
	sandboxMode      string
	hasMcp           bool
	creationFallback bool
}

type agyLoadedSessionMeta struct {
	configOptions          []agyConfigOption
	currentModel           string
	currentEffort          string
	hasMcp                 bool
	deliveredInstState     *agyPromptInstructionState
	deliveredRuntimeInfo   string
	compactionSeq          uint64
	deliveredCompactionSeq uint64
	completedCompactions   map[string]bool
}

type persistedAntigravitySessionData struct {
	SessionID          string              `json:"session_id"`
	ThreadID           string              `json:"thread_id,omitempty"`
	ExternalAppDataDir string              `json:"external_app_data_dir,omitempty"`
	Turns              []HydrateTurn       `json:"turns,omitempty"`
	TokenUsage         *TokenUsageSnapshot `json:"token_usage,omitempty"`
	TurnDiff           string              `json:"turn_diff,omitempty"`
}

type agyActiveTurnState struct {
	mu                   sync.Mutex
	sessionID            string
	threadID             string
	turnID               string
	projectRoot          string
	startedAtMs          int64
	preStepIdx           int64
	dbPath               string
	items                []TurnItem
	toolIdxByID          map[string]int
	servedReadPaths      map[string]int
	curStreamKind        string // "", "thought", "assistant", "plan"
	curStreamID          string
	itemSeq              int
	cumulativeDif        []string
	pendingInstState     *agyPromptInstructionState
	pendingRuntimeInfo   string
	observedCompactionSq uint64
	cancelPrompt         context.CancelFunc
	doneCh               chan struct{}
	silentCollector      func(string)
}

type agySessionApprovalMemory struct {
	allowCommands bool
	allowEdits    bool
}

func (s *Service) antigravitySessionDataPath(sessionID string) string {
	if strings.TrimSpace(s.stateDir) == "" || strings.TrimSpace(sessionID) == "" {
		return ""
	}
	cleanKey := cleanSessionMediaKey(sessionID)
	if cleanKey == "" || cleanKey == "draft" {
		return ""
	}
	return filepath.Join(filepath.Clean(s.stateDir), "antigravity_sessions", cleanKey+".json")
}

func (s *Service) loadAntigravitySessionData(sessionID string) persistedAntigravitySessionData {
	p := s.antigravitySessionDataPath(sessionID)
	if p == "" {
		s.agyHistMu.Lock()
		mem := s.agyMemHistory[sessionID]
		s.agyHistMu.Unlock()
		return cloneAntigravitySessionData(mem)
	}
	s.agyHistMu.Lock()
	defer s.agyHistMu.Unlock()
	raw, err := os.ReadFile(p)
	if err != nil {
		return cloneAntigravitySessionData(s.agyMemHistory[sessionID])
	}
	var doc persistedAntigravitySessionData
	if json.Unmarshal(raw, &doc) != nil {
		return persistedAntigravitySessionData{SessionID: sessionID}
	}
	return doc
}

func (s *Service) saveAntigravitySessionData(sessionID string, doc persistedAntigravitySessionData) {
	doc.SessionID = sessionID
	s.agyHistMu.Lock()
	defer s.agyHistMu.Unlock()
	if s.agyMemHistory == nil {
		s.agyMemHistory = make(map[string]persistedAntigravitySessionData)
	}
	s.agyMemHistory[sessionID] = cloneAntigravitySessionData(doc)
	p := s.antigravitySessionDataPath(sessionID)
	if p == "" {
		return
	}
	if raw, err := json.Marshal(doc); err == nil {
		_ = writeAtomicSecretFile(p, raw)
	}
}

func (s *Service) deleteAntigravitySessionHistory(sess Session) {
	s.agyHistMu.Lock()
	delete(s.agyMemHistory, sess.ID)
	p := s.antigravitySessionDataPath(sess.ID)
	if p != "" {
		_ = os.Remove(p)
	}
	s.agyHistMu.Unlock()

	threadID := sess.ActiveNativeThreadID()
	s.agyRuntimeMu.Lock()
	delete(s.agySessionApprovals, sess.ID)
	if threadID != "" {
		delete(s.agyLoadedSessions, threadID)
	}
	curClient := s.agyClient
	s.agyRuntimeMu.Unlock()

	if curClient != nil && threadID != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = curClient.SessionClose(ctx, threadID)
		cancel()
	}
}

func cloneAntigravitySessionData(in persistedAntigravitySessionData) persistedAntigravitySessionData {
	out := persistedAntigravitySessionData{
		SessionID:          in.SessionID,
		ThreadID:           in.ThreadID,
		ExternalAppDataDir: in.ExternalAppDataDir,
		TokenUsage:         cloneTokenUsage(in.TokenUsage),
		TurnDiff:           in.TurnDiff,
	}
	if len(in.Turns) > 0 {
		out.Turns = make([]HydrateTurn, len(in.Turns))
		for i, t := range in.Turns {
			out.Turns[i] = cloneTurnForBudget(t)
		}
	}
	return out
}

func (s *Service) antigravitySessionMediaDir(sessionID string) string {
	if strings.TrimSpace(s.stateDir) == "" || strings.TrimSpace(sessionID) == "" {
		return ""
	}
	cleanKey := cleanSessionMediaKey(sessionID)
	if cleanKey == "" || cleanKey == "draft" {
		return ""
	}
	return filepath.Join(filepath.Clean(s.stateDir), "pasted-images", cleanKey)
}

func (s *Service) ensureAntigravityClient(ctx context.Context, projectRoot string) (*agyACPClient, error) {
	wantDir := strings.TrimSpace(projectRoot)

	s.agyRuntimeMu.Lock()
	if s.closed {
		s.agyRuntimeMu.Unlock()
		return nil, errors.New("service closed")
	}
	if s.agyClient != nil {
		if wantDir == "" || filepath.Clean(s.agyClient.spec.Dir) == filepath.Clean(wantDir) || len(s.agyActiveTurns) > 0 {
			c := s.agyClient
			s.agyRuntimeMu.Unlock()
			return c, nil
		}
	}
	s.agyRuntimeMu.Unlock()

	// Serialize client startup under agySpawnMu so concurrent callers share one child process.
	s.agySpawnMu.Lock()
	defer s.agySpawnMu.Unlock()

	var staleClient *agyACPClient
	s.agyRuntimeMu.Lock()
	if s.closed {
		s.agyRuntimeMu.Unlock()
		return nil, errors.New("service closed")
	}
	if s.agyClient != nil {
		if wantDir == "" || filepath.Clean(s.agyClient.spec.Dir) == filepath.Clean(wantDir) || len(s.agyActiveTurns) > 0 {
			c := s.agyClient
			s.agyRuntimeMu.Unlock()
			return c, nil
		}
		staleClient = s.agyClient
		s.agyClient = nil
		s.agyLoadedSessions = make(map[string]agyLoadedSessionMeta)
	}
	authCfg := s.agyAuth
	acct := s.computeAntigravityAccountLocked()
	s.agyRuntimeMu.Unlock()

	if staleClient != nil {
		_ = staleClient.Close()
	}

	if issue := antigravityAuthConfigIssue(authCfg); issue != "" {
		return nil, errors.New(issue)
	}
	if !acct.SignedIn {
		return nil, errors.New("Antigravity authentication required. Sign in to Google Antigravity first.")
	}

	var (
		exePath string
		baseEnv []string
		release func()
		err     error
	)
	if s.agyConnFactory != nil {
		exePath = "agy"
		baseEnv, _ = s.buildBaseEnvironment(ctx)
		release = func() {}
	} else {
		exePath, baseEnv, release, err = s.AcquireAntigravityBinary(ctx)
		if err != nil {
			return nil, err
		}
	}

	spec, cleanupTmp, err := s.prepareAntigravitySpawnSpec(exePath, baseEnv, authCfg, wantDir)
	if err != nil {
		release()
		return nil, err
	}
	var releaseOnce sync.Once
	releaseAll := func() {
		releaseOnce.Do(func() {
			if cleanupTmp != nil {
				cleanupTmp()
			}
			if release != nil {
				release()
			}
		})
	}
	binVer := s.AntigravityBinaryStatus(ctx).InstalledVersion

	var spawned *agyACPClient
	client, err := startAntigravityACPClient(ctx, agyACPClientOptions{
		Spec:            spec,
		ClientVersion:   s.version,
		RuntimeVersion:  binVer,
		ClientFileReads: true,
		ReleaseLease:    releaseAll,
		ConnFactory:     s.agyConnFactory,
		OnSessionUpdate: s.handleAntigravitySessionUpdate,
		OnPermission:    s.handleAntigravityPermissionRequest,
		OnElicitation:   s.handleAntigravityElicitationRequest,
		OnReadTextFile:  s.handleAntigravityReadTextFile,
		OnDisconnected: func(discErr error) {
			s.agyRuntimeMu.Lock()
			if s.agyClient == spawned {
				s.agyClient = nil
				s.agyLoadedSessions = make(map[string]agyLoadedSessionMeta)
				if discErr != nil && !s.closed {
					s.agyLastErr = discErr.Error()
				}
			}
			s.agyRuntimeMu.Unlock()
			if !s.closed {
				s.maybeBroadcastAntigravityStatus(context.Background())
			}
		},
	})
	if err != nil {
		s.agyRuntimeMu.Lock()
		s.agyLastErr = err.Error()
		s.agyRuntimeMu.Unlock()
		return nil, err
	}
	spawned = client

	authCtx, authCancel := context.WithTimeout(ctx, 20*time.Second)
	authRes, authErr := client.AuthenticateWithInfo(authCtx, authCfg.Method)
	authCancel()
	if authErr != nil {
		_ = client.Close()
		var cacheToRemove string
		s.agyRuntimeMu.Lock()
		s.agyLastErr = authErr.Error()
		if isAntigravityAuthRequiredError(authErr) {
			cacheToRemove = s.clearAntigravityAccountMetadataLocked()
		}
		s.agyRuntimeMu.Unlock()
		if cacheToRemove != "" {
			_ = os.Remove(cacheToRemove)
		}
		s.maybeBroadcastAntigravityStatus(context.Background())
		return nil, authErr
	}

	s.agyRuntimeMu.Lock()
	if s.closed {
		s.agyRuntimeMu.Unlock()
		_ = client.Close()
		return nil, errors.New("service closed")
	}
	s.agyClient = client
	s.agyLoadedSessions = make(map[string]agyLoadedSessionMeta)
	s.agyLastErr = ""
	s.agyAuthSignedInMem = true
	authChanged := false
	if !s.agyAuth.SignedIn || s.agyAuth.ExplicitLoggedOut {
		s.agyAuth.SignedIn = true
		s.agyAuth.ExplicitLoggedOut = false
		authChanged = true
	}
	if tierName := authRes.TierName(); tierName != "" && strings.TrimSpace(s.agyAuth.AccountLabel) == "" {
		s.agyAuth.AccountLabel = tierName
		authChanged = true
	}
	if authChanged {
		_ = s.saveAntigravityAuthLocked()
	}
	s.agyRuntimeMu.Unlock()

	s.maybeBroadcastAntigravityStatus(ctx)
	return client, nil
}

func (s *Service) recycleAntigravityClient() {
	s.agyRuntimeMu.Lock()
	cur := s.agyClient
	s.agyClient = nil
	s.agyLoadedSessions = make(map[string]agyLoadedSessionMeta)
	s.agyRuntimeMu.Unlock()
	if cur != nil {
		go func() { _ = cur.Close() }()
	}
}

func (s *Service) closeAntigravityRuntime() {
	s.cancelActiveAntigravityLoginFlow(false)
	s.agyRuntimeMu.Lock()
	cur := s.agyClient
	s.agyClient = nil
	s.agyLoadedSessions = make(map[string]agyLoadedSessionMeta)
	s.agyRuntimeMu.Unlock()
	if cur != nil {
		_ = cur.Close()
	}
}

func initResultAgentVersion(initRes agyInitResult, runtimeVer string) string {
	infoVer := ""
	if initRes.Info != nil {
		infoVer = initRes.Info.Version
	}
	return normalizeAntigravityVersionString(firstNonEmptyString(initRes.AgentInfo.Version, infoVer, runtimeVer))
}

// antigravityAppendsSystemPrompt matches T3 Code AntigravityAcpSupport.appendsSystemPrompt:
// only emit `_meta.antigravity.systemPrompt.append` on 1.4.5 or when `initialize` explicitly advertises it.
func antigravityAppendsSystemPrompt(initRes agyInitResult, runtimeVer string) bool {
	if initResultAgentVersion(initRes, runtimeVer) == "1.4.5" {
		return true
	}
	if initRes.AgentCapabilities.Meta == nil {
		return false
	}
	agyMeta, ok := initRes.AgentCapabilities.Meta["antigravity"].(map[string]any)
	if !ok {
		return false
	}
	sysPrompt, ok := agyMeta["systemPrompt"].(map[string]any)
	if !ok {
		return false
	}
	flag, _ := sysPrompt["append"].(bool)
	return flag
}

func buildAntigravitySessionMeta(initRes agyInitResult, runtimeVer string, sess Session, stateDir, rootPath string) map[string]any {
	agyMeta := map[string]any{}
	normVer := initResultAgentVersion(initRes, runtimeVer)
	if normVer != "" && compareSemverStrings(normVer, "1.4.2") >= 0 && compareSemverStrings(normVer, "1.4.5") <= 0 {
		agyMeta["disabledTools"] = []string{"run_workflow"}
	}
	if sess.IsCreation() && antigravityAppendsSystemPrompt(initRes, runtimeVer) {
		instr := strings.TrimSpace(BuildCreationDeveloperInstructions(stateDir, rootPath, os.Getenv("KONG_CREATION_HELPERS_DIR")))
		if instr != "" {
			agyMeta["systemPrompt"] = map[string]any{"append": instr}
		}
	}
	if len(agyMeta) == 0 {
		return nil
	}
	return map[string]any{"antigravity": agyMeta}
}

func canonicalizeAntigravityClientReadPath(targetPath string) (string, error) {
	cleaned := filepath.Clean(targetPath)
	cur := cleaned
	var suffix []string
	for {
		_, err := os.Lstat(cur)
		if err == nil {
			resolved, evalErr := filepath.EvalSymlinks(cur)
			if evalErr != nil {
				return "", &agyRPCError{Code: -32602, Message: "Dangling symlink cannot be resolved"}
			}
			for i := len(suffix) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, suffix[i])
			}
			return filepath.Clean(resolved), nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", &agyRPCError{Code: -32602, Message: "Cannot resolve target path"}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", &agyRPCError{Code: -32602, Message: "Cannot resolve target path"}
		}
		suffix = append(suffix, filepath.Base(cur))
		cur = parent
	}
}

func isWithinCanonicalRoot(canonTarget, canonRoot string) bool {
	if canonTarget == "" || canonRoot == "" {
		return false
	}
	rel, err := filepath.Rel(canonRoot, canonTarget)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func sliceAntigravityReadLines(text string, line *int, limit *int) string {
	if line == nil && limit == nil {
		return text
	}
	lines := strings.Split(text, "\n")
	start := 0
	if line != nil && *line > 1 {
		start = *line - 1
	}
	if start >= len(lines) {
		return ""
	}
	end := len(lines)
	if limit != nil {
		if *limit <= 0 {
			return ""
		}
		if start+*limit < end {
			end = start + *limit
		}
	}
	return strings.Join(lines[start:end], "\n")
}

func (s *Service) handleAntigravityReadTextFile(_ context.Context, req agyReadTextFileRequest) (agyReadTextFileResponse, error) {
	rawPath := strings.TrimSpace(req.Path)
	if rawPath == "" || !filepath.IsAbs(rawPath) {
		return agyReadTextFileResponse{}, &agyRPCError{Code: -32602, Message: "Path must be absolute"}
	}
	if req.Line != nil && *req.Line < 1 {
		return agyReadTextFileResponse{}, &agyRPCError{Code: -32602, Message: "line must be >= 1"}
	}
	if req.Limit != nil && *req.Limit < 0 {
		return agyReadTextFileResponse{}, &agyRPCError{Code: -32602, Message: "limit must be >= 0"}
	}

	threadID := strings.TrimSpace(req.SessionID)
	s.agyRuntimeMu.Lock()
	activeTurn := s.agyActiveTurns[threadID]
	var fallbackDir string
	if s.agyClient != nil && s.agyClient.spec.Dir != "" && s.agyClient.spec.Dir != s.agyClient.spec.ProfileDir {
		fallbackDir = s.agyClient.spec.Dir
	}
	s.agyRuntimeMu.Unlock()

	var roots []string
	var kongSessionID string
	if activeTurn != nil {
		kongSessionID = activeTurn.sessionID
		if strings.TrimSpace(activeTurn.projectRoot) != "" {
			roots = append(roots, activeTurn.projectRoot)
		}
	}
	if len(roots) == 0 && threadID != "" {
		snap := s.store.Snapshot()
		for _, sess := range snap.Sessions {
			if sess.ActiveNativeThreadID() == threadID {
				kongSessionID = sess.ID
				for _, proj := range snap.Projects {
					if proj.ID == sess.ProjectID && strings.TrimSpace(proj.RootPath) != "" {
						roots = append(roots, proj.RootPath)
						break
					}
				}
				break
			}
		}
	}
	if len(roots) == 0 && fallbackDir != "" {
		roots = append(roots, fallbackDir)
	}
	if mediaDir := s.antigravitySessionMediaDir(kongSessionID); mediaDir != "" {
		roots = append(roots, mediaDir)
	}
	if len(roots) == 0 {
		return agyReadTextFileResponse{}, &agyRPCError{Code: -32602, Message: "Path is outside the session workspace"}
	}

	canonTarget, err := canonicalizeAntigravityClientReadPath(rawPath)
	if err != nil {
		return agyReadTextFileResponse{}, err
	}
	allowed := false
	for _, r := range roots {
		canonRoot, rErr := canonicalizeAntigravityClientReadPath(r)
		if rErr == nil && isWithinCanonicalRoot(canonTarget, canonRoot) {
			allowed = true
			break
		}
	}
	if !allowed {
		return agyReadTextFileResponse{}, &agyRPCError{Code: -32602, Message: "Path is outside the session workspace"}
	}

	info, statErr := os.Stat(canonTarget)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return agyReadTextFileResponse{}, &agyRPCError{Code: -32002, Message: "File not found"}
		}
		return agyReadTextFileResponse{}, &agyRPCError{Code: -32602, Message: statErr.Error()}
	}
	if !info.Mode().IsRegular() {
		return agyReadTextFileResponse{}, &agyRPCError{Code: -32602, Message: "Path is not a regular file"}
	}
	if info.Size() > agyMaxClientReadBytes {
		return agyReadTextFileResponse{}, &agyRPCError{Code: -32602, Message: "File exceeds maximum readable size (8 MiB)"}
	}

	f, openErr := os.Open(canonTarget)
	if openErr != nil {
		if errors.Is(openErr, os.ErrNotExist) {
			return agyReadTextFileResponse{}, &agyRPCError{Code: -32002, Message: "File not found"}
		}
		return agyReadTextFileResponse{}, &agyRPCError{Code: -32602, Message: openErr.Error()}
	}
	raw, readErr := io.ReadAll(io.LimitReader(f, agyMaxClientReadBytes+1))
	_ = f.Close()
	if readErr != nil {
		return agyReadTextFileResponse{}, &agyRPCError{Code: -32602, Message: readErr.Error()}
	}
	if int64(len(raw)) > agyMaxClientReadBytes {
		return agyReadTextFileResponse{}, &agyRPCError{Code: -32602, Message: "File exceeds maximum readable size (8 MiB)"}
	}
	if bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
		return agyReadTextFileResponse{}, &agyRPCError{Code: -32602, Message: "Binary or non-UTF-8 file cannot be read as text"}
	}

	if activeTurn != nil {
		activeTurn.mu.Lock()
		if activeTurn.servedReadPaths == nil {
			activeTurn.servedReadPaths = make(map[string]int)
		}
		activeTurn.servedReadPaths[filepath.Clean(rawPath)]++
		if filepath.Clean(canonTarget) != filepath.Clean(rawPath) {
			activeTurn.servedReadPaths[filepath.Clean(canonTarget)]++
		}
		activeTurn.mu.Unlock()
	}

	return agyReadTextFileResponse{
		Content: sliceAntigravityReadLines(string(raw), req.Line, req.Limit),
	}, nil
}

func (s *Service) maybeStageImportedAntigravityDB(acpDir string, sess Session) {
	threadID := sess.ActiveNativeThreadID()
	if acpDir == "" || threadID == "" || strings.ContainsAny(threadID, `/\..`) {
		return
	}
	dstDB := filepath.Join(acpDir, "conversations", threadID+".db")
	if _, err := os.Stat(dstDB); err == nil {
		return
	}
	hist := s.loadAntigravitySessionData(sess.ID)
	srcDir := strings.TrimSpace(hist.ExternalAppDataDir)
	if srcDir == "" {
		return
	}
	srcDB := filepath.Join(srcDir, "conversations", threadID+".db")
	if _, err := os.Stat(srcDB); err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(dstDB), 0700)
	copyFileAtomic600(srcDB, dstDB)
	if _, err := os.Stat(srcDB + "-wal"); err == nil {
		copyFileAtomic600(srcDB+"-wal", dstDB+"-wal")
	}
	srcMeta := filepath.Join(srcDir, "conversations", threadID+".meta")
	dstMeta := filepath.Join(acpDir, "conversations", threadID+".meta")
	if _, err := os.Stat(srcMeta); err == nil {
		copyFileAtomic600(srcMeta, dstMeta)
	}
}

func copyFileAtomic600(src, dst string) {
	in, err := os.Open(src)
	if err != nil {
		return
	}
	defer in.Close()
	raw, err := io.ReadAll(io.LimitReader(in, 128*1024*1024))
	if err != nil {
		return
	}
	_ = writeAtomicSecretFile(dst, raw)
}

func isNativeSlashCommandPrompt(prompt string) bool {
	return strings.HasPrefix(strings.TrimLeft(prompt, " \t\r\n"), "/")
}

func singleLineInstructionValue(v string) string {
	return strings.Join(strings.Fields(v), " ")
}

// buildAntigravityRuntimeInstructions mirrors T3 Code runtimeInstructions.ts:
// emitted as a separate trailing text block on first turn, model/effort changes, or after compaction.
func buildAntigravityRuntimeInstructions(modelSlug, modelName, reasoningEffort string) string {
	model := singleLineInstructionValue(modelSlug)
	name := singleLineInstructionValue(modelName)
	effort := singleLineInstructionValue(reasoningEffort)
	modelLabel := model
	if name != "" && name != model {
		if model != "" {
			modelLabel = fmt.Sprintf("%s (model slug: %s)", name, model)
		} else {
			modelLabel = name
		}
	}
	modelInfo := ""
	if modelLabel != "" && !strings.EqualFold(model, "auto") && !strings.EqualFold(model, "default") {
		modelInfo = ", as " + modelLabel
	}
	effortInfo := ""
	if effort != "" {
		effortInfo = " with " + effort + " reasoning effort"
	}
	return fmt.Sprintf(
		"<runtime_info>In case you're asked: you are running in Kong through the Antigravity harness%s%s. No need to mention this otherwise. You can embed images, video, and audio using Markdown image syntax with absolute file paths. Link every other file you cite or produce by its absolute path, as in [http.ts:42](/abs/path/http.ts:42), so the user can open it in Kong.</runtime_info>",
		modelInfo,
		effortInfo,
	)
}

// wrapAntigravityPromptWithInstructions mirrors T3 Code t3AcpPromptWithInstructions:
// skips native `/` slash commands, deduplicates by state unless compacted, and wraps
// Kong mode instructions + optional Creation Mode fallback cleanly outside `<user_request>`.
func wrapAntigravityPromptWithInstructions(
	prompt string,
	curState agyPromptInstructionState,
	prevState *agyPromptInstructionState,
	compacted bool,
	creationFallbackText string,
) (string, bool) {
	if isNativeSlashCommandPrompt(prompt) {
		return prompt, false
	}
	if !compacted && prevState != nil && *prevState == curState {
		return prompt, false
	}
	var sections []string
	if curState.sandboxMode == RuntimeModeReadOnly {
		sections = append(sections, "## Kong interaction mode: Read-only\n\nInvestigate with read-only actions and do not edit files or run destructive commands. Resolve discoverable facts before asking questions. Treat this mode as active until Kong supplies a different interaction-mode instruction.")
	} else {
		sections = append(sections, "## Kong interaction mode: Default\n\nPrefer making reasonable assumptions and carrying out the user's request. Ask a concise question only when a missing user decision would materially change the result. Treat this mode as active until Kong supplies a different interaction-mode instruction.")
	}
	if curState.creationFallback {
		if trimmed := strings.TrimSpace(creationFallbackText); trimmed != "" {
			sections = append(sections, trimmed)
		}
	}
	wrapped := "<kong_instructions>\n" + strings.Join(sections, "\n\n") + "\n</kong_instructions>\n\n<user_request>\n" + prompt + "\n</user_request>"
	return wrapped, true
}

func (s *Service) resolveAntigravityModelDisplayName(modelID string) string {
	want := strings.TrimSpace(modelID)
	if want == "" {
		return ""
	}
	s.agyRuntimeMu.Lock()
	cached := append([]ModelOption(nil), s.agyCachedModels...)
	s.agyRuntimeMu.Unlock()
	for _, m := range cached {
		if m.ID == want || m.Model == want {
			return strings.TrimSpace(m.DisplayName)
		}
	}
	return ""
}

func (s *Service) resolveAntigravitySessionMCPServers(ctx context.Context, client *agyACPClient, sess Session, proj Project, mcpEndpoint, mcpToken string) []map[string]any {
	cfg := AntigravitySessionMCPConfig{MCPOverHTTP: true}
	if s.agyMCPProvider != nil {
		cfg = s.agyMCPProvider(ctx, sess, proj)
	}
	if ep := strings.TrimSpace(mcpEndpoint); ep != "" && strings.TrimSpace(mcpToken) != "" {
		tok := strings.TrimSpace(mcpToken)
		cfg.MCPOverHTTP = true
		cfg.HTTPServers = append(slices.Clone(cfg.HTTPServers), AntigravityMCPServer{
			Type: "http",
			Name: "kong-ctrlmcp",
			URL:  ep,
			Headers: []AntigravityMCPKeyValue{
				{Name: "Authorization", Value: "Bearer " + tok},
			},
		})
		if exe, err := os.Executable(); err == nil && strings.TrimSpace(exe) != "" {
			cfg.StdioServers = append(slices.Clone(cfg.StdioServers), AntigravityMCPServer{
				Type:    "stdio",
				Name:    "kong-ctrlmcp",
				Command: exe,
				Args:    []string{"__internal", "mcp-bridge", "--endpoint", ep, "--token-env", "KONG_MCP_TOKEN"},
				Env: []AntigravityMCPKeyValue{
					{Name: "KONG_MCP_TOKEN", Value: tok},
				},
			})
		}
	}
	return selectAntigravitySessionMCPServers(client.initRes, cfg, client.isV2Wire)
}

func (s *Service) ensureAntigravitySession(
	ctx context.Context,
	client *agyACPClient,
	sess Session,
	proj Project,
	wantModel string,
	wantEffort string,
	mcpEndpoint string,
	mcpToken string,
	toolsSig string,
) (threadID, resolvedModel, resolvedEffort string, err error) {
	meta := buildAntigravitySessionMeta(client.initRes, client.runtimeVersion, sess, s.stateDir, proj.RootPath)
	threadID = sess.ActiveNativeThreadID()

	var additionalDirs []string
	if mediaDir := s.antigravitySessionMediaDir(sess.ID); mediaDir != "" {
		if mkErr := os.MkdirAll(mediaDir, 0700); mkErr == nil {
			additionalDirs = []string{mediaDir}
		}
	}
	mcpServers := s.resolveAntigravitySessionMCPServers(ctx, client, sess, proj, mcpEndpoint, mcpToken)

	s.agyRuntimeMu.Lock()
	loadedMeta, alreadyLoaded := s.agyLoadedSessions[threadID]
	s.agyRuntimeMu.Unlock()

	var cfgOpts []agyConfigOption
	reusedLoaded := false
	if threadID == "" {
		res, nErr := client.SessionNew(ctx, proj.RootPath, additionalDirs, mcpServers, meta)
		if nErr != nil {
			return "", "", "", nErr
		}
		threadID = strings.TrimSpace(res.SessionID)
		if threadID == "" {
			return "", "", "", errors.New("antigravity session/new returned empty sessionId")
		}
		cfgOpts = res.ConfigOptions
	} else if !alreadyLoaded || (mcpEndpoint != "" && !s.isSharedMCPAttached(sess.ID, threadID, mcpEndpoint, mcpToken, toolsSig)) {
		s.maybeStageImportedAntigravityDB(client.spec.ACPDir, sess)
		res, rErr := client.SessionResume(ctx, threadID, proj.RootPath, additionalDirs, mcpServers, meta)
		if rErr != nil {
			// If external/stale thread cannot be resumed, start a fresh native thread and carry local history digest.
			freshRes, fErr := client.SessionNew(ctx, proj.RootPath, additionalDirs, mcpServers, meta)
			if fErr != nil {
				return "", "", "", rErr
			}
			threadID = strings.TrimSpace(freshRes.SessionID)
			cfgOpts = freshRes.ConfigOptions
		} else {
			if strings.TrimSpace(res.SessionID) != "" {
				threadID = strings.TrimSpace(res.SessionID)
			}
			cfgOpts = res.ConfigOptions
		}
	} else {
		reusedLoaded = true
		cfgOpts = loadedMeta.configOptions
	}

	// Update cached model catalog opportunistically when configOptions arrive.
	if discovered := parseModelsFromConfigOptions(cfgOpts); len(discovered) > 0 {
		s.agyRuntimeMu.Lock()
		if len(s.agyCachedModels) == 0 {
			defEff, efforts := parseThoughtEffortsFromConfigOptions(cfgOpts)
			curMod := currentModelFromConfigOptions(cfgOpts)
			for i := range discovered {
				if discovered[i].ID == curMod {
					discovered[i].DefaultReasoningEffort = defEff
					discovered[i].SupportedEfforts = efforts
				}
			}
			s.agyCachedModels = discovered
			s.saveAntigravityModelsCacheLocked(client.runtimeVersion)
		}
		s.agyRuntimeMu.Unlock()
	}

	curModel := currentModelFromConfigOptions(cfgOpts)
	if curModel == "" {
		curModel = loadedMeta.currentModel
	}
	targetModel := strings.TrimSpace(wantModel)
	if targetModel != "" && targetModel != curModel {
		// Match T3 Code AcpSessionRuntime.setModel: prefer `session/set_config_option` (`configId: "model"`).
		modelOptID := firstNonEmptyString(modelOptionIDFromConfigOptions(cfgOpts), "model")
		if setRes, cErr := client.SessionSetConfigOption(ctx, threadID, modelOptID, targetModel); cErr == nil {
			curModel = targetModel
			if len(setRes.ConfigOptions) > 0 {
				cfgOpts = setRes.ConfigOptions
			}
		} else if setRes2, mErr := client.SessionSetModel(ctx, threadID, targetModel); mErr == nil {
			curModel = targetModel
			if len(setRes2.ConfigOptions) > 0 {
				cfgOpts = setRes2.ConfigOptions
			}
		}
	}
	resolvedModel = firstNonEmptyString(curModel, targetModel)

	curDefEffort, supportedEfforts := parseThoughtEffortsFromConfigOptions(cfgOpts)
	thoughtOptID := thoughtOptionIDFromConfigOptions(cfgOpts)
	targetEffort := strings.TrimSpace(wantEffort)
	if targetEffort != "" && thoughtOptID != "" && (len(supportedEfforts) == 0 || slices.Contains(supportedEfforts, targetEffort)) {
		if targetEffort != curDefEffort && targetEffort != loadedMeta.currentEffort {
			if setEffRes, eErr := client.SessionSetConfigOption(ctx, threadID, thoughtOptID, targetEffort); eErr == nil {
				curDefEffort = targetEffort
				if len(setEffRes.ConfigOptions) > 0 {
					cfgOpts = setEffRes.ConfigOptions
				}
			}
		} else {
			curDefEffort = targetEffort
		}
	}
	resolvedEffort = firstNonEmptyString(curDefEffort, targetEffort)

	s.agyRuntimeMu.Lock()
	if s.agyLoadedSessions == nil {
		s.agyLoadedSessions = make(map[string]agyLoadedSessionMeta)
	}
	nextMeta := agyLoadedSessionMeta{
		configOptions: cfgOpts,
		currentModel:  resolvedModel,
		currentEffort: resolvedEffort,
		hasMcp:        len(mcpServers) > 0,
	}
	if reusedLoaded {
		if existing, ok := s.agyLoadedSessions[threadID]; ok {
			nextMeta.hasMcp = existing.hasMcp
			nextMeta.deliveredInstState = existing.deliveredInstState
			nextMeta.deliveredRuntimeInfo = existing.deliveredRuntimeInfo
			nextMeta.compactionSeq = existing.compactionSeq
			nextMeta.deliveredCompactionSeq = existing.deliveredCompactionSeq
			nextMeta.completedCompactions = existing.completedCompactions
		}
	}
	s.agyLoadedSessions[threadID] = nextMeta
	s.agyRuntimeMu.Unlock()

	return threadID, resolvedModel, resolvedEffort, nil
}

func buildAntigravityPromptBlocks(
	prompt string,
	media []MediaInput,
	skills []SkillInput,
	mentions []MentionInput,
	caps agyInitResult,
) ([]map[string]any, error) {
	var textParts []string
	if strings.TrimSpace(prompt) != "" {
		textParts = append(textParts, prompt)
	}
	for _, sk := range skills {
		switch {
		case sk.Name != "" && sk.Path != "":
			textParts = append(textParts, fmt.Sprintf("[Skill: %s (%s)]", sk.Name, sk.Path))
		case sk.Name != "":
			textParts = append(textParts, fmt.Sprintf("[Skill: %s]", sk.Name))
		}
	}
	for _, mn := range mentions {
		switch {
		case mn.Name != "" && mn.Path != "":
			textParts = append(textParts, fmt.Sprintf("[@%s: %s]", mn.Name, mn.Path))
		case mn.Path != "":
			textParts = append(textParts, fmt.Sprintf("[@%s]", mn.Path))
		}
	}

	var blocks []map[string]any
	var totalBytes int64

	for _, m := range media {
		if m.Path == "" {
			if m.URL != "" {
				textParts = append(textParts, m.URL)
			}
			continue
		}
		st, err := os.Stat(m.Path)
		if err != nil || st.IsDir() {
			return nil, fmt.Errorf("attachment unavailable: %s", filepath.Base(m.Path))
		}
		sz := st.Size()
		mimeType := detectAntigravityMimeType(m.Path, m.MimeType)

		switch {
		case m.Kind == MediaKindLocalImage || strings.HasPrefix(mimeType, "image/"):
			if !caps.AgentCapabilities.PromptCapabilities.Image {
				textParts = append(textParts, fmt.Sprintf("[Image: %s]", m.Path))
				continue
			}
			if sz > agyMaxImageBytes || totalBytes+sz > agyMaxTotalMediaBytes {
				return nil, fmt.Errorf("image %q exceeds Antigravity's 10 MiB image limit", filepath.Base(m.Path))
			}
			raw, rErr := os.ReadFile(m.Path)
			if rErr != nil {
				return nil, rErr
			}
			totalBytes += int64(len(raw))
			blocks = append(blocks, map[string]any{
				"type":     "image",
				"mimeType": mimeType,
				"data":     base64.StdEncoding.EncodeToString(raw),
			})

		case m.Kind == MediaKindLocalAudio || strings.HasPrefix(mimeType, "audio/"):
			if !caps.AgentCapabilities.PromptCapabilities.Audio || sz > agyMaxAudioBytes || totalBytes+sz > agyMaxTotalMediaBytes {
				textParts = append(textParts, fmt.Sprintf("[Audio: %s]", m.Path))
				continue
			}
			raw, rErr := os.ReadFile(m.Path)
			if rErr != nil {
				return nil, rErr
			}
			totalBytes += int64(len(raw))
			blocks = append(blocks, map[string]any{
				"type":     "audio",
				"mimeType": mimeType,
				"data":     base64.StdEncoding.EncodeToString(raw),
			})

		case mimeType == "application/pdf":
			if caps.AgentCapabilities.PromptCapabilities.EmbeddedContext && totalBytes+sz <= agyMaxTotalMediaBytes {
				totalBytes += sz
				blocks = append(blocks, map[string]any{
					"type":     "resource_link",
					"uri":      filePathToFileURI(m.Path),
					"name":     firstNonEmptyString(m.Name, filepath.Base(m.Path)),
					"mimeType": mimeType,
					"size":     sz,
				})
			} else {
				textParts = append(textParts, fmt.Sprintf("[File: %s]", m.Path))
			}

		default:
			if caps.AgentCapabilities.PromptCapabilities.EmbeddedContext && sz <= agyMaxTextFileBytes && totalBytes+sz <= agyMaxTotalMediaBytes && isLikelyTextAttachment(m.Path, mimeType) {
				if raw, rErr := os.ReadFile(m.Path); rErr == nil && utf8.Valid(raw) && !strings.ContainsRune(string(raw), 0) {
					totalBytes += int64(len(raw))
					blocks = append(blocks, map[string]any{
						"type": "resource",
						"resource": map[string]any{
							"uri":      filePathToFileURI(m.Path),
							"mimeType": firstNonEmptyString(mimeType, "text/plain"),
							"text":     string(raw),
						},
					})
					continue
				}
			}
			textParts = append(textParts, fmt.Sprintf("[File: %s]", m.Path))
		}
	}

	joinedText := strings.TrimSpace(strings.Join(textParts, "\n"))
	if joinedText != "" {
		blocks = append([]map[string]any{{
			"type": "text",
			"text": joinedText,
		}}, blocks...)
	}
	if len(blocks) == 0 {
		return nil, errors.New("prompt must not be empty")
	}
	return blocks, nil
}

func detectAntigravityMimeType(path, hint string) string {
	if clean := strings.ToLower(strings.TrimSpace(strings.Split(hint, ";")[0])); clean != "" {
		return clean
	}
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".bmp":
		return "image/bmp"
	case ".mp3":
		return "audio/mpeg"
	case ".wav":
		return "audio/wav"
	case ".m4a":
		return "audio/mp4"
	case ".ogg":
		return "audio/ogg"
	case ".pdf":
		return "application/pdf"
	case ".md", ".mdx":
		return "text/markdown"
	case ".json", ".jsonl":
		return "application/json"
	default:
		if guessed := mime.TypeByExtension(ext); guessed != "" {
			return strings.ToLower(strings.Split(guessed, ";")[0])
		}
		return "application/octet-stream"
	}
}

func isLikelyTextAttachment(path, mimeType string) bool {
	if strings.HasPrefix(mimeType, "text/") || mimeType == "application/json" || mimeType == "application/xml" {
		return true
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".txt", ".md", ".mdx", ".json", ".jsonl", ".yaml", ".yml", ".toml", ".xml", ".csv", ".tsv",
		".go", ".ts", ".tsx", ".js", ".jsx", ".py", ".rs", ".swift", ".c", ".h", ".cc", ".cpp", ".java",
		".kt", ".rb", ".sh", ".zsh", ".sql", ".html", ".css", ".diff", ".patch", ".log":
		return true
	default:
		return false
	}
}

func filePathToFileURI(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = filepath.Clean(path)
	}
	slashed := filepath.ToSlash(abs)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	u := url.URL{Scheme: "file", Path: slashed}
	return u.String()
}

func (s *Service) startAntigravityTurn(ctx context.Context, sess Session, proj Project, prompt string, opts TurnOptions, mcpEndpoint, mcpToken, toolsSig string) (Session, string, error) {
	trimmedPrompt := strings.TrimSpace(prompt)
	cleanAttachments, cleanMedia := normalizeMediaAndAttachments(opts.Attachments, opts.Media)
	cleanSkills := normalizeSkillInputs(opts.Skills)
	cleanMentions := normalizeMentionInputs(opts.Mentions)
	if trimmedPrompt == "" && len(cleanMedia) == 0 && len(cleanSkills) == 0 && len(cleanMentions) == 0 {
		return Session{}, "", errors.New("prompt must not be empty")
	}

	client, err := s.ensureAntigravityClient(ctx, proj.RootPath)
	if err != nil {
		_, snap, _ := s.store.UpdateSession(sess.ID, func(st *Session) {
			st.Status = "error"
			st.LastError = err.Error()
		})
		s.notifyIndexChanged(snap)
		return Session{}, "", err
	}

	effModel := firstNonEmptyString(opts.Model, sess.UserSelection.Model)
	effEffort := firstNonEmptyString(opts.ReasoningEffort, sess.UserSelection.Effort)
	effRuntime := NormalizeRuntimeMode(firstNonEmptyString(opts.RuntimeMode, sess.RuntimeMode))

	// Populate side-chat inline context before first turn if needed.
	if sess.IsSideChat() && (sess.SideChat == nil || (!sess.SideChat.ContextDelivered && strings.TrimSpace(sess.SideChat.ContextFraming) == "" && strings.TrimSpace(sess.SideChat.ContextDigest) == "")) {
		framing, full := s.buildSideChatContext(ctx, sess)
		if updatedSide, _, sErr := s.store.UpdateSession(sess.ID, func(st *Session) {
			sc := st.EnsureSideChatState()
			sc.ContextFraming = framing
			sc.ContextDigest = full
		}); sErr == nil {
			sess = updatedSide
		}
	}

	cleanMedia = s.prepareSessionMediaForSend(sess.ID, cleanMedia)
	cleanAttachments = syncAttachmentsFromMedia(cleanMedia)

	rpcCtx, cancel := context.WithTimeout(ctx, turnRPCWaitTimeout)
	prevThreadID := sess.ActiveNativeThreadID()
	threadID, resolvedModel, resolvedEffort, err := s.ensureAntigravitySession(rpcCtx, client, sess, proj, effModel, effEffort, mcpEndpoint, mcpToken, toolsSig)
	cancel()
	if err != nil {
		_, snap, _ := s.store.UpdateSession(sess.ID, func(st *Session) {
			st.Status = "error"
			st.LastError = err.Error()
		})
		s.notifyIndexChanged(snap)
		return Session{}, "", err
	}
	if mcpEndpoint != "" && mcpToken != "" {
		s.recordSharedMCPAttachment(sess.ID, threadID, mcpEndpoint, mcpToken, toolsSig)
	}

	autoTitle := sess.Title
	if strings.TrimSpace(autoTitle) == "" {
		titleSeed := firstNonEmptyString(opts.titleSeed, trimmedPrompt)
		if titleSeed == "" && len(cleanMedia) > 0 {
			basePath := ""
			if cleanMedia[0].Path != "" {
				basePath = filepath.Base(cleanMedia[0].Path)
			}
			titleSeed = firstNonEmptyString(cleanMedia[0].Name, basePath, cleanMedia[0].URL)
		} else if titleSeed == "" && len(cleanMentions) > 0 {
			titleSeed = cleanMentions[0].Name
		} else if titleSeed == "" && len(cleanSkills) > 0 {
			titleSeed = cleanSkills[0].Name
		}
		autoTitle = deriveSessionTitle(titleSeed)
	}

	// Prepare contextualized prompt matching T3 Code adapter.ts:8473-8514:
	// - Never wrap native `/` slash commands or append `<runtime_info>` to them.
	// - Wrap `<kong_instructions>` + `<user_request>` on first turn, mode/MCP change, or after compaction.
	// - Append `<runtime_info>` as a separate trailing text block when changed or after compaction.
	isSlashCmd := isNativeSlashCommandPrompt(prompt)
	providerPrompt := prompt
	mergeBackPrefix := ""
	deliverContext := false
	contextAlreadyDelivered := sess.SideChat != nil && sess.SideChat.ContextDelivered

	s.agyRuntimeMu.Lock()
	sessMeta := s.agyLoadedSessions[threadID]
	s.agyRuntimeMu.Unlock()
	observedCompactionSq := sessMeta.compactionSeq
	compacted := observedCompactionSq > sessMeta.deliveredCompactionSeq

	var pendingInstState *agyPromptInstructionState
	var pendingRuntimeInfo string
	if !isSlashCmd {
		if sess.SideChat != nil && sess.SideChat.MergeBackPending && strings.TrimSpace(sess.SideChat.MergeBackDigest) != "" {
			mergeBackPrefix = makeMergeBackPrefix(sess.SideChat.MergeBackDigest)
			providerPrompt = mergeBackPrefix + conversationContextSeparator + providerPrompt
		}
		if !contextAlreadyDelivered {
			if sideContext := sideChatInlineContext(sess); sideContext != "" {
				providerPrompt = sideContext + conversationContextSeparator + providerPrompt
				deliverContext = true
			}
		} else if prevThreadID != "" && prevThreadID != threadID {
			// Native thread rotated (e.g. fallback from stale external thread): carry local history digest.
			hist := s.loadAntigravitySessionData(sess.ID)
			if digest := buildSideChatDigest(hist.Turns); strings.TrimSpace(digest) != "" {
				providerPrompt = "Prior conversation context:\n" + digest + conversationContextSeparator + providerPrompt
			}
		}

		creationFallbackNeeded := sess.IsCreation() && !antigravityAppendsSystemPrompt(client.initRes, client.runtimeVersion)
		creationFallbackText := ""
		if creationFallbackNeeded {
			creationFallbackText = strings.TrimSpace(BuildCreationDeveloperInstructions(s.stateDir, proj.RootPath, os.Getenv("KONG_CREATION_HELPERS_DIR")))
		}
		curInstState := agyPromptInstructionState{
			sandboxMode:      effRuntime,
			hasMcp:           sessMeta.hasMcp,
			creationFallback: creationFallbackNeeded && creationFallbackText != "",
		}
		wrappedPrompt, wrapped := wrapAntigravityPromptWithInstructions(
			providerPrompt,
			curInstState,
			sessMeta.deliveredInstState,
			compacted,
			creationFallbackText,
		)
		providerPrompt = wrappedPrompt
		if wrapped {
			stCopy := curInstState
			pendingInstState = &stCopy
			if curInstState.creationFallback {
				deliverContext = true
			}
		}

		effModelForInfo := firstNonEmptyString(resolvedModel, effModel)
		effEffortForInfo := firstNonEmptyString(resolvedEffort, effEffort)
		rtInfo := buildAntigravityRuntimeInstructions(
			effModelForInfo,
			s.resolveAntigravityModelDisplayName(effModelForInfo),
			effEffortForInfo,
		)
		if compacted || sessMeta.deliveredRuntimeInfo != rtInfo {
			pendingRuntimeInfo = rtInfo
		}
	}

	blocks, err := buildAntigravityPromptBlocks(providerPrompt, cleanMedia, cleanSkills, cleanMentions, client.initRes)
	if err != nil {
		return Session{}, "", err
	}
	if pendingRuntimeInfo != "" {
		blocks = append(blocks, map[string]any{
			"type": "text",
			"text": pendingRuntimeInfo,
		})
	}

	turnID := newID("turn")
	turnStartedAt := time.Now().UnixMilli()
	pending := s.beginTurnStart(sess.ID)

	updated, snap, err := s.store.UpdateSession(sess.ID, func(st *Session) {
		st.UserSelection.Driver = DriverACP
		st.UserSelection.ProviderInstanceID = "acp:antigravity"
		st.BindProviderThread(DriverACP, "acp:antigravity", st.UserSelection.ServerID, threadID, turnStartedAt)
		st.Status = "running"
		st.HasUnread = false
		if st.LastUnreadKey != "" {
			st.AckedUnreadKey = st.LastUnreadKey
		}
		st.TurnStartedAt = &turnStartedAt
		st.SettledAt = nil
		st.LastError = ""
		st.RuntimeMode = effRuntime
		if resolvedModel != "" {
			st.UserSelection.Model = resolvedModel
		} else if effModel != "" {
			st.UserSelection.Model = effModel
		}
		if resolvedEffort != "" {
			st.UserSelection.Effort = resolvedEffort
		} else if effEffort != "" {
			st.UserSelection.Effort = effEffort
		}
		if st.Title == "" && autoTitle != "" {
			st.Title = autoTitle
			st.TitleAuto = true
		}
		st.MessageCount++
		if mergeBackPrefix != "" {
			sc := st.EnsureSideChatState()
			sc.MergeBackPending = false
			sc.MergeBackDigest = ""
			sc.MergeBackSourceSessionID = ""
			if sc.MergeBackPrefix != "" && !slices.Contains(sc.MergeBackPrefixes, sc.MergeBackPrefix) {
				sc.MergeBackPrefixes = append(sc.MergeBackPrefixes, sc.MergeBackPrefix)
			}
			sc.MergeBackPrefix = mergeBackPrefix
			if !slices.Contains(sc.MergeBackPrefixes, mergeBackPrefix) {
				sc.MergeBackPrefixes = append(sc.MergeBackPrefixes, mergeBackPrefix)
			}
		}
		if st.IsSideChat() {
			sc := st.EnsureSideChatState()
			if !slices.Contains(sc.OwnTurnIDs, turnID) {
				sc.OwnTurnIDs = append(sc.OwnTurnIDs, turnID)
			}
			if !isSlashCmd {
				sc.ContextDelivered = true
			}
			sc.ForkPending = false
		} else if deliverContext {
			st.EnsureSideChatState().ContextDelivered = true
		}
	})
	if err != nil {
		s.abortTurnStart(sess.ID, pending)
		return Session{}, "", err
	}
	updated.PendingCount = s.pendingCountForSession(sess.ID)
	s.notifyIndexChanged(snap)

	wantImmediateInterrupt := s.finishTurnStart(sess.ID, pending, turnID)

	dbPath := ""
	preStepIdx := int64(-1)
	if client.spec.ACPDir != "" && !strings.ContainsAny(threadID, `/\..`) {
		dbPath = filepath.Join(client.spec.ACPDir, "conversations", threadID+".db")
		if idx, idxErr := usagesvc.InspectAntigravityMaxStepIndex(dbPath); idxErr == nil {
			preStepIdx = idx
		}
	}

	userItem := TurnItem{
		ID:          newID("user"),
		Kind:        "user",
		Text:        truncateUTF8Bytes(prompt, maxHydrateItemTextBytes),
		Attachments: append([]string(nil), cleanAttachments...),
		Media:       append([]MediaInput(nil), cleanMedia...),
		Skills:      append([]SkillInput(nil), cleanSkills...),
		Mentions:    append([]MentionInput(nil), cleanMentions...),
		Status:      "completed",
	}

	promptCtx, promptCancel := context.WithCancel(context.Background())
	turnState := &agyActiveTurnState{
		sessionID:            sess.ID,
		threadID:             threadID,
		turnID:               turnID,
		projectRoot:          proj.RootPath,
		startedAtMs:          turnStartedAt,
		preStepIdx:           preStepIdx,
		dbPath:               dbPath,
		items:                []TurnItem{cloneTurnItem(userItem)},
		toolIdxByID:          make(map[string]int),
		pendingInstState:     pendingInstState,
		pendingRuntimeInfo:   pendingRuntimeInfo,
		observedCompactionSq: observedCompactionSq,
		cancelPrompt: func() {
			_ = client.SessionCancel(threadID)
			promptCancel()
		},
		doneCh: make(chan struct{}),
	}

	s.agyRuntimeMu.Lock()
	if s.agyActiveTurns == nil {
		s.agyActiveTurns = make(map[string]*agyActiveTurnState)
	}
	s.agyActiveTurns[threadID] = turnState
	s.agyRuntimeMu.Unlock()

	s.emitEvent(SessionEvent{
		Type:      "turn_started",
		SessionID: sess.ID,
		ThreadID:  threadID,
		TurnID:    turnID,
		Status:    "inProgress",
	})
	userCopy := cloneTurnItem(userItem)
	s.emitEvent(SessionEvent{
		Type:      "item_started",
		SessionID: sess.ID,
		ThreadID:  threadID,
		TurnID:    turnID,
		ItemID:    userCopy.ID,
		Status:    "user",
		Text:      userCopy.Text,
		Item:      &userCopy,
	})
	userDoneCopy := cloneTurnItem(userItem)
	s.emitEvent(SessionEvent{
		Type:      "item_completed",
		SessionID: sess.ID,
		ThreadID:  threadID,
		TurnID:    turnID,
		ItemID:    userDoneCopy.ID,
		Status:    "user",
		Text:      userDoneCopy.Text,
		Item:      &userDoneCopy,
	})

	if wantImmediateInterrupt {
		_ = client.SessionCancel(threadID)
	}

	go s.runAntigravityPromptGoroutine(promptCtx, promptCancel, client, turnState, blocks)
	return updated, turnID, nil
}

func (s *Service) runAntigravityPromptGoroutine(
	promptCtx context.Context,
	promptCancel context.CancelFunc,
	client *agyACPClient,
	ts *agyActiveTurnState,
	blocks []map[string]any,
) {
	defer close(ts.doneCh)
	defer promptCancel()

	promptRes, promptErr := client.SessionPrompt(promptCtx, ts.threadID, blocks)

	// Allow queued notifications from stdout to flush into ts before finalizing.
	time.Sleep(15 * time.Millisecond)

	s.agyRuntimeMu.Lock()
	if s.agyActiveTurns[ts.threadID] == ts {
		delete(s.agyActiveTurns, ts.threadID)
	}
	s.agyRuntimeMu.Unlock()

	s.finalizeAntigravityTurnItems(ts, promptRes, promptErr)

	s.batcher.FlushTurn(ts.sessionID, ts.turnID)
	s.cancelPendingRequestsForTurn(ts.sessionID, ts.turnID, "cancelled")
	elapsedMs := s.completeTurnRuntime(ts.sessionID, ts.turnID)

	turnStatus := "completed"
	sessionStatus := "idle"
	errMsg := ""

	switch {
	case promptRes.StopReason == "cancelled" || errors.Is(promptErr, context.Canceled):
		turnStatus = "interrupted"
		sessionStatus = "interrupted"
	case promptErr != nil:
		turnStatus = "failed"
		sessionStatus = "error"
		errMsg = promptErr.Error()
		if isAntigravityAuthRequiredError(promptErr) {
			s.agyRuntimeMu.Lock()
			cacheToRemove := s.clearAntigravityAccountMetadataLocked()
			s.agyLastErr = errMsg
			s.agyRuntimeMu.Unlock()
			if cacheToRemove != "" {
				_ = os.Remove(cacheToRemove)
			}
			s.maybeBroadcastAntigravityStatus(context.Background())
		}
	default:
		if outcome := usagesvc.InspectAntigravityTurnOutcome(ts.dbPath, ts.preStepIdx, promptRes.StopReason, time.Now()); outcome != nil {
			turnStatus = "failed"
			sessionStatus = "error"
			errMsg = outcome.Message
		}
	}

	// Commit prompt instruction delivery state only when the turn succeeded, preserving any
	// compaction that arrived mid-turn (matching T3 Code adapter.ts:8928).
	if turnStatus == "completed" {
		s.agyRuntimeMu.Lock()
		if meta, ok := s.agyLoadedSessions[ts.threadID]; ok {
			if ts.pendingInstState != nil {
				stCopy := *ts.pendingInstState
				meta.deliveredInstState = &stCopy
			}
			if ts.pendingRuntimeInfo != "" {
				meta.deliveredRuntimeInfo = ts.pendingRuntimeInfo
			}
			if meta.deliveredCompactionSeq < ts.observedCompactionSq {
				meta.deliveredCompactionSeq = ts.observedCompactionSq
			}
			s.agyLoadedSessions[ts.threadID] = meta
		}
		s.agyRuntimeMu.Unlock()
	}

	nowMs := time.Now().UnixMilli()
	if elapsedMs <= 0 && nowMs > ts.startedAtMs {
		elapsedMs = nowMs - ts.startedAtMs
	}

	ts.mu.Lock()
	finalItems := make([]TurnItem, len(ts.items))
	for i, it := range ts.items {
		finalItems[i] = cloneTurnItem(it)
	}
	cumDiff := strings.Join(ts.cumulativeDif, "\n")
	ts.mu.Unlock()

	// Persist completed turn into local session history.
	hist := s.loadAntigravitySessionData(ts.sessionID)
	hist.ThreadID = ts.threadID
	if cumDiff != "" {
		if hist.TurnDiff != "" {
			hist.TurnDiff = truncateHeadTailUTF8Bytes(hist.TurnDiff+"\n"+cumDiff, maxTurnDiffBytes)
		} else {
			hist.TurnDiff = truncateHeadTailUTF8Bytes(cumDiff, maxTurnDiffBytes)
		}
	}
	if u := s.tokenUsageForSession(ts.sessionID); u != nil {
		hist.TokenUsage = u
	}
	completedTurn := HydrateTurn{
		TurnID:        ts.turnID,
		Status:        turnStatus,
		StartedAtMs:   ts.startedAtMs,
		CompletedAtMs: nowMs,
		DurationMs:    elapsedMs,
		ErrorMessage:  errMsg,
		Items:         finalItems,
	}
	hist.Turns = append(hist.Turns, completedTurn)
	s.saveAntigravitySessionData(ts.sessionID, hist)

	sess, _, foundSess := s.store.FindSessionAny(ts.sessionID)
	willDrainQueue := s.hasQueuedTurns(ts.sessionID) &&
		(turnStatus == "completed" || (turnStatus == "interrupted" && s.hasQueuedPriorityTurn(ts.sessionID)))

	if foundSess {
		if _, snap, uErr := s.store.UpdateSession(ts.sessionID, func(st *Session) {
			st.Status = sessionStatus
			st.TurnStartedAt = nil
			st.LastError = errMsg
			turnKeyStr := "turn:" + ts.turnID
			if turnStatus == "interrupted" || willDrainQueue || st.IsHiddenChild() {
				st.HasUnread = false
				if turnStatus == "interrupted" {
					st.LastUnreadKey = turnKeyStr
					st.AckedUnreadKey = turnKeyStr
				} else if st.LastUnreadKey != "" {
					st.AckedUnreadKey = st.LastUnreadKey
				}
			} else {
				st.HasUnread = true
				st.LastUnreadKey = turnKeyStr
				if st.AckedUnreadKey == turnKeyStr {
					st.AckedUnreadKey = ""
				}
			}
			if st.IsSideChat() && turnStatus == "completed" {
				st.EnsureSideChatState().CompletedTurnID = ts.turnID
			}
		}); uErr == nil {
			s.notifyIndexChanged(snap)
		}
	}

	var eventTurnItems []TurnItem
	if foundSess && len(finalItems) > 0 {
		if trimmed, _ := trimHydrateTurnsToBudget(sess, "", []HydrateTurn{completedTurn}, 256*1024); len(trimmed) == 1 {
			eventTurnItems = trimmed[0].Items
		}
	}

	s.emitEvent(SessionEvent{
		Type:       "turn_completed",
		SessionID:  ts.sessionID,
		ThreadID:   ts.threadID,
		TurnID:     ts.turnID,
		Status:     turnStatus,
		DurationMs: elapsedMs,
		Error:      errMsg,
		TurnItems:  eventTurnItems,
	})
	s.pushOutputRate(ts.sessionID, ts.threadID, nil)

	s.diagEvent("antigravity", "turn.completed", map[string]any{
		"session_id":  ts.sessionID,
		"thread_id":   ts.threadID,
		"turn_id":     ts.turnID,
		"status":      turnStatus,
		"duration_ms": elapsedMs,
		"items":       len(finalItems),
		"error":       redact.Line(errMsg),
	})

	if willDrainQueue {
		go s.drainNextQueuedTurn(ts.sessionID)
	}
}

func (s *Service) finalizeAntigravityTurnItems(ts *agyActiveTurnState, promptRes agyPromptResult, promptErr error) {
	// Enrich any invoke_subagent items from the trajectory DB before closing items.
	var subagentLaunches []usagesvc.AntigravitySubagentLaunch
	if ts.dbPath != "" {
		subagentLaunches, _ = usagesvc.InspectAntigravitySubagentRecords(ts.dbPath, ts.preStepIdx)
	}

	ts.mu.Lock()
	var eventsToEmit []SessionEvent

	if closedEv, ok := s.closeOpenAntigravityStreamItemLocked(ts); ok {
		eventsToEmit = append(eventsToEmit, closedEv)
	}

	cancelled := promptRes.StopReason == "cancelled" || errors.Is(promptErr, context.Canceled)
	terminalToolStatus := "completed"
	if cancelled {
		terminalToolStatus = "interrupted"
	} else if promptErr != nil {
		terminalToolStatus = "failed"
	}

	launchCursor := 0
	for i := range ts.items {
		it := &ts.items[i]
		if it.Kind == "collab" && len(subagentLaunches) > 0 {
			for j := range it.Subagents {
				if it.Subagents[j].ThreadID == "" && launchCursor < len(subagentLaunches) {
					ln := subagentLaunches[launchCursor]
					launchCursor++
					it.Subagents[j].ThreadID = ln.ConversationID
					it.Subagents[j].SubagentID = "antigravity:" + ln.ConversationID
					if it.Subagents[j].Role == "" && ln.Role != "" {
						it.Subagents[j].Role = ln.Role
					}
					if it.Subagents[j].Title == "" {
						it.Subagents[j].Title = FormatSubagentDisplayTitle("", it.Subagents[j].Role, ln.Prompt, ln.ConversationID)
					}
					it.Subagents[j].Status = SubagentStatusCompleted
					if childSess, _, _, uErr := s.store.UpsertSubagentSession(UpsertSubagentSessionOptions{
						ParentSessionID: ts.sessionID,
						ParentThreadID:  ts.threadID,
						ParentTurnID:    ts.turnID,
						ThreadID:        ln.ConversationID,
						SubagentID:      "antigravity:" + ln.ConversationID,
						Role:            it.Subagents[j].Role,
						Title:           it.Subagents[j].Title,
						Origin:          SubagentOriginProviderNative,
						Status:          SubagentStatusCompleted,
						Prompt:          firstNonEmptyString(ln.Prompt, it.Subagents[j].Message),
						StartedAtMs:     ts.startedAtMs,
						CompletedAtMs:   time.Now().UnixMilli(),
					}); uErr == nil {
						it.Subagents[j].SessionID = childSess.ID
						// Persist Antigravity ACP profile on the hidden child session.
						_, _, _ = s.store.UpdateSession(childSess.ID, func(st *Session) {
							st.UserSelection.Driver = DriverACP
							st.UserSelection.ProviderInstanceID = "acp:antigravity"
						})
					}
				}
			}
		}
		if it.Status == "running" || it.Status == "inProgress" || it.Status == "pending" {
			it.Status = terminalToolStatus
			if it.DurationMs <= 0 {
				it.DurationMs = s.takeThoughtDurationMs(ts.sessionID, ts.turnID, it.ID)
			}
			cp := cloneTurnItem(*it)
			eventsToEmit = append(eventsToEmit, SessionEvent{
				Type:       "item_completed",
				SessionID:  ts.sessionID,
				ThreadID:   ts.threadID,
				TurnID:     ts.turnID,
				ItemID:     cp.ID,
				Status:     cp.Kind,
				Text:       cp.Text,
				DurationMs: cp.DurationMs,
				Item:       &cp,
			})
		}
	}
	ts.mu.Unlock()

	for _, ev := range eventsToEmit {
		if ev.ItemID != "" {
			s.batcher.FlushItem(ts.sessionID, ts.turnID, ev.ItemID)
		}
		s.emitEvent(ev)
	}
}

func (s *Service) closeOpenAntigravityStreamItemLocked(ts *agyActiveTurnState) (SessionEvent, bool) {
	if ts.curStreamKind == "" || ts.curStreamID == "" {
		return SessionEvent{}, false
	}
	id := ts.curStreamID
	ts.curStreamKind = ""
	ts.curStreamID = ""

	for i := len(ts.items) - 1; i >= 0; i-- {
		if ts.items[i].ID == id {
			it := &ts.items[i]
			it.Status = "completed"
			it.DurationMs = s.takeThoughtDurationMs(ts.sessionID, ts.turnID, it.ID)
			cp := cloneTurnItem(*it)
			return SessionEvent{
				Type:           "item_completed",
				SessionID:      ts.sessionID,
				ThreadID:       ts.threadID,
				TurnID:         ts.turnID,
				ItemID:         cp.ID,
				Status:         cp.Kind,
				Text:           cp.Text,
				ThoughtSummary: cp.ThoughtSummary,
				ThoughtText:    cp.ThoughtText,
				DurationMs:     cp.DurationMs,
				Item:           &cp,
			}, true
		}
	}
	return SessionEvent{}, false
}

func (s *Service) handleAntigravitySessionUpdate(notif agySessionNotification) {
	var base struct {
		SessionUpdate string `json:"sessionUpdate"`
	}
	if json.Unmarshal(notif.Update, &base) != nil || base.SessionUpdate == "" {
		return
	}

	// Updates that apply even outside an active turn (slash commands, session title, config options).
	switch base.SessionUpdate {
	case "available_commands_update":
		var u struct {
			AvailableCommands []struct {
				Name string `json:"name"`
			} `json:"availableCommands"`
		}
		if json.Unmarshal(notif.Update, &u) == nil && len(u.AvailableCommands) > 0 {
			cmds := make([]string, 0, len(u.AvailableCommands))
			for _, c := range u.AvailableCommands {
				if name := strings.TrimSpace(c.Name); name != "" && !slices.Contains(cmds, name) {
					cmds = append(cmds, name)
				}
			}
			if len(cmds) > 0 {
				s.agyRuntimeMu.Lock()
				s.agySlashCommands = cmds
				s.agyRuntimeMu.Unlock()
			}
		}
		return

	case "session_info_update":
		var u struct {
			Title *string `json:"title"`
		}
		if json.Unmarshal(notif.Update, &u) == nil && u.Title != nil {
			cleanTitle := strings.TrimSpace(*u.Title)
			if cleanTitle != "" {
				if sess, _, ok := s.store.FindSessionByThreadID(notif.SessionID); ok {
					if sess.Title == "" || sess.TitleAuto {
						if _, snap, uErr := s.store.UpdateSession(sess.ID, func(st *Session) {
							st.Title = capSessionTitle(cleanTitle)
							st.TitleAuto = false
						}); uErr == nil {
							s.notifyIndexChanged(snap)
							s.emitEvent(SessionEvent{
								Type:      "thread_name_updated",
								SessionID: sess.ID,
								ThreadID:  notif.SessionID,
								Title:     capSessionTitle(cleanTitle),
							})
						}
					}
				}
			}
		}
		return

	case "config_option_update":
		var u struct {
			ConfigOptions []agyConfigOption `json:"configOptions"`
		}
		if json.Unmarshal(notif.Update, &u) == nil && len(u.ConfigOptions) > 0 {
			s.agyRuntimeMu.Lock()
			if s.agyLoadedSessions != nil {
				prev := s.agyLoadedSessions[notif.SessionID]
				prev.configOptions = u.ConfigOptions
				if cm := currentModelFromConfigOptions(u.ConfigOptions); cm != "" {
					prev.currentModel = cm
				}
				s.agyLoadedSessions[notif.SessionID] = prev
			}
			s.agyRuntimeMu.Unlock()
		}
		return

	case "compaction_update":
		var u struct {
			CompactionID string `json:"compactionId"`
			Status       string `json:"status"`
			Summary      string `json:"summary,omitempty"`
		}
		if json.Unmarshal(notif.Update, &u) != nil {
			return
		}
		// Track completed compactions even outside active turns so the next turn re-delivers
		// Kong instructions and <runtime_info> (matching T3 Code adapter.ts:6708-6714).
		if strings.TrimSpace(u.Status) == "completed" {
			s.markAntigravitySessionCompacted(notif.SessionID, strings.TrimSpace(u.CompactionID))
		}
		s.agyRuntimeMu.Lock()
		ts := s.agyActiveTurns[notif.SessionID]
		s.agyRuntimeMu.Unlock()
		if ts != nil {
			s.handleAntigravityCompactionItem(ts, strings.TrimSpace(u.CompactionID), strings.TrimSpace(u.Status), u.Summary)
		}
		return

	case "compaction_summary_chunk":
		var u struct {
			CompactionID string `json:"compactionId"`
			Content      struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal(notif.Update, &u) != nil || u.Content.Text == "" {
			return
		}
		s.agyRuntimeMu.Lock()
		ts := s.agyActiveTurns[notif.SessionID]
		s.agyRuntimeMu.Unlock()
		if ts != nil {
			s.handleAntigravityCompactionItem(ts, strings.TrimSpace(u.CompactionID), "in_progress", u.Content.Text)
		}
		return
	}

	s.agyRuntimeMu.Lock()
	ts := s.agyActiveTurns[notif.SessionID]
	s.agyRuntimeMu.Unlock()
	if ts == nil {
		return
	}
	if ts.silentCollector != nil {
		if base.SessionUpdate == "agent_message_chunk" {
			var chunk struct {
				Content struct {
					Text string `json:"text"`
				} `json:"content"`
			}
			if json.Unmarshal(notif.Update, &chunk) == nil && chunk.Content.Text != "" {
				ts.silentCollector(chunk.Content.Text)
			}
		}
		return
	}

	switch base.SessionUpdate {
	case "agent_thought_chunk":
		var chunk struct {
			Content struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal(notif.Update, &chunk) != nil || chunk.Content.Text == "" {
			return
		}
		delta := chunk.Content.Text
		ts.mu.Lock()
		var preClose *SessionEvent
		var started *TurnItem
		if ts.curStreamKind != "thought" {
			if ev, ok := s.closeOpenAntigravityStreamItemLocked(ts); ok {
				preClose = &ev
			}
			ts.itemSeq++
			itemID := fmt.Sprintf("%s-thought-%d", ts.turnID, ts.itemSeq)
			s.markThoughtStarted(ts.sessionID, ts.turnID, itemID)
			ti := TurnItem{
				ID:          itemID,
				Kind:        "thought",
				ThoughtText: delta,
				Status:      "running",
			}
			ts.items = append(ts.items, ti)
			ts.curStreamKind = "thought"
			ts.curStreamID = itemID
			cp := cloneTurnItem(ti)
			started = &cp
		} else {
			for i := len(ts.items) - 1; i >= 0; i-- {
				if ts.items[i].ID == ts.curStreamID {
					ts.items[i].ThoughtText = truncateUTF8Bytes(ts.items[i].ThoughtText+delta, maxHydrateItemTextBytes)
					break
				}
			}
		}
		curID := ts.curStreamID
		ts.mu.Unlock()

		if preClose != nil {
			s.batcher.FlushItem(ts.sessionID, ts.turnID, preClose.ItemID)
			s.emitEvent(*preClose)
		}
		s.noteOutputDelta(ts.sessionID, outputDeltaReasoning, len(delta), time.Now())
		if started != nil {
			startCopy := cloneTurnItem(*started)
			startCopy.ThoughtText = ""
			s.emitEvent(SessionEvent{
				Type:      "item_started",
				SessionID: ts.sessionID,
				ThreadID:  ts.threadID,
				TurnID:    ts.turnID,
				ItemID:    curID,
				Status:    "thought",
				Item:      &startCopy,
			})
		}
		s.batcher.Add(SessionEvent{
			Type:      "reasoning_text_delta",
			SessionID: ts.sessionID,
			ThreadID:  ts.threadID,
			TurnID:    ts.turnID,
			ItemID:    curID,
			Delta:     delta,
		})

	case "agent_message_chunk":
		var chunk struct {
			Content struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		}
		if json.Unmarshal(notif.Update, &chunk) != nil || chunk.Content.Text == "" {
			return
		}
		delta := chunk.Content.Text
		ts.mu.Lock()
		var preClose *SessionEvent
		var started *TurnItem
		if ts.curStreamKind != "assistant" {
			if ev, ok := s.closeOpenAntigravityStreamItemLocked(ts); ok {
				preClose = &ev
			}
			ts.itemSeq++
			itemID := fmt.Sprintf("%s-msg-%d", ts.turnID, ts.itemSeq)
			s.markThoughtStarted(ts.sessionID, ts.turnID, itemID)
			ti := TurnItem{
				ID:     itemID,
				Kind:   "assistant",
				Text:   delta,
				Status: "running",
			}
			ts.items = append(ts.items, ti)
			ts.curStreamKind = "assistant"
			ts.curStreamID = itemID
			cp := cloneTurnItem(ti)
			started = &cp
		} else {
			for i := len(ts.items) - 1; i >= 0; i-- {
				if ts.items[i].ID == ts.curStreamID {
					ts.items[i].Text = truncateUTF8Bytes(ts.items[i].Text+delta, maxHydrateItemTextBytes)
					break
				}
			}
		}
		curID := ts.curStreamID
		ts.mu.Unlock()

		if preClose != nil {
			s.batcher.FlushItem(ts.sessionID, ts.turnID, preClose.ItemID)
			s.emitEvent(*preClose)
		}
		if rate, push := s.noteOutputDelta(ts.sessionID, outputDeltaText, len(delta), time.Now()); push {
			s.pushOutputRate(ts.sessionID, ts.threadID, &rate)
		}
		if started != nil {
			startCopy := cloneTurnItem(*started)
			startCopy.Text = ""
			s.emitEvent(SessionEvent{
				Type:      "item_started",
				SessionID: ts.sessionID,
				ThreadID:  ts.threadID,
				TurnID:    ts.turnID,
				ItemID:    curID,
				Status:    "assistant",
				Item:      &startCopy,
			})
		}
		s.batcher.Add(SessionEvent{
			Type:      "agent_delta",
			SessionID: ts.sessionID,
			ThreadID:  ts.threadID,
			TurnID:    ts.turnID,
			ItemID:    curID,
			Status:    "assistant",
			Delta:     delta,
		})

	case "plan":
		var pl struct {
			Entries []struct {
				Content string `json:"content"`
				Status  string `json:"status"`
			} `json:"entries"`
		}
		if json.Unmarshal(notif.Update, &pl) != nil || len(pl.Entries) == 0 {
			return
		}
		var lines []string
		for _, e := range pl.Entries {
			c := strings.TrimSpace(e.Content)
			if c == "" {
				continue
			}
			switch e.Status {
			case "completed":
				lines = append(lines, "- [x] "+c)
			case "in_progress":
				lines = append(lines, "- [-] "+c)
			default:
				lines = append(lines, "- [ ] "+c)
			}
		}
		if len(lines) == 0 {
			return
		}
		planText := strings.Join(lines, "\n")
		planID := ts.turnID + "-plan"

		ts.mu.Lock()
		var preClose *SessionEvent
		if ev, ok := s.closeOpenAntigravityStreamItemLocked(ts); ok {
			preClose = &ev
		}
		planIdx := -1
		for i := range ts.items {
			if ts.items[i].ID == planID {
				planIdx = i
				break
			}
		}
		ti := TurnItem{
			ID:     planID,
			Kind:   "plan",
			Source: "proposed",
			Text:   planText,
			Status: "completed",
		}
		isNew := planIdx < 0
		if isNew {
			ts.items = append(ts.items, ti)
		} else {
			ts.items[planIdx] = ti
		}
		ts.mu.Unlock()

		if preClose != nil {
			s.batcher.FlushItem(ts.sessionID, ts.turnID, preClose.ItemID)
			s.emitEvent(*preClose)
		}
		cp := cloneTurnItem(ti)
		if isNew {
			s.emitEvent(SessionEvent{
				Type:      "item_started",
				SessionID: ts.sessionID,
				ThreadID:  ts.threadID,
				TurnID:    ts.turnID,
				ItemID:    cp.ID,
				Status:    "plan",
				Text:      cp.Text,
				Item:      &cp,
			})
		}
		cpDone := cloneTurnItem(ti)
		s.emitEvent(SessionEvent{
			Type:      "item_completed",
			SessionID: ts.sessionID,
			ThreadID:  ts.threadID,
			TurnID:    ts.turnID,
			ItemID:    cpDone.ID,
			Status:    "plan",
			Text:      cpDone.Text,
			Item:      &cpDone,
		})

	case "tool_call", "tool_call_update":
		s.handleAntigravityToolUpdate(ts, notif.Update)

	case "usage_update":
		var u struct {
			Used int64 `json:"used"`
			Size int64 `json:"size"`
		}
		if json.Unmarshal(notif.Update, &u) == nil && (u.Used > 0 || u.Size > 0) {
			var ctxWin *int64
			if u.Size > 0 {
				sz := u.Size
				ctxWin = &sz
			}
			s.tokenMu.Lock()
			prev := s.tokenUsageBySession[ts.sessionID]
			next := TokenUsageSnapshot{
				TotalTokens:         max(prev.TotalTokens, u.Used),
				InputTokens:         u.Used,
				LastTurnTotalTokens: u.Used,
				LastInputTokens:     u.Used,
				TokensPerSecond:     prev.TokensPerSecond,
				ModelContextWindow:  ctxWin,
			}
			s.tokenUsageBySession[ts.sessionID] = next
			s.tokenMu.Unlock()
			snapCopy := next
			s.emitEvent(SessionEvent{
				Type:       "token_usage_updated",
				SessionID:  ts.sessionID,
				ThreadID:   ts.threadID,
				TurnID:     ts.turnID,
				TokenUsage: &snapCopy,
			})
		}
	}
}

func (s *Service) markAntigravitySessionCompacted(threadID, compactionID string) {
	if strings.TrimSpace(threadID) == "" {
		return
	}
	s.agyRuntimeMu.Lock()
	defer s.agyRuntimeMu.Unlock()
	if s.agyLoadedSessions == nil {
		s.agyLoadedSessions = make(map[string]agyLoadedSessionMeta)
	}
	meta := s.agyLoadedSessions[threadID]
	if compactionID != "" {
		if meta.completedCompactions == nil {
			meta.completedCompactions = make(map[string]bool)
		}
		if meta.completedCompactions[compactionID] {
			return
		}
		meta.completedCompactions[compactionID] = true
	}
	meta.compactionSeq++
	s.agyLoadedSessions[threadID] = meta
}

func (s *Service) handleAntigravityCompactionItem(ts *agyActiveTurnState, compactionID, status, delta string) {
	if ts == nil {
		return
	}
	itemID := "acp-compaction:" + firstNonEmptyString(compactionID, ts.turnID)

	ts.mu.Lock()
	var preClose *SessionEvent
	if ev, ok := s.closeOpenAntigravityStreamItemLocked(ts); ok {
		preClose = &ev
	}
	idx := -1
	for i := range ts.items {
		if ts.items[i].ID == itemID {
			idx = i
			break
		}
	}
	isNew := idx < 0
	var ti TurnItem
	if isNew {
		ti = TurnItem{
			ID:     itemID,
			Kind:   "compaction",
			Status: "running",
		}
	} else {
		ti = cloneTurnItem(ts.items[idx])
	}
	if delta != "" {
		if ti.Text == "" {
			ti.Text = truncateUTF8Bytes(delta, maxHydrateItemTextBytes)
		} else {
			ti.Text = truncateUTF8Bytes(ti.Text+delta, maxHydrateItemTextBytes)
		}
	}
	switch status {
	case "completed":
		ti.Status = "completed"
	case "failed":
		ti.Status = "failed"
	default:
		if ti.Status == "" {
			ti.Status = "running"
		}
	}
	if isNew {
		ts.items = append(ts.items, ti)
	} else {
		ts.items[idx] = ti
	}
	ts.mu.Unlock()

	if preClose != nil {
		s.batcher.FlushItem(ts.sessionID, ts.turnID, preClose.ItemID)
		s.emitEvent(*preClose)
	}

	cp := cloneTurnItem(ti)
	settled := cp.Status == "completed" || cp.Status == "failed"
	if isNew {
		s.emitEvent(SessionEvent{
			Type:      "item_started",
			SessionID: ts.sessionID,
			ThreadID:  ts.threadID,
			TurnID:    ts.turnID,
			ItemID:    cp.ID,
			Status:    "compaction",
			Text:      cp.Text,
			Item:      &cp,
		})
	}
	if settled {
		cpDone := cloneTurnItem(ti)
		s.emitEvent(SessionEvent{
			Type:      "item_completed",
			SessionID: ts.sessionID,
			ThreadID:  ts.threadID,
			TurnID:    ts.turnID,
			ItemID:    cpDone.ID,
			Status:    "compaction",
			Text:      cpDone.Text,
			Item:      &cpDone,
		})
	}
}

type agyRawToolUpdate struct {
	SessionUpdate string          `json:"sessionUpdate"`
	ToolCallID    string          `json:"toolCallId"`
	Title         *string         `json:"title,omitempty"`
	Kind          *string         `json:"kind,omitempty"`
	Status        *string         `json:"status,omitempty"`
	RawInput      json.RawMessage `json:"rawInput,omitempty"`
	RawOutput     json.RawMessage `json:"rawOutput,omitempty"`
	Content       json.RawMessage `json:"content,omitempty"`
	Locations     []struct {
		Path string `json:"path"`
		Line *int   `json:"line,omitempty"`
	} `json:"locations,omitempty"`
	Meta map[string]any `json:"_meta,omitempty"`
}

func (s *Service) handleAntigravityToolUpdate(ts *agyActiveTurnState, raw json.RawMessage) {
	var u agyRawToolUpdate
	if json.Unmarshal(raw, &u) != nil || strings.TrimSpace(u.ToolCallID) == "" {
		return
	}
	// Ignore synthetic interaction_ permission questions; those render as Ask Cards via PendingRequestUserInput.
	if strings.HasPrefix(u.ToolCallID, "interaction_") {
		return
	}

	s.closeDecodeWindowAtToolStart(ts.sessionID, time.Now())

	ts.mu.Lock()
	var preClose *SessionEvent
	if ev, ok := s.closeOpenAntigravityStreamItemLocked(ts); ok {
		preClose = &ev
	}

	idx, exists := ts.toolIdxByID[u.ToolCallID]
	var prev TurnItem
	if exists && idx >= 0 && idx < len(ts.items) {
		prev = ts.items[idx]
	} else {
		s.markThoughtStarted(ts.sessionID, ts.turnID, u.ToolCallID)
		prev = TurnItem{
			ID:     u.ToolCallID,
			Kind:   "command",
			Status: "running",
		}
	}

	merged, diffText := mergeAntigravityToolItem(prev, u, ts.projectRoot)
	repairSubagentClientReadStatusLocked(ts, u, &merged)
	settled := merged.Status == "completed" || merged.Status == "failed" || merged.Status == "declined" || merged.Status == "interrupted"
	if settled && merged.DurationMs <= 0 {
		merged.DurationMs = s.takeThoughtDurationMs(ts.sessionID, ts.turnID, merged.ID)
	}
	if !exists {
		idx = len(ts.items)
		ts.toolIdxByID[u.ToolCallID] = idx
		ts.items = append(ts.items, merged)
	} else {
		ts.items[idx] = merged
	}
	if diffText != "" && settled && merged.Status == "completed" {
		ts.cumulativeDif = append(ts.cumulativeDif, diffText)
	}
	cumDiffAll := strings.Join(ts.cumulativeDif, "\n")
	ts.mu.Unlock()

	if preClose != nil {
		s.batcher.FlushItem(ts.sessionID, ts.turnID, preClose.ItemID)
		s.emitEvent(*preClose)
	}

	if merged.Kind == "file_change" && len(merged.Changes) > 0 {
		s.setLiveFileChanges(ts.sessionID, ts.turnID, merged.ID, merged.Changes)
	}

	cp := cloneTurnItem(merged)
	switch {
	case !exists:
		s.emitEvent(SessionEvent{
			Type:       "item_started",
			SessionID:  ts.sessionID,
			ThreadID:   ts.threadID,
			TurnID:     ts.turnID,
			ItemID:     cp.ID,
			Status:     cp.Kind,
			Text:       cp.Text,
			DurationMs: cp.DurationMs,
			Item:       &cp,
		})
		if settled {
			cpDone := cloneTurnItem(merged)
			s.emitEvent(SessionEvent{
				Type:       "item_completed",
				SessionID:  ts.sessionID,
				ThreadID:   ts.threadID,
				TurnID:     ts.turnID,
				ItemID:     cpDone.ID,
				Status:     cpDone.Kind,
				Text:       cpDone.Text,
				DurationMs: cpDone.DurationMs,
				Item:       &cpDone,
			})
		}
	case settled:
		if merged.Kind == "file_change" {
			s.deleteLiveFileChanges(ts.sessionID, ts.turnID, merged.ID)
		}
		s.emitEvent(SessionEvent{
			Type:       "item_completed",
			SessionID:  ts.sessionID,
			ThreadID:   ts.threadID,
			TurnID:     ts.turnID,
			ItemID:     cp.ID,
			Status:     cp.Kind,
			Text:       cp.Text,
			DurationMs: cp.DurationMs,
			Item:       &cp,
		})
	default:
		if merged.Kind == "file_change" {
			s.emitEvent(SessionEvent{
				Type:      "file_change_updated",
				SessionID: ts.sessionID,
				ThreadID:  ts.threadID,
				TurnID:    ts.turnID,
				ItemID:    cp.ID,
				Item:      &cp,
			})
		} else {
			s.emitEvent(SessionEvent{
				Type:      "item_started",
				SessionID: ts.sessionID,
				ThreadID:  ts.threadID,
				TurnID:    ts.turnID,
				ItemID:    cp.ID,
				Status:    cp.Kind,
				Text:      cp.Text,
				Item:      &cp,
			})
		}
	}

	if cumDiffAll != "" {
		if capped, changed := s.setSessionTurnDiff(ts.sessionID, cumDiffAll); changed {
			s.emitEvent(SessionEvent{
				Type:      "turn_diff_updated",
				SessionID: ts.sessionID,
				ThreadID:  ts.threadID,
				TurnID:    ts.turnID,
				Text:      capped,
			})
		}
	}
}

func mergeAntigravityToolItem(prev TurnItem, u agyRawToolUpdate, projectRoot string) (TurnItem, string) {
	out := cloneTurnItem(prev)
	title := ""
	if u.Title != nil {
		title = strings.TrimSpace(*u.Title)
	}
	rawKind := ""
	if u.Kind != nil {
		rawKind = strings.TrimSpace(*u.Kind)
	}
	if u.Status != nil {
		switch strings.TrimSpace(*u.Status) {
		case "completed":
			out.Status = "completed"
		case "failed":
			out.Status = "failed"
		default:
			out.Status = "running"
		}
	}

	var inFields struct {
		Command          string `json:"command"`
		CommandLine      string `json:"CommandLine"`
		CommandLineSnake string `json:"command_line"`
		CommandLineCamel string `json:"commandLine"`
		Cwd              string `json:"cwd"`
		CwdCap           string `json:"Cwd"`
		WorkingDirectory string `json:"WorkingDirectory"`
		WorkingDirSnake  string `json:"working_dir"`
		WorkingDirCamel  string `json:"workingDir"`
		Query            string `json:"query"`
		QueryCap         string `json:"Query"`
		Path             string `json:"path"`
		PathCap          string `json:"Path"`
		AbsPath          string `json:"absolute_path"`
		ServerName       string `json:"ServerName"`
		ToolName         string `json:"ToolName"`
		Subagents        []struct {
			Role   string `json:"Role"`
			Prompt string `json:"Prompt"`
			Model  string `json:"Model"`
		} `json:"Subagents"`
		Role   string `json:"Role"`
		Prompt string `json:"Prompt"`
	}
	if len(u.RawInput) > 0 {
		_ = json.Unmarshal(u.RawInput, &inFields)
	}

	var outFields struct {
		CombinedOutput      string `json:"combinedOutput"`
		CombinedOutputSnake string `json:"combined_output"`
		Output              string `json:"output"`
		ExitCode            *int32 `json:"exitCode"`
		ExitCodeSnake       *int32 `json:"exit_code"`
		ImagePath           string `json:"imagePath"`
	}
	if len(u.RawOutput) > 0 {
		_ = json.Unmarshal(u.RawOutput, &outFields)
	}

	cmdStr := firstNonEmptyString(inFields.CommandLine, inFields.CommandLineSnake, inFields.CommandLineCamel, inFields.Command)
	cwdStr := firstNonEmptyString(inFields.CwdCap, inFields.WorkingDirectory, inFields.WorkingDirSnake, inFields.WorkingDirCamel, inFields.Cwd)
	locPath := firstNonEmptyString(inFields.Path, inFields.PathCap, inFields.AbsPath)
	if locPath == "" && len(u.Locations) > 0 {
		locPath = strings.TrimSpace(u.Locations[0].Path)
	}

	diffs, unifiedPatch := extractAntigravityDiffContent(u.Content, locPath, projectRoot)
	contentText := extractAntigravityToolContentText(u.Content)
	rawOutText := firstNonEmptyString(outFields.CombinedOutput, outFields.CombinedOutputSnake, outFields.Output)
	if rawOutText == "" && len(u.RawOutput) > 0 {
		var plainStr string
		if json.Unmarshal(u.RawOutput, &plainStr) == nil {
			rawOutText = plainStr
		}
	}
	mergedOutput := firstNonEmptyString(rawOutText, contentText)

	isMCP := u.Meta != nil && u.Meta["is_mcp_tool_call"] == true
	isSubagentCall := !isMCP && (title == "Running invoke_subagent" || title == "Run invoke_subagent?" ||
		title == "Running start_subagent" || title == "Run start_subagent?" || len(inFields.Subagents) > 0)

	switch {
	case isSubagentCall:
		out.Kind = "collab"
		out.ToolName = "invoke_subagent"
		if len(inFields.Subagents) > 0 {
			subs := make([]SubagentStateMeta, 0, len(inFields.Subagents))
			for _, sb := range inFields.Subagents {
				subs = append(subs, SubagentStateMeta{
					Role:    strings.TrimSpace(sb.Role),
					Title:   strings.TrimSpace(sb.Role),
					Origin:  SubagentOriginProviderNative,
					Model:   strings.TrimSpace(sb.Model),
					Status:  SubagentStatusRunning,
					Message: strings.TrimSpace(sb.Prompt),
				})
			}
			out.Subagents = subs
		} else if inFields.Role != "" || inFields.Prompt != "" {
			out.Subagents = []SubagentStateMeta{{
				Role:    strings.TrimSpace(inFields.Role),
				Title:   strings.TrimSpace(inFields.Role),
				Origin:  SubagentOriginProviderNative,
				Status:  SubagentStatusRunning,
				Message: strings.TrimSpace(inFields.Prompt),
			}}
		}
		if mergedOutput != "" {
			out.Output = truncateHeadTailUTF8Bytes(mergedOutput, maxItemOutputBytes)
		}

	case outFields.ImagePath != "":
		out.Kind = "image_view"
		out.Query = strings.TrimSpace(outFields.ImagePath)

	case len(diffs) > 0 || rawKind == "edit" || rawKind == "delete" || rawKind == "move":
		out.Kind = "file_change"
		if len(diffs) > 0 {
			out.Changes = diffs
		} else if len(out.Changes) == 0 && locPath != "" {
			changeKind := "update"
			if rawKind == "delete" {
				changeKind = "delete"
			}
			out.Changes = []FileChangeMeta{{
				Path: relativizePathIfUnder(locPath, projectRoot),
				Kind: changeKind,
			}}
		}

	case rawKind == "fetch" || strings.Contains(strings.ToLower(title), "search_web"):
		out.Kind = "web_search"
		if q := firstNonEmptyString(inFields.Query, inFields.QueryCap, title); q != "" {
			out.Query = q
		}
		if mergedOutput != "" {
			out.Output = truncateHeadTailUTF8Bytes(mergedOutput, maxItemOutputBytes)
		}

	case isMCP || inFields.ServerName != "":
		out.Kind = "mcp_tool"
		out.ToolServer = firstNonEmptyString(inFields.ServerName, out.ToolServer, "mcp")
		out.ToolName = firstNonEmptyString(inFields.ToolName, title, out.ToolName)
		if len(u.RawInput) > 0 && out.Query == "" {
			out.Query = truncateUTF8Bytes(string(u.RawInput), 4096)
		}
		if mergedOutput != "" {
			out.Text = truncateHeadTailUTF8Bytes(mergedOutput, maxItemOutputBytes)
		}

	case rawKind == "read":
		out.Kind = "command"
		rel := relativizePathIfUnder(locPath, projectRoot)
		if rel != "" {
			out.Command = firstNonEmptyString(out.Command, "read "+rel)
			out.Actions = []CommandActionMeta{{
				Kind: "read",
				Path: locPath,
				Name: filepath.Base(locPath),
			}}
		} else if title != "" && out.Command == "" {
			out.Command = title
		}
		if mergedOutput != "" {
			out.Output = truncateHeadTailUTF8Bytes(mergedOutput, maxItemOutputBytes)
		}

	case rawKind == "search":
		out.Kind = "command"
		q := firstNonEmptyString(inFields.Query, inFields.QueryCap, locPath, title)
		out.Command = firstNonEmptyString(out.Command, firstNonEmptyString(cmdStr, title, "search "+q))
		out.Actions = []CommandActionMeta{{
			Kind:  "search",
			Query: q,
			Path:  locPath,
		}}
		if mergedOutput != "" {
			out.Output = truncateHeadTailUTF8Bytes(mergedOutput, maxItemOutputBytes)
		}

	default:
		out.Kind = "command"
		if cmdStr != "" {
			out.Command = UnwrapShellCommand(cmdStr)
		} else if out.Command == "" && title != "" {
			out.Command = title
		}
		if cwdStr != "" {
			out.Cwd = cwdStr
		}
		if outFields.ExitCode != nil {
			v := *outFields.ExitCode
			out.ExitCode = &v
		} else if outFields.ExitCodeSnake != nil {
			v := *outFields.ExitCodeSnake
			out.ExitCode = &v
		}
		if mergedOutput != "" {
			out.Output = truncateHeadTailUTF8Bytes(mergedOutput, maxItemOutputBytes)
		}
	}
	return out, unifiedPatch
}

func extractAntigravityDiffContent(raw json.RawMessage, fallbackPath, projectRoot string) ([]FileChangeMeta, string) {
	if len(raw) == 0 {
		return nil, ""
	}
	var entries []struct {
		Type    string  `json:"type"`
		Path    string  `json:"path"`
		OldText *string `json:"oldText"`
		NewText string  `json:"newText"`
		Patch   *struct {
			Text string `json:"text"`
		} `json:"patch"`
	}
	if json.Unmarshal(raw, &entries) != nil {
		return nil, ""
	}
	var changes []FileChangeMeta
	var allPatches []string
	for _, e := range entries {
		if e.Type != "diff" {
			continue
		}
		pth := firstNonEmptyString(e.Path, fallbackPath)
		if pth == "" {
			continue
		}
		relPath := relativizePathIfUnder(pth, projectRoot)
		kind := "update"
		oldStr := ""
		if e.OldText == nil {
			kind = "add"
		} else {
			oldStr = *e.OldText
			if e.NewText == "" && oldStr != "" {
				kind = "delete"
			}
		}
		var diffBody string
		var add, del int
		switch {
		case e.Patch != nil && strings.TrimSpace(e.Patch.Text) != "":
			diffBody, add, del = normalizeFileChangeDiff(kind, e.Patch.Text, false)
		case kind == "add":
			diffBody, add, del = normalizeFileChangeDiff("add", e.NewText, true)
		case kind == "delete":
			diffBody, add, del = normalizeFileChangeDiff("delete", oldStr, true)
		default:
			synth := buildSimpleUnifiedHunk(oldStr, e.NewText)
			diffBody, add, del = normalizeFileChangeDiff("update", synth, false)
		}
		changes = append(changes, FileChangeMeta{
			Path:      relPath,
			Kind:      kind,
			Additions: add,
			Deletions: del,
			Diff:      diffBody,
		})
		if diffBody != "" {
			allPatches = append(allPatches, fmt.Sprintf("--- a/%s\n+++ b/%s\n%s", relPath, relPath, diffBody))
		}
	}
	return changes, strings.Join(allPatches, "\n")
}

func buildSimpleUnifiedHunk(oldText, newText string) string {
	oldClean := strings.ReplaceAll(oldText, "\r\n", "\n")
	newClean := strings.ReplaceAll(newText, "\r\n", "\n")
	if oldClean == newClean {
		return ""
	}
	oldLines := strings.Split(strings.TrimSuffix(oldClean, "\n"), "\n")
	newLines := strings.Split(strings.TrimSuffix(newClean, "\n"), "\n")
	if oldClean == "" {
		oldLines = nil
	}
	if newClean == "" {
		newLines = nil
	}

	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < (len(oldLines)-prefix) && suffix < (len(newLines)-prefix) &&
		oldLines[len(oldLines)-1-suffix] == newLines[len(newLines)-1-suffix] {
		suffix++
	}

	ctxStart := max(0, prefix-3)
	oldEnd := len(oldLines) - suffix
	newEnd := len(newLines) - suffix
	oldCtxEnd := min(len(oldLines), oldEnd+3)
	newCtxEnd := min(len(newLines), newEnd+3)

	var b strings.Builder
	fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@", ctxStart+1, oldCtxEnd-ctxStart, ctxStart+1, newCtxEnd-ctxStart)
	for i := ctxStart; i < prefix; i++ {
		b.WriteString("\n ")
		b.WriteString(oldLines[i])
	}
	for i := prefix; i < oldEnd; i++ {
		b.WriteString("\n-")
		b.WriteString(oldLines[i])
	}
	for i := prefix; i < newEnd; i++ {
		b.WriteString("\n+")
		b.WriteString(newLines[i])
	}
	for i := oldEnd; i < oldCtxEnd; i++ {
		b.WriteString("\n ")
		b.WriteString(oldLines[i])
	}
	return b.String()
}

func extractAntigravityToolContentText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var entries []struct {
		Type    string `json:"type"`
		Content *struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(raw, &entries) != nil {
		return ""
	}
	var parts []string
	for _, e := range entries {
		if e.Type == "content" && e.Content != nil && e.Content.Type == "text" && strings.TrimSpace(e.Content.Text) != "" {
			parts = append(parts, e.Content.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func relativizePathIfUnder(path, root string) string {
	cleanPath := strings.TrimSpace(path)
	if cleanPath == "" || root == "" {
		return cleanPath
	}
	if rel, err := filepath.Rel(root, cleanPath); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	return cleanPath
}

func isPathWithinWorkspaceSafe(path, root string) bool {
	if strings.TrimSpace(path) == "" || strings.TrimSpace(root) == "" {
		return false
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return false
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(absRoot, absPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	slashed := "/" + filepath.ToSlash(rel) + "/"
	if strings.Contains(slashed, "/.git/") || strings.HasSuffix(slashed, "/.env/") {
		return false
	}
	return true
}

func pickAntigravityPermissionOption(options []agyPermissionOption, wantKind string) string {
	for _, o := range options {
		if o.Kind == wantKind && strings.TrimSpace(o.OptionID) != "" {
			return o.OptionID
		}
	}
	return ""
}

func (s *Service) handleAntigravityPermissionRequest(ctx context.Context, req agyPermissionRequest) (any, error) {
	cancelResp := map[string]any{
		"outcome": map[string]any{"outcome": "cancelled"},
	}

	sess, proj, ok := s.store.FindSessionByThreadID(req.SessionID)
	if !ok {
		return cancelResp, nil
	}

	s.agyRuntimeMu.Lock()
	ts := s.agyActiveTurns[req.SessionID]
	mem := s.agySessionApprovals[sess.ID]
	s.agyRuntimeMu.Unlock()

	turnID := s.activeTurn(sess.ID)
	if turnID == "" && ts != nil {
		turnID = ts.turnID
	}

	// 1. Questions disguised as interaction_* permission calls -> render as Ask Card!
	if strings.HasPrefix(req.ToolCall.ToolCallID, "interaction_") && len(req.Options) > 0 {
		opts := make([]PendingQuestionOption, 0, len(req.Options))
		labelToOptionID := make(map[string]string, len(req.Options))
		for _, o := range req.Options {
			if strings.TrimSpace(o.OptionID) == "" {
				continue
			}
			lbl := firstNonEmptyString(o.Name, o.OptionID)
			opts = append(opts, PendingQuestionOption{
				Label: lbl,
			})
			labelToOptionID[lbl] = o.OptionID
		}
		if len(opts) > 0 {
			qText := firstNonEmptyString(req.ToolCall.Title, "Choose an option.")
			pReq := PendingRequest{
				Kind:      PendingRequestUserInput,
				SessionID: sess.ID,
				ThreadID:  req.SessionID,
				TurnID:    turnID,
				ItemID:    req.ToolCall.ToolCallID,
				Questions: []PendingQuestion{{
					ID:       req.ToolCall.ToolCallID,
					Header:   "Question",
					Question: qText,
					Options:  opts,
				}},
			}
			return s.waitPendingRequest(ctx, pReq, cancelResp, func(decision RequestDecision) (any, string, error) {
				switch strings.TrimSpace(decision.Action) {
				case "decline", "cancel":
					return cancelResp, "cancelled", nil
				case "", "accept", "answer", "answered":
					ansList := decision.Answers[req.ToolCall.ToolCallID]
					if len(ansList) == 0 {
						for _, v := range decision.Answers {
							if len(v) > 0 {
								ansList = v
								break
							}
						}
					}
					if len(ansList) == 0 {
						return nil, "", errors.New("please choose an option")
					}
					picked := strings.TrimSpace(ansList[0])
					for _, o := range req.Options {
						if o.OptionID == picked {
							return map[string]any{
								"outcome": map[string]any{"outcome": "selected", "optionId": o.OptionID},
							}, "answered", nil
						}
					}
					if id, found := labelToOptionID[picked]; found {
						return map[string]any{
							"outcome": map[string]any{"outcome": "selected", "optionId": id},
						}, "answered", nil
					}
					return nil, "", errors.New("selected option does not match available choices")
				default:
					return nil, "", fmt.Errorf("unsupported userInput action %q", decision.Action)
				}
			})
		}
	}

	// 2. Dynamic SandboxMode policy evaluation.
	allowOnceID := firstNonEmptyString(
		pickAntigravityPermissionOption(req.Options, "allow_once"),
		pickAntigravityPermissionOption(req.Options, "allow_always"),
	)
	allowAlwaysID := firstNonEmptyString(
		pickAntigravityPermissionOption(req.Options, "allow_always"),
		allowOnceID,
	)
	rejectID := pickAntigravityPermissionOption(req.Options, "reject_once")

	runtimeMode := NormalizeRuntimeMode(sess.RuntimeMode)
	kind := strings.TrimSpace(req.ToolCall.Kind)

	if runtimeMode == RuntimeModeFullAccess && allowOnceID != "" {
		return map[string]any{
			"outcome": map[string]any{"outcome": "selected", "optionId": allowOnceID},
		}, nil
	}
	if (kind == "read" || kind == "search") && allowOnceID != "" {
		allSafe := len(req.ToolCall.Locations) > 0
		for _, loc := range req.ToolCall.Locations {
			if !isPathWithinWorkspaceSafe(loc.Path, proj.RootPath) {
				allSafe = false
				break
			}
		}
		if allSafe {
			return map[string]any{
				"outcome": map[string]any{"outcome": "selected", "optionId": allowOnceID},
			}, nil
		}
	}

	diffs, _ := extractAntigravityDiffContent(req.ToolCall.Content, firstLocationPath(req.ToolCall.Locations), proj.RootPath)
	isEdit := kind == "edit" || kind == "delete" || kind == "move" || len(diffs) > 0

	if isEdit && allowOnceID != "" {
		if mem.allowEdits {
			return map[string]any{
				"outcome": map[string]any{"outcome": "selected", "optionId": allowOnceID},
			}, nil
		}
		if runtimeMode == RuntimeModeWorkspaceWrite && len(req.ToolCall.Locations) > 0 {
			allInside := true
			for _, loc := range req.ToolCall.Locations {
				if !isPathWithinWorkspaceSafe(loc.Path, proj.RootPath) {
					allInside = false
					break
				}
			}
			if allInside {
				return map[string]any{
					"outcome": map[string]any{"outcome": "selected", "optionId": allowOnceID},
				}, nil
			}
		}
	}

	if !isEdit && mem.allowCommands && allowOnceID != "" {
		return map[string]any{
			"outcome": map[string]any{"outcome": "selected", "optionId": allowOnceID},
		}, nil
	}

	// Build PendingRequest for user approval.
	var pReq PendingRequest
	if isEdit {
		changes := diffs
		if len(changes) == 0 {
			for _, loc := range req.ToolCall.Locations {
				changes = append(changes, FileChangeSummary{
					Path: relativizePathIfUnder(loc.Path, proj.RootPath),
					Kind: "update",
				})
			}
		}
		pReq = PendingRequest{
			Kind:              PendingRequestFileChange,
			SessionID:         sess.ID,
			ThreadID:          req.SessionID,
			TurnID:            turnID,
			ItemID:            req.ToolCall.ToolCallID,
			Reason:            req.ToolCall.Title,
			Changes:           changes,
			AllowSessionScope: allowAlwaysID != "",
		}
	} else {
		var inCmd struct {
			Command          string `json:"command"`
			CommandLine      string `json:"CommandLine"`
			CommandLineSnake string `json:"command_line"`
			CommandLineCamel string `json:"commandLine"`
			Cwd              string `json:"cwd"`
			CwdCap           string `json:"Cwd"`
			WorkingDirectory string `json:"WorkingDirectory"`
		}
		if len(req.ToolCall.RawInput) > 0 {
			_ = json.Unmarshal(req.ToolCall.RawInput, &inCmd)
		}
		cmd := firstNonEmptyString(inCmd.CommandLine, inCmd.CommandLineSnake, inCmd.CommandLineCamel, inCmd.Command, req.ToolCall.Title)
		cwd := firstNonEmptyString(inCmd.CwdCap, inCmd.WorkingDirectory, inCmd.Cwd, proj.RootPath)
		pReq = PendingRequest{
			Kind:              PendingRequestCommandExecution,
			SessionID:         sess.ID,
			ThreadID:          req.SessionID,
			TurnID:            turnID,
			ItemID:            req.ToolCall.ToolCallID,
			Reason:            req.ToolCall.Title,
			Command:           UnwrapShellCommand(cmd),
			Cwd:               cwd,
			AllowSessionScope: allowAlwaysID != "",
		}
	}

	return s.waitPendingRequest(ctx, pReq, cancelResp, func(decision RequestDecision) (any, string, error) {
		action := strings.TrimSpace(decision.Action)
		grantSession := action == "acceptForSession" || (action == "accept" && strings.EqualFold(strings.TrimSpace(decision.GrantScope), "session"))
		switch action {
		case "accept", "acceptForSession":
			chosen := allowOnceID
			outcome := "accepted"
			if grantSession && allowAlwaysID != "" {
				chosen = allowAlwaysID
				outcome = "acceptedForSession"
				s.agyRuntimeMu.Lock()
				if s.agySessionApprovals == nil {
					s.agySessionApprovals = make(map[string]agySessionApprovalMemory)
				}
				cur := s.agySessionApprovals[sess.ID]
				if isEdit {
					cur.allowEdits = true
				} else {
					cur.allowCommands = true
				}
				s.agySessionApprovals[sess.ID] = cur
				s.agyRuntimeMu.Unlock()
			}
			if chosen == "" {
				return nil, "", errors.New("no allow option offered by Antigravity")
			}
			return map[string]any{
				"outcome": map[string]any{"outcome": "selected", "optionId": chosen},
			}, outcome, nil
		case "decline":
			if rejectID != "" {
				return map[string]any{
					"outcome": map[string]any{"outcome": "selected", "optionId": rejectID},
				}, "declined", nil
			}
			return cancelResp, "declined", nil
		case "cancel":
			return cancelResp, "cancelled", nil
		default:
			return nil, "", fmt.Errorf("unsupported approval action %q", action)
		}
	})
}

func firstLocationPath(locs []struct {
	Path string `json:"path"`
	Line *int   `json:"line,omitempty"`
}) string {
	if len(locs) > 0 {
		return locs[0].Path
	}
	return ""
}

type agyParsedFormField struct {
	id          string
	kind        string // "text", "number", "integer", "boolean", "choice", "multiChoice"
	title       string
	description string
	required    bool
	options     []PendingQuestionOption
	optionVals  map[string]string // label -> raw value
	validValues map[string]bool
	companionID string
}

func parseAntigravityElicitationQuestions(rawSchema json.RawMessage, fallbackMessage string) ([]PendingQuestion, func(map[string][]string) (map[string]any, error), bool) {
	if len(rawSchema) == 0 {
		return nil, nil, false
	}
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	}
	if json.Unmarshal(rawSchema, &schema) != nil || len(schema.Properties) == 0 {
		return nil, nil, false
	}
	reqSet := make(map[string]bool, len(schema.Required))
	for _, r := range schema.Required {
		reqSet[r] = true
	}

	keys := make([]string, 0, len(schema.Properties))
	for k := range schema.Properties {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	byID := make(map[string]*agyParsedFormField, len(keys))
	ordered := make([]*agyParsedFormField, 0, len(keys))

	for _, id := range keys {
		var prop struct {
			Type        string          `json:"type"`
			Title       string          `json:"title"`
			Description string          `json:"description"`
			Enum        []string        `json:"enum"`
			OneOf       json.RawMessage `json:"oneOf"`
			Items       *struct {
				Type  string          `json:"type"`
				Enum  []string        `json:"enum"`
				AnyOf json.RawMessage `json:"anyOf"`
			} `json:"items"`
		}
		if json.Unmarshal(schema.Properties[id], &prop) != nil {
			return nil, nil, false
		}
		pf := &agyParsedFormField{
			id:          id,
			title:       strings.TrimSpace(prop.Title),
			description: strings.TrimSpace(prop.Description),
			required:    reqSet[id],
			optionVals:  make(map[string]string),
			validValues: make(map[string]bool),
		}
		switch prop.Type {
		case "string":
			opts, vals := parseSchemaChoiceOptions(prop.Enum, prop.OneOf)
			if len(opts) > 0 {
				pf.kind = "choice"
				pf.options = opts
				for i, o := range opts {
					pf.optionVals[o.Label] = vals[i]
					pf.validValues[vals[i]] = true
				}
			} else {
				pf.kind = "text"
			}
		case "array":
			if prop.Items == nil {
				return nil, nil, false
			}
			opts, vals := parseSchemaChoiceOptions(prop.Items.Enum, prop.Items.AnyOf)
			if len(opts) == 0 {
				return nil, nil, false
			}
			pf.kind = "multiChoice"
			pf.options = opts
			for i, o := range opts {
				pf.optionVals[o.Label] = vals[i]
				pf.validValues[vals[i]] = true
			}
		case "boolean":
			pf.kind = "boolean"
			pf.options = []PendingQuestionOption{
				{Label: "Yes", Description: "true"},
				{Label: "No", Description: "false"},
			}
			pf.optionVals["Yes"] = "true"
			pf.optionVals["No"] = "false"
			pf.validValues["true"] = true
			pf.validValues["false"] = true
		case "number", "integer":
			pf.kind = prop.Type
		default:
			return nil, nil, false
		}
		byID[id] = pf
		ordered = append(ordered, pf)
	}

	// Fold Antigravity's companion `write_in_<N>` (for `select_<N>`) or `<id>__other` into IsOther on the choice question!
	folded := make(map[string]bool)
	for _, pf := range ordered {
		if pf.kind != "choice" && pf.kind != "multiChoice" {
			continue
		}
		var candIDs []string
		if strings.HasPrefix(pf.id, "select_") {
			candIDs = append(candIDs, "write_in_"+strings.TrimPrefix(pf.id, "select_"))
		}
		candIDs = append(candIDs, pf.id+"__other")
		for _, cid := range candIDs {
			if comp, exists := byID[cid]; exists && comp.kind == "text" && !comp.required {
				pf.companionID = cid
				folded[cid] = true
				break
			}
		}
	}

	var questions []PendingQuestion
	var activeFields []*agyParsedFormField
	for _, pf := range ordered {
		if folded[pf.id] {
			continue
		}
		activeFields = append(activeFields, pf)
		header := pf.title
		if header == "" {
			header = fmt.Sprintf("Question %d", len(questions)+1)
		}
		qText := firstNonEmptyString(pf.description, fallbackMessage, header)
		questions = append(questions, PendingQuestion{
			ID:            pf.id,
			Header:        header,
			Question:      qText,
			IsOther:       pf.companionID != "" || pf.kind == "text" || pf.kind == "number" || pf.kind == "integer",
			IsMultiSelect: pf.kind == "multiChoice",
			Options:       pf.options,
		})
	}
	if len(questions) == 0 {
		return nil, nil, false
	}

	buildContent := func(answers map[string][]string) (map[string]any, error) {
		content := make(map[string]any)
		for _, pf := range activeFields {
			rawAns := answers[pf.id]
			switch pf.kind {
			case "text":
				val := ""
				if len(rawAns) > 0 {
					val = rawAns[0]
				}
				if pf.required && strings.TrimSpace(val) == "" {
					return nil, fmt.Errorf("answer required for %s", firstNonEmptyString(pf.title, pf.id))
				}
				if val != "" || pf.required {
					content[pf.id] = val
				}
			case "number", "integer":
				if len(rawAns) == 0 || strings.TrimSpace(rawAns[0]) == "" {
					if pf.required {
						return nil, fmt.Errorf("numeric answer required for %s", firstNonEmptyString(pf.title, pf.id))
					}
					continue
				}
				numStr := strings.TrimSpace(rawAns[0])
				if pf.kind == "integer" {
					iv, err := strconv.ParseInt(numStr, 10, 64)
					if err != nil {
						return nil, fmt.Errorf("integer required for %s", firstNonEmptyString(pf.title, pf.id))
					}
					content[pf.id] = iv
				} else {
					fv, err := strconv.ParseFloat(numStr, 64)
					if err != nil {
						return nil, fmt.Errorf("number required for %s", firstNonEmptyString(pf.title, pf.id))
					}
					content[pf.id] = fv
				}
			case "boolean":
				if len(rawAns) == 0 {
					if pf.required {
						return nil, fmt.Errorf("selection required for %s", firstNonEmptyString(pf.title, pf.id))
					}
					continue
				}
				mapped := pf.optionVals[rawAns[0]]
				if mapped == "" {
					mapped = strings.ToLower(strings.TrimSpace(rawAns[0]))
				}
				content[pf.id] = (mapped == "true")
			case "choice":
				if len(rawAns) == 0 || strings.TrimSpace(rawAns[0]) == "" {
					if pf.required {
						return nil, fmt.Errorf("selection required for %s", firstNonEmptyString(pf.title, pf.id))
					}
					continue
				}
				ans := rawAns[0]
				if v, ok := pf.optionVals[ans]; ok {
					content[pf.id] = v
				} else if pf.validValues[ans] {
					content[pf.id] = ans
				} else if pf.companionID != "" {
					content[pf.companionID] = ans
				} else {
					return nil, fmt.Errorf("invalid choice for %s", firstNonEmptyString(pf.title, pf.id))
				}
			case "multiChoice":
				var selected []string
				var custom []string
				for _, a := range rawAns {
					if v, ok := pf.optionVals[a]; ok {
						if !slices.Contains(selected, v) {
							selected = append(selected, v)
						}
					} else if pf.validValues[a] {
						if !slices.Contains(selected, a) {
							selected = append(selected, a)
						}
					} else if pf.companionID != "" && strings.TrimSpace(a) != "" {
						custom = append(custom, a)
					}
				}
				if len(selected) > 0 || (pf.required && len(custom) == 0) {
					content[pf.id] = selected
				}
				if len(custom) > 0 && pf.companionID != "" {
					content[pf.companionID] = strings.Join(custom, ", ")
				}
			}
		}
		return content, nil
	}

	return questions, buildContent, true
}

func parseSchemaChoiceOptions(enumVals []string, titledRaw json.RawMessage) ([]PendingQuestionOption, []string) {
	if len(titledRaw) > 0 {
		var entries []struct {
			Const       string `json:"const"`
			Title       string `json:"title"`
			Description string `json:"description"`
		}
		if json.Unmarshal(titledRaw, &entries) == nil && len(entries) > 0 {
			var opts []PendingQuestionOption
			var vals []string
			for _, e := range entries {
				if e.Const == "" {
					continue
				}
				lbl := firstNonEmptyString(e.Title, e.Const)
				opts = append(opts, PendingQuestionOption{
					Label:       lbl,
					Description: strings.TrimSpace(e.Description),
				})
				vals = append(vals, e.Const)
			}
			if len(opts) > 0 {
				return opts, vals
			}
		}
	}
	if len(enumVals) > 0 {
		opts := make([]PendingQuestionOption, 0, len(enumVals))
		vals := make([]string, 0, len(enumVals))
		for _, v := range enumVals {
			if strings.TrimSpace(v) == "" {
				continue
			}
			opts = append(opts, PendingQuestionOption{Label: v})
			vals = append(vals, v)
		}
		return opts, vals
	}
	return nil, nil
}

func (s *Service) handleAntigravityElicitationRequest(ctx context.Context, req agyElicitationRequest) (any, error) {
	cancelResp := map[string]any{"action": "cancel"}
	declineResp := map[string]any{"action": "decline"}

	sessID := ""
	threadID := strings.TrimSpace(req.SessionID)
	turnID := ""

	if threadID != "" {
		if sess, _, ok := s.store.FindSessionByThreadID(threadID); ok {
			sessID = sess.ID
			turnID = s.activeTurn(sess.ID)
		}
	}
	if sessID == "" {
		// Fall back to the single active Antigravity turn if sessionId was omitted on elicitation/create.
		s.agyRuntimeMu.Lock()
		for tid, ts := range s.agyActiveTurns {
			sessID = ts.sessionID
			threadID = tid
			turnID = ts.turnID
			break
		}
		s.agyRuntimeMu.Unlock()
	}
	if sessID == "" {
		return declineResp, nil
	}

	if strings.EqualFold(strings.TrimSpace(req.Mode), "url") || strings.TrimSpace(req.URL) != "" {
		pReq := PendingRequest{
			Kind:            PendingRequestMcpElicitation,
			SessionID:       sessID,
			ThreadID:        threadID,
			TurnID:          turnID,
			Reason:          req.Message,
			ServerName:      "Antigravity",
			ElicitationMode: "url",
			ElicitationURL:  strings.TrimSpace(req.URL),
		}
		return s.waitPendingRequest(ctx, pReq, cancelResp, func(decision RequestDecision) (any, string, error) {
			switch strings.TrimSpace(decision.Action) {
			case "accept":
				return map[string]any{"action": "accept"}, "accepted", nil
			case "decline":
				return declineResp, "declined", nil
			case "cancel":
				return cancelResp, "cancelled", nil
			default:
				return nil, "", fmt.Errorf("unsupported elicitation action %q", decision.Action)
			}
		})
	}

	questions, buildContent, ok := parseAntigravityElicitationQuestions(req.RequestedSchema, req.Message)
	if !ok {
		return declineResp, nil
	}
	itemID := firstNonEmptyString(req.ElicitationID, newID("ask"))
	pReq := PendingRequest{
		Kind:      PendingRequestUserInput,
		SessionID: sessID,
		ThreadID:  threadID,
		TurnID:    turnID,
		ItemID:    itemID,
		Reason:    req.Message,
		Questions: questions,
	}
	return s.waitPendingRequest(ctx, pReq, cancelResp, func(decision RequestDecision) (any, string, error) {
		switch strings.TrimSpace(decision.Action) {
		case "", "accept", "answer", "answered":
			content, err := buildContent(decision.Answers)
			if err != nil {
				return nil, "", err
			}
			return map[string]any{
				"action":  "accept",
				"content": content,
			}, "answered", nil
		case "decline":
			return declineResp, "declined", nil
		case "cancel":
			return cancelResp, "cancelled", nil
		default:
			return nil, "", fmt.Errorf("unsupported userInput action %q", decision.Action)
		}
	})
}

func (s *Service) interruptAntigravityTurn(ctx context.Context, sess Session) error {
	s.cancelPendingRequestsForSession(sess.ID, "cancelled")
	_, queued := s.activeOrRequestInterrupt(sess.ID)
	threadID := sess.ActiveNativeThreadID()
	if queued || threadID == "" {
		return nil
	}

	s.agyRuntimeMu.Lock()
	ts := s.agyActiveTurns[threadID]
	curClient := s.agyClient
	s.agyRuntimeMu.Unlock()

	if ts != nil && ts.cancelPrompt != nil {
		ts.cancelPrompt()
		select {
		case <-ts.doneCh:
		case <-time.After(1500 * time.Millisecond):
		case <-ctx.Done():
		}
		return nil
	}
	if curClient != nil {
		return curClient.SessionCancel(threadID)
	}
	return nil
}

func (s *Service) steerAntigravityTurn(ctx context.Context, sess Session, opts StartTurnOptions) (Session, string, bool, error) {
	threadID := sess.ActiveNativeThreadID()
	s.agyRuntimeMu.Lock()
	ts := s.agyActiveTurns[threadID]
	s.agyRuntimeMu.Unlock()

	if ts != nil {
		if ts.cancelPrompt != nil {
			ts.cancelPrompt()
		}
		select {
		case <-ts.doneCh:
		case <-time.After(2 * time.Second):
		case <-ctx.Done():
			return Session{}, "", false, ctx.Err()
		}
	}
	startedSess, startedTurn, err := s.StartTurnWithOptions(ctx, opts.SessionID, opts.Prompt, opts.toTurnOptions())
	return startedSess, startedTurn, false, err
}

func (s *Service) hydrateAntigravitySession(ctx context.Context, sess Session) (HydrateResult, error) {
	_ = ctx
	s.FlushSession(sess.ID)
	sess.PendingCount = s.pendingCountForSession(sess.ID)

	res := HydrateResult{
		Session:         sess,
		ActiveTurnID:    s.activeTurn(sess.ID),
		PendingRequests: s.PendingRequests(sess.ID),
		AnsweredInputs:  s.answeredInputsForSession(sess.ID),
		QueuedTurns:     s.QueuedTurns(sess.ID),
		TokenUsage:      s.tokenUsageForSession(sess.ID),
		LastSeq:         s.SessionLastSeq(sess.ID),
	}

	hist := s.loadAntigravitySessionData(sess.ID)
	threadID := sess.ActiveNativeThreadID()
	if len(hist.Turns) == 0 && threadID != "" {
		if importedTurns := s.hydrateExternalAntigravityTranscript(threadID, hist.ExternalAppDataDir); len(importedTurns) > 0 {
			hist.Turns = importedTurns
			hist.ThreadID = threadID
			s.saveAntigravitySessionData(sess.ID, hist)
		}
	}

	turns := make([]HydrateTurn, len(hist.Turns))
	for i, t := range hist.Turns {
		turns[i] = cloneTurnForBudget(t)
	}
	turns, res.ActiveTurnID = s.overlayLiveStreamOnHydrate(sess.ID, res.ActiveTurnID, turns)
	if current, _, ok := s.store.FindSessionAny(sess.ID); ok {
		res.Session = current
	}
	stripConversationContextFromTurns(turns, res.Session)

	res.Turns = turns
	hasEarlier := false
	res.HasEarlierTurns = &hasEarlier
	if res.TokenUsage == nil && hist.TokenUsage != nil {
		res.TokenUsage = cloneTokenUsage(hist.TokenUsage)
	}
	res.TurnDiff = firstNonEmptyString(s.sessionTurnDiff(sess.ID), hist.TurnDiff)
	res.Session.PendingCount = s.pendingCountForSession(sess.ID)
	res.PendingRequests = s.PendingRequests(sess.ID)
	res.AnsweredInputs = s.answeredInputsForSession(sess.ID)
	res.QueuedTurns = s.QueuedTurns(sess.ID)
	res.Warnings = s.sessionWarnings(sess.ID)
	res.LastSeq = s.SessionLastSeq(sess.ID)

	trimHydrateResultToBudget(&res, hydrateBudgetBytes)
	return res, nil
}

func (s *Service) hydrateExternalAntigravityTranscript(threadID, externalAppDir string) []HydrateTurn {
	if strings.TrimSpace(threadID) == "" || strings.ContainsAny(threadID, `/\..`) {
		return nil
	}
	var dirs []string
	if strings.TrimSpace(externalAppDir) != "" {
		dirs = append(dirs, externalAppDir)
	}
	if acpDir := s.antigravityACPDataDir(); acpDir != "" {
		dirs = append(dirs, acpDir)
	}
	homeDir := s.kongCLIHomeDir
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}
	if homeDir != "" && !s.purePATHOnly {
		for _, name := range []string{"antigravity-cli", "antigravity", "antigravity-ide"} {
			dirs = append(dirs, filepath.Join(homeDir, ".gemini", name))
		}
	}

	for _, dir := range dirs {
		for _, fileName := range []string{"transcript_full.jsonl", "transcript.jsonl"} {
			p := filepath.Join(dir, "brain", threadID, ".system_generated", "logs", fileName)
			if turns := parseAntigravityTranscriptJSONL(p, threadID); len(turns) > 0 {
				return turns
			}
		}
	}
	return nil
}

func parseAntigravityTranscriptJSONL(path, threadID string) []HydrateTurn {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)

	var turns []HydrateTurn
	var cur *HydrateTurn
	stepSeq := 0

	flushTurn := func() {
		if cur != nil && len(cur.Items) > 0 {
			turns = append(turns, *cur)
		}
		cur = nil
	}

	for scanner.Scan() {
		var row struct {
			StepIndex int    `json:"step_index"`
			Type      string `json:"type"`
			CreatedAt string `json:"created_at"`
			Content   string `json:"content"`
			Thinking  string `json:"thinking"`
			ToolCalls []struct {
				ID        string          `json:"id"`
				Name      string          `json:"name"`
				Args      json.RawMessage `json:"args"`
				Arguments json.RawMessage `json:"arguments"`
			} `json:"tool_calls"`
		}
		if json.Unmarshal(scanner.Bytes(), &row) != nil {
			continue
		}
		stepSeq++
		switch row.Type {
		case "USER_INPUT":
			if strings.TrimSpace(row.Content) == "" {
				continue
			}
			flushTurn()
			tsMs := int64(0)
			if t, tErr := time.Parse(time.RFC3339Nano, strings.TrimSpace(row.CreatedAt)); tErr == nil {
				tsMs = t.UnixMilli()
			}
			turnID := fmt.Sprintf("%s-turn-%d", threadID, len(turns)+1)
			cur = &HydrateTurn{
				TurnID:      turnID,
				Status:      "completed",
				StartedAtMs: tsMs,
				Items: []TurnItem{{
					ID:     fmt.Sprintf("%s-u-%d", turnID, stepSeq),
					Kind:   "user",
					Text:   truncateUTF8Bytes(row.Content, maxHydrateItemTextBytes),
					Status: "completed",
				}},
			}
		case "PLANNER_RESPONSE":
			if cur == nil {
				turnID := fmt.Sprintf("%s-turn-%d", threadID, len(turns)+1)
				cur = &HydrateTurn{TurnID: turnID, Status: "completed"}
			}
			if strings.TrimSpace(row.Thinking) != "" {
				cur.Items = append(cur.Items, TurnItem{
					ID:          fmt.Sprintf("%s-th-%d", cur.TurnID, stepSeq),
					Kind:        "thought",
					ThoughtText: truncateUTF8Bytes(row.Thinking, maxHydrateItemTextBytes),
					Status:      "completed",
				})
			}
			for tcIdx, tc := range row.ToolCalls {
				tcID := firstNonEmptyString(tc.ID, fmt.Sprintf("%s-tc-%d-%d", cur.TurnID, stepSeq, tcIdx))
				rawArgs := tc.Args
				if len(rawArgs) == 0 {
					rawArgs = tc.Arguments
				}
				cur.Items = append(cur.Items, buildTranscriptToolTurnItem(tcID, tc.Name, rawArgs))
			}
			if strings.TrimSpace(row.Content) != "" {
				cur.Items = append(cur.Items, TurnItem{
					ID:     fmt.Sprintf("%s-a-%d", cur.TurnID, stepSeq),
					Kind:   "assistant",
					Text:   truncateUTF8Bytes(row.Content, maxHydrateItemTextBytes),
					Status: "completed",
				})
			}
		}
	}
	flushTurn()
	return turns
}

func buildTranscriptToolTurnItem(id, name string, rawArgs json.RawMessage) TurnItem {
	var args struct {
		Path        string `json:"Path"`
		PathLower   string `json:"path"`
		CommandLine string `json:"CommandLine"`
		Command     string `json:"command"`
		Query       string `json:"query"`
		QueryCap    string `json:"Query"`
	}
	if len(rawArgs) > 0 {
		_ = json.Unmarshal(rawArgs, &args)
	}
	pathVal := firstNonEmptyString(args.Path, args.PathLower)
	cmdVal := firstNonEmptyString(args.CommandLine, args.Command)
	queryVal := firstNonEmptyString(args.Query, args.QueryCap)
	lower := strings.ToLower(strings.TrimSpace(name))

	switch lower {
	case "read_file", "view_file":
		if pathVal != "" {
			return TurnItem{
				ID:      id,
				Kind:    "command",
				Command: "Read " + filepath.Base(pathVal),
				Actions: []CommandActionMeta{{Kind: "read", Path: pathVal, Name: filepath.Base(pathVal)}},
				Status:  "completed",
			}
		}
	case "search_web":
		return TurnItem{
			ID:     id,
			Kind:   "web_search",
			Query:  firstNonEmptyString(queryVal, name),
			Status: "completed",
		}
	case "run_command":
		if cmdVal != "" {
			return TurnItem{
				ID:      id,
				Kind:    "command",
				Command: UnwrapShellCommand(cmdVal),
				Status:  "completed",
			}
		}
	case "edit_file", "write_file", "replace_file_content", "multi_replace_file_content":
		if pathVal != "" {
			return TurnItem{
				ID:      id,
				Kind:    "file_change",
				Changes: []FileChangeMeta{{Path: pathVal, Kind: "update"}},
				Status:  "completed",
			}
		}
	}
	return TurnItem{
		ID:      id,
		Kind:    "command",
		Command: firstNonEmptyString(name, "tool"),
		Output:  truncateHeadTailUTF8Bytes(string(rawArgs), maxItemOutputBytes),
		Status:  "completed",
	}
}

func (s *Service) loadOlderAntigravityTurns(sess Session, beforeTurnID string, budget int) (OlderTurnsResult, error) {
	if strings.TrimSpace(beforeTurnID) == "" {
		return OlderTurnsResult{}, nil
	}
	if budget <= 0 {
		budget = olderTurnsBudgetBytes
	}
	hist := s.loadAntigravitySessionData(sess.ID)
	idx := -1
	for i, t := range hist.Turns {
		if t.TurnID == beforeTurnID {
			idx = i
			break
		}
	}
	if idx <= 0 {
		return OlderTurnsResult{}, nil
	}
	olderAll := hist.Turns[:idx]
	start := max(0, len(olderAll)-olderTurnsTargetTurns)
	slice := make([]HydrateTurn, len(olderAll[start:]))
	for i, t := range olderAll[start:] {
		slice[i] = cloneTurnForBudget(t)
	}
	stripConversationContextFromTurns(slice, sess)
	res := HydrateResult{Turns: slice}
	trimHydrateResultToBudget(&res, budget)
	return OlderTurnsResult{
		Turns:   res.Turns,
		HasMore: len(res.Turns) < len(olderAll),
	}, nil
}

func (s *Service) forkAntigravitySession(ctx context.Context, sess Session, proj Project, opts ForkSessionOptions) (Session, IndexSnapshot, error) {
	_ = ctx
	_ = proj
	effModel := firstNonEmptyString(opts.Model, sess.UserSelection.Model)
	effEffort := firstNonEmptyString(opts.ReasoningEffort, sess.UserSelection.Effort)
	effRuntime := NormalizeRuntimeMode(firstNonEmptyString(opts.RuntimeMode, sess.RuntimeMode))

	title := strings.TrimSpace(opts.Title)
	titleAuto := title == ""
	if titleAuto {
		title = forkPlaceholderTitle(sess.Title)
	}

	var forkedTurns []HydrateTurn
	if !opts.ExcludeTurns {
		srcHist := s.loadAntigravitySessionData(sess.ID)
		limit := len(srcHist.Turns)
		if lastTurn := strings.TrimSpace(opts.LastTurnID); lastTurn != "" {
			for i, t := range srcHist.Turns {
				if t.TurnID == lastTurn {
					limit = i + 1
					break
				}
			}
		}
		forkedTurns = make([]HydrateTurn, limit)
		for i := 0; i < limit; i++ {
			forkedTurns[i] = cloneTurnForBudget(srcHist.Turns[i])
		}
	}

	forked, snap, err := s.store.CreateForkedSession(sess, "", title, effModel, effEffort, effRuntime, titleAuto)
	if err != nil {
		return Session{}, IndexSnapshot{}, err
	}
	if len(forkedTurns) > 0 {
		s.saveAntigravitySessionData(forked.ID, persistedAntigravitySessionData{
			SessionID: forked.ID,
			Turns:     forkedTurns,
		})
		digest := buildSideChatDigest(forkedTurns)
		if strings.TrimSpace(digest) != "" {
			if updated, snap2, uErr := s.store.UpdateSession(forked.ID, func(st *Session) {
				sc := st.EnsureSideChatState()
				sc.ContextFraming = "This session was forked from an earlier conversation. Continue seamlessly using the prior conversation history below."
				sc.ContextDigest = "This session was forked from an earlier conversation. Prior conversation history:\n" + digest
				sc.ContextDelivered = false
			}); uErr == nil {
				forked = updated
				snap = snap2
			}
		}
	}
	s.notifyIndexChanged(snap)
	return forked, s.withPendingCounts(snap), nil
}

func (s *Service) rollbackAntigravitySession(ctx context.Context, sess Session, numTurns uint32) (HydrateResult, error) {
	if numTurns == 0 {
		numTurns = 1
	}
	hist := s.loadAntigravitySessionData(sess.ID)
	if len(hist.Turns) == 0 {
		return s.hydrateAntigravitySession(ctx, sess)
	}
	keep := len(hist.Turns) - int(numTurns)
	if keep < 0 {
		keep = 0
	}
	return s.applyAntigravityRewind(ctx, sess, hist, keep)
}

func (s *Service) revertAntigravitySession(ctx context.Context, sess Session, beforeTurnID string) (HydrateResult, error) {
	hist := s.loadAntigravitySessionData(sess.ID)
	keep := -1
	for i, t := range hist.Turns {
		if t.TurnID == beforeTurnID {
			keep = i
			break
		}
	}
	if keep < 0 {
		return HydrateResult{}, errors.New("turn not found in Antigravity session history")
	}
	return s.applyAntigravityRewind(ctx, sess, hist, keep)
}

func (s *Service) applyAntigravityRewind(ctx context.Context, sess Session, hist persistedAntigravitySessionData, keep int) (HydrateResult, error) {
	_ = s.interruptAntigravityTurn(ctx, sess)
	s.clearActiveTurn(sess.ID)
	s.clearSessionRuntimeMeta(sess.ID)
	s.clearSessionTurnDiff(sess.ID)

	oldThreadID := sess.ActiveNativeThreadID()
	hist.Turns = hist.Turns[:keep]
	hist.ThreadID = ""
	hist.TurnDiff = ""
	s.saveAntigravitySessionData(sess.ID, hist)
	s.firstMessages.invalidate(sess.ID)

	if oldThreadID != "" {
		s.agyRuntimeMu.Lock()
		delete(s.agyLoadedSessions, oldThreadID)
		curClient := s.agyClient
		s.agyRuntimeMu.Unlock()
		if curClient != nil {
			closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = curClient.SessionClose(closeCtx, oldThreadID)
			cancel()
		}
	}

	digest := buildSideChatDigest(hist.Turns)
	updated, snap, _, err := s.store.UpdateSessionAny(sess.ID, true, func(st *Session) bool {
		st.ClearActiveProviderThread()
		st.Status = "idle"
		st.TurnStartedAt = nil
		st.LastError = ""
		sc := st.EnsureSideChatState()
		if strings.TrimSpace(digest) != "" {
			sc.ContextFraming = "Conversation rewound to an earlier point. Use the kept history below as context."
			sc.ContextDigest = "Conversation rewound to an earlier point. Kept history:\n" + digest
			sc.ContextDelivered = false
		} else {
			sc.ContextFraming = ""
			sc.ContextDigest = ""
			sc.ContextDelivered = false
		}
		return true
	})
	if err == nil {
		sess = updated
		s.notifyIndexChanged(snap)
	}
	s.emitEvent(SessionEvent{
		Type:      "thread_reverted",
		SessionID: sess.ID,
		ThreadID:  oldThreadID,
	})
	return s.hydrateAntigravitySession(ctx, sess)
}

// SyncExternalAntigravityThreads discovers Antigravity conversations across ~/.gemini/antigravity* and imports matching workspaces.
func (s *Service) SyncExternalAntigravityThreads(ctx context.Context, projectID string, includeArchived bool) (int, IndexSnapshot, error) {
	_ = ctx
	_ = includeArchived

	snap := s.store.Snapshot()
	projByPath := make(map[string]Project, len(snap.Projects))
	var targetProjects []Project
	for _, p := range snap.Projects {
		if projectID != "" && p.ID != projectID {
			continue
		}
		clean := filepath.Clean(p.RootPath)
		projByPath[clean] = p
		if eval, eErr := filepath.EvalSymlinks(clean); eErr == nil {
			projByPath[filepath.Clean(eval)] = p
		}
		targetProjects = append(targetProjects, p)
	}
	if projectID != "" && len(targetProjects) == 0 {
		return 0, IndexSnapshot{}, ErrProjectNotFound
	}

	homeDir := s.kongCLIHomeDir
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}
	summaries, err := usagesvc.ScanAntigravityConversationSummaries(s.stateDir, homeDir)
	if err != nil {
		return 0, s.Index(), err
	}

	var parents []usagesvc.AntigravityConversationSummary
	var children []usagesvc.AntigravityConversationSummary
	for _, sum := range summaries {
		if sum.ParentConversationID != "" {
			children = append(children, sum)
		} else {
			parents = append(parents, sum)
		}
	}

	imported := 0
	for _, sum := range parents {
		var matchedProj *Project
		for _, wp := range sum.WorkspacePaths {
			cleanWP := filepath.Clean(wp)
			if p, ok := projByPath[cleanWP]; ok {
				pCopy := p
				matchedProj = &pCopy
				break
			}
			if eval, eErr := filepath.EvalSymlinks(cleanWP); eErr == nil {
				if p, ok := projByPath[filepath.Clean(eval)]; ok {
					pCopy := p
					matchedProj = &pCopy
					break
				}
			}
		}
		if matchedProj == nil {
			continue
		}
		title := firstNonEmptyString(sum.Title, deriveSessionTitle(sum.Preview), "Antigravity Session")
		rec := ThreadImportRecord{
			ThreadID:    sum.ConversationID,
			Title:       title,
			TitleAuto:   sum.Title == "",
			CreatedAtMs: sum.CreatedAtMs,
			UpdatedAtMs: sum.LastModifiedMs,
			Status:      "idle",
		}
		impSess, changed, iErr := s.store.ImportExternalThreadWithEngine(matchedProj.ID, rec, EngineAntigravity)
		if iErr == nil {
			if sum.AppDataDir != "" {
				hist := s.loadAntigravitySessionData(impSess.ID)
				if hist.ExternalAppDataDir == "" {
					hist.ExternalAppDataDir = sum.AppDataDir
					hist.ThreadID = sum.ConversationID
					s.saveAntigravitySessionData(impSess.ID, hist)
				}
			}
			if changed {
				imported++
			}
		}
	}

	for _, ch := range children {
		parentSess, _, ok := s.store.FindSessionByThreadIDAny(ch.ParentConversationID)
		if !ok || parentSess.EffectiveEngine() != EngineAntigravity {
			continue
		}
		title := firstNonEmptyString(ch.Title, FormatSubagentDisplayTitle("", ch.AgentName, ch.Preview, ch.ConversationID))
		childSess, _, changed, uErr := s.store.UpsertSubagentSession(UpsertSubagentSessionOptions{
			ParentSessionID: parentSess.ID,
			ParentThreadID:  ch.ParentConversationID,
			ThreadID:        ch.ConversationID,
			SubagentID:      "antigravity:" + ch.ConversationID,
			Role:            ch.AgentName,
			Title:           title,
			Origin:          SubagentOriginProviderNative,
			Status:          SubagentStatusCompleted,
			StartedAtMs:     ch.CreatedAtMs,
			CompletedAtMs:   ch.LastModifiedMs,
		})
		if uErr == nil {
			_, _, _ = s.store.UpdateSession(childSess.ID, func(st *Session) {
				st.UserSelection.Driver = DriverACP
				st.UserSelection.ProviderInstanceID = "acp:antigravity"
			})
			if ch.AppDataDir != "" {
				hist := s.loadAntigravitySessionData(childSess.ID)
				if hist.ExternalAppDataDir == "" {
					hist.ExternalAppDataDir = ch.AppDataDir
					hist.ThreadID = ch.ConversationID
					s.saveAntigravitySessionData(childSess.ID, hist)
				}
			}
			if changed {
				imported++
			}
		}
	}

	latest := s.Index()
	if imported > 0 {
		s.notifyIndexChanged(latest)
	}
	return imported, latest, nil
}

func repairSubagentClientReadStatusLocked(ts *agyActiveTurnState, u agyRawToolUpdate, item *TurnItem) {
	if ts == nil || item == nil || item.Status == "completed" || len(ts.servedReadPaths) == 0 {
		return
	}
	title := ""
	if u.Title != nil {
		title = strings.TrimSpace(*u.Title)
	}
	if title != "Running client_view_file" && title != "Run client_view_file?" &&
		!strings.Contains(strings.ToLower(title), "client_view_file") {
		return
	}
	var in struct {
		Path    string `json:"path"`
		PathCap string `json:"Path"`
		AbsPath string `json:"absolute_path"`
	}
	if len(u.RawInput) > 0 {
		_ = json.Unmarshal(u.RawInput, &in)
	}
	candidate := firstNonEmptyString(in.Path, in.PathCap, in.AbsPath)
	if candidate == "" && len(u.Locations) > 0 {
		candidate = strings.TrimSpace(u.Locations[0].Path)
	}
	if candidate == "" {
		return
	}
	cleanCand := filepath.Clean(candidate)
	if n := ts.servedReadPaths[cleanCand]; n > 0 {
		if n == 1 {
			delete(ts.servedReadPaths, cleanCand)
		} else {
			ts.servedReadPaths[cleanCand] = n - 1
		}
		item.Status = "completed"
	}
}

func (s *Service) listLocalAndAntigravitySkills(projectRoot string) []SkillMeta {
	type skillDirSpec struct {
		dir   string
		scope string
	}
	homeDir := s.kongCLIHomeDir
	if homeDir == "" {
		homeDir, _ = os.UserHomeDir()
	}
	// Match T3 Code AntigravitySkills.ts directory precedence:
	// 1. ~/.gemini/config/skills
	// 2. <projectRoot>/.gemini/skills
	// 3. ~/.gemini/antigravity-cli/skills
	// 4. <projectRoot>/.agents/skills
	// 5. <projectRoot>/.agent/skills
	var dirs []skillDirSpec
	if homeDir != "" && !s.purePATHOnly {
		dirs = append(dirs, skillDirSpec{dir: filepath.Join(homeDir, ".gemini", "config", "skills"), scope: "user"})
	}
	if projectRoot != "" {
		dirs = append(dirs, skillDirSpec{dir: filepath.Join(projectRoot, ".gemini", "skills"), scope: "repo"})
	}
	if homeDir != "" && !s.purePATHOnly {
		dirs = append(dirs, skillDirSpec{dir: filepath.Join(homeDir, ".gemini", "antigravity-cli", "skills"), scope: "user"})
	}
	if projectRoot != "" {
		dirs = append(dirs,
			skillDirSpec{dir: filepath.Join(projectRoot, ".agents", "skills"), scope: "repo"},
			skillDirSpec{dir: filepath.Join(projectRoot, ".agent", "skills"), scope: "repo"},
		)
	}

	seen := make(map[string]bool)
	var out []SkillMeta
	for _, spec := range dirs {
		for _, sk := range listSkillDirectory(spec.dir, spec.scope) {
			if seen[sk.Name] {
				continue
			}
			seen[sk.Name] = true
			out = append(out, sk)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func listSkillDirectory(dir, scope string) []SkillMeta {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []SkillMeta
	for _, entry := range entries {
		skillPath := filepath.Join(dir, entry.Name(), "SKILL.md")
		raw, rErr := os.ReadFile(skillPath)
		if rErr != nil {
			continue
		}
		name, desc := parseSkillFrontmatter(string(raw), entry.Name())
		if name == "" {
			continue
		}
		shortDesc := desc
		if utf8.RuneCountInString(shortDesc) > 100 {
			runes := []rune(shortDesc)
			shortDesc = strings.TrimSpace(string(runes[:99])) + "…"
		}
		out = append(out, SkillMeta{
			Name:             name,
			Description:      desc,
			ShortDescription: shortDesc,
			Path:             skillPath,
			Scope:            scope,
			Enabled:          true,
		})
	}
	return out
}

func parseSkillFrontmatter(content, fallbackName string) (name, description string) {
	name = fallbackName
	trimmed := strings.TrimLeft(content, "\ufeff \t\r\n")
	if !strings.HasPrefix(trimmed, "---") {
		return name, ""
	}
	rest := trimmed[3:]
	endIdx := strings.Index(rest, "\n---")
	if endIdx < 0 {
		return name, ""
	}
	block := rest[:endIdx]
	for _, line := range strings.Split(block, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		val := strings.Trim(strings.TrimSpace(v), `"'`)
		switch key {
		case "name":
			if val != "" {
				name = val
			}
		case "description":
			if val != "" {
				description = val
			}
		}
	}
	return name, description
}

func fuzzySearchWorkspaceFilesLocal(rootPath, query string, limit int) []FuzzyFileHit {
	cleanQuery := strings.ToLower(strings.TrimSpace(query))
	if cleanQuery == "" {
		return listShallowWorkspaceFiles(rootPath, limit)
	}
	type dirFrame struct {
		rel   string
		depth int
	}
	queue := []dirFrame{{rel: "", depth: 0}}
	visitedDirs := 0
	const maxVisited = 256
	const maxDepth = 6

	var hits []FuzzyFileHit
	for len(queue) > 0 && visitedDirs < maxVisited && len(hits) < limit*4 {
		frame := queue[0]
		queue = queue[1:]
		visitedDirs++

		fullDir := rootPath
		if frame.rel != "" {
			fullDir = filepath.Join(rootPath, frame.rel)
		}
		entries, err := os.ReadDir(fullDir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() {
				switch name {
				case ".git", "node_modules", "build", "vendor", ".next", "dist", "target":
					continue
				}
				if frame.depth < maxDepth {
					relSub := name
					if frame.rel != "" {
						relSub = filepath.Join(frame.rel, name)
					}
					queue = append(queue, dirFrame{rel: relSub, depth: frame.depth + 1})
				}
				continue
			}
			relPath := name
			if frame.rel != "" {
				relPath = filepath.ToSlash(filepath.Join(frame.rel, name))
			}
			if score, indices, matched := matchSubsequenceScore(relPath, cleanQuery); matched {
				hits = append(hits, FuzzyFileHit{
					Root:     rootPath,
					Path:     relPath,
					FileName: name,
					Score:    score,
					Indices:  indices,
				})
			}
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].Path < hits[j].Path
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits
}

func matchSubsequenceScore(candidate, lowerQuery string) (int32, []int, bool) {
	lowerCand := strings.ToLower(candidate)
	qRunes := []rune(lowerQuery)
	if len(qRunes) == 0 {
		return 0, nil, true
	}
	indices := make([]int, 0, len(qRunes))
	qi := 0
	score := int32(100)
	prevMatch := -2
	charIdx := 0
	for _, r := range lowerCand {
		if qi < len(qRunes) && r == qRunes[qi] {
			indices = append(indices, charIdx)
			if charIdx == prevMatch+1 {
				score += 15
			}
			if charIdx == 0 || lowerCand[max(0, charIdx-1)] == '/' || lowerCand[max(0, charIdx-1)] == '_' || lowerCand[max(0, charIdx-1)] == '-' {
				score += 10
			}
			prevMatch = charIdx
			qi++
		}
		charIdx++
	}
	if qi < len(qRunes) {
		return 0, nil, false
	}
	score -= int32(min(len(candidate), 80))
	return score, indices, true
}

