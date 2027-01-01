package servercli

import (
	"context"
	"testing"
)

// TestAServerQuitByTheSystemStartsAgain ends with 0, which launchd leaves
// alone, only where the user or Kong itself ended the server.
func TestAServerQuitByTheSystemStartsAgain(t *testing.T) {
	running := context.Background()
	ended, cancel := context.WithCancel(running)
	cancel()
	for _, c := range []struct {
		name  string
		ctx   context.Context
		asked bool
		want  int
	}{
		{"quit by the system", running, false, exitRestart},
		{"quit from its menu", running, true, 0},
		{"ended by Kong", ended, false, 0},
	} {
		if got := exitCodeAfterUI(c.ctx, c.asked); got != c.want {
			t.Errorf("%s: ends with %d, not %d", c.name, got, c.want)
		}
	}
}
