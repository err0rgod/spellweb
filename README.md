# spellweb

[![CI](https://github.com/spell-cli/spellweb/actions/workflows/ci.yml/badge.svg?branch=master)](https://github.com/spell-cli/spellweb/actions/workflows/ci.yml)
[![Release](https://github.com/spell-cli/spellweb/actions/workflows/release.yml/badge.svg)](https://github.com/spell-cli/spellweb/actions/workflows/release.yml)
[![Latest release](https://img.shields.io/github/v/release/spell-cli/spellweb)](https://github.com/spell-cli/spellweb/releases/latest)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

The hosted companion server for the [spell](https://github.com/spell-cli/spell)
CLI: a web app for browsing the spellbook, a cast proxy that keeps the LLM
provider key on the server, and the security layer (tokens, quotas, rate
limits, audit log). It is open source under the MIT license.

`spellweb` treats the `spell` binary as the single source of truth for
spellbook data: search, completion, tool browsing, and cast all come from the
CLI's JSON output. Provider credentials never leave the server.

## Quick start

```
export TOKENHARBOR_API_KEY=...
export SPELLWEB_ADMIN_TOKEN=$(openssl rand -hex 24)
go run ./cmd/spellweb
```

## Demo

The home page embeds one silent 1280x720 H.264 terminal workflow video at
`internal/webui/static/demos/demo.mp4`, with poster
`internal/webui/static/demos/demo-poster.png`. It shows offline search, command
anatomy, Tab completion, and a grounded cast plan.

## Status

Live at https://spell.nirbhay.me. The public frontend is hosted on Cloudflare
Pages and built with `go run ./cmd/webgen`; Cloudflare Pages Functions proxy
`/api/*`, `/v1/*`, `/admin/*`, and `/healthz` to the Go server on the VPS. The
Go binary remains the only source of spellbook data, cast, quotas, and audit.
The HTTP contract is frozen in `docs/design.md`; the server, web UI, deployment
assets, and the PowerShell predictive completion support are implemented and
released.

`POST /api/cast` serves both the web cast form and the default hosted `spell
cast` CLI call. Anonymous requests require `SPELLWEB_WEB_CAST=1` and share the
per-IP limit and global daily cap. Requests with a spellweb bearer token are
authenticated and use per-token quotas even when anonymous web cast is
disabled.

Hosted casts keep the provider key on the server and retry once with
`SPELL_LLM_FALLBACK_MODEL` (default `deepseek-v4-flash:free`) when the primary
model fails with a retryable provider error, reporting the model that actually
answered. `/v1/cast` retries directly in the server; `/api/cast` passes the
fallback variable to the `spell cast` CLI, which performs the same retry and
reports the actual model. Retryable failures are 429, other non-2xx statuses
except 401/403, timeouts, transport errors, invalid JSON, no choices, and
empty content. Setting the fallback empty (in `Config`) or equal to
`SPELL_LLM_MODEL` disables the extra attempt.

Operational monitoring is available at `GET /admin/stats` (admin bearer token
required, 404 when disabled), alongside `GET /admin/audit`. It reports the
UTC day, anonymous web casts, cast limits, token counts, and audit
success/failure counts without exposing secrets. See
[docs/operations.md](docs/operations.md#hosted-cast-operations-monitoring-and-cost)
for health checks, tuning `SPELLWEB_WEB_DAILY_CAP`,
`SPELLWEB_GLOBAL_MAX_INFLIGHT`, and `SPELLWEB_WEB_CAST`, provider-side spend
limits, fallback configuration, and per-token CLI quotas.

Hosted search and cast requests also record product telemetry for ranking,
validation quality, and reliability, with raw query and goal text redacted for
common secret patterns. Offline CLI use and direct-mode casts with a
caller-supplied provider key never reach the server and are not logged here.
Admins can inspect recent rows at `GET /admin/telemetry` and aggregates at
`GET /admin/telemetry/summary`; self-hosters can set `SPELLWEB_TELEMETRY=0`.
See the [privacy page](https://spell.nirbhay.me/privacy) and
[docs/operations.md](docs/operations.md#product-telemetry).

## Security

- Provider keys and admin tokens stay on the server and are never committed or
  returned in API responses or logs.
- Anonymous cast is disabled unless `SPELLWEB_WEB_CAST=1`; authenticated casts
  use per-token rate limits and daily quotas.
- Set a provider-side spend limit in the TokenHarbor dashboard as an external
  manual step; spellweb caps request counts, not provider currency.
- Report vulnerabilities privately through GitHub Security Advisories as
  described in [SECURITY.md](SECURITY.md). Do not open public issues and never
  include real tokens or API keys in reports.

## Documentation

- [docs/design.md](docs/design.md): architecture, HTTP contract, required
  `spell` JSON surface, and security requirements.
- [docs/deploy.md](docs/deploy.md): Docker Compose and systemd deployment, TLS,
  environment variables, backups, and upgrades.
- [docs/operations.md](docs/operations.md): hosted cast monitoring, cost
  controls, fallback model, and token quotas.
- [CONTRIBUTING.md](CONTRIBUTING.md): development workflow, plain ASCII rules,
  formatting, tests, and pull requests.
- [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md): community standards and enforcement
  guidelines.
- [SUPPORT.md](SUPPORT.md): documentation, discussions, issues, and security
  channels.
- [SECURITY.md](SECURITY.md): private vulnerability reporting.
- [LICENSE](LICENSE): MIT license.
- Privacy policy: served by the web app at `/privacy` and sourced from
  `internal/webui/templates/privacy.html`.
- The running web app serves `/install`, `/docs`, and `/privacy`.

## Community

- Questions, deployment help, and ideas: [GitHub Discussions](https://github.com/spell-cli/spellweb/discussions)
- Bugs and feature requests: [issues](https://github.com/spell-cli/spellweb/issues) (templates are provided)
- Security reports: [private security advisory](https://github.com/spell-cli/spellweb/security/advisories/new), never a public issue
- Support channels: [SUPPORT.md](SUPPORT.md)
- Community guidelines: [CODE_OF_CONDUCT.md](CODE_OF_CONDUCT.md)
