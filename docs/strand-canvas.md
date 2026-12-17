# Canvas in the Strand inspector

Select a bead in **Board** or **Graph** and open **Canvas**. The same inspector
stays open when switching views. The live sheet shows the Canvas ID and last
read revision. **Open** opens the shared web editor in a new tab. **Copy Herdr
command** copies `amy canvas pane ID` for a controller's terminal on the same
installation. Both editors work on the live drawing. Returning to the window
or choosing **Refresh** reads it again.

## Opening from Herdr

In the **Amythest** viewer, open a project or branch, choose **Canvas**,
then select a task in the graph or the side list. **Open in Herdr** opens
the live drawing beside the current pane using the installed
`amythest-canvas` mod. **Web editor** opens the same drawing in a browser.
The viewer checks the association and live revision again before opening.
The native Canvas mod and Strand need to use the same Amythest endpoint.

```sh
amy strand -project "$project" -bead "$bead" -canvases
```

For a live board, the API resolves the exact card under the configured
board, including archived cards and recorded moves. The inspector lists
these drawings on the bead. Create or link drawings from the card.
Drawing IDs and live revisions are available to the CLI, without the
rest of the Canvas catalog. A drawing filed only under a workspace or a
board stays there until linked. A URL in text is an editor shortcut.

For a Beads project the CLI gets the project ID from the enrolled edit
service. The Canvas response has to match the project, bead and revision.
Snapshot-only projects have no verified Canvas membership. The CLI returns
`"snapshot":true` and an empty list. Herdr offers the Canvas library and,
when available, the related board cards. Open a linked board card to check
its own drawings. Failed authorization and stale revisions remain errors.

## Attaching a drawing in an enrolled project

* **New canvas** creates an unfiled drawing in the existing [Canvas](canvas.md)
  store and records the association with this bead.
* **Link existing** checks one full ID or local editor URL. Confirm the title
  and revision with **Link canvas**. Workspace-only drawings keep their
  workspace. The picker does not enumerate other boards or the Canvas catalog.
* A drawing from a uniquely verified Kanban card has **Attach to bead**.
  This preserves the association independently of the legacy board files.
  Sharing one of these drawings also attaches it. Neither operation rewrites
  the Canvas placement, the card, its comments or the bead description.
* Links in the bead text remain editor shortcuts. They confer no membership
  or permission to publish. An export without a verified project ID gets
  only these shortcuts. A failed verified read hides the data and controls.

Canvas title and link drafts stay in tab memory per session, project ID and
full bead ID. Board, Graph, Overview and selection changes preserve them.
A new selection or refresh checks access again and clears any previous link
confirmation. Reloading the page clears drafts. Save or discard project edits
before changing attachments because publication changes the whole project's
revision. The Overview history, artifact preview, edit controls and Kanban
card's separate Canvas tab retain their own behavior.

## Sharing evidence

Save in the editor first. **Share rN as evidence** takes the exact stored
scene at the displayed revision, including embedded files. Unsaved editor
input and queued inbox items are outside the scene. A blank r0 drawing can be
attached. Save a revision before sharing it.

**Download rN** retrieves the pinned Excalidraw bytes. **Copy link** shares a
private download URL that still requires project access. The evidence section
shows the SHA-256 digest. Later saves leave this download unchanged. Sharing
a newer revision replaces this drawing's selected handoff input in place.
Earlier pins remain downloadable while the manifest retains them. Other
inputs, assets, ordering, graph and store declarations are preserved.

The shared PNG preview and the editor URL are live. A later editor save can
change either. Only the verified scene download identifies immutable evidence.
A stale project or drawing returns a conflict. Refresh to compare before
retrying. No action silently retries on a newer revision.

### Review boundary

The enrolled store publishes a small unselected
`strand-canvas/ID/link.json` object binding the exact project, bead and Canvas
ID. The server checks its expected digest and length against the signed
manifest. Each selected scene has a path such as
`strand-canvas/ID/r7.excalidraw`. Objects go to the existing local
`<data_dir>/strand-objects` store. Storage verifies bytes on upload and
download. The request cannot supply a manifest, path to local storage,
author, controller identity, approval or replacement drawing.

Creating, attaching and sharing update the bead's result using
`Store.Publish` at the Canvas panel's verified project revision. This advances
the [reviewed version](strand-gates.md), so an earlier approval cannot cover
the new evidence. Editing a live drawing without publishing it leaves the
old reviewed bytes in place. Sharing does not approve, dispatch work, change
task status or send a message. The receiving side must still use the store's
gated dispatch and reviewed inputs.

## Access and migration

The private route uses the existing [view and edit bindings](strand-views.md).
It is off without the enrolled edit adapter. Duplicate verified project IDs
disable the adapter's Canvas access. A request must have one board session,
a matching configured project alias and project ID, an exact bead, and
project Read. The server joins authorized Reviews and Read only at identical
revisions. Checking a link candidate and writing also require Edit and an
open, unarchived subject. Writes require same-origin JSON and session CSRF.
Bearer credentials and ambiguous requests are refused.

`/kanban/api/strand/canvas` takes `project`, `project_id` and `bead` under the
current mount. GET lists the subject's live sheets and evidence. GET with
`candidate` checks one unfiled ID. GET with `path` and `oid` must match the
same pin in the subject's signed manifest. POST takes the returned
`revision` and one action, either `create` with `title`, or `link` or `share`
with `id` and `rev`. The inspector's history refresh counter is never used as
the project revision.

For pre-existing drawings the server resolves a stored
`amythest:card:ID` or this server's canonical card URL from the verified
project. It requires a unique reference across enrolled projects, a unique
saved card in active or archived board files, and a matching board and card
placement. Only that card's continuous move audit can establish an earlier
board. An unreadable second project, ambiguous reference, missing card or
incomplete board read suppresses automatic matches. The board scan uses the
read-only parser. Snapshot IDs, workspace names, matching titles and parent
IDs cannot claim a drawing. Pairing, unpairing and moves leave explicit pins
keyed by the same verified project and full bead ID.

## Limits and remaining wiring

* Existing Canvas editor and CLI routes still use their shared board-session
  access. Project grants protect the Strand association and evidence routes.
  They do not create per-project privacy for the underlying live drawing.
  A Strand-only attachment does not create a reverse Kanban placement.
* The web inspector supplies a local command. The native panel launches
  the pane directly. Preserve the signed result and object directory
  during moves and migration. A different publisher replacing the entire result must
  retain the Canvas entries. Remote object replication and automatic
  publication to the separately configured artifact catalog remain unwired.
* The inspector consumes the workspace's existing edit control for its
  session token and project draft state. Its own Canvas read refreshes after
  a write. The surrounding project catches up on its normal refresh cycle.
* Canvas creation, immutable object writes and guarded publication are
  separate operations. A failed publication can leave an unfiled drawing
  or unused objects. Check the current result before retrying. Scene capture
  checks the revision again under the Canvas writer mutex. It assumes the
  existing single-server store and successful editor saves. There is no
  cross-store transaction or recovery of earlier unpublished revisions.
* `amy canvas read ID`, `wait ID` and `push ID -text "…"` still target live
  Canvas. **Send to agent** advances the send counter that wakes wait.
  Wait then reads the current summary, which can be newer than the sent
  revision. Push queues an item until an editor applies and saves it.

## Isolated verification

Run from the repository root with dependencies already installed.

```sh
GOPROXY=off GOSUMDB=off go test -mod=readonly -run '^(TestStrandCanvas|TestCanvas|TestNativeCanvas|TestStrandBoardCanvas)' ./internal/server
GOPROXY=off GOSUMDB=off go test -mod=readonly -short ./internal/canvas ./internal/strand/{access,gates,migration,pairing,store}
node --experimental-strip-types --test web/kanban-ui/{CardCanvasData,StrandCanvasData,StrandHistory,StrandArtifacts,strandEdits,strandViews}.test.ts
node web/kanban-ui/StrandCanvas.dom.mjs /path/to/linkedom
node web/kanban-ui/StrandCanvas.browser.mjs /path/to/playwright-core
```

The enrolled integration test uses a generated local bd 1.4 project and an
isolated home. Short mode skips it. The DOM check bundles the real workspace
in memory. The browser check also bundles from source and intercepts fixture
requests offline. Chromium passed at 1380 × 844 and 390 × 844, with touch
emulation on the phone layout. It checks that the drawing and Open link fit
together, that drafts survive navigation, and that the previous pinned
revision stays available after a conflict and a later save. Access denial
removes the drawing and evidence links. To capture the Board, Graph,
conflict and evidence states, set `STRAND_CANVAS_SCREENSHOTS` to a local
output directory before running the browser check.

The board integration test moves a card between boards while active and
archived. The enrolled test switches and unpairs workspaces, then checks
the selected evidence against the original bytes. A separate private
loopback server exercised the CLI commands for creation, listing, editing,
reading, waiting, sending, pushing and a pane snapshot using disposable data.
