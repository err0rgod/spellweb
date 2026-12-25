# spellweb design

`spellweb` is the hosted companion to the `spell` CLI. It serves the web app,
proxies cast requests through a server-held LLM key, and provides the security
layer (accounts, tokens, quotas, rate limits, audit log). The CLI repo stays
offline-first and pure.

## Frontend hosting

The browser frontend is a static site hosted on Cloudflare Pages. The Go
command `cmd/webgen` renders the embedded templates into a static output
directory together with the CSS, JS, demo media, `_headers`, `_redirects`, and
`_routes.json`. Client-side code in `internal/webui/static/app.js` hydrates the
home search/cast form, `/tools`, `/tools/{tool}`, and `/command/{id}` from the
JSON API. Cloudflare Pages Functions in `functions/_middleware.js` proxy
`/api/*`, `/v1/*`, `/admin/*`, and `/healthz` to the Go backend at the
configured origin hostname, keeping the public origin same-origin for browsers
and the hosted CLI.

## Why a separate repo

- The LLM provider key lives only on the server. Users authenticate with
  `spellweb` tokens, never with provider keys.
- Quotas, rate limits, request validation, and audit logging exist in one
  place and can evolve without shipping a new CLI.
- The web app is server-rendered and can change independently of the CLI
  release cadence.

## Spellbook data source

The server treats the `spell` CLI binary as the single source of truth for
spellbook data and cast prompts. It never re-implements spellbook parsing,
search, completion, or cast validation.

At startup the server ensures the configured tool packs are installed by
running `spell add <tools>` (packs go to `SPELL_PACKS_DIR` under the server
data directory). Every data request runs the binary with a short timeout and
parses its JSON output.

Required `spell` CLI JSON surface (implemented in the CLI repo, branch
`feat/cli-json-api`):

| Command | Output |
| --- | --- |
| `spell list --json` | array of tools: `{tool, name, version, entries, bootstrap, installed, summary}` |
| `spell --json -n N "query"` | array of hits: `{entry_id, tool, path, summary, score}` |
| `spell --json -n N -t <tool> "query"` | same, filtered to one tool |
| `spell <tool> <path...> --json` | full entry object `{id, tool, path, summary, intent, explanation, synopsis, usage, args, flags, examples, related, risk_hints, source_ref}` |
| `spell tool <tool> --json` | `{tool: {...}, groups: [{name, count}], entries: [{id, tool, path, summary, explanation, synopsis, args, flags, examples, risk_hints}]}` |
| `spell complete --line <line> --cursor <n> --json` | array of `{text, append, display, description, kind, entry_id}` |
| `spell cast --json "<goal>"` | `{goal, proposals: [{argv, explanation, entry_id, tool, risk_hints, destructive}], note, retrieved, model}` |

The server sets `TOKENHARBOR_API_KEY`, `SPELL_LLM_BASE_URL`,
`SPELL_LLM_MODEL`, and `SPELL_LLM_FALLBACK_MODEL` in the child environment for
`spell cast`; it never exposes them to HTTP clients.

## HTTP API (server core)

All JSON responses use `Content-Type: application/json`. Errors are
`{"error": "message"}` with a 4xx/5xx status.

Public, unauthenticated:

- `GET /healthz` -> `{"status":"ok"}` text or JSON.
- `GET /api/config` -> `{"cast_enabled": true|false}` for static frontend
  capability detection.
- `GET /api/tools` -> `{"tools": [ToolInfo...]}` (installed tools only, from
  `spell list --json` where `installed` is true).
- `GET /api/search?q=&limit=&tool=` -> `{"query": "...", "hits": [{entry_id, tool, tool_name, path, command, summary, score, url}]}`.
- `GET /api/complete?line=&cursor=` -> `{"line": "...", "cursor": n, "suggestions": [{text, append, display, description, kind, entry_id}]}`.
- `GET /api/tool/{tool}` -> tool page payload `{tool: ToolInfo, groups: [...], entries: [...]}`; 404 when unknown.
- `GET /api/command/{id}` -> full entry object plus `tool_name`; 404 when unknown.
- `POST /api/cast` with `{"goal": "..."}` -> same shape as `spell cast --json`.
  Anonymous requests are protected by a per-IP rate limit and a global daily
  cap, and are disabled with 403 unless `SPELLWEB_WEB_CAST=1`. Requests with
  `Authorization: Bearer <spellweb token>` are authenticated, use the token's
  per-minute rate limit and daily quota, and work even when
  `SPELLWEB_WEB_CAST` is off. This is the default endpoint for hosted
  `spell cast`.
- `POST /api/telemetry` with `{"event": "search_click", "query": "...",
  "entry_id": "...", "position": n}` or `event: "cast_copy"` -> 204. Accepts
  only those website interaction events, is rate limited per IP, and returns
  204 without storing when telemetry is disabled.

Authenticated cast proxy for CLI clients:

- `POST /v1/cast`
  - Header `Authorization: Bearer <spellweb token>`
  - Body `{"goal": "...", "messages": [{"role": "system", "content": "..."}, {"role": "user", "content": "..."}], "model": "optional-hint"}`
  - The server forwards `messages` to the OpenAI-compatible provider with the
    server-held key (model from `SPELL_LLM_MODEL`, ignoring the hint unless it
    matches the configured model), applies per-token rate limit and daily
    quota, logs an audit record, and returns
    `{"content": "<assistant reply text>", "model": "<model>"}`.
  - If the primary model fails with a retryable provider error (429, another
    non-2xx status except 401/403, timeout, transport error, invalid JSON, no
    choices, or empty content), the server tries `SPELL_LLM_FALLBACK_MODEL`
    once when it is non-empty and differs from the primary model. Provider
    401/403 credential rejections and local request construction errors are
    never retried. The response `model` and logs/audit never include the
    provider key; on total failure the fallback error is mapped the same safe
    way. Each attempt is bounded by the request context and the server
    provider timeout (30 seconds by default).
  - Status codes: 401 missing/invalid token, 403 revoked or quota exceeded,
    413 body too large, 429 rate limited, 502 provider failure, 400 bad
    request. Provider error details never include the API key.

Admin (requires `Authorization: Bearer <SPELLWEB_ADMIN_TOKEN>`; all admin
routes return 404 or 403 when the admin token is not configured):

- `POST /admin/tokens` `{"name": "...", "daily_casts": 50, "per_min": 6}` ->
  `{"id": "...", "token": "<plaintext shown once>", "name": "...", ...}`.
- `GET /admin/tokens` -> list without token hashes.
- `DELETE /admin/tokens/{id}` -> revoke.
- `GET /admin/audit?limit=100&token_id=` -> recent audit rows.
- `GET /admin/stats` -> current UTC day operational snapshot:
  `{"day": "YYYY-MM-DD", "web_casts_today": n, "web_daily_cap": n,
  "global_max_inflight": n, "tokens_total": n, "tokens_active": n,
  "tokens_revoked": n, "audit_today_ok": n, "audit_today_failed": n}`.
  Audit rows count as ok when their status is 2xx and failed otherwise.
  See `docs/operations.md` for monitoring and cost guidance.
- `GET /admin/telemetry?limit=100&event=` -> recent product telemetry rows
  newest first; limit is 1 to 500 and event optionally filters.
- `GET /admin/telemetry/summary?days=7&limit=20` -> aggregate search and cast
  counts plus top queries, zero-result queries, cast goals, clicked entries,
  and models. days is 1 to 365 and limit is 1 to 100.

## HTML pages

Public, unauthenticated HTML routes:

- `GET /` is the ask page.
- `GET /tools` lists installed tools.
- `GET /tools/{tool}` shows one tool.
- `GET /command/{id}` shows one command.
- `GET /install` is the static CLI install guide.
- `GET /docs` is the static usage guide.
- `GET /privacy` is the static privacy policy.
- `GET /static/` serves embedded assets.

Tool, command, and search-result HTML still come from spell CLI JSON.
`/install`, `/docs`, and `/privacy` do not query the spellbook.

## Storage

SQLite via `modernc.org/sqlite` in `SPELLWEB_DATA_DIR/spellweb.db`:

- `tokens(id TEXT PRIMARY KEY, name TEXT, token_hash TEXT UNIQUE, created_at TEXT, revoked_at TEXT, daily_casts INTEGER, per_min INTEGER, last_used_at TEXT)`
- `audit(id INTEGER PRIMARY KEY AUTOINCREMENT, ts TEXT, token_id TEXT, action TEXT, detail TEXT, status INTEGER, duration_ms INTEGER, remote_ip TEXT)`
- `web_casts(day TEXT PRIMARY KEY, count INTEGER)` for the web cast daily cap.
- `settings(key TEXT PRIMARY KEY, value TEXT)` holds the generated telemetry
  HMAC key used for rotating visitor hashes.
- `telemetry_events(id INTEGER PRIMARY KEY AUTOINCREMENT, ts TEXT, event TEXT,
  surface TEXT, endpoint TEXT, auth_mode TEXT, token_id TEXT, visitor_hash TEXT,
  user_agent TEXT, query TEXT, tool_filter TEXT, result_count INTEGER,
  top_entries TEXT, clicked_entry TEXT, selected_argv TEXT, position INTEGER,
  success INTEGER, status INTEGER, duration_ms INTEGER, model TEXT, detail TEXT)`.
  Rows cover hosted website search and cast requests only and are pruned after
  `SPELLWEB_TELEMETRY_RETENTION_DAYS` days. Query and goal text is redacted for
  common secret patterns; authorization headers and provider keys are never
  stored.

Only SHA-256 hashes of tokens are stored. Tokens are generated from
`crypto/rand` with an `sw_` prefix. Comparisons use constant time.

## Security requirements

- All request bodies are read with a size limit (for example 64 KiB for cast,
  8 KiB for admin bodies) and reported as 413 when exceeded.
- Upstream provider calls use a context timeout and bounded response size.
- Tokens, provider keys, and authorization headers are never logged.
- Telemetry covers only hosted website search and cast requests; offline CLI
  use and direct-mode casts with a caller-supplied key never reach the server.
  Query and goal text is redacted for common secret patterns before storage,
  and telemetry storage failures never fail user requests.
- Security headers on all responses: `X-Content-Type-Options: nosniff`,
  `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`, `Cache-Control: no-store`
  on API responses.
- Per-token token bucket (per-minute limit) plus daily cast quota and a global
  concurrency limit for cast requests.
- HTML rendering escapes all dynamic content (html/template). The front end
  never uses innerHTML with unescaped server data.
- The server binds `SPELLWEB_ADDR` (default `127.0.0.1:8080`); production
  deploys put it behind TLS termination.

## Configuration

| Variable | Default | Meaning |
| --- | --- | --- |
| `SPELLWEB_ADDR` | `127.0.0.1:8080` | listen address |
| `SPELLWEB_DATA_DIR` | `./spellweb-data` | SQLite db and spell packs directory |
| `SPELLWEB_ADMIN_TOKEN` | empty | enables admin routes when set |
| `SPELLWEB_SPELL_BIN` | `spell` | spell binary path |
| `SPELLWEB_PACKS` | `git,curl,gh,docker` | pack IDs ensured at startup |
| `TOKENHARBOR_API_KEY` | empty | provider key for cast (cast disabled when empty) |
| `SPELL_LLM_BASE_URL` | `https://tokenharbor.ai/v1` | OpenAI-compatible endpoint |
| `SPELL_LLM_MODEL` | `deepseek-v4.1-flash:free` | model used for cast |
| `SPELL_LLM_FALLBACK_MODEL` | `deepseek-v4-flash:free` | fallback model tried once on retryable provider failure; set equal to the primary or leave empty in Config to disable |
| `SPELLWEB_DEFAULT_DAILY_CASTS` | `50` | default per-token daily quota |
| `SPELLWEB_DEFAULT_PER_MIN` | `6` | default per-token per-minute limit |
| `SPELLWEB_GLOBAL_MAX_INFLIGHT` | `4` | concurrent cast requests |
| `SPELLWEB_WEB_CAST` | empty | set `1` to enable `POST /api/cast` |
| `SPELLWEB_WEB_DAILY_CAP` | `200` | global daily cap for web cast |
| `SPELLWEB_TELEMETRY` | `1` (enabled) | set `0` to disable hosted search and cast product telemetry |
| `SPELLWEB_TELEMETRY_RETENTION_DAYS` | `90` | UTC days of telemetry rows kept before pruning |

## Package ownership

| Path | Owner branch | Contents |
| --- | --- | --- |
| `cmd/spellweb`, `internal/server`, `internal/store` | `feat/server` | main, HTTP routing, auth, tokens, quotas, audit, cast proxy, spell runner |
| `internal/webui` | `feat/webui` | embedded templates and static assets; `cmd/webgen` and `functions/_middleware.js` build and serve the Cloudflare Pages frontend |
| `Dockerfile`, `docker-compose.yml`, `.github/workflows`, `deploy/`, `scripts/` | `feat/deploy` | container image, CI, compose, systemd unit, deploy docs |
| `README.md`, `docs/design.md` | lead | overview and this contract |
