package explorer

import (
	"fmt"
	"kong/internal/ui/kit"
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
	if fp == nil || fp.partly() {
		return false
	}
	switch fp.kind {
	case fileKindConfig, fileKindEnv:
		return false
	}
	return fp.textContent != "" || fp.tokenEstimate > 0
}

func (ex *Controller) filePreviewContextText(fp *filePreviewPane) string {
	if fp == nil || fp.path == "" {
		return ""
	}
	text := fp.textContent
	if text == "" {
		return fp.path
	}
	lang := strings.TrimPrefix(strings.ToLower(kit.RemotePathExt(fp.path)), ".")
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

func (ex *Controller) filePreviewCopyContext(c *ui.Context, services ui.Services, fp *filePreviewPane) {
	text := ex.filePreviewContextText(fp)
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

func (ex *Controller) openFilePreviewGitDiff(fp *filePreviewPane) {
	if fp == nil || fp.git.RepoRoot == "" || fp.gitDiffLoading {
		return
	}
	info := fp.git
	path := fp.path
	sid := kit.NormalizeServerID(fp.serverID)
	revision := fp.diffView.revision
	apply := func(diff, kind string, err error) {
		if fp.path != path || kit.NormalizeServerID(fp.serverID) != sid {
			return
		}
		fp.gitDiffLoading = false
		if fp.diffView.revision != revision {
			ex.host.InvalidateAllWindows()
			return
		}
		if err != nil {
			fp.gitDiffErr = err.Error()
			ex.host.QueueToast("error", err.Error(), "")
			ex.host.InvalidateAllWindows()
			return
		}
		fp.gitDiffErr = ""
		if strings.TrimSpace(diff) != "" {
			fp.applyTargetDiff(kit.FilePreviewTarget{
				Path:       path,
				Diff:       diff,
				DiffKind:   kind,
				PreferDiff: true,
			}, true)
			fp.diffView.diffViewMode = true
		} else {
			ex.host.QueueToast("info", ex.host.Msg().GitChangesCleanTitle(), "")
		}
		ex.host.InvalidateAllWindows()
	}
	fp.gitDiffLoading = true
	ex.host.InvalidateAllWindows()
	if !ex.host.RuntimeReady() {
		diff, kind, err := ex.filePreviewGitDiffForServer(sid, info, path)
		apply(diff, kind, err)
		return
	}
	go func() {
		diff, kind, err := ex.filePreviewGitDiffForServer(sid, info, path)
		mygo.RunOnMain(func() { apply(diff, kind, err) })
	}()
}
