# ops

**Status:** `experimental`

Minimal `ops/v1` HTTP operations contract (OpenAPI + JSON Schema) and single-binary Go MCP server bridging agentic callers (`hermes`) to owned apps, `surgat`, and third-party webhooks/Forgejo Actions.

## What `ops` Provides

- **`ops/v1` Contract (`spec/ops-v1/`):** A 3-endpoint (+ optional log tail) plain REST JSON contract (`GET /ops/v1/actions`, `POST /ops/v1/actions/{action_id}/runs`, `GET /ops/v1/runs/{run_id}`, `GET /ops/v1/runs/{run_id}/logs?tail=N`) so owned apps stay decoupled from MCP SDK churn.
- **Go MCP Server (`ops`):** Single static binary supporting both `stdio` and `Streamable HTTP` transports, translating `ops/v1` backends and adapters into MCP tools/resources:
  - **Native `ops/v1` backend:** Auto-discovers actions on startup/refresh via `GET /ops/v1/actions`.
  - **`surgat` adapter:** Read/queue-only bridge over `surgat`'s `/api/config/public` and `/api/jobs` that always returns `pending_approval` + `approve_url` and **never** calls `/approve`.
  - **Generic `webhook` / `forgejo_dispatch` adapter:** Triggers third-party tools (e.g. Renovate, Forgejo Actions) without forking them.
  - **Optional outbound `hermes-bridge` notifier:** Per-backend opt-in (forbidden for `surgat`) watcher that polls triggered async runs and POSTs HMAC-SHA256 signed completion/failure webhooks to `hermes-bridge`.

## Development & Verification

Run the offline check gate:

```bash
make check
```

## License

[MIT](LICENSE)
