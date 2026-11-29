package agentsvc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"kong/internal/agentproto"
	"regexp"
	"strings"
	"time"
	"unicode"
)

const (
	// WorktreeBranchNamingTimeout bounds how long agent turn release waits for AI branch naming.
	WorktreeBranchNamingTimeout = 20 * time.Second
	tempWorktreeBranchPrefix    = "kong/wt-"
)

var (
	branchInvalidCharsRe = regexp.MustCompile(`[^a-zA-Z0-9/._-]+`)
	branchMultiDashRe    = regexp.MustCompile(`-{2,}`)
	branchMultiSlashRe   = regexp.MustCompile(`/{2,}`)
)

// WorktreeBranchTextGenFunc runs a host fast text-generation call returning a raw branch name string.
type WorktreeBranchTextGenFunc func(ctx context.Context, systemPrompt, userPrompt string) (string, error)

// WorktreeBranchNamingInput configures generating a git branch name from the initial user message.
type WorktreeBranchNamingInput struct {
	Mode         string // semantic | static | custom
	Prefix       string
	Instructions string
	Message      string
	Generator    WorktreeBranchTextGenFunc
}

// WorktreeBranchNamingResult holds the generated git branch name.
type WorktreeBranchNamingResult struct {
	Branch       string
	ExactName    bool
	UsedFallback bool
}

// BuildTemporaryWorktreeBranchName allocates a unique temporary branch name while AI naming runs.
func BuildTemporaryWorktreeBranchName(mode, staticPrefix string) string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	tag := hex.EncodeToString(b[:])
	if agentproto.NormalizeBranchNamingMode(mode) == agentproto.BranchNamingStatic {
		return applyStaticBranchPrefix("wt-"+tag, staticPrefix)
	}
	return tempWorktreeBranchPrefix + tag
}

// IsTemporaryWorktreeBranch reports whether branch looks like an auto-generated placeholder branch.
func IsTemporaryWorktreeBranch(branch string) bool {
	trimmed := strings.TrimSpace(branch)
	if strings.HasPrefix(trimmed, tempWorktreeBranchPrefix) {
		return true
	}
	idx := strings.LastIndex(trimmed, "wt-")
	if idx >= 0 && len(trimmed)-(idx+3) == 8 {
		tail := trimmed[idx+3:]
		for _, ch := range tail {
			if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f')) {
				return false
			}
		}
		return true
	}
	return false
}

// SanitizeBranchName converts raw text into a safe, valid Git branch ref segment/path.
func SanitizeBranchName(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.Trim(s, "`\"' ")
	// Keep only first line if a model emitted extra prose.
	if nl := strings.IndexAny(s, "\r\n"); nl >= 0 {
		s = strings.TrimSpace(s[:nl])
	}
	s = strings.ReplaceAll(s, " ", "-")
	s = branchInvalidCharsRe.ReplaceAllString(s, "-")
	s = branchMultiSlashRe.ReplaceAllString(s, "/")
	s = branchMultiDashRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "/.-")
	// Remove disallowed Git ref sequences.
	s = strings.ReplaceAll(s, "..", "-")
	s = strings.ReplaceAll(s, "@{", "-")
	if strings.HasSuffix(s, ".lock") {
		s = strings.TrimSuffix(s, ".lock")
	}
	s = strings.Trim(s, "/.-")
	if len(s) > 64 {
		s = strings.Trim(s[:64], "/.-")
	}
	return s
}

// DeterministicBranchSlug builds a clean kebab-case branch slug from message without an LLM.
func DeterministicBranchSlug(message, fallbackSuffix string) string {
	var words []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			words = append(words, cur.String())
			cur.Reset()
		}
	}
	for _, r := range strings.ToLower(strings.TrimSpace(message)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			cur.WriteRune(r)
		} else if unicode.IsSpace(r) || r == '-' || r == '_' || r == '/' || unicode.IsPunct(r) {
			flush()
			if len(words) >= 6 {
				break
			}
		}
	}
	flush()

	slug := strings.Join(words, "-")
	slug = SanitizeBranchName(slug)
	if len(slug) > 36 {
		slug = strings.Trim(slug[:36], "-.")
	}
	if slug == "" {
		suffix := strings.TrimSpace(fallbackSuffix)
		if suffix == "" {
			var b [4]byte
			_, _ = rand.Read(b[:])
			suffix = hex.EncodeToString(b[:])
		}
		return "task-" + suffix
	}
	return slug
}

func applyStaticBranchPrefix(slug, prefix string) string {
	cleanSlug := strings.TrimLeft(SanitizeBranchName(slug), "/")
	if cleanSlug == "" {
		cleanSlug = "task"
	}
	p := strings.TrimSpace(prefix)
	if p == "" {
		return cleanSlug
	}
	if !strings.HasSuffix(p, "/") && !strings.HasSuffix(p, "-") && !strings.HasSuffix(p, "_") {
		p += "/"
	}
	if strings.HasPrefix(cleanSlug, p) {
		return cleanSlug
	}
	return SanitizeBranchName(p + cleanSlug)
}

func buildBranchNamingPrompt(mode, prefix, instructions string) string {
	switch agentproto.NormalizeBranchNamingMode(mode) {
	case agentproto.BranchNamingStatic:
		return "Generate a short lowercase kebab-case git branch slug (2-5 words, no prefix, no slashes, e.g. add-search-filters) summarizing the user's request. Return only the branch slug."
	case agentproto.BranchNamingCustom:
		base := "Generate a valid git branch name summarizing the user's request. Return only the complete branch name with no quotes or markdown."
		if trimmed := strings.TrimSpace(instructions); trimmed != "" {
			return base + "\n\nFollow these custom instructions:\n" + trimmed
		}
		return base
	default: // semantic
		return "Generate a short lowercase semantic git branch name with a conventional prefix (such as feat/, fix/, refactor/, docs/, chore/, test/), e.g. feat/add-search or fix/login-timeout. Return only the branch name."
	}
}

// GenerateWorktreeBranchName generates a branch name according to Mode/Prefix/Instructions.
// When Generator is nil or fails (or times out), it falls back cleanly to DeterministicBranchSlug.
func GenerateWorktreeBranchName(ctx context.Context, in WorktreeBranchNamingInput) (WorktreeBranchNamingResult, error) {
	mode := agentproto.NormalizeBranchNamingMode(in.Mode)
	if ctx == nil {
		ctx = context.Background()
	}
	genCtx, cancel := context.WithTimeout(ctx, WorktreeBranchNamingTimeout)
	defer cancel()

	var raw string
	var genErr error
	if in.Generator != nil && strings.TrimSpace(in.Message) != "" {
		sysPrompt := buildBranchNamingPrompt(mode, in.Prefix, in.Instructions)
		raw, genErr = in.Generator(genCtx, sysPrompt, strings.TrimSpace(in.Message))
	} else {
		genErr = fmt.Errorf("no fast branch generator available")
	}

	if genErr == nil {
		cleaned := SanitizeBranchName(raw)
		if cleaned != "" {
			switch mode {
			case agentproto.BranchNamingCustom:
				return WorktreeBranchNamingResult{Branch: cleaned, ExactName: true}, nil
			case agentproto.BranchNamingStatic:
				// Strip any accidental leading semantic prefix if model added one.
				if idx := strings.LastIndexByte(cleaned, '/'); idx >= 0 && in.Prefix != "" {
					cleaned = cleaned[idx+1:]
				}
				return WorktreeBranchNamingResult{Branch: applyStaticBranchPrefix(cleaned, in.Prefix)}, nil
			default:
				return WorktreeBranchNamingResult{Branch: strings.ToLower(cleaned)}, nil
			}
		}
	}

	// Deterministic zero-block fallback.
	var b [2]byte
	_, _ = rand.Read(b[:])
	slug := DeterministicBranchSlug(in.Message, hex.EncodeToString(b[:]))
	switch mode {
	case agentproto.BranchNamingStatic:
		return WorktreeBranchNamingResult{
			Branch:       applyStaticBranchPrefix(slug, in.Prefix),
			UsedFallback: true,
		}, nil
	case agentproto.BranchNamingSemantic:
		return WorktreeBranchNamingResult{
			Branch:       "feat/" + slug,
			UsedFallback: true,
		}, nil
	default:
		return WorktreeBranchNamingResult{
			Branch:       slug,
			ExactName:    false,
			UsedFallback: true,
		}, nil
	}
}
