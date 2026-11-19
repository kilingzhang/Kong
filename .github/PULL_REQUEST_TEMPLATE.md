## Why

Briefly describe the problem or request this change addresses.

## What Changes

- List the main changes and affected files.

## Impact & Verification

- [ ] `go tool mygo vet .` passes
- [ ] `./script/test.sh <affected packages>` passes
- [ ] Full `./script/test.sh` passes before release
- [ ] `cd runtime && bun test` passes
- [ ] No build artifacts (`build/`), local databases (`*.db`), or private local paths are included
- [ ] If dependency code in `vendor/` changed, `PATCHES.md` is updated
- [ ] If third-party icons, fonts, or dependencies were added, `THIRD_PARTY_NOTICES.md` and `licenses/` are updated
