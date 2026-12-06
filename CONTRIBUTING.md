# Contributing

## Branches and commits

- Use `feature/<name>` for new work and `bugfix/<name>` for fixes.
- Write commit messages in English.
- Keep generated build products, local agent workspaces, signing material, and
  machine-specific provisioning values out of commits.
- Use a repository-local GitHub noreply identity. Do not commit a personal
  email address:

```sh
git config --local user.name "Kong Developer"
git config --local user.email "$(gh api user --jq '"\(.id)+\(.login)@users.noreply.github.com"')"
```

## Before opening a change

```sh
go tool mygo i18n check .
go tool mygo vet .
./script/test.sh
```

When a change adds files, build tags, or platform-specific code, also run
`./script/check-build-matrix.sh`. It type-checks Windows, Linux, iOS, and the
tagged macOS builds that the macOS test run does not compile.

For user-facing copy, update every locale and run
`go tool mygo generate .` before the checks above.

## MyGo dependency

Kong's MyGo changes are maintained on the public fork referenced by the
`replace` directive in `go.mod`. Synchronize the fork with upstream and
preserve the Kong changes there. To adopt a fork revision, update the
replacement to its Go version, run `go mod tidy`, and include `go.mod` and
`go.sum` in the Kong change. Run the checks above from a clean Kong checkout.

## Native and release checks

The native build requires macOS 26 SDK and Xcode 26. Release signing requires a
Developer ID Application identity. CI checks both the Go path and the CGO,
native, and E2E build path.
