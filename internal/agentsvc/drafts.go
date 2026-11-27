//go:build !ios && !android

package agentsvc

import (
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"kong/internal/kongdb"
)

const draftsMaxEntries = 256

type draftStore struct {
	mu      sync.Mutex
	db      *kongdb.DB
	loaded  bool
	entries map[string]ComposerDraft
	nowFn   func() time.Time
}

func newDraftStoreWithDB(db *kongdb.DB, nowFn func() time.Time) *draftStore {
	if nowFn == nil {
		nowFn = time.Now
	}
	return &draftStore{
		db:      db.Clone(),
		entries: make(map[string]ComposerDraft),
		nowFn:   nowFn,
	}
}

func (ds *draftStore) Close() error {
	if ds == nil {
		return nil
	}
	ds.mu.Lock()
	db := ds.db
	ds.db = nil
	ds.mu.Unlock()
	if db != nil {
		return db.Close()
	}
	return nil
}

func (d ComposerDraft) isEmpty() bool {
	return d.Draft == "" &&
		strings.TrimSpace(d.EngineOverride) == "" &&
		strings.TrimSpace(d.ModelOverride) == "" &&
		strings.TrimSpace(d.EffortOverride) == "" &&
		strings.TrimSpace(d.SandboxOverride) == "" &&
		strings.TrimSpace(d.ContextWindowOverride) == "" &&
		d.AlwaysThinkingOverride == nil &&
		d.UltracodeOverride == nil &&
		strings.TrimSpace(d.ProviderInstanceOverride) == "" &&
		len(d.Attachments) == 0 &&
		len(d.Media) == 0 &&
		len(d.SelectedSkills) == 0 &&
		len(d.Mentions) == 0 &&
		strings.TrimSpace(d.ReqActiveID) == "" &&
		len(d.ReqDraftAnswers) == 0 &&
		len(d.ReqOtherSelected) == 0 &&
		len(d.ReqOtherText) == 0 &&
		len(d.ReqMultiSelect) == 0
}

func cloneComposerDraft(in ComposerDraft) ComposerDraft {
	out := in
	if in.AlwaysThinkingOverride != nil {
		v := *in.AlwaysThinkingOverride
		out.AlwaysThinkingOverride = &v
	}
	if in.UltracodeOverride != nil {
		v := *in.UltracodeOverride
		out.UltracodeOverride = &v
	}
	out.Attachments = slices.Clone(in.Attachments)
	out.Media = slices.Clone(in.Media)
	out.SelectedSkills = slices.Clone(in.SelectedSkills)
	out.Mentions = slices.Clone(in.Mentions)
	if len(in.ReqDraftAnswers) > 0 {
		out.ReqDraftAnswers = make(map[string][]string, len(in.ReqDraftAnswers))
		for k, vals := range in.ReqDraftAnswers {
			out.ReqDraftAnswers[k] = slices.Clone(vals)
		}
	}
	if len(in.ReqOtherSelected) > 0 {
		out.ReqOtherSelected = maps.Clone(in.ReqOtherSelected)
	}
	if len(in.ReqOtherText) > 0 {
		out.ReqOtherText = maps.Clone(in.ReqOtherText)
	}
	if len(in.ReqMultiSelect) > 0 {
		out.ReqMultiSelect = maps.Clone(in.ReqMultiSelect)
	}
	return out
}

func draftContentEqual(a, b ComposerDraft) bool {
	a.UpdatedAtMs = 0
	b.UpdatedAtMs = 0
	return reflect.DeepEqual(a, b)
}

func (ds *draftStore) loadLocked() {
	if ds.loaded {
		return
	}
	ds.loaded = true
	if ds.db == nil {
		return
	}
	rows, err := ds.db.ListDrafts()
	if err != nil {
		return
	}
	for _, r := range rows {
		var v ComposerDraft
		if json.Unmarshal([]byte(r.DataJSON), &v) != nil {
			continue
		}
		ck := strings.TrimSpace(r.Key)
		if ck == "" {
			ck = strings.TrimSpace(v.Key)
		}
		if ck == "" || v.isEmpty() {
			continue
		}
		v.Key = ck
		ds.entries[ck] = cloneComposerDraft(v)
	}
	ds.trimLocked()
}

func (ds *draftStore) trimLocked() {
	if len(ds.entries) <= draftsMaxEntries {
		return
	}
	type pair struct {
		key string
		ts  int64
	}
	list := make([]pair, 0, len(ds.entries))
	for k, v := range ds.entries {
		list = append(list, pair{key: k, ts: v.UpdatedAtMs})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].ts != list[j].ts {
			return list[i].ts > list[j].ts
		}
		return list[i].key < list[j].key
	})
	for _, drop := range list[draftsMaxEntries:] {
		delete(ds.entries, drop.key)
	}
}

func draftScopeIDs(key string, v ComposerDraft) (sessionID, projectID string) {
	sessionID = strings.TrimSpace(v.SessionID)
	projectID = strings.TrimSpace(v.ProjectID)
	if sessionID == "" {
		switch {
		case strings.HasPrefix(key, "sess:"):
			sessionID = strings.TrimPrefix(key, "sess:")
		case strings.HasPrefix(key, "session:"):
			sessionID = strings.TrimPrefix(key, "session:")
		}
	}
	if projectID == "" {
		switch {
		case strings.HasPrefix(key, "proj:"):
			projectID = strings.TrimPrefix(key, "proj:")
		case strings.HasPrefix(key, "project:"):
			projectID = strings.TrimPrefix(key, "project:")
		}
	}
	return sessionID, projectID
}

func (ds *draftStore) saveSingleLocked(k string, v ComposerDraft) error {
	if ds.db == nil {
		return nil
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	sid, pid := draftScopeIDs(k, v)
	return ds.db.PutDraft(kongdb.DraftRow{
		Key:         k,
		SessionID:   sid,
		ProjectID:   pid,
		DataJSON:    string(raw),
		UpdatedAtMs: v.UpdatedAtMs,
	})
}

func (ds *draftStore) saveLocked() error {
	if ds.db == nil {
		return nil
	}
	rows := make([]kongdb.DraftRow, 0, len(ds.entries))
	for k, v := range ds.entries {
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		sid, pid := draftScopeIDs(k, v)
		rows = append(rows, kongdb.DraftRow{
			Key:         k,
			SessionID:   sid,
			ProjectID:   pid,
			DataJSON:    string(raw),
			UpdatedAtMs: v.UpdatedAtMs,
		})
	}
	return ds.db.ReplaceDrafts(rows)
}

func (s *Service) ensureDraftStore() *draftStore {
	if s == nil {
		return nil
	}
	return s.drafts
}

// ListDrafts returns a copy of all persisted server-side composer drafts.
func (s *Service) ListDrafts() map[string]ComposerDraft {
	ds := s.ensureDraftStore()
	if ds == nil {
		return nil
	}
	ds.mu.Lock()
	defer ds.mu.Unlock()
	ds.loadLocked()
	if len(ds.entries) == 0 {
		return nil
	}
	out := make(map[string]ComposerDraft, len(ds.entries))
	for k, v := range ds.entries {
		out[k] = cloneComposerDraft(v)
	}
	return out
}

// GetDraft retrieves a single composer draft by key.
func (s *Service) GetDraft(key string) (ComposerDraft, bool) {
	ds := s.ensureDraftStore()
	ck := strings.TrimSpace(key)
	if ds == nil || ck == "" {
		return ComposerDraft{}, false
	}
	ds.mu.Lock()
	defer ds.mu.Unlock()
	ds.loadLocked()
	v, ok := ds.entries[ck]
	if !ok {
		return ComposerDraft{}, false
	}
	return cloneComposerDraft(v), true
}

// PutDraft saves or clears a composer draft atomically. When an empty draft is
// supplied, any existing entry for that key is deleted. Returns changed=false
// when the effective draft content is unchanged so callers avoid no-op broadcasts.
func (s *Service) PutDraft(in ComposerDraft) (ComposerDraft, bool, error) {
	ds := s.ensureDraftStore()
	if ds == nil {
		return ComposerDraft{}, false, errors.New("draft store unavailable")
	}
	ck := strings.TrimSpace(in.Key)
	if ck == "" {
		if sid := strings.TrimSpace(in.SessionID); sid != "" {
			ck = "sess:" + sid
		} else if pid := strings.TrimSpace(in.ProjectID); pid != "" {
			ck = "proj:" + pid
		}
	}
	if ck == "" {
		return ComposerDraft{}, false, errors.New("draft key is required")
	}
	in.Key = ck
	if in.isEmpty() {
		deleted, err := s.DeleteDraft(ck)
		return ComposerDraft{Key: ck}, deleted, err
	}

	ds.mu.Lock()
	ds.loadLocked()
	if prev, ok := ds.entries[ck]; ok {
		if in.UpdatedAtMs > 0 && prev.UpdatedAtMs > 0 && in.UpdatedAtMs < prev.UpdatedAtMs {
			cp := cloneComposerDraft(prev)
			ds.mu.Unlock()
			return cp, false, nil
		}
		if draftContentEqual(prev, in) {
			cp := cloneComposerDraft(prev)
			ds.mu.Unlock()
			return cp, false, nil
		}
	}
	if in.UpdatedAtMs <= 0 {
		in.UpdatedAtMs = ds.nowFn().UnixMilli()
	}
	stored := cloneComposerDraft(in)
	ds.entries[ck] = stored
	beforeTrim := len(ds.entries)
	ds.trimLocked()
	var err error
	if len(ds.entries) < beforeTrim {
		err = ds.saveLocked()
	} else {
		err = ds.saveSingleLocked(ck, stored)
	}
	ds.mu.Unlock()
	if err != nil {
		return ComposerDraft{}, false, err
	}
	if s.callbacks.onDraftChanged != nil {
		cp := cloneComposerDraft(stored)
		s.callbacks.onDraftChanged(DraftEvent{Action: "put", Key: ck, Draft: &cp})
	}
	return cloneComposerDraft(stored), true, nil
}

// DeleteDraft removes a persisted composer draft by key.
func (s *Service) DeleteDraft(key string) (bool, error) {
	ds := s.ensureDraftStore()
	ck := strings.TrimSpace(key)
	if ds == nil || ck == "" {
		return false, nil
	}
	ds.mu.Lock()
	ds.loadLocked()
	if _, ok := ds.entries[ck]; !ok {
		ds.mu.Unlock()
		return false, nil
	}
	delete(ds.entries, ck)
	var err error
	if ds.db != nil {
		err = ds.db.DeleteDraft(ck)
	}
	ds.mu.Unlock()
	if err != nil {
		return false, err
	}
	if s.callbacks.onDraftChanged != nil {
		s.callbacks.onDraftChanged(DraftEvent{Action: "delete", Key: ck})
	}
	return true, nil
}
