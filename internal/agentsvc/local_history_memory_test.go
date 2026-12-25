//go:build !ios && !android

package agentsvc

import "testing"

func TestHistoryCacheIsBoundedByLength(t *testing.T) {
	key := func(id string) localHistoryCacheKey { return localHistoryCacheKey{namespace: "claude", sessionID: id} }
	keep := func(h *localHistoryStore, id string, size int64) {
		h.keepLocked(key(id), PersistedSessionHistory{SessionID: id}, &sessionDiskFileStamp{modTimeUnixNano: 1, size: size})
	}
	var h localHistoryStore
	h.keepLocked(key("unsaved"), PersistedSessionHistory{SessionID: "unsaved"}, nil)
	keep(&h, "a", maxCachedHistoryBytes/3)
	keep(&h, "b", maxCachedHistoryBytes/3)
	h.touchLocked(key("a"))
	keep(&h, "c", maxCachedHistoryBytes/2)
	for id, want := range map[string]bool{"a": true, "b": false, "c": true, "unsaved": true} {
		if _, ok := h.cache[key(id)]; ok != want {
			t.Errorf("history %s kept: %v, want %v", id, ok, want)
		}
	}
	// One longer than the limit is still worth keeping while it is in use.
	keep(&h, "long", 2*maxCachedHistoryBytes)
	if _, ok := h.cache[key("long")]; !ok {
		t.Error("the history in use was dropped")
	}
	if len(h.stamps) != 1 {
		t.Errorf("%d stored histories are kept beside a long one", len(h.stamps)-1)
	}
	for range 3 {
		h.shrinkLocked(0, 0, localHistoryCacheKey{})
	}
	if _, ok := h.cache[key("unsaved")]; !ok || len(h.cache) != 1 || len(h.used) != 1 {
		t.Errorf("releasing memory left %d histories; the one that is not stored has to stay", len(h.cache))
	}
}
