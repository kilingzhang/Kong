# fake-agent-sdk-go

Standalone zero-dependency Go SDK that emulates a streaming coding-agent backend purely in memory with scripted turns and channel-synchronized interactive gates.

## Purpose

- Drive Kong's pure Chat UI and `L3-Client` interaction layer deterministically without launching subprocesses, opening sockets, touching disk, or waiting on timers.
- Exercise `internal/agentsvc/fake` and core session orchestration across arbitrary capability combinations (`ProviderCapabilities` and `ModelInfo`).

## Usage

1. Construct a client via `fakeagent.NewClient(fakeagent.ClientConfig{...})`.
2. Queue per-turn scripts with `client.EnqueueTurn(func(ctx context.Context, ctrl *fakeagent.TurnController) { ... })` or set a default handler via `client.OnTurn(...)`.
3. Open a session with `client.OpenSession(fakeagent.SessionConfig{...})` and call `StartTurn`, `SteerTurn`, `InterruptTurn`, or `Compact`.
