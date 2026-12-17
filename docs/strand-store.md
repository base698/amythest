# Strand local Beads store

`internal/strand/store` writes through **bd 1.4** in a trusted local embedded
Dolt project. The [Strand CLI](strand-cli.md) uses this store for local edits.
The library needs a Unix filesystem with advisory locks and atomic rename.

## Editing a bead

Open the directory containing `.beads`. Keep the revision from the read that
informed the edit. Use the full issue ID even when a workgraph alias selected
the view.

```go
func rename(ctx context.Context, repo, id, title string) error {
    s, err := store.Open(ctx, repo)
    if err != nil {
        return err
    }
    v, err := s.Read(ctx)
    if err != nil {
        return err
    }
    ref, err := v.Ref(id)
    if err != nil {
        return err
    }
    return s.Update(ctx, v.Revision, ref, store.Edit{Title: &title})
}
```

Each write takes one snapshot revision. Re-read after success. On
`errors.Is(err, store.ErrStale)`, compare the new snapshot with the user's
original edit before retrying. Even an unrelated issue change can invalidate
a revision. A returned create ID is provisional until success or recovery.

| Operation | Behavior |
| --- | --- |
| `s.Create(ctx, v.Revision, store.NewIssue{Title: title, Parent: &epic})` | Returns a `strand.BeadRef`. Defaults to an open task at priority 2. Uses the configured issue prefix and a random suffix allocated before writing. |
| `s.Update(ctx, v.Revision, ref, edit)` | Only supplied fields change. A pointer to an empty description, acceptance or assignee clears it. A zero priority is valid. |
| `s.Claim(ctx, v.Revision, ref, assignee, verdicts)` | Re-evaluates [readiness](strand-readiness.md) on the locked whole graph. Requires a claimable open issue and an empty or matching assignee. Pass nil for unverified approvals. |
| `s.Recover(ctx)` | Reconciles an interrupted write. Returns the subject and whether the change took effect. A zero reference means there was no pending operation. |

### Hierarchy and links

Set `Edit.Parent` to an epic reference to move a task or an entire subtree.
Use `&strand.BeadRef{}` to detach. Leaving it nil preserves the existing
native edge or legacy fallback. Explicit moves clear the old
`workgraph.parentId` hint so detaching cannot restore an obsolete parent.
Only `parent-child` edges establish native nesting.

```go
edit := store.Edit{
    Parent: &epic,
    Add: []store.Link{
        {Type: "blocks", Target: prerequisite},
        {Type: "discovered-from", Target: origin},
    },
}
```

A link goes from the edited issue to its target. Use `Remove` with the
exact same type and target. Beads stores one type per ordered pair.
A mismatched removal fails before writing. Unresolved and external edges
remain visible. New links require exact local references. The store checks
containment, duplicate graph IDs and new blocking cycles before writing.

### Metadata ownership

A snapshot includes the projected `strand.Graph` and raw JSON metadata by
issue ID. The metadata map is for inspection. Ordinary field edits leave
metadata alone. There is no whole-issue or arbitrary metadata setter.

Pass `Edit.Controller = &store.Controller{GraphID: graphID, Session: next}`
to promote a task in place or change an epic's controller. A nil session
clears the controller. `strand.PlanController` owns the workgraph ID,
controller, controller history and approval invalidation. It keeps the
outgoing session's unknown fields and makes a same-session retry a no-op.
The store preserves other keys, members, files and evidence. JSON object
order and whitespace may change. Numbers never pass through floating point.
The library never rewrites project metadata or derives identity from a prefix.

## Consistency and recovery

Open checks `.beads/metadata.json`, the embedded database path and
`bd context`. Each command rechecks the pinned project, uses `--sandbox`
and an explicit database, and runs with a disposable home and an environment
allowlist. Queries also use `--readonly`. Redirects, HTTP targets, routing
sidecars and server backends are unsupported. Use a trusted bd executable
and project configuration. The process has no OS network sandbox.

Reads compare full, unlimited issue lists on both sides of `bd ready`.
They include closed, gate, infrastructure and template issues. Ephemeral
wisps are outside the store. Three unstable attempts return `ErrStale`.
The reader orders labels and typed dependencies consistently, then uses
`strand.ReadSnapshot` for hierarchy and handoffs. Only live ready membership
supplies `BDReady`. Cold reads have no cache or backup fallback.

The revision hashes the project ID, canonical list rows and ready set.
The native `bd show` revision alone misses dependency changes. Field writes
also use `bd update --if-revision` with the signed revision from the guarded
read. Claims add status and assignee guards. All edge changes for one edit
run in a single `bd batch` transaction. A fresh list verifies the result,
including raw metadata. This avoids trusting a create response that can
round large integers.

All store handles for the same directory serialize on `.beads/strand.lock`.
Keep other writers out during edits. Independent bd clients ignore this lock
and bd 1.4 has no revision guard for dependency changes. An outside write can
race a batch or a readiness decision. The list comparison cannot detect a
change that is completely reversed between reads.

Before writing, the store syncs and atomically installs a private
`.beads/strand-pending.lock` file with the subject, expected hashes and any
remaining edge instructions. Fields and links use separate transactions.
A direct bd reader can see their intermediate state. Store reads and writes
return `ErrPending` until recovery completes.

| Observed on recovery | Action |
| --- | --- |
| Original subject | Clear intent and report unapplied. |
| Expected final subject | Clear intent and report applied. |
| Expected project after fields or create, before links | Revalidate the edge plan, run only that batch, then verify and clear. |
| Divergent subject or intermediate graph, corrupt journal, wrong project | Stop with a conflict and retain the journal. No automatic overwrite or rollback. |

Recovery compares the issue fields represented by Strand, raw metadata,
labels and typed edges. It ignores generated timestamps, counters and
unmodeled fields. The live read revision covers the broader list output.
Recovery never replays a create, controller transfer or claim. Preserve a
conflicted journal and inspect the project with the read-only reader before
reconciling it. The store has no force or discard operation.

## Verification

```sh
go test -mod=readonly -short ./internal/strand/store
go test -mod=readonly -race -count=1 -parallel=3 ./internal/strand ./internal/strand/store
go vet -mod=readonly ./internal/strand/store
```

The real-bd tests require bd 1.4 on PATH and skip in short mode. They
initialize temporary embedded databases with isolated homes, copy the
generated `wg`, `hq` and `gt` fixtures and check edits across fresh opens.
They exercise stale writers, changed dependencies, competing claims and
edits, preserved foreign fields and interrupted commands. These are
synthetic Herdr and Gas Town examples. No live project, remote service,
machine power loss or full production-scale workload was tested.
