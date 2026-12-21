# Which Amythest command should I use?

For a 2.1 area, start with `amy strand list`. For a connected project
snapshot, use `amy strand`. For a Beads directory on disk, start with `st`. To find
the actual agent session behind a local bead, use `strand-herdr`.

| Job | Command | Source |
| --- | --- | --- |
| Run the web app, API and optional MCP endpoint | `amythest` | [Go server](../cmd/amythest) |
| Open the terminal app, use daily notes, or query the configured viewer | `amy` | [Go client](../cmd/amy) |
| Create a bead, move it or link a prerequisite on a 2.1 server | `amy strand new`, `move`, `link` or equivalent `st server` actions | [Area commands](strand-areas.md) |
| Inspect or edit a local Beads project, inspect a snapshot, or sync supported fields | `strand` or its alias `st` | [Go CLI](../cmd/strand) |
| Inspect Herdr sessions and artifacts, edit local session graphs or queue work | `strand-herdr` | [Python command](../herdr/mods/strand/strand.py) in the Amythest repo |
| Collect Work activity and artifacts | `amythest-collector` | [Go collector](../cmd/amythest-collector) |
| Use the existing board API, including comments, transfers and attachments | `python3 .claude/skills/kanban/scripts/kanban.py` | [Python board client](../.claude/skills/kanban/scripts/kanban.py) |

`bd` is the underlying Beads CLI. Herdr supplies `hc`, `herdr-app` and
`herdr`. These are separate dependencies. The MCP endpoint is a server
interface. It has no separate Amythest executable.

## Create a task in a 2.1 area

Use the signed-in CLI. Find the project or strand in `amy strand list`,
then read its full ID with `amy strand list -bead "$parent"`. Review the
parent and existing tasks before writing. Use the revision from that read.

```sh
amy strand new -compact -revision "$rev" -level task -parent "$parent" -title "$title" -status backlog
amy strand list -bead "$id"
```

For the second command, set `id` to the first command's `changed` field.
Check the title and parent before sharing the ID. If a response is lost,
check the project for an existing match before retrying. See
[Strand areas](strand-areas.md) for other actions.

For a daily-note task, run `amy capture "Task text"`. Running `amy capture`
without text opens the interactive prompt.

## Read a connected project

```sh
amy -check
amy strand
amy strand -areas
amy strand -project "$project"
amy strand -project "$project" -bead "$bead"
amy strand -project "$project" -bead "$bead" -canvases
amy workspace strand -machine "$machine" -space "$space"
```

Use an exact name from the catalog and a full bead ID from that project.
The [viewer setting](strand.md#choosing-a-source-in-herdr) defaults to local.
In local mode `amy strand` tells Herdr to use its local library. With
`strand.viewer: amythest`, the panel calls `amy` directly for server reads.
Add `-areas` to include the signed-in user's Browse groups, item titles,
pins and project names. The plain project list stays available when the
server has no home preferences.
The [workspace picker](strand-picker.md) needs server configuration.
Its `-panel` format omits private draft text. The `-json` format includes it.

Run `amy` for the terminal UI. `amy focus`, `amy tasks`, `amy boards` and
`amy notes` select a starting view. `amy workspace` and `amy board` open
the workspace dashboard. The other command families are `capture` (`add`),
`find`, `wall`, `messages`, `canvas` (`draw`), `milestone` (`milestones`),
`source`, `auth` and `herdr find-pane`.

## Inspect a local graph

Give `--repo` the directory containing `.beads`. For Herdr, use its existing
library. An upgrade keeps the earlier data location.

```sh
app="${HERDR_APP_HOME:-$HOME/.config/herdr-app}"
repo="$app/data/strand/beads"
if test -d "$app/data/workgraph"; then repo="$app/data/workgraph/beads"; fi
st --repo "$repo" --json graph
st --repo "$repo" status "$epic"
st --repo "$repo" show "$bead"
```

Use an epic ID from the graph. `status` explains the holds that `ready`
alone can miss. For a read-only export use `st --snapshot "$file" graph`.
[Local edits](strand-cli.md) require project and revision checks.
[Remote sync](strand-push.md) covers title, description, acceptance criteria
and priority on existing beads. Pointing `amy` at a server does not configure
a remote for `st`.

If a graph looks flat, check which project you opened. A board can point
to a separate Strand through `related` links. These links never block work.
Within the Strand, a native `parent-child` edge groups beads, `blocks`
defines a prerequisite and `controller_bead` identifies a controlling
session in a published view. A controller may be shared with an ancestor.
To see which groups still rely on older Herdr nesting metadata, use
`jq` with the local reader.

```sh
st --repo "$repo" --json graph "$epic" |
  jq '.nodes[] | select(.legacy_parent) | {id, title, parent}'
```

These groups retain a `workgraph.parentId` in Beads metadata. The Go
reader resolves it when no native parent exists. A reader that follows
only native parent edges sees separate roots. Do not add blocking
dependencies to fix the display.

## Connect a board card in the Strand view

A board card and its graph bead are two views of one record. Find the
bead IDs with `amy strand -project "$project"`. Use the returned
`card.board` and `card.id` for board edits. In the waiting card's description,
put the prerequisite links on the first line. For example, for a project
named Studio and a prerequisite with bead ID `am-example`, use

```md
**Requires** [Review](https://example.org/notes/kanban/_strand?project=Studio&view=graph&bead=am-example)
```

Use the actual Kanban base and URL-encode each value. Separate multiple
links with ` · `. Only exact bead IDs from the same project and board
resolve. A title change keeps the arrow. Moving a card off the board
removes it from the graph. Ordinary links and reverse references in
`**Feeds**` have no effect.

Read back the waiting bead's `dependencies` and check for `type: blocks`
and the prerequisite's `depends_on_id`. Herdr draws the arrow from the
prerequisite to the waiting task. The board projection only describes
the relationship. Scheduling still uses the board's explicit hold.
For a native Beads project, use the guarded [Strand link command](strand-cli.md)
and verify readiness separately.

## Inspect local Herdr sessions

```sh
strand-herdr list
strand-herdr tasks "$graph"
strand-herdr handoffs "$graph"
strand-herdr artifacts "$graph" --controller
strand-herdr open "$graph"
```

Use a name or local graph ID from `list`. The last command opens the
panel. For arguments use `strand-herdr COMMAND --help`.

| Commands | Purpose |
| --- | --- |
| `create`, `add`, `attach`, `control` | Associate sessions, outputs and controllers |
| `nest`, `unnest`, `feed`, `inputs`, `publish` | Organize graphs and select inputs for handoffs |
| `search`, `reindex`, `media`, `review` | Find history, recordings and review pages |
| `done`, `reopen`, `approve` | Change local state. Local handoff approval cannot satisfy a server review gate |
| `migrate` | Import the older Herdr library. Use the separate rehearsal below for boards |

### Choose one launcher per project

The Herdr library uses `strand-herdr queue`, `run-ready` and
`install-runner`. The last command registers or updates the Mac launcher.
Upgrades retain its previous launchd label. A compatibility alias named
`workgraph` can still exist on upgraded machines.

The [Go runner](strand-runner.md) uses `st runner enqueue`, `sweep`,
`report` and `inspect`. It needs its own opt-in policy and an isolated
project. It refuses Herdr-managed projects. [Workspace pairing](strand-picker.md)
uses `st pair` and can plan a route without launching anything.

### Where the panel code lives

The [Herdr App mod](../herdr/mods/strand) ships in Amythest.
[The installer](../scripts/install-herdr-strand.py) links it by default
and supports `--copy`. Dotfiles can call the installer. The JavaScript
panel uses `client.js` for direct Go reads and these Python modules locally.

| Module | Responsibility |
| --- | --- |
| `strand.py`, `bridge.py`, `workspace.py` | Herdr CLI, local panel requests and compatibility reads |
| `store.py`, `structure.py`, `flows.py` | Beads writes and recovery, containment, controllers and handoffs |
| `runner.py` | Queue checks, workspace launch and session binding |
| `index.py`, `catalog.py` | Local session history, search and output ownership |
| `reviews.py`, `media.py`, `vault.py` | Review pages, recording manifests and local file recovery |

The [optional sidebar](../herdr/strand-layout/install.py) and the
[terminal plugin](../herdr/herdr-plugin.toml) are separate integrations.

## Migration and diagnostics

From the Amythest checkout, use these commands for different purposes.

```sh
python3 .claude/skills/kanban/scripts/kanban.py --help
go run ./internal/strand/migration/rehearse -vault "$vault_copy" -out "$new_directory" -beads
go run ./cmd/kanban-migrate-check "$kanban_copy"
```

The [Beads rehearsal](strand-migration.md) uses copies and a new output
directory. It can also inspect a Work database backup and copied canvases.
The older `kanban-migrate-check` checks a Markdown to YAML round trip only.
Neither command switches the running server's writer.
