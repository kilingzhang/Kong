# L3 Engineering Architecture Specification: Kong Zero Self-Signing Self-Editing Product Architecture

- **Status**: Superseded by [creation-and-observability.md](creation-and-observability.md) and [extensions.md](extensions.md) (Creation Mode slot/canary baseline retained in `internal/creation`; `self-dev`, `codexsvc`, and `moejs` plugins retired)
- **Complexity**: `L3 High-Risk / Architectural`
- **Date**: 2026-11-15

> 2026-11-17 naming and directory update: the working directory is now `<StateDir>/creation`, and legacy `<StateDir>/self-dev` is not migrated. Build commands use `kong creation ...`, read-only inspection uses `kong inspect ...`, and the CLI helper is `Contents/Helpers/kong`. The old `kong-selfdev` helper has been removed. Historical paths and helper names below are read with that change in mind.

---

## 1. Why (Background and Non-Negotiable Constraints)

1. **Self-modification is a first-class product feature**: after installing `/Applications/Kong.app` from the website or a DMG, a non-developer user should be able to read, modify, test, and rebuild Kong's own Go UI and business code through a built-in agent session, then switch to the new build in about 1 second without noticing.
2. **Never degrade to user-side self-signing or re-signing**: the user's machine always runs the official `/Applications/Kong.app` signed with `Developer ID Application: Example Developer (XXXXXXXXXX)` and notarized by Apple. Never fall back to `codesign --sign -`. An ad-hoc signature loses `TeamIdentifier`, which breaks the native macOS 26+ `NSGlassEffectView` liquid glass material, and every `cdhash` change resets notifications, file access, accessibility, and other TCC permissions.
3. **Never depend on Xcode or Apple CLT**: `/usr/bin/{clang,ld,ar,dsymutil,strip,git,...}` on a normal Mac are hard links to `xcrun` install-prompt stubs. Clicking "Modify Kong" or managing patches and upgrade migration must never trigger the `xcode-select --install` prompt.
4. **Two extension tiers (`moejs` lightweight plugin layer vs Go feature patch stack)**:
   - **Tier 1 (`internal/kongd/{plugin_moejs.go,script_moejs.go}` `moejs` plugin layer)**: for shortcuts, automation hooks, and custom `kongd` RPC methods. It reloads in milliseconds with no compilation and has zero conflicts with official upgrades.
   - **Tier 2 (Go source feature patch stack `FeaturePatch`)**: for modifying the core immediate-mode UI (root `package main`) and the `kongd` and `codexsvc` kernel. It compiles paired slots `libKongCore.dylib` plus `kong`. Each user self-modification is saved as an independent feature patch with intent metadata and gate receipts, avoiding one unupgradable giant branch.

---

## 2. Empirical Verification Baseline (Hard Data Verified in Practice)

Before implementation, this architecture passed two rounds of real-machine and virtual-machine experiments with no residual state. **No critical path contains an unresolved technical assumption**:

### 2.1 Signed Loading and Security Boundary on `verification-mac` (SIP and TCC Enabled)

- **Environment**: `verification-mac`, `macOS 27.2` (`BuildVersion: 26B123`, `arm64`), `csrutil status: enabled`, `spctl --status: assessments enabled`.
- **Results**:
  - A pure C thin host signed with `XXXXXXXXXX`, using `--options runtime` and declaring `com.apple.security.cs.disable-library-validation = true`, can `dlopen` a `-buildmode=c-shared` `.dylib` from an external directory with no prompt, whether launched directly or through `/usr/bin/open -W -n`. The `.dylib` carried only the default Go and `lld` signature (`flags=0x20002(adhoc,linker-signed)`, `TeamIdentifier=not set`, zero `com.apple.quarantine`) and returned `exit=0`.
  - The host process kept `TeamIdentifier=XXXXXXXXXX`, `KongMain` ran on OS Thread 0 (`pthread_main_np()=1`), `NSGlassEffectView` rendered natively, and the `syspolicy_check notary-submission` preflight passed.
  - Negative controls confirmed the boundary: removing the `.dylib` signature with `codesign --remove-signature`, or disabling `disable-library-validation` on the host, was rejected by the kernel (`exit=15`). `dlopen("/dev/fd/3")` failed after `unlink()` because `dyld` still resolves the path. Accessing the Data Protection Keychain without an `embedded.provisionprofile` returned `-34018`.

### 2.2 Seatbelt, a Clean Tart VM Without Xcode or CLT, and an End-to-End Canary Loop (2026-11-15)

- **Local Seatbelt (`sandbox-exec`) preflight**: with `/Library/Developer`, `/Applications/Xcode.app`, `/opt/homebrew`, and all `/usr/bin/*` CLT stubs masked, a complete reconstructed copy of the Kong source built `seatbelt.dylib` (`27M`, passed `codesign --verify`, exported `_KongMain`).
- **Clean macOS VM (`tart` headless `--no-graphics`)**:
  - Image: `macos-tahoe-base` (`macOS 26.5`, `BuildVersion: 25F71`, `RELEASE_ARM64_VMAPPLE arm64`).
  - After `rm -rf /Library/Developer /Applications/Xcode*.app /opt/homebrew` and `xcode-select -r`, verification confirmed `/Library/Developer` did not exist, `xcode-select -p` exited nonzero, and `/usr/bin/clang --version` failed with `No developer tools were found`.
  - The build used portable Go `1.27.3`, `vendor/` (658 module directories, offline `-mod=vendor`), `zig-aarch64-macos-0.14.1.tar.xz` (`45,903,552` bytes, SHA-256 `39f3dc5e79c22088ce878edc821dedb4ca5a1cd9f5ef915e9b3cc3053e8faefa`, `359M` extracted), and a `1,798` byte clean-room `.tbd` v4 stub.
  - **Cold build took `35s`** and produced a `28,017,986` byte `libKongCore.dylib`.
  - **No `/usr/bin/codesign` call was needed**: `zig cc` used the underlying `ld64.lld` (arm64 defaults to `-adhoc_codesign`) and the Go linker `machoCodeSign` produced a valid Mach-O signature directly: `CodeDirectory v=20400 size=217310 flags=0x20002(adhoc,linker-signed)`, `CDHash=51f053076f1bc83e6f27ad0627f2710690873017`. `codesign --verify --verbose=4` returned `valid on disk` and `satisfies its Designated Requirement`.
  - `otool -L` showed only these dependencies: `/usr/lib/libresolv.9.dylib`, `/System/Library/Frameworks/CoreFoundation.framework/Versions/A/CoreFoundation`, `/System/Library/Frameworks/Security.framework/Versions/A/Security`, and `/usr/lib/libSystem.B.dylib`. `nm -gU` confirmed `_KongMain` (`0000000000a3bd74 T _KongMain`).
- **Loading the unsigned `.dylib` in a canary window on `verification-mac` (`macOS 27.2`, `26B123`)**:
  - The untouched `libKongCore.dylib` produced by the VM (`Signature=adhoc`, `TeamIdentifier=not set`, no quarantine attribute) was deployed into an isolated state directory on `verification-mac`. `KongHostSmoke.app`, signed with `XXXXXXXXXX` (`--options runtime --timestamp` plus `disable-library-validation`), launched it through `/usr/bin/open -W -n` with `material: 0` native glass enabled in preferences.
  - Result: **`open` exited `0` with zero TCC prompts**. Host logs confirmed `TeamIdentifier=XXXXXXXXXX Flags=0x10000 pthread_main_np=1` before and after loading. The real GUI canary printed `KONG_CANARY_OK core_build_id=clt-free-vm-1 slot=slot-a windows=1`.
- **Full-repository regression after the refactor**: an isolated refactor copy (root `package kongapp`, and so on) passed `CI=true CGO_ENABLED=0 go test -mod=vendor -count=1 ./...` in full (`kong` `109.217s`, `kong/internal/codexsvc` `1.074s`, `kong/internal/kongd` `2.444s`, `kong/internal/testpreview` `0.177s`).
- **Verified reproducible `cc-wrap.sh` and the three `.tbd` v4 stubs**:

```zsh
#!/bin/zsh
set -eu
SMOKE_ROOT="${0:A:h}"
ZIG_BIN="$SMOKE_ROOT/zig/zig-aarch64-macos-0.14.1/zig"
SYSROOT="$SMOKE_ROOT/sysroot"

typeset -a out
skip_next=0
for arg in "$@"; do
  if (( skip_next )); then
    skip_next=0
    continue
  fi
  if [[ "$arg" == "-arch" ]]; then
    skip_next=1
    continue
  fi
  out+=("$arg")
done

exec "$ZIG_BIN" cc -target aarch64-macos.13.0 \
  -L"$SYSROOT/usr/lib" \
  -F"$SYSROOT/System/Library/Frameworks" \
  "${out[@]}"
```

```yaml
# sysroot/usr/lib/libresolv.9.tbd (create a symlink in the same directory: libresolv.tbd -> libresolv.9.tbd)
--- !tapi-tbd
tbd-version:     4
targets:         [ arm64-macos, arm64-maccatalyst, arm64e-macos, arm64e-maccatalyst ]
install-name:    '/usr/lib/libresolv.9.dylib'
current-version: 1
exports:
  - targets:         [ arm64-macos, arm64-maccatalyst, arm64e-macos, arm64e-maccatalyst ]
    symbols:         [ _res_9_nclose, _res_9_ninit, _res_9_nsearch ]
...
```

```yaml
# sysroot/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation.tbd
--- !tapi-tbd
tbd-version:     4
targets:         [ arm64-macos, arm64-maccatalyst, arm64e-macos, arm64e-maccatalyst ]
install-name:    '/System/Library/Frameworks/CoreFoundation.framework/Versions/A/CoreFoundation'
current-version: 1
exports:
  - targets:         [ arm64-macos, arm64-maccatalyst, arm64e-macos, arm64e-maccatalyst ]
    symbols:         [ _CFArrayAppendValue, _CFArrayCreateMutable, _CFArrayGetCount,
                       _CFArrayGetValueAtIndex, _CFDataCreate, _CFDataGetBytePtr,
                       _CFDataGetLength, _CFDateCreate, _CFDictionaryGetValueIfPresent,
                       _CFEqual, _CFErrorCopyDescription, _CFErrorGetCode,
                       _CFNumberGetValue, _CFRelease,
                       _CFStringCreateExternalRepresentation, _CFStringCreateWithBytes ]
...
```

```yaml
# sysroot/System/Library/Frameworks/Security.framework/Security.tbd
--- !tapi-tbd
tbd-version:     4
targets:         [ arm64-macos, arm64-maccatalyst, arm64e-macos, arm64e-maccatalyst ]
install-name:    '/System/Library/Frameworks/Security.framework/Versions/A/Security'
current-version: 1
exports:
  - targets:         [ arm64-macos, arm64-maccatalyst, arm64e-macos, arm64e-maccatalyst ]
    symbols:         [ _SecCertificateCopyData, _SecCertificateCreateWithData,
                       _SecPolicyCreateSSL, _SecTrustCopyCertificateChain,
                       _SecTrustCreateWithCertificates, _SecTrustEvaluate,
                       _SecTrustEvaluateWithError, _SecTrustSetVerifyDate ]
...
```

---

## 3. Orthogonal Intention Groups

### Group 1: `[Preparatory Refactor]` In-Place `kong_core` Build Tag Split and Pure-Go Daemon Separation

- **Scope**:
  1. Keep the repository root as `package main` ([mygo.json](../../mygo.json) still points at `"."`, all 6 `//go:embed resources/...` paths, `locales/catalog_gen.go`, and the full root test suite remain conflict-free). Move the [server_cli.go](../../server_cli.go) implementation into `internal/servercli` (exporting `Run(args []string) (bool, int)`). Use `//go:build !kong_core` ([server_cli.go](../../server_cli.go)) and `//go:build kong_core` (`server_cli_stub.go`) so the `libKongCore.dylib` build automatically strips `kongd.NewServer`, and add a pure-Go `cmd/kong/main.go`.
  2. Add `var CoreBuildID = "factory"` to [main.go](../../main.go), injected at build time through `-X main.CoreBuildID=...` and decoupled from `kongd.Version` in [paths.go](../../internal/kongd/paths.go#L26), so UI-only changes do not trigger server-incompatibility warnings in [server_settings.go](../../server_settings.go#L66) and [tray.go](../../tray.go#L108). Add `LaunchOptions{Slot, Canary, CanaryUserDataDir, CanaryOutPath, RestoreSnapshotPath, BootFallbackReason, UpgradedFromSlot}`, refactor `runMain(args []string, opts LaunchOptions)`, and apply `mygo.App.SetPath(mygo.PathUserData, ...)` before `mygo.App.Run()`.
  3. Extract an interface into `internal/kongd/tailnet_iface.go` for [tailnet.go](../../internal/kongd/tailnet.go) and `tailnet_test.go`, add `//go:build !kong_core`, and provide `internal/kongd/tailnet_stub.go` (`//go:build kong_core`). This makes `-tags kong_core` fully independent of `github.com/tailscale/certstore` (`-x objective-c`) and `kongd.NewServer`.
  4. Change `helperRuntimeFiles` in [staging.go](../../internal/kongd/staging.go#L25-L94) to skip copying `libKongCore.dylib` and return without copying when the executable is `kong`, so `kong` ships independently as a lightweight pure-Go helper.
- **Invariant**: the build-tag split and daemon separation is **100% behavior-preserving**. `go tool mygo i18n check .`, `go tool mygo generate .`, `go tool mygo vet .`, and `CI=true CGO_ENABLED=0 go test -count=1 ./...` all pass and the developer `go tool mygo dev` flow keeps working.

### Group 2: `[Host & Core Runtime]` Immutable Signed Thin Host `cmd/kong-host`, `core_export_darwin.go`, and Hijack-Proof Guards

- **Scope**:
  1. Add a pure C/ObjC launcher `cmd/kong-host/src/main.m`. It must never be written in Go, avoiding dual Go runtime signals and Mach port conflicts between the host and the `.dylib`. Link only `CoreFoundation`, `Security`, and `CoreGraphics`, build it as `Contents/MacOS/Kong`, and sign it with `XXXXXXXXXX` plus Hardened Runtime and `com.apple.security.cs.disable-library-validation`. **Never add** `allow-dyld-environment-variables`, `allow-unsigned-executable-memory`, or `get-task-allow`.
  2. When `argv[1]` is `server`, `api`, or `plugin`, take the fast path and `execv` the resolved `kong`.
  3. Accept only the closed whitelist `--slot={factory,slot-a,slot-b,pending}`. Never accept arbitrary paths or environment overrides for the dylib. `--slot=pending` **must be passed together with `--canary`** for one-shot canary verification. For non-`factory` slots, read the 256-bit `K_host` from the Keychain first, preferring the Data Protection Keychain and falling back to the Login Keychain on `-34018` when no provisioning profile exists. If the Keychain is locked or missing, fail directly and fall back to `factory`. Verify `<StateDir>/self-dev/builds/<slot>/manifest.json` with a constant-time `timingsafe_bcmp` HMAC-SHA256 check over `{v, slot, build_id, base_version, src_sha256, dylib_sha256, dylib_cdhash, server_sha256, bundle_id, team_id, hmac_sha256}`. Combine this with `open(..., O_NOFOLLOW)`, `0700` directory ownership checks, rejection of `com.apple.quarantine`, `fstat == lstat`, and Mach-O `LC_LOAD_DYLIB` and `LC_CODE_SIGNATURE` validation.
  4. **Paired-app coordination and instant official-upgrade fallback**: write `CFBundleShortVersionString` and `KongSourceSHA256` into `Kong.app/Contents/Info.plist`. When `cmd/kong-host` detects that a slot's `manifest.json` `base_version` or `src_sha256` does not match the installed `Kong.app`, **fall back to the factory `Contents/Frameworks/libKongCore.dylib` in 0.1s and launch immediately** without blocking startup. Inject `KONG_BOOT_FALLBACK_REASON=official_upgrade:<old>-><new>` and `KONG_UPGRADED_FROM_SLOT=<slot>` so the UI can guide a background replay of the feature patch stack. Likewise, if signature verification fails, if a `Boot Sentinel` shows two consecutive launches failed to reach Ready, or if Option is held during launch, **fall back unconditionally to `factory`**. If the slot binds a slot-specific `kong`, inject `KONG_SERVER_BIN=<StateDir>/self-dev/builds/<slot>/kong` under the same guards; otherwise point at `<bundle>/Contents/Helpers/kong`. Call `KongMain(argc, argv)` after `dlopen` on OS Thread 0.
  5. Add root `core_export_darwin.go` (`//go:build kong_core && darwin && cgo`) calling `runtime.LockOSThread()` and `runMain` on OS Thread 0.
- **Invariant**: when `Kong.app` loads any locally rebuilt slot, upgrades to a new version, or falls back to factory, the process keeps `TeamIdentifier=XXXXXXXXXX`, `pthread_main_np()=1`, native `NSGlassEffectView`, and uninterrupted TCC grants. Any manifest or signature failure or official upgrade switches without pain within 1 second.

### Group 3: `[Hermetic Toolchain, Feature Patch Stack & Self-Dev Helper]` Zero-CLT Portable Toolchain, `internal/selfdev`, and `kong-selfdev`

- **Scope**:
  1. Standardize the slot layout as `<StateDir>/self-dev/builds/{slot-a,slot-b,pending}/libKongCore.dylib`, sharing the directory with the paired `kong` and `manifest.json`.
  2. Add `internal/selfdev/` to manage an on-demand, bootstrapped portable toolchain (Go `1.27.3` SDK, `vendor/`, SHA-256-verified official `zig-aarch64-macos-0.14.1`, the verified `cc-wrap` plus three `.tbd` v4 stubs, and the pure-Go `Contents/Helpers/mygo`). Use the standard library `archive/tar` plus the existing `klauspost/compress/zstd` and `ulikunitz/xz` modules from `go.mod` to extract `Contents/Resources/src.tar.zst`, with **zero `/usr/bin/git` CLI dependency throughout**:
     - `<StateDir>/self-dev/objects/` and `baselines/<version>.json` store immutable official source baselines as `factory/<version>`.
     - `<StateDir>/self-dev/features/index.json` and `<id>.json` store every self-modification as an independent **feature patch (`FeaturePatch`)** recording `ID`, `Slug`, `Title`, `PromptSummary`, `BaseVersion`, `BaseSrcSHA256`, `Enabled`, `Status` (`active|disabled|needs_adaptation|upstreamed`), `UpstreamedInVersion`, `PatchID`, `Files []FileDelta`, and `GateReceipt`.
     - A pure-Go Myers diff plus three-way line merge engine (`diff3`) deterministically composes `<StateDir>/self-dev/repo` from the current baseline plus every enabled `FeaturePatch`.
     - `MigrateStackToBaseline(oldVersion, currentVersion)` replays three-way merges patch by patch after an official upgrade. If a patch merges to zero or its `PatchID` matches the new official version, retire it as `Status="upstreamed"`. If there is a semantic or block conflict, isolate it as `Status="needs_adaptation"` and never write `<<<<<<<` into `repo/`. Generate a `BuildAdaptationPrompt` for the agent to replay the original intent. All other clean patches stay active.
     - `ExportContributionBundle(featID, destDir)` exports a sanitized standard `git format-patch -1` `.patch` bundle and a Gate receipt `receipt.json`, stripping `$HOME` and `StateDir` absolute paths. Optionally pair with `gh pr create` to open an upstream PR.
  3. Package an independent pure-Go helper `Contents/Helpers/kong-selfdev` and ship the pure-Go `Contents/Helpers/mygo` (`CGO_ENABLED=0` build of `github.com/egoist/mygo/cmd/mygo`). Together with `internal/selfdev`, it provides four automated gates:
     - **Gate 0**: verify the diff between `repo/` and the current composed baseline and reject out-of-bounds changes to `cmd/kong-host/`, `cmd/kong/`, `cmd/kong-selfdev/`, `internal/selfdev/trust*`, signing configuration, or symlinks that escape the workspace.
     - **Gate 1**: with `GOFLAGS="-mod=vendor -buildvcs=false"`, run `<helpers>/mygo i18n check .`, `generate .`, and `vet .` (regenerating `locales/catalog_gen.go` and checking Native UI lifecycle), plus `CI=true CGO_ENABLED=0 CC=false go test -mod=vendor -buildvcs=false -count=1 ./...`.
     - **Gate 2**: with the verified parameters `CGO_ENABLED=1 CC=<toolchain>/cc-wrap go build -mod=vendor -buildmode=c-shared -tags kong_core -buildvcs=false -trimpath -ldflags "-s -w -X main.CoreBuildID=<id>" .`, build `builds/pending/libKongCore.dylib`. When the diff touches `internal/{kongd,codexsvc,servercli,selfdev}`, also build the pure-Go (`CGO_ENABLED=0`) `builds/pending/kong`.
     - **Gate 3**: launch an isolated instance with `--slot=pending --canary`, using its own `KONG_STATE_DIR`, `KONG_PREFERENCES_PATH`, and `mygo.App.SetPath(mygo.PathUserData, ...)`. Within a 10s timeout, verify window creation and a health receipt, then exit cleanly.
  4. **No confused-deputy signing authority**: `kong-selfdev` never reads the Keychain `K_host`. Only the active, authenticated `Kong.app` main process reads `K_host` to sign `manifest.json` for a target slot after the user confirms the change.
- **Invariant**: on a clean macOS without Xcode, `/Library/Developer`, or `/usr/bin/git`, the system can complete source extraction, patch-stack composition, modification verification, `.dylib` build, canary launch, per-patch official-upgrade migration, and standard `.patch` export entirely offline, with zero `xcrun` prompts.

### Group 4: `[Agent Sandbox & Continuity]` Isolated `self_edit` Sessions, Architecture Injection, and About-1-Second Live Switching

- **Scope**:
  1. Add the `"self_edit"` role to `Session.Role` in [types.go](../../internal/codexsvc/types.go#L51). In the frontend, [codex_ui.go](../../codex_ui.go#L481) `codexSidebarShelfBuckets` and the normal project picker hide this role and keep it inside the dedicated Self-Edit surface.
  2. In `ensureThreadForSession` in [service.go](../../internal/codexsvc/service.go#L785), inject `DeveloperInstructions` for `Role == "self_edit"` in both `Thread.Start` and `Thread.Resume`. The instructions cover the repository structure (`kongapp`, `internal/{codexsvc,kongd,selfdev}`, `locales/`, `shortcuts-actions.json`), i18n, UI, scrolling and zero-idle-cost invariants, the gate verification commands, the list of protected paths, and the `BuildAdaptationPrompt` guidance for upgrade conflicts.
  3. Register the control-plane RPCs `selfdev.{status,bootstrap,toolchain.setup,build,feature.toggle,feature.export_patch,migration.adapt}` in `internal/kongd` and broadcast `"selfdev_changed"` only when the serialized state changes (strict dirty checks and zero background polling).
  4. Continuity when applying a new slot: save `WorkspaceLayout`, each pane's scroll `Y`, and unsent drafts to `ui_snapshot.json`. If `server_sha256` is unchanged, **keep `kongd` alive** so Codex sessions in other workspaces are not interrupted. Only call `a.disconnectServerClient()`, set `a.allowQuit = true` to bypass the hide interception in [tray.go](../../tray.go#L51), launch `/usr/bin/open -n -a ... --args --slot=<target> --restore-snapshot <path>`, and quit the old UI. If `server_sha256` changed, the UI card states that the daemon must restart, and the new slot's paired `kong` takes over after shutdown.
- **Invariant**: switching slots after UI or client-only changes takes about 1 second and does not interrupt AI turns in other workspaces. Window splits, tabs, and drafts restore exactly.

### Group 5: `[Product UI & i18n]` Three "Modify Kong" Product Entries, Build Cards, and Feature Patch Timeline

- **Scope**:
  1. **Three entry points**: [codex_ui.go](../../codex_ui.go#L649-L693) `renderCodexSidebarFooter` adds `sidebar-self-edit-btn` and a slot and upgrade-migration status dot. [codex_palette.go](../../codex_palette.go#L68-L100) `Cmd+K` adds `Modify Kong…`, `Version Timeline`, and `Switch to Factory`. [settings.go](../../settings.go#L27,L394,L407) upgrades the `developer` category to "Self-Evolution Center" and adds the `self_edit_timeline` subpage.
  2. First-run portable toolkit download and extraction inline progress card, with retry handling for offline and low-disk conditions.
  3. [codex_ui.go](../../codex_ui.go#L1752,L2568) and `self_edit_ui.go` support an interactive `self_edit_build` result card. Failures expand logs or hand the issue to the AI for repair. Success shows `i18n ✓ · vet ✓ · tests ✓ · canary ✓` plus `[Apply new version (~1s seamless restart)]`, `[View changes]`, and `[Contribute upstream]`.
  4. The version and patch timeline shows a `Factory` anchor and an independent card for each `FeaturePatch`, with per-item enable switches, status labels (active, disabled, needs adaptation, upstreamed), inline collapsible diff, and one-click **`[Contribute upstream]`** (exporting a sanitized `git format-patch` and copying the path hint, optionally with `gh pr create`). When an official upgrade is installed, show a non-blocking top migration banner, mark conflicting patches `needs_adaptation`, and offer **`[AI adapt to the new version from original intent]`** and **`[Disable this change]`**.
  5. Update [locales/en.json](../../locales/en.json), [locales/zh-Hans.json](../../locales/zh-Hans.json), [resources/reference/shortcuts-actions.json](../../resources/reference/shortcuts-actions.json), and `searchKeywordsDeveloper` in the same change, strictly following `Animation Style: Off`, Reduce Motion, and the `TrackScroll` scroll-lock invariants.
- **Invariant**: `go tool mygo i18n check .` passes. Stage 1 `ui.Tester` headless snapshots pass, and Stage 2 on `verification-mac` passes a full interaction walkthrough in both languages (`en` and `zh-Hans`) and with animation switches.

### Group 6: `[Release Packaging]` Official Release Packaging Update

- **Scope**: update the release packaging script and directory layout. Build `cmd/kong-host` as `Contents/MacOS/Kong`, `cmd/kong-core` and native Swift modules (`libWindowchrome.dylib`, `libNotices.dylib`) into `Contents/Frameworks/`, and pure-Go helpers (`cmd/kong`, `cmd/kong-selfdev`, `mygo`) into `Contents/Helpers/`. Archive clean source and `vendor/` as `Contents/Resources/src.tar.zst` and write `KongSourceSHA256` into `Info.plist`. Sign from the inside out with `XXXXXXXXXX` using `--options runtime --timestamp`, then preflight with `codesign --verify --deep --strict` and `syspolicy_check notary-submission`.
- **Invariant**: the resulting `Kong.app` passes `codesign --verify --deep --strict` and `syspolicy_check notary-submission`, and its total size does not exceed the current installer.

---

## 4. Rollout and Rollback Ordering, Impact, and Non-Goals

### 4.1 Implementation Order and Independently Reversible Steps

- **Strict order**: `Group 1` (pure structural split) → `Group 2` (host and core dual-binary loading + Keychain HMAC + instant upgrade fallback) → `Group 3` (toolchain bundle + `FeaturePatch` stack + `kong-selfdev` four gates) → `Group 4` (`self_edit` sandbox + snapshot switching) → `Group 5` (UI entries, cards, patch timeline, upgrade migration banner, contribution flow, i18n) → `Group 6` (release packaging and signing notarization).
- **Per-group rollback**: Group 1 does not change any product binary shape and can be reverted as a whole. From Group 2 onward, any abnormal test or launch result can be rolled back without loss by pointing `mygo.json` back to direct compilation and forcing the host to `--slot=factory`, returning to the traditional single-bundle behavior.

### 4.2 Impact (Shared Contracts and Parallel Development Hot Spots)

- **High-collision shared areas**: `internal/codexsvc` (`types.go`, `service.go`), `internal/kongd` (`paths.go`, `staging.go`, `server.go`), `codex_ui.go`, `main.go`, `tray.go`, and `locales/*.json`. Before landing, ensure sessions editing root `*.go`, `internal/codexsvc`, and `internal/kongd` in parallel have settled, then land group by group.
- **Version and baseline contract**: keep `CoreBuildID` (UI and frontend hot-evolution identity), `kongd.Version` and `kongd.APIRevision` (protocol compatibility identity), and `KongSourceSHA256` (official packaged source baseline identity) distinct.
- **Test contract**: the repository follows the two-stage path continuously: Stage 1 (`CI=true`, `ui.Tester`, PNG captures) and Stage 2 (`cua-pool` plus `-tags e2e` `mygo-automation`).

### 4.3 Non-Goals and Explicit Security Boundaries

- **No cross-platform host self-compilation**: this design is locked to `darwin/arm64` (Apple Silicon Mac). Non-macOS and Intel setups keep read-only operation or traditional source development.
- **Zero `/usr/bin/git` CLI and external dependencies**: the patch stack, three-way merge, and standard `.patch` export are implemented in pure Go inside `internal/selfdev`. No heavy dependency such as `go-git/v5` is introduced, and Apple CLT prompts never appear.
- **No shortcuts that skip hardware signature verification**: there is no user self-signing entry point, no dangerous entitlement such as `allow-dyld-environment-variables`, and no CLI or RPC that issues `manifest.json`.
- **Known macOS same-UID TOCTOU boundary**: testing confirmed that `dyld` rejects a pure-fd `dlopen()` after `unlink()`. Under an extreme threat model, a local malicious process that already has code execution as the same user could theoretically race a path `rename()` in the microsecond window between the `lstat` check and the `dlopen` mapping. HMAC, Keychain, `O_NOFOLLOW`, and `0700` fully block silent on-disk tampering and cross-process RPC induction, but runtime contention across the same Unix UID kernel boundary is outside the scope of user-space signature defense.

---

## 5. Execution and Review Contract

1. Implement strictly in the order **Group 1 → Group 2 → Group 3 → Group 4 → Group 5 → Group 6**, one Intention Group at a time. After each Group, run the full Stage 1 suite against its `Invariant` (`go tool mygo i18n check .`, `go tool mygo generate .`, `go tool mygo vet .`, `CGO_ENABLED=0 go test -count=1 ./...`) plus any necessary Stage 2 verification before moving on. Each Group should ideally form one atomic commit.
2. If implementation requires breaking a current `Non-Goals` item or changing a shared contract or file not listed in the Group's `Scope`, split out or declare a new Intention Group first. Never mix unrelated refactoring or formatting noise into a single change.
