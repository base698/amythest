# Strand: binding Work history to beads

Work records what agents did. Strand records the tasks. This contract says which
bead a piece of Work history belongs to, and keeps that answer the same after
retries, reassignments and controller changes.

**Status.** `internal/strand/history` implements the rules in memory and tests
them on generated records. Nothing reads `work.db` or writes to Work or Beads
yet. See [before connecting it](#before-connecting-it).

## Two kinds of project

- A **Beads project ID** is part of a bead's identity. `strand.BeadRef` pairs it
  with the issue ID, because two projects can both have a `wg-1`.
- A **Work project** is a label such as Design or Publishing. It groups sessions
  on screen and can change at any time. It never identifies a bead.

## Who owns what

| Data | Owner | Identity |
| --- | --- | --- |
| Session | Collector | Session ID, one per agent incarnation |
| Run and its outcome | Collector | Run ID, with the binding it started with |
| Message | Collector, stored by Work | Document key, in one run only |
| Attachment | Collector, stored by Work | Artifact identity key. Covers every artifact except commits, including pull requests |
| Commit | Collector, stored by Work | Artifact identity key: repository and SHA |
| Review | Work | Run and the output version reviewed |
| Milestone | Work | Milestone ID. Its label, dates and links stay in Work |
| Project label | Work | Session and version |
| Bead, status, controller, approvals | Strand | `BeadRef` |
| Binding: session to bead | Strand decides, Work delivers | Binding ID and version issued by Work |
| Filing: evidence to bead | Strand | Evidence and version |

Strand stores references, never message text, file bytes or diffs. The collector
keeps its queue, sequence numbers, panes and provider details.

A session's Strand ID is its agent and provider reference, such as `codex:abc`.
Resuming a conversation in a new pane creates another Work session with the same
Strand ID.

## Rules

1. **A run keeps the binding it started with.** A new binding covers future runs
   only. A run that started unassigned stays unfiled.
2. **Replays are harmless.** The same ID with the same content changes nothing. The
   same ID with different content is rejected. An import can stop and start over.
3. **The Beads project must match.** A new binding or filing is checked against the
   graph of the project it names. The same issue ID in another project is rejected.
4. **Controllers change, evidence doesn't.** Bead metadata says who controls a
   graph now. Bindings, runs and evidence from earlier controllers stay on the
   bead, and late output still goes to the run that produced it.
5. **Labels are separate.** Relabelling a session covers all its runs, as in Work
   today. The original label is kept, and beads are unaffected.
6. **Suggestions stay suggestions.** Repository scans are listed apart from exact
   evidence. Filing one is an explicit decision, and the original run stays visible.
7. **The highest version wins** for labels and filings, so a late replay can't undo
   a newer choice.
8. **Activity never changes a task.** Successful runs, commits, reviews and
   milestones carry no bead status, and the package returns none. A Work review
   means someone read the output. It doesn't approve a handoff.

A bead keeps its history when it moves to another parent or becomes an epic. If it
is deleted, recorded bindings still replay, but new ones are rejected.

Work milestones are time windows on a label. They aren't the `milestone` handoff
gate in [readiness](strand-readiness.md) or a card's release. Work collects a
milestone by label, so relabelling a session can change what it collects. Filing
the milestone on a bead is unaffected.

## Example

A Codex controller in Design delegates to Claude in Publishing. Here each has its
own Beads project, and both beads happen to be `wg-1`.

```go
h := history.New()
h.AddSession(history.Session{ID: "s1", Collector: "laptop", Agent: "codex", ProviderRef: "lead", Project: "Design"})
h.AddSession(history.Session{ID: "s2", Collector: "server", Agent: "claude", ProviderRef: "helper", Project: "Publishing"})
h.Bind(design, history.Binding{ID: "b1", Session: "s1", Version: 1, Bead: lead, By: "owner"})
h.Bind(publishing, history.Binding{ID: "b2", Session: "s2", Version: 1, Bead: task, By: "codex:lead"})
h.AddRun(history.Run{ID: "r2", Session: "s2", Binding: "b2", Outcome: "success"})
h.On(task) // Claude's run, and who delegated it
```

Every call returns an error, omitted here. `design` and `publishing` are graphs
from `strand.Read`, and `lead` and `task` come from `Graph.Ref`. Claude's run
appears only on the Publishing bead. `By` names the delegating session.

Add sessions first, then bindings, runs, evidence and filings. A record that
arrives before what it refers to returns `ErrUnknown` and can be retried.

## Before connecting it

- **Work stores a bare card ID.** `bindings`, `runs` and `links` have no Beads
  project or delegating session. They need a schema change. Until then the caller
  must know the project. Never search several projects for a matching ID.
- **A lost collector queue duplicates runs.** Run IDs are random and exist only in
  `hub.json`. Reading the same Codex session again with a new queue gave the same
  turn a new session ID and run ID, so rule 2 can't match them. Work events should
  carry the provider's turn ID, or the run ID should be derived from it.
- **A replay after a stream reset stops delivery.** Work rejects a known run ID
  in a new generation with “run ID already exists”, even if nothing changed.
- **Filings need a version.** Work keeps the latest card for an artifact link, with
  earlier ones only in its audit log.
- **History isn't stored.** Saving it, locking it and checking expected versions
  belong to the code that writes it.

Run `go test ./internal/strand/history` for the fixtures.
