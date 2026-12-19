# Strand: running agents on beads

`strand runner` starts Codex or Claude on beads that you queue for them. It claims
a bead once, hands over only the selected files and records who asked. An agent can
queue work for the other provider in the same way, to any depth up to a limit.

**Status.** It is off until you opt a project in, and accepts either an
[isolated project](#what-keeps-it-off) or an explicitly configured
[local area catalog](strand-areas.md#agents-and-runner). The automated tests use fake agents and a fake host. Both providers also passed a manual check with a real host and disposable tasks. Launches
require a [local check of the Herdr launcher](#trying-the-launcher).

## Opting a project in

1. Pair the project's top bead with a workspace using
   [`strand pair`](strand-picker.md). The runner starts agents only where the
   [router](strand-routing.md) sends them.
2. Make a private folder outside the project, and write `policy.json` in it:

```sh
mkdir -m 700 ~/strand-demo
(umask 077; cat > ~/strand-demo/policy.json) <<'JSON'
{
  "version": 1,
  "repo": "/work/demo",
  "project_id": "ID from strand --repo /work/demo --json revision",
  "launch": false,
  "launcher": "",
  "providers": ["codex", "claude"],
  "folders": ["/work/demo"],
  "pairing": "/private/picker",
  "space": {"machine": "desk", "id": "studio"}
}
JSON
```

| Field | Meaning |
| --- | --- |
| `launch` | `false` pauses every launch. Queueing, inspecting and reporting still work |
| `launcher` | Fingerprint of the `hc` you [tried](#trying-the-launcher) |
| `folders` | Agents start inside these, and files handed to them come from inside these |
| `pairing` | The `--dir` you use with `strand pair` |
| `space` | The only workspace this runner launches in. Beads paired elsewhere wait |

Use absolute paths. Keep one such folder per project and machine. It also holds the
launch records (`runs/`) and the files agents were given (`objects/`).

## Using it

```sh
strand runner enqueue wg-1 --dir ~/strand-demo --id req-1 --provider codex \
  --folder /work/demo --prompt "Plan the release" --file /work/demo/brief.md
strand runner inspect --dir ~/strand-demo
strand runner sweep --dir ~/strand-demo
```

Put the flags after `runner`. Results are JSON. `--json` makes errors JSON too.

- **`enqueue`** asks for one agent on one open bead. Use the same `--id` to retry a
  request, and it starts at most one agent. A new `--id` replaces an order that hasn't
  launched, or asks again once the last turn has ended, with either provider.
- **`inspect`** shows orders, runs, and why something is waiting or launches are off. It
  changes nothing.
- **`sweep`** starts what is ready, once, and settles interrupted launches. Nothing
  sweeps on its own.
- **`report`** records a session ID, or how a turn ended: `success`, `failed`,
  `cancelled` or `lost`.

**From inside an agent.** The runner sets `STRAND_PROJECT`, `STRAND_BEAD`,
`STRAND_RUN`, `STRAND_INPUTS` and `STRAND_RUNNER`, so `--dir` isn't needed. `enqueue`
records the agent's run as the parent, and `report` applies to that run only. The
prompt ends with the exact `report` command, including the run identity for shells
that reset their environment. Keep those assignments when delegating too.
The agent needs write access to its private run records to report. For the
manual check, a dedicated workspace held a disposable project and a separate
runner directory alongside it. Keep personal data out of a test workspace.
Agents can't sweep, so a person starts
every round of delegated work.

**Finished turns.** A report changes the run, never the bead. The bead stays
`in_progress`, and whatever depends on it keeps waiting, until someone closes it. No
action closes or approves a bead.

## What keeps it off

`sweep` refuses before it opens the project if any of these is true:

- There is no private `policy.json`, or `launch` is `false`.
- The `hc` on this machine isn't the one named in `launcher`.
- The project or the runner's folder is inside Herdr's folder, which has its own
  runner. This covers `HERDR_APP_HOME` and the default, and applies to every action.
- The project is the wrong one or isn't embedded Dolt.
- The project has a Dolt or Strand remote. A claim only holds in one database.
- The project [enforces reviews](strand-gates.md), which this command can't check.

These are checked for each order, when it is queued and again on the exact revision
that is claimed and launched:

- No bead in the project belongs to a Herdr Strand. One is enough to stop
  everything, because Herdr's runner might be working there too. Sessions queued in
  Herdr are never read as orders.
- The provider and folder are in the policy.
- Neither the bead, the bead that delegated it, nor anything above them has a closed
  parent, or a review or approval that can't be verified.

[Readiness](strand-readiness.md) also applies, including holds inherited from the epics
above. There is no option to override any of this. The policy prevents accidents. It
isn't a security boundary, because agents run as you and could edit it.

## Trying the launcher

The runner relies on `hc` to find a terminal by its label, even after the terminal has
exited. Check that by hand, with a harmless command:

```sh
hc run --json --bg --no-parent --name strand-try --label strand.run=try-1 --cwd /tmp -- /bin/sh -c 'sleep 5'
hc ls --all --label strand.run=try-1 --json
hc get ADDRESS --json
```

Run the last two while it sleeps and again after it exits. `ls` must list exactly that
terminal both times. `get` must show a `state` of `live`, then something else, and the
same `created_ms`. Then set `launch` to `true` and put the fingerprint in `launcher`.
`inspect` prints it while the two don't match, or:

```sh
echo "hc:sha256:$(shasum -a 256 "$(command -v hc)" | cut -d' ' -f1)"
```

Updating `hc` turns launches off until you repeat this. The fingerprint covers that one
file, not a server behind it.

## What a sweep does

For each queued bead:

1. Check readiness on the whole project, the policy and the route.
2. Copy the selected inputs and check that the launcher answers. If either fails,
   the bead stays open.
3. Claim the bead in the store, under a name unique to this runner's record.
4. Check everything again, confirm the claim at that revision, record the launch, then
   launch. A suffix from the run key keeps an idle terminal from reserving
   the name for future turns on the same bead.

A sweep never waits for an agent, a person or another bead. A bead that can't start
is listed under `waiting` with the reason, and the sweep moves on. Each launcher call
gets 20 seconds, even if the launcher ignores its deadline.

## Which inputs an agent gets

Each file is copied into the run's own folder and checked against its digest.
`STRAND_INPUTS` names the list.

**From the command line,** an agent gets the `--file` paths and nothing else. They are
stored when you queue the order, so a later edit doesn't reach the agent. Retrying the
same `--id` after a file has changed is a conflict.

**Through the library,** an order can also select results of direct prerequisites, one
step back:

| Selection | Result |
| --- | --- |
| Prerequisite not listed | Only has to be closed |
| `null` | All results of that prerequisite, or everything a Strand published |
| A list | Exactly those files |
| `[]` | Only has to be closed |

Without enforced reviews, those results come from Herdr's `files` and `outputs`, pinned
to the bytes they have at launch. With [enforced reviews](strand-gates.md), only
published manifests count. The command line supports neither kind of project.

A selected file that is missing, detached, unpublished or ambiguous stops the
launch. The agent never starts with less than was selected.

## Interrupted launches

A crash can leave it unclear whether an agent started. The runner never starts a
second one to find out.

Every launch begins with a start check, a shell line that runs before the agent.
It links a prepared file to a fixed name, which can succeed only once. To recover,
the runner tries to link a different file to the same name:

- **The runner gets there first.** No agent ran, and that launch can't start one
  any more, however late it wakes up. The next launch is safe.
- **The agent got there first.** The runner looks up the process by its launch key
  and keeps it.

| Interrupted | On the next sweep |
| --- | --- |
| Before the claim | Starts over |
| After the claim | Recognizes its own claim and launches |
| Launch recorded, agent not started | Cancels that launch and makes a new one |
| Agent started, not recorded | Keeps that agent |
| Agent started, launcher can't identify it | "Launched agent not found". Nothing more happens by itself |
| During a store write | Calls the store's `Recover`, then continues |

For an agent that can't be found, or one that died without reporting, find out what it
did. Then take the run key from `inspect` and report it yourself:

```sh
strand runner report --dir ~/strand-demo --bead wg-1 --run KEY --outcome lost
```

Only a new order with a new ID starts another agent. Reporting `lost` while the first
one is still working allows two at once.

Runners that share a folder also take turns on each bead with a file lock. Runners
with separate folders are stopped by the claim in the store.

## Where a run came from

A run keeps its order, parent run, route, project revision, reviewed version, delivered
inputs with digests, process and start time. `History` returns these as
[history](strand-history.md) records, with the delegating session in `By`. Anything
queued without `STRAND_RUN` is attributed to `owner`, including by an agent that the
runner didn't start.

`MaxDepth` limits how far agents can delegate to agents, by default 8. There is no
limit on how many run at once. Such a limit could deadlock, because a parent may
hold a slot while it waits for a child.

## The library

`internal/strand/runner` does the work. `cmd/strand/runner.go` is the adapter, and
`runner_policy.go` has its rules.

```go
r, err := runner.New(runner.Config{
    Store: s, Objects: objects, Launcher: runner.Herdr{},
    Dir: dir, Name: "laptop", Allow: policy, Route: route,
})
```

- Without a `Launcher`, `Sweep` returns `ErrNoLauncher`. Everything else works.
- `Allow` and `Route` hold a launch by returning an error. Without `Route`, an agent
  starts in the space of its nearest Herdr Strand.
- `HerdrQueue` also starts the sessions queued in Herdr's metadata. It is off by default,
  and the command never sets it. **Stop the Herdr runner before using it.** That runner
  launches before it changes the bead's status, so both could start the same bead. Also
  settle any of its `.starting` files.
- With a `ForRequest` handle that has Read, Edit and Run, the runner launches inside
  `Store.Dispatch`, which checks authority and holds the write lock. A Spawn review on
  the bead or the delegating bead holds the launch before the claim. A plain handle
  can't launch in an enrolled project.
- The Herdr launcher sets the `workgraph.bead` label and `WORKGRAPH_*` variables only for
  beads in a Herdr Strand. Herdr matches them by bead ID alone, and IDs repeat
  between projects.

## Limits

- If an agent never reports, its run stays `running` and its bead refuses new orders
  until someone reports for it.
- A launched bead is claimed by the runner. Close it with
  [`strand close`](strand-cli.md) when the work is complete.
- A person can still close or reassign a bead between the final check and the launch.
- Finished runs keep their copied inputs. Nothing deletes them yet.
- A slow object store delays the rest of a sweep. Power loss wasn't tested.
- `codex` and `claude` start with the prompt as their only argument. Whether the real
  ones keep the `STRAND_*` variables for the commands they run wasn't checked.

**Not ported from Herdr:** the launchd job, tab naming, replacing `queue:` IDs with
session IDs in Herdr's metadata, and the prompt line about `strand-herdr review`.

## Verification

```sh
go test -mod=readonly -short -race ./internal/strand/runner ./cmd/strand
go test -mod=readonly -race -count=1 -timeout 20m -run TestRunner ./cmd/strand
go test -mod=readonly -race -count=1 ./internal/strand/runner
```

The first needs no `bd`. The others also use temporary bd 1.4 projects. The fake `codex`
and `claude` are separate processes that delegate to each other in both directions,
using only the command line and their environment. The interruption tests kill a sweep
at each step, recover, and count how many agents started.
