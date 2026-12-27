<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/ops-lockup-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="assets/ops-lockup-light.svg">
    <img alt="ops" src="assets/ops-lockup-light.svg" width="240">
  </picture>
</p>

**Status:** `experimental`

Minimal `ops/v1` HTTP operations contract (OpenAPI + JSON Schema) and single-binary Go MCP server bridging agentic callers (`hermes`) to owned apps, `surgat`, and third-party webhooks/Forgejo Actions.

## What `ops` Provides

- **`ops/v1` Contract (`spec/ops-v1/`):** A 3-endpoint (+ optional log tail) plain REST JSON contract (`GET /ops/v1/actions`, `POST /ops/v1/actions/{action_id}/runs`, `GET /ops/v1/runs/{run_id}`, `GET /ops/v1/runs/{run_id}/logs?tail=N`) so owned apps stay decoupled from MCP SDK churn.
- **Go MCP Server (`ops`):** Single static binary supporting both `stdio` and `Streamable HTTP` transports, translating `ops/v1` backends and adapters into MCP tools/resources:
  - **Native `ops/v1` backend:** Auto-discovers actions on startup/refresh via `GET /ops/v1/actions`.
  - **`surgat` adapter:** Read/queue-only bridge over `surgat`'s `/api/config/public` and `/api/jobs` that always returns `pending_approval` + `approve_url` and **never** calls `/approve`.
  - **Generic `webhook` / `forgejo_dispatch` adapter:** Triggers third-party tools (e.g. Renovate, Forgejo Actions) without forking them.
  - **Optional outbound `hermes-bridge` notifier:** Per-backend opt-in (forbidden for `surgat`) watcher that polls triggered async runs and POSTs HMAC-SHA256 signed completion/failure webhooks to `hermes-bridge`.

## Quickstart

Validate a configuration file (exit code 0 on success). Set the `*_env` secrets from `ops.example.toml` to synthetic placeholders first:

```bash
export OPS_NOTIFY_TOKEN=synthetic-token
export OPS_NOTIFY_HMAC_SECRET=synthetic-signing-key
export OPS_DOPPELGANGER_TOKEN=synthetic-token
export OPS_RENOVATE_TOKEN=synthetic-token
ops validate --config ops.example.toml
```

Serve MCP over stdio for local agentic callers:

```bash
ops serve --config ops.example.toml
```

Serve Streamable HTTP on a loopback listener (bearer auth when `server.auth_token_env` is set):

```bash
ops serve --config ops.example.toml --transport http --listen 127.0.0.1:8080
```

`GET /healthz` answers `{"status":"ok"}` without auth; MCP clients call `/mcp` (or `/`) with `Authorization: Bearer <token>`.

Build the container image:

```bash
docker build -t ops .
```

Verify offline before committing:

```bash
make check
make build
```

## Development & Verification

Run the offline check gate:

```bash
make check
```

## License

[MIT](LICENSE)
