# Codex SDK Go

This directory contains the non-test source of
`github.com/dominicnunez/codex-sdk-go` at commit
`0f80ca55be55c1af5411394bb0449c686a67035f`, including the changes from
those upstream commits:

- `da79454` configurable `StdioTransport` limits
- `885a9b1` unlimited `StdioTransport` defaults
- `0f80ca5` descendant shutdown detection

The `login`, `login/auth` and `scripts/hooks` packages are left out because
nothing in this repository imports them.

The local copy lets the repository build without depending on a personal
GitHub fork. Upstream licensing is preserved in `LICENSE.md`.
