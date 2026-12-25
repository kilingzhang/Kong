//go:build !windows

package remotedesktop

type rdWinPointerLock struct {
	active bool
}

func (p *rdWinPointerLock) engage() bool                           { return false }
func (p *rdWinPointerLock) consumeDelta() (float64, float64, bool) { return 0, 0, false }
func (p *rdWinPointerLock) release()                               { p.active = false }
