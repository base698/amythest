# Amythest 2.1 plan: one hierarchy, boards as views

Status as of 2026-12-19. Private areas are running on Netexplore. The
release remains untagged. See [Strand areas](strand-areas.md) for the
commands, migration procedure, repository transfer limits and runner setup.

The server-backed clients and explicitly configured local area catalogs
share a hierarchy. Independent Herdr workgraphs stay available in Local Beads. Automatic launches
require an explicitly configured local runner. A move can retain older
aliases without rewriting links in notes or historical session records.

The [2.1 review checklist](../examples/amy-21-review.html) covers the
manual card actions, large boards and repository imports alongside the
original 2.1 functionality. See the [test plan](strand-2.1-test-plan.md)
for setup and automated checks.

## Why

On the work machine, grouping beads into a few top-level epics still drew
every bead under the scope as one flat graph. `levelOwner` in
`web/kanban-ui/strandLayout.ts` draws one level at a time only when an
ancestor carries Herdr workgraph session metadata. Every other project is
drawn flat ("Containment belongs in breadcrumbs"). Faking workgraph metadata
would make Strand treat a project as a live agent session, so that is not a fix.

The split between boards, Browse areas and Beads also affects these workflows.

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
| Area | Robotics | The claimable root bead of its own Beads store |
| Project | Get TRAC-E operational | An epic under the area root |
| Strand (= epic) | Brain, Gait | An epic inside the project |
| Task | Calibrate IMU | A direct child of a project or a strand |

Every level is a bead. A board shows one scope's children. Each card is a
bead. Prerequisites and handoffs form a DAG across the hierarchy.

## Plan

### 1. One hierarchy

- Use one Beads store per area, with native `parent-child` links from the
  area root down. Store the level explicitly. A task stays a task whether
  its parent is a project or a strand.
- Projects and repositories have a many-to-many relationship. A project
  can use several repositories, and a repository can serve several projects.
  Show linked repositories from each project and linked projects from each
  repository. Linking a repository creates no duplicate tasks.

Choose how to handle existing beads **once per repository**. All projects
linked to that repository use the same choice.

| Mode | Where edits go | What other projects see |
| --- | --- | --- |
| Reference | The repository's Beads store | Links to the original beads |
| Import | The chosen area's Beads store for the selected beads | Links to the imported beads, with old IDs preserved as aliases |

Each bead has one writable home. A second project linking the same repository
reuses the existing references or import mapping. Unlinking a project removes
only the association. Beads left out of an import stay in the repository.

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
- An area shows its projects. A project shows both strands and direct tasks.
  A strand shows its tasks.
- On the project board and graph, show a **No strand** filter with a count
  so direct tasks are easy to find. **Assign to strand** moves a task under
  a strand. **Remove from strand** returns it to the project. Both change
  the parent and preserve the task ID, assignee, history and dependencies.
- **Expand all** opens the whole subtree under the current scope. Search keeps
  working across the subtree.

### 4. Statuses and the board

- Board columns follow status: Open, Working, Blocked, Review, Done.
- Within Open, keep Triage, Backlog and Ready as visible, filterable
  scheduling states. Agents can claim only Ready work that also passes
  prerequisite and handoff checks. A clear dependency list alone never
  promotes a Triage or Backlog task to Ready.
- A human or agent explicitly marks work `done` to send it to Review.
  Closing it as Done is a separate action. A human, another agent or the
  submitting agent can close it. Any explicit human approval gate still
  applies. Dependents wait until the bead closes.
- New **Discarded** status (a bd custom status). It takes a bead off the
  board and out of counts and roll-up. A Discarded filter shows it, and it
  can be restored.
- Archive goes away. Done means finished and Discarded means dropped.
- A parent shows Working when any descendant is claimed. Its own unmet
  prerequisites take precedence and put it in Blocked. Show both active
  and blocked counts, counting each direct child once, including direct
  tasks. A parent rolls up to Done when all its children are Done or Discarded.
  For example, if Brain is working and Gait is blocked, TRAC-E appears
  in Working with a **1 blocked** badge.
- The board store stops taking writes. Labels, comments, attachments, due
  dates and archive history move onto beads. Old card IDs and `/kanban`
  URLs keep resolving as aliases.

### 5. Claiming and handoff

- An agent can claim eligible work at any level. Claiming sets it to Working
  and records the session.
- Claiming an area, project or strand starts a coordinator ("mayor") session.
  The area coordinator delegates projects. Project coordinators can delegate
  strands and direct tasks. Strand coordinators delegate tasks. All use the
  existing runner queue.
- When an agent finishes, the next agent launches only if a launch is
  defined, by a coordinator or by that bead's queued request. Otherwise the
  work stops in a visible waiting state until a person or another agent
  restarts it.

### 6. Note links in both directions

- A link is stored once, in the note or bead it was made from.
- The other side shows it as a computed backlink. This is on by default.

### 7. Creating things

- "Create board" goes away.
- **New area** sits at the top. In an area, **+ New** creates a project.
  In a project, it offers **Strand** and **Task**. In a strand, it creates
  a task.
- The same actions are in `st`, the MCP tools and the note **Link bead** menu.

### 8. Server writes from the installed tools

- `amy` and `st` sign in to the configured server with `cli.yaml`, as reads
  do now.
- Commands at any level: `new`, `edit`, `status` (including discard and
  restore), `move` (within or across areas), `comment`, `link`, `claim`,
  `release`. Use `move` to assign a task to a strand or return it to its
  project. Support note and bead links, and linking and unlinking repositories
  on projects.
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

- **Browse** shows the same hierarchy and repository links as the web.
  Projects show strands and direct tasks with the **No strand** filter.
- **Drawing:** one level at a time for every scope, with Expand all. No
  workgraph gating. Herdr session graphs stay the same as any other strand.
- **Status:** the same statuses and roll-up. Discarded is hidden by default,
  and Review is shown. Work waiting for a restart has a visible state and a
  **Restart** action.
- **Claims:** claim, release and coordinator display at any level. The panel
  launches the next agent only when a launch is defined.
- **Creating and moving** use the same **+ New** choices, strand
  assignment and removal, and moves within or across areas.
- **Backlinks:** the inspector shows note backlinks.
- **One write path:** server writes go through the same `amy`/`st` commands.
  Local mode keeps its local store but applies the same rules.
- **Terminal plugin:** its "tasks and kanban boards" view moves to the
  area/project hierarchy. Board-only actions are removed.
- **Shared tests** run one fixture through the web and both Herdr clients.
  They use the same module for level, roll-up and status rules. Cover a
  direct task moving into and out of Gait, a project with active and blocked
  children, and an agent submitting and closing its own work.

### 10. Migration and release

- Browse areas become area stores.
- Boards (Personal, Operations, School, Robotics/TRAC-E, …) become areas and
  projects. The mapping is proposed and approved before it runs. TRAC-E goes
  first.
- Keep Triage, Backlog and Ready distinct under Open. Map In progress to
  Working and Verify to Review. Check that no deferred work became claimable.
- List each repository once with its linked projects and chosen mode.
  For imports, record the destination and old-to-new ID mapping. Check
  that opening a bead from either project reaches the same history.
- Archived cards become Done or Discarded, also proposed for approval.
- Update the docs, release 2.1, deploy to the personal server, then the work
  machine.

## Order

1. Data model: area roots, direct tasks, repository links, statuses,
   scheduling and roll-up.
2. Server writes from `amy`, `st` and MCP.
3. Level-by-level drawing with Expand all.
4. Board as a view, card as a bead.
5. Moves between areas.
6. Claims, coordinators and handoff.
7. Backlinks on by default.
8. Herdr App panel and terminal plugin brought to the same rules, with shared tests.
9. Migration, docs, release.
