# ADR-002 Corral backend adapter

## Decision

[DECISION: ADR-002] Extend [ADR-001](ADR-001-go-mcp-and-ops-v1-contract.md) with a `corral` adapter. Each backend declares static actions and a required `token_env`. Ops resolves the bearer token at startup and includes it in secret redaction.

[REQ] A trigger sends one authenticated `POST /jobs` with the root job and an ordered `then` array of follow-up jobs. Each job defaults its key to its kind. Trigger parameters override root arguments only. HTTP 201 indicates a new job and HTTP 200 indicates a coalesced job.

## Completion notifications

[REQ] Corral supports `notify_on_complete = true` when `notify.url` is configured. The existing watcher polls `GET /jobs/{id}` using the root job ID returned by the trigger. Completion reflects that job's state.

| Corral state | Ops state |
| --- | --- |
| `queued`, `held` | `queued` |
| `leased`, `running` | `running` |
| `succeeded` | `succeeded` |
| `failed` | `failed` |
| `cancelled`, `canceled` | `canceled` |

Unknown states return `invalid_backend_response`. Run logs are unsupported.
