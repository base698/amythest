# Running existing board clients on Beads

The server has one board backend. Existing installations keep using the Markdown
store until the operator sets `AMYTHEST_STRAND_BOARDS`. With that setting, the
board API, `amy`, `kanban.py`, MCP, note task moves, board-backed Strand views,
Canvas placement and Work bindings all use the same managed store. Client
URLs, authentication, reader restrictions and CSRF checks stay in effect.
Agent Jobs still use Work history keyed by card ID. Native Strand libraries
and their review policies are configured separately.

## Rehearse and switch

Use a private copy of the entire Kanban directory including attachment bytes.
Complete the [inventory and restore rehearsal](strand-migration.md) first.
Keep your vault, database backups, authentication data, native libraries and
board store in separate locations. The server and importer need embedded
`bd` 1.4 on PATH. Use local disk with working file locks and atomic rename.

```sh
make build-strand
make compat
REAL_BOARDS="$copy/kanban" make compat-beads
```

The compatibility suite uses loopback and discards its working copy. For an
actual switch, stop all board writers, back up the stopped deployment, and
take a fresh copy. Use absolute, physical paths. The source must be private
and free of lock files. Remove stale locks **only on the copy**. The parent
of the new store must already exist.

```sh
chmod 700 "$copy/kanban"
bin/strand-boards -source "$copy/kanban" -out "$private/managed-boards"
bin/strand-boards -export "$private/managed-boards" -out "$private/rollback-check"
```

Check warnings and the recovery copy against the inventory. Set
`AMYTHEST_STRAND_BOARDS` to the absolute path of `managed-boards` in the
**server's** environment and start it with private authentication. Clients
keep their server URL. Verify a login, archived cards, comments, downloads,
Canvas placement and a test edit. A missing or invalid store stops startup.
There is no automatic import or fallback to a second writer.

## Storage and recovery

The managed store is a dedicated board project. It keeps the same project,
board and card IDs across generations. Every edit takes a process-shared
writer lock, checks the native export and attachment hashes, and applies
the existing board rules in a temporary private directory. It imports into
a fresh copy of the empty project, verifies the resulting model and syncs
the payloads before switching `CURRENT` atomically. The immediately previous
generation remains available for recovery. Readers use a cached generation
until the pointer changes. A sync error after publication can mean the edit
already took effect. Read back before retrying.

Each write rebuilds the board set and copies its attachments. Allow space for
the current, previous, temporary and new copies. Measure write latency with
representative data before switching a busy installation. A generation holds
board data and card audit entries. It does not preserve native database
commit history. Keep other writers, including direct `bd` edits, out of the
managed directory. Never use a general-purpose project here.

Back up the entire managed directory with writers stopped, along with the
vault, Work, Canvas data and private configuration. For a rollback **after**
edits, stop writers again and run `-export` to another new directory. That
command includes archive cards and attachment bytes and checks the exported
model against the current generation. Verify the inventory and restore that
copy to the board root before unsetting the variable and starting the old
server. Preserve any unrelated files from the original root separately.
An earlier backup alone would discard edits made after the switch.

Retain read-only Markdown copies through the first full working day and until
a rollback has been verified and any file-based consumers have moved. Retire
them only after those checks. Exports are manual point-in-time copies. No
job refreshes them or deletes them automatically. Independent backups have
their own retention policy.

## Low-level adapter for a separate imported project

The following APIs operate on a standalone project created by the migration
tool. Do not point them at a managed generation.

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

## Verification

```sh
go test -race -count=1 -parallel=3 ./internal/strand/boardstore ./internal/strand/migration/...
go test -race -count=1 ./internal/kanban/board ./internal/kanban/httpapi
go vet ./internal/strand/boardstore ./internal/strand/migration/...
go test -count=1 ./internal/server -run 'TestStrand(BoardClients|CanvasMigratedBoards|Boards)'
make compat
make compat-beads
```

The integration test uses bd 1.4 on PATH and skips in short mode or if bd
is absent. It removes its synthetic vault and rehearsal exports before opening
the adapter. It compares the original wire JSON, checks native edits and
attachment bytes, and races two edits on one revision. It checks that all
four fields come from one writer and verifies clearing the assignment.
It also covers a guarded archive and restore, stale requests, preserved
order and a reopened imported Done card. The managed backend tests cover multiple writers,
stale edits, recovery exports, damaged payloads, transfers, archived Canvas
placement, MCP permissions and a completed Agent Job across a card move.
