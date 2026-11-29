//go:build darwin

package remotehost

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"os"
	"strings"
	"testing"
	"time"
)

func TestRemoteHostAppsExcludesServerHelperAndIncludesFinder(t *testing.T) {
	svc, err := New()
	if err != nil {
		t.Skipf("remotehost.New unavailable in this test env: %v", err)
	}
	defer func() { _ = svc.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	apps, err := svc.Apps(ctx)
	if err != nil {
		t.Fatalf("remotehost.Apps failed: %v", err)
	}

	out := make(map[string]AppEntry, len(apps))
	iconCount := 0
	for _, ap := range apps {
		if len(ap.IconPNG) > 0 {
			if _, err := png.Decode(bytes.NewReader(ap.IconPNG)); err != nil {
				t.Fatalf("invalid IconPNG for %s: %v", ap.Name, err)
			}
			iconCount++
		}
		if ap.BundleID != "" {
			out[strings.ToLower(ap.BundleID)] = ap
		}
	}
	if len(apps) > 0 && iconCount == 0 {
		t.Fatalf("expected real macOS app icons from remotehost.Apps, got 0/%d", len(apps))
	}
	if _, forbidden := out["app.kong.server"]; forbidden {
		t.Fatalf("protected Kong Server helper must stay excluded from remotehost.Apps")
	}
	if _, hasFinder := out["com.apple.finder"]; !hasFinder {
		t.Fatalf("expected Finder (com.apple.finder) to be listed in remotehost.Apps")
	}
	if _, err := os.Stat("/Applications/Kong.app"); err == nil {
		kongApp, ok := out["app.kong"]
		if !ok {
			t.Fatalf("expected /Applications/Kong.app (app.kong) to be listed in remotehost.Apps, got keys count=%d", len(out))
		}
		if len(kongApp.IconPNG) == 0 {
			t.Fatalf("expected Kong.app to include a real IconPNG")
		}
	}
}

func TestRemoteHostSetStateDirAndDefaultZoom(t *testing.T) {
	svc, err := New()
	if err != nil {
		t.Skipf("remotehost.New unavailable in this test env: %v", err)
	}
	defer func() { _ = svc.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := svc.SetStateDir(ctx, t.TempDir()); err != nil {
		t.Fatalf("SetStateDir failed: %v", err)
	}
	if _, err := svc.Windows(ctx); err != nil && !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("Windows after SetStateDir failed: %v", err)
	}
	if err := svc.WindowAction(ctx, 0, 0, "set_default_zoom:3"); err != nil {
		t.Fatalf("set_default_zoom:3 failed: %v", err)
	}
	if err := svc.WindowAction(ctx, 0, 0, "set_default_zoom:2"); err != nil {
		t.Fatalf("set_default_zoom:2 restore failed: %v", err)
	}
}
