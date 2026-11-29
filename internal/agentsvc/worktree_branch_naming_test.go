//go:build !ios && !android

package agentsvc

import (
	"context"
	"errors"
	"kong/internal/agentproto"
	"strings"
	"testing"
)

func TestBranchNamingModesAndDeterministicFallback(t *testing.T) {
	// Deterministic slug works for English and CJK / symbols and produces valid git branch names.
	slug := DeterministicBranchSlug("Fix OAuth token refresh loop on Safari!", "ab12cd34")
	if !strings.HasPrefix(slug, "fix-oauth-token-refresh") || strings.ContainsAny(slug, " !?") {
		t.Fatalf("unexpected slug: %q", slug)
	}
	cjkSlug := DeterministicBranchSlug("修复登录超时问题", "ab12cd34")
	if cjkSlug == "" || strings.Contains(cjkSlug, " ") {
		t.Fatalf("unexpected CJK fallback slug: %q", cjkSlug)
	}

	// Static mode applies configured prefix.
	res, err := GenerateWorktreeBranchName(context.Background(), WorktreeBranchNamingInput{
		Mode:    agentproto.BranchNamingStatic,
		Prefix:  "kong/",
		Message: "Add search filters to sidebar",
		Generator: func(ctx context.Context, systemPrompt, userPrompt string) (string, error) {
			return "add-search-filters", nil
		},
	})
	if err != nil {
		t.Fatalf("static mode: %v", err)
	}
	if res.Branch != "kong/add-search-filters" || res.ExactName {
		t.Fatalf("static result=%+v, want kong/add-search-filters", res)
	}

	// Semantic mode keeps model semantic prefix.
	res, err = GenerateWorktreeBranchName(context.Background(), WorktreeBranchNamingInput{
		Mode:    agentproto.BranchNamingSemantic,
		Message: "Fix login timeout when offline",
		Generator: func(ctx context.Context, systemPrompt, userPrompt string) (string, error) {
			return "fix/login-timeout", nil
		},
	})
	if err != nil || res.Branch != "fix/login-timeout" {
		t.Fatalf("semantic result=(%+v, %v), want fix/login-timeout", res, err)
	}

	// Custom mode returns exact name and sets ExactName=true.
	res, err = GenerateWorktreeBranchName(context.Background(), WorktreeBranchNamingInput{
		Mode:         agentproto.BranchNamingCustom,
		Instructions: "Prefix with alice/JIRA-123-",
		Message:      "Update billing retries",
		Generator: func(ctx context.Context, systemPrompt, userPrompt string) (string, error) {
			if !strings.Contains(systemPrompt, "Prefix with alice/JIRA-123-") {
				t.Errorf("custom instructions missing from prompt: %q", systemPrompt)
			}
			return "alice/JIRA-123-billing-retries", nil
		},
	})
	if err != nil || res.Branch != "alice/JIRA-123-billing-retries" || !res.ExactName {
		t.Fatalf("custom result=(%+v, %v)", res, err)
	}

	// When host fast generator is unavailable or fails, falls back gracefully to deterministic slug.
	res, err = GenerateWorktreeBranchName(context.Background(), WorktreeBranchNamingInput{
		Mode:    agentproto.BranchNamingStatic,
		Prefix:  "dev/",
		Message: "Refactor git status polling",
		Generator: func(ctx context.Context, systemPrompt, userPrompt string) (string, error) {
			return "", errors.New("provider unavailable")
		},
	})
	if err != nil {
		t.Fatalf("expected deterministic fallback without error, got %v", err)
	}
	if !strings.HasPrefix(res.Branch, "dev/refactor-git-status") || !res.UsedFallback {
		t.Fatalf("unexpected fallback result: %+v", res)
	}
}
