# Strand readiness

`bd ready` doesn't know about Herdr handoffs or approvals. A task can be
listed there while its workgraph is still waiting for a result. For example, a task can still need a result from a different project.

`strand.Evaluate` combines both sources. It only ever withholds tasks that
`bd ready` lists, and anything it can't resolve counts as a hold. Run `strand --repo DIR status [ID]` to inspect the holds. The CLI
leaves approval gates pending because it cannot verify their revisions.
`strand ready` still prints the native list.

```go
graph, err := strand.Read(ctx, repo)
readiness := strand.Evaluate(graph, map[string]strand.Verdict{
	"source-graph-id": strand.VerdictApproved,
})
r := readiness["wg-example"] // Column, Blocked, Claimable, Holds
```

Pass the whole graph, not a subtree. A bead is claimable only if it has no
holds. Each hold names its kind and source.

## Columns

| bd status | Column | Blocked by its status |
| --- | --- | --- |
| `triage` (custom) | Triage | no |
| `backlog` (custom) | Backlog | no |
| `open` | Ready | no |
| `in_progress`, `hooked` | In progress | no |
| `verify` (custom) | Verify | no |
| `closed` | Done | no |
| `blocked`, `deferred`, `pinned` | Backlog | yes |
| anything else | Triage, with an “unmapped status” hold | no |

Only `open` can be claimed. Blocked is a separate flag, so an open task with
a pending handoff stays in Ready and shows as blocked. Work in progress can
be blocked too.

**Custom statuses.** Give `triage`, `backlog` and `verify` any category except
`active`. `bd ready` includes every custom `active` status, so
`triage:active` would offer untriaged work to agents. For example:

```sh
bd config set status.custom "triage:frozen,backlog:frozen,verify:wip"
bd create --status triage "New idea"
```

Without `--status`, a new bead is `open` and can be claimed immediately.

## What holds a task

- **Prerequisites.** Each one must be `closed`. bd also lets a `pinned`
  prerequisite through; Strand and the Herdr runner don't. Targets outside
  the graph hold the task, including `external:` references.
- **Ancestors.** Every container must be open or in progress, and not blocked.
  This covers legacy Herdr parents, which bd can't see.
- **Handoffs.** `approval` needs an explicit verdict. `complete` needs every
  task below the source to be closed, `milestone` the listed ones. A handoff
  also waits for any pending handoff upstream. Unknown sources, recipients
  and gates, and cycles, are held.
- **bd.** An open task missing from `bd ready` is blocked. An export has no
  `bd ready` result, so nothing in it can be claimed.

Epics, gates and tasks removed from their workgraph are never claimable.

**Approvals.** A missing, empty, rejected, stale or unrecognized verdict
leaves the gate closed, even if all the source's tasks are done. Strand can't
check a verdict's revision, because a `Node` has no approval or published
artifacts. The caller must report an outdated approval as `VerdictStale`.

## Claiming work

Don't use `bd ready --claim` or `bd close --claim-next` on a Herdr project.
They pick from the native list and can take a task with a pending handoff.

`Claimable` describes one read. The code that claims a task should evaluate
again under its own lock, then use a guarded write such as
`bd update ID --status in_progress --if-status open`. No Strand code
does this yet.

## Differences from Herdr

Strand is stricter in two places. Any closed or held epic above a task holds
it, while Herdr only checks whether the direct one is closed. Gates also
count tasks in workgraphs nested below the source.

Herdr starts only queued sessions. Strand doesn't check for that, so
claimable doesn't mean the runner will launch it. Archived workgraphs and detached sessions remain visible for inspection and cannot be claimed.
