# Native Beads remotes for Strand

**Use one authoritative Beads project for live work.** Run `bd serve` beside
a private Dolt SQL server. Put an authenticated TLS reverse proxy in front
for remote clients and use `bd connect` in a dedicated client directory.
A claim gets an immediate decision from the authority. Keep an explicit
offline mode for independent edits only. Two replicas can accept divergent
writes, and a successful sync can discard one.

This decision leaves [Strand](strand.md) unchanged. Strand currently reads
local projects and snapshots. Its isolated CLI environment
would need explicit, trusted target and credential handling for remote reads.

## Reproduce

Tested on macOS on 2026-12-16 with Homebrew `bd 1.4.0` (API v0, wire
revision 2), Dolt CLI 2.8.4 and Git 2.50.1 (also 2.46.0 in the initial file
tests). The Dolt CLI version describes the SQL server binary. The embedded
engine ships inside bd.

```sh
scripts/strand-remotes.sh          # two embedded replicas, file remote, no listeners
scripts/strand-remotes.sh --http   # separate SQL and HTTP processes on 127.0.0.1
```

Requires Python 3, git, bd and dolt on PATH. The script prints commands,
exit codes and results, checks the expected failures and reads back the
issue. It takes no project or endpoint arguments. Run only on a trusted
machine. The SQL test uses a disposable local root account without a
password. It waits for its own SQL process to report ready before init.

Each run creates a private temporary HOME containing the workspaces, Dolt
identity, config and tmp directory. The file test uses `/tmp`. For HTTP the
short `.st-*` directory is directly under the invoking user's home because
bd rejected `/private/tmp/…/server/.beads` as unsafe even with HOME set to
its temporary parent. The script excludes inherited Beads routing, Git
configuration and credentials, disables implicit Git origin adoption, and
uses synthetic issues. Any Git initialization or commits by bd occur inside
the disposable repositories. On exit it stops only its own children, HTTP
before SQL, and removes the scratch tree. Commands and startup waits have
timeouts.

## Live edits and claims

Both script modes passed, including the operator's loopback rerun after
moving the temporary HOME. The loopback test used a separate SQL process
and a direct client. The diagram includes the proposed access proxy.

```text
client/.beads/metadata.json       backend = http
client/.beads/http_target.json    URL, expected project ID, API, previous backend
          │
          └── HTTPS → access proxy → 127.0.0.1:HTTP → bd serve
                                                        │
server/.beads/metadata.json       project ID, database lab, server mode
data/lab/                         Dolt SQL data on 127.0.0.1:SQL
```

* **Sidecar on the authoritative host.** Start `dolt sql-server` with a
  private data directory and socket. Initialize the server workspace with
  `bd init --server --external --server-host 127.0.0.1 --server-port "$port"`.
  A local client can use the loopback HTTP listener directly. Default
  embedded init failed at `bd serve` with “requires a Dolt SQL server”.
  The SQL run warned that `dolt_server_port` in metadata is deprecated in
  favor of `.beads/dolt-server.port`. Avoid copying machine-specific ports.
* **Proxied access.** Keep the same sidecar and database private. Terminate
  TLS, authenticate users, authorize the project and operations, strip
  incoming backend credentials and inject a scoped upstream bearer at
  the proxy. Preserve a permitted Host or configure an exact
  `--allowed-host`. The upstream has no built-in TLS. Restrict local access
  to both listeners and the token file. A token grants broad write access,
  including destructive operations. A caller can choose `--actor`, so bind
  audit identity to the authenticated user at the gateway. Verify the
  proxy's credential exchange with the CLI before deployment.
* **Native SQL proxy.** The experimental `bd init --proxied-server` manages
  a per-workspace SQL proxy and child Dolt, or fronts an external SQL
  server. It adds process and idle-timeout management. It does not provide
  the HTTPS user boundary above. This alternative was inspected in help
  only. The tested external SQL route makes listener ownership explicit.

In the lab, `bd serve --addr 127.0.0.1:0 --auth-token-file "$file"` printed
the HTTP address. Use a supervised fixed loopback port for a long-lived
service. Per CLI help, `/healthz` checks process liveness only. Use an
authenticated `/v0/beads/ready?limit=1` read for readiness.

| Loopback probe | Observed result |
| --- | --- |
| Connect with no bearer | HTTP 401 |
| Set `BEADS_HTTP_TOKEN="$hostport=$token"` and pin the wrong project | Handshake rejected the mismatch |
| `bd connect "$url" --expect-project-id "$project"` with the server's ID | Wrote HTTP metadata and a per-user target sidecar without the token. `bd --readonly --sandbox --json list` returned the seed issue |
| `bd update "$id" --title edited`, then `--claim --actor alice` | Both succeeded. Bob's subsequent claim returned HTTP 409 `already_claimed` |
| `bd sync --no-adopt --json` on the connected client | Exited 1 with `storage backend does not support is_blocked recompute` |
| Stop HTTP, leave SQL up, try title `gone` | Connection refused. Server-side `bd show` still showed `edited`, `in_progress`, assignee `alice` |

HTTP writes go straight to the authority. There is no client push step.
Treat a disconnected write as failed. Re-read after an ambiguous timeout
before retrying. A 409 requires refreshing the claim. The test covered
sequential claims, not simultaneous requests or stale title guards.
Keep `http_target.json` and tokens out of source control. Pin the project
from a trusted source. Use a fresh directory because connect changes the
backend selection. `bd connect --clear` restores the selection per help.

## Offline edits and publication

The script creates sibling repositories `a/` and `b/`, each with
`.beads/metadata.json` and its own `.beads/embeddeddolt/lab/`. The sibling
`hub/` is a Dolt file remote containing a manifest and chunks. It is neither
a working database directory nor a Git origin. Access here was controlled
by private filesystem permissions. A real remote would need separate Dolt
credentials and transport protection.

The essential sequence below runs inside the disposable HOME with an
empty hub, initialized A and fresh B. The script supplies the isolation
and checks. Clone from the seeded hub to share history and project ID.

```sh
id=$(bd -C a create base -t task --silent)
bd -C a dolt remote add origin "file://$PWD/hub"
bd -C a dolt push origin
bd -C b init -p lab --remote "file://$PWD/hub" --non-interactive --skip-agents --skip-hooks
bd -C b show "$id" --json
bd -C a update "$id" --title later-a
bd -C a dolt push origin
bd -C b sync --remote origin --json
bd -C b show "$id" --json
```

The full run added a conflicting B edit before A's update.

1. Rename the hub away. B successfully wrote and read `offline-b`.
   `bd sync --remote origin --json` exited 1 on the missing path.
2. Restore the hub. After a timestamp gap, A wrote `later-a` and pushed.
   B's direct push exited 1 with `non-fast-forward`.
3. B synced, then A synced. Both reported success and showed `later-a`.
   B emitted a last-write-wins notice for `title` and `updated_at` outside
   the JSON. A successful push alone cannot prove the local edit survived.
   Preserve the intended change and compare the read-back before declaring
   success. Avoid automatic force pushes.
4. On B, `bd federation add-peer peer "file://$PWD/hub"` named the same
   remote. A fresh title `published-via-peer` reached A via
   `bd federation sync --peer peer --json` and `bd dolt pull origin`.
   `Pushed` was true despite `PushedCommits` being zero.
5. With the hub absent, federation exited **0** with `Error: {}`,
   `Fetched: false` and `Pushed: false`. With competing `town-b` and
   published `town-a` titles, it again exited **0**. Fetch succeeded,
   merge and push failed, and `Conflicts` was null. Text output reported
   error 1105 and an autocommit rollback. Retrying with `--strategy theirs`
   still left B on `town-b` and A on `town-a`. Inspect each peer's
   `Error`, `PushError`, `Fetched`, `Merged` and `Pushed`, then verify data.
   Escalate divergence for review.

Prefer explicit named-remote `bd sync` for isolated replicas. Keep claims
and approval decisions online. CLI help also defines sync exit 2 for
unresolved conflicts, 3 for exhausted transient retries and 4 for stuck
dirty state. Only 0 and 1 occurred here. No hosted remote, cross-host
authentication, TLS proxy, managed SQL proxy, clock skew, or recovery of an
unresolved merge was tested.
