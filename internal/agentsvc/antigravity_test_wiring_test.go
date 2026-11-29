//go:build !ios && !android

package agentsvc_test

import (
	"kong/internal/agentsvc"
	"kong/internal/agentsvc/antigravity"
)

func init() {
	agentsvc.RegisterTestAntigravityDriver = func(svc *agentsvc.Service) {
		if svc != nil {
			svc.RegisterDriver(antigravity.NewDriver(antigravity.Options{Service: svc}))
		}
	}
}
