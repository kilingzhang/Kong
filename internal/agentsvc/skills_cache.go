//go:build !ios && !android

package agentsvc

import "sync"

// skillCatalogCache encapsulates per-(projectRoot, engine) skill catalog caching.
type skillCatalogCache struct {
	mu      sync.Mutex
	entries map[string][]SkillMeta
}

func (c *skillCatalogCache) Get(key string) ([]SkillMeta, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cached, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	out := make([]SkillMeta, len(cached))
	copy(out, cached)
	return out, true
}

func (c *skillCatalogCache) Put(key string, list []SkillMeta) {
	c.mu.Lock()
	if c.entries == nil {
		c.entries = make(map[string][]SkillMeta)
	}
	cp := make([]SkillMeta, len(list))
	copy(cp, list)
	c.entries[key] = cp
	c.mu.Unlock()
}

func (c *skillCatalogCache) Clear() {
	c.mu.Lock()
	clear(c.entries)
	c.mu.Unlock()
}

func (c *skillCatalogCache) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}
