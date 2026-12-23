//go:build !ios && !android

package antigravity

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	loginCheckEvery   = 30 * time.Minute
	loginCheckTimeout = 45 * time.Second
)

// isAntigravityLoginRefused reports whether err says the saved login no longer
// works. It is stricter than isAntigravityAuthRequiredError, which also accepts
// a bare error code: a passing server error must not sign the user out.
func isAntigravityLoginRefused(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, agySignInRequiredErr) || antigravityCLIOutputLooksSignedOut(err.Error())
}

// antigravityLoginFilesMark identifies the saved login files. A new login or a
// renewed token changes the mark, which ends an earlier refusal.
func antigravityLoginFilesMark(acpDir string) string {
	parts := []string{"login"}
	if acpDir != "" {
		for _, name := range []string{"acp_token.json", "antigravity-oauth-token"} {
			if st, err := os.Stat(filepath.Join(acpDir, name)); err == nil {
				parts = append(parts, fmt.Sprintf("%s:%d:%d", name, st.Size(), st.ModTime().UnixNano()))
			}
		}
	}
	return strings.Join(parts, "|")
}

// verifyLogin asks Google whether the saved login still works. It runs only
// after a usage read hinted that it does not, because that read uses a separate
// command line mode whose answer alone is no proof.
func (d *Driver) verifyLogin(ctx context.Context) {
	d.agy.quota.mu.Lock()
	if time.Since(d.agy.quota.loginCheckedAt) < loginCheckEvery {
		d.agy.quota.mu.Unlock()
		return
	}
	d.agy.quota.loginCheckedAt = time.Now()
	d.agy.quota.mu.Unlock()

	err := d.trySavedLogin(ctx)
	if !isAntigravityLoginRefused(err) {
		return
	}
	d.agy.rt.mu.Lock()
	d.clearAntigravityAccountMetadataLocked(err)
	d.agy.auth.lastErr = err.Error()
	d.agy.rt.mu.Unlock()
	d.maybeBroadcastAntigravityStatus(context.WithoutCancel(ctx))
}

// trySavedLogin signs a short-lived helper process in with the saved login. The
// helper cannot open a browser; asking for one ends it with agySignInRequiredErr.
func (d *Driver) trySavedLogin(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, loginCheckTimeout)
	defer cancel()

	exePath, release := "agy", func() {}
	baseEnv, _ := d.svc.BuildBaseEnvironment(ctx)
	if d.agy.rt.connFactory == nil {
		var err error
		if exePath, baseEnv, release, err = d.AcquireAntigravityBinary(ctx); err != nil {
			return err
		}
	}
	d.agy.rt.mu.Lock()
	authCfg := d.agy.auth.persisted
	d.agy.rt.mu.Unlock()

	spec, cleanup, err := d.prepareAntigravityHelperSpawnSpec(exePath, baseEnv, authCfg, "")
	if err != nil {
		release()
		return err
	}
	releaseAll := func() {
		release()
		if cleanup != nil {
			cleanup()
		}
	}
	if _, err := installAntigravityLoginBrowserLauncher(&spec); err != nil {
		releaseAll()
		return err
	}
	client, err := startAntigravityACPClient(ctx, agyACPClientOptions{
		Spec:           spec,
		ClientVersion:  d.svc.ServiceVersion(),
		RuntimeVersion: d.binaryStatus(ctx).InstalledVersion,
		ReleaseLease:   releaseAll,
		ConnFactory:    d.agy.rt.connFactory,
	})
	if err != nil {
		return err
	}
	defer client.Close()
	return client.Authenticate(ctx, authCfg.Method)
}
