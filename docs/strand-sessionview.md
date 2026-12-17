# Strand session history

Select a bead on the [Strand board or graph](strand-views.md). In Overview,
expand **Session history** and then a run to see its binding, original
workspace and evidence. The inspector reads an optional, private export.
It never starts a session, modifies a board or queries a live collector.

## Authorize a publication

History is off by default. The server needs private authentication, a
Kanban session and a project already listed in `AMYTHEST_STRAND_VIEWS`.
Neither that list nor the counts-only `AMYTHEST_STRAND_SNAPSHOT` setting
grants history access. Publish only records that **every signed-in board
user** may read, including labels, session identities and evidence IDs.

1. Verify the Beads project ID against the trusted project. Export the
   standalone JSONL snapshot for its view key. Keep both files under
   administrator control, outside the vault and public paths.
2. Prepare a separate JSON history file from trusted records. Include the
   verified ID and the lowercase SHA-256 of the exact JSONL bytes. The
   `beads` array grants access by full issue ID. Only include authorized
   beads. Include their hierarchy and roles from the trusted source.
3. Compute the lowercase SHA-256 of the history file. Set
   `AMYTHEST_STRAND_HISTORY` to a JSON object keyed by the same view aliases
   as `AMYTHEST_STRAND_VIEWS`. Supply the independently verified project ID,
   absolute history path and digest. Restart with the new configuration
   after replacing a publication. Both files must be regular files of at
   most 16 MiB each. Symlinks and split backup directories are unsupported.

Example setting with a digest placeholder

```json
{
  "desktop": {
    "project_id": "demo",
    "path": "/srv/private/desktop-history.json",
    "sha256": "<64 lowercase hex digits>"
  }
}
```

Example history file for a snapshot containing `wg-1` and `wg-7`

```json
{
  "project_id": "demo",
  "snapshot_sha256": "<64 lowercase hex digits>",
  "beads": [
    {"id": "wg-1", "graph_id": "root", "controller": {"id": "claude:orbit", "provider": "Claude"}},
    {"id": "wg-7", "parent": "wg-1", "member": {"id": "codex:atlas", "provider": "Codex"}}
  ],
  "sessions": [{"session_id": "s1", "collector": "lab", "agent": "codex", "provider_ref": "atlas"}],
  "bindings": [{"id": "b1", "session_id": "s1", "version": 1, "by": "owner", "bead": {"project_id": "demo", "bead": "wg-7"}}],
  "runs": [{"run_id": "r1", "session_id": "s1", "binding_id": "b1", "outcome": "interrupted", "started_at": "2026-04-03T12:00:00Z"}],
  "evidence": [{"kind": "message", "id": "m1", "run_id": "r1"}]
}
```

The [route tests](../internal/server/strand_history_test.go) include
`prior_controllers`, `assignments`, `suggested`, `filings`, timestamps and
recorded `route` objects. Put parent routes before their delegates.
History imports replay in memory through the history and routing models.
Unknown fields, inconsistent bindings, conflicting timestamps or routes
and mismatched project identities fail closed. The board snapshot can
confirm issue membership only. Its links, controllers, member metadata,
parents and card IDs cannot supply or authorize history.

## Private read route

`GET /kanban/api/strand/history?project=desktop&bead=wg-7` requires a
private browser session. Bearer credentials cannot substitute. Supply
exactly one view key and full bead ID. The uncached response carries
`project` (the view key), `project_id` (the verified ID) and `history`
(the projection below). Missing grants or beads return 404. Unreadable,
changed or invalid publications return a generic 503. The inspector
checks the response identity, cancels superseded reads, hides missing
history and offers a retry for errors. Refreshing the project also
refreshes its selected history. Conflicting drafts hide the section.

The inspector makes no automatic Work requests. To offer JSON snapshots
for authorized run IDs, enable Work and explicitly set `"work_links": true`
in that project's **server setting**. Only do this when those run IDs
belong to this Work installation and its readers may see their output.
The UI constructs a local URL under the Kanban mount with an encoded
run ID. No destination URL or media hash is accepted from the history
file. The separate artifact integration owns published artifact links.

## Build one view

Use a complete, parent-first Strand graph and a verified project and bead
pair. Hold the owner's read lock across the snapshot or use immutable copies.
The [history](strand-history.md) and [routing](strand-routing.md) models do
not synchronize concurrent reads and writes.

```go
data, err := sessionview.Build(graph, ref, h, sessionview.Details{
    Routes: router.Runs,
    Times:  times, // map[string]sessionview.Timing keyed by Work run ID
    Media:  media, // map[history.Evidence]string of available Work SHA-256 hashes
})
```

Check the error before encoding `data`. A missing identity or history,
mismatched project or unknown bead returns a history error. Use
`history.New()` for an empty history. All three detail maps are optional.
They can only enrich rows that already belong in the view.

- **Roles** come from the nearest workgraph, including prior controllers.
  Plain grouping epics preserve the scope. At a workgraph root the roster
  includes members up to the next workgraph boundary. A child shows only
  its own membership. Metadata alone can show a session without a run.
- **Runs** come exclusively from `h.On(ref)`. A roster never imports a
  relative's runs. Changing a parent, controller, Work label or session
  binding leaves each original binding ID, author, version and bead intact.
  The recorded route can name a former root, workspace or parent run. A
  conflicting session, bead or root project hides the route and sets
  `route_conflict`. No current routing preference is consulted.
- **Identity** groups roles by Strand ID, joining Work through
  `history.Session.StrandID()`. A returning controller can hold both role
  flags. Each resumed Work session keeps its own ID, collector, original
  project, current project and runs. Missing provider references stay
  separate. History-only rows make no claim about current membership.
- **Time** uses Work start and finish timestamps. Missing or reversed
  intervals omit duration. Zero milliseconds is valid. Runs and Work
  sessions within a conversation sort by newest known start, then ID.
  The panel uses UTC and sums measured run times, showing partial coverage.
  An absent outcome does not establish liveness.
- **Evidence** uses the full kind, ID and run key. A filing annotates its
  original item once. A suggestion stays labelled even when filed. A
  shared commit keeps its separate run references. Milestones and filings
  without a local run appear separately with the source run ID when known.
  A Work review records the output version read. It grants no approval.
  Message bodies, patch bytes, terminal keys and raw review paths stay out
  of the projection.

## Remaining integration

The server reads a pinned publication on each request. Producing those
exports from live Work still needs stable run identities, project-aware
bindings and versioned filings. See the [Work schema gaps](strand-history.md#before-connecting-it).
Per-user project grants would need [Strand access checks](strand-access.md).

The [standalone panel](../web/kanban-ui/StrandHistory.tsx) accepts an
optional `onOpenWork(target: WorkTarget)` callback. A host that knows
the verified card mapping can focus its Work tab. **Back to Work**
passes the full bead reference. **Open in Work** adds session and run IDs.
The inspector leaves those actions out because a matching card ID cannot
prove that mapping. Strand's existing return control retains card context.

## Verify

From the checkout root, use the existing Go and web toolchains.

```sh
go test -mod=readonly -race -count=1 ./internal/strand/sessionview
go test -mod=readonly -short -race -count=1 -run '^TestStrand(History|Views)' ./internal/server
go vet -mod=readonly ./internal/strand/sessionview ./internal/server
node --experimental-strip-types --test web/kanban-ui/StrandHistory.test.ts web/kanban-ui/strandViews.test.ts
node_modules/.bin/tsc --noEmit --strict --allowImportingTsExtensions --jsx react-jsx --target es2022 --module esnext --moduleResolution bundler --skipLibCheck web/kanban-ui/StrandWorkspace.tsx
node web/kanban-ui/StrandHistory.browser.mjs /path/to/local/playwright-core
```

The React tests share a [synthetic fixture](../internal/strand/sessionview/testdata/history.json)
with the Go projection. The browser check bundles in memory and intercepts
fixture requests in a disposable Chromium profile. It requires an existing
local Playwright installation and makes no live server requests.
