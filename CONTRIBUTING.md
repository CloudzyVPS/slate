# Contributing to Slate

Thanks for your interest — Slate is an early-stage project and contributions are welcome.

## Ground rules

- **Bugs & features:** open an issue first for anything non-trivial.
- **Keep PRs focused.** One change per PR. Run `go build ./...` and `go vet ./...` before submitting.
- **Preserve the security boundary.** This is the single most important rule:
  - `internal/web` runs **unprivileged** and must **never** touch the host directly
    (no `os/exec`, no writing system files).
  - All privileged operations go through a **typed RPC** to `internal/agent`, which runs as
    root and **re-validates every field** before acting. There must be no "run arbitrary
    command/path" operation. New capabilities = a new, narrowly-scoped, validated RPC op.
- **No new heavy dependencies** without discussion. Slate's value is being a small, single
  static binary (pure-Go only — keep it cgo-free).

## Project layout

```
cmd/slate/            entrypoint + subcommands (serve / agent / migrate / admin)
internal/web/         unprivileged HTTP UI + API (templates, handlers, sessions)
internal/agent/       privileged root agent (Unix socket RPC) + providers/
internal/store/       SQLite persistence (account_id on every tenant row)
internal/rpc/         the fixed, typed operation set shared by web and agent
deploy/               systemd units + per-service install scripts
```

## Licensing of contributions

By submitting a contribution you agree that it is licensed under the project's terms
(AGPL-3.0, with Cloudzy able to offer it under the commercial license as well).
