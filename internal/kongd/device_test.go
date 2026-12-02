//go:build !ios && !android

package kongd

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"kong/internal/agentproto"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/daemonctl"
	"kong/internal/kongproto"
)

func makeKongdTestPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 24))
	img.Set(1, 1, color.RGBA{R: 0x22, G: 0xaa, B: 0x66, A: 0xff})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestDeviceHubProxyTicketAuthAllowlistAndMJPEG(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/vendor/serve-sim/stream.mjpeg":
			// Emit one MJPEG frame and pause so the proxy's 100ms still-frame repeater re-emits it.
			w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary=frame")
			flusher, _ := w.(http.Flusher)
			_, _ = w.Write([]byte("--frame\r\nContent-Type: image/jpeg\r\nContent-Length: 4\r\n\r\nJPEG\r\n"))
			if flusher != nil {
				flusher.Flush()
			}
			select {
			case <-r.Context().Done():
			case <-time.After(600 * time.Millisecond):
			}
		default:
			_, _ = w.Write([]byte("SHOULD-BE-BLOCKED"))
		}
	}))
	t.Cleanup(upstream.Close)

	srv, err := NewServer(daemonctl.Config{StateDir: t.TempDir(), DisableMCPHTTP: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)

	ticket := srv.transports.deviceTickets.issue().Ticket

	// 1. Missing ticket on allowlisted path -> 401
	req := httptest.NewRequest(http.MethodGet, "/api/device-hub/vendor/serve-sim/api/screenshot?device=SIM-1", nil)
	rec := httptest.NewRecorder()
	srv.handleDeviceHubHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without ticket, got %d", rec.Code)
	}

	// 2. Non-allowlisted path even with valid ticket -> 404 (not allowed)
	req = httptest.NewRequest(http.MethodGet, "/api/device-hub/api/internal-secret?kong_device_ticket="+ticket, nil)
	rec = httptest.NewRecorder()
	srv.handleDeviceHubHTTP(rec, req)
	if rec.Code != http.StatusNotFound && rec.Code != http.StatusForbidden {
		t.Fatalf("expected 404/403 for non-allowlisted path, got %d", rec.Code)
	}

	// 3. Direct proxyMJPEGWithStillRepeat test verifies 100ms still-frame repeat
	upURL, err := url.Parse(upstream.URL)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 340*time.Millisecond)
	defer cancel()
	mjpegReq := httptest.NewRequest(http.MethodGet, "/api/device-hub/vendor/serve-sim/stream.mjpeg", nil).WithContext(ctx)
	mjpegRec := httptest.NewRecorder()
	proxyMJPEGWithStillRepeat(mjpegRec, mjpegReq, upURL, "/vendor/serve-sim/stream.mjpeg", "")
	body := mjpegRec.Body.String()
	if count := strings.Count(body, "JPEG"); count < 2 {
		t.Fatalf("expected MJPEG still-frame repeater to re-emit frame at least twice, got %d copies in %q", count, body)
	}
}

func TestDeviceMCPToolsAndLazyHTTPZeroToolsInvariant(t *testing.T) {
	srv, err := NewServer(daemonctl.Config{StateDir: t.TempDir(), DisableMCPHTTP: true}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Shutdown)

	project, _, err := srv.agent.AddProject("DevProject", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := srv.agent.CreateSessionWithOptions(agentproto.CreateSessionOptions{
		ProjectID: project.ID,
		Engine:    agentproto.EngineCodex,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. With DeviceEligible=false and LazyHTTP=true, root session exposes no device_* tools,
	// and an ineligible hidden subagent exposes zero tools and binds zero HTTP sockets.
	gw, err := ctrlmcp.NewGateway(ctrlmcp.Options{
		LazyHTTP:       true,
		DeviceEligible: func(*agentproto.Session) bool { return false },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = gw.Close() })
	for _, td := range gw.VisibleTools(&sess) {
		if strings.HasPrefix(td.Name, "device_") {
			t.Fatalf("expected no device_* MCP tools when device access is disabled, got %q", td.Name)
		}
	}
	hiddenSess := agentproto.Session{
		ID:      "sess-hidden-sub",
		Lineage: agentproto.SessionLineage{Kind: "subagent", ParentSessionID: sess.ID},
	}
	if tools := gw.VisibleTools(&hiddenSess); len(tools) != 0 {
		t.Fatalf("expected zero MCP tools for ineligible hidden subagent, got %+v", tools)
	}
	endpoint, _, err := gw.AttachSession(&hiddenSess)
	if err != nil {
		t.Fatalf("AttachSession failed: %v", err)
	}
	if endpoint != "" {
		t.Fatalf("expected LazyHTTP to skip binding socket when no tools are visible, got endpoint %q", endpoint)
	}

	// 2. Enable device eligibility -> 4 device tools appear and device_screenshot returns MCP [image, text] content blocks!
	pngBytes := makeKongdTestPNG(t)
	b64PNG := base64.StdEncoding.EncodeToString(pngBytes)
	gw.SetDeviceEligible(func(*agentproto.Session) bool { return true })
	if err := gw.SetToolHandler(ctrlmcp.ToolDeviceScreenshot, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		raw, _ := json.Marshal(kongproto.ScreenshotOutput{
			Device:   kongproto.DeviceSummary{HostID: "local", ID: "SIM-1", Platform: kongproto.PlatformIOS, Name: "iPhone 18"},
			MimeType: "image/png",
			Data:     b64PNG,
			Width:    16,
			Height:   24,
		})
		return raw, nil
	}); err != nil {
		t.Fatalf("SetToolHandler failed: %v", err)
	}
	vis := gw.VisibleTools(&sess)
	deviceCount := 0
	for _, td := range vis {
		if strings.HasPrefix(td.Name, "device_") {
			deviceCount++
		}
	}
	if deviceCount != 4 {
		t.Fatalf("expected 4 device_* tools when DeviceEligible=true, got %d (%+v)", deviceCount, vis)
	}
	subDeviceCount := 0
	for _, td := range gw.VisibleTools(&hiddenSess) {
		if strings.HasPrefix(td.Name, "device_") {
			subDeviceCount++
		}
	}
	if subDeviceCount != 4 {
		t.Fatalf("expected 4 device_* tools on subagent when DeviceEligible=true, got %d", subDeviceCount)
	}
	sidechatSess := agentproto.Session{
		ID:      "sess-sidechat-dev",
		Lineage: agentproto.SessionLineage{Kind: agentproto.LineageKindSideChatFleeting, ParentSessionID: sess.ID},
	}
	for _, td := range gw.VisibleTools(&sidechatSess) {
		if strings.HasPrefix(td.Name, "device_") {
			t.Fatalf("expected no device_* tools on fleeting sidechat, got %q", td.Name)
		}
	}

	endpoint, token, err := gw.AttachSession(&sess)
	if err != nil || endpoint == "" || token == "" {
		t.Fatalf("AttachSession with device tools enabled failed: endpoint=%q err=%v", endpoint, err)
	}

	rpcBody := `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"device_screenshot","arguments":{"device_id":"SIM-1"}}}`
	httpReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, endpoint, strings.NewReader(rpcBody))
	httpReq.Header.Set("Authorization", "Bearer "+token)
	httpReq.Header.Set("Content-Type", "application/json")
	httpResp, err := http.DefaultClient.Do(httpReq)
	if err != nil {
		t.Fatalf("MCP HTTP tools/call failed: %v", err)
	}
	defer httpResp.Body.Close()
	var mcpResp struct {
		Result struct {
			Content []struct {
				Type     string `json:"type"`
				Text     string `json:"text"`
				Data     string `json:"data"`
				MimeType string `json:"mimeType"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	if err := json.NewDecoder(httpResp.Body).Decode(&mcpResp); err != nil {
		t.Fatalf("decode MCP response: %v", err)
	}
	if mcpResp.Result.IsError || len(mcpResp.Result.Content) != 2 ||
		mcpResp.Result.Content[0].Type != "image" ||
		mcpResp.Result.Content[0].MimeType != "image/png" ||
		mcpResp.Result.Content[0].Data != b64PNG ||
		mcpResp.Result.Content[1].Type != "text" {
		t.Fatalf("expected [image, text] MCP blocks for device_screenshot, got %+v", mcpResp.Result)
	}

	// 3. Verify device.state RPC method via dispatchMethod reports disabled zero-footprint default state.
	raw, apiErr := srv.dispatchMethod(t.Context(), nil, kongproto.Principal{Kind: "internal", Transport: "internal"}, "device.state", nil)
	if apiErr != nil {
		t.Fatalf("device.state RPC error: %+v", apiErr)
	}
	var st kongproto.ServiceState
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatalf("unmarshal device.state: %v", err)
	}
	if st.HostStatus != kongproto.HostStatusDisabled || st.HubBasePath != kongproto.HubRoutePrefix {
		t.Fatalf("unexpected initial device.state: %+v", st)
	}
}
