# Strand: routing sessions

Routing answers two questions about a new run: which bead it belongs to, and
which Herdr workspace it starts in. A run that has started keeps both answers.

**Status.** `internal/strand/routing` implements the rules in memory and tests
them on generated fixtures. Nothing calls it yet. It doesn't launch sessions or
write to Herdr, Work or Beads. See [before connecting it](#before-connecting-it).

## Identity

- A bead is a `strand.BeadRef`: Beads project ID and issue ID.
- A workspace is a `Space`: machine and Herdr space ID. A clone on another machine
  is a different workspace.
- Sessions and runs use their [history](strand-history.md) IDs.

Display names, panes and folders aren't inputs.

## Which bead

The first match wins.

1. **Named bead.** The request names a bead for this run.
2. **Session binding.** The session is already bound to a bead.
3. **Parent.** A delegate gets the bead of the run that delegated it, and so stays
   in the same Strand.
4. **Workspace default.** The pinned bead of the workspace the session was opened
   in, or its only paired bead if nothing is pinned.

Otherwise the caller gets a `Choice` listing the paired beads. A session that
someone unassigned also gets a `Choice`, so a default can't undo that decision.

## Which workspace

1. **Open session.** A session with a recorded run stays in its workspace.
2. **Human override.** It applies to one launch and changes no preference. An agent
   can't use it.
3. **Opened by a person.** A session that isn't a delegate stays where it was opened.
4. **Launch preference.** Delegates and launches from a card use the nearest
   preference, looking from the bead up to its Strand.
5. **Only paired workspace.** Without a preference, the nearest bead that has any
   paired workspace decides, as long as it has just one.

Otherwise the caller gets a `Choice` listing the paired workspaces.

## Runs that have started

`Plan` returns the recorded route and ignores the current workspace, links,
bindings and graph. A reused pane has a new session ID, so it can't take over the
old run. A request that names another session, parent, bead or workspace for the
run gets `history.ErrConflict`, even from a person. Start a new run instead.

## When a destination can't be used

| Error | Meaning | What to do |
| --- | --- | --- |
| `*Choice` | Several destinations fit, or none | Ask, then repeat with `Bead` or `Override` |
| `ErrOffline` | Workspace disconnected, or Beads project not loaded | Reconnect, or have a person override the workspace |
| `history.ErrUnknown` | Workspace, bead or parent run no longer exists or isn't recorded | Repair the link |
| `history.ErrProject` | The loaded graph is from another project | Fix the connection |
| `review.ErrHumanRequired` | An agent tried to override the workspace | Ask a person |

For an offline or missing destination, the route still names it. Routing never
falls back to another workspace or bead. A `Choice` includes offline workspaces.

## Example

Amythest is pinned in Design and launches in Publishing. Publishing's own default is
a different Strand.

```go
r := &routing.Router{}
r.Pair(world, routing.Link{Space: design, Bead: amythest, Pinned: true})
r.Pair(world, routing.Link{Space: publishing, Bead: amythest, Launch: true})
r.Pair(world, routing.Link{Space: publishing, Bead: other, Pinned: true})

lead, _ := r.Plan(world, routing.Request{In: design}) // Amythest, in Design
lead.Session = "s-codex"                                // known after the launch
r.Record("r-codex", lead)

r.Plan(world, routing.Request{Parent: "r-codex"}) // Amythest, in Publishing
```

`Record` returns an error, as `Pair` and `Plan` do. `world` holds whole graphs from
`strand.Read` and the workspaces Herdr knows about, with their connection state.

After a launch, call `Record`, then add the session, binding and run to history.
Later runs then follow the binding even if the workspace default changes.

## Before connecting it

- **Routing isn't permission.** Check access to the destination,
  [readiness](strand-readiness.md) and [required reviews](strand-review.md) before
  launching. Routing doesn't look at status, so it can return a closed bead.
- **Launch and record aren't atomic.** A crash between them leaves a session with no
  route. The launcher needs its own retry key to avoid starting it twice.
- **Routes and links aren't stored.** `Router` survives a JSON round trip. Saving and
  locking it belong to the caller. Links are one person's preferences, so keep them
  out of the shared graph.
- **Sessions already open need a record.** Add them with their actual workspace, bead
  and parent before routing their next run. Otherwise a delegate looks like a new
  launch.
- **Herdr must report the workspace.** `In` is the space that holds the session. Never
  work it out from a pane or folder.
- **The caller vouches for people.** Set `VerifiedHuman` only from a verified login.

Run `go test ./internal/strand/routing` for the fixtures.
