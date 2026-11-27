//go:build (ios && !cgo) || android

package clientcache

type noopStore struct{}

func Open(_ string) (Store, error)                                       { return noopStore{}, nil }
func (noopStore) LoadNodeIndexes() ([]CachedNodeIndex, error)            { return nil, nil }
func (noopStore) SaveNodeIndex(_ CachedNodeIndex) error                  { return nil }
func (noopStore) DeleteNodeIndex(_ string) error                         { return nil }
func (noopStore) LoadSession(_ string) (CachedSessionHydrate, bool, error) { return CachedSessionHydrate{}, false, nil }
func (noopStore) SaveSession(_ CachedSessionHydrate) error               { return nil }
func (noopStore) DeleteSession(_ string) error                           { return nil }
func (noopStore) Close() error                                           { return nil }
