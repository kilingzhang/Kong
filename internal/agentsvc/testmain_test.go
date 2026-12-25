//go:build !ios && !android

package agentsvc

import (
	"os"
	"testing"

	"kong/internal/codehost/testcodehost"
)

func TestMain(m *testing.M) {
	for _, key := range []string{
		"KONG_SERVER_SOCK",
		"KONG_SERVER",
		"KONG_STATE_DIR",
		"ANTHROPIC_AUTH_TOKEN",
		"ANTHROPIC_BASE_URL",
		"CLAUDE_CODE_MODEL_CATALOG",
	} {
		_ = os.Unsetenv(key)
	}
	undo := testcodehost.None()
	code := m.Run()
	undo()
	os.Exit(code)
}
