//go:build !ios && !android

package kongd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"kong/internal/kongproto"
)

type deviceInventoryState struct {
	writeMu  sync.Mutex
	hardware *kongproto.DeviceHardware
	labels   []string
}

var cachedDeviceHardware = sync.OnceValue(collectDeviceHardware)

func (s *Server) deviceLabelsKey() string {
	return "device_labels:" + s.hostID
}

func (s *Server) initDeviceInventory() error {
	var labels []string
	if s.db != nil {
		if _, _, err := s.db.GetConfigJSON(s.deviceLabelsKey(), &labels); err != nil {
			return fmt.Errorf("load device labels: %w", err)
		}
	}
	hardware := cachedDeviceHardware()
	s.meshSync.device.hardware = &hardware
	s.meshSync.device.labels = kongproto.NormalizeDeviceLabels(labels)
	return nil
}

func (s *Server) setDeviceLabels(labels []string) (kongproto.NodeCard, error) {
	labels = kongproto.NormalizeDeviceLabels(labels)
	s.meshSync.device.writeMu.Lock()
	defer s.meshSync.device.writeMu.Unlock()
	s.mu.Lock()
	unchanged := slices.Equal(labels, s.meshSync.device.labels)
	if unchanged {
		card := s.currentNodeCardLocked()
		s.mu.Unlock()
		return card, nil
	}
	s.mu.Unlock()
	if s.db == nil {
		return kongproto.NodeCard{}, fmt.Errorf("device label storage is unavailable")
	}
	if err := s.db.PutConfigJSON(s.deviceLabelsKey(), 1, s.hostID, time.Now().UnixMilli(), labels); err != nil {
		return kongproto.NodeCard{}, err
	}
	s.mu.Lock()
	s.meshSync.device.labels = labels
	s.broadcastNodeCardIfChangedLocked()
	card := s.currentNodeCardLocked()
	s.mu.Unlock()
	s.wakeICloudMesh()
	return card, nil
}

func (s *Server) localDeviceResources(projectRoot string) kongproto.DeviceResources {
	resources := kongproto.DeviceResources{AvailableMemoryBytes: deviceAvailableMemory()}
	if s.agent != nil {
		resources.ActiveTurns = s.agent.ActiveTurnCount()
	}
	root := strings.TrimSpace(projectRoot)
	if root == "" {
		root = s.cfg.StateDir
	}
	if root == "" {
		return resources
	}
	directory, err := os.Open(root)
	if err != nil {
		return resources
	}
	defer directory.Close()
	info, err := directory.Stat()
	if err != nil || !info.IsDir() {
		return resources
	}
	if _, err := directory.Readdirnames(1); err != nil && err != io.EOF {
		return resources
	}
	resources.WorkspaceAvailable = true
	resources.FreeDiskBytes = deviceFreeDisk(root)
	return resources
}

func (s *Server) registerDeviceInventoryMethods() {
	s.RegisterMethod("mesh.device.labels.set", "Update this device's scheduling labels.", true, func(_ context.Context, principal kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageDevice(principal) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Device management requires authentication.")
		}
		var input struct {
			Labels *[]string `json:"labels"`
		}
		if err := json.Unmarshal(payload, &input); err != nil || input.Labels == nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, "labels must be an array")
		}
		card, err := s.setDeviceLabels(*input.Labels)
		if err != nil {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeInternal, 500, err.Error())
		}
		return card, nil
	})
	s.RegisterMethod("mesh.device.resources", "Sample current resources and workspace availability on this device.", false, func(_ context.Context, principal kongproto.Principal, payload json.RawMessage) (any, *kongproto.APIError) {
		if !canManageDevice(principal) {
			return nil, kongproto.NewAPIError(kongproto.ErrCodeRefused, 403, "Device management requires authentication.")
		}
		var input struct {
			ProjectRoot string `json:"project_root"`
		}
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &input); err != nil {
				return nil, kongproto.NewAPIError(kongproto.ErrCodeBadRequest, 400, err.Error())
			}
		}
		return s.localDeviceResources(input.ProjectRoot), nil
	})
}
