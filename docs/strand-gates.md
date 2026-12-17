# Strand versioned reviews

The [local store](strand-store.md) enforces [review rules](strand-review.md)
for explicitly enrolled embedded Beads projects. All handles check enrollment
inside the writer lock, including handles opened before enrollment.
`Create`, `Update`, `Claim` and `Recover` keep their signatures. The legacy
verdict argument to `Claim` is ignored everywhere.

## Service setup

Use one trusted writer for each project. Supply `gates.Authority` from private
service configuration. It needs a random, persistent 32-byte key kept outside
the checkout, an `access.Verifier`, and a function that loads the current
project grants keyed by stable `access.Identity`. Use separate keys for
independent authorities. The verifier, grants and confirmation callback are
trusted Go code. Never construct them from a request.

Provision once in an administrator-only setup path. Inspect existing data and
supply the full ruleset, including any requirements that lived outside Strand.
The store discovers Herdr approval flows itself. Enrollment can change native
readiness immediately. It never imports old verdicts or guesses the meaning
of third-party metadata. Rules are fixed at enrollment. There is no public
disable, waiver, takeover, rule removal or approval withdrawal operation.

```go
// setup is a trusted service operation. base was opened with store.Open.
// Read the project ID and exact target IDs from the verified local project.
func setup(ctx context.Context, base *store.Store, a gates.Authority,
    revision, root string) error {
    return base.ForRequest(a, access.Proof{}).EnableGates(ctx, revision, []review.Rule{
        {Scope: review.Subtree, Target: root, At: review.Complete},
    })
}
```

For each subsequent operation use `base.ForRequest(authority, proof)` with
fresh transport credentials. Plain handles can still read the local database.
A managed write without the matching authority fails. A request-scoped handle
also refuses ordinary writes to an unenrolled project. Keep provisioning,
`SyncGates` and recovery private to the service. Possession of the authority
allows these maintenance operations. The store's raw local `Read` is privileged
and must stay behind a read authorization check.

## What a person confirms

`Reviews(ctx)` requires Read and returns a project revision, tasks by full ID
and the decision history. A task includes its current version, pending gates,
reviewed manifests and checked readiness. Show the actual work and pinned
inputs for that version before requesting a decision. Use the same snapshot
for both the displayed work and the review request.

```go
d := gates.Decision{
    Gate: selectedGate, // one of view.Tasks[id].Pending
    Seen: view.Tasks[id].Version,
    Verdict: strand.VerdictApproved,
}
err := request.Decide(ctx, view.Revision, d)
```

The store discards `Proof.Confirmed`. A cookie and CSRF token identify a
session that an agent could also hold. Bearers cannot review, even with a
Review grant. A browser needs the project Review grant **and** a separate
human confirmation. The service must verify and consume a fresh single-use
proof bound to every field of the store's `gates.Challenge`, including the
authenticated user, project, bead, snapshot, operation and exact decision
or proposed edit digest. Verify the response synchronously. Do not wait for
a user or reenter the store while holding its lock. A missing or failed
callback leaves the write denied. This code supplies no human authentication
ceremony. A route must never substitute a checkbox, request flag, report,
agent session or browser cookie for that ceremony.

Contributors include authenticated editors, claimants and result publishers.
The store also excludes matching assignee and artifact author identities
from review. Changing the assignee or claiming under a different label cannot
erase the recorded contributor. A reviewer cannot then claim, complete or
dispatch work using their own decision. Legacy attribution, aliases across
providers and people sharing credentials require trusted identity mapping
and migration outside this package.

## Two revisions

* `Snapshot.Revision` guards the complete project, native readiness and
  signed gate state. Reread on `store.ErrStale`. Never silently upgrade a
  stale request to the latest revision.
* `Task.Version` is a domain-separated SHA-256 digest over the project and
  task IDs, reviewed Strand fields, labels, typed links, canonical issue
  metadata, lineage, result generations and manifests. It includes descendant
  and upstream results and their closure, including the source of an approval
  handoff. A manifest covers all SHA-256 OIDs, sizes, paths, authors, assets
  and ordered inputs. Native readiness, presentation fields, the task's own
  status and assignee are excluded. A claim alone preserves the version.
  Reopening and reviewed edits advance a durable generation so restoring the
  same text or result through the writer cannot revive an old approval.

Each decision names the full gate, including its task, checkpoint, scope,
target and any prerequisite. The writer rebuilds containment and policy
under lock. A previous approval counts only for that version and a reviewer
who still has Review and remains independent. A stale `Seen` returns
`access.ErrStale`. A confirmed duplicate by the same reviewer on a fresh
snapshot adds no record. A conflicting decision returns `gates.ErrDecided`.
Rejection keeps the gate pending until a new revision can be reviewed.

`Publish` requires Edit and a validated `artifact.Manifest` naming the exact
bead. An optional graph must match the owning workgraph. Publish a changed
result before requesting review. The storage integration must verify the
bytes on upload and retrieval, serve the reviewed objects by digest, and
keep active HTML isolated from login credentials. Mutable filesystem paths,
unmodeled bd fields and arbitrary report contents cannot establish identity
or approval.

## Checks on writes

| Operation | Enforcement |
| --- | --- |
| Create | Edit on the parent, or project Edit for a root. New work must be unstarted. The proposed graph determines inheritance. |
| Edit | Edit on field and link changes. Changing reviewed content and advancing in the same edit is refused. Reopen closed work before changing it. |
| Claim and status | `AuthorizeStatus` compares with the locked status. A direct close can cross both Start and Complete. Hooked and verify cannot skip Start. Pinned and unknown statuses are refused. Claim also requires native readiness and a matching or empty assignee. |
| Move, detach, unlink, promote or change controller | Edit and a separate confirmed Decide bound to the precise plan. The store checks the original scope and validates the proposed graph. A declared edge rule requires a real blocks link. |
| Dispatch | A trusted synchronous callback performs Spawn with Run or Handoff with Edit on the receiver under the lock. Consume only its reviewed `Task.Inputs`. A returned snapshot cannot authorize a later external action. |

An ordinary unenrolled project retains local commands and gets no automatic
policy files or status reconciliation. A caller cannot supply a verdict to
open a pending Herdr handoff. Sensitive local edits are held on recognized
policy markers and gate issues, and structural edits through handoff scopes
require enrollment. Unknown external conventions require explicit migration.

## Native readiness and sample workflow

An incoming workgraph approval creates a Handoff edge gate per receiving
task and source epic. A decision on one receiver cannot release a sibling.
Upstream handoffs, completion and milestone conditions still go through
`strand.Evaluate`. For an open task with a Start or Handoff hold, the
writer projects `blocked` into Beads. It remembers which blocks it owns
and only reopens those. Existing manual blocks, other stages, containers
and foreign metadata stay in place. A Complete or Spawn requirement
alone leaves an otherwise ready task available to start.

The generated sample workflow fixture has four sibling approval entries, a nested
approval and a completion handoff. Four other tasks stay ready. Approving
one entry releases just that receiver. Changing its source's artifact digest
restores the hold and prevents dispatch. The tests compare the native list
read through Strand with checked readiness and the snapshot blocked signal.
They also exercise upstream and completion gates independently.

`bd ready` and the native `st ready` reader see projected statuses. The web
snapshot view and readers calling `strand.Evaluate(graph, nil)` remain
conservative after approval. They need a refreshed snapshot and the
authorized readiness from `Reviews` for positive verdicts. Herdr must use the
same view and route claims, spawns and deliveries through this writer. No
web, CLI, MCP or Herdr route is installed here. No live client parity test
was run.

## Durability and trust boundary

The private directory `.beads/strand-gates/` marks enrollment. The writer
atomically replaces its HMAC-SHA256 authenticated `state.json` under
`.beads/strand.lock`. Missing state inside the directory, a bad MAC or a
different project fails closed for writes. Managed recovery also verifies
the journal against the signed state before resuming an authorized edge
batch.

Invalidation precedes the native write. A failed write can require a new
review even if the original issue survived. Policy persistence, bd updates
and projection of multiple statuses are separate transactions. A command
may have taken effect before a later error. Inspect the current state,
use `Recover` for a pending journal, and run `SyncGates` to reconcile a
failed projection or external grant change. Keep runners behind the writer
while reconciling. A direct reader can see intermediate statuses. Native
readiness alone never grants permission.

Filesystem access, direct bd or SQL writes, a bd serve token, other binaries
and Dolt pushes bypass this Go boundary. The lock is advisory. An attacker
who can remove the enrollment directory, restore old signed state or change
the executable is outside the guarantee. Isolate the authoritative project,
keys, database and backend credentials from agents. Back up the database,
state and pending journal consistently. Require an external trusted head
if rollback resistance is needed.

Treat offline changes as proposals. Keep decisions, claims, dispatch and
completion online. Reconcile proposed edits against fresh authoritative
revisions and verified object bytes through the writer. Never accept a
replica's status, private state, approval metadata or a successful merge
as authority. This implementation provides no remote merge guard or
cross-project handoff.

## Focused verification

```sh
go test -mod=readonly -short ./internal/strand/gates ./internal/strand/store
go test -mod=readonly -race -count=1 -parallel=3 ./internal/strand/gates ./internal/strand/store
```

The integration cases use bd 1.4 with generated temporary projects,
isolated homes and synthetic verifiers. Short mode skips real bd commands.
