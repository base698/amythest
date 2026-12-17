# Reading migrated Kanban boards from Beads

`internal/strand/boardstore` is a local adapter for a project created by the
[board migration](strand-migration.md). Production still uses
`*board.Store`. No route, client, queue, or writer selection has changed.

## Read a board

Use a trusted host-selected directory containing the embedded bd 1.4 project.
Open it once, then obtain one view per request. A view includes every board in
the project. Authorize the requested board before exposing its contents.

```go
s, err := boardstore.Open(ctx, repo, nil)
if err != nil {
    return err
}
v, err := s.Read(ctx)
if err != nil {
    return err
}
active, err := v.Load("library")
if err != nil {
    return err
}
return display(active, v.Revision())
```

`Read` brackets a read-only, in-memory `bd export --all` with matching
[Strand store](strand-store.md) reads. It checks the export's references and
containment against the native graph. It never opens board Markdown, YAML,
a JSONL backup or a rehearsal target. Dolt may refresh local files and the
store takes its normal lock. A conflict or incomplete read returns an error.
Budget for multiple full-project queries. Reuse the view across board lookups
within a request and discard it after a change.

| Method | Result |
| --- | --- |
| `BoardNames`, `ListBoards` | Stable names, sorted summaries, active counts, focus, workspace, archive and dispatch settings |
| `Load`, `ReadWithArchive` | Active cards, or active and Done from the same view, in Kanban column and position order |
| `ListArchived` | Done cards, newest completion first with update time as fallback, existing fuzzy search and limits |
| `ResolveCard(id)` | Current board, card, full project and bead IDs, and typed native dependencies, including for Done cards |
| `ListAttachments`, `OpenAttachment` | Active card attachments on the named board, with the existing file and metadata return types |

A board epic carries `amythest:board:<name>`. Each card has a unique
`amythest:card:<id>` and a native `parent-child` edge to its current epic.
A link to an old board can resolve by card ID. Check access to the destination
before following it. A write or download on the wrong board fails. Neither
titles nor prefixes establish identity. Related edges do not place cards.
Unmapped children, duplicate identities and ambiguous parents fail the read.

Native titles, descriptions, assignees, priorities, labels, statuses and
comment bodies are read on every refresh. Imported comments keep their card-local
IDs, order and exact timestamps. Native additions use their bd IDs. Metadata
retains columns for imported blocked cards, placement, agent, milestone,
attachments and transfer audit. A deferred Ready card on an archived board
retains its original column. Native status changes use the Strand column
mapping and append after existing positions, with card ID breaking ties.
Native reparenting preserves the numeric position and existing audit. It does
not record a Kanban transfer or renumber the destination. The view suppresses
a focus pointer to a closed or transferred card.

New migrations store date-only deadlines as midnight UTC in `due_at`.
The adapter uses the UTC calendar day and observes native changes and clears.
For earlier migrations a missing native date falls back to the original date
in metadata. Clearing a later override on those records reveals the original
until an explicit metadata upgrade. Native sub-day precision has no Kanban field.

## Attachment bytes

For downloads, supply `files` from
`boardstore.NewAttachments(absoluteKanbanRoot, verifiedInventory)` to `Open`.
Use the trusted inventory from the same migration and an immutable copy of
its payloads under `<root>/<original-board>/attachments/<card>/<id>-<filename>`.
Only that payload tree is needed. The card and attachment IDs select the
inventory entry even after reparenting. The reader checks the current metadata,
opens each component without following symbolic links, verifies regular file,
size and SHA-256, and rewinds the descriptor. The caller closes it. Configure
the correct project and inventory together. The inventory is not a grant.
With nil storage attachment metadata remains available and downloads fail.
Done cards retain metadata and can use their files again after reopening.

## Conditional edit

Carry the revision delivered with the displayed board across the client round
trip. A handler can obtain a fresh view and pass the **original** token.

```go
updated, err := v.UpdateCardIf(ctx, displayedRevision, boardName, cardID, board.CardPatch{
    ExpectedDescription: &displayedText,
    Description: &newText,
})
```

A plain, claimable Ready task under an active, open, top-level board can
change title, description, assignee and priority in one request. A nil field
keeps the previous value. An explicitly blank assignee clears the assignment.
Assigning a person leaves the task Ready and the agent field untouched.
The adapter accepts board priorities P0 through P3. Native P4 displays as
P3 and stays P4 until a client explicitly writes a priority.

The project revision is mandatory. An optional expected description compares exactly,
including an explicit empty string. A mixed unsupported patch fails before
writing. The ordinary unguarded `UpdateCard` and other client mutation
methods return `boardstore.ErrUnsupported`. Managed projects still require
their trusted authority.

The adapter uses one field-only `store.Update`. The store checks the project
revision under `strand.lock`, uses native `--if-revision`, journals intent and
verifies the result. There is no second metadata or dependency write. A fresh
view verifies the returned card. Keep independent bd writers out during
edits. They ignore the lock, and the native guard alone cannot protect a
concurrent reparent. The Strand revision covers list rows, edges and readiness,
not every possible comment-body change or attachment byte.

- On `store.ErrStale` or `board.ErrDescriptionChanged`, reload and compare.
- On `store.ErrPending`, use the existing store recovery procedure.
- On `boardstore.ErrReadback`, the edit succeeded but verification through
  Kanban failed. Inspect a fresh read before deciding what to do. Never
  replay a write automatically.

## Guarded archive and restore

`ArchiveCardIf(ctx, revision, name, id)` moves a claimable Ready task
to Done. `RestoreCardIf(ctx, revision, name, id, board.Ready)` reopens a
Done task, including an imported Done card, at the end of Ready. Pass
the revision from the displayed board. Both operations use one guarded
native status write and verify the full returned card, including comment
history and attachment references.

These methods support a subset of the board workflow. They return
`ErrUnsupported` when completing or reopening work would require other
changes.

- The card must be independent, on an active board with dispatch disabled.
  It must have no links except its board parent. Focused cards need a
  separate focus update. A stale focus pointer also prevents a restore.
- Archive requires an empty archive. The existing client prepends Done
  cards, whereas the native status change would append one. Cards originally
  imported as Done cannot be re-archived through this path.
- A restore must land after all existing Ready cards under the original
  placement rules. A restore into another column or one that would
  resurrect a blocked assignment remains unsupported.

## Integration still needed

1. Replace concrete store dependencies in the HTTP API, MCP and server with
   request-scoped interfaces. Keep authentication, CSRF, confirmation and
   project access checks. Pass revisions through the clients, for example
   with ETag and If-Match. Keep `/api/boards`, `kanban.py` and `amy` wire
   behavior covered while adding conditional edits.
2. Use the same verified card mapping for notes, canvases, Work bindings,
   archive links and Agent Jobs. Retain card IDs, assignment, agent and dispatch
   settings. This package neither launches jobs nor changes their history.
   Verify offline queues and retries separately.
3. Implement guarded create, delete, settings, comments, labels, agent,
   remaining status and archive transitions, reorder, task moves and attachment mutations.
   Transfers need one recoverable operation covering placement, audit, focus
   and payload references. Keep a single authoritative writer. Never retry an
   unsupported mutation against Markdown.
4. Run the full client suite against that backend, including a write from
   each client observed exactly once by every other client. Check recovery,
   permissions and production-scale latency before switching any routes.

**Markdown exports.** Retain read-only exports through the rollback
window. Verify a restore and migrate consumers of board paths before
retiring them. Keep attachment payloads, the
migration inventory and independent backups under their own retention rules.
Never ingest edits from an export. This change schedules no export or deletion.

## Verification

```sh
go test -race -count=1 -parallel=3 ./internal/strand/boardstore ./internal/strand/migration/...
go test -race -count=1 ./internal/kanban/board ./internal/kanban/httpapi
go vet ./internal/strand/boardstore ./internal/strand/migration/...
make compat
```

The integration test uses bd 1.4 on PATH and skips in short mode or if bd
is absent. It removes its synthetic vault and rehearsal exports before opening
the adapter. It compares the original wire JSON, checks native edits and
attachment bytes, and races two edits on one revision. It checks that all
four fields come from one writer and verifies clearing the assignment.
It also covers a guarded archive and restore, stale requests, preserved
order and a reopened imported Done card. The existing compatibility
suite exercises the unchanged server and clients. It cannot
establish cross-client Beads parity until they use this adapter.
