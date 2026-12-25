# Operating spellweb

This guide covers day-to-day operation of a hosted spellweb instance, with a
focus on monitoring and controlling cast spend. Deployment and TLS setup live
in [deploy.md](deploy.md); configuration defaults and the HTTP contract live
in [design.md](design.md).

## Hosted cast operations: monitoring and cost

### Service health and logs

For a systemd install, check the unit, follow logs, and probe the health
endpoint:

```
systemctl status spellweb
journalctl -u spellweb -f
curl -fsS http://127.0.0.1:8080/healthz
```

`/healthz` returns `{"status":"ok"}` when the process is serving. For Docker
Compose, use `docker compose ps`, `docker compose logs -f spellweb`, and the
same health check against the published loopback port. Logs never include
authorization headers, bearer tokens, or provider API keys; keep it that way
when copying diagnostics into issues or reports.

### Monitoring endpoints

All `/admin` routes require the admin bearer token. They return 404 when
`SPELLWEB_ADMIN_TOKEN` is not configured and 401 when the bearer token is
missing or wrong.

Fetch the current operational snapshot with `GET /admin/stats`:

```
curl -fsS "$SPELLWEB_URL/admin/stats" \
  -H "Authorization: Bearer $SPELLWEB_ADMIN_TOKEN"
```

Example response:

```json
{
  "day": "2026-12-24",
  "web_casts_today": 12,
  "web_daily_cap": 200,
  "global_max_inflight": 4,
  "tokens_total": 5,
  "tokens_active": 4,
  "tokens_revoked": 1,
  "audit_today_ok": 31,
  "audit_today_failed": 2
}
```

The fields are:

- `day`: current UTC day in `YYYY-MM-DD` format; daily counters reset when the
  UTC date changes.
- `web_casts_today`: anonymous web casts counted today against the global web
  cap. Token-authenticated casts use per-token quotas instead of this counter.
- `web_daily_cap`: configured `SPELLWEB_WEB_DAILY_CAP`.
- `global_max_inflight`: configured `SPELLWEB_GLOBAL_MAX_INFLIGHT`.
- `tokens_total`, `tokens_active`, `tokens_revoked`: issued token counts.
- `audit_today_ok`: audit rows for today with a 2xx status.
- `audit_today_failed`: audit rows for today with any non-2xx status, including
  rejected tokens, quota failures, rate limits, and provider errors.

Recent audit rows are available for investigation with `GET /admin/audit`:

```
curl -fsS "$SPELLWEB_URL/admin/audit?limit=50" \
  -H "Authorization: Bearer $SPELLWEB_ADMIN_TOKEN"
```

Add `&token_id=<id>` to filter to one token. Audit rows contain status codes,
durations, remote IPs, and safe detail strings, never token plaintext or
provider keys.

### Product telemetry

Hosted website search and cast requests record product telemetry in the
`telemetry_events` SQLite table. Offline CLI lookup and direct-mode casts with
a caller-supplied provider key never reach this server and are not logged.
Telemetry rows include request text (search query or cast goal), search tool
filter, result count and top entry IDs, proposed cast entry IDs, model, status,
duration, surface, authentication mode, token ID for authenticated casts, a
truncated user agent, and a day-scoped visitor hash. The visitor hash is an
HMAC of the client IP, user agent, and Accept-Language with a stored server
secret and the current UTC day; it rotates daily and never uses cookies.
Authorization headers, bearer tokens, provider keys, and common secret patterns
pasted into a query or goal are redacted or never collected.

`SPELLWEB_TELEMETRY` defaults to enabled; set it to `0` to disable collection.
`SPELLWEB_TELEMETRY_RETENTION_DAYS` defaults to `90` and is pruned
automatically when telemetry is recorded. The public privacy policy is served
at `/privacy`; the UI links to it in the footer without blocking prompts.

Inspect raw rows and aggregates with the admin token:

```
curl -fsS "$SPELLWEB_URL/admin/telemetry?limit=50" \
  -H "Authorization: Bearer $SPELLWEB_ADMIN_TOKEN"
curl -fsS "$SPELLWEB_URL/admin/telemetry?event=search&limit=50" \
  -H "Authorization: Bearer $SPELLWEB_ADMIN_TOKEN"
curl -fsS "$SPELLWEB_URL/admin/telemetry/summary?days=7&limit=20" \
  -H "Authorization: Bearer $SPELLWEB_ADMIN_TOKEN"
```

The summary reports search counts, zero-result searches, search clicks, cast
counts and success/failure counts, cast copies, top searches, top zero-result
queries, top cast goals, top clicked entries, and model counts. Telemetry
failures never fail user requests.

### Tuning cost controls

The provider key is held by the server and is shared by every cast, including
anonymous web traffic when `SPELLWEB_WEB_CAST=1`. Each anonymous or
token-authenticated cast consumes the same provider account quota and spend.

Use these environment values as a starting point and lower them for tighter
cost control:

```
SPELLWEB_WEB_CAST=
SPELLWEB_WEB_DAILY_CAP=200
SPELLWEB_GLOBAL_MAX_INFLIGHT=4
SPELLWEB_DEFAULT_DAILY_CASTS=50
SPELLWEB_DEFAULT_PER_MIN=6
SPELL_LLM_MODEL=deepseek-v4.1-flash:free
SPELL_LLM_FALLBACK_MODEL=deepseek-v4-flash:free
```

- `SPELLWEB_WEB_CAST`: leave empty or unset to reject anonymous `/api/cast`
  with 403. Set `1` only when unauthenticated web cast is intended; anonymous
  traffic is then protected only by the per-IP rate limit, the global daily
  cap, and the inflight limit. Token-authenticated `/api/cast` and `/v1/cast`
  continue to work when anonymous web cast is disabled.
- `SPELLWEB_WEB_DAILY_CAP`: maximum anonymous web casts per UTC day. `0`
  denies all anonymous casts; lower values bound daily exposure.
- `SPELLWEB_GLOBAL_MAX_INFLIGHT`: maximum concurrent cast requests across the
  whole server. Lower it to reduce burst load and provider rate-limit pressure.
- `SPELLWEB_DEFAULT_DAILY_CASTS` and `SPELLWEB_DEFAULT_PER_MIN`: default quota
  and rate limit applied to newly created tokens when the admin request omits
  them. Existing tokens keep their own values; to change a client's quota,
  create a replacement token and revoke the old one.

Apply environment changes to `/etc/spellweb/spellweb.env` (systemd) or `.env`
(Compose), then restart or recreate the service: `sudo systemctl restart
spellweb` or `docker compose up -d`. Environment values are read at startup.

### Provider-side spend limit

Server counters bound request volume, not provider tokens or currency, and a
single hosted cast call can make up to two provider attempts when fallback is
enabled. As a defense-in-depth manual step, sign in to the TokenHarbor
dashboard and set a spend or credit limit on the provider account/key used by
`TOKENHARBOR_API_KEY`. spellweb code and its admin API cannot set this limit;
it must be configured externally. If the key is ever exposed, rotate it in
TokenHarbor, update the server env file, and restart spellweb.

### Fallback model

`SPELL_LLM_FALLBACK_MODEL` defaults to `deepseek-v4-flash:free`. For
`/v1/cast`, when the primary model from `SPELL_LLM_MODEL` fails with a
retryable provider error (429, other non-2xx statuses except 401/403, timeout,
transport error, invalid JSON, no choices, or empty content), the server tries
the fallback once and reports the model that actually answered. Credential
rejections (401/403) and local request construction errors are never retried.
The fallback is skipped when it is empty in config or equal to the primary
model. Each attempt is bounded by the provider timeout (30 seconds by default)
and the request context, so a call can consume up to two provider attempts.
For `/api/cast`, the server passes the fallback variable to the `spell cast`
child environment; the CLI applies the same retry behavior in direct mode and
reports the actual model in its JSON result. Keep `spell` on the server
current so this behavior is available on both hosted cast endpoints.

### Per-token quotas for CLI clients

Issue a token with explicit cast quotas through `POST /admin/tokens`:

```
curl -fsS -X POST "$SPELLWEB_URL/admin/tokens" \
  -H "Authorization: Bearer $SPELLWEB_ADMIN_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"name":"laptop-cli","daily_casts":50,"per_min":6}'
```

The response contains the plaintext `token` once (`sw_...`); only its SHA-256
hash is stored. Give that value to the CLI client through `SPELL_CAST_TOKEN`:

```
export SPELL_CAST_TOKEN="sw_..."
```

Then point the CLI at the hosted server as documented by the `spell` CLI. Give
each client or person a separate token with its own quota, and revoke tokens
with `DELETE /admin/tokens/<id>` when they are no longer needed. Never give
clients the admin token or the provider key.
