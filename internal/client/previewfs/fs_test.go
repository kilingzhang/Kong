package previewfs

import (
	"context"
	"errors"
	"testing"
)

func TestNoopFSAndUnattachedNodeFS(t *testing.T) {
	var noop NoopFS
	if info, err := noop.Stat("/tmp/missing"); err != nil || info.Exists {
		t.Fatalf("unexpected NoopFS.Stat result: %+v err=%v", info, err)
	}
	if entries, err := noop.ReadDir("/tmp"); err != nil || len(entries) != 0 {
		t.Fatalf("unexpected NoopFS.ReadDir result: %+v err=%v", entries, err)
	}
	if raw, err := noop.ReadFile("/tmp/a", 64); err != nil || len(raw) != 0 {
		t.Fatalf("unexpected NoopFS.ReadFile result: %q err=%v", raw, err)
	}

	var detached NodeFS
	if _, err := detached.Stat("/tmp/a"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from detached NodeFS.Stat, got %v", err)
	}
	if _, err := detached.ReadDir("/tmp"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from detached NodeFS.ReadDir, got %v", err)
	}
	if _, err := detached.ReadFile("/tmp/a", 64); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled from detached NodeFS.ReadFile, got %v", err)
	}
}
