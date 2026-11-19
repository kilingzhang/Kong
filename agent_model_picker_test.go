package main

import (
	"fmt"
	"image"
	"math"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
)

func TestAgentModelPickerStarStaysClearOfScrollbar(t *testing.T) {
	h := newAgentTestHarness(t, nil)
	a := newApp()
	a.prefs.Interface.Language = "en"
	a.motion = int(motionOff)
	a.setTestAgentService(h.svc)
	a.agent.daemonLoaded = true
	models := make([]agentsvc.ModelOption, 0, 12)
	for i := 1; i <= 12; i++ {
		models = append(models, agentsvc.ModelOption{
			Model:                  fmt.Sprintf("model-%02d", i),
			DisplayName:            fmt.Sprintf("Model %02d", i),
			IsDefault:              i == 1,
			DefaultReasoningEffort: "medium",
			SupportedEfforts:       []string{"low", "medium", "high"},
		})
	}
	a.agent.daemon = agentsvc.DaemonStatus{
		Running:   true,
		CodexPath: "/usr/local/bin/codex",
		Models:    models,
	}

	if _, snap, err := h.svc.AddProject("Model Picker", h.repoDir); err != nil {
		t.Fatal(err)
	} else {
		a.applyAgentIndex(snap)
	}

	tt := newTester(t, a)
	tt.SetDark(true)
	tt.SetVibrancy(false)
	tt.Frame()

	click(t, tt, "Default Model · Medium")
	drill, ok := tt.AccessByRole(ui.RoleButton, "Default Model")
	if !ok {
		t.Fatal("missing model drill-down button")
	}
	tt.ClickAt(drill.Bounds.X+drill.Bounds.W/2, drill.Bounds.Y+drill.Bounds.H/2)
	tt.Frame()
	click(t, tt, a.msg().AgentModelShowMore()+" ›")

	if _, ok := tt.AccessByRole(ui.RoleOption, "Model 10"); !ok {
		t.Fatalf("expected Model 10 in the expanded list, texts=%v", tt.Texts())
	}
	visibleOpt, ok := tt.AccessByRole(ui.RoleOption, "Model 02")
	if !ok {
		t.Fatalf("expected visible Model 02 in the expanded list, texts=%v", tt.Texts())
	}
	optMidX := visibleOpt.Bounds.X + visibleOpt.Bounds.W/2
	optMidY := visibleOpt.Bounds.Y + visibleOpt.Bounds.H/2
	var scrollArea ui.AccessInfo
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleScroll &&
			info.Bounds.X <= optMidX && optMidX <= info.Bounds.X+info.Bounds.W &&
			info.Bounds.Y <= optMidY && optMidY <= info.Bounds.Y+info.Bounds.H {
			if scrollArea.Role != ui.RoleScroll || info.Bounds.W < scrollArea.Bounds.W {
				scrollArea = info
			}
		}
	}
	if scrollArea.Role != ui.RoleScroll {
		t.Fatal("missing model list scroll area")
	}
	tt.Scroll(scrollArea.Bounds.X+scrollArea.Bounds.W/2, scrollArea.Bounds.Y+scrollArea.Bounds.H/2, 0, 1000)
	tt.Advance(500 * time.Millisecond)
	tt.Frame()

	lessLbl := "‹ " + a.msg().AgentModelShowLess()
	lessBtn, ok := tt.AccessByRole(ui.RoleButton, lessLbl)
	if !ok {
		t.Fatalf("missing centered show-less label, texts=%v", tt.Texts())
	}
	textCenter, ok := inkCenterX(tt.Image(), lessBtn.Bounds)
	if !ok {
		t.Fatal("missing show-less text pixels")
	}
	listCenter := scrollArea.Bounds.X + scrollArea.Bounds.W/2
	if math.Abs(float64(textCenter-listCenter)) > 0.5 {
		t.Fatalf("show-less label is not horizontally centered: label center %v, list center %v", textCenter, listCenter)
	}

	opt, ok := tt.AccessByRole(ui.RoleOption, "Model 10")
	if !ok {
		t.Fatalf("expected Model 10 after scrolling to the list end, texts=%v", tt.Texts())
	}
	star, ok := starButtonAtY(tt.AccessAll(), a.msg().AgentModelFavoriteAdd(), opt.Bounds.Y+opt.Bounds.H/2)
	if !ok {
		t.Fatalf("expected a star button aligned with Model 10 at %v", opt.Bounds)
	}
	beforeY := star.Bounds.Y

	// Hover first so the overlay scrollbar is shown, as it is when the
	// pointer reaches the star. The right edge of the star must still take
	// the click rather than page the list.
	tt.Move(star.Bounds.X+star.Bounds.W-2, star.Bounds.Y+star.Bounds.H/2)
	tt.Frame()
	tt.ClickAt(star.Bounds.X+star.Bounds.W-2, star.Bounds.Y+star.Bounds.H/2)
	tt.Frame()

	if !a.isFavoriteModel("model-10") {
		t.Fatalf("expected clicking the star's right edge to favorite Model 10, favorites=%v", a.prefs.Interface.FavoriteModels)
	}
	opt, ok = tt.AccessByRole(ui.RoleOption, "Model 10")
	if !ok {
		t.Fatalf("expected Model 10 to stay in the list after starring, texts=%v", tt.Texts())
	}
	star, ok = starButtonAtY(tt.AccessAll(), a.msg().AgentModelFavoriteRemove(), opt.Bounds.Y+opt.Bounds.H/2)
	if !ok {
		t.Fatalf("expected the filled star aligned with Model 10 at %v", opt.Bounds)
	}
	if math.Abs(float64(star.Bounds.Y-beforeY)) > 0.5 {
		t.Fatalf("star jumped after the click: y %v -> %v", beforeY, star.Bounds.Y)
	}
}

func starButtonAtY(all []ui.AccessInfo, label string, y float32) (ui.AccessInfo, bool) {
	for _, info := range all {
		if info.Role != ui.RoleButton || info.Name != label {
			continue
		}
		if math.Abs(float64(info.Bounds.Y+info.Bounds.H/2-y)) <= 1 {
			return info, true
		}
	}
	return ui.AccessInfo{}, false
}

func inkCenterX(img *image.RGBA, r ui.Rect) (float32, bool) {
	if img == nil {
		return 0, false
	}
	bg := img.RGBAAt(int(r.X)+3, int(r.Y)+3)
	minX, maxX := float64(r.X+r.W), float64(r.X)
	for y := int(r.Y) + 6; y < int(r.Y+r.H)-6; y++ {
		for x := int(r.X) + 12; x < int(r.X+r.W)-12; x++ {
			c := img.RGBAAt(x, y)
			delta := pixelDelta(int(c.R)-int(bg.R)) + pixelDelta(int(c.G)-int(bg.G)) + pixelDelta(int(c.B)-int(bg.B))
			if delta < 60 {
				continue
			}
			minX = math.Min(minX, float64(x))
			maxX = math.Max(maxX, float64(x))
		}
	}
	if minX > maxX {
		return 0, false
	}
	return float32((minX + maxX) / 2), true
}

func pixelDelta(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
