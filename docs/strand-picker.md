# Workspace Strand picker

**Workspace** in [StrandWorkspace](../web/kanban-ui/StrandWorkspace.tsx)
is available only to a private browser session with an authorized workspace
catalog and verified Strand projects. By default the control is absent.
The web integration saves personal preferences and text drafts, and previews
routes. It cannot launch, resume, cancel, move or focus terminals.
`amy workspace strand` [reads the same selection](#reading-it-in-a-terminal)
in a terminal, and **Workspace** in the Herdr Strand panel
[shows it there](#reading-it-in-herdr).

## Using the picker

1. Open **Workspace**, choose a Herdr workspace by its ID and machine, then
   choose **Pair and select** in **All graphs**. Top-level beads and nested
   epics are selectable. Titles can repeat. Each row shows the verified
   project ID and full graph bead ID.
2. Choose a bead under **Selected bead**. The existing board or graph opens
   that exact bead under the chosen graph. **Use open bead** is available
   when the bead being inspected belongs to the same verified graph.
   Ordinary browsing, deep links and background refreshes never pair or
   switch graphs.
3. Type a **Private draft**. **Save draft** stores it immediately. Switching
   graphs or beads also saves the outgoing text in the same transaction.
   Save before changing workspaces. These are personal notes per workspace,
   graph and bead. The inspector's structured edit previews remain separate
   and tab-local.
4. Choose a second graph. **Recent** orders paired graphs by last selection.
   Selecting the first graph restores its last bead and draft. After a
   reload the picker remembers the last explicitly selected workspace if
   still authorized. **Return to saved bead** restores the navigation.
   Opening the picker never takes over an existing URL. If the bead moved
   outside the graph, explicitly select the root to continue. The old draft
   stays on disk.
5. **Pinned** shows the workspace's default for new sessions opened there.
   **Prefer this workspace for launches** independently chooses the
   destination for new card launches and delegates on this graph. Changing
   a preference replaces its previous value. Selecting a graph preserves
   both preferences. The [router](strand-routing.md) can still pick a sole
   paired destination.
6. **Launch preview** shows the named bead, top-level Strand, destination
   and routing reason. Choosing **Override for this launch only** previews
   another authorized workspace without changing a link. Closing the
   picker or changing the selection clears it. The web page has no launch
   or terminal action.
7. **Unpair** then **Confirm unpair** removes only that link, its routing
   preferences and its entry in Recent. An active selection clears without
   switching to another graph. The open board stays where it is. Re-pairing
   restores the last bead and draft. Sessions, panes, history and issues are
   untouched.

## Reading it in a terminal

```sh
amy workspace strand                              # last selected workspace
amy workspace strand -machine desk -space studio  # an exact workspace
amy workspace strand -all                         # also list All graphs
amy workspace strand -json                        # the API's wire types
```

This prints the workspace, graph, exact bead, whether a draft is saved, the
Recent and Pinned groups, both routing preferences and a link that opens the
bead under its graph. It only reads. It never selects a graph, previews a
route, launches or focuses a session. Make every change in the web picker.

Set `strand.viewer: amythest` in the private `cli.yaml`. The default `local`
viewer makes no request. Use the same login as the browser in
`KANBAN_USERNAME`, because each login has its own picker. The command signs in
like the rest of `amy` and needs no new grant. A denied workspace, revoked
project or response that fails the web client's checks prints an error, never
a cached or guessed selection.

Machine and workspace IDs must be exact and given together. The command
doesn't infer them from the Herdr pane or a workspace name, as the same ID can
exist on another machine. Plain output shows only the length of a private
draft. `-json` includes its text, so keep that output out of shared logs.

## Reading it in Herdr

The optional Strand mod shows the same selection when it reads Amythest. It
uses `amy workspace strand -panel` with the settings above. This display
format omits draft text and shows the last workspace only as a marker.
To read a pairing, the panel passes both `-machine` and `-space`.

1. Choose **Workspace** at the top of the Strand panel, then the exact
   workspace by ID and machine. The list holds only workspaces your sign-in
   may read. **Last used on the web** marks the one last selected there.
2. The view shows the paired Strand, the selected bead, both routing
   preferences and whether a private draft is saved. The draft's text never
   reaches the panel.
3. **Open this bead** shows the bead in the panel, under its project.
   **Open in Amythest** opens the same link as the web picker in your browser.
   Both read the pairing again first. If it changed, the panel shows the new
   pairing and opens nothing.
4. **Refresh** reads again. **Workspaces**, **Strand** or Escape goes back.

Herdr reports no verified machine ID for its own workspace, so the panel asks
each time instead of matching on an ID or name. It doesn't save the choice.
It can't pair, change a preference, start a session or move focus. Without
`amy` or with the `local` viewer there is no **Workspace** button. If the
picker is disabled or denied, the view says so and the rest of the panel works
as before.

## Private configuration

Use the existing private Kanban login, `AMYTHEST_STRAND_VIEWS` aliases and
[enrolled edit projects](strand-views.md) in `AMYTHEST_STRAND_EDITS`.
A matching `user:<login>` **read** grant suffices. The picker performs
only the existing fixed, read-only local store queries. It never accepts a
repository, file, command, owner, credential, terminal or agent from the
browser. Standalone exports and counts-only settings cannot establish
project identity.

To opt in, set `AMYTHEST_STRAND_PAIRING` to an existing absolute private
directory (0700) on the server. Keep it under administrator control outside
the vault, repositories, exports, synced files and public paths. Use a
regular private `catalog.json` (0600, at most 1 MiB) directly inside it.
The following synthetic example shows the whole format.

```json
{
  "owners": [
    {
      "user": "example",
      "projects": [
        {"alias": "compiler", "project_id": "verified-a"},
        {"alias": "simulator", "project_id": "verified-b"}
      ],
      "spaces": [
        {"space": {"machine": "desk", "id": "studio"}, "online": true},
        {"space": {"machine": "lab", "id": "studio"}, "online": false}
      ]
    }
  ]
}
```

The owner is the exact private login name. Do not reuse a login for a
different person. The machine and space IDs come from trusted Herdr
inventory. Connection state is catalog data, with no live Herdr discovery.
Aliases and project IDs must match the enrolled project and its read grant.
Duplicate identities, ambiguous bindings, a failed store verification or
an invalid catalog fail closed. The server checks gate enrollment, the
signed state, identity and matching review and graph revisions using the
same request-scoped reader as Strand edits. A verification failure never
falls back to a snapshot.

Restart for environment or project grant changes. To revoke picker access
at runtime, atomically replace the catalog with a private file omitting the
owner, project or workspace. The server checks it on every request and again
before publishing a change or returning private data. Revoking a session
also invalidates access. Open pages recheck on focus, visibility, page
restore and every 30 seconds while visible. Removing access hides private
state without erasing it. Previously delivered data cannot be recalled.
The catalog only restricts the picker. It does not revoke existing grants
to the rest of the board.

### Storage and stale tabs

The server uses `<private directory>/<lowercase SHA-256 of UTF-8 login>/`.
Each owner has one private plaintext `pairing.json` (version 1, 16 MiB
maximum) with private file permissions and a permanent `pairing.lock`.
A writer locks, reloads, checks the displayed state, syncs a temporary file,
rechecks authorization and renames in the same directory. Load errors
never initialize over a damaged file. The original file revision is shared
by all workspaces for one owner. The web revision also covers the workspace,
owner catalog, granted bindings and verified project revisions. A change in
another tab or project can therefore require a refresh.

On conflict the browser reloads without replaying the write. Copy any
unsaved text shown by the conflict warning before discarding the local edit.
Revoked access clears the picker. Drafts belong to private storage, never
URLs, the shared graph or browser local storage. Only committed drafts
survive leaving the page. Independent hosts need one authoritative service,
as separate directories do not synchronize.

## API

[Server registration](../internal/server/strand_pair.go) runs from
`mountStrandViews`. The [client](../web/kanban-ui/strandPickerClient.ts)
uses the current Kanban mount. All requests require one private session
cookie, same-origin access and the current `X-CSRF-Token`, including reads.
Bearer credentials are rejected. Responses are private and uncached.
Writes and previews require strict JSON up to 128 KiB. The
[wire types](../web/kanban-ui/strandPicker.ts) mirror the Go package.

| Method and path under the Kanban mount | Request and result |
| --- | --- |
| `GET /api/strand/picker` | Authorized project bindings, workspaces and, if present, the last selected workspace view. Supply exactly `machine` and `space` to inspect a specific allowed workspace. No mutation. |
| `PATCH /api/strand/picker` | A `Change` with the displayed revision, workspace, graph and operation. Returns the committed catalog and view. A stale revision returns 409. |
| `POST /api/strand/picker/preview` | An `Intent` with that revision, space, selected graph and bead, plus an optional allowed override. Returns a display-only `Preview`. No launch key or approval is issued. |

Use `select` with an optional bead to pair and visit. Omit the bead to
restore the last visit. The other operations are `save`, `pin`, `unpin`,
`prefer`, `unprefer` and `unpair`. Optional `save` carries the outgoing
graph, bead and text. Omission preserves a draft and explicit empty text
clears it. Unpair works with a disconnected workspace. Browser access still
requires an authorized, verifiable project. For a host-side offline unpair
the Go package also supports an empty world.

## Work and card details

Work shows the most recent authorized workspace selection. A card in
Strand shows how its exact project and bead relate to that selection.
Choose **Open picker** to change it. **Preview route** shows the route
and lets you try a one-time override for the selected bead. Closing the
preview discards that override. Previewing a route never starts a session
or assigns a Work run. If access or the card mapping is missing, the card
cannot offer a route.

## Remaining host connections

- **Herdr Strand** has the read-only view above. Selecting the open workspace
  automatically needs a verified machine ID from Herdr. Pairing from Herdr can
  use `State.Pick` and `Store.Update` for the verified workspace. For an
  existing pane use `State.ResolveJump` with the exact bead association and
  fresh live inventory on this machine. Keep
  that target host-side. On click call `Store.RecheckJump` with refreshed
  evidence before Herdr's guarded **Jump to workspace** focus branch.
  Require the provider-qualified session ID or original terminal ID and
  creation time. Ambiguity, reuse, disconnection or a remote target means
  **Check session**. Never match by title or fall through to resume.
- **amy workspace** has the read-only command above. The full-screen
  dashboard doesn't show the selection yet. It can pass
  `apiclient.ReadWorkspaceStrand` and a verified workspace via
  `cmd/amy/workspace.go:runWorkspace` and `tui.WorkspaceOptions` into
  `internal/tui/workspace.go` for Init, Update and View. Preserve the panel
  models and use the guarded jump instead of a label search. Route preview
  and the one-off override remain in the web picker.
- **Runner** integration would require fresh identity, access, readiness,
  review, live-session and retry-key checks before `Runner.start`. Re-plan
  and compare the expected route. Use `State.Router(recordedRuns).Plan`
  with actual IDs for existing sessions, delegates and retries. Record
  launched routes in the history owner's ledger. Nothing in the picker
  starts a run or writes history.

The [isolated CLI](../cmd/strand/pair.go) uses a separate trusted offline
input format. `strand pair list --dir DIR --machine desk --space studio
--catalog FILE` prints a private JSON view. Use the owner directory and
the CLI revision for local operations. A generated example of FILE follows.

```json
{
  "graphs":{"demo":{"project_id":"demo","nodes":[
    {"id":"wg-1","issue_type":"epic","title":"Compiler"},
    {"id":"wg-2","parent":"wg-1","title":"Precedence"}
  ]}},
  "spaces":[{"space":{"machine":"desk","id":"studio"},"online":true}]
}
```

## Offline verification

```sh
export GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local
go test -mod=readonly -short -race ./internal/strand/pairing ./internal/strand/routing
STRAND_PICKER_TEST_DOM=/path/to/existing/linkedom go test -mod=readonly -short -race -count=1 -run '^TestStrandPair' ./internal/server
go test -mod=readonly -short -race -run '^TestWorkspaceStrand' ./cmd/amy ./internal/apiclient
go vet -mod=readonly ./internal/strand/pairing ./internal/server ./internal/apiclient ./cmd/amy
node --experimental-strip-types --test web/kanban-ui/strandPicker.test.ts
node_modules/.bin/tsc --noEmit --strict --allowImportingTsExtensions --jsx react-jsx --target es2022 --module esnext --moduleResolution bundler --skipLibCheck web/kanban-ui/StrandWorkspace.tsx
node web/kanban-ui/StrandPicker.dom.mjs /path/to/existing/linkedom
node --test herdr/mods/strand/*.test.mjs
python3 -B -m unittest discover -s herdr/mods/strand -p 'test_*.py'
```

The server tests generate isolated authenticated sessions, enrolled stores
and a read-only fixture executable for the three bd queries. With a local
linkedom path the [interaction test](../web/kanban-ui/StrandPicker.integration.mjs)
runs the real StrandWorkspace React tree against the private HTTP mux through
pipes. There is no listener, network or live service. Without that path the
integrated DOM check skips. The `amy` tests run the whole private server on a
temporary loopback listener and compare the command with the web response
after each switch, restart, unpair and revocation. The Herdr tests drive the
real view with a synthetic host, and the real bridge with a synthetic `amy`.
These tests do not verify native Herdr rendering or focus,
production credentials, actual Dolt behavior or browser layout.
