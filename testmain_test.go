package main

import (
	"log"
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	for _, key := range []string{
		"KONG_SERVER_SOCK",
		"KONG_SERVER",
		"ANTHROPIC_AUTH_TOKEN",
		"ANTHROPIC_BASE_URL",
		"CLAUDE_CODE_MODEL_CATALOG",
	} {
		_ = os.Unsetenv(key)
	}
	// Without a state directory the app takes the user's own, so each run of
	// the tests gets one to itself.
	dir, err := os.MkdirTemp("", "kong-test-state-*")
	if err != nil {
		log.Fatal(err)
	}
	_ = os.Setenv("KONG_STATE_DIR", dir)
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
