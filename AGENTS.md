# AGENTS.md

Agent contract for `goetics/ops` (Legion-managed repository).

- **Assurance Tier:** `standard` (with elevated security-boundary tests for bearer auth/redaction, `surgat` never-approve invariant, SSRF/URL validation, and HMAC webhook signing)
- **Sensitivity Tier:** `nonsensitive` (`PRIME / intellect-4` external CLI permitted for routine implementation slices; high-burn architecture/review/adversarial gates route to ChatGPT/Codex `openai/gpt-6.3-astra` & `openai/gpt-6.2-sol`)
- **Authoritative Truth:** Read `.state/legion/<cid>/{STATE.json,SPEC.md,PLAN.md}` and the latest handoff. Retrieve targeted `file:line` ranges rather than ingesting the full repo.
- **Verify:** Run `make check` offline before committing or pushing changes. Do not weaken, skip, or delete tests or linters to pass.
- **Public repo:** No secrets, PII, real hostnames, private IPs, or personal paths. Use `example.com` / `example.ts.net` and synthetic placeholders.
- **Standards:** Follow [goetics/.github/STANDARDS.md](https://github.com/goetics/.github/blob/main/STANDARDS.md).
- **Visual Identity:** Follow [goetics/.github/BRAND.md](https://github.com/goetics/.github/blob/main/BRAND.md) for marks, favicons, and social cards.
- **Boundaries:**
  - Owned source: `cmd/`, `internal/`, `spec/`, `docs/adr/`, `tests/`
  - Never commit local state, data, caches, binaries, or run artifacts (`/.state/`, `/data/`, `/artifacts/`, `/bin/`, `.env`).
  - Keep dependencies minimal; prefer the Go standard library and commit `go.sum`.
- **Role & Worktree Rules:**
  - **Orchestrator:** Run inside campaign worktree (`legion/<cid>`), maintain `.state/legion/<cid>/`, enforce `owned_paths` vs. locked `test_paths`, integrate worker patches serially, log via `legion record`, and signal/close campaign semaphores.
  - **Workers:** Stay strictly inside assigned `owned_paths` in your detached worktree. Never modify locked blind tests, weaken assertions, add unapproved dependencies, or commit/push.
  - **Epistemic Tags:** Label spec/review items `[REQ]`, `[ASSUMPTION]`, `[DECISION: ADR-NNN]`, or `[OPEN]`.
- **Commits:** Small, imperative commits (`feat:`, `fix:`, `docs:`, `refactor:`). Never run `git push`, tag, or publish without explicit user authorization.
