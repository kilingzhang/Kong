//go:build !ios && !android

package agentsvc

import (
	"errors"
	"fmt"
	"kong/internal/agentproto"
	"slices"
	"sort"
	"strings"
	"sync"
)

var (
	// ErrProfileNotFound indicates a requested ExecutionProfile ID is not registered.
	ErrProfileNotFound = errors.New("execution profile not found")
	// ErrInvalidProfileID indicates an empty ExecutionProfile ID.
	ErrInvalidProfileID = errors.New("execution profile id is required")
)

// DefaultBuiltInProfiles returns fresh copies of the 5 standard semantic ExecutionProfile slots:
// inherit, planner, executor, verifier (with PreferHeteroAuthor: true), and researcher.
// RuntimeMode is never stored on ExecutionProfile because child turns/sessions inherit parent RuntimeMode.
func DefaultBuiltInProfiles() []agentproto.ExecutionProfile {
	return []agentproto.ExecutionProfile{
		{
			ID:                 agentproto.ProfileSlotInherit,
			ProviderInstanceID: "codex:default",
			Driver:             agentproto.DriverCodex,
		},
		{
			ID:                 agentproto.ProfileSlotPlanner,
			ProviderInstanceID: "claude:default",
			Driver:             agentproto.DriverClaude,
			Model:              "claude-opus-4-6",
			Effort:             "high",
			FailoverChain:      []string{agentproto.ProfileSlotExecutor},
		},
		{
			ID:                 agentproto.ProfileSlotExecutor,
			ProviderInstanceID: "codex:default",
			Driver:             agentproto.DriverCodex,
			Model:              "gpt-5.3-codex-spark",
			Effort:             "low",
			ServiceTier:        "fast",
			FailoverChain:      []string{agentproto.ProfileSlotPlanner},
		},
		{
			ID:                 agentproto.ProfileSlotVerifier,
			ProviderInstanceID: "claude:default",
			Driver:             agentproto.DriverClaude,
			Model:              "claude-sonnet-4-6",
			Effort:             "high",
			PreferHeteroAuthor: true,
			FailoverChain:      []string{agentproto.ProfileSlotExecutor, agentproto.ProfileSlotPlanner},
		},
		{
			ID:                 agentproto.ProfileSlotResearcher,
			ProviderInstanceID: "claude:default",
			Driver:             agentproto.DriverClaude,
			Model:              "claude-haiku-4-5",
			Effort:             "low",
			FailoverChain:      []string{agentproto.ProfileSlotExecutor},
		},
	}
}

// ProfileRegistry stores the 5 built-in semantic slots plus user-defined custom ExecutionProfiles.
type ProfileRegistry struct {
	mu       sync.RWMutex
	profiles map[string]agentproto.ExecutionProfile
}

// NewProfileRegistry constructs a ProfileRegistry seeded with DefaultBuiltInProfiles and optional custom overrides.
func NewProfileRegistry(custom ...agentproto.ExecutionProfile) *ProfileRegistry {
	r := &ProfileRegistry{
		profiles: make(map[string]agentproto.ExecutionProfile, len(agentproto.BuiltInProfileSlotIDs)+len(custom)),
	}
	for _, p := range DefaultBuiltInProfiles() {
		r.profiles[p.ID] = p.Clone()
	}
	for _, p := range custom {
		if strings.TrimSpace(p.ID) == "" {
			continue
		}
		norm := agentproto.NormalizeExecutionProfile(p)
		r.profiles[norm.ID] = norm
	}
	return r
}

// Get returns a cloned ExecutionProfile by ID.
func (r *ProfileRegistry) Get(id string) (agentproto.ExecutionProfile, bool) {
	key := strings.TrimSpace(id)
	if key == "" {
		return agentproto.ExecutionProfile{}, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.profiles[key]
	if !ok {
		p, ok = r.profiles[strings.ToLower(key)]
	}
	if !ok {
		return agentproto.ExecutionProfile{}, false
	}
	return p.Clone(), true
}

// List returns all registered ExecutionProfiles: the 5 built-in slots in canonical order followed by sorted custom profiles.
func (r *ProfileRegistry) List() []agentproto.ExecutionProfile {
	r.mu.RLock()
	defer r.mu.RUnlock()

	out := make([]agentproto.ExecutionProfile, 0, len(r.profiles))
	seen := make(map[string]bool, len(agentproto.BuiltInProfileSlotIDs))
	for _, slot := range agentproto.BuiltInProfileSlotIDs {
		if p, ok := r.profiles[slot]; ok {
			out = append(out, p.Clone())
			seen[slot] = true
		}
	}
	var customIDs []string
	for id := range r.profiles {
		if !seen[id] {
			customIDs = append(customIDs, id)
		}
	}
	sort.Strings(customIDs)
	for _, id := range customIDs {
		out = append(out, r.profiles[id].Clone())
	}
	return out
}

// ReplaceAll resets built-in defaults and applies the supplied persisted profile list.
func (r *ProfileRegistry) ReplaceAll(persisted []agentproto.ExecutionProfile) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.profiles = make(map[string]agentproto.ExecutionProfile, len(agentproto.BuiltInProfileSlotIDs)+len(persisted))
	for _, p := range DefaultBuiltInProfiles() {
		r.profiles[p.ID] = p.Clone()
	}
	for _, p := range persisted {
		if strings.TrimSpace(p.ID) == "" {
			continue
		}
		norm := agentproto.NormalizeExecutionProfile(p)
		if agentproto.IsBuiltInProfileSlot(norm.ID) {
			norm.ID = strings.ToLower(norm.ID)
		}
		r.profiles[norm.ID] = norm
	}
}

// Upsert inserts or updates a built-in slot configuration or custom ExecutionProfile.
func (r *ProfileRegistry) Upsert(profile agentproto.ExecutionProfile) (agentproto.ExecutionProfile, error) {
	id := strings.TrimSpace(profile.ID)
	if id == "" {
		return agentproto.ExecutionProfile{}, ErrInvalidProfileID
	}
	if agentproto.IsBuiltInProfileSlot(id) {
		profile.ID = strings.ToLower(id)
	} else {
		profile.ID = id
	}
	norm := agentproto.NormalizeExecutionProfile(profile)

	r.mu.Lock()
	defer r.mu.Unlock()
	r.profiles[norm.ID] = norm.Clone()
	return norm, nil
}

// Delete removes a custom ExecutionProfile or resets a built-in slot back to its default configuration.
func (r *ProfileRegistry) Delete(id string) error {
	key := strings.TrimSpace(id)
	if key == "" {
		return ErrInvalidProfileID
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	low := strings.ToLower(key)
	if agentproto.IsBuiltInProfileSlot(low) {
		for _, def := range DefaultBuiltInProfiles() {
			if def.ID == low {
				r.profiles[low] = def.Clone()
				return nil
			}
		}
	}
	if _, ok := r.profiles[key]; !ok {
		return ErrProfileNotFound
	}
	delete(r.profiles, key)
	return nil
}

// Resolve resolves slotOrID against parent.UserSelection and optional author profile for PreferHeteroAuthor.
// An empty slotOrID or "inherit" copies parent.UserSelection while keeping parent RuntimeMode untouched.
func (r *ProfileRegistry) Resolve(slotOrID string, parent agentproto.Session, author *agentproto.ExecutionProfile) (agentproto.ExecutionProfile, error) {
	slot := strings.TrimSpace(slotOrID)
	if slot == "" || strings.EqualFold(slot, agentproto.ProfileSlotInherit) {
		inherited := agentproto.NormalizeExecutionProfile(parent.UserSelection)
		inherited.ID = agentproto.ProfileSlotInherit
		return inherited, nil
	}

	base, ok := r.Get(slot)
	if !ok {
		return agentproto.ExecutionProfile{}, fmt.Errorf("%w: %s", ErrProfileNotFound, slot)
	}

	if base.PreferHeteroAuthor && author != nil {
		authorVendor := agentproto.VendorFamily(*author)
		if authorVendor != "" && agentproto.VendorFamily(base) == authorVendor {
			if hetero, found := r.findHeteroCandidate(base, authorVendor, parent); found {
				return hetero, nil
			}
		}
	}
	return base, nil
}

func (r *ProfileRegistry) findHeteroCandidate(base agentproto.ExecutionProfile, authorVendor string, parent agentproto.Session) (agentproto.ExecutionProfile, bool) {
	// 1. Prefer explicit FailoverChain entries from a different vendor family.
	visited := map[string]bool{base.ID: true}
	for _, candidateID := range base.FailoverChain {
		cid := strings.TrimSpace(candidateID)
		if cid == "" || visited[cid] {
			continue
		}
		visited[cid] = true
		cand, err := r.Resolve(cid, parent, nil)
		if err == nil && agentproto.VendorFamily(cand) != authorVendor {
			cand.PreferHeteroAuthor = base.PreferHeteroAuthor
			return cand, true
		}
	}

	// 2. Check registered profiles for an alternate vendor family.
	for _, cand := range r.List() {
		if cand.ID == agentproto.ProfileSlotInherit || visited[cand.ID] {
			continue
		}
		if agentproto.VendorFamily(cand) != authorVendor {
			cand.PreferHeteroAuthor = base.PreferHeteroAuthor
			return cand, true
		}
	}

	// 3. Deterministic cross-vendor synthesis between Codex and Claude when all configured slots share one vendor.
	synthesized := base.Clone()
	if authorVendor == agentproto.DriverCodex {
		synthesized.Driver = agentproto.DriverClaude
		synthesized.ProviderInstanceID = "claude:default"
		synthesized.Model = "claude-sonnet-4-6"
		if synthesized.Effort == "" {
			synthesized.Effort = "high"
		}
		return synthesized, true
	}
	synthesized.Driver = agentproto.DriverCodex
	synthesized.ProviderInstanceID = "codex:default"
	synthesized.Model = "gpt-5.4"
	if synthesized.Effort == "" {
		synthesized.Effort = "high"
	}
	return synthesized, true
}

// NextFailover walks FailoverChain from current, skipping any profile IDs already present in attempted,
// and returns the next candidate ExecutionProfile for P1 FaultRecovery (429 / transient outage).
func (r *ProfileRegistry) NextFailover(current agentproto.ExecutionProfile, attempted map[string]bool, parent agentproto.Session) (agentproto.ExecutionProfile, bool) {
	queue := slices.Clone(current.FailoverChain)
	if len(queue) == 0 {
		if reg, ok := r.Get(current.ID); ok {
			queue = slices.Clone(reg.FailoverChain)
		}
	}
	seen := make(map[string]bool, len(attempted)+4)
	for k, v := range attempted {
		if v {
			seen[k] = true
		}
	}
	if current.ID != "" {
		seen[current.ID] = true
	}

	for len(queue) > 0 {
		nextID := strings.TrimSpace(queue[0])
		queue = queue[1:]
		if nextID == "" || seen[nextID] {
			continue
		}
		seen[nextID] = true
		cand, err := r.Resolve(nextID, parent, nil)
		if err != nil {
			continue
		}
		return cand, true
	}
	return agentproto.ExecutionProfile{}, false
}
