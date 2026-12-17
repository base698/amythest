# Strand migration: inventory and rollback

**Status.** Generated boards survive the whole trip: into a real bd 1.4 project,
back out to identical board files, and through a restore. Use a backup of your own vault to check the same round trip before changing storage. See [what still needs proof](#what-still-needs-proof).

## Decisions

1. **Old IDs stay.** A board's ID is its directory name, so the board shown as
   Library is still `catalog` in files, links, audit entries and canvases.
   A card keeps its ID when it moves between boards. Work stores only that ID.
2. **Importers look up before they create.** Each record stores a reference
   such as `amythest:card:<id>` in the Beads `external_ref`. If the reference
   exists with the same content, skip it. If the content differs, stop. The old
   ID is also part of the bead ID, because bd doesn't keep references unique.
3. **Archived data migrates too.** That covers the `done.md` of every board, and
   archived boards such as `sandbox` with any cards still open on them.
4. **Strand becomes the only writer.** After the cutover, board files are
   one-way exports. Until then they remain the source of truth.

For existing clients, see [the managed board backend](strand-boardstore.md).
It provides explicit Markdown recovery exports. It never writes into the live
vault as a side effect of an edit.

### Vault git sync for installations publishing exports

Exports keep today's paths and format: `kanban/<board>/board.md` and `done.md`.
Links keep their targets, the notes index still treats them as boards, and the
previous server can read them after a rollback.

- Only the server's clone writes or commits `kanban/`. Other clones pull it.
  A hand edit to an export is never imported.
- Write a file only when its bytes change. The rehearsal checks that two
  exports are identical, so an idle board produces no commits.
- Put `kanban/** -merge` in the vault's `.gitattributes` before the cutover.
  Git then reports a conflict without writing markers into a board. Resolve it
  with the server's copy or a new export, never by hand.
- Managed stores copy referenced attachments into each generation. Keep the Beads project, `work.db`, backups
  and rehearsal output out of the vault repository.

## How boards are stored in Beads

| Board data | In Beads |
| --- | --- |
| Board `catalog` | Epic `<prefix>-board-catalog` with the reference `amythest:board:catalog`. "Library" is only its title. |
| Card | Task `<prefix>-<card ID>` under that epic, with the reference `amythest:card:<card ID>` |
| Title, description, assignee, priority, labels, comment authors and text | bd's own fields |
| Column | Status, as in [readiness](strand-readiness.md): `triage`, `backlog`, `verify`, `open` for Ready, `in_progress`, `closed` for Done |
| Blocked card | Status `blocked`, with its column in the metadata |
| Archived board | `metadata.workgraph.archived` on the epic. Its Ready cards are `deferred`. |
| Position, file, exact times, label and comment order, old comment IDs, audit, attachment records, due date, milestone, agent, board settings | `metadata.amythest` |

Text that bd holds is blank in the metadata, so an edit has one place to go. The
exporter prefers bd's value wherever it has changed since the import.

bd 1.4 behaves in ways an importer has to work around. Each of these was seen in
a real project:

- **References aren't unique.** bd accepts a second bead with the same
  `external_ref`. The importer holds `.beads/strand.lock` while it looks up and
  creates, and refuses to continue if it finds a duplicate.
- **`bd import` overwrites.** It replaces any bead that looks older, and its
  `created` count can include beads it skipped. The importer only sends beads
  that don't exist, then reads everything back.
- **Large imports aren't atomic.** bd commits 250 beads at a time. After a
  failure, fix the cause and import again to create the rest.
- **Times are whole seconds**, and a missing time becomes the current one.
- **Comment IDs must be unique across the project** and at most 36 characters.
  Boards only keep them unique within a card, so the importer derives new ones.
- **`bd ready` ignores the parent's state.** It would offer a ready card on an
  archived board, which is why those are deferred. If the board is unarchived,
  someone must reopen them.
- **Titles stop at 500 characters.** The import fails and names the bead.

Strand's store can't create comments, labels or past times. The importer uses
`bd import` and `bd export` for those, with a temporary home and none of the
caller's environment. The store verifies the project and reads the result.

## What the rehearsal verifies

With `-beads`, the final check opens the restored Beads project through
the [board adapter](strand-boardstore.md). It compares board summaries,
active and archived cards, ordering, comments, audit records and exact
card lookups against the restored files. It also opens active attachments
through the adapter, which checks their hashes. The inventory covers
archived payloads.

A passing report verifies reads on copies. Keep the current board writer
until all required client writes, permissions, concurrent edits and rollback
have been tested through the replacement. Retain the independent backup.

## Run it

Use copies. The output directory must be new and outside the sources.

```sh
sqlite3 "$data_dir/work.db" ".backup '$copy/work.db'"
go run ./internal/strand/migration/rehearse -vault "$copy/vault" \
  -work-db "$copy/work.db" -canvases "$copy/canvases" > inventory.json
go run ./internal/strand/migration/rehearse -vault "$copy/vault" \
  -work-db "$copy/work.db" -canvases "$copy/canvases" -out "$copy/rehearsal" -beads
```

Add `-kanban DIR` if the server sets `KANBAN_ROOT`. The first command only
prints the inventory. The second also writes `inventory.json`, `target.json`,
`report.json`, a backup, the exports and a restored copy. Either exits 1 if it
finds a blocker, and the rehearsal does too if a check fails.

`-beads` adds a disposable bd project, its backup and a project restored from
that. It needs bd 1.4 on `PATH`. Put `$copy` in your home directory or `$TMPDIR`,
because bd refuses `/private/tmp` as an "unsafe location".

`inventory.json` has no card text, but it does contain board names, note paths
and attachment filenames, and an error can quote a line. The rehearsal
directory contains full copies of the boards. Keep both private.

## What the inventory records

| Data | Recorded |
| --- | --- |
| Board | ID, label, workspace, archived flag, sort order, counts per column and file, content hash |
| Card | ID, reference, file, column, position, comment and audit counts, content hash |
| Attachment | Card, ID, reference, path, size, SHA-256 |
| Links in `.md` notes | Source line, target, and whether the card is there, moved or missing |
| Canvases | Workspace, board and card, with the same check |
| Work | Card ID, current board and row hash for bindings, runs and artifact links |
| Files | Path, size and SHA-256 of everything needed for a restore |

- **Read-only.** It parses plain files. Opening a board through the server code
  creates locks, replays journals and converts old formats. Everything is read
  twice, and the run fails if anything changed.
- **Hashes.** Card and board hashes cover comments, audit, timestamps and order.
  They stay the same when the server converts or rewrites a file. File hashes
  cover exact bytes. There are no timestamps, so repeated runs print the same
  JSON.
- **Order.** File order is the order people see. Each card has a position within
  its column, which the importer must store.

**Blockers** stop the rehearsal: a repeated or unsaved card ID, a board file
that names another board, a file the server can't read, text that rendering
would change, a card with no creation date, conflict markers, an interrupted
write, a symlink, or an attachment that is missing or the wrong size.

**Warnings** need a decision, because no import would carry them: unreferenced
files, text outside any card, history whose card heading was deleted, and links
or Work rows pointing at cards that no longer exist.

## Cutover and rollback

1. Stop the server and anything else that writes to the vault. Collectors can
   keep running, because they queue events until the server returns.
2. Commit and sync every clone. Tag the result `pre-strand`.
3. Back up `work.db` and the canvases, then run the rehearsal with `-beads`.
   Continue only with no blockers and every check passing. Save the inventory hash.
4. Back up the Beads project with `bd backup init DIR` and `bd backup sync`. Add
   the custom statuses from [readiness](strand-readiness.md) to any it already
   has. Import, then import again. The second run must create nothing.
5. Export into the vault and take another inventory. Board hashes must match.
   The commit should contain only the files in `export_changes`: boards still in
   an old format, and any `done.md` whose copy of the board settings was stale.
6. Start the new server.

To roll back, stop Strand's writer first, then choose:

- **No edits since the cutover.** Run
  `git restore --source=pre-strand --staged --worktree -- kanban` and commit.
  This also removes tracked files added since. Start the previous server.
- **Edits worth keeping.** Start the previous server on the latest export. Compare
  inventories first. Anything the board format can't hold, such as
  dependencies, is lost. The exporter here stops if a board has beads that were
  created in Strand, because they have no card ID.

To undo the import itself, run `bd backup restore DIR --force`. It also works in
a newly initialized project, which then takes over the original project ID, so
saved bead references stay valid.

Restore `work.db` only if a newer binary raised its schema version. Those
upgrades are one-way, and restoring the backup drops any Work recorded since.

## What is proven

Tests generate an active board shown as Library, an archived `sandbox` board and
an unopened version 3 board, using the real board and Work stores. They check:

- exact counts, hand-set order, both boards' archives, old link forms, canvases
  and Work rows, with no change to any source file, mode or timestamp
- each blocker and warning listed above
- a partial import that resumes without duplicates, and a conflicting one that
  changes nothing
- board → target → board with identical hashes, and byte-identical files for
  boards the current server wrote
- edits made after the cutover, then a restore that matches the original
  inventory and opens in the real board and Work stores

With real bd 1.4 projects, read both through this package and directly with bd:

- archived `sandbox`, its open and finished cards, and `catalog` behind the
  label Library
- comment authors, times and order, card order and audit, including two cards
  that share a comment ID and times with fractions of a second
- the same board hashes after the trip, and files identical to an export made
  without bd
- a second import, two importers at once, a duplicate reference, a bead ID that
  is already taken, and unrelated work in the same project
- an import that fails after 500 of 601 beads, then resumes
- a claim, a rename, a close and a new comment made in Strand or bd. The export
  contains exactly those edits, and importing again refuses to overwrite them.
- a bd backup taken before those edits, restored as a new project with the same ID
- only ready, unblocked cards on active boards being offered or claimable
- inherited `BEADS_*` variables and `HOME` being ignored

Run them with `go test -v -run Beads ./internal/strand/migration`. The output
lists the counts and hash of each board before and after. They take about a
minute, and are skipped with `-short` or if bd isn't installed.

The `.backup`, `-merge` and `git restore` steps were tried in scratch
directories.

## What still needs proof

- **The deployment inventory.** Record counts and hashes for the target installation and review every blocker and warning before cutover.
- **The deployment switch.** Use `strand-boards` on a current backup. Check
  permissions, write latency, attachment space and rollback on that host.
  The managed store preserves the original column order, comments, dates
  and audit entries and verifies them after each import.
- **Audit protection.** The old audit is ordinary metadata, so anyone who can
  edit a bead with bd can change it.
- **Scheduled exports.** The managed store offers `strand-boards -export` for a
  verified recovery copy. Installations publishing exports must schedule and
  check their own refreshes.
- **Direct bd writers.** `.beads/strand.lock` only stops Strand. Keep other bd
  clients out during the import.
- **Attachments in git.** Check with `git ls-files 'kanban/*/attachments/*'`.
  If they aren't tracked, the tag isn't a full backup.
- **Old links in the browser.** `ok` means the card exists on that board, not
  that the link opens it. From reading the UI code, card links only open cards
  still active on the named board, and archive search results
  (`kanban/<board>/done#<id>`) don't open the card. Strand should look up the
  card ID first and treat the board name as a hint.
- **Collectors.** Their local queues hold card IDs. Test one that was offline
  during the cutover, and one whose events were acknowledged before an older
  `work.db` was restored. The server may reject its next batch as a gap.
- **A restore on the server host**, including services, ownership and how long
  the freeze lasts. File modes are copied but not recorded.
- **Data outside this inventory:** canvas drawings, Work media, `auth.db`,
  messages, workspace-to-board settings in `cli.yaml`, and links in hidden
  folders or files other than `.md`.
