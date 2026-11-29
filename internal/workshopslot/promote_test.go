package workshopslot

import (
	"strings"
	"testing"
)

func TestFilteredHostEnvStripsAutomation(t *testing.T) {
	t.Setenv("MYGO_AUTOMATION", "/tmp/parent-automation.sock")
	t.Setenv("MYGO_AUTOMATION_SESSION", "default")
	env := filteredHostEnv("/tmp/sd", "/tmp/prefs.json", nil)
	for _, entry := range env {
		if strings.HasPrefix(entry, "MYGO_AUTOMATION=") || strings.HasPrefix(entry, "MYGO_AUTOMATION_SESSION=") {
			t.Fatalf("filteredHostEnv must strip MYGO_AUTOMATION vars, got %q", entry)
		}
	}
}
