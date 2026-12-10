//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"kong/internal/agentproto"
	"kong/internal/agentsvc"
	"kong/internal/daemonctl"
	"kong/internal/kongrpc"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

func synthesizeUntrackedUnifiedDiff(root, relPath string) (string, bool) {
	abs := filepath.Join(root, filepath.FromSlash(relPath))
	st, err := os.Stat(abs)
	if err != nil || st.IsDir() {
		return "", false
	}
	f, err := os.Open(abs)
	if err != nil {
		return "", false
	}
	defer f.Close()

	limit := min(maxGitOutputBytes, gitUntrackedFileMaxBytes)
	buf := make([]byte, limit+1)
	n, err := io.ReadFull(f, buf)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return "", false
	}
	truncated := n > limit
	if truncated {
		n = limit
	}
	data := buf[:n]

	var b strings.Builder
	b.WriteString("diff --git ")
	b.WriteString(agentproto.QuoteGitPatchPath("a/", relPath))
	b.WriteByte(' ')
	b.WriteString(agentproto.QuoteGitPatchPath("b/", relPath))
	b.WriteString("\nnew file mode 100644\n")
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		b.WriteString("Binary files /dev/null and ")
		b.WriteString(agentproto.QuoteGitPatchPath("b/", relPath))
		b.WriteString(" differ\n")
		return b.String(), true
	}
	b.WriteString("--- /dev/null\n+++ ")
	b.WriteString(agentproto.QuoteGitPatchPath("b/", relPath))
	b.WriteByte('\n')
	if len(data) == 0 {
		return b.String(), true
	}
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	fmt.Fprintf(&b, "@@ -0,0 +1,%d @@\n", len(lines))
	for _, line := range lines {
		b.WriteByte('+')
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String(), true
}

// BuildDeterministicCommitMessage synthesizes a concise Conventional Commit message from changed files.
func BuildDeterministicCommitMessage(summary kongrpc.FSGitSummaryOutput, _ string) string {
	if len(summary.Files) == 0 {
		return ""
	}
	allAdded := true
	allDeleted := true
	hasTest := false
	hasDocs := false
	hasLocale := false
	areas := make([]string, 0, 4)
	areaSeen := make(map[string]struct{})
	for _, f := range summary.Files {
		if f.Status != "A" && f.Status != "U" {
			allAdded = false
		}
		if f.Status != "D" {
			allDeleted = false
		}
		lower := strings.ToLower(f.Path)
		if strings.Contains(lower, "_test.") || strings.Contains(lower, "/test") {
			hasTest = true
		}
		if strings.HasSuffix(lower, ".md") || strings.HasPrefix(lower, "docs/") {
			hasDocs = true
		}
		if strings.HasPrefix(lower, "locales/") {
			hasLocale = true
		}
		area := filepath.Dir(f.Path)
		if area == "." {
			area = strings.TrimSuffix(filepath.Base(f.Path), filepath.Ext(f.Path))
		} else {
			parts := strings.Split(area, "/")
			if len(parts) > 2 {
				area = strings.Join(parts[:2], "/")
			}
		}
		if _, ok := areaSeen[area]; !ok && area != "" {
			areaSeen[area] = struct{}{}
			areas = append(areas, area)
		}
	}

	kind := "chore"
	switch {
	case hasTest && len(areas) == 1:
		kind = "test"
	case hasDocs && len(areas) == 1:
		kind = "docs"
	case allAdded:
		kind = "feat"
	default:
		kind = "chore"
	}

	if len(summary.Files) == 1 {
		f := summary.Files[0]
		verb := "update"
		switch f.Status {
		case "A", "U":
			verb = "add"
		case "D":
			verb = "remove"
		case "R":
			verb = "rename"
		}
		return fmt.Sprintf("%s: %s %s", kind, verb, f.Path)
	}

	verb := "update"
	if allAdded {
		verb = "add"
	} else if allDeleted {
		verb = "remove"
	}
	scope := strings.Join(areas[:min(2, len(areas))], ", ")
	if hasLocale && len(areas) > 2 {
		scope += " and locales"
	}
	subject := fmt.Sprintf("%s: %s %s (%d files)", kind, verb, scope, len(summary.Files))
	if len(subject) > 72 && len(areas) > 0 {
		subject = fmt.Sprintf("%s: %s %s (%d files)", kind, verb, areas[0], len(summary.Files))
	}
	return subject
}

// GitAction executes repository mutations (generate_message, commit, commit_push, push, pull, fetch, create_pr).
func GitAction(ctx context.Context, in kongrpc.FSGitActionInput, msgGen GitCommitMessageGenerator) (kongrpc.FSGitActionOutput, error) {
	root, _, ok := findGitRepoRoot(ctx, in.Path)
	if !ok {
		return kongrpc.FSGitActionOutput{}, errors.New("not a git repository")
	}
	action := strings.ToLower(strings.TrimSpace(in.Action))
	if action == "" {
		return kongrpc.FSGitActionOutput{}, errors.New("action is required")
	}

	summary, err := GitSummary(ctx, root, "HEAD")
	if err != nil {
		return kongrpc.FSGitActionOutput{}, err
	}

	switch action {
	case "generate_message":
		return gitActionGenerateMessage(ctx, root, action, summary, msgGen)

	case "commit":
		sha, branch, usedMsg, err := executeGitCommitExt(ctx, gitCommitExecInput{
			Root: root, Summary: summary, RawMsg: in.Message, StageAll: in.StageAll,
			RawFiles: in.Files, FeatureBranch: in.FeatureBranch, MsgGen: msgGen,
		})
		if err != nil {
			return kongrpc.FSGitActionOutput{}, err
		}
		return kongrpc.FSGitActionOutput{
			Action:           action,
			Branch:           branch,
			CommitSHA:        sha,
			GeneratedMessage: usedMsg,
			Summary:          fmt.Sprintf("Committed %s", sha),
		}, nil

	case "commit_push":
		return gitActionCommitAndPush(ctx, action, root, in, summary, msgGen)

	case "push":
		hooks := agentsvc.DetectGitPushRepoHooks(root, "git push")
		pushOut, err := executeGitPush(ctx, root, summary)
		if err != nil {
			return kongrpc.FSGitActionOutput{}, err
		}
		return kongrpc.FSGitActionOutput{
			Action:    action,
			Branch:    summary.Branch,
			Summary:   "Pushed to remote",
			Output:    pushOut,
			PushHooks: hooks,
		}, nil

	case "pull":
		stdout, stderr, err := runGitWithTimeout(ctx, gitActionTimeout, root, "", "pull")
		if err != nil {
			return kongrpc.FSGitActionOutput{}, errors.New(firstNonEmptyGitErr(stderr, stdout, err))
		}
		return kongrpc.FSGitActionOutput{
			Action:  action,
			Branch:  summary.Branch,
			Summary: "Pulled latest changes",
			Output:  firstNonEmptyGitErr(stdout, stderr, nil),
		}, nil

	case "fetch":
		stdout, stderr, err := runGitWithTimeout(ctx, gitActionTimeout, root, "", "fetch", "--prune")
		if err != nil {
			return kongrpc.FSGitActionOutput{}, errors.New(firstNonEmptyGitErr(stderr, stdout, err))
		}
		return kongrpc.FSGitActionOutput{
			Action:  action,
			Branch:  summary.Branch,
			Summary: "Fetched remote refs",
			Output:  firstNonEmptyGitErr(stdout, stderr, nil),
		}, nil

	case "create_pr":
		return gitActionCreatePR(ctx, action, root, in, summary)

	default:
		return kongrpc.FSGitActionOutput{}, fmt.Errorf("unsupported git action: %s", action)
	}
}

func gitActionGenerateMessage(ctx context.Context, root, action string, summary kongrpc.FSGitSummaryOutput, msgGen GitCommitMessageGenerator) (kongrpc.FSGitActionOutput, error) {
	var statB strings.Builder
	for i, f := range summary.Files {
		if i >= 40 {
			fmt.Fprintf(&statB, "...and %d more files\n", len(summary.Files)-i)
			break
		}
		fmt.Fprintf(&statB, "%s %s (+%d -%d)\n", f.Status, f.Path, f.Additions, f.Deletions)
	}
	var diffSample string
	if raw, _, dErr := runBoundedGit(ctx, root, "diff", "--no-color", "--no-ext-diff", "HEAD"); dErr == nil {
		diffSample = string(raw)
		if len(diffSample) > gitMsgDiffSampleMaxBytes {
			diffSample = diffSample[:gitMsgDiffSampleMaxBytes]
		}
	}
	msg := ""
	if msgGen != nil {
		msg = strings.TrimSpace(msgGen(ctx, root, statB.String(), diffSample))
	}
	if msg == "" {
		msg = BuildDeterministicCommitMessage(summary, diffSample)
	}
	return kongrpc.FSGitActionOutput{
		Action:           action,
		Branch:           summary.Branch,
		GeneratedMessage: msg,
	}, nil
}

func gitActionCommitAndPush(ctx context.Context, action, root string, in kongrpc.FSGitActionInput, summary kongrpc.FSGitSummaryOutput, msgGen GitCommitMessageGenerator) (kongrpc.FSGitActionOutput, error) {
	var sha, usedMsg string
	branch := summary.Branch
	if len(summary.Files) > 0 {
		var err error
		sha, branch, usedMsg, err = executeGitCommitExt(ctx, gitCommitExecInput{
			Root: root, Summary: summary, RawMsg: in.Message, StageAll: in.StageAll || !summary.HasStaged,
			RawFiles: in.Files, FeatureBranch: in.FeatureBranch, MsgGen: msgGen,
		})
		if err != nil {
			return kongrpc.FSGitActionOutput{}, err
		}
		if branch != summary.Branch {
			summary.Branch = branch
			summary.Upstream = ""
			summary.Detached = false
		}
	} else if summary.Ahead == 0 && summary.Upstream != "" {
		return kongrpc.FSGitActionOutput{}, errors.New("working tree is clean and branch is up to date")
	}
	hooks := agentsvc.DetectGitPushRepoHooks(root, "git push")
	pushOut, err := executeGitPush(ctx, root, summary)
	if err != nil {
		return kongrpc.FSGitActionOutput{}, err
	}
	sumText := "Pushed to remote"
	if sha != "" {
		sumText = fmt.Sprintf("Committed %s and pushed", sha)
	}
	return kongrpc.FSGitActionOutput{
		Action:           action,
		Branch:           branch,
		CommitSHA:        sha,
		GeneratedMessage: usedMsg,
		Summary:          sumText,
		Output:           pushOut,
		PushHooks:        hooks,
	}, nil
}

func gitActionCreatePR(ctx context.Context, action, root string, in kongrpc.FSGitActionInput, summary kongrpc.FSGitSummaryOutput) (kongrpc.FSGitActionOutput, error) {
	ghBin, ghErr := exec.LookPath("gh")
	if ghErr != nil {
		return kongrpc.FSGitActionOutput{}, errors.New("GitHub CLI (gh) is not installed")
	}
	var sha string
	if len(summary.Files) > 0 && strings.TrimSpace(in.Message) != "" {
		var err error
		sha, err = executeGitCommit(ctx, root, summary, in.Message, in.StageAll || !summary.HasStaged)
		if err != nil {
			return kongrpc.FSGitActionOutput{}, err
		}
		if updated, sErr := GitSummary(ctx, root, "HEAD"); sErr == nil {
			summary = updated
		}
	}
	if _, err := executeGitPush(ctx, root, summary); err != nil {
		return kongrpc.FSGitActionOutput{}, err
	}
	title := strings.TrimSpace(in.PRTitle)
	if title == "" {
		if msgLine, _, _ := strings.Cut(strings.TrimSpace(in.Message), "\n"); msgLine != "" {
			title = strings.TrimSpace(msgLine)
		} else if subj, _, sErr := runGitWithTimeout(ctx, 2*time.Second, root, "", "log", "-1", "--format=%s"); sErr == nil {
			title = strings.TrimSpace(subj)
		}
	}
	if title == "" {
		title = summary.Branch
	}
	body := strings.TrimSpace(in.PRBody)
	ghArgs := []string{"pr", "create", "--title", title, "--body", body}
	if base := strings.TrimSpace(in.PRBase); base != "" {
		ghArgs = append(ghArgs, "--base", base)
	}
	if in.PRDraft {
		ghArgs = append(ghArgs, "--draft")
	}
	ghCtx, cancel := context.WithTimeout(ctx, gitActionTimeout)
	defer cancel()
	cmd := exec.CommandContext(ghCtx, ghBin, ghArgs...)
	daemonctl.HideCmdWindow(cmd)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	var outB, errB bytes.Buffer
	cmd.Stdout = &outB
	cmd.Stderr = &errB
	if err := cmd.Run(); err != nil {
		errMsg := strings.TrimSpace(errB.String())
		if errMsg == "" {
			errMsg = strings.TrimSpace(outB.String())
		}
		// If a PR already exists for this branch, surface its URL if readable.
		if strings.Contains(strings.ToLower(errMsg), "already exists") {
			viewCmd := exec.CommandContext(ghCtx, ghBin, "pr", "view", "--json", "url", "-q", ".url")
			daemonctl.HideCmdWindow(viewCmd)
			viewCmd.Dir = root
			viewCmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
			if viewOut, vErr := viewCmd.Output(); vErr == nil {
				if u := strings.TrimSpace(string(viewOut)); u != "" {
					return kongrpc.FSGitActionOutput{
						Action:    action,
						Branch:    summary.Branch,
						CommitSHA: sha,
						PRURL:     u,
						Summary:   "Opened existing pull request",
					}, nil
				}
			}
		}
		if errMsg == "" {
			errMsg = err.Error()
		}
		return kongrpc.FSGitActionOutput{}, errors.New(errMsg)
	}
	prURL := extractFirstURL(outB.String())
	if prURL == "" {
		prURL = extractFirstURL(errB.String())
	}
	return kongrpc.FSGitActionOutput{
		Action:    action,
		Branch:    summary.Branch,
		CommitSHA: sha,
		PRURL:     prURL,
		Summary:   "Created pull request",
		Output:    strings.TrimSpace(outB.String()),
	}, nil
}

func executeGitCommit(ctx context.Context, root string, summary kongrpc.FSGitSummaryOutput, rawMsg string, stageAll bool) (string, error) {
	msg := strings.TrimSpace(rawMsg)
	if msg == "" {
		return "", errors.New("commit message is required")
	}
	if stageAll || !summary.HasStaged {
		if _, stderr, err := runGitWithTimeout(ctx, gitActionTimeout, root, "", "add", "-A"); err != nil {
			return "", errors.New(firstNonEmptyGitErr(stderr, "", err))
		}
	}
	if _, _, err := runGitWithTimeout(ctx, 4*time.Second, root, "", "diff", "--cached", "--quiet"); err == nil {
		return "", errors.New("no staged changes to commit")
	}
	stdout, stderr, err := runGitWithTimeout(ctx, gitActionTimeout, root, msg+"\n", "commit", "-F", "-")
	if err != nil {
		return "", errors.New(firstNonEmptyGitErr(stderr, stdout, err))
	}
	shaOut, _, _ := runGitWithTimeout(ctx, 2*time.Second, root, "", "rev-parse", "--short", "HEAD")
	return strings.TrimSpace(shaOut), nil
}

func executeGitPush(ctx context.Context, root string, summary kongrpc.FSGitSummaryOutput) (string, error) {
	args := []string{"push"}
	if summary.Upstream == "" {
		hasRemote, remote := detectGitRemote(ctx, root)
		if !hasRemote || remote == "" {
			return "", errors.New("no git remote configured")
		}
		branch := strings.TrimSpace(summary.Branch)
		if branch == "" || summary.Detached {
			return "", errors.New("cannot push from detached HEAD without upstream")
		}
		args = []string{"push", "-u", remote, branch}
	}
	stdout, stderr, err := runGitWithTimeout(ctx, gitActionTimeout, root, "", args...)
	if err != nil {
		return "", errors.New(firstNonEmptyGitErr(stderr, stdout, err))
	}
	return firstNonEmptyGitErr(stdout, stderr, nil), nil
}

func firstNonEmptyGitErr(a, b string, err error) string {
	if s := strings.TrimSpace(a); s != "" {
		return s
	}
	if s := strings.TrimSpace(b); s != "" {
		return s
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

func extractFirstURL(text string) string {
	for _, field := range strings.Fields(text) {
		if strings.HasPrefix(field, "https://") || strings.HasPrefix(field, "http://") {
			return strings.TrimRight(field, ".,;)")
		}
	}
	return ""
}

func cleanCommitFileList(files []string) ([]string, error) {
	if len(files) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(files))
	seen := make(map[string]struct{}, len(files))
	for _, raw := range files {
		p := filepath.ToSlash(strings.TrimSpace(raw))
		p = strings.TrimPrefix(p, "./")
		if p == "" {
			continue
		}
		if filepath.IsAbs(p) || p == ".." || strings.HasPrefix(p, "../") || strings.Contains(p, "/../") || strings.ContainsRune(p, '\x00') {
			return nil, fmt.Errorf("invalid relative file path: %q", raw)
		}
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	return out, nil
}

func deriveFeatureBranchName(ctx context.Context, root, msg string) string {
	subj, _, _ := strings.Cut(strings.TrimSpace(msg), "\n")
	if idx := strings.IndexByte(subj, ':'); idx > 0 && idx < 20 {
		subj = strings.TrimSpace(subj[idx+1:])
	}
	subj = strings.ToLower(subj)
	var slugB strings.Builder
	prevDash := false
	for _, r := range subj {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			slugB.WriteRune(r)
			prevDash = false
		default:
			if slugB.Len() > 0 && !prevDash {
				slugB.WriteByte('-')
				prevDash = true
			}
		}
		if slugB.Len() >= 36 {
			break
		}
	}
	slug := strings.Trim(slugB.String(), "-")
	if slug == "" {
		slug = "changes"
	}
	base := "feat/" + slug
	candidate := base
	for suffix := 2; suffix <= 20; suffix++ {
		if _, _, err := runGitWithTimeout(ctx, 2*time.Second, root, "", "show-ref", "--verify", "--quiet", "refs/heads/"+candidate); err != nil {
			return candidate
		}
		candidate = fmt.Sprintf("%s-%d", base, suffix)
	}
	return fmt.Sprintf("%s-%d", base, time.Now().Unix()%1000)
}

type gitCommitExecInput struct {
	Root          string
	Summary       kongrpc.FSGitSummaryOutput
	RawMsg        string
	StageAll      bool
	RawFiles      []string
	FeatureBranch bool
	MsgGen        GitCommitMessageGenerator
}

func executeGitCommitExt(ctx context.Context, in gitCommitExecInput) (sha, branch, usedMsg string, err error) {
	root, summary, rawMsg := in.Root, in.Summary, in.RawMsg
	stageAll, rawFiles, featureBranch, msgGen := in.StageAll, in.RawFiles, in.FeatureBranch, in.MsgGen
	selectedFiles, err := cleanCommitFileList(rawFiles)
	if err != nil {
		return "", "", "", err
	}

	effSummary := summary
	if len(selectedFiles) > 0 {
		selSet := make(map[string]struct{}, len(selectedFiles))
		for _, p := range selectedFiles {
			selSet[p] = struct{}{}
		}
		filtered := make([]kongrpc.FSGitFileChange, 0, len(selectedFiles))
		for _, f := range summary.Files {
			if _, ok := selSet[f.Path]; ok {
				filtered = append(filtered, f)
			} else if f.OldPath != "" {
				if _, okOld := selSet[f.OldPath]; okOld {
					filtered = append(filtered, f)
				}
			}
		}
		if len(filtered) > 0 {
			effSummary.Files = filtered
			effSummary.ChangedFiles = len(filtered)
		}
	}

	msg := strings.TrimSpace(rawMsg)
	if msg == "" {
		if msgGen != nil {
			var statB strings.Builder
			for i, f := range effSummary.Files {
				if i >= 40 {
					break
				}
				fmt.Fprintf(&statB, "%s %s (+%d -%d)\n", f.Status, f.Path, f.Additions, f.Deletions)
			}
			msg = strings.TrimSpace(msgGen(ctx, root, statB.String(), ""))
		}
		if msg == "" {
			msg = BuildDeterministicCommitMessage(effSummary, "")
		}
		if msg == "" {
			msg = "chore: update workspace files"
		}
	}

	branch = summary.Branch
	if featureBranch {
		newBranch := deriveFeatureBranchName(ctx, root, msg)
		if _, stderr, coErr := runGitWithTimeout(ctx, gitActionTimeout, root, "", "checkout", "-b", newBranch); coErr != nil {
			return "", "", "", errors.New(firstNonEmptyGitErr(stderr, "", coErr))
		}
		branch = newBranch
	}

	if len(selectedFiles) > 0 {
		if summary.HasStaged {
			if _, _, headErr := runGitWithTimeout(ctx, 2*time.Second, root, "", "rev-parse", "--verify", "--quiet", "HEAD"); headErr == nil {
				_, _, _ = runGitWithTimeout(ctx, gitActionTimeout, root, "", "reset", "-q", "HEAD", "--", ".")
			} else {
				_, _, _ = runGitWithTimeout(ctx, gitActionTimeout, root, "", "rm", "--cached", "-q", "-r", "--", ".")
			}
		}
		addArgs := make([]string, 0, len(selectedFiles)+3)
		addArgs = append(addArgs, "add", "-A", "--")
		addArgs = append(addArgs, selectedFiles...)
		if _, stderr, addErr := runGitWithTimeout(ctx, gitActionTimeout, root, "", addArgs...); addErr != nil {
			return "", "", "", errors.New(firstNonEmptyGitErr(stderr, "", addErr))
		}
	} else if stageAll || !summary.HasStaged {
		if _, stderr, addErr := runGitWithTimeout(ctx, gitActionTimeout, root, "", "add", "-A"); addErr != nil {
			return "", "", "", errors.New(firstNonEmptyGitErr(stderr, "", addErr))
		}
	}

	if _, _, qErr := runGitWithTimeout(ctx, 4*time.Second, root, "", "diff", "--cached", "--quiet"); qErr == nil {
		return "", "", "", errors.New("no staged changes to commit")
	}
	stdout, stderr, err := runGitWithTimeout(ctx, gitActionTimeout, root, msg+"\n", "commit", "-F", "-")
	if err != nil {
		return "", "", "", errors.New(firstNonEmptyGitErr(stderr, stdout, err))
	}
	shaOut, _, _ := runGitWithTimeout(ctx, 2*time.Second, root, "", "rev-parse", "--short", "HEAD")
	return strings.TrimSpace(shaOut), branch, msg, nil
}

const maxWorkspaceScriptFileBytes = 128 << 10

func detectNodeScriptRunner(dir string) string {
	switch {
	case gitFileExistsRegular(filepath.Join(dir, "pnpm-lock.yaml")):
		return "pnpm run"
	case gitFileExistsRegular(filepath.Join(dir, "bun.lockb")) || gitFileExistsRegular(filepath.Join(dir, "bun.lock")):
		return "bun run"
	case gitFileExistsRegular(filepath.Join(dir, "yarn.lock")):
		return "yarn"
	default:
		return "npm run"
	}
}

func gitFileExistsRegular(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

func readBoundedConfigFile(path string) ([]byte, bool) {
	st, err := os.Stat(path)
	if err != nil || st.IsDir() || st.Size() <= 0 || st.Size() > maxWorkspaceScriptFileBytes {
		return nil, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	return data, true
}

// DiscoverWorkspaceFileScripts inspects t3.json and package.json in dir without spawning subprocesses.
func DiscoverWorkspaceFileScripts(dir string) []kongrpc.FSFileScriptItem {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil
	}
	var out []kongrpc.FSFileScriptItem
	const maxDiscovered = 24

	// 1. t3.json
	if raw, ok := readBoundedConfigFile(filepath.Join(dir, "t3.json")); ok {
		var parsed struct {
			Scripts json.RawMessage `json:"scripts"`
		}
		if json.Unmarshal(raw, &parsed) == nil && len(parsed.Scripts) > 0 {
			var listForm []struct {
				Name    string `json:"name"`
				Command string `json:"command"`
				Icon    string `json:"icon"`
			}
			if json.Unmarshal(parsed.Scripts, &listForm) == nil && len(listForm) > 0 {
				for _, item := range listForm {
					name := strings.TrimSpace(item.Name)
					cmd := strings.TrimSpace(item.Command)
					if name == "" || cmd == "" {
						continue
					}
					icon := strings.TrimSpace(item.Icon)
					if icon == "" {
						icon = agentproto.InferProjectScriptIcon(name, cmd)
					} else {
						icon = agentproto.NormalizeProjectScriptIcon(icon)
					}
					out = append(out, kongrpc.FSFileScriptItem{
						Name:    name,
						Command: cmd,
						Icon:    icon,
						Source:  "t3.json",
					})
					if len(out) >= maxDiscovered {
						return out
					}
				}
			} else {
				var mapForm map[string]string
				if json.Unmarshal(parsed.Scripts, &mapForm) == nil && len(mapForm) > 0 {
					keys := make([]string, 0, len(mapForm))
					for k := range mapForm {
						keys = append(keys, k)
					}
					sort.Strings(keys)
					for _, k := range keys {
						name := strings.TrimSpace(k)
						cmd := strings.TrimSpace(mapForm[k])
						if name == "" || cmd == "" {
							continue
						}
						out = append(out, kongrpc.FSFileScriptItem{
							Name:    name,
							Command: cmd,
							Icon:    agentproto.InferProjectScriptIcon(name, cmd),
							Source:  "t3.json",
						})
						if len(out) >= maxDiscovered {
							return out
						}
					}
				}
			}
		}
	}

	// 2. package.json
	if raw, ok := readBoundedConfigFile(filepath.Join(dir, "package.json")); ok {
		var pkg struct {
			Scripts map[string]string `json:"scripts"`
		}
		if json.Unmarshal(raw, &pkg) == nil && len(pkg.Scripts) > 0 {
			runner := detectNodeScriptRunner(dir)
			keys := make([]string, 0, len(pkg.Scripts))
			for k := range pkg.Scripts {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				name := strings.TrimSpace(k)
				rawCmd := strings.TrimSpace(pkg.Scripts[k])
				if name == "" || rawCmd == "" {
					continue
				}
				runCmd := runner + " " + name
				out = append(out, kongrpc.FSFileScriptItem{
					Name:    name,
					Command: runCmd,
					Icon:    agentproto.InferProjectScriptIcon(name, rawCmd),
					Source:  "package.json",
				})
				if len(out) >= maxDiscovered {
					return out
				}
			}
		}
	}

	return out
}

// GitPullRequests queries GitHub CLI (gh) on demand for repository pull requests and active branch PR.
func GitPullRequests(ctx context.Context, workspacePath string) (kongrpc.FSGitPullRequestsOutput, error) {
	root, _, ok := findGitRepoRoot(ctx, workspacePath)
	if !ok {
		return kongrpc.FSGitPullRequestsOutput{IsRepo: false}, nil
	}
	ghBin, err := exec.LookPath("gh")
	if err != nil {
		return kongrpc.FSGitPullRequestsOutput{IsRepo: true, Available: false}, nil
	}
	hasRemote, _ := detectGitRemote(ctx, root)
	if !hasRemote {
		return kongrpc.FSGitPullRequestsOutput{IsRepo: true, Available: false}, nil
	}
	curOut, _, _ := runGitWithTimeout(ctx, 2*time.Second, root, "", "branch", "--show-current")
	currentBranch := strings.TrimSpace(curOut)

	ghCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ghCtx, ghBin,
		"pr", "list",
		"--limit", "20",
		"--state", "all",
		"--json", "number,title,state,isDraft,url,headRefName,baseRefName,author,updatedAt,additions,deletions,body",
	)
	daemonctl.HideCmdWindow(cmd)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "GH_PROMPT_DISABLED=1", "GIT_TERMINAL_PROMPT=0")
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return kongrpc.FSGitPullRequestsOutput{IsRepo: true, Available: false}, nil
	}

	var rawItems []struct {
		Number      int    `json:"number"`
		Title       string `json:"title"`
		State       string `json:"state"`
		IsDraft     bool   `json:"isDraft"`
		URL         string `json:"url"`
		HeadRefName string `json:"headRefName"`
		BaseRefName string `json:"baseRefName"`
		UpdatedAt   string `json:"updatedAt"`
		Additions   int    `json:"additions"`
		Deletions   int    `json:"deletions"`
		Body        string `json:"body"`
		Author      struct {
			Login string `json:"login"`
		} `json:"author"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &rawItems); err != nil {
		return kongrpc.FSGitPullRequestsOutput{IsRepo: true, Available: false}, nil
	}

	items := make([]kongrpc.FSGitPullRequestItem, 0, len(rawItems))
	var currentPR *kongrpc.FSGitPullRequestItem
	for _, r := range rawItems {
		body := r.Body
		if len(body) > 4096 {
			body = body[:4096]
		}
		item := kongrpc.FSGitPullRequestItem{
			Number:      r.Number,
			Title:       strings.TrimSpace(r.Title),
			State:       strings.ToUpper(strings.TrimSpace(r.State)),
			IsDraft:     r.IsDraft,
			URL:         strings.TrimSpace(r.URL),
			HeadRefName: strings.TrimSpace(r.HeadRefName),
			BaseRefName: strings.TrimSpace(r.BaseRefName),
			Author:      strings.TrimSpace(r.Author.Login),
			UpdatedAt:   strings.TrimSpace(r.UpdatedAt),
			Additions:   r.Additions,
			Deletions:   r.Deletions,
			Body:        body,
		}
		items = append(items, item)
		if currentBranch != "" && item.HeadRefName == currentBranch {
			if currentPR == nil || (currentPR.State != "OPEN" && item.State == "OPEN") {
				cp := item
				currentPR = &cp
			}
		}
	}

	return kongrpc.FSGitPullRequestsOutput{
		IsRepo:       true,
		Available:    true,
		CurrentPR:    currentPR,
		PullRequests: items,
	}, nil
}
