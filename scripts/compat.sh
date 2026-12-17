#!/usr/bin/env bash
# Kanban wire-compatibility gate: boots amythest on a temp vault (optionally
# seeded from $REAL_BOARDS) and drives the bundled kanban.py skill client
# through the full card lifecycle. Any non-zero exit means the API drifted
# from the kanban wire contract.
#
# COMPAT_BACKEND=beads first moves a temp copy of the boards into a Beads store
# with strand-boards, then serves that store in private mode on loopback.
# COMPAT_PORT and COMPAT_START_TIMEOUT (seconds) override the defaults.
set -euo pipefail

fail() { echo "FAIL: $*" >&2; exit 1; }

BACKEND="${COMPAT_BACKEND:-markdown}"
case "$BACKEND" in markdown|beads) ;; *) fail "COMPAT_BACKEND must be markdown or beads" ;; esac
PORT="${COMPAT_PORT:-8641}"
# The first bd and Dolt runs on a Mac can take far longer than the server.
START_TIMEOUT="${COMPAT_START_TIMEOUT:-120}"
BASE="http://127.0.0.1:$PORT"

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
KANBAN_PY="${KANBAN_PY:-$REPO_ROOT/.claude/skills/kanban/scripts/kanban.py}"
if [[ "$BACKEND" == beads ]]; then
  # A skipped run must not look like a pass for the new store.
  [[ -f "$KANBAN_PY" ]] || fail "kanban.py not found at $KANBAN_PY"
  command -v bd >/dev/null || fail "bd is not on PATH"
elif [[ ! -f "$KANBAN_PY" ]]; then
  echo "SKIP: kanban.py not found at $KANBAN_PY"
  exit 0
fi

# Never test whatever else might be listening there. 7 is "connection refused".
rc=0
curl -s -o /dev/null --noproxy '*' --max-time 5 "$BASE/health" || rc=$?
[[ $rc == 7 ]] || fail "port $PORT is already in use; set COMPAT_PORT"

TMP=$(cd "$(mktemp -d)" && pwd -P) # strand-boards refuses the /var symlink on a Mac
SRV_PID=""
cleanup() {
  if [[ -n "$SRV_PID" ]]; then
    kill "$SRV_PID" 2>/dev/null || true
    wait "$SRV_PID" 2>/dev/null || true # let it finish with the store first
  fi
  rm -rf "$TMP"
}
trap cleanup EXIT

mkdir -p "$TMP/vault" "$TMP/home"
BOARDS="$TMP/vault/kanban"
[[ "$BACKEND" == markdown ]] || BOARDS="$TMP/source"
mkdir -m 700 "$BOARDS"
if [[ -n "${REAL_BOARDS:-}" ]]; then
  [[ -d "$REAL_BOARDS" ]] || fail "REAL_BOARDS is not a directory"
  if ! cp -RP "$REAL_BOARDS/." "$BOARDS/" 2>"$TMP/copy.log"; then
    cat "$TMP/copy.log" >&2
    fail "could not copy all of REAL_BOARDS"
  fi
  chmod 700 "$BOARDS" # cp can carry over the original's mode
  find "$BOARDS" -type f \( -name .lock -o -name .favorites.lock \) -delete
elif [[ "$BACKEND" == beads ]]; then
  # Something to migrate: one card with a comment and an attachment.
  mkdir -p "$BOARDS/compat-seed/attachments/card0001"
  printf 'seed payload\n' > "$BOARDS/compat-seed/attachments/card0001/att0001-seed.txt"
  cat > "$BOARDS/compat-seed/board.yaml" <<'YAML'
version: 3
name: compat-seed
displayName: Compat seed
cards:
    - id: card0001
      title: Migrated card
      priority: p1
      status: ready
      comments: [{id: note0001, author: compat, body: Migrated comment, createdAt: 2026-08-01T10:00:00Z}]
      attachments: [{id: att0001, filename: seed.txt, size: 13, contentType: text/plain, createdAt: 2026-08-01T10:00:00Z}]
      createdAt: 2026-08-01T10:00:00Z
      updatedAt: 2026-08-01T10:00:00Z
YAML
fi
echo "# compat vault" > "$TMP/vault/index.md"

export KANBAN_BASE_URL="$BASE/kanban"
export NO_PROXY=127.0.0.1 no_proxy=127.0.0.1
export KANBAN_USERNAME=compat
export KANBAN_PASSWORD='compat-password-1'
export KANBAN_SESSION_SECRET="$(openssl rand -hex 32)"
export KANBAN_SESSION_FILE="$TMP/session.json"
export KANBAN_ENV_FILE="$TMP/no-env-file"

# Start from a clean environment. An exported KANBAN_ROOT or AMYTHEST_* setting
# would otherwise point the suite at real boards.
CLEAN=(PATH="$PATH" HOME="$TMP/home" TMPDIR="$TMP" KANBAN_USERNAME="$KANBAN_USERNAME" KANBAN_PASSWORD="$KANBAN_PASSWORD")
SERVER=("${CLEAN[@]}" KANBAN_SESSION_SECRET="$KANBAN_SESSION_SECRET")

if [[ "$BACKEND" == beads ]]; then
  echo "== create the Beads store from a copy =="
  go build -o "$TMP/strand-boards" ./cmd/strand-boards
  env -i "${CLEAN[@]}" "$TMP/strand-boards" --source "$BOARDS" --out "$TMP/boards"
  SERVER+=(AMYTHEST_AUTH_MODE=private AMYTHEST_AUTH_ALLOW_HTTP=true AMYTHEST_STRAND_BOARDS="$TMP/boards")
fi

env -i "${SERVER[@]}" ./bin/amythest -vault "$TMP/vault" -data "$TMP/data" -listen "127.0.0.1:$PORT" \
  > "$TMP/server.log" 2>&1 &
SRV_PID=$!

deadline=$((SECONDS + START_TIMEOUT))
until curl -sf --noproxy '*' --max-time 5 "$BASE/health" >/dev/null 2>&1; do
  if ! kill -0 "$SRV_PID" 2>/dev/null; then
    cat "$TMP/server.log" >&2
    fail "the server stopped while starting"
  elif (( SECONDS >= deadline )); then
    cat "$TMP/server.log" >&2
    fail "the server was not ready after ${START_TIMEOUT}s"
  fi
  sleep 0.2
done

k() { python3 "$KANBAN_PY" "$@"; }

echo "== amy client smoke =="
go build -o "$TMP/amy" ./cmd/amy
env -i "${CLEAN[@]}" "$TMP/amy" -check -endpoint "$BASE"

echo "== boards list =="
k boards > "$TMP/boards.txt"

if [[ "$BACKEND" == beads && -z "${REAL_BOARDS:-}" ]]; then
  echo "== migrated card =="
  k card compat-seed card0001 | python3 -c '
import json,sys
c=json.load(sys.stdin)
assert c["title"]=="Migrated card" and c["status"]=="ready", c
assert [x["body"] for x in c["comments"]]==["Migrated comment"], c
print("migrated card ok")'
  k download compat-seed card0001 att0001 -o "$TMP/seed.txt"
  grep -qx 'seed payload' "$TMP/seed.txt"
fi

echo "== create board =="
if [[ -n "${REAL_BOARDS:-}" ]]; then
  # A copied vault can already have all its favorite slots in use.
  python3 - "$KANBAN_PY" <<'PY'
import runpy, sys
client = runpy.run_path(sys.argv[1])
client["request"]("POST", "/api/boards", {"name": "compat-suite", "pinned": False})
PY
else
  k new-board compat-suite
fi
k boards | grep -q compat-suite

echo "== create card =="
CARD_JSON=$(k create compat-suite --title "Compat lifecycle card" --description "created by compat.sh" --status triage --label compat)
CARD_ID=$(echo "$CARD_JSON" | python3 -c 'import json,sys; print(json.load(sys.stdin)["id"])')
echo "card: $CARD_ID"

echo "== update + comment =="
k update compat-suite "$CARD_ID" --assignee compat-user --labels compat,suite
k comment compat-suite "$CARD_ID" --body "compat comment body"
k card compat-suite "$CARD_ID" | python3 -c '
import json,sys
c=json.load(sys.stdin)
assert c["assignee"]=="compat-user", c
assert "suite" in c["labels"], c
assert [x["body"] for x in c["comments"]]==["compat comment body"], c
print("update+comment ok")'

echo "== move through columns =="
k move compat-suite "$CARD_ID" --status backlog
k move compat-suite "$CARD_ID" --status ready
k move compat-suite "$CARD_ID" --status in_progress
k move compat-suite "$CARD_ID" --status verify

echo "== attach =="
echo "attachment payload" > "$TMP/file.txt"
k attach compat-suite "$CARD_ID" "$TMP/file.txt"
k attachments compat-suite "$CARD_ID" | grep -q file.txt

echo "== archive (move done) + restore =="
k move compat-suite "$CARD_ID" --status done
k archive compat-suite | grep -q "$CARD_ID"
k restore compat-suite "$CARD_ID" --status verify
k card compat-suite "$CARD_ID" | python3 -c '
import json,sys
c=json.load(sys.stdin)
assert c["status"]=="verify", c
print("restore ok")'

if [[ "$BACKEND" == beads ]]; then
  echo "== verify recovery copy after edits =="
  env -i "${CLEAN[@]}" "$TMP/strand-boards" --export "$TMP/boards" --out "$TMP/recovery"
  grep -q "$CARD_ID" "$TMP/recovery/compat-suite/board.md"
  grep -q "compat comment body" "$TMP/recovery/compat-suite/board.md"
  cmp "$TMP/file.txt" "$TMP/recovery/compat-suite/attachments/$CARD_ID/"*-file.txt
fi

echo "== search + delete =="
k search --board compat-suite --json "lifecycle" | grep -q "$CARD_ID"
k delete compat-suite "$CARD_ID"
if k card compat-suite "$CARD_ID" 2>/dev/null | grep -q '"id"'; then
  echo "FAIL: card still present after delete"; exit 1
fi

if [[ "$BACKEND" == markdown ]]; then
  echo "== board.md format sanity =="
  grep -qx 'kanban: 4' "$BOARDS/compat-suite/board.md"
  grep -qx 'name: compat-suite' "$BOARDS/compat-suite/board.md"
  grep -qx '# Ready' "$BOARDS/compat-suite/board.md"
else
  echo "== nothing fell back to Markdown =="
  for dir in "$TMP/vault/kanban" "$BOARDS"; do
    [[ ! -e "$dir/compat-suite" ]] || fail "the server wrote Markdown boards instead of using the Beads store"
  done
fi

echo "COMPAT SUITE PASSED ($BACKEND)"
