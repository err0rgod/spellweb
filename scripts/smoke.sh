#!/bin/sh
# Smoke test for a spellweb server binary.
#
# Starts spellweb on a free loopback port against a temporary data directory
# and checks:
#   GET /healthz             -> 200 and a body mentioning ok
#   GET /api/tools           -> 200 and JSON containing "tools"
#   GET /api/search?q=git&limit=2 -> 200 and JSON containing "hits"
#
# The server needs a spell CLI binary. The script uses, in order:
#   1. $SPELL_BIN when set,
#   2. .toolbin/spell(.exe), .toolbin/spell/<os-arch>/spell(.exe), or spell on PATH,
#   3. a fake spell script generated in the temp directory. The fake returns
#      canned JSON matching docs/design.md so the HTTP surface can be checked
#      without the real CLI. Set SMOKE_FAKE_SPELL=0 to require a real binary:
#      the script then prints SKIP and exits 0 when none is found.
#
# The server binary is taken from $SPELLWEB_BIN when set; otherwise it is
# built from ./cmd/spellweb into the temp directory. When cmd/spellweb is not
# present in the checkout (for example before the server branch is merged),
# the script prints SKIP and exits 0. Any failed check exits non-zero.
#
# POSIX sh plus curl. Run with sh, bash, or Git Bash on Windows.

set -eu

work=""
server_pid=""
cleanup() {
  if [ -n "$server_pid" ] && kill -0 "$server_pid" 2>/dev/null; then
    kill "$server_pid" 2>/dev/null || true
    wait "$server_pid" 2>/dev/null || true
  fi
  if [ -n "$work" ] && [ -d "$work" ]; then
    rm -rf "$work"
  fi
}
trap cleanup EXIT HUP INT TERM

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

if ! command -v curl >/dev/null 2>&1; then
  echo "SKIP: curl is not installed" >&2
  exit 0
fi

work="$(mktemp -d "${TMPDIR:-/tmp}/spellweb-smoke.XXXXXX")" || fail "mktemp failed"
data_dir="$work/data"
mkdir -p "$data_dir"

# Locate or build the server binary.
server_bin="${SPELLWEB_BIN:-}"
if [ -z "$server_bin" ]; then
  if [ ! -d cmd/spellweb ]; then
    echo "SKIP: cmd/spellweb is not present in this checkout; nothing to smoke test"
    exit 0
  fi
  if ! command -v go >/dev/null 2>&1; then
    echo "SKIP: go is not installed and SPELLWEB_BIN is not set" >&2
    exit 0
  fi
  echo "Building spellweb..."
  (cd "$(pwd)" && go build -o "$work/spellweb" ./cmd/spellweb) || fail "go build ./cmd/spellweb failed"
  server_bin="$work/spellweb"
fi
if [ ! -x "$server_bin" ] && [ ! -f "$server_bin" ]; then
  fail "server binary not found: $server_bin"
fi

# Locate a real spell binary, or fall back to a fake one.
spell_bin="${SPELL_BIN:-}"
if [ -z "$spell_bin" ]; then
  for candidate in \
    .toolbin/spell \
    .toolbin/spell.exe \
    .toolbin/spell/linux-amd64/spell \
    .toolbin/spell/linux-arm64/spell \
    .toolbin/spell/darwin-amd64/spell \
    .toolbin/spell/darwin-arm64/spell \
    .toolbin/spell/windows-amd64/spell.exe \
    .toolbin/spell/windows-arm64/spell.exe; do
    if [ -f "$candidate" ]; then
      spell_bin="$candidate"
      break
    fi
  done
fi
if [ -z "$spell_bin" ] && command -v spell >/dev/null 2>&1; then
  spell_bin="$(command -v spell)"
fi

spell_kind="real"
if [ -z "$spell_bin" ]; then
  if [ "${SMOKE_FAKE_SPELL:-1}" = "0" ]; then
    echo "SKIP: no spell binary found (set SPELL_BIN or install spell in .toolbin or PATH)"
    exit 0
  fi
  spell_kind="fake"
  spell_bin="$work/spell"
  cat >"$spell_bin" <<'FAKE'
#!/bin/sh
# Fake spell CLI for the smoke test: canned JSON matching docs/design.md.
case "${1:-}" in
  add|update|remove)
    exit 0
    ;;
  --version|version)
    echo "spell fake-smoke"
    exit 0
    ;;
  list)
    cat <<'JSON'
[{"tool":"git","name":"git","version":"smoke","entries":1,"bootstrap":true,"installed":true,"summary":"fake git pack for smoke tests"}]
JSON
    exit 0
    ;;
esac
# Search invocation: spell --json -n N [-t tool] "query"
printf '%s\n' '[{"entry_id":"git:commit","tool":"git","path":["commit"],"summary":"Record changes to the repository","score":1}]'
FAKE
  chmod +x "$spell_bin" 2>/dev/null || true
fi

# Pick a free TCP port on loopback.
port=""
if command -v python >/dev/null 2>&1 || command -v python3 >/dev/null 2>&1; then
  py="python3"
  command -v python3 >/dev/null 2>&1 || py="python"
  port="$("$py" -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1", 0)); print(s.getsockname()[1]); s.close()' 2>/dev/null || true)"
fi
if [ -z "$port" ]; then
  # Fallback: derive a high port from the pid and probe it with curl.
  port=$(( 20000 + ($$ % 20000) ))
  tries=0
  while curl -s -o /dev/null --max-time 1 "http://127.0.0.1:${port}/" 2>/dev/null && [ "$tries" -lt 20 ]; do
    port=$((port + 1))
    tries=$((tries + 1))
  done
fi

log="$work/server.log"
echo "Starting spellweb on 127.0.0.1:${port} (spell: ${spell_kind}, ${spell_bin})"
(
  cd "$work"
  HOME="$work/home" \
  XDG_CACHE_HOME="$work/cache" \
  XDG_CONFIG_HOME="$work/config" \
  SPELLWEB_ADDR="127.0.0.1:${port}" \
  SPELLWEB_DATA_DIR="$data_dir" \
  SPELL_PACKS_DIR="$data_dir/packs" \
  SPELLWEB_SPELL_BIN="$spell_bin" \
  SPELLWEB_PACKS="git" \
  exec "$server_bin"
) >"$log" 2>&1 &
server_pid=$!

wait_secs="${SMOKE_WAIT:-20}"
ready=0
i=0
while [ "$i" -lt "$wait_secs" ]; do
  if ! kill -0 "$server_pid" 2>/dev/null; then
    echo "--- server log ---" >&2
    cat "$log" >&2 || true
    fail "server exited before becoming healthy"
  fi
  if curl -fsS --max-time 2 "http://127.0.0.1:${port}/healthz" >/dev/null 2>&1; then
    ready=1
    break
  fi
  i=$((i + 1))
  sleep 1
done
if [ "$ready" -ne 1 ]; then
  echo "--- server log ---" >&2
  cat "$log" >&2 || true
  fail "server did not become healthy within ${wait_secs}s"
fi

failures=0
check() {
  label="$1"
  path="$2"
  expect="$3"
  needle="$4"
  body="$work/body.out"
  code="$(curl -sS --max-time 10 -o "$body" -w '%{http_code}' "http://127.0.0.1:${port}${path}" 2>/dev/null || echo 000)"
  status="FAIL"
  note=""
  if [ "$code" = "$expect" ]; then
    if [ -z "$needle" ] || grep -q "$needle" "$body" 2>/dev/null; then
      status="OK"
    else
      note=" (missing '${needle}' in body)"
    fi
  fi
  printf '%-4s %-8s %-32s -> %s%s\n' "$status" "$label" "$path" "$code" "$note"
  if [ "$status" = "FAIL" ]; then
    failures=$((failures + 1))
    if [ -s "$body" ]; then
      echo "  body: $(head -c 300 "$body" | tr '\n' ' ')" >&2
    fi
  fi
}

check healthz  "/healthz" "200" '"ok"'
check tools    "/api/tools" "200" '"tools"'
check search   "/api/search?q=git&limit=2" "200" '"hits"'

if [ "$failures" -ne 0 ]; then
  echo "--- server log ---" >&2
  cat "$log" >&2 || true
  fail "${failures} smoke check(s) failed"
fi

echo "PASS: all smoke checks succeeded"
