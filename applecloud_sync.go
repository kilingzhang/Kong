package main

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"

	"kong/internal/applecloud"
	"kong/internal/kongd"
)

type cloudMeshBackend interface {
	Status(ctx context.Context) (applecloud.AccountStatus, error)
	PushSelfHost(ctx context.Context, card applecloud.CloudHostCard, token string) error
	FetchPeerHosts(ctx context.Context) ([]applecloud.CloudPeerHost, error)
	SaveSharedTailscaleKey(ctx context.Context, authKey string) error
	LoadSharedTailscaleKey(ctx context.Context) (string, error)
	WatchNetwork(ctx context.Context) iter.Seq2[string, error]
}

type icloudCachedToken struct {
	ID    string `json:"id"`
	Token string `json:"token"`
}

type appleCloudState struct {
	mu                 sync.Mutex
	backendInitOnce    sync.Once
	backend            cloudMeshBackend
	started            bool
	watchCancel        context.CancelFunc
	status             applecloud.AccountStatus
	sharedTSKeyPresent bool
	tsKeyApplied       bool
	syncing            bool
	syncQueued         bool
	lastSyncAt         time.Time
	lastErr            string
	lastPushSig        string
	tokenCachePath     string
}

func (a *app) ensureAppleCloudBackend() cloudMeshBackend {
	a.cloudMesh.mu.Lock()
	b := a.cloudMesh.backend
	a.cloudMesh.mu.Unlock()
	if b != nil {
		return b
	}
	a.cloudMesh.backendInitOnce.Do(func() {
		svc, err := applecloud.NewService()
		a.cloudMesh.mu.Lock()
		defer a.cloudMesh.mu.Unlock()
		if a.cloudMesh.backend != nil {
			return
		}
		if err != nil {
			state := "unsupported"
			detail := err.Error()
			if errors.Is(err, errors.ErrUnsupported) {
				detail = ""
			}
			a.cloudMesh.status = applecloud.AccountStatus{State: state, ContainerID: "iCloud.app.kong", Detail: detail}
			return
		}
		a.cloudMesh.backend = svc
	})
	a.cloudMesh.mu.Lock()
	defer a.cloudMesh.mu.Unlock()
	return a.cloudMesh.backend
}

func (a *app) startAppleCloudRuntime() {
	a.cloudMesh.mu.Lock()
	a.cloudMesh.started = true
	a.cloudMesh.mu.Unlock()
	svc := a.ensureAppleCloudBackend()
	if svc != nil {
		watchCtx, cancel := context.WithCancel(context.Background())
		a.cloudMesh.mu.Lock()
		if a.cloudMesh.watchCancel != nil {
			a.cloudMesh.watchCancel()
		}
		a.cloudMesh.watchCancel = cancel
		a.cloudMesh.mu.Unlock()

		go func() {
			for _, err := range svc.WatchNetwork(watchCtx) {
				if watchCtx.Err() != nil {
					return
				}
				if err != nil {
					return
				}
				a.notifyNetworkPathChanged()
				a.triggerCloudMeshSync()
			}
		}()
	}
	a.triggerCloudMeshSync()
}

func (a *app) stopAppleCloudRuntime() {
	a.cloudMesh.mu.Lock()
	a.cloudMesh.started = false
	cancel := a.cloudMesh.watchCancel
	a.cloudMesh.watchCancel = nil
	a.cloudMesh.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (a *app) appleCloudStatusSnapshot() (applecloud.AccountStatus, bool, bool, time.Time, string) {
	a.cloudMesh.mu.Lock()
	defer a.cloudMesh.mu.Unlock()
	return a.cloudMesh.status, a.cloudMesh.sharedTSKeyPresent, a.cloudMesh.syncing, a.cloudMesh.lastSyncAt, a.cloudMesh.lastErr
}

func (a *app) triggerCloudMeshSync() {
	if a == nil || a.allowQuit {
		return
	}
	a.cloudMesh.mu.Lock()
	if a.cloudMesh.syncing {
		a.cloudMesh.syncQueued = true
		a.cloudMesh.mu.Unlock()
		return
	}
	a.cloudMesh.syncing = true
	a.cloudMesh.syncQueued = false
	a.cloudMesh.mu.Unlock()

	go func() {
		for {
			ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			a.syncAppleCloudOnce(ctx)
			cancel()

			a.cloudMesh.mu.Lock()
			again := a.cloudMesh.syncQueued && !a.allowQuit
			a.cloudMesh.syncQueued = false
			if !again {
				a.cloudMesh.syncing = false
				a.cloudMesh.mu.Unlock()
				break
			}
			a.cloudMesh.mu.Unlock()
		}
		a.runHubUIUpdate(func() {
			a.invalidateAllWindows()
		})
	}()
}

func (a *app) icloudTokenPath() string {
	a.cloudMesh.mu.Lock()
	override := strings.TrimSpace(a.cloudMesh.tokenCachePath)
	a.cloudMesh.mu.Unlock()
	if override != "" {
		return override
	}
	if dir := strings.TrimSpace(a.server.cfg.StateDir); dir != "" {
		return filepath.Join(dir, "icloud-mesh-token.json")
	}
	if pref := preferencesPath(); pref != "" {
		return filepath.Join(filepath.Dir(pref), "icloud-mesh-token.json")
	}
	return ""
}

func (a *app) ensureICloudMeshToken(ctx context.Context, cli *kongd.Client) (string, error) {
	if cli == nil {
		return "", errors.New("local server client unavailable")
	}
	tokPath := a.icloudTokenPath()
	var cached icloudCachedToken
	if tokPath != "" {
		if raw, err := os.ReadFile(tokPath); err == nil {
			_ = json.Unmarshal(raw, &cached)
		}
	}
	if cached.ID != "" && cached.Token != "" {
		paired, err := cli.ListPairedClients(ctx)
		if err == nil {
			for _, c := range paired {
				if c.ID == cached.ID {
					return cached.Token, nil
				}
			}
		}
	}
	tok, summary, err := cli.MintPairedClient(ctx, "iCloud Mesh")
	if err != nil {
		return "", err
	}
	if tokPath != "" {
		if data, mErr := json.MarshalIndent(icloudCachedToken{ID: summary.ID, Token: tok}, "", "  "); mErr == nil {
			_ = os.MkdirAll(filepath.Dir(tokPath), 0700)
			tmp := tokPath + ".tmp"
			if os.WriteFile(tmp, data, 0600) == nil {
				_ = os.Rename(tmp, tokPath)
			}
		}
	}
	return tok, nil
}

func (a *app) selfHostCardForCloud() (applecloud.CloudHostCard, string) {
	if !platformDesktop || !a.server.connected || strings.TrimSpace(a.server.status.HostID) == "" {
		return applecloud.CloudHostCard{}, ""
	}
	st := a.server.status
	var eps []string
	for _, aEP := range st.Network.LANAddresses {
		if s := strings.TrimSpace(aEP); s != "" && !slices.Contains(eps, s) {
			eps = append(eps, s)
		}
	}
	for _, aEP := range st.Network.TailscaleAddresses {
		if s := strings.TrimSpace(aEP); s != "" && !slices.Contains(eps, s) {
			eps = append(eps, s)
		}
	}
	if s := strings.TrimSpace(st.Network.Address); s != "" && !slices.Contains(eps, s) {
		eps = append(eps, s)
	}
	if len(eps) == 0 {
		return applecloud.CloudHostCard{}, ""
	}
	lbl := strings.TrimSpace(st.HostLabel)
	if lbl == "" {
		lbl = strings.TrimSpace(st.Settings.Hostname)
	}
	if lbl == "" {
		lbl = "Kong Mac"
	}
	card := applecloud.CloudHostCard{
		HostID:         st.HostID,
		Label:          lbl,
		Endpoints:      eps,
		TLSFingerprint: st.Network.TLSFingerprint,
		Platform:       runtime.GOOS,
		UpdatedAtUnix:  time.Now().Unix(),
	}
	sig := card.HostID + "|" + card.Label + "|" + card.TLSFingerprint + "|" + strings.Join(card.Endpoints, ",")
	return card, sig
}

func (a *app) syncAppleCloudOnce(ctx context.Context) {
	svc := a.ensureAppleCloudBackend()
	if svc == nil {
		return
	}
	acct, err := svc.Status(ctx)
	a.cloudMesh.mu.Lock()
	if err != nil {
		a.cloudMesh.lastErr = err.Error()
		if a.cloudMesh.status.State == "" {
			a.cloudMesh.status = applecloud.AccountStatus{State: "unsupported", ContainerID: "iCloud.app.kong"}
		}
		a.cloudMesh.mu.Unlock()
		return
	}
	a.cloudMesh.status = acct
	a.cloudMesh.mu.Unlock()
	if acct.State != "available" {
		a.cloudMesh.mu.Lock()
		a.cloudMesh.lastErr = ""
		a.cloudMesh.mu.Unlock()
		return
	}

	var opErr error
	// 1. Push local desktop host card + durable paired token to CloudKit & Keychain when changed.
	card, sig := a.selfHostCardForCloud()
	localCli := a.server.client
	if card.HostID != "" && localCli != nil {
		a.cloudMesh.mu.Lock()
		needPush := sig != a.cloudMesh.lastPushSig
		a.cloudMesh.mu.Unlock()
		if needPush {
			tok, tErr := a.ensureICloudMeshToken(ctx, localCli)
			if tErr != nil {
				opErr = tErr
			} else if pErr := svc.PushSelfHost(ctx, card, tok); pErr != nil {
				opErr = pErr
			} else {
				a.cloudMesh.mu.Lock()
				a.cloudMesh.lastPushSig = sig
				a.cloudMesh.mu.Unlock()
			}
		}
	}

	// 2. Fetch peer hosts from CloudKit + Keychain and merge changed non-self entries into remoteHostStore.
	localHID := strings.TrimSpace(a.server.status.HostID)
	store := a.remoteHostStore()
	if peers, fErr := svc.FetchPeerHosts(ctx); fErr != nil {
		if opErr == nil {
			opErr = fErr
		}
	} else if store != nil {
		existing := a.remoteHostsSnapshot()
		byHID := make(map[string]kongd.HostRecord, len(existing))
		for _, h := range existing {
			if h.HostID != "" {
				byHID[h.HostID] = h
			}
		}
		for _, peer := range peers {
			hid := strings.TrimSpace(peer.Card.HostID)
			if hid == "" || (localHID != "" && hid == localHID) || len(peer.Card.Endpoints) == 0 {
				continue
			}
			lbl := strings.TrimSpace(peer.Card.Label)
			if ex, ok := byHID[hid]; ok {
				// Skip unchanged syncs cleanly; preserve user-customized label if present.
				if strings.TrimSpace(ex.Label) != "" {
					lbl = ex.Label
				}
				if slices.Equal(ex.Endpoints, peer.Card.Endpoints) &&
					ex.TLSFingerprint == peer.Card.TLSFingerprint &&
					(peer.Token == "" || ex.Token == peer.Token) {
					continue
				}
			}
			if lbl == "" {
				lbl = hid
			}
			rec := kongd.HostRecord{
				HostID:         hid,
				Label:          lbl,
				Endpoints:      slices.Clone(peer.Card.Endpoints),
				TLSFingerprint: peer.Card.TLSFingerprint,
				SSHAgent:       peer.Card.SSHAgent,
				Token:          peer.Token,
				Source:         "icloud",
			}
			if out, putErr := store.PutHost(ctx, rec); putErr == nil {
				latest := kongd.HostsListOutput{Hosts: out.Hosts, Hash: out.Hash}
				a.runHubUIUpdate(func() {
					a.applyHostsListOutput(latest)
				})
			} else if opErr == nil {
				opErr = putErr
			}
		}
	}

	// 3. Shared Tailscale Auth Key lookup + one-shot enrollment when built-in tsnet is signed out.
	tsKey, kErr := svc.LoadSharedTailscaleKey(ctx)
	if kErr != nil && opErr == nil {
		opErr = kErr
	}
	a.cloudMesh.mu.Lock()
	a.cloudMesh.sharedTSKeyPresent = strings.TrimSpace(tsKey) != ""
	shouldApplyKey := strings.TrimSpace(tsKey) != "" &&
		!a.cloudMesh.tsKeyApplied &&
		platformDesktop &&
		a.server.connected &&
		localCli != nil &&
		a.server.status.Settings.TailscaleMode == "tsnet" &&
		a.server.status.Network.State == "signed-out"
	if shouldApplyKey {
		a.cloudMesh.tsKeyApplied = true
	}
	a.cloudMesh.lastSyncAt = time.Now()
	if opErr != nil {
		a.cloudMesh.lastErr = opErr.Error()
	} else {
		a.cloudMesh.lastErr = ""
	}
	a.cloudMesh.mu.Unlock()

	if shouldApplyKey {
		next := a.server.status.Settings
		next.TailscaleEnabled = true
		next.AuthKey = strings.TrimSpace(tsKey)
		if _, err := localCli.UpdateSettings(ctx, next); err != nil {
			a.cloudMesh.mu.Lock()
			a.cloudMesh.tsKeyApplied = false
			a.cloudMesh.mu.Unlock()
		}
	}
}

func (a *app) saveSharedTailscaleKeyAsync(authKey string) {
	svc := a.ensureAppleCloudBackend()
	if svc == nil {
		return
	}
	trimmed := strings.TrimSpace(authKey)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		err := svc.SaveSharedTailscaleKey(ctx, trimmed)
		a.cloudMesh.mu.Lock()
		if err != nil {
			a.cloudMesh.lastErr = err.Error()
		} else {
			a.cloudMesh.sharedTSKeyPresent = trimmed != ""
			a.cloudMesh.lastErr = ""
		}
		a.cloudMesh.mu.Unlock()
		mygo.RunOnMain(a.invalidateAllWindows)
	}()
}
