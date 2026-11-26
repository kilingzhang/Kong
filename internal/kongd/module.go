//go:build !ios && !android

package kongd

// ServerModule encapsulates a self-contained kongd RPC/HTTP domain subsystem
// with deterministic startup registration and shutdown cleanup.
type ServerModule interface {
	Name() string
	Register(s *Server) error
	Close() error
}

type funcServerModule struct {
	name     string
	register func(*Server) error
	closeFn  func() error
}

func newFuncServerModule(name string, register func(*Server) error, closeFn func() error) ServerModule {
	return &funcServerModule{name: name, register: register, closeFn: closeFn}
}

func (m *funcServerModule) Name() string { return m.name }

func (m *funcServerModule) Register(s *Server) error {
	if m.register == nil {
		return nil
	}
	return m.register(s)
}

func (m *funcServerModule) Close() error {
	if m.closeFn == nil {
		return nil
	}
	return m.closeFn()
}

// RegisterModule registers a ServerModule and records it for reverse-order teardown on Shutdown.
func (s *Server) RegisterModule(mod ServerModule) error {
	if s == nil || mod == nil {
		return nil
	}
	if err := mod.Register(s); err != nil {
		return err
	}
	s.mu.Lock()
	s.modules = append(s.modules, mod)
	s.mu.Unlock()
	return nil
}

func (s *Server) closeModules() {
	if s == nil {
		return
	}
	s.mu.Lock()
	mods := append([]ServerModule(nil), s.modules...)
	s.modules = nil
	s.mu.Unlock()
	for i := len(mods) - 1; i >= 0; i-- {
		_ = mods[i].Close()
	}
}
