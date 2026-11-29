//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"strings"

	"kong/internal/agentsvc"
	"kong/internal/agentsvc/ctrlmcp"
	"kong/internal/devicesvc"
	"kong/internal/kongproto"
)

func (s *Server) registerDeviceMethods() {
	if s.devices == nil {
		return
	}

	s.RegisterMethod("device.state", "Return current mobile simulator/emulator device service state", false, func(_ context.Context, _ kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
		return s.devices.State(), nil
	})

	s.RegisterMethod("device.configure", "Configure device hub, agent device access, and onboarding completion", true, func(ctx context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		var in devicesvc.ConfigureInput
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, &kongproto.APIError{Code: "bad_request", Message: "invalid device.configure payload: " + err.Error()}
			}
		}
		st, err := s.devices.Configure(ctx, in)
		if err != nil {
			return nil, &kongproto.APIError{Code: "device_error", Message: err.Error()}
		}
		if s.sched != nil && s.sched.Gateway != nil {
			s.sched.Gateway.SetDeviceEligible(func(sess *agentsvc.Session) bool {
				return s.devices != nil && s.devices.AgentAccessEnabled()
			})
		}
		return st, nil
	})

	s.RegisterMethod("device.list", "Refresh device list, inspect tool versions, update a tool, or retry a host", false, func(ctx context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		var in devicesvc.ListInput
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &in); err != nil {
				return nil, &kongproto.APIError{Code: "bad_request", Message: "invalid device.list payload: " + err.Error()}
			}
		}
		st, err := s.devices.List(ctx, in)
		if err != nil {
			return nil, &kongproto.APIError{Code: "device_error", Message: err.Error()}
		}
		return st, nil
	})

	s.RegisterMethod("device.open", "Boot/attach a simulator or emulator and open a device session for a thread", false, func(ctx context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		var in devicesvc.OpenInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, &kongproto.APIError{Code: "bad_request", Message: "invalid device.open payload: " + err.Error()}
		}
		if strings.TrimSpace(in.DeviceID) == "" || strings.TrimSpace(string(in.Platform)) == "" {
			return nil, &kongproto.APIError{Code: "bad_request", Message: "deviceId and platform are required"}
		}
		sess, err := s.devices.Open(ctx, in)
		if err != nil {
			return nil, &kongproto.APIError{Code: "device_error", Message: err.Error()}
		}
		return sess, nil
	})

	s.RegisterMethod("device.close", "Close one or all device sessions for a thread (optionally shutting down)", false, func(ctx context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		var in devicesvc.CloseInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, &kongproto.APIError{Code: "bad_request", Message: "invalid device.close payload: " + err.Error()}
		}
		if err := s.devices.Close(ctx, in); err != nil {
			return nil, &kongproto.APIError{Code: "device_error", Message: err.Error()}
		}
		return map[string]any{"ok": true}, nil
	})

	s.RegisterMethod("device.shutdown", "Shut down a running simulator or emulator", false, func(ctx context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		var in devicesvc.ShutdownInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, &kongproto.APIError{Code: "bad_request", Message: "invalid device.shutdown payload: " + err.Error()}
		}
		if err := s.devices.Shutdown(ctx, in); err != nil {
			return nil, &kongproto.APIError{Code: "device_error", Message: err.Error()}
		}
		return map[string]any{"ok": true}, nil
	})

	s.RegisterMethod("device.detail", "Read live device settings and foreground app", false, func(ctx context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		var in devicesvc.DetailInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, &kongproto.APIError{Code: "bad_request", Message: "invalid device.detail payload: " + err.Error()}
		}
		out, err := s.devices.Detail(ctx, in)
		if err != nil {
			return nil, &kongproto.APIError{Code: "device_error", Message: err.Error()}
		}
		return out, nil
	})

	s.RegisterMethod("device.action", "Execute a typed device action and return updated device detail", false, func(ctx context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		var in devicesvc.ActionInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, &kongproto.APIError{Code: "bad_request", Message: "invalid device.action payload: " + err.Error()}
		}
		out, err := s.devices.Action(ctx, in)
		if err != nil {
			return nil, &kongproto.APIError{Code: "device_error", Message: err.Error()}
		}
		return out, nil
	})

	s.RegisterMethod("device.screenshot", "Capture a PNG screenshot from a running simulator or emulator", false, func(ctx context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		var in devicesvc.ScreenshotInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, &kongproto.APIError{Code: "bad_request", Message: "invalid device.screenshot payload: " + err.Error()}
		}
		out, err := s.devices.Screenshot(ctx, in)
		if err != nil {
			return nil, &kongproto.APIError{Code: "device_error", Message: err.Error()}
		}
		return out, nil
	})

	s.RegisterMethod("device.hub_ticket", "Issue a short-lived ticket for /api/device-hub/* streaming and input", false, func(_ context.Context, _ kongproto.Principal, _ json.RawMessage) (any, *kongproto.APIError) {
		if s.transports.deviceTickets == nil {
			return nil, &kongproto.APIError{Code: "unavailable", Message: "device ticket store unavailable"}
		}
		return s.transports.deviceTickets.issue(), nil
	})

	s.RegisterMethod("device.ssh_hosts.test", "Probe an SSH device host without installing tools", false, func(ctx context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		var cfg devicesvc.SSHHostConfig
		if err := json.Unmarshal(payload, &cfg); err != nil {
			return nil, &kongproto.APIError{Code: "bad_request", Message: "invalid SSH host config: " + err.Error()}
		}
		sum, err := s.devices.TestSSHHost(ctx, cfg)
		if err != nil {
			return nil, &kongproto.APIError{Code: "device_error", Message: err.Error()}
		}
		return sum, nil
	})

	s.RegisterMethod("device.ssh_hosts.save", "Save configured SSH device hosts", true, func(ctx context.Context, _ kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		var in devicesvc.SaveSSHHostsInput
		if err := json.Unmarshal(payload, &in); err != nil {
			return nil, &kongproto.APIError{Code: "bad_request", Message: "invalid SSH hosts payload: " + err.Error()}
		}
		st, err := s.devices.SaveSSHHosts(ctx, in.Hosts)
		if err != nil {
			return nil, &kongproto.APIError{Code: "device_error", Message: err.Error()}
		}
		return st, nil
	})

	s.registerDeviceMCPHandlers()
}

func (s *Server) registerDeviceMCPHandlers() {
	if s.sched == nil || s.sched.Gateway == nil || s.devices == nil {
		return
	}
	gw := s.sched.Gateway
	gw.SetDeviceEligible(func(sess *agentsvc.Session) bool {
		return s.devices != nil && s.devices.AgentAccessEnabled()
	})

	_ = gw.SetToolHandler(ctrlmcp.ToolDeviceList, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		var in struct {
			HostID string `json:"hostId"`
		}
		_ = json.Unmarshal(args, &in)
		st, err := s.devices.List(ctx, devicesvc.ListInput{})
		if err != nil {
			return nil, err
		}
		if st.HostStatus == devicesvc.HostStatusDisabled {
			return nil, &ctrlmcp.GatewayError{
				Code:    ctrlmcp.ErrCodeCapabilityDenied,
				Tool:    ctrlmcp.ToolDeviceList,
				Message: "Device support is off. Ask the user to enable it in the Device panel before installing or starting device tools.",
			}
		}
		hostFilter := strings.TrimSpace(in.HostID)
		hosts := st.Hosts
		devs := st.Devices
		statuses := st.HostStatuses
		if hostFilter != "" {
			var fHosts []devicesvc.HostSummary
			for _, h := range st.Hosts {
				if h.ID == hostFilter || strings.EqualFold(h.Label, hostFilter) {
					hostFilter = h.ID
					fHosts = append(fHosts, h)
				}
			}
			hosts = fHosts
			var fDevs []devicesvc.DeviceSummary
			for _, d := range st.Devices {
				if d.HostID == hostFilter {
					fDevs = append(fDevs, d)
				}
			}
			devs = fDevs
			fStatuses := map[string]devicesvc.HostStatusEntry{}
			if v, ok := st.HostStatuses[hostFilter]; ok {
				fStatuses[hostFilter] = v
			}
			statuses = fStatuses
		}
		type openRef struct {
			HostID   string `json:"hostId"`
			DeviceID string `json:"deviceId"`
		}
		open := []openRef{}
		for _, sess := range st.Sessions {
			if sess.ThreadID == caller.SessionID {
				open = append(open, openRef{HostID: sess.HostID, DeviceID: sess.DeviceID})
			}
		}
		return json.Marshal(map[string]any{
			"hostStatuses": statuses,
			"hosts":        hosts,
			"devices":      devs,
			"open":         open,
		})
	})

	_ = gw.SetToolHandler(ctrlmcp.ToolDeviceOpen, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		var in struct {
			DeviceID string             `json:"deviceId"`
			Platform devicesvc.Platform `json:"platform"`
			HostID   string             `json:"hostId"`
		}
		_ = json.Unmarshal(args, &in)
		res, err := s.devices.AgentOpen(ctx, caller.SessionID, in.HostID, in.DeviceID, in.Platform)
		if err != nil {
			return nil, err
		}
		return json.Marshal(res)
	})

	_ = gw.SetToolHandler(ctrlmcp.ToolDeviceScreenshot, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		var in struct {
			DeviceID string `json:"deviceId"`
			HostID   string `json:"hostId"`
		}
		_ = json.Unmarshal(args, &in)
		sessions := s.devices.SessionsForThread(caller.SessionID)
		var target *devicesvc.DeviceSession
		if strings.TrimSpace(in.DeviceID) == "" {
			for i := len(sessions) - 1; i >= 0; i-- {
				if in.HostID == "" || sessions[i].HostID == in.HostID {
					target = &sessions[i]
					break
				}
			}
		} else {
			for i := range sessions {
				if sessions[i].DeviceID == in.DeviceID && (in.HostID == "" || sessions[i].HostID == in.HostID) {
					target = &sessions[i]
					break
				}
			}
		}
		if target == nil {
			msg := "No device is open in this thread. Call device_open first."
			if in.DeviceID != "" {
				msg = "Device " + in.DeviceID + " is not open in this thread. Call device_open first."
			}
			return nil, &ctrlmcp.GatewayError{
				Code:    "device_not_open",
				Tool:    ctrlmcp.ToolDeviceScreenshot,
				Message: msg,
			}
		}
		shot, err := s.devices.Screenshot(ctx, devicesvc.ScreenshotInput{
			HostID:   target.HostID,
			DeviceID: target.DeviceID,
		})
		if err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{
			"device": shot.Device,
			"screenshot": map[string]any{
				"mimeType": shot.MimeType,
				"data":     shot.Data,
				"width":    shot.Width,
				"height":   shot.Height,
			},
		})
	})

	_ = gw.SetToolHandler(ctrlmcp.ToolDeviceClose, func(ctx context.Context, caller ctrlmcp.CallerIdentity, args json.RawMessage) (json.RawMessage, error) {
		var in struct {
			DeviceID string `json:"deviceId"`
			HostID   string `json:"hostId"`
			Shutdown bool   `json:"shutdown"`
		}
		_ = json.Unmarshal(args, &in)
		if err := s.devices.Close(ctx, devicesvc.CloseInput{
			ThreadID: caller.SessionID,
			HostID:   in.HostID,
			DeviceID: in.DeviceID,
			Shutdown: in.Shutdown,
		}); err != nil {
			return nil, err
		}
		return json.RawMessage(`{}`), nil
	})
}
