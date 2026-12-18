# Amythest 2.1 plan: one hierarchy, boards as views

Status: planned 2026-12-18, not started.

## Why

On the work machine, grouping beads into a few top-level epics still drew
every bead under the scope as one flat graph. `levelOwner` in
`web/kanban-ui/strandLayout.ts` draws one level at a time only when an
ancestor carries Herdr workgraph session metadata. Every other project is
drawn flat ("Containment belongs in breadcrumbs"). Faking workgraph metadata
would make Strand treat a project as a live agent session, so that is not a fix.

Three other gaps come from the same split between boards, Browse areas and
Beads:

- Browse areas are a saved list of links in `strand-home/`, not beads.
- Boards have their own store that maps cards to beads.
- Note links go one way. **Link bead** writes a Markdown link into the
  note and nothing back. Backlinks need the opt-in private index.
- The Herdr Strand panel has its own graph code with the same workgraph check.
- The installed CLIs (`amy`, `st`) write only local Beads stores. Server
  writes needed the retired `kanban.py`, so agents cannot create, move or
  comment on cards.

## Model

| Level | Example | Is |
| --- | --- | --- |
| Area | Robotics | A Beads store. Highest-level grouping |
| Project | Get TRAC-E operational | A top-level epic in the area's store |
| Strand (= epic) | Brain, Gait | An epic inside the project |
| Beads and tasks | Calibrate IMU | Children of a strand, wired as a DAG by prerequisites and handoffs |

Every level is a bead. A board is not a separate thing. It is a view of one
scope's children, and a card is a bead.

## Plan

### 1. One hierarchy

- One Beads store per area. Projects are top-level epics in it, and strands
  and tasks nest natively (`parent-child`).
- Each bead records its level (area, project, strand, task) so views and
  creation know what comes next.

### 2. Moving between areas

bd 1.4 cannot move an issue between stores. Strand adds a move (CLI, MCP
and drag in the UI) that:

- copies the bead or subtree, with history, into the target area's store;
- keeps the old ID as an alias, so note links, card URLs and session records
  still resolve;
- leaves a "moved to" marker in the source store.

Moves inside one area stay a plain re-parent (`nest`, `bd update --parent`).
Prerequisites on beads left behind still block the moved bead (decided
2026-12-18). How it works:

- The move rewrites each such prerequisite as a link to the other area's
  bead (area plus full ID), so it survives later moves through the alias.
- Readiness checks the other area's store, as `strand.Evaluate` already does
  for results from another project. The moved bead stays blocked until that
  bead is done.
- The graph draws the outside bead as an external input card. Selecting it
  opens it in its own area.
- If the outside bead is discarded, the moved bead stays blocked and is
  flagged until someone removes or replaces the link. It is never unblocked
  silently.
- The same applies the other way: beads left behind that depended on the
  moved bead keep waiting for it.

### 3. Drawing one level at a time

- Remove the workgraph check from `levelOwner`. Every scope draws its direct
  children as cards with a combined status, and dependencies between
  branches are carried up to the children that contain them
  (`workgraphScene` already does this).
- An area shows its projects. A project shows its strands. A strand shows
  its tasks.
- **Expand all** opens the whole subtree under the current scope. Search keeps
  working across the subtree.

### 4. Statuses and the board

- Board columns follow status: Open, Working, Blocked, Review, Done.
- Review is a real status. Only a human or an agent's explicit "done" puts a
  bead there. Dependents unblock when it closes.
- New **Discarded** status (a bd custom status). It takes a bead off the
  board and out of counts and roll-up. A Discarded filter shows it, and it
  can be restored.
- Archive goes away. Done means finished and Discarded means dropped.
- Status rolls up: a parent is working if anything below it is claimed,
  blocked if its own prerequisites are open, and done when everything under
  it is done or discarded.
- The board store stops taking writes. Labels, comments, attachments, due
  dates and archive history move onto beads. Old card IDs and `/kanban`
  URLs keep resolving as aliases.

### 5. Claiming and handoff

- An agent can claim any bead. Claiming sets it to working and records the
  session.
- A project or strand claim is a coordinator ("mayor") session. It hands out
  children through the existing runner queue.
- When an agent finishes, the next agent launches only if a launch is
  defined, by a coordinator or by that bead's queued request. Otherwise the
  work stops in a visible waiting state until a person or another agent
  restarts it.

### 6. Note links in both directions

- A link is stored once, in the note or bead it was made from.
- The other side shows it as a computed backlink. This is on by default.

### 7. Creating things

- "Create board" goes away.
- Every scope has **+ New** for the next level down (area → project →
  strand → task). **New area** sits at the top.
- The same actions are in `st`, the MCP tools and the note **Link bead** menu.

### 8. Server writes from the installed tools

- `amy` and `st` sign in to the configured server with `cli.yaml`, as reads
  do now.
- Commands at any level: `new`, `edit`, `status` (including discard and
  restore), `move` (within or across areas), `comment`, `link` (note or
  bead), `claim`, `release`.
- Every write carries the revision it was based on. A newer change returns a
  clear conflict, never a silent overwrite.
- The MCP tools get the same actions, and the `strand` agent skill uses them.
- This lands right after the data model, so the rest of 2.1 can be tracked as
  beads created with these commands.

### 9. Herdr follows the same rules

Both Herdr front ends follow everything above: the Herdr App Strand panel
(`herdr/mods/strand`) and the terminal herdr plugin (`herdr/herdr-plugin.toml`,
`herdr/bin/amy`). The App panel has its own graph code (`graph.js`,
`draw.js`) and bd writer (`store.py`), and both still check for workgraph
metadata, so this is real work, not a free side effect.

- **Browse:** Browse by area lists area stores, then projects, strands and
  tasks, with the same levels as the web.
- **Drawing:** one level at a time for every scope, with Expand all. No
  workgraph gating. Herdr session graphs stay the same as any other strand.
- **Status:** the same statuses and roll-up. Discarded is hidden by default,
  and Review is shown. Work waiting for a restart has a visible state and a
  **Restart** action.
- **Claims:** claim, release and coordinator display at any level. The panel
  launches the next agent only when a launch is defined.
- **Creating and moving:** + New for the next level down, and move within or
  across areas.
- **Backlinks:** the inspector shows note backlinks.
- **One write path:** server writes go through the same `amy`/`st` commands.
  Local mode keeps its local store but applies the same rules.
- **Terminal plugin:** its "tasks and kanban boards" view moves to the
  area/project hierarchy. Board-only actions are removed.
- **No drift:** the level, roll-up and status rules live in one shared module
  that the web and Herdr both use. One fixture hierarchy runs through both
  front ends in the tests.

### 10. Migration and release

- Browse areas become area stores.
- Boards (Personal, Operations, School, Robotics/TRAC-E, …) become areas and
  projects. The mapping is proposed and approved before it runs. TRAC-E goes
  first.
- Archived cards become Done or Discarded, also proposed for approval.
- Update the docs, release 2.1, deploy to the personal server, then the work
  machine.

## Order

1. Data model: area stores, levels, Discarded status, roll-up.
2. Server writes from `amy`, `st` and MCP.
3. Level-by-level drawing with Expand all.
4. Board as a view, card as a bead.
5. Moves between areas.
6. Claims, coordinators and handoff.
7. Backlinks on by default.
8. Herdr App panel and terminal plugin brought to the same rules, with shared tests.
9. Migration, docs, release.
