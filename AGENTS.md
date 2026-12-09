# Kong Engineering Notes

- **Verification scoping**: Run `go tool mygo vet .` and `./script/test.sh <affected packages>` (or `-run '<Regex>'` for root UI tests). Reserve the full `./script/test.sh` suite for releases.
- **Localization**: For user-facing strings or shortcuts, keep `locales/en.json` and `locales/zh-Hans.json` in sync, then run `go tool mygo generate .` and `go tool mygo i18n check .`.
- **Local macOS install & desktop isolation**: Never launch `/Applications/Kong.app` on the local desktop during development or touch the daily store. Install locally only via `./script/build-creation-bundle.sh --sign "$KONG_SIGN_IDENTITY" --out build/darwin-arm64/Kong.app` and `/Applications/Kong.app/Contents/Helpers/kong update install --bundle build/darwin-arm64/Kong.app --json`.
- **Release policy**: Publish macOS and iOS betas together with `./script/publish-release.sh --publish --beta`. Promote a release to stable only on explicit user request, reusing that beta's commit with updated version and build metadata.
- **Concurrent sessions**: Re-read target files right before editing, check `ps` before building or installing, and preserve unrelated uncommitted edits from sibling sessions.
- **Clean replacement**: When changing a requirement, protocol, or UI flow, delete the superseded code branches, fields, RPCs, locale keys, and retired tests in the same change.
- **Product and domain docs**: [PRODUCT.md](PRODUCT.md) holds the confirmed product vision; change it only with the user's explicit agreement. [docs/specs/README.md](docs/specs/README.md) lists the domain specs: update the matching spec when a change moves a domain boundary or invariant. Slimming agent instructions never deletes these files.
