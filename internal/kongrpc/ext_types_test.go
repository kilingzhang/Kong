package kongrpc

import (
	"crypto/ed25519"
	"crypto/rand"
	"testing"
)

func TestExtensionManifestValidation(t *testing.T) {
	valid := ExtensionManifest{
		SchemaVersion: 1,
		Mechanism:     "plugin",
		Surfaces:      []string{"agent", "server", "web"},
		Runtime:       "bundle",
		ID:            "artideck",
		Name:          "Artideck",
		Version:       "1.102.9-kong.1",
		Publisher: ExtensionPublisher{
			ID:           "kong-integrations",
			Name:         "Kong Official Integration",
			UpstreamName: "Innei",
			TrustTier:    ExtTrustOfficial,
		},
		CLI: []ExtensionCLISpec{
			{Name: "artideck", Path: "kong/artideck-wrapper.sh"},
		},
		Skills: &ExtensionSkillsSpec{
			Root:           "skills",
			BootstrapSkill: "skills/using-ryugi/SKILL.md",
			ToolMapping:    "kong/kong-tools.md",
			DefaultProfile: "full_workflow",
		},
		Hooks: &ExtensionHooksSpec{
			ProjectGitignore: &ExtensionGitignoreSpec{
				Dir:   ".ryugi",
				Rules: []string{"*"},
			},
		},
		Permissions: []string{
			ExtPermCLIPath,
			ExtPermSkillsRegister,
			ExtPermHookBootstrap,
			ExtPermHookBeforeTurnStart,
			ExtPermSessionReviewWake,
			ExtPermServiceLocalHTTP,
			ExtPermFSProjectDotDirPfx + ".ryugi",
			ExtPermNetworkNPMRegistry,
		},
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("expected valid manifest, got error: %v", err)
	}

	// Reject reserved command shadowing (e.g. "kong" or "git").
	shadow := valid
	shadow.CLI = []ExtensionCLISpec{{Name: "kong", Path: "bin/kong"}}
	if err := shadow.Validate(); err == nil {
		t.Fatal("expected reserved CLI command 'kong' to be rejected")
	}

	// Reject path traversal in CLI or skill paths.
	escape := valid
	escape.CLI = []ExtensionCLISpec{{Name: "artideck", Path: "../outside.sh"}}
	if err := escape.Validate(); err == nil {
		t.Fatal("expected path traversal in CLI path to be rejected")
	}

	// Reject unknown permissions.
	badPerm := valid
	badPerm.Permissions = []string{"root.arbitrary_exec"}
	if err := badPerm.Validate(); err == nil {
		t.Fatal("expected unknown permission to be rejected")
	}
}

func TestReleaseAttestationSignVerifyAndDowngradeGuard(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	policy := ExtensionTrustPolicy{
		TrustedKeys: map[string]ed25519.PublicKey{
			"test-key-1": pub,
		},
		MinSafeVersions: map[string]string{
			"artideck": "1.100.0",
		},
	}

	att := ReleaseAttestation{
		SchemaVersion: 1,
		KeyID:         "test-key-1",
		PluginID:      "artideck",
		Version:       "1.102.9-kong.1",
		OS:            "darwin",
		Arch:          "arm64",
		ArchiveName:   "artideck-1.102.9-kong.1-darwin-arm64.tar.gz",
		ArchiveSHA256: "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
		ArchiveSize:   4096,
		PublishedAt:   "2026-11-23T00:00:00Z",
	}
	if err := SignAttestation(&att, priv); err != nil {
		t.Fatalf("sign attestation: %v", err)
	}

	if err := VerifyReleaseAttestation(ReleaseAttestationVerifyInput{
		Attestation: att, Policy: policy, WantPluginID: "artideck", WantOS: "darwin", WantArch: "arm64",
		ActualSHA256: att.ArchiveSHA256, ActualSize: 4096, CurrentVersion: "1.102.8",
	}); err != nil {
		t.Fatalf("verify valid upgrade attestation: %v", err)
	}

	// Reject downgrade when allowDowngrade=false.
	if err := VerifyReleaseAttestation(ReleaseAttestationVerifyInput{
		Attestation: att, Policy: policy, WantPluginID: "artideck", WantOS: "darwin", WantArch: "arm64",
		ActualSHA256: att.ArchiveSHA256, ActualSize: 4096, CurrentVersion: "1.103.0",
	}); err == nil {
		t.Fatal("expected downgrade to be rejected without allowDowngrade")
	}
	if err := VerifyReleaseAttestation(ReleaseAttestationVerifyInput{
		Attestation: att, Policy: policy, WantPluginID: "artideck", WantOS: "darwin", WantArch: "arm64",
		ActualSHA256: att.ArchiveSHA256, ActualSize: 4096, CurrentVersion: "1.103.0", AllowDowngrade: true,
	}); err != nil {
		t.Fatalf("expected downgrade with allowDowngrade=true to pass, got: %v", err)
	}

	// Reject tampered version or OS.
	tampered := att
	tampered.OS = "linux"
	if err := VerifyReleaseAttestation(ReleaseAttestationVerifyInput{
		Attestation: tampered, Policy: policy, WantPluginID: "artideck", WantOS: "linux", WantArch: "arm64",
		ActualSHA256: att.ArchiveSHA256, ActualSize: 4096,
	}); err == nil {
		t.Fatal("expected tampered OS to fail signature check")
	}

	// Reject revoked version below MinSafeVersions floor.
	revoked := att
	revoked.Version = "1.99.0"
	if err := SignAttestation(&revoked, priv); err != nil {
		t.Fatalf("sign revoked: %v", err)
	}
	if err := VerifyReleaseAttestation(ReleaseAttestationVerifyInput{
		Attestation: revoked, Policy: policy, WantPluginID: "artideck", WantOS: "darwin", WantArch: "arm64",
		ActualSHA256: att.ArchiveSHA256, ActualSize: 4096,
	}); err == nil {
		t.Fatal("expected version below MinSafeVersions to be rejected")
	}
}

func TestBuiltInCatalogAndProjectOverrides(t *testing.T) {
	cat := BuiltInExtensionCatalog()
	if len(cat) == 0 || cat[0].ID != "artideck" || cat[0].Name != "Artideck" || cat[0].UpstreamAuthor != "Innei" {
		t.Fatalf("unexpected built-in catalog: %+v", cat)
	}

	f := false
	rec := ExtensionRecord{
		ID:      "artideck",
		Enabled: true,
		State:   ExtStateActive,
		Settings: map[string]string{
			"skills_profile": "full_workflow",
			"open_mode":      "timeline_card_only",
		},
		ProjectOverrides: map[string]ExtensionProjectOverride{
			"proj-legacy": {
				Enabled: &f,
			},
			"proj-light": {
				Settings: map[string]string{
					"skills_profile": "artifacts_only",
				},
			},
		},
	}
	if !rec.EffectiveEnabledForProject("proj-main") {
		t.Fatal("expected proj-main enabled")
	}
	if rec.EffectiveEnabledForProject("proj-legacy") {
		t.Fatal("expected proj-legacy disabled via override")
	}
	if got := rec.EffectiveSetting("proj-main", "skills_profile", ""); got != "full_workflow" {
		t.Fatalf("expected full_workflow for proj-main, got %q", got)
	}
	if got := rec.EffectiveSetting("proj-light", "skills_profile", ""); got != "artifacts_only" {
		t.Fatalf("expected artifacts_only for proj-light, got %q", got)
	}
}
