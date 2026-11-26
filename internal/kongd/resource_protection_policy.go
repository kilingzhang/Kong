//go:build !ios && !android

package kongd

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"kong/internal/kongdb"
	"kong/internal/resourcediag"
)

type resourceBudget struct {
	Mode             string  `json:"mode"`
	CPUPercent       float64 `json:"cpu_percent,omitempty"`
	CPUWindowSeconds int64   `json:"cpu_window_seconds,omitempty"`
	MemoryBytes      uint64  `json:"memory_bytes,omitempty"`
}

func (b resourceBudget) validate() error {
	switch b.Mode {
	case resourcediag.ModeOff, resourcediag.ModeObserve, resourcediag.ModeEnforce:
	default:
		return errors.New("mode must be off, observe or enforce")
	}
	if b.CPUPercent < 0 || math.IsNaN(b.CPUPercent) || math.IsInf(b.CPUPercent, 0) ||
		b.CPUWindowSeconds < 0 || b.CPUWindowSeconds > int64(math.MaxInt64)/int64(time.Second) ||
		(b.CPUPercent > 0) != (b.CPUWindowSeconds > 0) {
		return errors.New("cpu_percent and cpu_window_seconds must both be positive to enable CPU monitoring")
	}
	if b.Mode != resourcediag.ModeOff && b.CPUPercent == 0 && b.MemoryBytes == 0 {
		return errors.New("specify a positive CPU or memory budget")
	}
	return nil
}

type resourceToolBudget struct {
	AddressSpaceBytes uint64 `json:"address_space_bytes,omitempty"`
	CPUSeconds        uint64 `json:"cpu_seconds,omitempty"`
}

type resourcePolicyDocument struct {
	Default  resourceBudget                `json:"default"`
	Sessions map[string]resourceBudget     `json:"sessions"`
	Tools    map[string]resourceToolBudget `json:"tools"`
}

type resourcePolicyEdit struct {
	SessionID  string              `json:"session_id,omitempty"`
	Executable string              `json:"executable,omitempty"`
	Limits     *resourceBudget     `json:"limits,omitempty"`
	ToolLimits *resourceToolBudget `json:"tool_limits,omitempty"`
	Inherit    bool                `json:"inherit,omitempty"`
}

func validExecutable(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && path != "/"
}

func (doc resourcePolicyDocument) validate() error {
	if err := doc.Default.validate(); err != nil {
		return err
	}
	for id, limits := range doc.Sessions {
		if strings.TrimSpace(id) == "" {
			return errors.New("empty session_id")
		}
		if err := limits.validate(); err != nil {
			return fmt.Errorf("session %s: %w", id, err)
		}
	}
	for path, limits := range doc.Tools {
		if !validExecutable(path) || limits == (resourceToolBudget{}) ||
			limits.AddressSpaceBytes >= math.MaxInt64 || limits.CPUSeconds >= math.MaxInt64 {
			return errors.New("tool limits require a clean absolute executable path and finite positive limits")
		}
	}
	return nil
}

const resourceProtectionConfigKey = "resource_protection"

type resourcePolicies struct {
	mu        sync.RWMutex
	dbPath    string
	doc       resourcePolicyDocument
	onChanged func()
}

func openResourcePolicies(pathOrDir string) (*resourcePolicies, error) {
	doc := resourcePolicyDocument{
		Default:  resourceBudget{Mode: "observe", CPUPercent: 400, CPUWindowSeconds: 30, MemoryBytes: 4 << 30},
		Sessions: map[string]resourceBudget{}, Tools: map[string]resourceToolBudget{},
	}
	if strings.TrimSpace(pathOrDir) != "" {
		db, err := kongdb.OpenStateDir(pathOrDir)
		if err != nil {
			return nil, err
		}
		_, ok, gErr := db.GetConfigJSON(resourceProtectionConfigKey, &doc)
		_ = db.Close()
		if gErr != nil {
			return nil, gErr
		}
		_ = ok
	}
	if doc.Sessions == nil {
		doc.Sessions = map[string]resourceBudget{}
	}
	if doc.Tools == nil {
		doc.Tools = map[string]resourceToolBudget{}
	}
	if err := doc.validate(); err != nil {
		return nil, err
	}
	return &resourcePolicies{dbPath: pathOrDir, doc: doc}, nil
}

// Published documents are immutable. apply clones maps before updating them.
func (p *resourcePolicies) snapshot() resourcePolicyDocument {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.doc
}

func (p *resourcePolicies) limits(id string) resourcediag.Limits {
	return p.snapshot().effectiveLimits(id)
}

func (doc resourcePolicyDocument) effectiveLimits(id string) resourcediag.Limits {
	b, ok := doc.Sessions[id]
	if !ok {
		b = doc.Default
	}
	return resourcediag.Limits{Mode: b.Mode, CPUPercent: b.CPUPercent, CPUWindow: time.Duration(b.CPUWindowSeconds) * time.Second, MemoryBytes: b.MemoryBytes}
}

func (p *resourcePolicies) apply(e resourcePolicyEdit) (resourcePolicyDocument, error) {
	changed := false
	defer func() {
		if changed && p.onChanged != nil {
			p.onChanged()
		}
	}()
	p.mu.Lock()
	defer p.mu.Unlock()
	cur := p.doc
	next := cur
	if strings.TrimSpace(e.SessionID) != e.SessionID {
		return cur, errors.New("session_id must not contain surrounding whitespace")
	}
	switch {
	case e.Executable != "":
		if e.SessionID != "" || e.Limits != nil || !validExecutable(e.Executable) || (e.ToolLimits != nil) == e.Inherit {
			return cur, errors.New("specify an absolute executable and either tool_limits or inherit")
		}
		next.Tools = maps.Clone(cur.Tools)
		if e.Inherit {
			delete(next.Tools, e.Executable)
		} else {
			next.Tools[e.Executable] = *e.ToolLimits
		}
	case e.SessionID != "":
		if e.ToolLimits != nil || (e.Limits != nil) == e.Inherit {
			return cur, errors.New("specify either limits or inherit for a session")
		}
		next.Sessions = maps.Clone(cur.Sessions)
		if e.Inherit {
			delete(next.Sessions, e.SessionID)
		} else {
			next.Sessions[e.SessionID] = *e.Limits
		}
	default:
		if e.ToolLimits != nil || e.Limits == nil || e.Inherit {
			return cur, errors.New("host default requires limits")
		}
		next.Default = *e.Limits
	}
	if err := next.validate(); err != nil {
		return cur, err
	}
	if next.Default == cur.Default && maps.Equal(next.Tools, cur.Tools) && maps.Equal(next.Sessions, cur.Sessions) {
		return cur, nil
	}
	if strings.TrimSpace(p.dbPath) != "" {
		db, err := kongdb.OpenStateDir(p.dbPath)
		if err != nil {
			return cur, err
		}
		err = db.PutConfigJSON(resourceProtectionConfigKey, 1, "", time.Now().UnixMilli(), next)
		_ = db.Close()
		if err != nil {
			return cur, err
		}
	}
	p.doc = next
	changed = true
	return next, nil
}
