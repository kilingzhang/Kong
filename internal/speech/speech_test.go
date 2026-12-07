package speech

import (
	"strings"
	"testing"
)

func TestSpeechServiceLifecycle(t *testing.T) {
	svc, err := NewService()
	if err != nil {
		// Test runners such as CI do not build native modules.
		if msg := err.Error(); strings.Contains(msg, "is not built") || strings.Contains(msg, "has no build for") {
			t.Skipf("speech native module not built: %v", err)
		}
		t.Fatalf("NewService: %v", err)
	}
	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}
