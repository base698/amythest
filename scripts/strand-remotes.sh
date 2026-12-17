#!/bin/sh
# No checkout arguments. Only --http starts listeners. See docs/strand-remotes.md.
set -eu
umask 077
exec python3 -I -u - "$@" <<'PY'
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import signal
import socket
import subprocess as sp
import sys
import tempfile
import time
from contextlib import contextmanager

if sys.argv[1:] not in ([], ["--http"]):
    sys.exit("usage: strand-remotes.sh [--http]")

def interrupt(signum, frame):
    raise SystemExit(128 + signum)

for sig in (signal.SIGTERM, signal.SIGHUP):
    signal.signal(sig, interrupt)

def run(repo, *args, code=0, contains=None, **extra):
    print(f"{repo.name} $", *args)
    result = sp.run(args, cwd=repo, env={**env, **extra}, timeout=25,
                    stdin=sp.DEVNULL, capture_output=True, text=True)
    output = result.stderr + result.stdout
    print(f"[{result.returncode}]", output.strip()[:950])
    if result.returncode != code or (contains and contains not in output):
        sys.exit(f"Unexpected result (expected exit {code}, text {contains!r})")
    return result.stdout.strip()

def init(repo, *options):
    repo.mkdir()
    run(repo, "git", "init", "-q")
    run(repo, "bd", "init", "-q", "-p", "lab", "--non-interactive",
        "--skip-agents", "--skip-hooks", *options)

def check(repo, issue, **expected):
    row = json.loads(run(repo, "bd", "show", issue, "--json"))[0]
    if any(row.get(k) != v for k, v in expected.items()):
        sys.exit(f"Expected {expected} in {repo.name}")

def replicas():
    a, b, hub, offline = (root / n for n in ("a", "b", "hub", "offline"))
    hub.mkdir()
    init(a)
    issue = run(a, "bd", "create", "base", "-t", "task", "--silent")
    run(a, "bd", "dolt", "remote", "add", "origin", hub.as_uri())
    run(a, "bd", "dolt", "push", "origin")
    init(b, "--remote", hub.as_uri())
    check(b, issue, title="base")
    sync = ("bd", "sync", "--remote", "origin", "--json")
    run(b, *sync)
    run(a, *sync)

    hub.rename(offline)
    run(b, "bd", "update", issue, "--title", "offline-b")
    run(b, *sync, code=1, contains="no such file")
    check(b, issue, title="offline-b")
    offline.rename(hub)
    time.sleep(1.1)  # avoid an updated_at tie
    run(a, "bd", "update", issue, "--title", "later-a")
    run(a, "bd", "dolt", "push", "origin")
    run(b, "bd", "dolt", "push", "origin", code=1, contains="non-fast-forward")
    run(b, *sync, contains="last-write-wins")
    run(a, *sync)
    for repo in (a, b):
        check(repo, issue, title="later-a")

    run(b, "bd", "federation", "add-peer", "peer", hub.as_uri())
    peer = ("bd", "federation", "sync", "--peer", "peer")
    run(b, "bd", "update", issue, "--title", "published-via-peer")
    run(b, *peer, "--json", contains='"Pushed": true')
    run(a, "bd", "dolt", "pull", "origin")
    check(a, issue, title="published-via-peer")
    hub.rename(offline)
    run(b, *peer, "--json", contains='"Fetched": false')
    offline.rename(hub)
    run(b, "bd", "update", issue, "--title", "town-b")
    time.sleep(1.1)
    run(a, "bd", "update", issue, "--title", "town-a")
    run(a, "bd", "dolt", "push", "origin")
    run(b, *peer, "--json", contains='"Merged": false')
    run(b, *peer, contains="Merge conflict detected")
    run(b, *peer, "--strategy", "theirs", "--json", contains='"Pushed": false')
    check(b, issue, title="town-b")
    run(a, "bd", "dolt", "pull", "origin")
    check(a, issue, title="town-a")

@contextmanager
def listener(repo, pattern, *args):
    log = root / (args[0] + ".log")
    with log.open("w") as out:
        child = sp.Popen(args, cwd=repo, env=env, stdin=sp.DEVNULL,
                         stdout=out, stderr=sp.STDOUT)
        try:
            for _ in range(100):
                if child.poll() is not None:
                    break
                match = re.search(pattern, log.read_text())
                if match:
                    yield match.group()
                    return
                time.sleep(0.1)
            sys.exit(f"{args[0]} failed to start: {log.read_text()[:1500]}")
        finally:
            if child.poll() is None:
                child.terminate()
                try:
                    child.wait(timeout=5)
                except sp.TimeoutExpired:
                    child.kill()
                    child.wait()

@contextmanager
def external_proxy(server):
    # bd can detach a private db-proxy-child even with external Dolt. Stop
    # the project proxy before the surrounding SQL listener and HOME disappear.
    try:
        yield
    finally:
        # bd 1.4 reports "server is not running" for dolt stop in this mode.
        # Match both the bd binary and this run's unique private data directory.
        exe = Path(shutil.which("bd"))
        prefixes = tuple(f"{path} db-proxy-child --root {server}/.beads/dolt "
                         for path in (exe, exe.resolve()))
        def proxies():
            rows = sp.check_output(["ps", "-axo", "pid=,command="], text=True)
            for line in rows.splitlines():
                fields = line.split(None, 1)
                if len(fields) == 2 and fields[1].startswith(prefixes):
                    yield int(fields[0])
        for pid in proxies():
            try:
                os.kill(pid, signal.SIGTERM)
            except ProcessLookupError:
                pass
        for _ in range(50):
            if not any(proxies()):
                break
            time.sleep(.1)
        else:
            sys.exit(f"Proxy for {server} did not shut down")

def http():
    server, client, data = (root / n for n in ("server", "client", "data"))
    client.mkdir()
    data.mkdir()
    run(client, "git", "init", "-q")
    token = secrets.token_hex(24)
    (root / "token").write_text(token + "\n")
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        port = str(s.getsockname()[1])
    with listener(root, "Server ready", "dolt", "sql-server", "--host", "127.0.0.1",
                  "--port", port, "--data-dir", str(data), "--socket=" + str(root / "tmp/sql.sock")), external_proxy(server):
        init(server, "--server", "--external", "--server-host", "127.0.0.1", "--server-port", port)
        project = json.loads((server / ".beads/metadata.json").read_text())["project_id"]
        issue = run(server, "bd", "create", "base", "-t", "task", "--silent")
        with listener(server, r"(?<=listening on http://)127\.0\.0\.1:[1-9]\d*",
                      "bd", "serve", "--addr", "127.0.0.1:0",
                      "--auth-token-file", str(root / "token")) as host:
            connect = ("bd", "connect", "http://" + host)
            auth = {"BEADS_HTTP_TOKEN": host + "=" + token}
            run(client, *connect, code=1, contains="401")
            run(client, *connect, "--expect-project-id", "wrong", code=1, contains="expects", **auth)
            run(client, *connect, "--expect-project-id", project, **auth)
            run(client, "bd", "--readonly", "--sandbox", "--json", "list", contains=issue, **auth)
            update = ("bd", "update", issue)
            run(client, *update, "--title", "edited", "--json", **auth)
            run(client, *update, "--claim", "--actor", "alice", **auth)
            run(client, *update, "--claim", "--actor", "bob", code=1, contains="409", **auth)
            run(client, "bd", "sync", "--no-adopt", "--json", code=1, contains="is_blocked", **auth)
        run(client, *update, "--title", "gone", code=1, contains="connection refused", **auth)
        check(server, issue, title="edited", assignee="alice", status="in_progress")

# bd serve rejects /private/tmp even beneath a disposable HOME. Keep the
# socket path short and pass only this fresh directory as HOME to children.
parent = Path.home() if sys.argv[1:] else Path("/tmp")
with tempfile.TemporaryDirectory(prefix=".st-", dir=parent) as scratch:
    root = Path(scratch).resolve()
    (root / "tmp").mkdir()
    (root / ".dolt").mkdir()
    (root / ".dolt/config_global.json").write_text(json.dumps(
        {"user.name": "Lab", "user.email": "lab@example.invalid"}))
    env = dict(PATH=os.environ["PATH"], HOME=str(root), TMPDIR=str(root / "tmp"),
               XDG_CONFIG_HOME=str(root / ".config"), GIT_CONFIG_NOSYSTEM="1",
               GIT_CONFIG_GLOBAL=os.devnull, GIT_CEILING_DIRECTORIES=str(root),
               GIT_AUTHOR_NAME="Lab", GIT_COMMITTER_NAME="Lab",
               GIT_AUTHOR_EMAIL="lab@example.invalid", GIT_COMMITTER_EMAIL="lab@example.invalid",
               BD_NO_REMOTE_ADOPT="1", BD_NO_METRICS="1", BEADS_ACTOR="lab", DO_NOT_TRACK="1",
               DOLT_DISABLE_EVENT_FLUSH="1", DOLT_DISABLE_VERSION_CHECKS="1", NO_COLOR="1")
    run(root, "bd", "version")
    run(root, "dolt", "version")
    run(root, "git", "--version")
    if sys.argv[1:]:
        http()
    else:
        replicas()
print("Expected outcomes reproduced. Scratch directory removed.")
PY
