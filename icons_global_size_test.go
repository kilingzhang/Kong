package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestIconsDrawAtOneGlobalSize guards the app-wide icon standard: every
// functional icon draws through IconRef.StandardView, which uses UIIconSize
// (16 DIP) with natural optical sizing, so the sidebar footer's appearance,
// creation, and settings glyphs match every other surface. internal/ui/kit/icons.go
// is exempt because it defines those methods and the terminal tab badge's
// glyph, which is etched into its fixed plate rather than standing alone.
func TestIconsDrawAtOneGlobalSize(t *testing.T) {
	literal := regexp.MustCompile(`\.(?:view|View|naturalView|NaturalView)\((?:c|ctx), [0-9]`)
	natural := regexp.MustCompile(`\.(?:naturalView|NaturalView)\(`)

	var files []string
	if entries, err := os.ReadDir("."); err != nil {
		t.Fatal(err)
	} else {
		for _, entry := range entries {
			name := entry.Name()
			if !entry.IsDir() && strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go") {
				files = append(files, name)
			}
		}
	}
	if _, err := os.Stat("internal/ui"); err == nil {
		if err := filepath.WalkDir("internal/ui", func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel := filepath.ToSlash(path)
			if d.IsDir() || !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") || rel == "internal/ui/kit/icons.go" {
				return nil
			}
			files = append(files, rel)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	standardCalls := 0
	for _, rel := range files {
		data, err := os.ReadFile(rel)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(data), "\n") {
			if literal.MatchString(line) {
				t.Errorf("%s:%d draws an icon at a literal size; use StandardView so every icon shares UIIconSize:\n  %s", rel, i+1, strings.TrimSpace(line))
			}
			if natural.MatchString(line) {
				t.Errorf("%s:%d bypasses the standard with NaturalView; use StandardView:\n  %s", rel, i+1, strings.TrimSpace(line))
			}
			if strings.Contains(line, ".StandardView(") {
				standardCalls++
			}
		}
	}
	if standardCalls == 0 {
		t.Fatal("no StandardView icon draws found; the global icon standard is not wired")
	}
}

// TestSidebarFooterIconsKeepStandardSize pins the reference cluster the
// app-wide icon standard is defined by: the appearance, creation, and
// settings glyphs all draw at uiIconSize with natural optical balance.
func TestSidebarFooterIconsKeepStandardSize(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.prefs.Interface.Scheme = 2
	a.prefs.Interface.Material = 0
	a.material = 0
	a.setTestAgentService(h.svc)
	a.chatCtrl().State.ProviderStat.DaemonLoaded = true

	tt := newTester(t, a)
	tt.SetSize(1024, 680)
	tt.SetScale(2)
	tt.SetVibrancy(true)
	tt.Frame()

	img := tt.Image()
	labels := []string{"Toggle Appearance", "Open Usage", "Open Settings"}
	heights := make([]int, 0, len(labels))
	for _, label := range labels {
		m := mustMeasureAction(t, tt.AccessAll(), img, label, 2, -1)
		t.Logf("%-20s ink=%dx%d px (%.1fx%.1f DIP)", label, m.inkW, m.inkH, float64(m.inkW)/2, float64(m.inkH)/2)
		if m.inkH < 16 || m.inkH > 30 {
			t.Fatalf("%q ink height %d px, want [16, 30] px at 2x", label, m.inkH)
		}
		heights = append(heights, m.inkH)
	}
	minH, maxH := heights[0], heights[0]
	for _, v := range heights[1:] {
		minH = min(minH, v)
		maxH = max(maxH, v)
	}
	if maxH-minH > 8 {
		t.Fatalf("footer glyph heights %v vary by %d px, want <= 8", heights, maxH-minH)
	}
}
