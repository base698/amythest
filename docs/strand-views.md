# Strand in Amythest

With boards enabled, Amythest opens **Now** at the application root.
**Notes** opens the vault at `/notes`. **Canvas** opens the drawing list.
On private servers, choose **Settings → Access** to manage credentials.
All paths are relative to the configured mount. For example, under
`/amythest`, the entry points are `/amythest/` and `/amythest/notes`.
Existing `/strand/` bookmarks continue to work.

Now shows decisions, pinned work, follow-ups and selected Focus cards.
It includes up to four items due within a week, three overdue items and three
reviews. The same item appears once. With no priorities or deadlines, the
page suggests work using the board rules in Focus. Open **Focus** for the
full daily view. Boards and graphs keep the Amythest navigation bar with
**Browse** highlighted. Use **Now** to return home or **Notes** to open
the vault. The project selector, Board and Graph controls stay below the bar.

## Browse by area

Open **Browse** at `/?tab=browse`. Choose **+ Add** beside an area,
then choose **Note** to find a vault page by title or folder, or **Web link**
to paste an HTTP or HTTPS address. You can give the link a shorter display
name. Use **New area** in the area menu to start a group. You can also
press Command-K or Ctrl-K to run global search and choose **Add to area**
on a note result. Removing one of these links preserves the note or website.
A completed card can still open from a project through its linked board graph.

Use **Pin in Now** to keep a project, note, card or link on the landing page.
Unpinning preserves the source and its area. A due date or a board's selected
focus can still bring a card into Now. **Refresh** reads the latest sources.
Areas do not require an open terminal. Existing board and graph URLs,
including `/kanban/` bookmarks, continue to open their original destinations.

The signed-in owner's list of areas and pins lives in the server data
directory under `strand-home/`. Back it up with the other private data.
`GET /kanban/api/strand/home` returns the current preferences. A session
and CSRF-protected PUT replaces them against the returned revision. A 409
means another edit won and the latest version should be read before retrying.
This endpoint only stores links and presentation choices. The normal
authorized readers load boards, tasks, notes and graph progress.

Without a saved map, active boards and standalone projects populate Browse.
Each saved area has a unique name, an optional board ID and a list of items.
Each item has a stable key, title and links. Links identify a note by slug,
a card by its full card ID, a web address by URL or a graph by project and
optional bead ID. Optional placement values are `decision`, `followup` and
`parked`. Pins are ordered item keys. Configured board cards keep their
original IDs across transfers. Unlisted cards remain available in Browse.

## Daily review in Focus

Use **Focus** to catch what you might have missed in Now. **Overall priority**
shows one selected or suggested card. Open it to read or edit the card.
**Open Loops** shows the active sections of `Tasks/Open Loops.md`, alongside
**Open vault tasks**. The daily note shortcuts cover the three most recent
notes. Choose **All dates** for older entries. Selecting a date opens the
note inline. Use **Open daily note** to visit it in Notes.

**Needs review** lists cards in Verify. **More by area** shows other selected
or suggested work. Expand **Workspace activity** for recent Herdr tabs,
inputs and commits when collection is enabled. Press **⌘K** or **Ctrl+K**
to search cards, tasks and notes. Press Escape to return to the daily review.

## Boards and graphs

Use **Board** and **Graph** to switch views within a project. Existing
board and card links open the same workspace. The star by the project picker
updates the board's saved favorite. The picker lists starred boards first.
When boards and standalone graphs share the picker, choosing a board
opens its cards and choosing a standalone graph opens its graph.
**Graph** on a board shows the board's own cards. Use the named **Open**
button or **Graph source** to visit a linked Strand. A standalone graph
linked to one configured board has a **cards** button for that board.
Board retains editing, labels, comments and archive controls. Done cards
are read-only until restored from Archive.

Graph shows prerequisites, handoffs and session lineage independently from
containment. Each nested Strand opens on its own level. File groups come
from the signed-in reader's published outputs. They do not count as tasks.
Choose **Outputs** for the file list. Select a task to inspect its links.

**Open subgraph** shows a bead and its descendants. The breadcrumbs lead
back through its ancestors to all roots. A filter can hide the selected bead
without closing its inspector. **Reveal selected bead** removes the filter.
Copy the address bar to link to a view, for example
`/amythest/strand/?project=desktop&view=graph&scope=wg-root&bead=wg-one`.
The mount prefix follows Notes. The project key and full issue ID are stable
across title and parent changes. Scope is optional. A missing or moved item
can be located from All roots. Browser history tracks view, scope, and selection.
Draft text and search terms stay out of the URL.

On a uniquely linked board card, **Graph** opens its bead. **Return to card**
resumes the same editor, including unsaved text, comments and Canvas input.
The card keeps its normal permissions. Strand's own Canvas tab shows explicit
local drawing links in the issue text. An issue ID alone cannot claim a card's
drawing placement.

## Read access

Whole-project views are off by default. They require private authentication,
configured Kanban credentials and a separate server environment variable,
`AMYTHEST_STRAND_VIEWS`. Its value is a JSON object mapping stable project
keys to absolute snapshot paths. For example, with generated fixtures only,

```json
{
  "desktop": "/tmp/strand-fixtures/desktop.jsonl",
  "gas-town": "/tmp/strand-fixtures/town-backup"
}
```

Use a standalone JSONL export with inline dependencies or a complete split
backup directory supported by [Strand](strand.md). Only configure trusted
exports that **every signed-in board user** may read. Keep them outside
public paths. Do not reuse a project key for a different project. Keys here
are administrator-defined names for routing. An export does not establish
verified remote identity or grant write access.

`AMYTHEST_STRAND_SNAPSHOT` continues to authorize **child counts only**.
It never enables the view route, card lookup or project discovery. The two
settings are independent. Both use the same existing rules for recognizing
an Amythest card reference. Ambiguous matches or unavailable projects suppress
the shortcut.

The export endpoint is `GET /kanban/api/strand`, behind the private guard and
the board session check. With no query it returns the configured keys. With
`?project=KEY` it reads a single allowlisted snapshot. With `?card=ID` it
resolves a unique project and bead. Paths, unparsed metadata, external card
references and session records stay on the server. Responses are private and
uncached. Neither snapshot setting enables writes.

## Refresh and previews

Replace a standalone export atomically. Refresh reads it again, as does the
visible view every 15 seconds. A complete read replaces the previous graph.
Export reads do not run bd. Incomplete reads report
an error. Loss of authorization or a missing project clears the displayed graph.

**Edit draft** previews changes in tab memory. Promote a task to an epic
under its original ID, move a subtree to an epic or project root, and add or
remove typed links. The inspector rejects self-links, duplicate targets and
new blocking or containment cycles. Preview counts follow containment.
Status and blockers still describe the last read. Previewing an edit does
not write it. Reloading or signing out clears drafts.

On an export, unrelated field changes can refresh under a draft. If the edited field
changes on disk, a drafted bead vanishes or a structural edit conflicts with
an updated graph, the preview retains its base and reports the conflict.
Discard the affected drafts to see the current version.

## Saving one bead

**Save bead** is available only on an editable project. It sends the selected
bead's changed title, description and new local `blocks` or `discovered-from`
links. Clearing the description is supported. Existing links, metadata and
other issue fields stay with the store. A link can cross Strand boundaries
within the same project.

Moving, detaching, promoting and removing or replacing links require separate
human confirmation. They stay in preview. A draft containing any unsupported
change cannot be partially submitted. Closed or archived beads, external
targets, status changes, controller changes and approval decisions are
outside this control.

The editable view pins the whole project revision. Even a change on another
bead can invalidate a draft. A conflict keeps the draft and its original
revision. Compare with a fresh read before reapplying changes. There is no
automatic retry. If a save could not be verified, check the stored bead
before trying again. Field updates, link batches and gate projection can
complete separately. Only the trusted service can run [store recovery](strand-store.md).

### Private configuration

Editing is off by default. Each key in the server's `AMYTHEST_STRAND_EDITS`
JSON object must already be listed in `AMYTHEST_STRAND_VIEWS`. The shared
key only selects the project. The server reads the repository location,
verified project ID, gate key and explicit grants independently at startup.
This example uses placeholders for the private values.

```json
{
  "desktop": {
    "repo": "/tmp/strand-fixtures/desktop-repo",
    "project_id": "<verified local project ID>",
    "gate_key_hex": "<64 hex digits from the existing gate authority>",
    "grants": {
      "user:reader": ["read"],
      "user:writer": ["read", "edit"]
    }
  }
}
```

Use a trusted local bd 1.4 embedded project already [enrolled in gates](strand-gates.md).
Keep its persistent 32-byte signing key private and outside the checkout.
Use the authority's complete current grants, including reviewer identities
needed to validate existing decisions. Restart after changing configuration.
Keep independent writers out of the project as plain bd can bypass the
store lock. The adapter never enrolls a project, accepts a path or authority
from the browser, or supplies a human confirmation. It does not publish
exports. The export endpoint retains its separate board-wide read permission.

### Adapter and Save control

The private view setup mounts edits alongside session history.
Both GET and PATCH on `/kanban/api/strand/edits?project=KEY` require the
private board session and a project read grant. PATCH also requires edit
and the session's `X-CSRF-Token`. The request-scoped store verifies gates
and the read must match the authorized revision. PATCH requires
`project_id`, `revision`, `bead` and at least one change from `title`,
`description` or `add` (an array of `type` and `depends_on_id` pairs).
Success returns a fresh project read. Stale revisions return 409.

`fetchStrandProject(project, controller.signal)` returns a Response. Only
a 404 for an absent adapter or project binding falls back to the export.
Authorization, configuration, store and network errors do not. The exported
`StrandEditSnapshot` extends `StrandSnapshot` with optional `project_id`,
`revision` and `canEdit`. Pass the CSRF token from App's existing session.

```tsx
<StrandEdits csrf={csrf} base={preview?.base}
  current={pending || error ? undefined : incoming}
  bead={bead} draft={drafts.get(bead)} onSaved={onSaved} />
```

`onSaved(next: StrandEditSnapshot, saved: StrandSaved)` runs only after
the response verifies the submitted changes. `saved` contains the original
`{ base, bead, draft }` references. The workspace reconciles the readback
and clears only the submitted draft if it is still unchanged.

## Checks

Run from the repository root with the existing tools and dependencies.

```sh
go test -mod=readonly -run '^(TestStrand|TestCardProgress)' ./internal/server ./internal/kanban/httpapi
node --experimental-strip-types --test web/kanban-ui/*.test.ts
node_modules/.bin/esbuild web/kanban-ui/main.tsx --bundle --minify --format=esm --outdir=web/dist/kanban-ui --jsx=automatic
node web/kanban-ui/strand.browser.mjs /path/to/local/playwright-core
node web/kanban-ui/StrandHistory.browser.mjs /path/to/local/playwright-core
node web/kanban-ui/strand-save.browser.mjs /path/to/local/playwright-core
```

The Go integration checks use isolated temporary bd 1.4 projects with
`wg`, `gt` and `hq` prefixes. Short mode skips them. The browser checks use an
existing Chromium installation for Playwright, a fresh profile and intercepted
fixture requests. The read-only check rejects writes. The save check simulates
a delayed refresh, edits made during a save and a revision conflict.

The focused write checks are `go test -mod=readonly -run '^TestStrandEdit' ./internal/server`
and `node --experimental-strip-types --test web/kanban-ui/strandEdits.test.ts`.
They use generated projects, in-process handlers and simulated browser requests.
Human confirmation, live publication and resolving references across projects
remain separate work.

## Preview an existing board

On a private installation, add an explicit board ID to
`AMYTHEST_STRAND_VIEWS`. A board alias can coexist with a snapshot alias.

```json
{"Catalog":"board:catalog","Checks":"/srv/private/checks.jsonl"}
```

The board reads active cards and the complete Done archive in one locked read.
Card order, blocked flags, comments, dates and authors come from the source
files. The **Done** column includes archived cards. The inspector shows their
archive date and discussion. **Open original card** opens an active card in
Board for edits. Use **Archive** on the original board for search and restore.
The preview does not enroll the board in a Beads project or change its storage.

For optional links in both directions, set `AMYTHEST_STRAND_LINKS` to the
absolute path of a private JSON array outside the vault. Each row uses two
configured view aliases, a stable card ID and the exact bead ID in the export.

```json
[{"board":"Catalog","card":"k_example","project":"Checks","bead":"check-1","note":"Validation of the first draft."}]
```

Restart the service after changing the mapping. **Related work** resolves
current titles and states from the board and the selected export. Duplicate
links collapse and absent targets disappear. A completed check leaves the
card's status unchanged. Keep snapshots and link files private and outside Git.
