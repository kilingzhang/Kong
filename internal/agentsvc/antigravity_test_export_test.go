//go:build !ios && !android

package agentsvc

// RegisterTestAntigravityDriver is wired by package agentsvc_test init() to
// attach the real L2 antigravity.NewDriver onto isolated test Service instances
// without introducing a production L1->L2 import or a builtin driver duplicate.
var RegisterTestAntigravityDriver func(svc *Service)
