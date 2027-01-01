# Strand areas

In a private workspace with areas enabled, open **Browse** or run
`amy areas`. The terminal Herdr pane opens the same hierarchy. Enter a
project to see its strands and direct tasks. **No strand** shows just the
direct tasks. Assign a task to a strand, remove it from the strand, or move
it to another project from the inspector. In the graph, **Expand all**
shows every descendant. Search and scheduling filters also look below the
current level. Paste a full bead ID into Browse and press Enter to open
the bead in its parent, even from another area. A signed-in global search
also accepts a full ID or an old card alias.

Area, project and strand cards show how many tasks remain across the full
branch, including tasks directly under a project. Blocked tasks and tasks
in Review still count. Done tasks and discarded branches do not. Filtering
the board leaves these totals unchanged.

On the Browse board, **Done** starts collapsed and shows the number of
completed cards. Click its heading to show or hide them. Use **Previous**
and **Next** to page through ten cards at a time. Page Up and Page Down
also work while the heading or page controls have focus. You can still
drop cards onto the collapsed column. Search reveals completed matches,
and a direct link to a completed card opens its page.

To reschedule a task, open it in **Browse**, select **Edit**, choose a
**Due date** and save. **Clear** removes the date when you save. The same
date appears in Now and Focus. In Focus, use **Edit card**. Changing the
date preserves status, priority and dependencies.

On the web board, drag a card up or down to the insertion line, or choose
**Position** in its details. The order is shared across devices. It applies
to siblings in the same column and leaves priority, schedule and claims
unchanged. When filtering, positions count visible siblings. Drop at a
strand's top or bottom edge to reorder a task alongside it. Drop in the
center to assign the task to that strand.

To change columns, drag a card into another column or use **Column** in
its details. Dropping on another task targets that column. A dashed card is
still saving. A rejected move returns it to its previous column with a reason.

**Working** claims eligible work for the signed-in user. **Blocked** adds
a manual hold. Return a manually blocked or closed bead to **Open** before
starting it again. A dependency or decision must be resolved separately.
**Review** submits the work. A user moving a card into **Done** invokes
manual close with its usual checks. Parent columns can reflect their
children's progress. Change the relevant child in that case.

The server prepares one empty native Beads database in the background.
New areas use distinct databases. A request immediately after startup or
another area creation may wait for preparation. No area appears until its
first write has been verified and published.

**Open** includes Triage, Backlog and Ready. A claim also requires native
readiness, eligible ancestors and satisfied prerequisites. A parent can
have working and blocked children at the same time. Its own holds win.
**Send to Review** keeps dependents waiting. A separate **Close as Done**
finishes the work. The same person or agent can do both. A review or
approval gate still applies. Discarded work disappears from counts and
can be restored using the filter. Discarding a prerequisite leaves its
dependents blocked.

If work has already happened and all unfinished prerequisites are in
Review with no other blockers, a task can also be sent to Review. It
remains ineligible for claims and closure. The inspector names the
prerequisites that must close first. Returning one to Open puts the
dependent back in Blocked while retaining its Review submission. When
the last prerequisite closes, the task still needs an explicit close.

## Focus, Browse and Find

Run `amy` or `amy focus`. Focus shows every pending question and up to
six items in each other group. Tab cycles through full groups. Note
tasks have their own label. Space completes a selected note task.
Use **2** for the vault task list and **4** for Notes.

**3** opens Browse, as do `amy areas`, `amy browse` and `amy boards`.
Browse remembers the last scope ID in the local user cache. Press **f**
in a project to see tasks without a strand, **x** to expand, **i** for
details, **w** for the web page or **m** to move a bead. **+** offers
a note task or a bead in the current scope. **/** searches from the
workspace, and **Ctrl+F** opens Find from other primary views. An old ID
matches the current bead. Esc returns to the previous list.
**5** and **7** open configured Jira and Azure views. **?** lists keys.
In the inspector, use the arrow keys or Page Up and Page Down to scroll.
Press **l** to see the original Markdown and full URLs, then **l** again
to return to the formatted view. Wide terminals show comments alongside
the description.

Use `amy legacy` to open the earlier client on a board-only installation.

## Decisions

An agent or a person can ask a question on a ready, working or review
task. Use the same session ID as the current claim when one exists.
The question, options and optional report are fixed for that request.
Opening a request holds further changes to the task except for comments
and request actions. Acknowledge records that you saw it. Only an
explicit answer delivers a decision. The task stays in its previous
work state. Existing human verification gates still apply.

In Herdr or on the web, open a bead marked **Needs a decision**.
Review the question and any attached report. For a single option, click
**Approve**. For multiple options, select one and click **Approve choice**.
You can also type feedback and click **Request changes**. Leave the card
open to see **Awaiting delivery** change to **Received** when the agent
collects the response. The web card pauses checks in a hidden tab.

In the terminal inspector, press **y** to acknowledge, **p** then a
number and Enter to approve, or **g** to request changes. Open an
attached report with **u**. Reload to see the receipt.

An agent can submit a question and wait for that exact response in one call.

```sh
amy strand ask -wait -bead "$id" -revision "$rev" -session "$session" \
  -text 'Which signal should the lab collect first?' \
  -option 'Service errors' -option 'Resource usage'
```

Save the first JSON line with the bead ID (`changed`), revision and
`request` ID. The second line includes `bead`, `revision` and `response`.
Continue only when `response.state` is `approved`, and use the selected
option (`choice` starts at 1). A `changes` reply carries feedback in
`note`. Withdrawal ends the wait without approval.

The server wakes listeners for that request after committing the answer.
A running waiter reconnects after a temporary outage. If it exited, use
the original identity, session and request ID to collect the saved reply.
You can also start with `ask -compact` and run the same wait separately.

```sh
amy strand wait -bead "$id" -session "$session" -request "$request"
```

Only one listener can record the revision-checked receipt. A running
listener can recognize its own receipt after a lost network response.
The receipt records collection by the client. It cannot prove a
downstream action succeeded. If delivery is uncertain, read
`amy strand list -bead "$id"` and check `bead.requests` before retrying.

An MCP agent can use `strand_write` with `ask` followed by `strand_wait`
with the same `bead`, `session` and `request`. Repeat the wait only if
`response.state` is still `pending` after the 20-second interval.
The tool collects a decided reply once. Explicit `receive` and
`withdraw` are still available through `strand_write`. Agent tokens
cannot acknowledge or approve. An answer never authorizes a new process,
changes the runner policy or closes work. To replace a pending question,
the sender uses `withdraw` with the session, request ID and latest revision,
then submits a new request.

## HTML reports

`amy report -json ./report.html` uploads one self-contained UTF-8 file
(up to 12 MiB) to the signed-in private server. The response provides
the original local `preview` path, the full-page `url` and an immutable
`id` for `amy strand ask -report "$report_id"`. Use `-open` to launch the
system browser. A Codex message can include both a preview and a web link.
Codex controls which pane displays a link.

The server stores these files under `private-reports` in its data directory.
A changed file has a new address. The report uses an isolated browser
origin with inline controls, CSS and data assets. External fetches,
signed-in site access, forms and embedding in other pages are disabled.
Only upload material intended for that private server.

## CLI

Use the endpoint and account in the private Amythest configuration.
`amy strand` with a named action and `st server` use the same API.
Flag-only `amy strand -project NAME` still opens a Herdr projection.
Unprefixed `st` commands still select a local checkout.

For an offline area catalog, configure `strand.viewer: local` and set
`strand.local_areas` to an absolute, owner-only directory in `cli.yaml`.
The terminal and App panes then use that catalog. Named CLI actions require
an explicit `-local` flag for offline use. A failed server request never
switches to the local store. Existing Herdr session graphs remain available
in Local Beads.

```sh
amy strand list | jq '.nodes[] | select(.level == "area") | {title,id,area}'
st server list -bead "$project" | jq '{revision, bead}'
```

Use the exact revision from the data you reviewed. A save that changes no
editable field keeps the existing revision. The optional `-compact` flag prints just the changed
ID and revision. The following commands are independent examples.

```sh
amy strand new -revision "$rev" -level area -title Robotics
amy strand new -revision "$rev" -level project -parent "$root" -title Lab-Rover
st server new -revision "$rev" -level strand -parent "$project" -title Gait
st server new -revision "$rev" -level task -parent "$project" -title Calibrate -status backlog
st server edit -revision "$rev" -bead "$id" -description "$detail" -priority 1
amy strand edit -revision "$rev" -bead "$id" -due 2027-01-03
amy strand edit -revision "$rev" -bead "$id" -due=
st server move -revision "$rev" -bead "$id" -parent "$strand"
st server move -revision "$rev" -bead "$id" -parent "$project"
st server link -revision "$rev" -bead "$id" -kind blocks -target "$prerequisite"
st server link -revision "$rev" -bead "$id" -kind note -target "$slug"
st server comment -revision "$rev" -bead "$id" -text "$update"
st server status -revision "$rev" -bead "$id" -status ready
st server claim -revision "$rev" -bead "$id" -session "$session"
st server release -revision "$rev" -bead "$id"
st server restart -revision "$rev" -bead "$id" -session "$session"
st server status -revision "$rev" -bead "$id" -status done
st server status -revision "$rev" -bead "$id" -status close
```

### Independent changes

Pass both the reviewed catalog revision and the relevant `-expected` hash
to allow a save after unrelated changes. Use the token from the same read
as your draft. Omit `-expected` to require an exact catalog match.

| Operation | Token from the reviewed bead |
| --- | --- |
| Edit title, description, due date or priority | `versions.content` |
| Add a comment | `versions.discussion` |
| Create a child | The parent's `versions.relationships` |

```sh
reviewed=$(amy strand list -bead "$id")
revision=$(printf '%s' "$reviewed" | jq -er .revision)
content=$(printf '%s' "$reviewed" | jq -er .bead.versions.content)
amy strand edit -bead "$id" -revision "$revision" -expected "$content" -description "$detail"
```

The server rechecks the current parent and all applicable holds. Claims,
decisions, moves, imports and deletion still require the catalog revision.
The browser offers a draft comparison after a content conflict. Keeping
your edits retains only the fields you changed. Review them and save again.

The catalog's `tree` and each bead's `versions.tree` summarize containment.
Only the ID and type of a dependency participate in the local relationship
hash. Closing a prerequisite can change another task's readiness without
changing that task's content version. The published manifest revision also
covers storage generations and is still the token used with `-revision`.

**Recent changes** in the inspector filters the last 50 workspace writes by
bead. The private history records the actor, time, affected IDs and field
groups starting with this release. It omits draft bodies and comment text.
Back up the whole catalog directory, including the history files referenced
by `CURRENT`. These records describe changes and do not provide undo.

On a conflict, refresh and compare the intervening changes. After a timeout
check the current state before repeating a write. Moving within one area
keeps the ID. A cross-area move assigns new native IDs, preserves prior IDs
as aliases and leaves forwarding markers in the source. References to old
cards also resolve by card ID and by the old `am-` ID.

To set a prerequisite, open the bead that needs to wait. Under **Links**,
choose **Requires** and search for the bead that must finish first. The
search starts in **This project** for tasks and strands, including tasks
under other strands. Search by title, path or ID. Choose **This area** or
**All areas** to widen the search and keep your query. Select the result
and press **Link**. Use **Related** for a connection that leaves readiness
unchanged.

A link authored in a note remains in Markdown. Incoming note links are
computed from rendered notes. Links authored on a bead use a note slug.
The note page lists the beads that link to it.

## When New is unavailable

Browse checks every parent before allowing new work. To shelve an open area,
choose **Inspect → Set status → Archive area**. Release active claims and
resolve or collect outstanding decisions first. The area and its descendants
leave the main board, graph and hierarchy search. Direct links still work.

From **Areas → Archived areas**, select a name to browse its work or use
**Inspect → Revive area** to resume. The same controls work for areas imported
from archived boards. Only the area's status changes. Individually deferred
tasks stay deferred. The corresponding CLI status values are `archive` and
`ready`. Archived areas use the existing `deferred` storage state.

If a parent is closed, reopen it. If it is discarded, restore it. A project
that appears in Done because all its tasks are finished can still accept a
new task while its own status is open.

## Manual close, reopen and delete

In the web or Herdr inspector, **Close bead** completes eligible work in one
step. It preserves the bead ID, comments, decision history and links.
**Reopen bead** restores Backlog or Triage for a manually closed task that
was parked there. Other work returns to Ready, subject to its holds. Prior
sessions stay released. An open parent can still display Done when all its
children are finished. Reopen a closed parent before working on its children.

These manual actions are available to the signed-in user or the local
catalog owner. An open decision, a blocker or unfinished children prevent
manual closure. Closing work never answers a question. Agents still use
Review followed by Close as Done and must satisfy approval gates.

**Delete bead…** starts a read-only preview. It lists affected titles,
IDs, child moves and link removals. The default removes one bead. A
strand's tasks move up to its project. To keep the children of a project,
choose a different open project in that area. Area roots own the database
and cannot be deleted here. **Cascade delete** also removes all descendants,
including hidden work. An outside prerequisite, dependent or related bead
survives. Removing a prerequisite link can make a dependent eligible.

Cancel leaves data unchanged. Resolve outstanding decisions, collect replies
and release active claims before deleting affected work. Review a fresh
preview after a conflict. Confirmation removes the selected records from the
active catalog. There is no undo. Old links stop resolving. Note text,
backups and repository history stay in place. Use Discard for recoverable
removal.

**Awaiting delivery** means the answer was saved. The task can reach Done
while its requesting session has yet to collect the answer. If you asked
the question yourself, expand **How to collect in Terminal** and run the
displayed command once. If an agent is waiting, let it collect the answer.
**Deletion blocked** lists all outstanding holds, including an active
claim on a different task whose links would change. Reload and preview
again after clearing the holds.

The named CLI actions are `close`, `reopen`, `preview-delete` and `delete`.
Each requires the exact reviewed revision and bead ID. For example, read
a preview with `amy strand preview-delete -compact -bead "$id" -revision "$rev"`.
Use `-parent "$destination"` for a project's surviving children or
`-cascade` to include descendants. Only after reviewing the preview, use
the same arguments with `delete` and `-confirm` followed by the returned
confirmation value. A different selection or revision invalidates it.

## Finding work in Herdr

Open Strand with ⇧⌘G. **List** groups work by status with active work
first. Within a group, higher priority comes first. Large, sparsely linked
levels default to List. **Graph** keeps the dependency view available.
Use **⌘F** to find a title or ID, including completed work below this
level. Clear search to return to your place. From the area picker or a
board, paste a full ID and press Enter to open it across areas on the
signed-in server. Area views with fewer than 12
beads at the current level show completed work and its arrows by default.
Larger views initially hide completed work. **Show done** and **Hide done**
control both the list and graph. A project or strand row opens the inspector, and its
**Open** button takes you into that branch.

## Repository homes

A project can use multiple repositories, and a repository can serve
multiple projects. Individual strands and tasks can also point to multiple
repositories. A task covering an API change and its mobile client can link
to both repositories while retaining one ID, one history and one writable
home. An association never copies tasks.

Use the Beads project ID from the checkout as the repository identifier.
The first link chooses one mode for all its associations. **Reference**
records a selected source ID and title. Edit it in the checkout and select
it again to update the title. **Import** transfers selected tasks into
the chosen project. Other projects linked to that repository open the
same imported tasks. The permanent source link records provenance.

In the web inspector, use **Links** to attach a repository. Expand
**Linked projects and beads** to inspect the other associations. In
`amy strand list`, `repositories` indexes project IDs and
`repository_beads` indexes task and strand IDs by repository. Each bead's
`repositories` lists its own associations.

Use the current reviewed revision for each separate command. The first
example registers an import repository. Use `reference` instead for a
repository whose tasks should remain in its checkout.

```sh
st --repo "$checkout" --json revision
st server link -revision "$rev" -bead "$project" -kind import -target "$repo_id"
st server link -revision "$next_rev" -bead "$task" -kind repository -target "$repo_id"
st server select -revision "$reviewed_rev" -bead "$project" -kind import \
  -target "$repo_id" -repo "$checkout" -source "$first,$second" -source-revision "$local_rev"
st server unlink -revision "$latest_rev" -bead "$task" -kind repository -target "$repo_id"
```

Select one ID or a comma-separated set. Include both ends of every
`blocks` and `related` link, including incoming links. Only explicitly
selected unfinished, unassigned tasks transfer. The importer preserves
titles, descriptions, acceptance criteria, priorities, labels, comments,
scheduling states and supported links. Old IDs resolve as aliases. The
originals become deferred and the Strand writer refuses further edits.
The native audit history remains in the source database. Unlinking a project
or removing an extra association leaves imported tasks in place.

Keep nested issues, active or assigned work, external references, custom
metadata, managed approvals and unsupported link types in their checkout.
The selector refuses incomplete groups, conflicts and prerequisite cycles.
The private HTTP request limit is 128 KiB. Avoid splitting a connected
group to fit that limit.

The area publishes the selected set together. The source marks forwarded
tasks afterwards. If a response is lost, check both sides by original ID.
Read both revisions again and retry the same set only after comparing
the source with the published tasks. A matching recorded import reuses its
destinations and finishes missing markers. A changed source, a deleted
destination or an older import without a recorded fingerprint needs
manual reconciliation. A raw external `bd` writer does not enforce
Strand's forwarding markers.

## Agents and runner

Browser sessions require CSRF protection for writes. The private
`/mcp/strand` endpoint serves `strand_list`, `strand_wait` and `strand_write` only to existing
agent identities explicitly listed in `AMYTHEST_STRAND_AREA_AGENTS`
(comma-separated). This is an area-wide grant. Reader tokens, browser
cookies and unlisted clients cannot use it. Granting a client access does
not grant a launcher or expose a server checkout.

An explicit claim identifies the working session. On a container this is
its coordinator. Configure the [runner](strand-runner.md) on the machine
holding the catalog to launch agents. In its private policy set
`"area_catalog": true`, use the catalog directory for `repo` and the
root's `area` value for `project_id`. The existing provider, workspace,
folder and launcher checks still apply. Queue an order with
`st runner enqueue` and run the owner's sweep. A coordinator can delegate
only to its direct children. A claim alone never supplies an executable.
Unqueued work can be picked up by a person or a signed-in session. Released
work and newly eligible dependents show a **Restart** action. Release stops
automatic claims on that bead. Even a queued order waits for a manual
restart. A coordinator that releases its own claim can no longer delegate,
and its outstanding orders need a new order from the owner or current
coordinator. Use `st runner inspect` to see which condition is waiting.

`amy strand list -bead ID` shows the claim in `session`. Herdr displays
the same identifier in the working row and offers Restart on waiting work.
The provider session and turn outcome stay in runner history. Reporting
success leaves the bead Working until it goes through Review and Done.
Only Done releases dependent work.

Run `go test -count=1 ./cmd/strand -run '^TestAreaRunnerHandoff$' -v`
with bd installed to exercise the queue against a temporary local catalog.
The test launcher records requests without starting agents.

## Migration and rollback

1. Back up binaries, configuration, the complete Kanban directory including
   attachments, and the owner's Browse JSON. Use a consistent, private copy.
2. With bd 1.4 available, run the importer against the copy. The destination
   must be new and outside the vault, served directories and other stores.
   From a source checkout, substitute `go run ./cmd/strand-areas` for
   `./strand-areas` in the command below.

   ```sh
   ./strand-areas -source "$copy/kanban" -home "$copy/home.json" \
     -out "$private/areas" -bases "$trusted_kanban_bases"
   ```

3. Check inventory, aliases, scheduling, comments, attachment hashes and
   prerequisites. Browse links set project membership. Unassigned cards go
   to a known primary project or a General project. Completed cards stay
   Done. Archived boards stay held.
   The importer never guesses that a completed card should be Discarded.
4. Pause writes and compare the source with the copy. If anything changed,
   repeat from a fresh snapshot. Set `AMYTHEST_STRAND_AREAS` to the absolute
   catalog path on the private server and leave `AMYTHEST_STRAND_BOARDS`
   unset. Restart and verify the health endpoint, signed-in clients and
   bookmarked cards. Legacy board reads use the projection. Writes use the
   area endpoints.
5. Back up the whole catalog, including `CURRENT`, the referenced stores,
   inventory and files. Each write stages private native stores and publishes
   one manifest. Only the current and preceding generation of each changed
   store are retained during normal operation. Never edit a generation with
   a separate writer.
6. To revert, stop writers, preserve the new catalog and reconcile changes
   made since cutover. Restore the prior binaries and configuration, disable
   the area setting and restart against the unchanged board files. Verify
   sign-in and old card URLs again.
