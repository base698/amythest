# Strand

Use Strand to inspect a local Beads project or an explicit export. The
queries below leave issues, sessions and approvals unchanged.

See the [command guide](strand-commands.md) to choose between `amy`,
`st`, `strand-herdr` and the board client.

## Boards and their Strands

In Herdr, press **⌘⇧G** to open Strand. If you closed it on a graph,
the shortcut reopens that graph in this workspace. Select **Amythest**
to return to **Browse by area** for the connected
[Amythest home page](strand-views.md). Areas with working agents come first,
followed by decisions and reviews, pinned work, projects in progress and
follow-ups. Within each group, Herdr keeps your Browse order. **Other areas**
includes parked work and collections of links or notes. Projects without an
area remain accessible under **Other projects**.

Select a star or a link marked **↗** to open that item in Amythest. Use
**Now ↗** or **Focus ↗** for a broader view. Choose **Resume** to return to
your last graph in this workspace. Selecting a project by name also restores
its last group, bead, zoom and pan for this workspace and account. Use
**Fit** to center the graph again. If Browse hasn't been configured, the
panel keeps the project list and its previous automatic resume behavior.

The **Workspaces** row shows open Herdr spaces with their unsettled tab
counts. Select one to switch spaces. This leaves all tabs and project
pairings intact. Use **Workspace pairing** to inspect a selection made in
the optional [web picker](strand-picker.md).

Herdr suggests reviewing a workspace with more
than eight unsettled tabs, or an inactive workspace where every unsettled
tab reports at least a week of idle time. Missing timestamps never imply
inactivity. The reminder leaves all sessions in place.

Each row in Herdr opens the project named on that row. Its progress chips
open the matching tasks in the same project. When a board links to one
Strand, use **Open** followed by the Strand name to view its graph.
Use the **cards** button in the graph to return to the linked board.
In the browser, **Graph** shows the board's own cards. Use **Open** with
the Strand name or choose it from **Graph source** to see the linked work.
Choose **Controller** to inspect the owning bead. The controller must
resolve to one member of this Strand or an ancestor. It may be a saved
session. Its presence alone does not indicate that an agent is running.

## Notes and issue trackers

From [Notes or Focus](strand-notes.md), choose **Link bead** to connect
an open loop or daily log entry to a specific card.

To reference a ticket, edit a card or an editable Strand bead. Paste the
HTTPS address of a GitHub issue, Azure DevOps work item or Jira issue into
**Issue address**, choose **Add link**, then save the card. The link is
ordinary Markdown in the description. The original migration reference
remains intact. Anyone with access to the card can read the address.
Read-only views can display and copy saved links. Copy a summary to report
progress manually. There is no automatic posting or tracker synchronization.

## Choosing a source in Herdr

Open Herdr App once so it writes its default shortcuts. Run
`scripts/setup-mac.sh` to include Strand in the Mac setup. To install just
the panel and CLI from this checkout, run these commands.

```sh
mkdir -p "$HOME/bin"
go build -o "$HOME/bin/amy" ./cmd/amy
go build -o "$HOME/bin/strand" ./cmd/strand
python3 scripts/install-herdr-strand.py
```

The installer links the mod and `~/.local/bin/strand-herdr`. Use `--copy`
to keep a separate copy of the mod. It sets **⌘⇧G** to `mod.open:strand`
if the key is free or still opens the old viewer. A custom binding stays
in place. In that case, choose **Strand** in the command palette. Backups
of replaced files are under `.strand-backup` in the Herdr App directory.

The default viewer uses local Beads.
New local projects use `~/.config/herdr-app/data/strand/beads`.
An existing installation keeps its current store. Local mode does not
contact an Amythest server.

To open an authenticated server in the same panel, add the following
to your private `~/.config/amythest/cli.yaml`, using your server's endpoint.
Keep your existing sign-in settings. The endpoint includes any Notes
prefix and stops before `/kanban`.

```yaml
endpoint: https://example.invalid/notes
strand:
  viewer: amythest
```

```sh
amy strand
amy strand -project "$project"
amy strand -project "$project" -bead "$bead"
```

The server panel reads published projects. Select a status chip on a
project or branch to see the matching beads. **In progress** is the saved
task status. It can stay set between turns. On locally linked projects,
**Working** counts unfinished beads whose linked agent is working in Herdr
right now. A bead can appear in both lists. **Outstanding** counts each
unfinished bead once, including work waiting on prerequisites.
Completed cards count toward **Done** even when hidden from the graph.
The picker shows cached counts while it refreshes up to four projects at a time.
The cache stores task counts under a key for the endpoint, signed-in account and project.
Live agent activity is checked in Herdr and never cached.
Select a task to see its artifacts and local matches in Herdr. **Jump to chat**
focuses the original pane, including a pane in another workspace. **Resume
chat** reopens a saved conversation when Herdr can verify its history and
there is no live pane. **Details** opens the local inspector. **Open in
Amythest** opens the browser. Select a group to enter it. If a report is
pinned, **Open goal** opens the [group goal](strand-preview.md#group-goals).

After **Jump to chat**, press **⌘⇧G** from that pane to return to the same group, selected bead and
graph position. Herdr remembers the last view per workspace. Server views
are scoped to the configured endpoint, account and project. Reopening the
viewer does not start an agent. Refresh to read an updated snapshot.
Choose **Local Beads** for live sessions, or set `strand.viewer` to
`local` to make that the default. Switching views does not copy a project,
change a session binding or configure replication.

### Optional Agents hierarchy and Finished tabs

With the Strand mod linked and Herdr running, run these commands from the
checkout. The first checks compatibility with your installed Herdr files.
The second builds a separate `strand-active` layout from copies of the
standard sidebar and tab bar. Tested with Herdr 0.1.21.

```sh
python3 herdr/strand-layout/install.py
python3 herdr/strand-layout/install.py --install
```

Choose **Grouped by space** in the Agents sort menu. Groups with work
needing attention or running agents come first. Expand a controller to
see its helpers, including the workspace of each helper running elsewhere.

When a helper's bead closes and its agent is idle, the layout can move
its single-pane tab into **Finished**. Active, pinned and controller tabs
stay in place. Select a tab in **Finished** or use **Jump to chat** on the
bead to bring back the same terminal. Parking a tab keeps its process and
history intact. To return to the original layout, run
`herdr-app do layout.switch --name main`.

### Pair a server project with a local session library

Pairing is optional and specific to this device. Use a project key from
`amy strand` under `keys`. In the local library directory beside `beads/`
(create no new library), add a private `server-links.json` entry mapping
that key to the source project and the matching local root epic.

```json
{
  "<key of the project being viewed>": { "Example project": "wg-example" }
}
```

A board can have its own key pointing at the same source project. Only
an exact bead or an explicit card association under that root matches.
Titles and server session identifiers cannot select a terminal. Removing
the entry disables the pairing. A different endpoint or account requires
its own key.

## Following a local Strand in Herdr

Open the root graph and select **Outstanding** for all unfinished beads,
including work waiting on dependencies. **Working** shows live sessions.
**Needs review** includes finished turns whose beads are still open. Inspect
the reason before acting. A finished turn alone grants no approval.

The controller and the selected bead each have a session button. **Jump to
session** focuses the existing pane. When that pane is in another workspace
on this machine, the button names the workspace. For example, **Jump to
design** leaves the graph and its other workers in Publishing and takes you
to the original terminal in Design.

Herdr checks the provider session ID or the saved terminal ID and creation
time again when you click. **Check session** shows where a possible match
is open when the evidence is ambiguous. A matching title and directory
alone cannot bind another workspace's terminal. **Open session** can resume
a saved conversation in the graph's workspace when no live pane matches.

## Local commands

See the [CLI guide](strand-cli.md) for edits and recovery, and
[Board and Graph](strand-views.md) for the private web interface.

Build the CLI from the Amythest checkout. Live reads need `bd` on PATH
(tested with 1.4.0).

```sh
make build-strand   # builds bin/strand and its short name bin/st
repo="$HOME/.config/herdr-app/data/strand/beads"
bin/strand --repo "$repo" graph
bin/strand --repo "$repo" tasks "$epic"
bin/strand --repo "$repo" status "$epic"
bin/strand --repo "$repo" ready "$epic" --json
bin/strand --repo "$repo" show "$bead"
```

Set `epic` and `bead` to IDs printed by `graph`. A Herdr Strand ID also
selects its epic. Omit the ID for the entire project. `graph` follows native
parent-child edges, falling back to legacy Herdr `parentId` only when there
is no native parent. An “after” link records a prerequisite even after it
closes. `tasks` lists every non-epic issue, including closed work.

`status` shows the board column and explains why a task might be held.
It checks the full hierarchy before narrowing the results to one graph.
Approval gates remain pending without a verified decision. A claimable
task still needs a session to run. See [readiness](strand-readiness.md).

`ready` shows the native non-epic candidates from `bd ready`. Verify
handoffs and required reviews in Herdr before starting work. Local session references are scoped to their owning
Herdr graph, even inside plain nested epics. When a handoff targets an
epic or lacks a resolvable entry task, descendants show a separate
`handoff_warnings` entry identifying the scope. Check routing in Herdr.
Warnings leave `bd_ready` unchanged.

The list and readiness queries are separate reads,
so an edit between them can change the result. Recheck before claiming work.

**Data sources.** Use the directory containing `.beads/metadata.json` for
`--repo`. Strand runs `bd --readonly --sandbox --json` in that project with an
isolated home and no inherited database routing. Dolt may still refresh
its journal and locks. Use an export for immutable inputs or projects
that require a different connection setup.

```sh
bin/strand --snapshot path/to/issues.jsonl graph
bin/strand --snapshot path/to/.beads/backup tasks --json
```

Use the directory for a split backup so the reader loads
`dependencies.jsonl` and optional `labels.jsonl` alongside `issues.jsonl`.
Use a file for a standalone export with inline dependencies. Snapshots
can't supply authoritative readiness, and `ready` rejects them.

Every command supports `--json` and returns a `nodes` array. Each node
carries the original ID, issue type, status, project-relative depth,
parent, typed dependencies and available Herdr session information.
`bd_ready` is present only on live reads. References outside the selected
tree retain their original target IDs.

## Child progress

`st show` and `st graph` count closed descendant issues over all descendant
issues. An ordinary task can have children and still count as work for its
parent. Epics and gates only group work. Archived branches are excluded.
Dependency links never add to the total. Leaf issues omit `childProgress`.

To show the counts on existing Kanban cards, set `AMYTHEST_STRAND_SNAPSHOT`
to a standalone Beads JSONL export with inline dependencies. Use one trusted
project that all signed-in board readers may see. Publish updates by replacing
the file atomically. The next board read picks up the new snapshot. This
optional bridge does not run `bd` or synchronize with a live database.

Link the parent issue with an `external_ref` of `amythest:card:<card-id>`
or a card URL under this server's configured `auth_public_url`. The card
ID survives a board transfer. Missing, invalid or ambiguous links leave the
card unchanged. Only counts reach the API. The compact and expanded views
show child progress separately from Markdown checklist completion.

## Beads and sessions

A card, a plain human task and the root of a Strand each have a Beads
issue ID. Promote a task in place by retaining that ID and its metadata,
using the epic type and adding Strand settings. A graph can have zero
or one current controller. The controller can be a member or a separate
session. Its children can have different sessions and controllers, or
none. The same session can control several graphs.

Use a Beads project per independent storage and access boundary. Multiple
roots and nested Strands can share one project. Preserve the project's
existing ID prefix, including `wg` for Herdr. Never derive a database,
workspace, or permission from the prefix. A portable reference is the
pair of project ID and full issue ID. Resolve the project against a known
remote and check its project ID before use. A backup without a verified
project ID remains useful for viewing. A clone that intentionally forks
the project needs a new project ID before it can become a separate remote.

Only parent-child edges determine containment. A blocks edge records a
prerequisite and discovered-from records provenance. Changing a session
does not change those links. A Herdr graph alias is local to its project.
Session IDs include the provider. A live terminal key includes its creation
time, so reusing a pane never identifies a new run as the old session.

`st show` includes previous controllers when available. The
[local store](strand-store.md) checks the project and revision before a
write. Changing a controller preserves its history and removes the old
approval. Use [session routing](strand-routing.md) to understand how a
new run picks a bead and workspace. [Session history](strand-history.md)
explains how to keep the original attribution when a card moves.

## Integration status

- [Review rules](strand-review.md) and [access policy](strand-access.md)
  describe the checks a caller must enforce. A finished terminal turn alone
  cannot grant a human review.
- [Artifact manifests](strand-artifacts.md) identify immutable files. The
  [local and SFTP stores](strand-storage.md) verify the bytes before use.
  [Cloud storage and recovery](strand-gcs.md) covers retaining and restoring
  published revisions.
- The [remote comparison](strand-remotes.md) and [migration rehearsal](strand-migration.md)
  document the remaining synchronization and rollback checks.

## Build a different client

A desktop app or trusted backend can run `st --repo DIR graph --json` and
`st --repo DIR status --json` without opening a Herdr terminal. For a static
viewer, pass `--snapshot PATH` in place of `--repo DIR`. Use full project and
bead IDs, retain unresolved links and show the reasons behind holds.
The [CLI guide](strand-cli.md) covers conditional edits to plain local beads.
Run commands with an argument vector and a host-selected repository. Never
expose an arbitrary shell or filesystem path to an untrusted browser.

The Go packages under `internal/` are private to this module. The authenticated
[web views](strand-views.md) use the Amythest board session. Terminal launch
and focus use a host adapter. An alternate client must preserve review gates
and use its own authenticated backend for privileged operations.

## Herdr integration

The optional Strand mod is in [herdr/mods/strand](../herdr/mods/strand).
The panel reads server projects and workspace selections directly through
the Go `amy` CLI. It tries `~/bin/amy` first, then `amy` on PATH if the first
binary cannot start. Install the CLI and mod from the same revision.
Local sessions, graph edits and queue recovery still use the Python 3
bridge, `hc` and `bd`. Keep existing data separate from the mod source.
The mod's session launcher owns its own queue. Do not point a second
launcher at that project.

## Attach a drawing in Herdr

Install the companion mod with
`python3 scripts/install-herdr-strand.py --canvas "$HOME/bin/amy"`.
From a session, press **⌘⇧C**, create or open a drawing, then choose
**Attach to bead**. Check the suggested project and bead and select
**Attach**. Use **Change** to pick another bead or **Projects** to switch
projects. Without a unique live session match, select a project and a bead.

In **⌘⇧G**, select **Canvas** on the current session’s project row or
inside its graph. A selected bead takes priority within the graph. A single
drawing opens directly. For multiple drawings, choose one from the list.
**New canvas** opens a blank drawing with the bead ready for confirmation.
Attaching links the live drawing. Publishing review evidence and running
`amy canvas send` remain separate actions.

## Canvas notices in Herdr

The optional `scripts/strand_canvas_notice.py` hook checks the current
terminal's process, agent identity and exact collector binding on prompt
submission. It passes drawing IDs and revisions to the session once per
change, after the drawing has a saved revision. Idle agents stay idle until
the next prompt. Unbound sessions and unavailable services get no notice.

When a Codex background service runs outside the pane's process tree,
the hook checks for one explicit chat link in the paired Herdr library.
The conversation ID, terminal ID and creation time, workspace, project
and bead must agree with the live pane and collector. A stale terminal
variable, matching folder or tab title alone cannot route a notice.

On each collector host, install the script in `~/.local/lib/amythest/` with
permissions 0700. It uses `~/.local/bin/hc`, `~/bin/amy` and the collector's
default state directory. Merge this entry into the `hooks.UserPromptSubmit`
array in the desired client's user configuration. Preserve existing hooks.

```json
{
  "hooks": [{
    "type": "command",
    "command": "/usr/bin/python3 -I \"$HOME/.local/lib/amythest/strand_canvas_notice.py\"",
    "timeout": 8
  }]
}
```

Use [Claude Code settings](https://code.claude.com/docs/en/hooks) in
`~/.claude/settings.json` or [Codex hooks](https://developers.openai.com/codex/hooks/)
in `~/.codex/hooks.json`. Review the command with `/hooks` in Codex. Start a
fresh session if an existing terminal has cached its hook configuration.
