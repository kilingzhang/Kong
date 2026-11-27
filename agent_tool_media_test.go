package main

import (
	"image/color"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"kong/internal/agentsvc"
)

func TestAgentToolFileResultPreviews(t *testing.T) {
	for _, tc := range []struct {
		name  string
		kind  string
		video bool
	}{
		{name: "screenshot with spaces.png", kind: "command"},
		{name: "demo.mp4", kind: "mcp_tool", video: true},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			if tc.video && runtime.GOOS != "darwin" {
				t.Skip("video posters use AVFoundation")
			}
			_, a, tt, project, session, _ := newM2AppHarness(t, nil)
			path := filepath.Join(project.RootPath, tc.name)
			data := makeM2TestPNG(320, 180, color.RGBA{R: 75, G: 123, B: 210, A: 255})
			if tc.video {
				var err error
				data, err = os.ReadFile("resources/preview-demos/demo.mp4")
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(path, data, 0o600); err != nil {
				t.Fatal(err)
			}
			item := &agentRenderItem{ID: "media-result", TurnID: "turn-m2-1", Kind: tc.kind, Completed: true, Status: "completed"}
			if tc.video {
				item.ToolName = "render_video"
				item.Media = []agentsvc.MediaInput{{Kind: agentsvc.MediaKindFile, Path: path, Name: tc.name}}
			} else {
				item.Command = "render-screenshot"
				item.Output = path
			}
			sv := a.agent.ensureSessionView(session.ID)
			sv.items = append(sv.items, item)
			sv.contentSeq++
			tt.Frame()
			label := a.msg().AgentPreviewFileTooltip(tc.name)
			if tc.video {
				label = a.msg().FilePreviewVideoPlay() + ": " + tc.name
			}
			if _, ok := tt.AccessByRole(ui.RoleButton, label); ok {
				t.Fatal("media preview appeared in a collapsed tool result")
			}
			click(t, tt, agentToolStepLabel(a.msg(), project.RootPath, item))
			tt.Frame()

			saveMMRenderSnapshot(t, tt, "tool_media_"+tc.kind+".png")
			preview, ok := tt.AccessByRole(ui.RoleButton, label)
			if !ok || preview.Bounds.W < 100 || preview.Bounds.H < 60 {
				t.Fatalf("expected a thumbnail showing the media, got %+v, texts=%v", preview, tt.Texts())
			}
			render := tt.Image()
			var coloredPixels int
			for y := int(preview.Bounds.Y) + 6; y < int(preview.Bounds.Y)+90; y++ {
				for x := int(preview.Bounds.X) + 4; x < int(preview.Bounds.X+preview.Bounds.W)-4; x++ {
					r, g, b, _ := render.At(x, y).RGBA()
					if (tc.video && (r > 0xf000 && g < 0x3000 || g > 0xf000 && r < 0x3000)) ||
						(!tc.video && r>>8 == 75 && g>>8 == 123 && b>>8 == 210) {
						coloredPixels++
					}
				}
			}
			if coloredPixels < 200 {
				t.Fatalf("expected decoded media pixels inside the thumbnail at %+v, got %d", preview.Bounds, coloredPixels)
			}
			click(t, tt, label)
			tt.Frame()
			if tc.video {
				if !a.agent.mediaModals.videoPreview.open || a.agent.mediaModals.videoPreview.path != path {
					t.Fatal("video poster did not open the in-app player")
				}
			} else if !a.agent.mediaModals.imagePreview.open || a.agent.mediaModals.imagePreview.label != tc.name {
				t.Fatal("image thumbnail did not open the in-app image preview")
			}
		})
	}
}

func TestAgentViewedImageThumbnailSurvivesOriginalCleanup(t *testing.T) {
	_, a, tt, project, session, _ := newM2AppHarness(t, nil)
	const name = "temporary-screenshot.png"
	path := filepath.Join(project.RootPath, name)
	if err := os.WriteFile(path, makeM2TestPNG(300, 200, color.RGBA{R: 125, G: 80, B: 190, A: 255}), 0o600); err != nil {
		t.Fatal(err)
	}
	sv := a.agent.ensureSessionView(session.ID)
	sv.items = append(sv.items, &agentRenderItem{
		ID: "viewed-image", TurnID: "turn-m2-1", Kind: "image_view", Query: path, Status: "completed", Completed: true,
	})
	sv.contentSeq++
	tt.Frame()
	preview := a.msg().AgentPreviewFileTooltip(name)
	if _, ok := tt.AccessByRole(ui.RoleButton, preview); !ok {
		t.Fatal("expected a thumbnail while the source file exists")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	click(t, tt, preview)
	if !a.agent.mediaModals.imagePreview.open || a.agent.mediaModals.imagePreview.width != 300 {
		t.Fatal("expected the full image from the preview after the source file was cleaned up")
	}
}

func TestAgentToolVideoPosterReadsHTTPFile(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("video posters use AVFoundation or Media Foundation")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, "resources/preview-demos/demo.mp4")
	}))
	defer server.Close()
	src := loadAgentToolVideoPoster(server.URL + "/demo.mp4")
	w, h := ui.ImageSize(src)
	if w <= 0 || h <= 0 {
		t.Fatalf("expected a usable poster decoded from an HTTP media source, got %.0f×%.0f", w, h)
	}
}

func TestAgentToolAudioFileResultOpensPlayer(t *testing.T) {
	_, a, tt, project, session, _ := newM2AppHarness(t, nil)
	const name = "voice note.wav"
	path := filepath.Join(project.RootPath, name)
	if err := os.WriteFile(path, makeM2TestWAV(600), 0o600); err != nil {
		t.Fatal(err)
	}
	item := &agentRenderItem{
		ID: "audio-result", TurnID: "turn-m2-1", Kind: "mcp_tool", ToolName: "render_audio",
		Output: "file://" + strings.ReplaceAll(path, " ", "%20"), Status: "completed", Completed: true,
	}
	sv := a.agent.ensureSessionView(session.ID)
	sv.items = append(sv.items, item)
	sv.contentSeq++
	tt.Frame()
	click(t, tt, agentToolStepLabel(a.msg(), project.RootPath, item))
	click(t, tt, a.msg().AgentAudioPlay()+": "+name)
	if fp := waitForFilePreviewPath(t, a, tt, path); fp.kind != fileKindAudio {
		t.Fatalf("expected an audio preview, got %v", fp.kind)
	}
}
