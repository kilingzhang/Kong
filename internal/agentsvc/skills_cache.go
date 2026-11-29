//go:build !ios && !android

package agentsvc

import (
	"kong/internal/agentproto"
	"sync"
)

// skillCatalogCache encapsulates per-(projectRoot, engine) skill catalog caching.
type skillCatalogCache struct {
	mu      sync.Mutex
	entries map[string][]agentproto.SkillMeta
}

func (c *skillCatalogCache) Get(key string) ([]agentproto.SkillMeta, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cached, ok := c.entries[key]
	if !ok {
		return nil, false
	}
	out := make([]agentproto.SkillMeta, len(cached))
	copy(out, cached)
	return out, true
}

func (c *skillCatalogCache) Put(key string, list []agentproto.SkillMeta) {
	c.mu.Lock()
	if c.entries == nil {
		c.entries = make(map[string][]agentproto.SkillMeta)
	}
	cp := make([]agentproto.SkillMeta, len(list))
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
