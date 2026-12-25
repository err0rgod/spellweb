# Deploying spellweb

spellweb is a single Go binary that serves the web app, exposes the JSON API,
and proxies cast requests to an OpenAI-compatible provider with a server-held
key. It needs the `spell` CLI binary at runtime to read spellbook data and
keeps its state (SQLite database, installed packs, spell cache) in one data
directory.

Two deployment paths are covered here:

- [Docker Compose](#docker-compose) (recommended for a small host)
- [systemd with a release binary](#systemd-with-a-release-binary)

Both assume TLS is terminated by a reverse proxy in front of spellweb. Ready
to edit samples live in `deploy/nginx.conf` and `deploy/Caddyfile`.

## Docker Compose

The image is built from this repository's `Dockerfile`. It compiles spellweb
statically (`CGO_ENABLED=0`) and installs a pinned `spell` CLI release,
verified against the release `SHA256SUMS.txt`.

1. Create the environment file and fill in the secrets:

   ```
   cp .env.example .env
   openssl rand -hex 32
   ```

   Put the generated value in `SPELLWEB_ADMIN_TOKEN` and set
   `TOKENHARBOR_API_KEY` to your provider key. Leave `SPELLWEB_WEB_CAST`
   empty unless you want the unauthenticated web cast form.

2. Build and start:

   ```
   docker compose up -d --build
   docker compose ps
   curl -fsS http://127.0.0.1:8080/healthz
   ```

3. Follow the logs and wait for the health check to report `healthy`:

   ```
   docker compose logs -f spellweb
   ```

The compose file publishes the port on `127.0.0.1:8080` only, runs the
container with a read-only root filesystem, a tmpfs on `/tmp`, all
capabilities dropped, and `no-new-privileges`. State is kept in the named
volume `spellweb-data` mounted at `/data`. The container runs as uid 10001
(`spell`); if you replace the named volume with a host bind mount, chown the
host directory to `10001:10001` first so the database and packs are writable.

To use a prebuilt multi-arch image from GitHub Container Registry instead of
building locally, pull `ghcr.io/spell-cli/spellweb:<tag>` (tags: `master`,
`latest`, `sha-<short>`, and for releases the semver versions) and replace
the `build:` block in `docker-compose.yml` with `image:`.

To change the embedded `spell` CLI version, set `SPELL_VERSION` in `.env`
(for example `SPELL_VERSION=v1.0.2`) and rebuild with
`docker compose up -d --build`. The build fails with a clear error when the
release asset or its checksum entry is missing.

## systemd with a release binary

The release workflow publishes tarballs and zips for linux, macOS, and Windows
on amd64 and arm64, for example
`spellweb_v1.0.0_linux_amd64.tar.gz`, plus `SHA256SUMS.txt`.

### Install the binaries

```
TAG=v1.0.0
curl -fsSLO "https://github.com/spell-cli/spellweb/releases/download/${TAG}/spellweb_${TAG}_linux_amd64.tar.gz"
curl -fsSLO "https://github.com/spell-cli/spellweb/releases/download/${TAG}/SHA256SUMS.txt"
sha256sum -c SHA256SUMS.txt --ignore-missing
tar -xzf "spellweb_${TAG}_linux_amd64.tar.gz"
sudo install -m 0755 spellweb /usr/local/bin/spellweb
```

Install the `spell` CLI from its own releases:

```
SPELL_VERSION=v1.0.2
base="https://github.com/spell-cli/spell/releases/download/${SPELL_VERSION}"
curl -fsSLO "${base}/spell_${SPELL_VERSION}_linux_amd64.tar.gz"
curl -fsSLO "${base}/SHA256SUMS.txt"
sha256sum -c SHA256SUMS.txt --ignore-missing
tar -xzf "spell_${SPELL_VERSION}_linux_amd64.tar.gz"
sudo install -m 0755 spell /usr/local/bin/spell
```

### Create the service user, directories, and env file

```
sudo useradd --system --home-dir /var/lib/spellweb --shell /usr/sbin/nologin spellweb
sudo install -d -m 0750 -o spellweb -g spellweb /var/lib/spellweb
sudo install -d -m 0750 -o root -g spellweb /etc/spellweb
sudo install -m 0640 -o root -g spellweb deploy/spellweb.env.example /etc/spellweb/spellweb.env
sudo editor /etc/spellweb/spellweb.env
```

Set at least `SPELLWEB_ADMIN_TOKEN` and `TOKENHARBOR_API_KEY` in
`/etc/spellweb/spellweb.env`. The file must stay out of world-readable
locations; the unit expects it to be owned by `root:spellweb` with mode 0640.

### Enable and start

```
sudo install -m 0644 deploy/spellweb.service /etc/systemd/system/spellweb.service
sudo systemctl daemon-reload
sudo systemctl enable --now spellweb
systemctl status spellweb
journalctl -u spellweb -f
curl -fsS http://127.0.0.1:8080/healthz
```

The unit runs as `spellweb` with a set of hardening options: `NoNewPrivileges`,
`ProtectSystem=strict`, `ProtectHome`, `PrivateTmp`, and
`ReadWritePaths=/var/lib/spellweb`. It sets `HOME`, `XDG_CACHE_HOME`, and
`XDG_CONFIG_HOME` to `/var/lib/spellweb` subdirectories so the spell CLI's
config, cache, and packs all live under the writable state directory.
`StateDirectory=spellweb` creates `/var/lib/spellweb` owned by the service
user.

To upgrade, replace `/usr/local/bin/spellweb` (or `/usr/local/bin/spell`) and
run `sudo systemctl restart spellweb`.

## Cloudflare Pages frontend

The public frontend can be hosted on Cloudflare Pages while the Go server stays
on the VPS as the API and cast backend.

1. Deploy the Go server first so `/api/config` is available.
2. Create a proxied origin hostname for the backend, for example
   `spell-origin.example.com`, with an A record to the VPS. Install a
   Cloudflare Origin CA certificate for it and add an nginx server block that
   proxies to `127.0.0.1:8080` (same body limits and cast read timeouts as the
   main `deploy/nginx.conf` block).
3. Build the static site:

   ```sh
   go run ./cmd/webgen -out dist/web
   ```

4. Create the Pages project and deploy the output directory. Wrangler bundles
   `functions/_middleware.js` for API proxying:

   ```sh
   npx wrangler@4 pages project create spellweb --production-branch=master
   npx wrangler@4 pages deploy dist/web --project-name=spellweb --branch=master
   ```

   Set the `API_ORIGIN` Pages environment variable to the origin hostname if it
   is not the default `https://spell-origin.nirbhay.me`.
5. Attach the custom domain `spell.nirbhay.me` to the `spellweb` Pages project.
   Cloudflare then serves the static pages and routes the API prefixes through
   Pages Functions to the VPS.

The generated `_headers` file sets the same security headers as the Go server,
`_routes.json` limits Functions to API paths plus the two hydrated shells, and
`_redirects` keeps the old `/demo-cast.mp4` URL pointing at the current demo
video.

## Environment variables

All settings are environment variables. See `docs/design.md` for the full
semantics and the samples in `.env.example` and
`deploy/spellweb.env.example`.

| Variable | Default | Notes |
| --- | --- | --- |
| `SPELLWEB_ADDR` | `127.0.0.1:8080` | Listen address. Set `0.0.0.0:8080` in the container. |
| `SPELLWEB_DATA_DIR` | `./spellweb-data` | Directory for `spellweb.db` and packs. `/data` in the container, `/var/lib/spellweb` for systemd. |
| `SPELLWEB_ADMIN_TOKEN` | empty | Bearer token for `/admin/*`. Empty disables admin routes. Generate with `openssl rand -hex 32`. |
| `SPELLWEB_SPELL_BIN` | `spell` | Path to the spell CLI binary. `/usr/local/bin/spell` when installed. |
| `SPELLWEB_PACKS` | `git,curl,gh,docker` | Packs ensured at startup with `spell add`. |
| `SPELL_PACKS_DIR` | spell default | Where installed packs live. `/data/packs` in the container. |
| `TOKENHARBOR_API_KEY` | empty | Server-held provider key. Cast is disabled when empty. Never exposed to clients. |
| `SPELL_LLM_BASE_URL` | `https://tokenharbor.ai/v1` | OpenAI-compatible endpoint used for cast. |
| `SPELL_LLM_MODEL` | `deepseek-v4.1-flash:free` | Model used for cast; the server passes it to the provider. |
| `SPELL_LLM_FALLBACK_MODEL` | `deepseek-v4-flash:free` | Fallback model for hosted casts tried once on retryable provider failure. Used directly on `/v1/cast` and passed to the spell CLI for `/api/cast`. Set equal to `SPELL_LLM_MODEL` or empty in Config to disable. |
| `SPELLWEB_DEFAULT_DAILY_CASTS` | `50` | Default daily quota for new tokens. |
| `SPELLWEB_DEFAULT_PER_MIN` | `6` | Default per-minute limit for new tokens. |
| `SPELLWEB_GLOBAL_MAX_INFLIGHT` | `4` | Concurrent cast requests across the server. |
| `SPELLWEB_WEB_CAST` | empty | Set `1` to enable anonymous `POST /api/cast` (web and hosted CLI cast). Token-authenticated `/api/cast` still works when off. |
| `SPELLWEB_WEB_DAILY_CAP` | `200` | Global daily cap for anonymous web cast when enabled. |
| `SPELLWEB_TELEMETRY` | `1` | Hosted product telemetry for website search and cast requests. Set `0` to disable. |
| `SPELLWEB_TELEMETRY_RETENTION_DAYS` | `90` | UTC days of telemetry rows kept before pruning. |
| `SPELL_VERSION` | `v1.0.2` | Compose build argument only: spell CLI release embedded in the image. |

The container image also sets `HOME=/home/spell`, `XDG_CACHE_HOME=/data/cache`,
`XDG_CONFIG_HOME=/data/config`, and `SPELLWEB_SPELL_BIN=/usr/local/bin/spell`.
The systemd unit sets `HOME`, `XDG_CACHE_HOME`, and `XDG_CONFIG_HOME` to
`/var/lib/spellweb` paths.

## Monitoring and cost controls

Use `GET /admin/stats` with the admin bearer token for current UTC day
counters, cast caps, token counts, and audit success/failure counts,
`GET /admin/audit` for recent audit rows, and `GET /admin/telemetry` plus
`GET /admin/telemetry/summary` for hosted search and cast product telemetry.
Tune `SPELLWEB_WEB_CAST`, `SPELLWEB_WEB_DAILY_CAP`,
`SPELLWEB_GLOBAL_MAX_INFLIGHT`, `SPELLWEB_TELEMETRY`, and
`SPELLWEB_TELEMETRY_RETENTION_DAYS`, set a provider-side spend limit in the
TokenHarbor dashboard, and issue per-token quotas through `POST /admin/tokens`
as described in
[operations.md](operations.md#hosted-cast-operations-monitoring-and-cost).

## Generating an admin token

The admin token is any high-entropy string shared between the server
environment and the operator. Generate one with:

```
openssl rand -hex 32
```

or, on systems without OpenSSL:

```
head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n'
```

Put it in `SPELLWEB_ADMIN_TOKEN` in `.env` (compose) or
`/etc/spellweb/spellweb.env` (systemd), then restart the server. Admin routes
return 404 or 403 when the variable is empty. Treat the token like a root
password: it can mint and revoke user tokens and read the audit log. Send it
only over HTTPS.

## Creating and managing tokens with curl

Set shell variables for the base URL and admin token first:

```
export SPELLWEB_URL="https://spellweb.example.com"
export SPELLWEB_ADMIN_TOKEN="<the value from your env file>"
```

Create a token (`daily_casts` and `per_min` are optional and fall back to the
server defaults):

```
curl -fsS -X POST "$SPELLWEB_URL/admin/tokens" \
  -H "Authorization: Bearer $SPELLWEB_ADMIN_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"name":"laptop-cli","daily_casts":50,"per_min":6}'
```

The response contains the plaintext `token` once (`sw_...`). Only its SHA-256
hash is stored, so copy it into the CLI configuration at creation time; it
cannot be retrieved again.

List tokens (hashes are never returned):

```
curl -fsS "$SPELLWEB_URL/admin/tokens" \
  -H "Authorization: Bearer $SPELLWEB_ADMIN_TOKEN"
```

Revoke a token by id:

```
curl -fsS -X DELETE "$SPELLWEB_URL/admin/tokens/<id>" \
  -H "Authorization: Bearer $SPELLWEB_ADMIN_TOKEN"
```

Read recent audit rows:

```
curl -fsS "$SPELLWEB_URL/admin/audit?limit=50" \
  -H "Authorization: Bearer $SPELLWEB_ADMIN_TOKEN"
```

Test a user token against the cast proxy:

```
curl -fsS -X POST "$SPELLWEB_URL/v1/cast" \
  -H "Authorization: Bearer sw_<token>" \
  -H "Content-Type: application/json" \
  -d '{"goal":"undo the last commit but keep the changes"}'
```

Expected status codes for `/v1/cast`: 401 missing or invalid token, 403
revoked token or quota exceeded, 413 body larger than 64 KiB, 429 rate
limited, 502 provider failure, 400 bad request.

## TLS notes

- Always put spellweb behind TLS in production. The server does not terminate
  TLS itself and `SPELLWEB_ADMIN_TOKEN` and user tokens travel in the
  `Authorization` header.
- Keep spellweb bound to `127.0.0.1` (systemd and compose defaults) or to the
  container network, and let nginx or Caddy own ports 80 and 443.
- `deploy/nginx.conf` is a complete server block with TLS 1.2+, HSTS, a
  strict Content-Security-Policy, and request body limits (64 KiB for
  `/api/cast` and `/v1/cast`, 8 KiB for `/admin/`, 16 KiB elsewhere). Edit
  `server_name` and the certificate paths before enabling it, and verify with
  `nginx -t`.
- `deploy/Caddyfile` is an alternative that obtains and renews certificates
  automatically. It requires Caddy 2.10 or newer for the `request_body`
  directive. Edit the site address (hostname) and reload Caddy.
- If you terminate TLS on a load balancer instead, forward
  `X-Forwarded-For` and `X-Forwarded-Proto` and restrict the origin to the
  balancer's addresses; the per-IP rate limit for `/api/cast` relies on the
  remote address the server sees.
- Do not enable `SPELLWEB_WEB_CAST=1` unless you have considered abuse:
  `/api/cast` is unauthenticated and protected only by per-IP rate limiting,
  a global daily cap, and the global inflight limit.

## Backing up the SQLite database

State lives in `SPELLWEB_DATA_DIR/spellweb.db` (plus `-wal` and `-shm` files
while the server is running; SQLite is used in WAL mode when available).
Tokens, quotas, audit rows, and the web cast daily counter are all in this
file. Spell packs and the spell cache under the data directory can be
regenerated, so only the database needs a backup.

Do not copy the file while writes are in flight. Pick one of these methods:

- Online SQLite backup with the `sqlite3` CLI (safe while the server runs):

  ```
  sqlite3 /var/lib/spellweb/spellweb.db ".backup '/var/backups/spellweb/spellweb-$(date +%F).db'"
  ```

- Stop, copy, start:

  ```
  sudo systemctl stop spellweb
  sudo cp -a /var/lib/spellweb/spellweb.db /var/backups/spellweb/spellweb-$(date +%F).db
  sudo systemctl start spellweb
  ```

- Docker Compose:

  ```
  docker compose stop spellweb
  docker run --rm -v spellweb_spellweb-data:/data -v "$PWD/backups:/backup" \
    alpine:3.21 cp /data/spellweb.db /backup/spellweb-$(date +%F).db
  docker compose start spellweb
  ```

Restore by stopping spellweb, replacing `spellweb.db` with the backup, and
starting it again. The file contains token hashes and the audit log; store
backups with restrictive permissions.

## Upgrading the spell binary and packs

The server treats the `spell` CLI as the single source of truth for spellbook
data and ensures the packs listed in `SPELLWEB_PACKS` at startup.

- Container: change `SPELL_VERSION` in `.env` to the new release tag, then
  `docker compose up -d --build`. The build downloads
  `spell_<version>_linux_<arch>.tar.gz` and verifies it against
  `SHA256SUMS.txt`. Existing packs under `/data/packs` are reused; remove the
  `spellweb-data` volume only if you want a clean slate.
- systemd: download the new `spell_<version>_linux_<arch>.tar.gz`, verify it
  with `SHA256SUMS.txt`, install it over `/usr/local/bin/spell`, then
  `sudo systemctl restart spellweb`.
- To refresh packs without replacing the binary, run the CLI as the service
  user with the same paths, for example:

  ```
  sudo -u spellweb env HOME=/var/lib/spellweb XDG_CACHE_HOME=/var/lib/spellweb/cache \
    XDG_CONFIG_HOME=/var/lib/spellweb/config SPELL_PACKS_DIR=/var/lib/spellweb/packs \
    /usr/local/bin/spell update
  ```

  or inside the container:

  ```
  docker compose exec -u spell spell /usr/local/bin/spell update
  ```

  Restart the server afterwards so any cached data is refreshed.
- To add a pack to the startup set, extend `SPELLWEB_PACKS` (for example
  `git,curl,gh,docker,kubectl`) and restart.

## Smoke test

`scripts/smoke.sh` builds the server (or uses `SMOKE_BIN`), starts it on a
free loopback port with a temporary data directory, and checks `/healthz`,
`/api/tools`, and `/api/search`. It uses a real `spell` binary from `PATH` or
`.toolbin` when available, and otherwise falls back to a fake `spell` script
that returns the JSON contract so the HTTP layer is still exercised.

```
sh scripts/smoke.sh
```

The script is POSIX `sh` and marked executable in git
(`git update-index --chmod=+x scripts/smoke.sh scripts/build.sh`). On Windows,
run it from Git Bash or WSL. It exits non-zero when the server fails to start
or any endpoint returns an unexpected status or body. When `cmd/spellweb` is
not present in the checkout (for example before the server branch is merged),
it prints `SKIP` and exits 0.

## Local builds

```
sh scripts/build.sh              # or: pwsh scripts/build.ps1
```

Both run `go build ./...`, `go vet ./...`, and `go test ./...`, then write
`dist/spellweb` (`.exe` on Windows targets). Pass `--skip-tests` (or
`-SkipTests`) to skip the test step. Set `GOOS`, `GOARCH`, and `VERSION` to
cross-compile and stamp `main.version`.
