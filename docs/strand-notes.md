# Strand links in Notes

## Link a daily entry or open loop

With private Strand views enabled, choose **Link bead** in a saved note
or in Focus. Pick a line, then **Choose existing bead** to search by
project, title or ID. Daily notes also allow appending a new link.
Open Loops lists unfinished entries first and skips closed sections.

**New backlog bead** creates an unassigned card on a board you select.
The note is updated only after that exact card resolves to one bead.
If a concurrent edit prevents saving, check the board before retrying.
Choose the existing bead to finish a partial save.

This writes a regular Markdown link using the site's base path, project
and bead ID. Following the link requires access to the destination.
It does not convert other lines, synchronize completion, or write a backlink.

## Optional cross-source index

Private installations can also opt in to backlinks between ordinary notes,
beads, Work documents and Messages. The default is disabled. This index
reads only pinned offline publications and specifically listed native notes.
It never contacts a collector, opens Work or Messages databases, or runs bd.

## Link forms

| Written in Markdown | Destination |
| --- | --- |
| `[[strand/verified/wg-1\|Launch]]` | Full bead ID in the verified Beads project |
| `[[Plan#Notes]]` in a bead description or acceptance criteria | Current Notes page, including native path, basename and frontmatter alias resolution |
| `[[work/run-1/lab:doc]]` | One Work document in its original run |
| `[[message/room%2Fa/m1]]` | One Messages record in its conversation |
| `[[kanban/old/board#^card-k_old]]` or `[[amythest:card:k_old]]` | Migrated bead identified by the original card ID |

Percent-encode individual identifier segments. A note rename keeps the old
name in frontmatter `aliases`. Rebuild the snapshot after renames, changes
in alias ownership or transfers. The view key, board name and title can all
change while the stored bead reference stays the same. Old board URLs,
archive search paths such as `/notes/kanban/old/done#k_old` and Markdown
links under the configured public URL use the same verified card mapping.
Foreign origins and unresolved IDs supply no edges.

The native renderer keeps ordinary note links and backlinks. The new
projection adds cross-source links, deduplicates neighbours and preserves
each inline wikilink position, including repeated labels. It excludes code
and embeds. Note headings resolve at page granularity. Opening a message
shows just that message and its authorized links. Provider URLs, files and
other output in the run stay out of that page.

## Private publication

`mountStrandNotes(sources)` in `mountStrandViews` registers one handler
under `/kanban/api/strand/notes`. The server needs private authentication,
a session manager, a private data directory outside the vault, and an
existing Strand view backed by a standalone JSONL file. A live board alias
cannot supply identity. The normal board remains subject to its own view
policy. Only publish board data already suitable for its readers.

The following synthetic example shows the structure of
`AMYTHEST_STRAND_NOTES`. The key must match the view alias. The owner
independently verifies the project ID and pins the lowercase SHA-256
of the exact publication bytes. Keep both files outside the vault under
administrator control. Use absolute paths. Replace all digest placeholders
with 64 lowercase hex digits for a valid publication.

```json
{
  "desk": {
    "project_id": "verified",
    "path": "/private/example/desk-notes.json",
    "sha256": "<publication digest>"
  }
}
```

Example publication for an export containing `wg-1`

```json
{
  "project_id": "verified",
  "snapshot_sha256": "<standalone JSONL digest>",
  "revision": "r7",
  "grants": {"user:alice": ["read", "edit"]},
  "notes": [
    {"path": "Plan.md", "sha256": "<full Markdown file digest>", "grants": {"user:alice": ["read"]}}
  ],
  "work": [
    {"document": {"run_id": "run-1", "key": "lab:doc", "kind": "chat", "title": "user", "body": "Synthetic turn"},
     "grants": {"user:alice": ["read", "edit"]}}
  ],
  "messages": [
    {"message": {"conversation": "room/a", "id": "m1", "sender": "Example", "body": "Synthetic message"},
     "grants": {"user:alice": ["read", "edit"]}}
  ],
  "cards": [
    {"id": "k_old", "target": {"project_id": "verified", "bead": "wg-1"}, "archived": false}
  ]
}
```

- For an edit-enabled view, `revision` must be the exact independently
  recorded Strand store revision of the export. An export-only publication
  needs a nonempty owner-assigned revision. Give each new export a new
  revision. Re-pin the publication and restart to change grants or data.
  Replacing any pinned file immediately invalidates subsequent reads and
  writes until the inputs agree again.
- Use the exact vault-relative path and hash of every published note,
  including frontmatter. Work uses the original document key and run ID,
  with kind `chat` or `observation`. Messages uses the internal message ID
  and conversation ID. Work and Messages entries can specify
  `"archived": true`. Publish only fields needed here. The publication
  contains sensitive bodies and must follow its owners' retention policy.
- Each source has one publishing project. Each card ID has one verified
  target. Duplicate ownership fails closed. Supply the old card ledger
  explicitly. Mutable issue metadata cannot make a card binding.
- Use explicit browser identities and `read` or `edit` capabilities only.
  A project grant covers the published graph. Notes and messages also
  require their own source grants. When the alias has an enrolled edit
  binding, the adapter intersects its project permissions with those
  grants. Enrolling the same project under another alias disables the
  join. Missing permissions grant nothing. Editing an association needs
  read and edit on both endpoints, in the same project. Archived messages,
  archived branches and closed beads cannot receive new associations.

## What is wired

- The native note page supplies its hash on `article.note` only when the
  private handler is mounted. `setupStrandNotes()` runs after initial and
  SPA navigation. It checks slug and hash, then enhances matching inline
  links and appends authorized links and backlinks. The renderer cache
  remains unchanged.
- The Details fragment of `StrandInspector` uses the workspace's existing
  edit control to identify the current snapshot and session. Drafts and
  mismatched selections suppress the panel. Edit snapshots must match the
  published alias, verified ID and revision. For export-only views, the
  browser hashes the complete displayed board projection. The server
  compares it with its reconstruction from the pinned bytes before
  returning the verified identity. A digest or alias alone grants nothing.
  The message picker uses private search and sends just the two source IDs.
- The browser guard is unchanged. The handler rejects bearer credentials,
  duplicate cookies, conflicting parameters and cross-origin requests.
  It verifies the session again after lock acquisition and immediately
  before serving or committing. A session-bound ETag covers the publication
  and attachment ledger. The picker and write use the displayed ETag.
  A stale write needs a fresh read. There is no automatic retry.
- Associations survive restarts in
  `<data_dir>/strand-notes/attachments.json`. The directory is private
  (0700), the file is 0600, and the ledger contains only reference pairs,
  format version and the original author. Writers lock the directory,
  reload, check the precondition, sync a temporary file, recheck the
  pinned inputs and session, atomically replace the file and sync the
  directory. Revoking either grant hides previous associations. Replaying
  a pair against a current snapshot preserves the first author.

## Wire contract

All paths below are queries on the same private handler. Results are
uncached. Missing or inaccessible records return 404. Invalid input returns
400. An unavailable publication or ledger fails closed. Changed inputs or
a stale precondition return 409. Both POST and picker searches require
the bead response's `ETag` in `If-Match`. Omitting it returns 428.

| Request | Result |
| --- | --- |
| GET `?slug=Plan&version=<note hash>` | Current inline matches, links and backlinks |
| GET `?project=desk&project_id=verified&bead=wg-1&revision=r7` | Bead links and ETag |
| GET `?project=desk&bead=wg-1&view_hash=<projection hash>` | Export-only lookup returning the verified project and revision |
| GET `?run_id=run-1&key=lab%3Adoc` or `?conversation=room%2Fa&message=m1` | One message and neighbours. Add `&open=1` for escaped HTML. |
| GET `?card=k_old` | Mapped bead and mount-relative URL |
| GET `?q=launch&include_archived=1` | Up to ten merged results with escaped snippets. Add `kind=message&for_project=verified` for the picker. |
| POST `?project=desk&project_id=verified&bead=wg-1&revision=r7` | Send `X-CSRF-Token`, `If-Match` and JSON `{"run_id":"run-1","key":"lab:doc"}` or `{"conversation":"room/a","message":"m1"}`. Success returns 204. |

## Limitations

The pins establish freshness against published files. Changes in upstream
databases require republication. The adapter rebuilds the join for each
request, with a 16 MiB limit per input and ledger, and serializes with
vault writes. Use bounded publications. It supports additive associations,
without removal or an automatic retention job. The ledger assumes a
trusted local filesystem with directory locks and atomic rename.

The normal search modal and global board bookmark handler remain outside
this integration. The private API merges native scoped Notes FTS with
lexical matches on published beads and messages. The inspector uses its
message subset. Existing note and board routes retain their own visibility
rules, including literal text an author typed into a readable document.
These grants govern only the private join. No raw message is copied into
the vault, history or native search index.

## Offline verification

`TestStrandNotesIntegration` uses the actual server, private middleware,
rendered template, native index, board projection, session store and
restart path with isolated generated inputs. It opens no listener.
The client tests use generated DOM elements and stubbed fetch responses.

```sh
export GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local
go test -mod=readonly -short -race -count=1 ./internal/strand/notelinks
go test -mod=readonly -short -race -count=1 -run '^TestStrandNotes' ./internal/server
go vet -mod=readonly ./internal/strand/notelinks ./internal/server
node --experimental-strip-types --test web/src/strandNotes.test.ts
node_modules/.bin/tsc --noEmit --strict --allowImportingTsExtensions --jsx react-jsx --target es2022 --module esnext --moduleResolution bundler --skipLibCheck web/src/strandNotes.ts web/src/strandNotesInspector.tsx web/kanban-ui/StrandInspector.tsx
```
