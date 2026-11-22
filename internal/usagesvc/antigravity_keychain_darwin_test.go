//go:build darwin

package usagesvc

import (
	"context"
	"testing"
)

func TestFindGenericPasswordNonInteractiveMissingItemDoesNotPrompt(t *testing.T) {
	got, err := findGenericPasswordNonInteractive(
		context.Background(),
		"kong-nonexistent-service-test-2026",
		"kong-nonexistent-account-test-2026",
	)
	if err != nil {
		t.Fatalf("unexpected error for missing item: %v", err)
	}
	if got != "" {
		t.Fatalf("expected empty password for missing item, got %q", got)
	}
}
