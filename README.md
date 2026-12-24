# spellweb

The hosted companion server for the [spell](https://github.com/err0rgod/spell)
CLI: a web app for browsing the spellbook, a cast proxy that keeps the LLM
provider key on the server, and the security layer (tokens, quotas, rate
limits, audit log).

`spellweb` treats the `spell` binary as the single source of truth for
spellbook data: search, completion, tool browsing, and cast all come from the
CLI's JSON output. Provider credentials never leave the server.

See [docs/design.md](docs/design.md) for the architecture, the HTTP contract,
the required `spell` JSON surface, and the security requirements.

## Quick start

```
export TOKENHARBOR_API_KEY=...
export SPELLWEB_ADMIN_TOKEN=$(openssl rand -hex 24)
go run ./cmd/spellweb
```

## Status

Live at https://spell.nirbhay.me. The HTTP contract is frozen in
`docs/design.md`; the server, web UI, deployment assets, and the PowerShell
predictive completion support are implemented and released.

`POST /api/cast` serves both the web cast form and the default hosted `spell
cast` CLI call. Anonymous requests require `SPELLWEB_WEB_CAST=1` and share the
per-IP limit and global daily cap. Requests with a spellweb bearer token are
authenticated and use per-token quotas even when anonymous web cast is
disabled.

Hosted `POST /v1/cast` keeps the provider key on the server and retries once
with `SPELL_LLM_FALLBACK_MODEL` (default `deepseek-v4-flash:free`) when the
primary model fails with a retryable provider error, reporting the model that
actually answered. Retryable failures are 429, other non-2xx statuses except
401/403, timeouts, transport errors, invalid JSON, no choices, and empty
content. Setting the fallback empty (in `Config`) or equal to `SPELL_LLM_MODEL`
disables the extra attempt. See [SECURITY.md](SECURITY.md) for reporting
vulnerabilities privately.
