# ADR-001: Go Single-Binary MCP Server and Plain-JSON `ops/v1` Contract

- **Status:** Proposed (Phase 0 Baseline)
- **Date:** 2026-12-26
- **Deciders:** Nathan Curry, Legion Principal Architect

## Context

Owned operational services (`doppelganger`, future internal tools), human-gated deployment runners (`surgat`), and third-party automation (`renovate`, Forgejo Actions) need a unified, safe control plane for agentic callers (`hermes`) without coupling every service to MCP SDKs or protocol revisions, and without ever allowing an agent to bypass human WebAuthn approval gates.

## Considered Options

1. **Python 3.12+ MCP server + helper library:** Matches `surgat`, fast to prototype, but requires a Python runtime/venv in containers and on hosts where Hermes spawns `stdio` servers.
2. **Go single static binary MCP server + language-agnostic OpenAPI/JSON Schema `ops/v1` contract:** Zero runtime dependencies, trivial `stdio` subprocess startup and tiny static container image for `Streamable HTTP`, strong concurrency primitives (`context.Context`, bounded goroutines) for async run watching and webhook delivery.
3. **TypeScript/Bun MCP server:** Fast MCP SDK adoption, heavier runtime footprint than a static Go binary.

## Decision

Adopt **Option 2**:

- Publish `ops/v1` as a language-agnostic OpenAPI 3.1 + JSON Schema contract (`spec/ops-v1/`) implemented in ~40 lines of plain REST JSON by any owned app regardless of language.
- Implement the `ops` MCP server as a single static **Go** binary (`cmd/ops`) supporting both `stdio` and `Streamable HTTP` transports, with pluggable backend adapters (`ops_v1`, `surgat`, `webhook`, `forgejo_dispatch`) and an optional per-backend outbound `hermes-bridge` completion/failure webhook notifier.

## Invariant Impact

- Owned apps never import an MCP SDK; only `ops` speaks MCP.
- `surgat` adapter is strictly read/queue-only (`GET /api/config/public`, `POST /api/jobs`, `GET /api/jobs/{id}`), never calls `/approve` or `/cancel`, and forbids `notify_on_complete = true` to prevent duplicate `hermes-bridge` notifications.
- All bearer tokens and HMAC secrets are loaded exclusively from environment variables referenced by name in config, never stored inline and never logged or returned in MCP responses.

## Falsification Test

- Config validation test rejects any `surgat` backend with `notify_on_complete = true`.
- HTTP spy test against a fake `surgat` server fails if `ops` ever issues a request to `/approve`, `/cancel`, or `/api/webauthn/*`.
- End-to-end contract test validates every `ops/v1` fixture against `spec/ops-v1/` JSON Schemas.
