# Push local Beads edits to Amythest

`st` can compare an independent, embedded bd 1.4 checkout with a named
Strand server. It syncs **title, description, acceptance criteria and
priority on existing beads**. Amythest mounts sync with the opt-in
[private editable view](strand-views.md#private-configuration). Both routes
use the same enrolled store. The owner can [authorize a
replica](#authorizing-a-replica) in private mode.

If the client disconnects during a push, the server gives the write up to
four minutes to finish. This allows the store to complete its journaled
edit. Compare the local and server revisions again before retrying.

If the server refuses a particular edit but still allows a project read,
`st push` can send the other independent edits. The command reports the
refused bead and exits nonzero while refused edits remain. A local closed
or archived status describes your checkout. The server can have other
reasons to refuse the edit. Compare again before resolving the unsent work.

## Connect a checkout

Start with a trusted copy of the same project. The project ID and full
bead IDs must match the server. Keep the authority's database, enrollment
state, signing key and backend credentials off the client. Use a separate
unenrolled local database. There is no clone or database replication step
in these commands.

Use the project ID verified against the server, a trusted base URL, and
a bearer token from the environment. For `origin`, supply
`STRAND_TOKEN_ORIGIN` through your secret manager. A second remote named
`lab` uses `STRAND_TOKEN_LAB`. Names start with a lower-case letter and
contain up to 63 lower-case letters, digits or underscores. Use HTTPS.
Plain HTTP is accepted only for numeric loopback addresses. The client
rejects URL credentials, queries and fragments and does not follow
redirects, use an ambient proxy, or load an Amy session.

```sh
st --repo "$repo" revision --json
st --repo "$repo" remote add origin "$base_url" --project "$project"
st --repo "$repo" remote list
st --repo "$repo" remote check origin --json
```

Add contacts the server and records a separate comparison base for each
name. It refuses to replace an existing remote. First-contact differences
have no common base and appear as conflicts. Check them before working
offline. Commands without a name select `origin`.

## Work offline

A normal bd edit is the pending change. It survives a disconnect and a
restart. There is no daemon or second queue to keep in sync. For example,
with an existing task in the local checkout, edit while disconnected and
inspect the change without a token or network.

```sh
(cd "$repo" && bd update "$id" --title "Test the release candidate")
st --repo "$repo" remote status
```

When reconnected, compare against a live read and transfer the changes.

```sh
st --repo "$repo" remote check
st --repo "$repo" push
st --repo "$repo" pull
```

Push sends only outgoing fields. Pull writes only incoming fields through
the guarded local store. A local title and incoming description on the
same bead can coexist. Both commands fetch first. Neither uses timestamps
to pick a winner. A successful push includes an authoritative read-back.
A browser GET to `/kanban/api/strand/edits?project=KEY` sees the new
revision and fields on its next read. Snapshot-based board views still
depend on their own refresh.

- **Freshness** includes the last successful read time in UTC, the server
  revision, the local revision and the server-verified identity. `live`
  describes this command's observation. `cached` describes a local comparison.
  After failure, `offline`, `denied`, `stale` or `unavailable` marks the
  last known view. The time is the client's observation time.
- **Retry** the command after reconnecting or restoring access. If the
  reply was lost after a commit, matching fields become the new base on
  the next read. Repeating a push sends no write for those fields. A
  duplicate wire PATCH with a spent revision gets 409. A stale guard
  stops the command. Inspect `remote check` before retrying.
- **Partial transfers** are possible. One request edits one bead. The
  client saves progress after each read-back. `applied` lists confirmed
  changes from this invocation. An omitted ID after a lost response can
  still have committed. Inspect before retrying. There is no batch rollback.
- **Unsupported changes** include missing beads and changes to locally
  observed status, assignee, type, parent, dependencies, labels, external
  reference or metadata since add. Affected beads are skipped. Push and
  pull exit nonzero even if other beads transferred. Fields outside
  `store.Snapshot` such as bd notes are invisible. Server status, readiness,
  claims, decisions, artifacts, reviews and structural changes never sync.
  Use the trusted service for those operations.

Use `--json` for `local_revision`, `server_revision`, `checked_at`,
`freshness`, `actor`, `changes`, and any `applied` or `retry` information.
Each change names the bead and its `outgoing`, `incoming`, `conflicts` or
`unsupported` fields. Failures exit nonzero and put `code`, `error` and,
when available, a `report` on stderr.

## Resolve a conflict

If both sides changed a field differently, push and pull stop before
writing the conflicting plan. A fresh check shows the common base when
known and both current values. The local database retains the local edit.
The server retains its own edit. Copy any values you want to preserve
before explicitly choosing a side.

```sh
st --repo "$repo" remote check origin --json
# Set local_rev and server_rev from the same inspected report.
st --repo "$repo" remote resolve origin "$id" local \
    --if-revision "$local_rev" --server-revision "$server_rev"
st --repo "$repo" push origin
```

`local` acknowledges the seen server values as the new base for conflicting
fields only. The later push still needs a fresh server guard. To keep the
server values instead, use `server` in the resolve command. This replaces
only the conflicting local fields. To combine text, edit locally and
inspect a fresh report before resolving. Either revision changing invalidates
the choice. There is no force or automatic conflict resolution.

Keep the private `.beads/strand-remotes/` directory out of source control,
exports and shared checkouts. It contains URLs, project pins, comparison
values, the last server projection and local fingerprints. It never stores
the bearer. Revocation prevents new server access but cannot retract
already downloaded content. Trust the local project, its configuration,
the remote URL and the bd executable before supplying a token. A separate
advisory lock serializes sync commands. Each checkpoint uses a private
temporary file, sync and rename. Independent bd writers ignore Strand
locks. Avoid concurrent edits during transfers. For interrupted local
store writes follow [store recovery](strand-store.md).

## Private server binding

Sync is off unless private login, `AMYTHEST_STRAND_VIEWS` and
`AMYTHEST_STRAND_EDITS` are configured. Sync reuses the editable adapter's
configuration loader and its checks on source paths, grants, project IDs
and gate keys. No separate sync credential or database configuration is
read. The web editor selects the configured alias `KEY`. The sync endpoint
selects the pinned `project_id` from that binding. Duplicate project IDs
disable sync because a replica cannot choose between aliases. A broken
binding never falls back to an export.

GET `/api/strand/sync?project=ID` returns `project_id`, `revision`, `actor`
and `beads` keyed by full ID. PATCH at that URL takes one JSON object
with `revision`, `id` and one or more of `title`, `description`,
`acceptance_criteria`, `priority`. An optional PATCH `If-Match` must
quote the same revision. PATCH is limited to 1 MiB. The client accepts
views up to 32 MiB.

The server verifies the caller, origin and project Read grant. PATCH also
requires Edit. A browser must supply its session cookie and a CSRF token
for writes. Agent requests use one bearer token and no cookies. The server derives the actor from the verified
credential. Client identity, status, assignee, metadata, controller,
approval and confirmation fields are rejected. The request handler joins
signed Reviews and Read at one revision. The enrolled writer checks proof,
grants and the original revision again under lock. It invalidates affected
approvals on reviewed changes. Sync supplies no human confirmation and
cannot authorize a decision, claim, enrollment or recovery.

Only the service should have write access to the authoritative project.
Keep direct bd, SQL, native remotes, gate state and filesystem access
behind the OS boundary. See [enrollment](strand-gates.md) and the
[access policy](strand-access.md).

## Authorizing a replica

1. Enable a private [editable project](strand-views.md#private-configuration)
   with the owner's grants. A snapshot alone does not enable sync.
2. Open **Access settings**. Create a **Strand sync** credential and store
   its one-time secret in the client's secret manager. The device pairing
   flow cannot issue these credentials.
3. Copy the displayed `client:<ClientID>` into that project's `grants`
   map in `AMYTHEST_STRAND_EDITS`. Use `["read"]` to compare and pull or
   `["read","edit"]` to also push. Preserve existing grants. Restart the
   service and verify the actor with `st remote check origin --json`.
4. To rotate, replace the token in Access settings, switch the client,
   then revoke the previous token. Use the short token ID to distinguish
   the overlapping credentials. The client ID remains stable. Revoke
   every active token for a device when retiring it. Credential operations
   are audited in the private auth store. Track grant changes with the
   private server configuration.

The private guard accepts agent tokens only on the exact sync path with
GET and PATCH. Readers, collectors, legacy tokens and session bearers
cannot use that path, even with project grants.

This mount exposes only sync. The remote library's stateless MCP tools
and published artifact preview handler remain separate from this binding.
It neither publishes snapshots nor changes the export route's permissions.

## Verification

```sh
go test -mod=readonly -short ./internal/strand/remote ./cmd/strand
go test -mod=readonly -short -run '^TestStrand(Sync|Edit|Agent)' ./internal/server
go test -mod=readonly -race -count=1 -timeout 30m -run '^TestStrandSync' ./internal/server
go test -mod=readonly -race -count=1 -timeout 30m -run 'TestRemote' ./cmd/strand
go vet -mod=readonly ./internal/server ./internal/strand/remote ./cmd/strand
```

The longer tests require bd 1.4. Check for a pass in the verbose output of
`TestStrandSyncProcessOverLoopback`. Short mode or a missing bd skips it. They generate separate temporary stores
with isolated homes, temporary credentials, a local artifact store,
in-process HTTP recorders and a loopback listener. They exercise native bd edits, disconnects,
lost replies, duplicate pushes, conflicts, pull, browser reads and writes,
MCP calls, revocation and artifact access. No production server, TLS proxy,
production credentials, hosted database or deployment is involved.

`TestStrandSyncProcessOverLoopback` issues a temporary credential through
the authenticated owner API and runs the built CLI against the private
guard. It rotates the credential, disconnects mid-write, reconnects, resolves conflicts and verifies
that revocation stops subsequent pushes.

`TestStrandSyncToEditableWeb` uses a synthetic agent verifier on a test
copy of the checked binding and calls the inner handler in process. It
also verifies that the real private guard refuses that bearer. A separate
authenticated browser reads the pushed edit through the mounted web edits
route. The test checks the exact revision, pulls a session edit back to
bd and verifies that competing edits in bd and the web editor surface
both titles without an overwrite. The completion gate stays pending and
the export stays unchanged.
