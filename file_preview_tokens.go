package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kong/locales"
)

// estimateTextTokens approximates the tokens a model reads, without a
// tokenizer: a CJK character is about a token, and Latin text about four
// characters a token. It is a planning number, not billing data.
func estimateTextTokens(s string) int {
	if s == "" {
		return 0
	}
	cjk, other := 0, 0
	for _, r := range s {
		switch {
		case unicode.Is(unicode.Han, r), unicode.Is(unicode.Hangul, r),
			unicode.Is(unicode.Hiragana, r), unicode.Is(unicode.Katakana, r):
			cjk++
		default:
			other++
		}
	}
	return cjk + (other+3)/4
}

func formatTokenCount(n int) string {
	if n < 1000 {
		return strconv.Itoa(n)
	}
	if n < 10000 {
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	}
	return fmt.Sprintf("%dk", n/1000)
}

// filePreviewContextText copies a file as a path and a fenced block, the
// shape an agent prompt usually wants.
func filePreviewCanCopyContext(fp *filePreviewPane) bool {
	if fp == nil {
		return false
	}
	switch fp.kind {
	case fileKindConfig, fileKindEnv:
		return false
	}
	return fp.textContent != "" || fp.tokenEstimate > 0
}

func (a *app) filePreviewContextText(fp *filePreviewPane) string {
	if fp == nil || fp.path == "" {
		return ""
	}
	text := fp.textContent
	if text == "" && !a.shouldUseRemoteFS(fp.serverID) {
		if info, err := os.Stat(fp.path); err == nil && info.Size() <= filePreviewMaxLineBytes {
			if data, err := os.ReadFile(fp.path); err == nil {
				text = string(data)
			}
		}
	}
	if text == "" {
		return fp.path
	}
	lang := strings.TrimPrefix(strings.ToLower(filepath.Ext(fp.path)), ".")
	switch lang {
	case "markdown":
		lang = "md"
	case "htm":
		lang = "html"
	}
	var b strings.Builder
	b.WriteString(fp.path)
	b.WriteString("\n\n```")
	if lang != "" {
		b.WriteString(lang)
	}
	b.WriteString("\n")
	b.WriteString(text)
	if !strings.HasSuffix(text, "\n") {
		b.WriteString("\n")
	}
	b.WriteString("```\n")
	return b.String()
}

func (a *app) filePreviewCopyContext(c *ui.Context, services ui.Services, fp *filePreviewPane) {
	text := a.filePreviewContextText(fp)
	if text == "" {
		return
	}
	services.WriteClipboard(text)
	if c != nil {
		fp.contextCopiedAt = c.Now()
	}
}

func filePreviewTokenLabel(tx locales.Messages, n int) string {
	return tx.FilePreviewStatusTokens(formatTokenCount(n))
}

func (a *app) openFilePreviewGitDiff(fp *filePreviewPane) {
	if fp == nil || fp.git.RepoRoot == "" || fp.gitDiffLoading {
		return
	}
	info := fp.git
	path := fp.path
	sid := normalizeServerID(fp.serverID)
	apply := func(diff, kind string, err error) {
		fp.gitDiffLoading = false
		if err != nil {
			// The badge is the control that started the load, so its tooltip is
			// where the reason belongs when the diff cannot be shown.
			fp.gitDiffErr = err.Error()
			a.invalidateAllWindows()
			return
		}
		fp.gitDiffErr = ""
		if strings.TrimSpace(diff) != "" {
			fp.applyTargetDiff(filePreviewTarget{
				Path:       path,
				Diff:       diff,
				DiffKind:   kind,
				PreferDiff: true,
			}, true)
			fp.diffViewMode = true
		}
		a.invalidateAllWindows()
	}
	fp.gitDiffLoading = true
	a.invalidateAllWindows()
	if !a.runtimeReady {
		diff, kind, err := a.filePreviewGitDiffForServer(sid, info, path)
		apply(diff, kind, err)
		return
	}
	go func() {
		diff, kind, err := a.filePreviewGitDiffForServer(sid, info, path)
		mygo.RunOnMain(func() { apply(diff, kind, err) })
	}()
}
