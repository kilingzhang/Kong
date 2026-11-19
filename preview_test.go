package main

import (
	"kong/internal/testpreview"
	"os"
	"testing"
)

// TestMain defaults headless preview mode unless KONG_LIVE_PREVIEW=1.
// ui.Tester / testpreview instances share process-global mygo/ui glyph atlas and
// painter hooks, so only non-ui.Tester unit tests may call t.Parallel().
func TestMain(m *testing.M) {
	if os.Getenv("CI") == "" && os.Getenv("KONG_LIVE_PREVIEW") != "1" {
		_ = os.Setenv("CI", "true")
	}
	os.Exit(testpreview.Run(m.Run))
}
