# Strand areas

In a private workspace with areas enabled, open **Browse** or run
`amy areas`. The terminal Herdr pane opens the same hierarchy. Enter a
project to see its strands and direct tasks. **No strand** shows just the
direct tasks. Assign a task to a strand, remove it from the strand, or move
it to another project from the inspector. In the graph, **Expand all**
shows every descendant. Search and scheduling filters also look below the
current level.

**Open** includes Triage, Backlog and Ready. A claim also requires native
readiness, eligible ancestors and satisfied prerequisites. A parent can
have working and blocked children at the same time. Its own holds win.
**Send to Review** keeps dependents waiting. A separate **Close as Done**
finishes the work. The same person or agent can do both. A review or
approval gate still applies. Discarded work disappears from counts and
can be restored using the filter. Discarding a prerequisite leaves its
dependents blocked.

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
Use `amy legacy` to open the earlier client on a board-only installation.

## Decisions

An agent or a person can ask a question on a ready, working or review
task. Use the same session ID as the current claim when one exists.
The question, options and optional report are fixed for that request.
Opening a request holds further changes to the task except for comments
and request actions. Acknowledge records that you saw it. Only an
explicit answer delivers a decision. The task stays in its previous
work state. Existing human verification gates still apply.

In Herdr, select a bead marked **Needs a decision**. Select an option
and click **Approve choice**, or type feedback and click **Request changes**.
The same controls appear on the web. In the terminal inspector, press
**y** to acknowledge, **p** then a number and Enter to approve, or **g**
to request changes. Open an attached report with **u**. Reload to see
whether the session collected the response.

For example, an agent can submit a question, save the returned request ID
and wait for that exact response.

```sh
request=$(amy strand ask -compact -bead "$id" -revision "$rev" -session "$session" \
  -text 'Which signal should the lab collect first?' \
  -option 'Service errors' -option 'Resource usage' | jq -r .request)
amy strand wait -bead "$id" -session "$session" -request "$request"
```

The waiter polls the selected bead every five seconds. Its receipt is a
single revision-checked write by the original user or agent and session.
If the waiter was offline, run the same command after reconnecting.
A receipt records collection by the waiting client. It cannot prove a
downstream action succeeded. If delivery is uncertain, read
`amy strand list -bead "$id"` and check `bead.requests` before retrying.
An MCP agent may use `ask`, `receive` and `withdraw`. Agent tokens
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

Use the exact revision from the data you reviewed. Each successful change
returns a new revision. The optional `-compact` flag prints just the changed
ID and revision. The following commands are independent examples.

```sh
amy strand new -revision "$rev" -level area -title Robotics
amy strand new -revision "$rev" -level project -parent "$root" -title TRAC-E
st server new -revision "$rev" -level strand -parent "$project" -title Gait
st server new -revision "$rev" -level task -parent "$project" -title Calibrate -status backlog
st server edit -revision "$rev" -bead "$id" -description "$detail" -priority 1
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

On a conflict, refresh and compare the intervening changes. After a timeout
check the current state before repeating a write. Moving within one area
keeps the ID. A cross-area move assigns new native IDs, preserves prior IDs
as aliases and leaves forwarding markers in the source. References to old
cards also resolve by card ID and by the old `am-` ID.

A link authored in a note remains in Markdown. Incoming note links are
computed from rendered notes. Links authored on a bead use a note slug.
The note page lists the beads that link to it.

## Repository homes

Use the embedded Beads project ID as the repository identifier. Link the
same ID to as many projects as needed. Each repository keeps its mode and
selection across unlinks. Associating a project alone never copies tasks.

```sh
st --repo "$checkout" --json revision
st server link -revision "$rev" -bead "$project" -kind reference -target "$repo_id"
st server select -revision "$next_rev" -bead "$project" -kind reference \
  -target "$repo_id" -repo "$checkout" -source "$old_id" -source-revision "$local_rev"
st server unlink -revision "$latest_rev" -bead "$project" -kind repository -target "$repo_id"
```

* **Reference** records the selected ID and title. Read and edit the original
  in its checkout. Selecting it again refreshes the title.
* **Import** uses `-kind import` for both commands. Use it only for an
  independent, unfinished, unassigned local task. The guarded transfer
  preserves the title, body, acceptance criteria, priority, schedule,
  comments and old ID. The source task becomes deferred and the Strand
  writer refuses subsequent edits there. The original database retains its
  native history. The destination is shared by all linked projects.
* Keep linked tasks, active sessions, labels, custom metadata and managed
  approvals in reference mode. The selector rejects unsupported imports.
  Two independent machines cannot share a filesystem transaction. If the
  network fails after publication, look up the old ID on the server and
  inspect the original before retrying. A raw external `bd` writer does
  not enforce Strand's forwarding marker.

## Agents and runner

Browser sessions require CSRF protection for writes. The private
`/mcp/strand` endpoint serves `strand_list` and `strand_write` only to existing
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
work and newly eligible dependents show a restart action.

## Migration and rollback

1. Back up binaries, configuration, the complete Kanban directory including
   attachments, and the owner's Browse JSON. Use a consistent, private copy.
2. With bd 1.4 available, run the importer against the copy. The destination
   must be new and outside the vault, served directories and other stores.

   ```sh
   go run ./cmd/strand-areas -source "$copy/kanban" -home "$copy/home.json" \
     -out "$private/areas" -bases "$trusted_kanban_bases"
   ```

3. Check inventory, aliases, scheduling, comments, attachment hashes and
   prerequisites. The Robotics board is processed first. Browse links set
   project membership. Unassigned cards go to a known primary project or a
   General project. Completed cards stay Done. Archived boards stay held.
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
