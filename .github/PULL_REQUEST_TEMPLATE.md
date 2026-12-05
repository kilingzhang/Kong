## Why

Briefly describe the problem or request this change addresses.

## What Changes

- List the main changes and affected files.

## Impact & Verification

- [ ] `go tool mygo i18n check .` passes (if user-facing copy changed, `go tool mygo generate .` ran)
- [ ] `go tool mygo vet .` passes
- [ ] `./script/test.sh <affected packages>` passes
- [ ] Full `./script/test.sh` passes before release
- [ ] No build artifacts (`build/`), local databases (`*.db`), or private local paths are included
